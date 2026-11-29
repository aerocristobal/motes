// SPDX-License-Identifier: MIT
package strata

import (
	"math"
	"sort"
)

// AdaptiveThresholds holds corpus-size-adapted score thresholds for BM25 filtering.
type AdaptiveThresholds struct {
	PromptContext     float64 `json:"prompt_context"`
	ContentSimilarity float64 `json:"content_similarity"`
	Calibrated        bool    `json:"calibrated"`
	CalibrationN      int     `json:"calibration_n"`
}

// BM25Index holds precomputed term frequencies and IDF values for BM25 search.
type BM25Index struct {
	Version    int                 `json:"version"`
	DocCount   int                 `json:"doc_count"`
	AvgDocLen  float64             `json:"avg_doc_len"`
	IDF        map[string]float64  `json:"idf"`
	Docs       []BM25Doc           `json:"docs"`
	Thresholds *AdaptiveThresholds `json:"thresholds,omitempty"`
}

// CurrentBM25Version is the on-disk index format version. Version 2 stores raw
// term counts (STORY-BM25-001); version 0/absent is the old count/|D| format.
// Loaders rebuild any index whose Version differs, including newer ones:
// indexes are derived data, so rebuilding loses nothing.
const CurrentBM25Version = 2

// BM25Doc holds per-document raw term counts and length. TermFreq stores raw
// counts (not count/|D|): Search and FindSimilar apply BM25 length
// normalisation exactly once, via DocLen/AvgDocLen.
type BM25Doc struct {
	ChunkID  string             `json:"chunk_id"`
	TermFreq map[string]float64 `json:"tf"`
	DocLen   int                `json:"doc_len"`
}

const (
	bm25K1 = 1.2  // term frequency saturation
	bm25B  = 0.75 // document length normalization
)

// Chunk is a unit of searchable content.
type Chunk struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	SourcePath string `json:"source_path"`
	Heading    string `json:"heading,omitempty"`
}

// ChunkResult is a search result with score.
type ChunkResult struct {
	Chunk Chunk
	Score float64
}

// BuildBM25Index creates a BM25 index from chunks.
func BuildBM25Index(chunks []Chunk) *BM25Index {
	if len(chunks) == 0 {
		return &BM25Index{Version: CurrentBM25Version, IDF: map[string]float64{}}
	}

	idx := &BM25Index{Version: CurrentBM25Version, DocCount: len(chunks)}

	totalLen := 0
	docFreq := make(map[string]int)

	for _, chunk := range chunks {
		tokens := tokenize(chunk.Text)
		totalLen += len(tokens)

		tf := make(map[string]float64)
		seen := make(map[string]bool)
		for _, token := range tokens {
			tf[token]++
			if !seen[token] {
				docFreq[token]++
				seen[token] = true
			}
		}

		idx.Docs = append(idx.Docs, BM25Doc{
			ChunkID:  chunk.ID,
			TermFreq: tf,
			DocLen:   len(tokens),
		})
	}
	idx.AvgDocLen = float64(totalLen) / float64(len(chunks))

	idx.IDF = make(map[string]float64)
	for term, df := range docFreq {
		idx.IDF[term] = math.Log((float64(idx.DocCount)-float64(df)+0.5)/(float64(df)+0.5) + 1)
	}

	idx.Thresholds = computeAdaptiveThresholds(idx.DocCount)

	return idx
}

// Threshold scale (STORY-BM25-001). Scores are standard BM25 on raw counts, so a
// single query term contributes at most about idf(term) for an average-length
// doc (idf <= maxIDF(N), e.g. 3.5 at N=50, 5.9 at N=550). Thresholds therefore
// scale with maxIDF(N) via computeAdaptiveThresholds, anchored at the
// reference corpus size.
//
//   - basePromptContext (3.0, ~0.86 x maxIDF(50)): two distinctive terms clear
//     it even in a 200-word memory inside a corpus of ~60-word memories (each
//     term then scores ~0.5 x idf, so two df=1 terms give ~1.0 x maxIDF).
//     One common word ("update", df 10-15%, idf ~1.8-2.3, ~2.3 even with
//     three mentions in a long memory) stays below.
//   - baseContentSimilarity (3.0): FindSimilar sums up to 8 distinctive terms,
//     so related motes typically score 3-35 on the golden fixture (p10 = 3.2);
//     3.0 keeps ~90% of related pairs. Calibration (SetCalibration) refines it
//     from observed scores.
//   - Floors are 15% of base, as before, so tiny corpora keep a non-zero bar.
const (
	basePromptContext      = 3.0
	baseContentSimilarity  = 3.0
	referenceCorpusSize    = 50
	floorPromptContext     = 0.45
	floorContentSimilarity = 0.45
	ceilingMultiplier      = 3.0
)

