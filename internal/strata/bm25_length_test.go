// SPDX-License-Identifier: MIT
package strata

import (
	"fmt"
	"strings"
	"testing"
)

// STORY-BM25-001: BM25 length normalisation must be applied exactly once.
// These tests use synthetic corpora with a deterministic vocabulary.

// fillerWords returns n deterministic pseudo-random tokens drawn from a
// 400-word vocabulary ("fw000".."fw399"), seeded so corpora are reproducible.
func fillerWords(seed, n int) []string {
	out := make([]string, n)
	x := uint32(seed*2654435761 + 1)
	for i := range out {
		x = x*1664525 + 1013904223
		out[i] = fmt.Sprintf("fw%03d", (x>>8)%400)
	}
	return out
}

// synthDoc builds a document of exactly n tokens: the given terms (each
// repeated per terms[term]) padded with filler tokens.
func synthDoc(seed, n int, terms map[string]int) string {
	var words []string
	for term, c := range terms {
		for i := 0; i < c; i++ {
			words = append(words, term)
		}
	}
	words = append(words, fillerWords(seed, n-len(words))...)
	return strings.Join(words, " ")
}

// fillerCorpus returns count chunks of ~100 tokens each (the corpus average),
// IDs "f0".."fN".
func fillerCorpus(count int) []Chunk {
	chunks := make([]Chunk, count)
	for i := range chunks {
		chunks[i] = Chunk{ID: fmt.Sprintf("f%d", i), Text: synthDoc(i+1, 100, nil)}
	}
	return chunks
}

func scoreOf(results []ChunkResult, id string) float64 {
	for _, r := range results {
		if r.Chunk.ID == id {
			return r.Score
		}
	}
	return 0
}

func TestBuildBM25Index_StoresRawTermCounts(t *testing.T) {
	idx := BuildBM25Index([]Chunk{
		{ID: "a", Text: "zebrafish zebrafish zebrafish spawning protocol"},
		{ID: "b", Text: "protocol review"},
	})
	a := idx.Docs[0]
	if a.TermFreq["zebrafish"] != 3 {
		t.Errorf("tf[zebrafish] = %v, want raw count 3", a.TermFreq["zebrafish"])
	}
	if a.TermFreq["spawning"] != 1 {
		t.Errorf("tf[spawning] = %v, want raw count 1", a.TermFreq["spawning"])
	}
	if a.DocLen != 5 {
		t.Errorf("DocLen = %d, want 5", a.DocLen)
	}
}

// Scenario 1: a 200-token doc with one mention scores at least 40% of a
// 20-token doc with one mention. Standard BM25 (k1=1.2, b=0.75) gives ~0.48
// when the corpus average is ~100 tokens; the old double normalisation
// gave ~0.04.
func TestSearch_LongDocNotQuadraticallyPenalised(t *testing.T) {
	chunks := fillerCorpus(40)
	chunks = append(chunks,
		Chunk{ID: "short", Text: synthDoc(901, 20, map[string]int{"zebrafish": 1})},
		Chunk{ID: "long", Text: synthDoc(902, 200, map[string]int{"zebrafish": 1})},
	)
	idx := BuildBM25Index(chunks)
	res := idx.Search("zebrafish", 5)
	short, long := scoreOf(res, "short"), scoreOf(res, "long")
	if short == 0 || long == 0 {
		t.Fatalf("expected both docs to match, got short=%v long=%v", short, long)
	}
	if ratio := long / short; ratio < 0.40 {
		t.Errorf("long/short score ratio = %.3f (long=%.3f short=%.3f), want >= 0.40", ratio, long, short)
	}
	if long >= short {
		t.Errorf("a longer doc with the same single mention should not outscore the shorter one: long=%.3f short=%.3f", long, short)
	}
}

// Scenario 2: more mentions rank higher among equal-length docs.
func TestSearch_MoreMentionsRankHigher(t *testing.T) {
	chunks := fillerCorpus(30)
	chunks = append(chunks,
		Chunk{ID: "once", Text: synthDoc(911, 200, map[string]int{"zebrafish": 1})},
		Chunk{ID: "five", Text: synthDoc(912, 200, map[string]int{"zebrafish": 5})},
	)
	res := BuildBM25Index(chunks).Search("zebrafish", 5)
	if len(res) < 2 || res[0].Chunk.ID != "five" || res[1].Chunk.ID != "once" {
		t.Fatalf("want five then once, got %+v", res)
	}
}

// Scenario 7: unknown query terms return nothing.
func TestSearch_UnknownTermsReturnEmpty(t *testing.T) {
	idx := BuildBM25Index(fillerCorpus(20))
	if res := idx.Search("qwxzv", 5); len(res) != 0 {
		t.Errorf("expected no results, got %+v", res)
	}
}

// FindSimilar: with the adaptive content_similarity threshold, a near
// duplicate long doc is found and an unrelated doc is not.
func TestFindSimilar_ThresholdRecalibrated(t *testing.T) {
	topic := map[string]int{"zebrafish": 3, "spawning": 3, "hatchery": 2, "incubation": 2}
	chunks := fillerCorpus(60)
	chunks = append(chunks,
		Chunk{ID: "src", Text: synthDoc(921, 200, topic)},
		Chunk{ID: "twin", Text: synthDoc(922, 200, topic)},
		Chunk{ID: "other", Text: synthDoc(923, 200, map[string]int{"zebrafish": 1})},
	)
	idx := BuildBM25Index(chunks)
	min := idx.ThresholdFor("content_similarity")
	// maxTerms=4: the 4 topic terms. With 8, four filler words (unique to src) join
	// the query and filler docs that happen to share them clear the threshold.
	res := idx.FindSimilar("src", 5, min, 4)
	var ids []string
	for _, r := range res {
		ids = append(ids, r.DocID)
	}
	if len(ids) == 0 || ids[0] != "twin" {
		t.Fatalf("expected twin first at threshold %.2f, got %v", min, ids)
	}
	for _, id := range ids {
		if id == "other" {
			t.Errorf("single-term overlap doc %q cleared content_similarity threshold %.2f", id, min)
		}
	}
	// Filler docs share no distinctive terms with src and must not clear it.
	for _, id := range ids {
		if strings.HasPrefix(id, "f") {
			t.Errorf("filler doc %q cleared content_similarity threshold %.2f", id, min)
		}
	}
}

