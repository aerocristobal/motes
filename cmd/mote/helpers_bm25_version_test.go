// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motes/internal/core"
	"motes/internal/strata"
)

// legacyMoteBM25JSON is an index as written before STORY-BM25-002: no "version"
// field, normalised term frequencies.
const legacyMoteBM25JSON = `{"doc_count":1,"avg_doc_len":4,"idf":{"alpha":0.1},"docs":[{"chunk_id":"old","tf":{"alpha":0.25},"doc_len":4}]}`

// setupBM25VersionTest creates a project root with nLocal local motes and
// nGlobal global motes. HOME and MOTE_GLOBAL_ROOT point into t.TempDir().
func setupBM25VersionTest(t *testing.T, nLocal, nGlobal int) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("MOTE_GLOBAL_ROOT", filepath.Join(tmp, "global"))
	root := filepath.Join(tmp, "project", ".memory")
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := core.SaveConfig(root, core.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	mm := core.NewMoteManager(root)
	for i := 0; i < nLocal; i++ {
		if _, err := mm.Create("lesson", fmt.Sprintf("local lesson %d", i), core.CreateOpts{Local: true, Body: "local body alpha", Quiet: true}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < nGlobal; i++ {
		if _, err := mm.Create("lesson", fmt.Sprintf("global lesson %d", i), core.CreateOpts{Body: "global body beta", Quiet: true}); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func writeRawMoteBM25(t *testing.T, root, content string) string {
	t.Helper()
	path := core.NewMoteBM25Manager(root).Path()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readMoteBM25File(t *testing.T, path string) strata.BM25Index {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var idx strata.BM25Index
	if err := json.Unmarshal(data, &idx); err != nil {
		t.Fatal(err)
	}
	return idx
}

// Scenario 1: A project index from an older version is rebuilt on first search.
func TestLoadMoteBM25_LegacyIndexRebuilt(t *testing.T) {
	root := setupBM25VersionTest(t, 3, 0)
	path := writeRawMoteBM25(t, root, legacyMoteBM25JSON)

	idx, err := loadMoteBM25(root)
	if err != nil {
		t.Fatal(err)
	}
	if idx.Version != strata.CurrentBM25Version || idx.DocCount != 3 {
		t.Errorf("returned index version=%d docs=%d, want %d/3", idx.Version, idx.DocCount, strata.CurrentBM25Version)
	}
	if got := idx.Search("alpha", 5); len(got) == 0 {
		t.Error("rebuilt index returned no hits for a term present in every mote")
	} else if got[0].Score < 0.1 {
		t.Errorf("score %v looks like old normalised scale", got[0].Score)
	}
	persisted := readMoteBM25File(t, path)
	if persisted.Version != strata.CurrentBM25Version || persisted.DocCount != 3 {
		t.Errorf("persisted version=%d docs=%d, want %d/3", persisted.Version, persisted.DocCount, strata.CurrentBM25Version)
	}
}

// Scenario 3: An index at the current version is not rebuilt.
func TestLoadMoteBM25_CurrentIndexNotRewritten(t *testing.T) {
	root := setupBM25VersionTest(t, 3, 0)
	// A current-version index that deliberately differs from the nodes on
	// disk: if it were rebuilt, DocCount would become 3.
	path := core.NewMoteBM25Manager(root).Path()
	data, err := json.Marshal(strata.BuildBM25Index([]strata.Chunk{{ID: "only", Text: "alpha"}}))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	idx, err := loadMoteBM25(root)
	if err != nil {
		t.Fatal(err)
	}
	if idx.DocCount != 1 {
		t.Errorf("DocCount = %d, want 1 (used as-is)", idx.DocCount)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(data) {
		t.Error("current index bytes changed")
	}
	if st, _ := os.Stat(path); time.Since(st.ModTime()) < 30*time.Minute {
		t.Error("current index was rewritten (mtime changed)")
	}
}

// Scenario 6: An index from a newer version is rebuilt rather than misread.
func TestLoadMoteBM25_FutureVersionRebuilt(t *testing.T) {
	root := setupBM25VersionTest(t, 3, 0)
	path := writeRawMoteBM25(t, root, `{"version":99,"doc_count":1,"avg_doc_len":4,"idf":{"alpha":0.1},"docs":[{"chunk_id":"old","tf":{"alpha":9},"doc_len":4}]}`)

	idx, err := loadMoteBM25(root)
	if err != nil {
		t.Fatal(err)
	}
	if idx.Version != strata.CurrentBM25Version || idx.DocCount != 3 {
		t.Errorf("version=%d docs=%d, want %d/3", idx.Version, idx.DocCount, strata.CurrentBM25Version)
	}
	if persisted := readMoteBM25File(t, path); persisted.Version != strata.CurrentBM25Version {
		t.Errorf("persisted version = %d, want %d", persisted.Version, strata.CurrentBM25Version)
	}
}

// Automatic rebuild must cover global motes too (Scenario 5, load path).
func TestLoadMoteBM25_AutoRebuildIncludesGlobalMotes(t *testing.T) {
	root := setupBM25VersionTest(t, 4, 2)
	writeRawMoteBM25(t, root, legacyMoteBM25JSON)

	idx, err := loadMoteBM25(root)
	if err != nil {
		t.Fatal(err)
	}
	if idx.DocCount != 6 {
		t.Errorf("DocCount = %d, want 6 (4 local + 2 global)", idx.DocCount)
	}
}

// An explicit below-scale value is not migrated by LoadConfig, and the doctor
// advisory still flags it.
func TestDoctor_FlagsExplicitLowValueAfterConfigMigration(t *testing.T) {
	root := setupBM25VersionTest(t, 0, 0)
	cfgPath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("linking:\n    min_score: 0.5\ndream:\n    pre_scan:\n        content_similarity:\n            min_score: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := core.LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Linking.MinScore != 0.5 {
		t.Errorf("linking.min_score = %v, want 0.5 untouched", cfg.Linking.MinScore)
	}
	if cfg.Dream.PreScan.ContentSimilarity.MinScore != core.DefaultContentSimilarityMinScore {
		t.Errorf("old-default value should have migrated, got %v", cfg.Dream.PreScan.ContentSimilarity.MinScore)
	}
	adv := bm25OverrideAdvisories([]string{cfgPath})
	if len(adv) != 1 || !strings.Contains(adv[0], "linking.min_score") {
		t.Errorf("advisories = %v, want exactly one for linking.min_score", adv)
	}
}

// loadMoteBM25 keeps its pre-existing contract for absent and corrupt files.
func TestLoadMoteBM25_MissingAndCorrupt(t *testing.T) {
	root := setupBM25VersionTest(t, 1, 0)
	if idx, err := loadMoteBM25(root); idx != nil || err != nil {
		t.Errorf("missing file: got %v, %v; want nil, nil", idx, err)
	}
	writeRawMoteBM25(t, root, "{not json")
	if _, err := loadMoteBM25(root); err == nil {
		t.Error("corrupt file: expected error")
	}
}

// Scenario 5: Rebuilding the project index keeps global memories searchable.
func TestIndexRebuild_IncludesGlobalMotes(t *testing.T) {
	root := setupBM25VersionTest(t, 10, 5)
	t.Chdir(filepath.Dir(root))

	if err := runIndexRebuild(nil, nil); err != nil {
		t.Fatalf("runIndexRebuild: %v", err)
	}
	idx := readMoteBM25File(t, core.NewMoteBM25Manager(root).Path())
	if idx.DocCount != 15 {
		t.Errorf("DocCount = %d, want 15 (10 local + 5 global)", idx.DocCount)
	}
	if idx.Version != strata.CurrentBM25Version {
		t.Errorf("Version = %d, want %d", idx.Version, strata.CurrentBM25Version)
	}
}
