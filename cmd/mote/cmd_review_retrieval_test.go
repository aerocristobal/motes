// SPDX-License-Identifier: MIT
//
// Review-fix regressions: STORY-HARD-002 (empty store JSON), STORY-TAG-001
// (matched tags from freshly loaded motes), STORY-BM25-002 (persist failure).
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"motes/internal/core"
	"motes/internal/strata"
)

// Empty store: `search --json` must still emit valid JSON.
func TestRunSearch_EmptyStoreJSONValid(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	stdout := runSearchJSON(t, "foo")
	var out SearchOutput
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("invalid JSON %q: %v", stdout, err)
	}
	if out.Query != "foo" || len(out.Results) != 0 {
		t.Errorf("unexpected output: %+v", out)
	}
}

// Context/prime build idx via BuildInMemory over local+global motes, so tags of
// motes added after the last Rebuild (and global motes) are credited.
func TestMatchedTagsFor_FreshAndGlobalTags(t *testing.T) {
	motes := []*core.Mote{
		{ID: "local-1", Tags: []string{"read_cache"}},
		{ID: "global-1", Tags: []string{"gtag"}},
	}
	idx := core.NewIndexManager(t.TempDir()).BuildInMemory(motes)
	got := matchedTagsFor("please check read_cache and gtag", idx)
	want := []string{"read_cache", "gtag"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := matchedTagsFor("please", idx); len(got) != 0 {
		t.Fatalf("ordinary word credited: %v", got)
	}
	if idx.TagStats["read_cache"] != 1 || idx.TagStats["gtag"] != 1 {
		t.Errorf("counts not derived from loaded motes: %v", idx.TagStats)
	}
}

// A stale-version index whose persist step fails still yields the in-memory index.
func TestLoadMoteBM25_StaleIndexPersistFailureReturnsIndex(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)
	if _, err := mm.Create("decision", "alpha retrieval note", core.CreateOpts{}); err != nil {
		t.Fatal(err)
	}
	stale, _ := json.Marshal(&strata.BM25Index{Version: strata.CurrentBM25Version - 1})
	if err := core.NewMoteBM25Manager(root).SaveRaw(stale); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(root, 0o755) }()
	if f, err := os.Create(filepath.Join(root, "probe")); err == nil {
		_ = f.Close()
		t.Skip("directory still writable")
	}
	var idx *strata.BM25Index
	var lerr error
	_, stderr := captureBothStreams(t, func() { idx, lerr = loadMoteBM25(root) })
	if lerr != nil || idx == nil {
		t.Fatalf("want in-memory index, got idx=%v err=%v", idx, lerr)
	}
	if idx.DocCount != 1 {
		t.Errorf("DocCount = %d, want 1", idx.DocCount)
	}
	if !strings.Contains(stderr, "warning") {
		t.Errorf("expected stderr warning, got %q", stderr)
	}
}