// DistinctiveTerms ranks by tf*idf. Storing raw counts instead of count/|D|
// scales every term in a doc by the same constant, so the order is unchanged.
func TestDistinctiveTerms_OrderUnchangedByFix(t *testing.T) {
	chunks := fillerCorpus(30)
	// rare (idf high) x1, mid x4, both distinct from filler vocabulary.
	chunks = append(chunks,
		Chunk{ID: "d", Text: synthDoc(931, 100, map[string]int{"alpha": 4, "omega": 1, "gamma": 2})},
		Chunk{ID: "e", Text: synthDoc(932, 100, map[string]int{"alpha": 1})},
		Chunk{ID: "g", Text: synthDoc(933, 100, map[string]int{"alpha": 1, "gamma": 1})},
	)
	idx := BuildBM25Index(chunks)
	got := idx.DistinctiveTerms("d", 3)
	// tf*idf: alpha 4*ln(1+30.5/3.5)=~9.1, gamma 2*ln(1+31.5/2.5)=~5.2, then omega/filler ties.
	if len(got) < 2 || got[0] != "alpha" || got[1] != "gamma" {
		t.Fatalf("top terms = %v, want alpha then gamma first", got)
	}
}

// promptCorpus builds a 100-doc corpus of ~100-token docs, 15 of which
// contain the common word "update" (15% df), plus the 200-token target doc.
func promptCorpus() []Chunk {
	chunks := make([]Chunk, 0, 101)
	for i := 0; i < 100; i++ {
		terms := map[string]int(nil)
		if i < 15 {
			terms = map[string]int{"update": 1}
		}
		chunks = append(chunks, Chunk{ID: fmt.Sprintf("f%d", i), Text: synthDoc(i+1, 100, terms)})
	}
	return chunks
}

// Scenario 4: two distinctive terms shared with a 200-word memory clear the
// prompt_context threshold.
func TestAdaptiveThresholds_TwoDistinctiveTermsClearPromptContext(t *testing.T) {
	chunks := append(promptCorpus(),
		Chunk{ID: "target", Text: synthDoc(951, 200, map[string]int{"zebrafish": 1, "spawning": 1})},
		// Each term also appears in one other doc so they are distinctive but not unique.
		Chunk{ID: "z1", Text: synthDoc(952, 100, map[string]int{"zebrafish": 1})},
		Chunk{ID: "z2", Text: synthDoc(953, 100, map[string]int{"spawning": 1})},
	)
	idx := BuildBM25Index(chunks)
	res := idx.Search("zebrafish spawning", 3)
	if len(res) == 0 || res[0].Chunk.ID != "target" {
		t.Fatalf("target should rank first, got %+v", res)
	}
	if min := idx.ThresholdFor("prompt_context"); res[0].Score < min {
		t.Errorf("two-term hit scores %.3f, below prompt_context threshold %.3f", res[0].Score, min)
	}
}

// Scenario 5: a single common word never clears prompt_context, even in a
// doc that repeats it.
func TestAdaptiveThresholds_OneCommonTermDoesNotClear(t *testing.T) {
	chunks := append(promptCorpus(),
		Chunk{ID: "target", Text: synthDoc(961, 200, map[string]int{"update": 3})},
	)
	idx := BuildBM25Index(chunks)
	min := idx.ThresholdFor("prompt_context")
	for _, r := range idx.Search("update", 5) {
		if r.Score >= min {
			t.Errorf("doc %s scored %.3f for the single common word, at or above threshold %.3f", r.Chunk.ID, r.Score, min)
		}
	}
}

// Magnitudes quoted in the story (N=551, one rare term, 20/200/600 tokens).
func TestSearch_ScoreMagnitudes_20_200_600(t *testing.T) {
	chunks := fillerCorpus(548)
	chunks = append(chunks,
		Chunk{ID: "t20", Text: synthDoc(971, 20, map[string]int{"zebrafish": 1})},
		Chunk{ID: "t200", Text: synthDoc(972, 200, map[string]int{"zebrafish": 1})},
		Chunk{ID: "t600", Text: synthDoc(973, 600, map[string]int{"zebrafish": 1})},
	)
	idx := BuildBM25Index(chunks)
	res := idx.Search("zebrafish", 5)
	s20, s200, s600 := scoreOf(res, "t20"), scoreOf(res, "t200"), scoreOf(res, "t600")
	t.Logf("N=%d: 20 tok=%.3f 200 tok=%.3f 600 tok=%.3f; prompt_context threshold=%.3f",
		idx.DocCount, s20, s200, s600, idx.ThresholdFor("prompt_context"))
	if !(s20 > s200 && s200 > s600 && s600 > 0) {
		t.Errorf("want monotone decreasing positive scores, got %v %v %v", s20, s200, s600)
	}
	if s600/s20 < 0.15 {
		t.Errorf("600-token doc scores %.3f of the 20-token doc; length penalty is too steep", s600/s20)
	}
}
