// SPDX-License-Identifier: MIT
// STORY-HOOK-001 regression: explicit `mote session-end` (no --hook) keeps its
// full routine, and writes only to the io.Writer it is given.
package main

import (
	"bytes"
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

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

func runExplicitSessionEnd(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	if err := runSessionEndInner(&buf); err != nil {
		t.Fatalf("runSessionEndInner: %v", err)
	}
	return buf.String()
}

func setFlag(t *testing.T, flag *bool, v bool) {
	t.Helper()
	old := *flag
	*flag = v
	t.Cleanup(func() { *flag = old })
}

func readAllMotes(t *testing.T, root string) []*core.Mote {
	t.Helper()
	all, err := core.NewMoteManager(root).ReadAllParallel()
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestSessionEnd_PrimeHitRateNudgeAndSummaries(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()

	// Three completed tasks created 10 days ago trigger the lingering nudge.
	old := core.NewMoteManagerWithClock(root, fixedClock{time.Now().AddDate(0, 0, -10)})
	var oldIDs []string
	for i := 0; i < 3; i++ {
		m, err := old.Create("task", fmt.Sprintf("Old task %d", i), core.CreateOpts{Local: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := core.NewMoteManager(root).Update(m.ID, core.UpdateOpts{Status: core.StringPtr("completed")}); err != nil {
			t.Fatal(err)
		}
		oldIDs = append(oldIDs, m.ID)
	}

	// Three primed motes, two of which were then really read.
	mm := core.NewMoteManager(root)
	for _, id := range oldIDs {
		if err := mm.AppendAccessBatchPrimed(id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range oldIDs[:2] {
		if err := mm.AppendAccessBatch(id); err != nil {
			t.Fatal(err)
		}
	}

	// Today's strata queries: three against one corpus.
	if err := os.MkdirAll(filepath.Join(root, "strata"), 0755); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	for i := 0; i < 3; i++ {
		line, _ := json.Marshal(strata.QueryLogEntry{Timestamp: time.Now().UTC().Format(time.RFC3339), Query: "q", Corpus: "docs"})
		log.Write(line)
		log.WriteString("\n")
	}
	if err := os.WriteFile(filepath.Join(root, "strata", "query_log.jsonl"), []byte(log.String()), 0644); err != nil {
		t.Fatal(err)
	}

	// Two motes created today feed the "Session captured" summary.
	createLocalMotes(t, root, 1)
	if _, err := mm.Create("decision", "Fresh decision", core.CreateOpts{Local: true}); err != nil {
		t.Fatal(err)
	}

	out := runExplicitSessionEnd(t)

	for _, want := range []string{
		"Flushed 2 access updates to 2 motes.",
		"Prime hit rate: 2/3 (67%)",
		"3 completed tasks not yet crystallized",
		"Crystallization candidates:",
		"Strata queries this session: 3 queries across 1 corpora",
		"docs queried 3 times",
		"Session captured:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	stats, err := core.NewMoteManager(root).ReadPrimeSessionStats(0)
	if err != nil || len(stats) != 1 || stats[0].PrimedCount != 3 || stats[0].HitCount != 2 || !stats[0].LingeringNudge {
		t.Errorf("prime stats row wrong: %+v err=%v", stats, err)
	}
}

func TestSessionEnd_AutoLinksCoAccessedMotes(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)
	var ids []string
	for i := 0; i < 2; i++ {
		m, err := mm.Create("lesson", fmt.Sprintf("Linked %d", i), core.CreateOpts{Tags: []string{"alpha", "beta"}, Local: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
		if err := mm.AppendAccessBatch(m.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := core.NewIndexManager(root).Rebuild(readAllMotes(t, root)); err != nil {
		t.Fatal(err)
	}
	setFlag(t, &sessionEndNoSummary, true)

	dry := func() string {
		setFlag(t, &sessionEndDryRun, true)
		defer func() { sessionEndDryRun = false }()
		return runExplicitSessionEnd(t)
	}
	// Dry run only suggests; the second batch makes the same pair again.
	if out := dry(); !strings.Contains(out, "Co-access link suggestions:") {
		t.Errorf("dry run output missing suggestions:\n%s", out)
	}
	for _, id := range ids {
		if err := mm.AppendAccessBatch(id); err != nil {
			t.Fatal(err)
		}
	}

	out := runExplicitSessionEnd(t)
	if !strings.Contains(out, "Auto-linked co-accessed motes:") {
		t.Errorf("output missing auto-link section:\n%s", out)
	}
	idx, err := core.NewIndexManager(root).Load()
	if err != nil {
		t.Fatal(err)
	}
	linked := false
	for _, e := range idx.Neighbors(ids[0], nil) {
		if e.Target == ids[1] {
			linked = true
		}
	}
	if !linked {
		t.Error("expected the co-accessed pair to be linked")
	}
}

func TestSessionEnd_EnrichesUnderLinkedMotesWithWikiLinks(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)
	bodies := []string{
		"quokka marsupial habitat research notes",
		"zebra savanna migration research notes",
		"penguin glacier colony research notes",
	}
	var target string
	for i, b := range bodies {
		m, err := mm.Create("lesson", fmt.Sprintf("Enrich %d", i), core.CreateOpts{Body: b, Local: true})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			target = m.ID
		}
	}
	if err := rebuildMoteBM25(root, readAllMotes(t, root)); err != nil {
		t.Fatal(err)
	}
	setFlag(t, &sessionEndNoSummary, true)

	// Dry run suggests but does not touch the body.
	if err := mm.AppendAccessBatch(target); err != nil {
		t.Fatal(err)
	}
	setFlag(t, &sessionEndDryRun, true)
	if out := runExplicitSessionEnd(t); !strings.Contains(out, "Concept enrichment suggestions: 1 motes") {
		t.Errorf("dry run missing enrichment suggestion:\n%s", out)
	}
	sessionEndDryRun = false
	m, _ := core.NewMoteManager(root).Read(target)
	if strings.Contains(m.Body, "[[") {
		t.Errorf("dry run modified the body: %q", m.Body)
	}

	if err := mm.AppendAccessBatch(target); err != nil {
		t.Fatal(err)
	}
	out := runExplicitSessionEnd(t)
	if !strings.Contains(out, "Enriched 1 motes with concept wiki-links") {
		t.Errorf("output missing enrichment summary:\n%s", out)
	}
	m, _ = core.NewMoteManager(root).Read(target)
	if !strings.Contains(m.Body, "[[") {
		t.Errorf("expected wiki-links appended to body, got %q", m.Body)
	}
}

func TestSessionEnd_NoSummaryFlagSkipsSessionMote(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 3)
	appendReads(t, root, ids, 3)
	setFlag(t, &sessionEndNoSummary, true)

	out := runExplicitSessionEnd(t)

	if strings.Contains(out, "Created session summary") {
		t.Errorf("--no-summary still created a summary:\n%s", out)
	}
	for _, m := range readAllMotes(t, root) {
		if strings.HasPrefix(m.Title, "Session: ") {
			t.Errorf("unexpected session mote %s", m.ID)
		}
	}
}

func TestAutoIngestChangedFiles_IngestsDirtyCodeFiles(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	projectDir := filepath.Dir(root)

	// Clean tree (not a git repo): nothing to ingest.
	if n, err := autoIngestChangedFiles(root); err != nil || n != 0 {
		t.Fatalf("no changes: got (%d, %v), want (0, nil)", n, err)
	}

	mainGo := filepath.Join(projectDir, "main.go")
	logo := filepath.Join(projectDir, "logo.png")
	for _, p := range []string{mainGo, logo} {
		if err := os.WriteFile(p, []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, projectDir, "init", "-q")
	runGit(t, projectDir, "add", "main.go", "logo.png")
	runGit(t, projectDir, "commit", "-q", "-m", "init")

	// Only a non-code file changed: still nothing to ingest.
	if err := os.WriteFile(logo, []byte("changed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if n, err := autoIngestChangedFiles(root); err != nil || n != 0 {
		t.Fatalf("non-code change: got (%d, %v), want (0, nil)", n, err)
	}

	if err := os.WriteFile(mainGo, []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	n, err := autoIngestChangedFiles(root)
	if err != nil {
		t.Fatalf("autoIngestChangedFiles: %v", err)
	}
	if n != 1 {
		t.Errorf("ingested %d files, want 1", n)
	}
	if !fileExists(filepath.Join(root, "strata", "_codebase")) {
		t.Error("expected _codebase corpus to exist after explicit ingest")
	}
}
