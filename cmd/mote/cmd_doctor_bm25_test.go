// SPDX-License-Identifier: MIT
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motes/internal/core"
)

func writeCfg(t *testing.T, dir, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBM25OverrideAdvisories(t *testing.T) {
	tmp := t.TempDir()
	cases := []struct {
		name string
		yaml string
		want []string // substrings of keys expected to be flagged
	}{
		{"all three old-scale", "dream:\n  pre_scan:\n    content_similarity:\n      min_score: 1.0\nlinking:\n  min_score: 0.1\nstrata:\n  retrieval:\n    min_relevance_score: 0.3\n",
			[]string{"dream.pre_scan.content_similarity.min_score", "linking.min_score", "strata.retrieval.min_relevance_score"}},
		{"integer value below scale", "linking:\n  min_score: 1\n", []string{"linking.min_score"}},
		{"at half of default is fine", "linking:\n  min_score: 3.0\nstrata:\n  retrieval:\n    min_relevance_score: 1.5\n", nil},
		{"above default is fine", "linking:\n  min_score: 12\n", nil},
		{"unrelated keys only", "linking:\n  max_auto_links: 3\n", nil},
		{"absent keys", "dream:\n  provider: {}\n", nil},
		{"non numeric ignored", "linking:\n  min_score: high\n", nil},
		{"malformed yaml ignored", "linking: [unclosed\n", nil},
		{"empty file", "", nil},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := writeCfg(t, filepath.Join(tmp, string(rune('a'+i))), c.yaml)
			got := bm25OverrideAdvisories([]string{p})
			if len(got) != len(c.want) {
				t.Fatalf("got %d advisories %v, want %d", len(got), got, len(c.want))
			}
			for j, w := range c.want {
				if !strings.Contains(got[j], w) || !strings.Contains(got[j], p) {
					t.Errorf("advisory %d = %q, want key %s and file path", j, got[j], w)
				}
			}
		})
	}
}

func TestBM25OverrideAdvisories_MissingFile(t *testing.T) {
	if got := bm25OverrideAdvisories([]string{filepath.Join(t.TempDir(), "nope.yaml")}); len(got) != 0 {
		t.Errorf("missing file should yield nothing, got %v", got)
	}
}

func TestBM25OverrideAdvisories_DoesNotModifyFile(t *testing.T) {
	p := writeCfg(t, t.TempDir(), "linking:\n  min_score: 0.1\n")
	before, _ := os.ReadFile(p)
	_ = bm25OverrideAdvisories([]string{p})
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Error("advisory must not rewrite config")
	}
}

// Wired into runDoctorAdvisories: explicit keys in the global and project
// config are reported; keys inherited from defaults are not.
func TestRunDoctorAdvisories_IncludesBM25Overrides(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	global := t.TempDir()
	t.Setenv("MOTE_GLOBAL_ROOT", global)
	writeCfg(t, global, "strata:\n  retrieval:\n    min_relevance_score: 0.3\n")

	proj := t.TempDir()
	writeCfg(t, filepath.Join(proj, ".memory"), "linking:\n  min_score: 0.1\n")
	orig, _ := os.Getwd()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(orig) }()

	moteMap := map[string]*core.Mote{"m1": {ID: "m1", Title: "t", Status: "active"}}
	var joined string
	for _, a := range runDoctorAdvisories(&core.EdgeIndex{}, moteMap, core.DefaultConfig()) {
		joined += a + "\n"
	}
	for _, k := range []string{"linking.min_score", "strata.retrieval.min_relevance_score"} {
		if !strings.Contains(joined, k) {
			t.Errorf("expected advisory for %s, got:\n%s", k, joined)
		}
	}
	if strings.Contains(joined, "dream.pre_scan.content_similarity.min_score") {
		t.Errorf("inherited default must not be flagged:\n%s", joined)
	}
}

func TestGlobalConfigPath(t *testing.T) {
	t.Setenv("MOTE_GLOBAL_ROOT", "/tmp/g")
	if got := globalConfigPath(); got != "/tmp/g/config.yaml" {
		t.Errorf("override: got %q", got)
	}
	// In a test binary with no override, never resolve against the real home.
	t.Setenv("MOTE_GLOBAL_ROOT", "")
	if got := globalConfigPath(); got != "" {
		t.Errorf("test binary without override should return \"\", got %q", got)
	}
}

func TestGlobalConfigPathFor(t *testing.T) {
	cases := []struct {
		override, home string
		testBin        bool
		want           string
	}{
		{"/g", "/h", false, "/g/config.yaml"},
		{"", "/h", false, "/h/.motes/config.yaml"},
		{"", "/h", true, ""},
		{"", "", false, ""},
	}
	for _, c := range cases {
		if got := globalConfigPathFor(c.override, c.home, c.testBin); got != c.want {
			t.Errorf("globalConfigPathFor(%q,%q,%v) = %q, want %q", c.override, c.home, c.testBin, got, c.want)
		}
	}
}

// Global root == project root (as in single-dir test setups) reports once.
func TestRunDoctorBM25Advisories_DedupesSameFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	proj := t.TempDir()
	mem := filepath.Join(proj, ".memory")
	writeCfg(t, mem, "linking:\n  min_score: 0.1\n")
	t.Setenv("MOTE_GLOBAL_ROOT", mem)
	orig, _ := os.Getwd()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(orig) }()
	if got := runDoctorBM25Advisories(); len(got) != 1 {
		t.Errorf("want 1 advisory, got %v", got)
	}
}
