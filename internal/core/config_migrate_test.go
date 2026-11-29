// SPDX-License-Identifier: MIT
package core

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const oldDefaultsConfig = `# project config
dream:
    pre_scan:
        content_similarity:
            min_score: 1   # similarity bar
            other: keep
linking:
    min_score: 0.1
    max_auto_links: 3
strata:
    retrieval:
        # relevance floor
        min_relevance_score: 0.3
`

// migrateTestRoot returns a project root and isolated global root.
func migrateTestRoot(t *testing.T) (root, globalRoot string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	globalRoot = filepath.Join(tmp, "global")
	if err := os.MkdirAll(globalRoot, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTE_GLOBAL_ROOT", globalRoot)
	root = filepath.Join(tmp, "proj", ".memory")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	return root, globalRoot
}

func writeCfg(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(content), 0640); err != nil {
		t.Fatal(err)
	}
	return p
}

func diffLineCount(a, b string) int {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	if len(al) != len(bl) {
		return -1
	}
	n := 0
	for i := range al {
		if al[i] != bl[i] {
			n++
		}
	}
	return n
}

func TestLoadConfig_MigratesOldBM25DefaultsInPlace(t *testing.T) {
	root, _ := migrateTestRoot(t)
	p := writeCfg(t, root, oldDefaultsConfig)

	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Dream.PreScan.ContentSimilarity.MinScore; got != DefaultContentSimilarityMinScore {
		t.Errorf("content_similarity.min_score = %v", got)
	}
	if cfg.Linking.MinScore != DefaultLinkingMinScore {
		t.Errorf("linking.min_score = %v", cfg.Linking.MinScore)
	}
	if cfg.Strata.Retrieval.MinRelevanceScore != DefaultRetrievalMinRelevanceScore {
		t.Errorf("min_relevance_score = %v", cfg.Strata.Retrieval.MinRelevanceScore)
	}

	data, _ := os.ReadFile(p)
	got := string(data)
	if n := diffLineCount(oldDefaultsConfig, got); n != 3 {
		t.Fatalf("changed lines = %d, want 3:\n%s", n, got)
	}
	for _, want := range []string{
		"            min_score: 3.0   # similarity bar\n",
		"    min_score: 6.0\n",
		"        # relevance floor\n",
		"        min_relevance_score: 3.0\n",
		"# project config\n",
		"            other: keep\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("file missing %q:\n%s", want, got)
		}
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0640 {
		t.Errorf("perm = %v, want 0640", st.Mode().Perm())
	}
}

func TestLoadConfig_LeavesExplicitNonDefaultBM25Values(t *testing.T) {
	root, _ := migrateTestRoot(t)
	content := "linking:\n    min_score: 0.5\n    max_auto_links: 3\n"
	p := writeCfg(t, root, content)

	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Linking.MinScore != 0.5 {
		t.Errorf("linking.min_score = %v, want 0.5", cfg.Linking.MinScore)
	}
	if data, _ := os.ReadFile(p); string(data) != content {
		t.Errorf("file modified:\n%s", data)
	}
}

func TestLoadConfig_BM25MigrationIsIdempotent(t *testing.T) {
	root, _ := migrateTestRoot(t)
	p := writeCfg(t, root, oldDefaultsConfig)
	if _, err := LoadConfig(root); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(p)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadConfig(root); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Error("second load changed bytes")
	}
	if st, _ := os.Stat(p); time.Since(st.ModTime()) < 30*time.Minute {
		t.Error("second load rewrote the file (mtime changed)")
	}
}

func TestLoadConfig_MigratesGlobalConfigLayer(t *testing.T) {
	root, globalRoot := migrateTestRoot(t)
	gp := writeCfg(t, globalRoot, "linking:\n    min_score: 0.1\n")

	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Linking.MinScore != DefaultLinkingMinScore {
		t.Errorf("linking.min_score = %v", cfg.Linking.MinScore)
	}
	if data, _ := os.ReadFile(gp); string(data) != "linking:\n    min_score: 6.0\n" {
		t.Errorf("global file = %q", data)
	}
}

func TestLoadConfig_MigratesIntAndFloatForms(t *testing.T) {
	root, _ := migrateTestRoot(t)
	p := writeCfg(t, root, "dream:\n  pre_scan:\n    content_similarity:\n      min_score: 1.0\nlinking:\n  min_score: 0.10\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Dream.PreScan.ContentSimilarity.MinScore != 3.0 || cfg.Linking.MinScore != 6.0 {
		t.Errorf("not migrated: %v %v", cfg.Dream.PreScan.ContentSimilarity.MinScore, cfg.Linking.MinScore)
	}
	data, _ := os.ReadFile(p)
	if string(data) != "dream:\n  pre_scan:\n    content_similarity:\n      min_score: 3.0\nlinking:\n  min_score: 6.0\n" {
		t.Errorf("file = %q", data)
	}

	root2, _ := migrateTestRoot(t)
	p2 := writeCfg(t, root2, "dream:\n  pre_scan:\n    content_similarity:\n      min_score: 1\n")
	if _, err := LoadConfig(root2); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p2); !strings.Contains(string(data), "min_score: 3.0\n") {
		t.Errorf("int form not migrated: %q", data)
	}
}

func TestLoadConfig_UnwritableConfigStillLoadsWithWarning(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("read-only directory is writable as root")
	}
	root, _ := migrateTestRoot(t)
	p := writeCfg(t, root, "linking:\n    min_score: 0.1\n")
	if err := os.Chmod(root, 0555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(root, 0755) }()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	cfg, lerr := LoadConfig(root)
	os.Stderr = orig
	_ = w.Close()
	out, _ := io.ReadAll(r)
	_ = r.Close()

	if lerr != nil {
		t.Fatalf("LoadConfig failed: %v", lerr)
	}
	if cfg.Linking.MinScore != DefaultLinkingMinScore {
		t.Errorf("in-memory value = %v, want new default", cfg.Linking.MinScore)
	}
	if !strings.HasPrefix(string(out), "warning:") {
		t.Errorf("stderr = %q, want warning", out)
	}
	if data, _ := os.ReadFile(p); string(data) != "linking:\n    min_score: 0.1\n" {
		t.Errorf("file should be untouched: %q", data)
	}
}

func TestMigrateBM25Thresholds_EdgeCases(t *testing.T) {
	for name, in := range map[string]string{
		"malformed":   "linking: [unclosed\n",
		"empty":       "",
		"quoted":      "linking:\n  min_score: \"0.1\"\n",
		"non-mapping": "- a\n- b\n",
		"string":      "linking:\n  min_score: abc\n",
	} {
		if out, changed := migrateBM25Thresholds([]byte(in)); changed || string(out) != in {
			t.Errorf("%s: changed=%v out=%q", name, changed, out)
		}
	}
	// No trailing newline and multibyte text earlier on the line.
	out, changed := migrateBM25Thresholds([]byte("linking:\n  min_score: 0.1"))
	if !changed || string(out) != "linking:\n  min_score: 6.0" {
		t.Errorf("no-newline: %v %q", changed, out)
	}
	if byteOffsetOfColumn([]byte("é: 1"), 4) != 4 {
		t.Error("multibyte column conversion wrong")
	}
	if byteOffsetOfColumn([]byte("ab"), 0) != -1 || byteOffsetOfColumn([]byte("ab"), 9) != -1 || byteOffsetOfColumn([]byte("ab"), 3) != 2 {
		t.Error("column bounds wrong")
	}
}
