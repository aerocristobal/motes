// SPDX-License-Identifier: MIT
//go:build !windows

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Session ledger + lock-order tests (review findings 1, 2, 3, 10). Run with -race.

func ledgerPath(root string) string { return filepath.Join(root, sessionLedgerName) }

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Split(strings.TrimSpace(string(data)), "\n"))
}

// The ledger accumulates across several per-turn flushes, primed entries
// included, and DrainSession returns all of it.
func TestSessionLedger_AccumulatesAcrossFlushes(t *testing.T) {
	root, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "a")
	b := linkLockMote(t, mm, "b")

	if err := mm.AppendAccessBatchPrimed(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := mm.AppendAccessBatch(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := mm.FlushAccessBatch(); err != nil {
		t.Fatal(err)
	}
	if err := mm.AppendAccessBatch(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := mm.FlushAccessBatch(); err != nil {
		t.Fatal(err)
	}
	if got := countLines(t, ledgerPath(root)); got != 3 {
		t.Fatalf("ledger lines = %d, want 3", got)
	}
	if _, err := os.Stat(filepath.Join(root, ".access_batch.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("batch should be gone after flush: %v", err)
	}

	// One more read is still un-flushed when session-end drains.
	if err := mm.AppendAccessBatch(a.ID); err != nil {
		t.Fatal(err)
	}
	d, ac, _, err := mm.DrainSession(true)
	if err != nil {
		t.Fatal(err)
	}
	if ac != 1 {
		t.Errorf("flush access count = %d, want 1 (only the un-flushed read)", ac)
	}
	if len(d.Entries) != 4 {
		t.Fatalf("drained %d entries, want 4", len(d.Entries))
	}
	primed := 0
	for _, e := range d.Entries {
		if e.Primed {
			primed++
		}
	}
	if primed != 1 {
		t.Errorf("primed entries preserved = %d, want 1", primed)
	}
	if err := d.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{ledgerPath(root), ledgerPath(root) + sessionConsumingSuffix} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s should be gone after Commit (err=%v)", filepath.Base(p), err)
		}
	}
	if got := mustRead(t, mm, a.ID).AccessCount; got != 2 {
		t.Errorf("a.AccessCount = %d, want 2", got)
	}
}

func mustRead(t *testing.T, mm *MoteManager, id string) *Mote {
	t.Helper()
	m, err := ParseMote(mustPath(t, mm, id))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func mustPath(t *testing.T, mm *MoteManager, id string) string {
	t.Helper()
	p, err := mm.moteFilePath(id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Without Commit (failed session-end) nothing is lost: the next drain returns
// the old snapshot plus whatever hooks recorded in the meantime.
func TestSessionLedger_KeptWhenNotCommitted(t *testing.T) {
	root, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "a")
	if err := mm.AppendAccessBatch(a.ID); err != nil {
		t.Fatal(err)
	}
	d1, _, _, err := mm.DrainSession(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(d1.Entries) != 1 {
		t.Fatalf("first drain = %d entries", len(d1.Entries))
	}
	// session-end "fails": no Commit. A hook flush records a new read.
	if err := mm.AppendAccessBatch(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := mm.FlushAccessBatch(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ledgerPath(root) + sessionConsumingSuffix); err != nil {
		t.Fatalf("consuming snapshot must survive a failed run: %v", err)
	}
	d2, _, _, err := mm.DrainSession(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(d2.Entries) != 2 {
		t.Fatalf("recovered drain = %d entries, want 2", len(d2.Entries))
	}
	if err := d2.Commit(); err != nil {
		t.Fatal(err)
	}
	d3, _, _, err := mm.DrainSession(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(d3.Entries) != 0 {
		t.Errorf("after Commit drain = %d entries, want 0", len(d3.Entries))
	}
}

// A dry-run drain (consume=false) leaves the ledger alone.
func TestSessionLedger_PeekDoesNotConsume(t *testing.T) {
	root, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "a")
	if err := mm.AppendAccessBatch(a.ID); err != nil {
		t.Fatal(err)
	}
	d, _, _, err := mm.DrainSession(false)
	if err != nil || len(d.Entries) != 1 {
		t.Fatalf("peek: %v entries=%d", err, len(d.Entries))
	}
	_ = d.Commit()
	if _, err := os.Stat(ledgerPath(root)); err != nil {
		t.Fatalf("ledger consumed by a peek: %v", err)
	}
}

// Concurrent drains never double-count: every entry reaches exactly one drain.
func TestSessionLedger_ConcurrentDrainsSeeEachEntryOnce(t *testing.T) {
	_, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "a")
	for i := 0; i < 10; i++ {
		if err := mm.AppendAccessBatch(a.ID); err != nil {
			t.Fatal(err)
		}
		if err := mm.FlushAccessBatch(); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// session-end holds ops from drain through commit.
			ops, err := mm.LockOps()
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = ops.Unlock() }()
			d, _, _, err := mm.DrainSession(true)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			total += len(d.Entries)
			mu.Unlock()
			_ = d.Commit()
		}()
	}
	wg.Wait()
	if total != 10 {
		t.Errorf("entries seen across drains = %d, want 10", total)
	}
}

// Finding 3: a flush racing an Update on the same mote loses neither.
func TestFlushAccessBatch_ConcurrentWithUpdatePreservesBoth(t *testing.T) {
	_, mm := setupTestMemory(t)
	for i := 0; i < 20; i++ {
		a := linkLockMote(t, mm, fmt.Sprintf("a%d", i))
		for j := 0; j < 3; j++ {
			if err := mm.AppendAccessBatch(a.ID); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			errs <- mm.FlushAccessBatch()
		}()
		go func() {
			defer wg.Done()
			<-start
			errs <- mm.Update(a.ID, UpdateOpts{Status: StringPtr("completed")})
		}()
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
		got := mustRead(t, mm, a.ID)
		if got.Status != "completed" {
			t.Fatalf("iteration %d: status = %q, update lost", i, got.Status)
		}
		if got.AccessCount != 3 {
			t.Fatalf("iteration %d: AccessCount = %d, want 3 (flush lost)", i, got.AccessCount)
		}
	}
}

// Finding 3: a mote whose write fails keeps its records in .processing, motes
// that did apply are not applied twice on retry.
func TestFlushAccessBatch_FailedMoteWriteKeepsProcessing(t *testing.T) {
	root, mm := setupTestMemory(t)
	shortMoteLockTimeout(t, 50*time.Millisecond)
	a := linkLockMote(t, mm, "a")
	b := linkLockMote(t, mm, "b")
	for _, id := range []string{a.ID, a.ID, b.ID} {
		if err := mm.AppendAccessBatch(id); err != nil {
			t.Fatal(err)
		}
	}

	held, err := mm.LockMote(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = mm.FlushAccessBatch()
	if err == nil || !strings.Contains(err.Error(), a.ID) {
		t.Fatalf("flush error = %v, want one naming %s", err, a.ID)
	}
	proc := filepath.Join(root, ".access_batch.jsonl.processing")
	data, rerr := os.ReadFile(proc)
	if rerr != nil {
		t.Fatalf(".processing must be kept on failure: %v", rerr)
	}
	if strings.Contains(string(data), b.ID) || strings.Count(string(data), a.ID) != 2 {
		t.Fatalf(".processing should hold only a's 2 entries, got:\n%s", data)
	}
	if got := mustRead(t, mm, b.ID).AccessCount; got != 1 {
		t.Fatalf("b applied once = %d, want 1", got)
	}

	// A new read while the failure is pending is not dropped or applied early.
	if err := mm.AppendAccessBatch(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := mm.FlushAccessBatch(); err == nil {
		t.Fatal("flush should still fail while a is locked")
	}
	if got := mustRead(t, mm, b.ID).AccessCount; got != 1 {
		t.Fatalf("b changed while retry pending: %d", got)
	}

	_ = held.Unlock()
	if err := mm.FlushAccessBatch(); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := mustRead(t, mm, a.ID).AccessCount; got != 2 {
		t.Errorf("a.AccessCount = %d, want 2", got)
	}
	if got := mustRead(t, mm, b.ID).AccessCount; got != 2 {
		t.Errorf("b.AccessCount = %d, want 2 (1 + the late read, no double apply)", got)
	}
	if _, err := os.Stat(proc); !os.IsNotExist(err) {
		t.Errorf(".processing should be gone after a clean retry (err=%v)", err)
	}
}

// Finding 2: a link queued behind a long-held ops lock holds no mote locks, so
// Update/Claim on the same motes still succeed.
func TestLinkLocked_WaitingOnOpsDoesNotBlockUpdate(t *testing.T) {
	root, mm := setupTestMemory(t)
	shortMoteLockTimeout(t, 300*time.Millisecond)
	a := linkLockMote(t, mm, "a")
	b := linkLockMote(t, mm, "b")

	ops, err := mm.LockOps() // stands in for a minutes-long session-end
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- NewMoteManager(root).LinkLocked(a.ID, "relates_to", b.ID, NewIndexManager(root))
	}()
	time.Sleep(100 * time.Millisecond) // let the link queue on ops

	// Outlast the mote-lock timeout while the link is still queued.
	time.Sleep(400 * time.Millisecond)
	if err := mm.Update(a.ID, UpdateOpts{Status: StringPtr("completed")}); err != nil {
		t.Fatalf("Update while a link waits on ops: %v", err)
	}
	if _, err := mm.Claim(b.ID, "agent"); err != nil {
		t.Fatalf("Claim while a link waits on ops: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("link finished while ops was held: %v", err)
	default:
	}

	_ = ops.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("link after ops released: %v", err)
	}
	got := mustRead(t, mm, a.ID)
	if got.Status != "completed" || !sliceContains(got.RelatesTo, b.ID) {
		t.Errorf("a: status=%q relates_to=%v, want completed + link to b", got.Status, got.RelatesTo)
	}
}

// Finding 10: a link made by an ops holder (session-end / constellation) via
// LinkWithMoteLocks and a concurrent Update preserve both.
func TestLinkWithMoteLocks_ConcurrentWithUpdatePreservesBoth(t *testing.T) {
	root, mm := setupTestMemory(t)
	ops, err := mm.LockOps()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ops.Unlock() }()
	for i := 0; i < 20; i++ {
		a := linkLockMote(t, mm, fmt.Sprintf("a%d", i))
		b := linkLockMote(t, mm, fmt.Sprintf("b%d", i))
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			errs <- mm.LinkWithMoteLocks(a.ID, "relates_to", b.ID, NewIndexManager(root))
		}()
		go func() {
			defer wg.Done()
			<-start
			errs <- mm.Update(a.ID, UpdateOpts{Status: StringPtr("completed")})
		}()
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
		got := mustRead(t, mm, a.ID)
		if got.Status != "completed" || !sliceContains(got.RelatesTo, b.ID) {
			t.Fatalf("iteration %d: status=%q relates_to=%v", i, got.Status, got.RelatesTo)
		}
	}
}

// AppendBody (session-end concept enrichment) and Update preserve both.
func TestAppendBody_ConcurrentWithUpdatePreservesBoth(t *testing.T) {
	_, mm := setupTestMemory(t)
	for i := 0; i < 20; i++ {
		a := linkLockMote(t, mm, fmt.Sprintf("a%d", i))
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			errs <- mm.AppendBody(a.ID, "\n\n[[zzz]]")
		}()
		go func() {
			defer wg.Done()
			<-start
			errs <- mm.Update(a.ID, UpdateOpts{Status: StringPtr("completed")})
		}()
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
		got := mustRead(t, mm, a.ID)
		if got.Status != "completed" || !strings.Contains(got.Body, "[[zzz]]") {
			t.Fatalf("iteration %d: status=%q body=%q", i, got.Status, got.Body)
		}
	}
}

// A ledger past the cap drops its oldest entries instead of growing forever
// (agents with no SessionEnd event, e.g. Codex).
func TestSessionLedger_TrimmedAtCap(t *testing.T) {
	root, mm := setupTestMemory(t)
	line := strings.Repeat("x", 1000)
	big := make([]byte, 0, maxLedgerBytes+4096)
	for len(big) <= maxLedgerBytes {
		big = append(big, []byte(`{"mote_id":"`+line+`"}`+"\n")...)
	}
	if err := os.WriteFile(ledgerPath(root), big, 0644); err != nil {
		t.Fatal(err)
	}
	a := linkLockMote(t, mm, "a")
	if err := mm.AppendAccessBatch(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := mm.FlushAccessBatch(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(ledgerPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > maxLedgerBytes*3/4 {
		t.Errorf("ledger size %d not trimmed (cap %d)", info.Size(), maxLedgerBytes)
	}
	data, _ := os.ReadFile(ledgerPath(root))
	if !strings.Contains(string(data), a.ID) {
		t.Error("newest entry lost in trim")
	}
}

// AppendBodyIfAbsent appends once and is idempotent.
func TestAppendBodyIfAbsent(t *testing.T) {
	_, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "a")
	for i, want := range []bool{true, false} {
		ok, err := mm.AppendBodyIfAbsent(a.ID, "\nSee also: [[zzz]]\n", "[[zzz]]")
		if err != nil || ok != want {
			t.Fatalf("call %d: ok=%v err=%v, want ok=%v", i, ok, err, want)
		}
	}
	if got := mustRead(t, mm, a.ID); strings.Count(got.Body, "[[zzz]]") != 1 {
		t.Fatalf("body = %q", got.Body)
	}
}

// Update replaces ExternalRefs under the mote lock.
func TestUpdate_ExternalRefs(t *testing.T) {
	_, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "a")
	refs := []ExternalRef{{Provider: "github", ID: "o/r#1"}}
	if err := mm.Update(a.ID, UpdateOpts{ExternalRefs: refs}); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, mm, a.ID); len(got.ExternalRefs) != 1 || got.ExternalRefs[0].ID != "o/r#1" {
		t.Fatalf("refs = %v", got.ExternalRefs)
	}
}
