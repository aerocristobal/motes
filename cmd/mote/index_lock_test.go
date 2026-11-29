// SPDX-License-Identifier: MIT
//go:build !windows

package main

import (
	"strings"
	"testing"
	"time"

	"motes/internal/core"
)

// motes-Tdn7xip41ghq2ai9r: plan, github import and auto-links follow the lock
// hierarchy (ops > mote) instead of writing links and the index unlocked.

// waitsForOps holds the ops lock, runs fn, checks it does not finish while ops
// is held (and so cannot deadlock on itself once it is released), then
// releases ops and requires fn to finish.
func waitsForOps(t *testing.T, mm *core.MoteManager, fn func() error) {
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
		t.Fatal("did not finish after ops was released (self-deadlock?)")
	}
}

func TestPlan_SequentialTakesOpsAndLinks(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	root := mustFindRoot()
	mm := core.NewMoteManager(root)
	parent, err := mm.Create("task", "Parent", core.CreateOpts{})
	if err != nil {
		t.Fatal(err)
	}

	oldChildren, oldSeq, oldTag := planChildren, planSequential, planTag
	planChildren, planSequential, planTag = []string{"one", "two"}, true, nil
	defer func() { planChildren, planSequential, planTag = oldChildren, oldSeq, oldTag }()

	waitsForOps(t, mm, func() error {
		var runErr error
		captureStdout(func() { runErr = runPlan(nil, []string{parent.ID}) })
		return runErr
	})

	children, err := core.NewMoteManager(root).Children(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	var one, two *core.Mote
	for _, c := range children {
		switch c.Title {
		case "one":
			one = c
		case "two":
			two = c
		}
	}
	if one == nil || two == nil {
		t.Fatalf("children = %v, want one and two", children)
	}
	if len(two.DependsOn) != 1 || two.DependsOn[0] != one.ID {
		t.Errorf("two.depends_on = %v, want [%s]", two.DependsOn, one.ID)
	}
	idx, _ := core.NewIndexManager(root).Load()
	found := false
	for _, e := range idx.Edges {
		if e.Source == two.ID && e.Target == one.ID && e.EdgeType == "depends_on" {
			found = true
		}
	}
	if !found {
		t.Errorf("index has no depends_on edge %s -> %s", two.ID, one.ID)
	}
}

func TestGithubImport_PhaseChainTakesOps(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	root := mustFindRoot()
	mm := core.NewMoteManager(root)
	issues := []githubIssue{
		{Number: 1, Title: "MVP work", State: "OPEN", Labels: []githubLabel{{Name: "phase:1-mvp"}}},
		{Number: 2, Title: "Later work", State: "OPEN", Labels: []githubLabel{{Name: "phase:2-enhanced"}}},
	}
	oldPhases := ghImportPhaseParents
	ghImportPhaseParents = true
	defer func() { ghImportPhaseParents = oldPhases }()

	waitsForOps(t, mm, func() error {
		captureStdout(func() {
			importGithubIssues(core.NewMoteManager(root), core.NewIndexManager(root), "test/repo", issues, map[string]bool{})
		})
		return nil
	})

	all, err := core.NewMoteManager(root).ReadAllParallel()
	if err != nil {
		t.Fatal(err)
	}
	linked := false
	for _, m := range all {
		if m.Size == "l" && len(m.DependsOn) == 1 {
			linked = true
		}
	}
	if !linked {
		t.Error("no phase parent depends_on the previous phase")
	}
}

// appendAutoLinks must not overwrite a change made to the mote after the
// caller read it (it used to write the caller's stale copy back).
func TestAppendAutoLinks_KeepsConcurrentUpdate(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	root := mustFindRoot()
	mm := core.NewMoteManager(root)
	for _, title := range []string{"JWT auth tokens", "JWT signing keys"} {
		if _, err := mm.Create("lesson", title, core.CreateOpts{Body: "JWT token rotation and expiry for auth"}); err != nil {
			t.Fatal(err)
		}
	}
	seedUnrelatedMotes(t, mm, 20)
	stale, err := mm.Create("lesson", "JWT token rotation", core.CreateOpts{
		Body: "Rotate JWT tokens every 24h to limit exposure window",
	})
	if err != nil {
		t.Fatal(err)
	}
	all, err := mm.ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	// Another writer changes the mote after `stale` was read.
	if err := mm.Update(stale.ID, core.UpdateOpts{Status: core.StringPtr("completed")}); err != nil {
		t.Fatal(err)
	}
	if err := appendAutoLinks(mm, stale, all, core.DefaultConfig()); err != nil {
		t.Fatalf("appendAutoLinks: %v", err)
	}

	got, err := core.NewMoteManager(root).Read(stale.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "completed" {
		t.Errorf("status = %q, want completed (concurrent update lost)", got.Status)
	}
	if !strings.Contains(got.Body, "See also:") {
		t.Errorf("body has no auto-links: %q", got.Body)
	}
}

// A failed locked append is returned and leaves the in-memory body untouched.
func TestAppendAutoLinks_ErrorLeavesBodyUnchanged(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	root := mustFindRoot()
	mm := core.NewMoteManager(root)
	for _, title := range []string{"JWT auth tokens", "JWT signing keys"} {
		if _, err := mm.Create("lesson", title, core.CreateOpts{Body: "JWT token rotation and expiry for auth"}); err != nil {
			t.Fatal(err)
		}
	}
	seedUnrelatedMotes(t, mm, 20)
	m, err := mm.Create("lesson", "JWT token rotation", core.CreateOpts{
		Body: "Rotate JWT tokens every 24h to limit exposure window",
	})
	if err != nil {
		t.Fatal(err)
	}
	all, _ := mm.ReadAll()
	want := m.Body
	// The mote vanishes before the append (e.g. a concurrent delete).
	if err := mm.DeleteLocked(m.ID, core.NewIndexManager(root)); err != nil {
		t.Fatal(err)
	}
	if err := appendAutoLinks(mm, m, all, core.DefaultConfig()); err == nil {
		t.Fatal("expected error appending to a deleted mote")
	}
	if m.Body != want {
		t.Errorf("body mutated despite failed append: %q", m.Body)
	}
}

// If the post-create update fails, the error says the fields were not applied.
func TestApplyPostCreate_FailureReturnsError(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(mustFindRoot())
	err := applyPostCreate(mm, "no-such-mote", core.UpdateOpts{Status: core.StringPtr("completed")})
	if err == nil || !strings.Contains(err.Error(), "none were applied") {
		t.Fatalf("err = %v, want post-create failure", err)
	}
}
