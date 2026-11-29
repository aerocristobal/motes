// SPDX-License-Identifier: MIT
//go:build !windows

package main

import (
	"os"
	"testing"
	"time"

	"motes/internal/core"
)

// STORY-LOCK-001: `mote update --add-tag` must read the existing tags only
// after it holds the mote lock. We hold the lock, let the command start, change
// the tags on disk behind its back, then release; all three tags must survive.
func TestUpdate_TagMergeHappensInsideMoteLock(t *testing.T) {
	memDir, cleanup := setupIntegrationTest(t)
	defer cleanup()

	mm := core.NewMoteManager(memDir)
	m, err := mm.Create("task", "tag race", core.CreateOpts{Tags: []string{"base"}})
	if err != nil {
		t.Fatal(err)
	}

	lock, err := mm.LockMote(m.ID)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		rootCmd.SetArgs([]string{"update", m.ID, "--add-tag", "from-cli"})
		rootCmd.SilenceErrors = true
		rootCmd.SilenceUsage = true
		done <- rootCmd.Execute()
	}()
	time.Sleep(300 * time.Millisecond) // the command is now past flag parsing

	// Another agent's write, made while we hold the lock.
	cur, err := mm.Read(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	cur.Tags = append(cur.Tags, "from-other-agent")
	data, err := core.SerializeMote(cur)
	if err != nil {
		t.Fatal(err)
	}
	path, _ := mm.MoteFilePath(m.ID)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	_ = lock.Unlock()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("update: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("update did not finish")
	}

	got, err := mm.Read(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"base": true, "from-other-agent": true, "from-cli": true}
	for _, tag := range got.Tags {
		delete(want, tag)
	}
	if len(want) != 0 {
		t.Errorf("tags = %v, missing %v (tag merge read outside the lock)", got.Tags, want)
	}
}
