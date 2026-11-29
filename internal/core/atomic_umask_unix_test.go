// SPDX-License-Identifier: MIT
//go:build unix

package core

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Finding 5: new files honour the process umask.
func TestAtomicWrite_RespectsUmask(t *testing.T) {
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	path := filepath.Join(t.TempDir(), "f.txt")
	if err := AtomicWrite(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Errorf("perm under umask 077: got %v, want 0600", got)
	}
}