// linkingMarginOverMaxIDF scales the auto-link threshold (linking.min_score):
// a single shared term scores at most about maxIDF(N) in an average-length
// memory, so a bar slightly above maxIDF(N) blocks one incidental word at any
// corpus size while still letting a few shared terms link in a tiny project
// (a fixed 6.0 blocked every link below ~10 motes, where maxIDF is ~1-2).
const linkingMarginOverMaxIDF = 1.1

// maxIDF returns the maximum possible IDF for a corpus of size n
// (the IDF of a term appearing in exactly 1 document).
func maxIDF(n int) float64 {
	if n <= 0 {
		return 0
	}
	return math.Log((float64(n)-0.5)/1.5 + 1)
}

// LinkingThreshold returns the auto-link score bar for a corpus of n motes:
// just above the best single-term score, maxIDF(n).
func LinkingThreshold(n int) float64 {
	return linkingMarginOverMaxIDF * maxIDF(n)
}

// computeAdaptiveThresholds scales BM25 thresholds proportionally to corpus size.
func computeAdaptiveThresholds(docCount int) *AdaptiveThresholds {
	if docCount <= 0 {
		return &AdaptiveThresholds{
			PromptContext:     floorPromptContext,
			ContentSimilarity: floorContentSimilarity,
		}
	}
	refIDF := maxIDF(referenceCorpusSize)
	curIDF := maxIDF(docCount)
	ratio := curIDF / refIDF

	pc := clampThreshold(basePromptContext*ratio, floorPromptContext, basePromptContext*ceilingMultiplier)
	cs := clampThreshold(baseContentSimilarity*ratio, floorContentSimilarity, baseContentSimilarity*ceilingMultiplier)

	return &AdaptiveThresholds{
		PromptContext:     pc,
		ContentSimilarity: cs,
	}
}

func clampThreshold(val, floor, ceiling float64) float64 {
	if val < floor {
		return floor
	}
	if val > ceiling {
		return ceiling
	}
	return val
}

// ThresholdFor returns the adaptive threshold for a given usage.
// Falls back to hardcoded defaults when Thresholds is nil.
func (idx *BM25Index) ThresholdFor(usage string) float64 {
	if usage == "linking" {
		return LinkingThreshold(idx.DocCount)
	}
	if idx.Thresholds == nil {
		switch usage {
		case "prompt_context":
			return basePromptContext
		case "content_similarity":
			return baseContentSimilarity
		default:
			return 1.0
		}
	}
	if usage == "linking" {
		return LinkingThreshold(idx.DocCount)
	}
	switch usage {
	case "prompt_context":
		return idx.Thresholds.PromptContext
	case "content_similarity":
		return idx.Thresholds.ContentSimilarity
	default:
		return 1.0
	}
}

// SetCalibration computes percentile-based thresholds from observed scores.
// Uses p75 for prompt_context and p50 for content_similarity.
func (idx *BM25Index) SetCalibration(scores []float64) {
	if len(scores) == 0 {
		return
	}
	sort.Float64s(scores)

	p50 := percentile(scores, 0.50)
	p75 := percentile(scores, 0.75)

	if idx.Thresholds == nil {
		idx.Thresholds = computeAdaptiveThresholds(idx.DocCount)
	}

	// Only override if calibration produces meaningful values
	if p75 > 0 {
		idx.Thresholds.PromptContext = clampThreshold(p75, floorPromptContext, basePromptContext*ceilingMultiplier)
	}
	if p50 > 0 {
		idx.Thresholds.ContentSimilarity = clampThreshold(p50, floorContentSimilarity, baseContentSimilarity*ceilingMultiplier)
	}
	idx.Thresholds.Calibrated = true
	idx.Thresholds.CalibrationN = len(scores)
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := p * float64(len(sorted)-1)
	lower := int(math.Floor(idx))
	upper := int(math.Ceil(idx))
	if lower == upper || upper >= len(sorted) {
		return sorted[lower]
	}
	frac := idx - float64(lower)
	return sorted[lower]*(1-frac) + sorted[upper]*frac
}

