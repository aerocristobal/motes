// SPDX-License-Identifier: MIT
// STORY-ACCS-001 (review finding 11): context injected by `mote prompt-context`
// is not a read, so it is recorded as primed and never raises AccessCount.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motes/internal/core"
)

func TestPromptContext_InjectedMotesAreRecordedAsPrimedNotReads(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, ".memory")
	setupTestMemory(t, root)
	mm := core.NewMoteManager(root)
	if _, err := mm.Create("decision", "BM25 scoring algorithm choice", core.CreateOpts{
		Tags: []string{"scoring", "search"},
		Body: "We chose BM25 for full-text search scoring because it handles term frequency saturation well. BM25 scoring search algorithm.",
	}); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Index rebuild performance", "Database options explored", "Go as implementation language", "YAML frontmatter parsing gotchas"} {
		if _, err := mm.Create("lesson", title, core.CreateOpts{Tags: []string{"misc"}, Body: "Unrelated body text for " + title + "."}); err != nil {
			t.Fatal(err)
		}
	}
	motes, _ := mm.ReadAllParallel()
	if err := rebuildMoteBM25(root, motes); err != nil {
		t.Fatal(err)
	}

	old := os.Stdin
	defer func() { os.Stdin = old }()
	r, w, _ := os.Pipe()
	_, _ = w.Write([]byte(`{"prompt": "improve the BM25 scoring algorithm for search results"}`))
	_ = w.Close()
	os.Stdin = r

	oldOut := os.Stdout
	_, outW, _ := os.Pipe()
	os.Stdout = outW
	origDir, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer func() { _ = os.Chdir(origDir) }()

	err := runPromptContext(nil, nil)
	_ = outW.Close()
	os.Stdout = oldOut
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(root, ".access_batch.jsonl"))
	if err != nil {
		t.Fatalf("expected the surfaced motes to be recorded: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for _, line := range lines {
		if !strings.Contains(line, `"primed":true`) {
			t.Errorf("surfaced mote recorded as a real read: %s", line)
		}
	}
	if err := mm.FlushAccessBatch(); err != nil {
		t.Fatal(err)
	}
	all, _ := core.NewMoteManager(root).ReadAllParallel()
	for _, m := range all {
		if m.AccessCount != 0 {
			t.Errorf("%s AccessCount = %d, want 0 for injected context", m.ID, m.AccessCount)
		}
	}
}
