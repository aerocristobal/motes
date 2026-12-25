// SPDX-License-Identifier: MIT
// STORY-HOOK-001: the turn-end hook (`mote session-end --hook`) only flushes
// pending access reads. Scenario tests are named TestScenario_<title>.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"motes/internal/core"
)

// hookBudget is the latency budget for the hook on a 1000-mote project with
// 50 pending reads. Shared CI runners measure about 60-70ms, so the budget
// leaves roughly double that and still catches a slowdown of several times.
// The race detector slows everything by an order of magnitude, so only a -race
// build gets the larger budget.
func hookBudget() time.Duration {
	if raceDetectorEnabled {
		return 500 * time.Millisecond
	}
	return 150 * time.Millisecond
}

// createLocalMotes creates n local task motes and returns their IDs.
func createLocalMotes(t testing.TB, root string, n int) []string {
	t.Helper()
	mm := core.NewMoteManager(root)
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		m, err := mm.Create("task", fmt.Sprintf("Hook fixture %d", i), core.CreateOpts{
			Tags:  []string{"hook"},
			Body:  fmt.Sprintf("Body of fixture %d.", i),
			Local: true,
		})
		if err != nil {
			t.Fatalf("create mote %d: %v", i, err)
		}
		ids = append(ids, m.ID)
	}
	return ids
}

// appendReads records count pending reads, cycling through ids.
func appendReads(t testing.TB, root string, ids []string, count int) {
	t.Helper()
	mm := core.NewMoteManager(root)
	for i := 0; i < count; i++ {
		if err := mm.AppendAccessBatch(ids[i%len(ids)]); err != nil {
			t.Fatalf("append access batch: %v", err)
		}
	}
}

func batchPath(root string) string { return filepath.Join(root, ".access_batch.jsonl") }

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func accessCountOf(t testing.TB, root, id string) int {
	t.Helper()
	m, err := core.NewMoteManager(root).Read(id)
	if err != nil {
		t.Fatalf("read %s: %v", id, err)
	}
	return m.AccessCount
}

func runTurnEndHook(t testing.TB) string {
	t.Helper()
	var buf bytes.Buffer
	if err := runSessionEndHook(&buf); err != nil {
		t.Fatalf("runSessionEndHook: %v", err)
	}
	return buf.String()
}

// dirSnapshot maps relative path to file contents for every file under dir.
func dirSnapshot(t testing.TB, dir string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read %s: %v", p, rerr)
		}
		rel, _ := filepath.Rel(dir, p)
		snap[rel] = string(data)
		return nil
	})
	return snap
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=t"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// --- Scenario 1 ---

func TestScenario_TurnEndHookRecordsTheReadsFromTheTurn(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 2)
	appendReads(t, root, ids, 4)

	out := runTurnEndHook(t)

	for _, id := range ids {
		if got := accessCountOf(t, root, id); got != 2 {
			t.Errorf("%s AccessCount = %d, want 2", id, got)
		}
	}
	if fileExists(batchPath(root)) {
		t.Error("pending read log should be gone after the hook")
	}
	if out != "{}\n" {
		t.Errorf("hook output = %q, want %q", out, "{}\n")
	}
}

// --- Scenario 2 ---

func TestScenario_CurrentTaskAndTopicsPersistAcrossTurns(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 1)
	appendReads(t, root, ids, 2)
	want := &core.SessionState{CurrentTask: "mote-T1", Topics: []string{"bm25", "hooks"}, StartTime: "2026-01-01T00:00:00Z"}
	if err := core.WriteSessionState(root, want); err != nil {
		t.Fatal(err)
	}

	runTurnEndHook(t)

	got := core.ReadSessionState(root)
	if got == nil {
		t.Fatal(".session was cleared by the hook")
	}
	if got.CurrentTask != want.CurrentTask || strings.Join(got.Topics, ",") != strings.Join(want.Topics, ",") || got.StartTime != want.StartTime {
		t.Errorf("session state changed: got %+v, want %+v", got, want)
	}
}

// --- Scenario 3 ---