// Search finds the topK most relevant chunks for a query.
func (idx *BM25Index) Search(query string, topK int) []ChunkResult {
	if idx.DocCount == 0 {
		return nil
	}

	queryTerms := tokenize(query)
	scores := make([]float64, len(idx.Docs))

	for _, term := range queryTerms {
		idf, exists := idx.IDF[term]
		if !exists {
			continue
		}
		for i, doc := range idx.Docs {
			tf := doc.TermFreq[term]
			if tf == 0 {
				continue
			}
			numerator := tf * (bm25K1 + 1)
			denominator := tf + bm25K1*(1-bm25B+bm25B*float64(doc.DocLen)/idx.AvgDocLen)
			scores[i] += idf * (numerator / denominator)
		}
	}

	return topKResults(scores, idx.Docs, topK)
}

// SimilarResult represents a document similar to a query document.
type SimilarResult struct {
	DocID string
	Score float64
}

// FindSimilar finds documents most similar to the given docID using its top distinctive terms.
// It extracts the top maxTerms terms by TF×IDF from the source document and queries the index.
// Returns up to topK results above minScore, excluding the source document.
func (idx *BM25Index) FindSimilar(docID string, topK int, minScore float64, maxTerms int) []SimilarResult {
	if idx.DocCount == 0 {
		return nil
	}

	// Find the source document
	var srcDoc *BM25Doc
	var srcIdx int
	for i := range idx.Docs {
		if idx.Docs[i].ChunkID == docID {
			srcDoc = &idx.Docs[i]
			srcIdx = i
			break
		}
	}
	if srcDoc == nil {
		return nil
	}

	// Extract top terms by TF × IDF
	queryTerms := idx.distinctiveTerms(srcDoc, maxTerms)
	if len(queryTerms) == 0 {
		return nil
	}

	// Score all other docs using these terms as a BM25 query
	scores := make([]float64, len(idx.Docs))
	for _, term := range queryTerms {
		idf, exists := idx.IDF[term]
		if !exists {
			continue
		}
		for i, doc := range idx.Docs {
			if i == srcIdx {
				continue
			}
			tf := doc.TermFreq[term]
			if tf == 0 {
				continue
			}
			numerator := tf * (bm25K1 + 1)
			denominator := tf + bm25K1*(1-bm25B+bm25B*float64(doc.DocLen)/idx.AvgDocLen)
			scores[i] += idf * (numerator / denominator)
		}
	}

	// Collect results above minScore
	type scored struct {
		idx   int
		score float64
	}
	var items []scored
	for i, s := range scores {
		if i != srcIdx && s >= minScore {
			items = append(items, scored{idx: i, score: s})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].score > items[j].score
	})
	if len(items) > topK {
		items = items[:topK]
	}

	results := make([]SimilarResult, len(items))
	for i, item := range items {
		results[i] = SimilarResult{
			DocID: idx.Docs[item.idx].ChunkID,
			Score: item.score,
		}
	}
	return results
}

// DistinctiveTerms returns the top N distinctive terms from a document identified by ChunkID.
// Returns nil if the document is not found.
func (idx *BM25Index) DistinctiveTerms(docID string, n int) []string {
	for i := range idx.Docs {
		if idx.Docs[i].ChunkID == docID {
			return idx.distinctiveTerms(&idx.Docs[i], n)
		}
	}
	return nil
}

// distinctiveTerms returns the top N terms from a document ranked by TF × IDF.
func (idx *BM25Index) distinctiveTerms(doc *BM25Doc, n int) []string {
	type termScore struct {
		term  string
		score float64
	}
	var items []termScore
	for term, tf := range doc.TermFreq {
		idf, ok := idx.IDF[term]
		if !ok {
			continue
		}
		items = append(items, termScore{term: term, score: tf * idf})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].score > items[j].score
	})
	if len(items) > n {
		items = items[:n]
	}
	terms := make([]string, len(items))
	for i, item := range items {
		terms[i] = item.term
	}
	return terms
}

func topKResults(scores []float64, docs []BM25Doc, topK int) []ChunkResult {
	type scored struct {
		idx   int
		score float64
	}

	var items []scored
	for i, s := range scores {
		if s > 0 {
			items = append(items, scored{idx: i, score: s})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].score > items[j].score
	})

	if len(items) > topK {
		items = items[:topK]
	}

	result := make([]ChunkResult, len(items))
	for i, item := range items {
		result[i] = ChunkResult{
			Chunk: Chunk{ID: docs[item.idx].ChunkID},
			Score: item.score,
		}
	}
	return result
}
