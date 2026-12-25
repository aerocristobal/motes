// SPDX-License-Identifier: MIT
package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicWriteRelaxed_ReplacesContentAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.md")
	for _, want := range []string{"first", "second"} {
		if err := atomicWriteRelaxed(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("content = %q, want %q", got, want)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("want only the target file, got %d entries", len(entries))
	}
}
