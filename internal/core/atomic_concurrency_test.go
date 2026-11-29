// SPDX-License-Identifier: MIT
// STORY: STORY-HARD-001
package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// listTempFiles returns names in dir ending in ".tmp".
func listTempFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestAtomicWrite_ReplacesContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(path, []byte("old content"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(path, []byte("new"), 0644); err != nil {
		t.Fatalf("AtomicWrite: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "new" {
		t.Errorf("got %q, want %q", got, "new")
	}
}

func TestAtomicWrite_KeepsPermissions(t *testing.T) {
	for _, perm := range []os.FileMode{0644, 0600, 0640} {
		path := filepath.Join(t.TempDir(), "f.txt")
		if err := AtomicWrite(path, []byte("x"), perm); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != perm {
			t.Errorf("perm: got %v, want %v", info.Mode().Perm(), perm)
		}
	}
}

func TestAtomicWrite_ConcurrentWritersAllSucceed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.txt")
	const n = 20
	errs := make([]error, n)
	var ready, wg sync.WaitGroup
	start := make(chan struct{})
	ready.Add(n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			data := bytes.Repeat([]byte(fmt.Sprintf("writer-%02d|", i)), 20000)
			ready.Done()
			<-start
			errs[i] = AtomicWrite(path, data, 0644)
		}(i)
	}
	ready.Wait()
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("writer %d: %v", i, err)
		}
	}
}

func TestAtomicWrite_ConcurrentResultIsOneWholeVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.txt")
	const n = 20
	want := make(map[string]bool, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		data := bytes.Repeat([]byte(fmt.Sprintf("writer-%02d|", i)), 20000)
		want[string(data)] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = AtomicWrite(path, data, 0644)
		}()
	}
	close(start)
	wg.Wait()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !want[string(got)] {
		t.Errorf("file (%d bytes) is not exactly one writer's complete content", len(got))
	}
}

func TestAtomicWrite_LeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	for i := 0; i < 50; i++ {
		if err := AtomicWrite(path, []byte(fmt.Sprintf("v%d", i)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("expected only the target file, got %v", names)
	}
	if tmp := listTempFiles(t, dir); len(tmp) != 0 {
		t.Errorf("leftover temp files: %v", tmp)
	}
}

func TestAtomicWrite_ReadOnlyDirErrorsAndCleansUp(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(path, []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0755) })

	if err := AtomicWrite(path, []byte("changed"), 0644); err == nil {
		t.Fatal("expected error writing into read-only dir")
	}
	got, _ := os.ReadFile(path)
	if string(got) != "original" {
		t.Errorf("original modified: %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("expected only original file, got %d entries", len(entries))
	}
}

func TestAtomicWrite_CreatesMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.txt")
	if err := AtomicWrite(path, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "hello" {
		t.Errorf("got %q, err %v", got, err)
	}
}

func TestAtomicWrite_RenameFailureRemovesTemp(t *testing.T) {
	dir := t.TempDir()
	// Target is a non-empty directory, so renaming a file over it fails.
	target := filepath.Join(dir, "target")
	if err := os.MkdirAll(filepath.Join(target, "child"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(target, []byte("data"), 0644); err == nil {
		t.Fatal("expected rename error")
	}
	if tmp := listTempFiles(t, dir); len(tmp) != 0 {
		t.Errorf("leftover temp files: %v", tmp)
	}
}

// BenchmarkFlushAccessBatch_1000Motes measures the access-batch flush path
// (one AtomicWrite per mote plus a snapshot write) for 1000 motes.
func BenchmarkFlushAccessBatch_1000Motes(b *testing.B) {
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		root := filepath.Join(b.TempDir(), ".memory")
		if err := os.MkdirAll(filepath.Join(root, "nodes"), 0755); err != nil {
			b.Fatal(err)
		}
		mm := NewMoteManager(root)
		mm.SetGlobalRoot(root)
		for j := 0; j < 1000; j++ {
			m, err := mm.Create("lesson", fmt.Sprintf("Bench %d", j), CreateOpts{})
			if err != nil {
				b.Fatal(err)
			}
			if err := mm.AppendAccessBatch(m.ID); err != nil {
				b.Fatal(err)
			}
		}
		b.StartTimer()
		if err := mm.FlushAccessBatch(); err != nil {
			b.Fatal(err)
		}
	}
}
