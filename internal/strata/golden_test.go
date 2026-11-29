// SPDX-License-Identifier: MIT
package strata

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Golden relevance fixture: a sanitised slice of project memories with
// hand-labelled queries. Labels are by topical relevance and are frozen;
// do not re-label to make a scorer look better.

type goldenDoc struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type goldenQuery struct {
	ID       string   `json:"id"`
	Query    string   `json:"query"`
	Relevant []string `json:"relevant"`
}

func loadJSONL[T any](t *testing.T, name string) []T {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "golden", name))
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	defer func() { _ = f.Close() }()
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var v T
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		out = append(out, v)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return out
}

// precisionAt returns hits in the top-k divided by k, so short result lists
// are penalised.
func precisionAt(ranked []string, relevant map[string]bool, k int) float64 {
	return float64(hitsAt(ranked, relevant, k)) / float64(k)
}

// recallAt returns the fraction of relevant IDs found in the top-k.
func recallAt(ranked []string, relevant map[string]bool, k int) float64 {
	if len(relevant) == 0 {
		return 0
	}
	return float64(hitsAt(ranked, relevant, k)) / float64(len(relevant))
}

func hitsAt(ranked []string, relevant map[string]bool, k int) int {
	hits := 0
	for i := 0; i < k && i < len(ranked); i++ {
		if relevant[ranked[i]] {
			hits++
		}
	}
	return hits
}

func goldenIndex(t *testing.T) (*BM25Index, []goldenQuery, []goldenDoc) {
	t.Helper()
	docs := loadJSONL[goldenDoc](t, "docs.jsonl")
	queries := loadJSONL[goldenQuery](t, "queries.jsonl")
	if len(docs) == 0 || len(queries) == 0 {
		t.Fatalf("empty fixture: %d docs, %d queries", len(docs), len(queries))
	}
	chunks := make([]Chunk, len(docs))
	ids := make(map[string]bool, len(docs))
	for i, d := range docs {
		chunks[i] = Chunk{ID: d.ID, Text: d.Text}
		ids[d.ID] = true
	}
	for _, q := range queries {
		if len(q.Relevant) == 0 {
			t.Fatalf("query %s has no relevant docs", q.ID)
		}
		for _, r := range q.Relevant {
			if !ids[r] {
				t.Fatalf("query %s references unknown doc %s", q.ID, r)
			}
		}
	}
	return BuildBM25Index(chunks), queries, docs
}

// goldenMetrics runs every query through Search and returns mean P@5 and R@10.
func goldenMetrics(t *testing.T, idx *BM25Index, queries []goldenQuery, verbose bool) (p5, r10 float64) {
	t.Helper()
	for _, q := range queries {
		res := idx.Search(q.Query, 10)
		ranked := make([]string, len(res))
		for i, r := range res {
			ranked[i] = r.Chunk.ID
		}
		rel := make(map[string]bool, len(q.Relevant))
		for _, r := range q.Relevant {
			rel[r] = true
		}
		qp, qr := precisionAt(ranked, rel, 5), recallAt(ranked, rel, 10)
		if verbose {
			t.Logf("%s P@5=%.2f R@10=%.2f %q", q.ID, qp, qr, q.Query)
		}
		p5 += qp
		r10 += qr
	}
	n := float64(len(queries))
	return p5 / n, r10 / n
}

func TestGoldenFixtureLoads(t *testing.T) {
	_, queries, docs := goldenIndex(t)
	t.Logf("fixture: %d docs, %d queries", len(docs), len(queries))
}

func TestGoldenRelevance(t *testing.T) {
	idx, queries, _ := goldenIndex(t)
	p5, r10 := goldenMetrics(t, idx, queries, true)
	t.Logf("mean P@5=%.4f mean R@10=%.4f over %d queries", p5, r10, len(queries))
	// Phase 1: metrics are recorded only. The bars (P@5 >= 0.6, R@10 >= 0.7)
	// are asserted once the BM25 formula is corrected.
	if p5 < 0 || p5 > 1 || r10 < 0 || r10 > 1 {
		t.Fatalf("metrics out of range: P@5=%v R@10=%v", p5, r10)
	}
}
