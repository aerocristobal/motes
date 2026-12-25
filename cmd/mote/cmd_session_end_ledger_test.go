// SPDX-License-Identifier: MIT
// Review finding 1: per-turn hook flushes feed a session ledger so the full
// `mote session-end` still sees the whole session, and a SessionEnd hook runs
// it detached.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motes/internal/core"
)

func ledgerFile(root string) string { return filepath.Join(root, ".session_ledger.jsonl") }

// Reads and primed entries recorded over several hook-flushed turns are all
// visible to the full routine: co-access links, session summary and the prime
// hit-rate row cover the whole session, and the ledger is cleared afterwards.
func TestSessionEnd_SeesWholeSessionAfterPerTurnFlushes(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)
	var ids []string
	for i := 0; i < 3; i++ {
		m, err := mm.Create("lesson", fmt.Sprintf("Turn mote %d", i), core.CreateOpts{Tags: []string{"alpha", "beta"}, Local: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	if err := core.NewIndexManager(root).Rebuild(readAllMotes(t, root)); err != nil {
		t.Fatal(err)
	}

	// Turn 1 primes everything; turns 2-4 each read one mote. Every turn ends
	// with the Stop hook, which flushes and deletes the batch.
	for _, id := range ids {
		if err := mm.AppendAccessBatchPrimed(id); err != nil {
			t.Fatal(err)
		}
	}
	runTurnEndHook(t)
	for _, id := range ids {
		if err := mm.AppendAccessBatch(id); err != nil {
			t.Fatal(err)
		}
		runTurnEndHook(t)
	}
	if fileExists(batchPath(root)) {
		t.Fatal("precondition: batch should be empty after the last turn hook")
	}

	out := runExplicitSessionEnd(t)

	if !strings.Contains(out, "Auto-linked co-accessed motes:") {
		t.Errorf("co-access linking did not see the whole session:\n%s", out)
	}
	if !strings.Contains(out, "Created session summary:") {
		t.Errorf("session summary missing (needs 3 read motes):\n%s", out)
	}
	if !strings.Contains(out, "Prime hit rate: 3/3 (100%)") {
		t.Errorf("prime hit rate should cover the whole session:\n%s", out)
	}
	stats, err := mm.ReadPrimeSessionStats(0)
	if err != nil || len(stats) != 1 || stats[0].PrimedCount != 3 || stats[0].HitCount != 3 {
		t.Errorf("prime stats row = %+v err=%v", stats, err)
	}
	if fileExists(ledgerFile(root)) || fileExists(ledgerFile(root)+".consuming") {
		t.Error("ledger should be cleared after a successful session-end")
	}

	// A second run (e.g. a duplicate SessionEnd) has nothing left to process.
	out2 := runExplicitSessionEnd(t)
	if strings.Contains(out2, "Auto-linked") || strings.Contains(out2, "Created session summary") {
		t.Errorf("second run re-processed the session:\n%s", out2)
	}
}

// --dry-run must not consume the ledger.
func TestSessionEnd_DryRunKeepsLedger(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 2)
	appendReads(t, root, ids, 2)
	runTurnEndHook(t)

	setFlag(t, &sessionEndDryRun, true)
	runExplicitSessionEnd(t)
	if !fileExists(ledgerFile(root)) {
		t.Error("dry run consumed the session ledger")
	}
}

// --- detached mode ---

func stubSpawn(t *testing.T, fn func(root string) error) *[]string {
	t.Helper()
	var calls []string
	old := spawnSessionEnd
	spawnSessionEnd = func(root string) error {
		calls = append(calls, root)
		return fn(root)
	}
	t.Cleanup(func() { spawnSessionEnd = old })
	return &calls
}

func TestSessionEndDetach_SpawnsChildAndPrintsEmptyJSON(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	calls := stubSpawn(t, func(string) error { return nil })

	var buf bytes.Buffer
	start := time.Now()
	if err := runSessionEndDetach(&buf); err != nil {
		t.Fatalf("runSessionEndDetach: %v", err)
	}
	if buf.String() != "{}\n" {
		t.Errorf("output = %q, want {}", buf.String())
	}
	// The spawned root comes from the working directory, which resolves
	// symlinks (macOS /var -> /private/var), so compare files, not strings.
	if len(*calls) != 1 || !sameFile((*calls)[0], root) {
		t.Errorf("spawn calls = %v, want one for %s", *calls, root)
	}
	if time.Since(start) > time.Second {
		t.Error("detach did not return promptly")
	}
}

func TestSessionEndDetach_OutsideMotesRepoSpawnsNothing(t *testing.T) {
	dir := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	if root, err := findMemoryRoot(); err == nil {
		t.Fatalf("precondition: ancestor has a memory root (%s)", root)
	}
	calls := stubSpawn(t, func(string) error { return nil })

	var buf bytes.Buffer
	if err := runSessionEndDetach(&buf); err != nil || buf.String() != "{}\n" {
		t.Errorf("err=%v out=%q", err, buf.String())
	}
	if len(*calls) != 0 {
		t.Errorf("spawned outside a motes repo: %v", *calls)
	}
}

func TestSessionEndDetach_SpawnFailureStillExitsZero(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	stubSpawn(t, func(string) error { return errors.New("boom") })

	var buf bytes.Buffer
	var runErr error
	stderr := captureStderr(func() { runErr = runSessionEndDetach(&buf) })
	if runErr != nil || buf.String() != "{}\n" {
		t.Errorf("err=%v out=%q", runErr, buf.String())
	}
	if !strings.Contains(stderr, "boom") {
		t.Errorf("spawn failure not reported on stderr: %q", stderr)
	}
}

// End to end with the real binary: --detach returns at once with {} and the
// background child runs the full routine (clears the ledger, writes the log).
func TestSessionEndDetach_BinaryRunsFullRoutineInBackground(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	srcDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	projectDir := filepath.Dir(root)

	bin := filepath.Join(t.TempDir(), "mote")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = srcDir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	ids := createLocalMotes(t, root, 2)
	appendReads(t, root, ids, 2)
	runTurnEndHook(t)
	if !fileExists(ledgerFile(root)) {
		t.Fatal("precondition: ledger should exist")
	}

	cmd := exec.Command(bin, "session-end", "--detach")
	cmd.Dir = projectDir
	cmd.Env = append(os.Environ(), "MOTE_GLOBAL_ROOT="+root)
	start := time.Now()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("session-end --detach: %v", err)
	}
	if strings.TrimSpace(string(out)) != "{}" {
		t.Errorf("stdout = %q, want {}", out)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("--detach took %v", d)
	}

	deadline := time.Now().Add(30 * time.Second)
	for fileExists(ledgerFile(root)) || fileExists(ledgerFile(root)+".consuming") {
		if time.Now().After(deadline) {
			t.Fatal("detached child never cleared the ledger")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !fileExists(filepath.Join(root, ".session_end.log")) {
		t.Error("detached child did not create .session_end.log")
	}
	// The child clears the ledger before it exits; wait for it to release ops
	// so t.TempDir cleanup does not race its last writes.
	mm := core.NewMoteManager(root)
	for {
		l, err := mm.LockOps()
		if err == nil {
			_ = l.Unlock()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
}

// A retryable flush failure (a mote locked elsewhere) must not break the hook
// contract: still `{}`, nil error, records kept for the next flush.
func TestScenario_TurnEndHookSurvivesALockedMote(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 1)
	appendReads(t, root, ids, 2)
	held, err := core.NewMoteManager(root).LockMote(ids[0])
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	var runErr error
	stderr := captureStderr(func() { runErr = runSessionEndHook(&buf) })
	if runErr != nil || buf.String() != "{}\n" {
		t.Errorf("err=%v out=%q, want nil and {}", runErr, buf.String())
	}
	if !strings.Contains(stderr, "will retry") {
		t.Errorf("expected a retry warning on stderr, got %q", stderr)
	}
	if !fileExists(batchPath(root) + ".processing") {
		t.Error(".processing should be kept for the retry")
	}

	_ = held.Unlock()
	runTurnEndHook(t)
	if got := accessCountOf(t, root, ids[0]); got != 2 {
		t.Errorf("AccessCount after retry = %d, want 2", got)
	}
}
