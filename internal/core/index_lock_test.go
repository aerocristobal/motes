// SPDX-License-Identifier: MIT
//go:build !windows

package core

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// motes-Tdn7xip41ghq2ai9r: index rewrites and deletes run under the ops lock.
// Run with -race.

// assertWaitsForOps holds the ops lock, starts fn, checks fn does not finish
// while ops is held, then releases ops and requires fn to succeed.
func assertWaitsForOps(t *testing.T, mm *MoteManager, fn func() error) {
	t.Helper()
	ops, err := mm.LockOps()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		_ = ops.Unlock()
		t.Fatalf("finished while ops was held (err=%v); it must take the ops lock", err)
	case <-time.After(200 * time.Millisecond):
	}
	_ = ops.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("after ops released: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not finish after ops was released")
	}
}

func indexHasEdge(t *testing.T, root, source, target, edgeType string) bool {
	t.Helper()
	idx, err := NewIndexManager(root).Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range idx.Edges {
		if e.Source == source && e.Target == target && e.EdgeType == edgeType {
			return true
		}
	}
	return false
}

func TestRebuildIndexLocked_WaitsForOps(t *testing.T) {
	root, mm := setupTestMemory(t)
	linkLockMote(t, mm, "a")
	assertWaitsForOps(t, mm, func() error {
		_, err := NewMoteManager(root).RebuildIndexLocked(NewIndexManager(root))
		return err
	})
}

func TestDeleteLocked_WaitsForOps(t *testing.T) {
	root, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "a")
	assertWaitsForOps(t, mm, func() error {
		return NewMoteManager(root).DeleteLocked(a.ID, NewIndexManager(root))
	})
	if _, err := mm.Read(a.ID); err == nil {
		t.Errorf("mote %s still readable after delete", a.ID)
	}
}

// A rebuild racing a link must not drop the link's edge from index.jsonl.
func TestRebuildIndexLocked_ConcurrentLinkKeepsEdge(t *testing.T) {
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
			errs <- NewMoteManager(root).LinkLocked(a.ID, "relates_to", b.ID, NewIndexManager(root))
		}()
		go func() {
			defer wg.Done()
			<-start
			_, err := NewMoteManager(root).RebuildIndexLocked(NewIndexManager(root))
			errs <- err
		}()
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
		if !indexHasEdge(t, root, a.ID, b.ID, "relates_to") {
			t.Fatalf("iteration %d: edge %s -relates_to-> %s lost from index", i, a.ID, b.ID)
		}
	}
}

// Deleting a mote while another mote that references it is updated keeps the
// update and still removes the reference.
func TestDeleteLocked_ConcurrentUpdateOfReferencingMotePreservesBoth(t *testing.T) {
	root, mm := setupTestMemory(t)
	for i := 0; i < 20; i++ {
		a := linkLockMote(t, mm, fmt.Sprintf("a%d", i))
		d := linkLockMote(t, mm, fmt.Sprintf("d%d", i))
		if err := mm.LinkLocked(a.ID, "relates_to", d.ID, NewIndexManager(root)); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, 2)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			errs <- NewMoteManager(root).DeleteLocked(d.ID, NewIndexManager(root))
		}()
		go func() {
			defer wg.Done()
			<-start
			errs <- NewMoteManager(root).Update(a.ID, UpdateOpts{Status: StringPtr("completed")})
		}()
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}

		got := mustRead(t, NewMoteManager(root), a.ID)
		if got.Status != "completed" {
			t.Fatalf("iteration %d: status = %q, want completed (update lost)", i, got.Status)
		}
		if sliceContains(got.RelatesTo, d.ID) {
			t.Fatalf("iteration %d: relates_to = %v still references deleted %s", i, got.RelatesTo, d.ID)
		}
		if indexHasEdge(t, root, a.ID, d.ID, "relates_to") {
			t.Fatalf("iteration %d: index still has edge to deleted %s", i, d.ID)
		}
	}
}

// A referencing mote whose lock cannot be taken makes Delete report the
// failure instead of claiming a clean delete. The mote is still trashed.
func TestDeleteLocked_ReportsUnremovedReferences(t *testing.T) {
	root, mm := setupTestMemory(t)
	a := linkLockMote(t, mm, "a")
	d := linkLockMote(t, mm, "d")
	if err := mm.LinkLocked(a.ID, "relates_to", d.ID, NewIndexManager(root)); err != nil {
		t.Fatal(err)
	}
	shortMoteLockTimeout(t, 100*time.Millisecond)
	held, err := mm.LockMote(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Unlock() }()

	err = NewMoteManager(root).DeleteLocked(d.ID, NewIndexManager(root))
	if err == nil || !strings.Contains(err.Error(), a.ID) {
		t.Fatalf("err = %v, want error naming %s", err, a.ID)
	}
	if _, rerr := NewMoteManager(root).Read(d.ID); rerr == nil {
		t.Error("mote still in nodes/ after delete")
	}
}