func TestScenario_TurnEndHookLeavesTheKnowledgeGraphUnchanged(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	projectDir := filepath.Dir(root)

	// Five motes sharing tags, so the explicit routine would auto-link them.
	mm := core.NewMoteManager(root)
	var ids []string
	for i := 0; i < 5; i++ {
		m, err := mm.Create("task", fmt.Sprintf("Graph fixture %d", i), core.CreateOpts{
			Tags: []string{"alpha", "beta"}, Body: "Shared body text about alpha and beta topics.", Local: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	all, _ := mm.ReadAllParallel()
	if err := core.NewIndexManager(root).Rebuild(all); err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{}
	for _, m := range all {
		bodies[m.ID] = m.Body
	}
	appendReads(t, root, ids, 5)

	// Uncommitted code change in a git working tree.
	mainGo := filepath.Join(projectDir, "main.go")
	if err := os.WriteFile(mainGo, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, projectDir, "init", "-q")
	runGit(t, projectDir, "add", "main.go")
	runGit(t, projectDir, "commit", "-q", "-m", "init")
	if err := os.WriteFile(mainGo, []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if recent := core.CollectAmbientContext().RecentFiles; len(recent) == 0 {
		t.Fatal("precondition: expected an uncommitted code change")
	}

	// Count mote files only: the flush now takes per-mote locks, which leave
	// empty <id>.md.lock files beside the motes (not graph content).
	nodeCount := func() int {
		n := 0
		for name := range dirSnapshot(t, filepath.Join(root, "nodes")) {
			if strings.HasSuffix(name, ".md") {
				n++
			}
		}
		return n
	}
	nodesBefore := nodeCount()
	indexBefore := dirSnapshot(t, root)["index.jsonl"]

	runTurnEndHook(t)

	snap := dirSnapshot(t, root)
	if got := nodeCount(); got != nodesBefore {
		t.Errorf("node file count %d -> %d, want unchanged", nodesBefore, got)
	}
	if snap["index.jsonl"] != indexBefore {
		t.Error("index.jsonl (links) changed")
	}
	after, _ := core.NewMoteManager(root).ReadAllParallel()
	if len(after) != len(all) {
		t.Errorf("mote count %d -> %d", len(all), len(after))
	}
	for _, m := range after {
		if m.Body != bodies[m.ID] {
			t.Errorf("body of %s changed: %q -> %q", m.ID, bodies[m.ID], m.Body)
		}
	}
	for path := range snap {
		if strings.HasPrefix(path, "strata") {
			t.Errorf("strata data written by hook: %s", path)
		}
	}
	if fileExists(filepath.Join(root, "prime_stats.jsonl")) {
		t.Error("hook wrote prime stats")
	}
}

// --- Scenario 4 ---

func TestScenario_TurnEndHookInARepoWithoutMotes(t *testing.T) {
	dir := t.TempDir()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(orig); err != nil {
			t.Errorf("restore cwd: %v", err)
		}
	})
	if root, err := findMemoryRoot(); err == nil {
		t.Fatalf("test precondition: an ancestor of the temp dir has a memory root (%s)", root)
	}

	var buf bytes.Buffer
	var runErr error
	stderr := captureStderr(func() { runErr = runSessionEndHook(&buf) })

	if runErr != nil {
		t.Errorf("hook returned error: %v", runErr)
	}
	if buf.String() != "{}\n" {
		t.Errorf("hook output = %q, want %q", buf.String(), "{}\n")
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
}

// --- Scenario 5 ---

func TestScenario_TurnEndHookWithNoPendingReads(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	createLocalMotes(t, root, 1)

	var buf bytes.Buffer
	var runErr error
	stderr := captureStderr(func() { runErr = runSessionEndHook(&buf) })

	if runErr != nil {
		t.Errorf("hook returned error: %v", runErr)
	}
	if buf.String() != "{}\n" {
		t.Errorf("hook output = %q, want %q", buf.String(), "{}\n")
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
}

// --- Scenario 6 ---

func TestScenario_ExplicitSessionEndKeepsTheFullRoutine(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 5)
	appendReads(t, root, ids, 5)
	if err := core.WriteSessionState(root, &core.SessionState{CurrentTask: "mote-T1", StartTime: "2026-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	sessionEndCmd.SetOut(&buf)
	defer sessionEndCmd.SetOut(nil)
	if err := runSessionEnd(sessionEndCmd, nil); err != nil {
		t.Fatalf("explicit session-end: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "Flushed 5 access updates to 5 motes.") {
		t.Errorf("missing flush line in output:\n%s", out)
	}
	if !strings.Contains(out, "Created session summary:") {
		t.Errorf("missing session summary line in output:\n%s", out)
	}
	all, _ := core.NewMoteManager(root).ReadAllParallel()
	found := false
	for _, m := range all {
		if strings.HasPrefix(m.Title, "Session: ") {
			found = true
		}
	}
	if !found {
		t.Error("no session summary mote was created")
	}
	if core.ReadSessionState(root) != nil {
		t.Error("session state should be cleared by explicit session-end")
	}
}

// --- Scenario 7 ---

func TestScenario_TurnEndHookIsFastOnALargeProject(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 1000)

	// `go test ./...` runs packages in parallel, so on a shared CI runner a
	// burst of CPU contention from another package (e.g. the internal/core
	// lock stress tests) can inflate one batch of wall-clock samples. The
	// budget is unchanged; the hook passes if any of up to `attempts` batches
	// has a median within it. A genuine regression fails every batch.
	const trials, attempts = 9, 3
	var durations []time.Duration
	var median time.Duration
	runs := 0
	for attempt := 0; attempt < attempts; attempt++ {
		durations = make([]time.Duration, 0, trials)
		for i := 0; i < trials; i++ {
			appendReads(t, root, ids[:50], 50)
			start := time.Now()
			if err := runHookFlush(root); err != nil {
				t.Fatal(err)
			}
			durations = append(durations, time.Since(start))
			runs++
		}
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		median = durations[trials/2]
		if median <= hookBudget() {
			break
		}
		t.Logf("attempt %d: hook median latency %v over budget %v (sorted: %v)", attempt+1, median, hookBudget(), durations)
	}
	if median > hookBudget() {
		t.Errorf("hook median latency %v exceeds budget %v in all %d attempts (last sorted: %v)", median, hookBudget(), attempts, durations)
	}
	if got := accessCountOf(t, root, ids[0]); got != runs {
		t.Errorf("AccessCount = %d, want %d", got, runs)
	}
}

func BenchmarkSessionEndHook_1000Motes50Reads(b *testing.B) {
	root, cleanup := setupIntegrationTest(b)
	defer cleanup()
	ids := createLocalMotes(b, root, 1000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		appendReads(b, root, ids[:50], 50)
		b.StartTimer()
		if err := runHookFlush(root); err != nil {
			b.Fatal(err)
		}
	}
}

// --- Unit tests (TDD map) ---

func TestHookFlush_AppliesPendingReads(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 2)
	appendReads(t, root, ids, 4)

	if err := runHookFlush(root); err != nil {
		t.Fatalf("runHookFlush: %v", err)
	}

	for _, id := range ids {
		if got := accessCountOf(t, root, id); got != 2 {
			t.Errorf("%s AccessCount = %d, want 2", id, got)
		}
	}
	if fileExists(batchPath(root)) {
		t.Error(".access_batch.jsonl should be removed")
	}
}

func TestHookFlush_AppliesStaleProcessingFile(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 2)

	// A crash left .processing behind, and a new read arrived afterwards.
	entry, _ := json.Marshal(core.AccessBatchEntry{MoteID: ids[0], AccessedAt: time.Now().UTC().Format(time.RFC3339), Action: "read"})
	line := append(entry, '\n')
	processing := batchPath(root) + ".processing"
	if err := os.WriteFile(processing, append(append([]byte{}, line...), line...), 0644); err != nil {
		t.Fatal(err)
	}
	appendReads(t, root, ids[1:], 1)

	if err := runHookFlush(root); err != nil {
		t.Fatalf("runHookFlush: %v", err)
	}

	if got := accessCountOf(t, root, ids[0]); got != 2 {
		t.Errorf("stale .processing records: AccessCount = %d, want 2", got)
	}
	if got := accessCountOf(t, root, ids[1]); got != 1 {
		t.Errorf("fresh batch record: AccessCount = %d, want 1", got)
	}
	if fileExists(processing) || fileExists(batchPath(root)) {
		t.Error("batch and .processing files should both be gone")
	}
}

func TestHookFlush_ReturnsErrorWhenFlushFails(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	// A directory where the batch lock file belongs makes locking fail.
	if err := os.MkdirAll(filepath.Join(root, ".batch.lock"), 0755); err != nil {
		t.Fatal(err)
	}

	err := runHookFlush(root)
	if err == nil || !strings.Contains(err.Error(), "flush access batch") {
		t.Errorf("expected wrapped flush error, got %v", err)
	}

	var buf bytes.Buffer
	if err := runSessionEndHook(&buf); err == nil {
		t.Error("expected the hook to surface the flush error")
	}
	if buf.Len() != 0 {
		t.Errorf("no output expected on failure, got %q", buf.String())
	}
}

func TestSessionEndHook_EmitsEmptyJSONOnSuccess(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 1)
	appendReads(t, root, ids, 1)

	var buf bytes.Buffer
	sessionEndCmd.SetOut(&buf)
	defer sessionEndCmd.SetOut(nil)
	sessionEndHook = true
	defer func() { sessionEndHook = false }()

	if err := runSessionEnd(sessionEndCmd, nil); err != nil {
		t.Fatalf("runSessionEnd --hook: %v", err)
	}
	if buf.String() != "{}\n" {
		t.Errorf("output = %q, want %q", buf.String(), "{}\n")
	}
}
