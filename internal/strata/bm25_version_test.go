// SPDX-License-Identifier: MIT
package strata

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// legacyBM25JSON is an index as written before STORY-BM25-002: no "version"
// field and term frequencies already divided by document length.
const legacyBM25JSON = `{"doc_count":1,"avg_doc_len":4,"idf":{"alpha":0.1},"docs":[{"chunk_id":"c1","tf":{"alpha":0.25},"doc_len":4}]}`

// setupLegacyCorpus creates corpus "ref" with chunks.jsonl (when withChunks)
// and a legacy bm25.json. It returns the bm25.json path.
func setupLegacyCorpus(t *testing.T, sm *StrataManager, withChunks bool) string {
	t.Helper()
	dir, err := sm.corpusDir("ref")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if withChunks {
		chunks := []Chunk{
			{ID: "c1", Text: "alpha beta gamma delta alpha"},
			{ID: "c2", Text: "epsilon zeta eta theta"},
		}
		if err := sm.writeChunks("ref", chunks); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "bm25.json")
	if err := os.WriteFile(path, []byte(legacyBM25JSON), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readIndexFile(t *testing.T, path string) BM25Index {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var idx BM25Index
	if err := json.Unmarshal(data, &idx); err != nil {
		t.Fatal(err)
	}
	return idx
}

func TestBuildBM25Index_StampsCurrentVersion(t *testing.T) {
	if got := BuildBM25Index([]Chunk{{ID: "a", Text: "hello world"}}).Version; got != CurrentBM25Version {
		t.Errorf("Version = %d, want %d", got, CurrentBM25Version)
	}
	if got := BuildBM25Index(nil).Version; got != CurrentBM25Version {
		t.Errorf("empty index Version = %d, want %d", got, CurrentBM25Version)
	}
}

// Scenario 2: A reference corpus index from an older version is rebuilt on first query.
func TestStrataLoadBM25_LegacyIndexRebuiltFromChunks(t *testing.T) {
	_, sm, _ := setupStrataTest(t)
	path := setupLegacyCorpus(t, sm, true)

	results, err := sm.Query("alpha", "ref", 5)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(results) == 0 || results[0].Chunk.ID != "c1" {
		t.Fatalf("results = %+v, want c1 first", results)
	}
	idx := readIndexFile(t, path)
	if idx.Version != CurrentBM25Version {
		t.Errorf("persisted Version = %d, want %d", idx.Version, CurrentBM25Version)
	}
	if idx.DocCount != 2 {
		t.Errorf("persisted DocCount = %d, want 2 (rebuilt from chunks)", idx.DocCount)
	}
	if got := idx.Docs[0].TermFreq["alpha"]; got != 2 {
		t.Errorf("alpha tf = %v, want raw count 2", got)
	}
}

// Scenario 6 (corpus side): a future version is rebuilt, not trusted.
func TestStrataLoadBM25_FutureIndexRebuilt(t *testing.T) {
	_, sm, _ := setupStrataTest(t)
	path := setupLegacyCorpus(t, sm, true)
	future := strings.Replace(legacyBM25JSON, `{"doc_count"`, `{"version":99,"doc_count"`, 1)
	if err := os.WriteFile(path, []byte(future), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.loadBM25("ref"); err != nil {
		t.Fatalf("loadBM25: %v", err)
	}
	if v := readIndexFile(t, path).Version; v != CurrentBM25Version {
		t.Errorf("Version = %d, want %d", v, CurrentBM25Version)
	}
}

// Scenario 4: An old corpus index with no source chunks is reported, not silently used.
func TestStrataLoadBM25_LegacyIndexWithoutChunksReturnsError(t *testing.T) {
	_, sm, _ := setupStrataTest(t)
	path := setupLegacyCorpus(t, sm, false)

	idx, err := sm.loadBM25("ref")
	if err == nil {
		t.Fatal("expected error for legacy index without chunks")
	}
	if idx != nil {
		t.Error("old index must not be returned for scoring")
	}
	for _, want := range []string{`"ref"`, "mote strata add", "--corpus=ref"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	if !errors.Is(err, ErrReingestRequired) {
		t.Errorf("error should wrap ErrReingestRequired: %v", err)
	}
	if _, qerr := sm.Query("alpha", "ref", 5); qerr == nil {
		t.Error("Query must surface the error, not return empty results")
	}
	if got, _ := os.ReadFile(path); string(got) != legacyBM25JSON {
		t.Error("legacy file must not be modified when it cannot be rebuilt")
	}
}

// QueryAll must not hide a corpus that needs re-ingesting behind "no results".
func TestStrataQueryAll_ReportsCorpusNeedingReingest(t *testing.T) {
	_, sm, _ := setupStrataTest(t)
	setupLegacyCorpus(t, sm, false)
	if err := sm.writeManifest("ref", CorpusManifest{Name: "ref"}); err != nil {
		t.Fatal(err)
	}
	results, err := sm.QueryAll("alpha", 5)
	if err == nil || !errors.Is(err, ErrReingestRequired) {
		t.Fatalf("QueryAll err = %v, want ErrReingestRequired", err)
	}
	if len(results) != 0 {
		t.Errorf("results = %v, want none", results)
	}
}

// Missing and corrupt index files keep returning errors (never a silent rebuild).
func TestStrataLoadBM25_MissingAndCorruptFile(t *testing.T) {
	_, sm, _ := setupStrataTest(t)
	path := setupLegacyCorpus(t, sm, true)
	if err := os.WriteFile(path, []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.loadBM25("ref"); err == nil {
		t.Error("corrupt index: expected error")
	}
	if _, err := sm.loadBM25("nonexistent"); err == nil {
		t.Error("missing index: expected error")
	}
}

// Scenario 3 (corpus side): a current index is used as-is.
func TestStrataLoadBM25_CurrentIndexNotRewritten(t *testing.T) {
	_, sm, _ := setupStrataTest(t)
	setupLegacyCorpus(t, sm, true)
	dir, _ := sm.corpusDir("ref")
	path := filepath.Join(dir, "bm25.json")
	if err := sm.writeBM25("ref", BuildBM25Index([]Chunk{{ID: "c1", Text: "alpha"}})); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)

	idx, err := sm.loadBM25("ref")
	if err != nil {
		t.Fatal(err)
	}
	if idx.DocCount != 1 {
		t.Errorf("DocCount = %d, want 1 (index used as-is, not rebuilt from 2 chunks)", idx.DocCount)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("current index bytes changed")
	}
	st, _ := os.Stat(path)
	if time.Since(st.ModTime()) < 30*time.Minute {
		t.Error("current index was rewritten (mtime changed)")
	}
}
