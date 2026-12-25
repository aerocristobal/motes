// SPDX-License-Identifier: MIT
package eval

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"motes/internal/core"
	"motes/internal/strata"
)

// TestLiveRetrieval reports retrieval quality on a real store. It is skipped
// unless MOTE_EVAL_ROOT (a .memory directory) and MOTE_EVAL_SET (JSONL of Case)
// are set; query sets quote private memory, so they are not committed.
func TestLiveRetrieval(t *testing.T) {
	root, set := os.Getenv("MOTE_EVAL_ROOT"), os.Getenv("MOTE_EVAL_SET")
	if root == "" || set == "" {
		t.Skip("set MOTE_EVAL_ROOT and MOTE_EVAL_SET to run")
	}
	cases := readCases(t, set)
	motes, err := core.NewMoteManager(root).ReadAllWithGlobal()
	if err != nil {
		t.Fatal(err)
	}
	present := make(map[string]bool, len(motes))
	for _, m := range motes {
		present[m.ID] = true
	}
	for _, c := range cases {
		for _, id := range c.Relevant {
			if !present[id] {
				t.Fatalf("query %q: relevant mote %s is not in the store", c.Query, id)
			}
		}
	}

	t.Logf("searchable motes: %d", len(motes))
	report(t, "bm25", cases, bm25Ranker(motes))
}

func bm25Ranker(motes []*core.Mote) Ranker {
	chunks := make([]strata.Chunk, len(motes))
	for i, m := range motes {
		chunks[i] = strata.Chunk{ID: m.ID, Text: m.Title + " " + m.Body}
	}
	idx := strata.BuildBM25Index(chunks)
	return func(q string) []string {
		var ids []string
		for _, r := range idx.Search(q, 5) {
			ids = append(ids, r.Chunk.ID)
		}
		return ids
	}
}

func report(t *testing.T, name string, cases []Case, rank Ranker) {
	t.Helper()
	byKind := map[string][]Case{"total": cases}
	for _, c := range cases {
		byKind[c.Kind] = append(byKind[c.Kind], c)
	}
	for _, kind := range []string{"total", "keyword", "paraphrase"} {
		m := Evaluate(byKind[kind], rank, 5)
		t.Logf("%-20s %-10s n=%-3d recall@5=%.3f mrr=%.3f", name, kind, m.N, m.RecallK, m.MRR)
	}
}

func readCases(t *testing.T, path string) []Case {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var cases []Case
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var c Case
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		cases = append(cases, c)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return cases
}
