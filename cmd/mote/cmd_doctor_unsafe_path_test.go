// SPDX-License-Identifier: MIT
// STORY-HARD-003 — unsafe instruction-doc paths surface as unsafe_path issues

package main

import (
	"os"
	"path/filepath"
	"testing"

	"motes/internal/core"
)

func TestRunInstructionDocsCheck_UnsafePathCategory(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "CLAUDE.md"), []byte("## Shared\nx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := core.InstructionDocsConfig{
		SharedSections: []string{"## Shared"},
		ComparePeers:   []string{"CLAUDE.md", "../outside.md"},
	}
	for _, fix := range []bool{false, true} {
		issues := runInstructionDocsCheck(root, cfg, fix, false)
		if len(issues) != 1 || issues[0].Category != "unsafe_path" {
			t.Fatalf("fix=%v: want one unsafe_path issue, got %+v", fix, issues)
		}
	}
	if _, err := os.Stat(filepath.Join(parent, "outside.md")); err == nil {
		t.Fatal("file created outside project")
	}
}
