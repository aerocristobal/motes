// SPDX-License-Identifier: MIT
// STORY-HARD-003 — untrusted instruction-doc paths

package doctor

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motes/internal/core"
)

const hardSection = "## Shared"

func hardDoc(body string) string { return "# T\n\n" + hardSection + "\n" + body + "\n" }

// sandbox makes <parent>/project and a sentinel file in <parent>.
func sandbox(t *testing.T) (parent, root, sentinel string) {
	t.Helper()
	parent = t.TempDir()
	root = filepath.Join(parent, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel = filepath.Join(parent, "outside.md")
	if err := os.WriteFile(sentinel, []byte(hardDoc("outside original")), 0o644); err != nil {
		t.Fatal(err)
	}
	return
}

func hardWrite(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hardCfg(auth string, peers ...string) core.InstructionDocsConfig {
	return core.InstructionDocsConfig{SharedSections: []string{hardSection}, AuthoritativeFile: auth, ComparePeers: peers}
}

func hasUnsafe(err error) bool {
	var u *UnsafePathError
	return errors.As(err, &u)
}

func snapshot(t *testing.T, p string) ([]byte, time.Time) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return b, fi.ModTime()
}

func assertUntouched(t *testing.T, p string, b []byte, mt time.Time) {
	t.Helper()
	b2, mt2 := snapshot(t, p)
	if !bytes.Equal(b, b2) || !mt.Equal(mt2) {
		t.Fatalf("%s was modified", p)
	}
}

func TestSafeProjectPath(t *testing.T) {
	_, root, _ := sandbox(t)
	cases := []struct {
		rel string
		ok  bool
	}{
		{"CLAUDE.md", true},
		{"docs/AGENTS.md", true},
		{"docs/new/dir/x.md", true},
		{"../outside.md", false},
		{"/etc/passwd", false},
		{"docs/../../escape.md", false},
		{"", false},
		{"..", false},
	}
	for _, tc := range cases {
		t.Run(tc.rel, func(t *testing.T) {
			got, err := safeProjectPath(root, tc.rel)
			if tc.ok {
				if err != nil {
					t.Fatalf("expected ok, got %v", err)
				}
				if got != filepath.Join(root, tc.rel) {
					t.Fatalf("unexpected path %q", got)
				}
				return
			}
			if !hasUnsafe(err) {
				t.Fatalf("expected UnsafePathError, got %v", err)
			}
		})
	}
}

func TestSafeProjectPath_SymlinkEscape(t *testing.T) {
	parent, root, _ := sandbox(t)
	other := filepath.Join(parent, "elsewhere")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "t.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustLink := func(target, name string) {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	mustLink(filepath.Join(other, "t.md"), "file-link.md")
	mustLink(other, "dir-link")
	mustLink(filepath.Join(other, "missing.md"), "dangling.md")
	hardWrite(t, root, "real.md", "r")
	mustLink("real.md", "inner-link.md")

	for _, rel := range []string{"file-link.md", "dir-link/t.md", "dir-link/new.md", "dangling.md"} {
		if _, err := safeProjectPath(root, rel); !hasUnsafe(err) {
			t.Errorf("%s: expected UnsafePathError, got %v", rel, err)
		}
	}
	if _, err := safeProjectPath(root, "inner-link.md"); err != nil {
		t.Errorf("inner symlink should be allowed: %v", err)
	}
}

// Scenario 1: normal instruction files are compared and repaired.
func TestInstructionDocs_InProjectFilesRepaired(t *testing.T) {
	_, root, _ := sandbox(t)
	hardWrite(t, root, "CLAUDE.md", hardDoc("canonical"))
	hardWrite(t, root, "AGENTS.md", hardDoc("stale"))
	cfg := hardCfg("CLAUDE.md", "CLAUDE.md", "AGENTS.md")
	if _, err := FixInstructionDocs(root, cfg); err != nil {
		t.Fatal(err)
	}
	if got := mustReadFile(t, filepath.Join(root, "AGENTS.md")); !strings.Contains(got, "canonical") {
		t.Fatalf("AGENTS.md not repaired: %q", got)
	}
	if _, err := CheckInstructionDocs(root, cfg); err != nil {
		t.Fatalf("check after fix: %v", err)
	}
}

// Scenario Outline: escaping peers are refused, reported, and never touched.
func TestInstructionDocs_EscapingPeerRefused(t *testing.T) {
	for _, bad := range []string{"../outside.md", "/etc/passwd", "docs/../../escape.md"} {
		t.Run(bad, func(t *testing.T) {
			parent, root, sentinel := sandbox(t)
			hardWrite(t, root, "CLAUDE.md", hardDoc("canonical"))
			hardWrite(t, root, "AGENTS.md", hardDoc("stale"))
			sb, smt := snapshot(t, sentinel)
			escape := filepath.Join(parent, "escape.md")
			cfg := hardCfg("CLAUDE.md", "CLAUDE.md", "AGENTS.md", bad)
			if _, err := FixInstructionDocs(root, cfg); err != nil {
				t.Fatal(err)
			}
			_, err := CheckInstructionDocs(root, cfg)
			if !hasUnsafe(err) {
				t.Fatalf("expected UnsafePathError, got %v", err)
			}
			assertUntouched(t, sentinel, sb, smt)
			if _, serr := os.Stat(escape); serr == nil {
				t.Fatal("escape.md created outside project")
			}
			if got := mustReadFile(t, filepath.Join(root, "AGENTS.md")); !strings.Contains(got, "canonical") {
				t.Fatalf("safe peer not repaired: %q", got)
			}
		})
	}
}

func TestFixInstructionDocs_RefusesEscapingPeer(t *testing.T) {
	_, root, sentinel := sandbox(t)
	hardWrite(t, root, "CLAUDE.md", hardDoc("canonical"))
	sb, smt := snapshot(t, sentinel)
	cfg := hardCfg("CLAUDE.md", "CLAUDE.md", "../outside.md")
	verbose, err := FixInstructionDocs(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(verbose, "\n"), "unsafe") {
		t.Fatalf("expected unsafe note in verbose: %v", verbose)
	}
	assertUntouched(t, sentinel, sb, smt)
}

func TestFixInstructionDocs_RefusesEscapingAuthoritative(t *testing.T) {
	_, root, sentinel := sandbox(t)
	hardWrite(t, root, "AGENTS.md", hardDoc("stale"))
	sb, smt := snapshot(t, sentinel)
	cfg := hardCfg("../outside.md", "AGENTS.md")
	if _, err := FixInstructionDocs(root, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckInstructionDocs(root, cfg); !hasUnsafe(err) {
		t.Fatalf("expected UnsafePathError, got %v", err)
	}
	assertUntouched(t, sentinel, sb, smt)
	if got := mustReadFile(t, filepath.Join(root, "AGENTS.md")); !strings.Contains(got, "stale") {
		t.Fatal("AGENTS.md should not be rewritten from an unsafe authority")
	}
}

func TestFixInstructionDocs_SymlinkEscapeNotWritten(t *testing.T) {
	_, root, sentinel := sandbox(t)
	hardWrite(t, root, "CLAUDE.md", hardDoc("canonical"))
	if err := os.Symlink(sentinel, filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	sb, smt := snapshot(t, sentinel)
	cfg := hardCfg("CLAUDE.md", "CLAUDE.md", "AGENTS.md")
	if _, err := FixInstructionDocs(root, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckInstructionDocs(root, cfg); !hasUnsafe(err) {
		t.Fatalf("expected UnsafePathError, got %v", err)
	}
	assertUntouched(t, sentinel, sb, smt)
}

// Scenario 2: nested project paths are allowed.
func TestInstructionDocs_NestedPathAllowed(t *testing.T) {
	_, root, _ := sandbox(t)
	hardWrite(t, root, "CLAUDE.md", hardDoc("canonical"))
	hardWrite(t, root, "docs/AGENTS.md", hardDoc("canonical"))
	cfg := hardCfg("CLAUDE.md", "CLAUDE.md", "docs/AGENTS.md")
	if _, err := CheckInstructionDocs(root, cfg); err != nil {
		t.Fatalf("nested path should compare cleanly: %v", err)
	}
	hardWrite(t, root, "docs/AGENTS.md", hardDoc("drifted"))
	_, err := CheckInstructionDocs(root, cfg)
	var d *DriftError
	if !errors.As(err, &d) {
		t.Fatalf("expected drift for nested file, got %v", err)
	}
}
