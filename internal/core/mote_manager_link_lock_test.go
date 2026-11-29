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

// STORY-LOCK-001. Run with -race.

func linkLockMote(t *testing.T, mm *MoteManager, title string) *Mote {
	t.Helper()
	m, err := mm.Create("task", title, CreateOpts{})
	if err != nil {
		t.Fatalf("Create %s: %v", title, err)
	}
	return m
}

// shortMoteLockTimeout shortens the mote-lock timeout for the test.
func shortMoteLockTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := moteLockTimeout
	moteLockTimeout = d
	t.Cleanup(func() { moteLockTimeout = old })
}

// Scenario 1: a link and a status change on the same memory both persist.
func TestLinkLocked_ConcurrentWithUpdatePreservesBoth(t *testing.T) {
	root, mm := setupTestMemory(t)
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
			errs <- mm.LinkLocked(a.ID, "relates_to", b.ID, NewIndexManager(root))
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

		got, err := mm.Read(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "completed" {
			t.Fatalf("iteration %d: status = %q, want completed (update lost)", i, got.Status)
		}
		if !sliceContains(got.RelatesTo, b.ID) {
			t.Fatalf("iteration %d: relates_to = %v, want it to contain %s (link lost)", i, got.RelatesTo, b.ID)
		}
	}
}

// Scenario 2: 20 links and 20 tag additions on one memory lose nothing.
func TestLinkLocked_StressLinksAndTags(t *testing.T) {
	root, mm := setupTestMemory(t)
	hub := linkLockMote(t, mm, "hub")
	const n = 20
	others := make([]*Mote, n)
	for i := range others {
		others[i] = linkLockMote(t, mm, fmt.Sprintf("other%d", i))
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			<-start
			errs <- mm.LinkLocked(hub.ID, "relates_to", others[i].ID, NewIndexManager(root))
		}(i)
		go func(i int) {
			defer wg.Done()
			<-start
			errs <- mm.Update(hub.ID, UpdateOpts{AddTags: []string{fmt.Sprintf("tag-%d", i)}})
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	got, err := mm.Read(hub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.RelatesTo) != n {
		t.Errorf("links = %d (%v), want %d", len(got.RelatesTo), got.RelatesTo, n)
	}
	if len(got.Tags) != n {
		t.Errorf("tags = %d (%v), want %d", len(got.Tags), got.Tags, n)
	}
	for _, o := range others {
		if !sliceContains(got.RelatesTo, o.ID) {
			t.Errorf("missing link to %s", o.ID)
		}
	}
}

// Opposite-direction links on the same pair, and a self-link, must neither
// deadlock nor time out: locks are taken in ascending ID order, once per ID.
func TestLinkLocked_LockOrderNoDeadlock(t *testing.T) {
	root, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "order-a")
	b := linkLockMote(t, mm, "order-b")

	done := make(chan error, 1)
	go func() {
		var wg sync.WaitGroup
		errs := make(chan error, 41)
		for i := 0; i < 20; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				errs <- mm.LinkLocked(a.ID, "relates_to", b.ID, NewIndexManager(root))
			}()
			go func() {
				defer wg.Done()
				errs <- mm.LinkLocked(b.ID, "relates_to", a.ID, NewIndexManager(root))
			}()
		}
		wg.Wait()
		// Self-link: one lock only; Link rejects it, but must not self-deadlock.
		if err := mm.LinkLocked(a.ID, "relates_to", a.ID, NewIndexManager(root)); err == nil ||
			!strings.Contains(err.Error(), "itself") {
			errs <- fmt.Errorf("self-link: got %v, want 'itself' error", err)
		}
		close(errs)
		for err := range errs {
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second): // below the 10s mote-lock timeout, so a timeout cannot mask a deadlock
		t.Fatal("deadlock: opposite-direction links did not finish")
	}
	ga, _ := mm.Read(a.ID)
	if !sliceContains(ga.RelatesTo, b.ID) {
		t.Errorf("a.relates_to = %v, want %s", ga.RelatesTo, b.ID)
	}
}

// Scenario 3: unrelated memories use disjoint locks.
func TestLockMote_UnrelatedIDsIndependent(t *testing.T) {
	_, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "indep-a")
	b := linkLockMote(t, mm, "indep-b")

	pa, _ := mm.MoteFilePath(a.ID)
	pb, _ := mm.MoteFilePath(b.ID)
	if pa+".lock" == pb+".lock" {
		t.Fatal("lock paths for different motes must differ")
	}

	held, err := mm.LockMote(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Unlock() }()

	done := make(chan error, 1)
	go func() { done <- mm.Update(b.ID, UpdateOpts{Title: StringPtr("b updated")}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("update of b while a is locked: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("update of b waited on a's lock")
	}
}

// Scenario 4: a stuck lock fails clearly and leaves the memory unchanged.
func TestLockMote_TimeoutErrorNamesMote(t *testing.T) {
	root, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "stuck-a")
	b := linkLockMote(t, mm, "stuck-b")
	shortMoteLockTimeout(t, 200*time.Millisecond)

	path, _ := mm.MoteFilePath(a.ID)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	stuck := NewFileLock(path + ".lock") // separate open file description, like another process
	if err := stuck.Lock(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stuck.Unlock() }()

	start := time.Now()
	err = mm.Update(a.ID, UpdateOpts{Title: StringPtr("never written")})
	if err == nil {
		t.Fatal("Update succeeded despite held lock")
	}
	if !strings.Contains(err.Error(), a.ID) || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("error %q should name %s and say it timed out", err, a.ID)
	}
	if d := time.Since(start); d < 150*time.Millisecond || d > 3*time.Second {
		t.Errorf("timeout took %v, want about 200ms", d)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Error("mote file changed despite lock timeout")
	}

	// A link blocked on the second lock must release the first.
	if err := mm.LinkLocked(b.ID, "relates_to", a.ID, NewIndexManager(root)); err == nil ||
		!strings.Contains(err.Error(), a.ID) {
		t.Fatalf("LinkLocked error = %v, want one naming %s", err, a.ID)
	}
	l, err := mm.LockMote(b.ID)
	if err != nil {
		t.Fatalf("b's lock leaked after failed LinkLocked: %v", err)
	}
	_ = l.Unlock()
}

// Scenario 5: a leftover .processing batch is applied exactly once even when
// two agents flush at the same time.
func TestPrepareBatch_LeftoverProcessedOnceUnderLock(t *testing.T) {
	_, mm := setupTestMemory(t)
	m := linkLockMote(t, mm, "batch-target")
	const records = 7
	for i := 0; i < records; i++ {
		if err := mm.AppendAccessBatch(m.ID); err != nil {
			t.Fatal(err)
		}
	}
	batch := filepath.Join(mm.Root(), ".access_batch.jsonl")
	if err := os.Rename(batch, batch+".processing"); err != nil { // simulate a crashed flush
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- mm.FlushAccessBatch()
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	got, err := mm.Read(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessCount != records {
		t.Errorf("AccessCount = %d, want %d (each leftover record exactly once)", got.AccessCount, records)
	}
	if _, err := os.Stat(batch + ".processing"); !os.IsNotExist(err) {
		t.Errorf(".processing file should be gone, stat err = %v", err)
	}
}
