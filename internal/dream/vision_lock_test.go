// SPDX-License-Identifier: MIT
//go:build !windows

package dream

import (
	"sync"
	"testing"
	"time"

	"motes/internal/core"
)

// motes-Tdn7xip41ghq2ai9r: vision links go through LinkLocked.

func TestApplyVision_LinkWaitsForOps(t *testing.T) {
	root, mm, im := setupTestMotes(t)
	a, _ := mm.Create("decision", "Choice A", core.CreateOpts{})
	b, _ := mm.Create("decision", "Choice B", core.CreateOpts{})
	v := Vision{Type: "contradiction", SourceMotes: []string{a.ID, b.ID}}

	ops, err := mm.LockOps()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ApplyVision(v, core.NewMoteManager(root), im, root, nil) }()
	select {
	case err := <-done:
		_ = ops.Unlock()
		t.Fatalf("vision applied while ops was held (err=%v)", err)
	case <-time.After(200 * time.Millisecond):
	}
	_ = ops.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("ApplyVision: %v", err)
	}
	got, _ := core.NewMoteManager(root).Read(a.ID)
	if len(got.Contradicts) != 1 || got.Contradicts[0] != b.ID {
		t.Errorf("contradicts = %v, want [%s]", got.Contradicts, b.ID)
	}
}

func TestApplyVision_LinkConcurrentWithUpdatePreservesBoth(t *testing.T) {
	root, mm, _ := setupTestMotes(t)
	for i := 0; i < 20; i++ {
		a, _ := mm.Create("decision", "Choice A", core.CreateOpts{})
		b, _ := mm.Create("decision", "Choice B", core.CreateOpts{})
		v := Vision{Type: "contradiction", SourceMotes: []string{a.ID, b.ID}}

		var wg sync.WaitGroup
		errs := make(chan error, 2)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			errs <- ApplyVision(v, core.NewMoteManager(root), core.NewIndexManager(root), root, nil)
		}()
		go func() {
			defer wg.Done()
			<-start
			errs <- core.NewMoteManager(root).Update(a.ID, core.UpdateOpts{Status: core.StringPtr("completed")})
		}()
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
		got, err := core.NewMoteManager(root).Read(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "completed" {
			t.Fatalf("iteration %d: status = %q, want completed (update lost)", i, got.Status)
		}
		if len(got.Contradicts) != 1 || got.Contradicts[0] != b.ID {
			t.Fatalf("iteration %d: contradicts = %v, want [%s] (link lost)", i, got.Contradicts, b.ID)
		}
	}
}

// motes-Tdn7zeok3ujkvvnpl: tag_refinement and compression are
// read-modify-writes under the mote lock, so a concurrent Update survives.
func TestApplyVision_TagAndCompressionConcurrentWithUpdate(t *testing.T) {
	root, mm, im := setupTestMotes(t)
	for i := 0; i < 20; i++ {
		a, _ := mm.Create("decision", "Choice A", core.CreateOpts{})
		tag := Vision{Type: "tag_refinement", SourceMotes: []string{a.ID}, Tags: []string{"x"}}
		comp := Vision{Type: "compression", SourceMotes: []string{a.ID}, Rationale: "short"}

		var wg sync.WaitGroup
		errs := make(chan error, 3)
		start := make(chan struct{})
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			errs <- ApplyVision(tag, core.NewMoteManager(root), im, root, nil)
		}()
		go func() {
			defer wg.Done()
			<-start
			errs <- ApplyVision(comp, core.NewMoteManager(root), im, root, nil)
		}()
		go func() {
			defer wg.Done()
			<-start
			errs <- core.NewMoteManager(root).Update(a.ID, core.UpdateOpts{Status: core.StringPtr("completed")})
		}()
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
		got, _ := core.NewMoteManager(root).Read(a.ID)
		if got.Status != "completed" || got.Body != "short" || len(got.Tags) != 1 || got.Tags[0] != "x" {
			t.Fatalf("iteration %d: status=%q body=%q tags=%v", i, got.Status, got.Body, got.Tags)
		}
	}
}
