// SPDX-License-Identifier: MIT
package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Finding 4: signals defined in the global config must survive the first
// AppendProjectSignal on a project that has no priming.signals.
func TestAppendProjectSignal_SeedsFromGlobalInherited(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MOTE_GLOBAL_ROOT", "")
	t.Setenv("MOTE_AGENT_KIND", "")
	if err := os.MkdirAll(filepath.Join(home, ".motes"), 0755); err != nil {
		t.Fatal(err)
	}
	global := "priming:\n  signals:\n    - name: global_only\n      type: co_access\n      trigger_tags: [g]\n      boost_tags: [h]\n      boost_amount: 0.2\n"
	if err := os.WriteFile(filepath.Join(home, ".motes", "config.yaml"), []byte(global), 0644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("dream:\n  review_mode: manual\n"), 0644); err != nil {
		t.Fatal(err)
	}
	s := SignalConfig{Name: "new_sig", Type: "co_access", TriggerTags: []string{"a"}, BoostTags: []string{"b"}, BoostAmount: 0.3}
	if err := AppendProjectSignal(root, s); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, sg := range cfg.Priming.Signals {
		names = append(names, sg.Name)
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "global_only") || !strings.Contains(joined, "new_sig") {
		t.Errorf("effective signals lost global/new entries: %v", names)
	}
}

// Finding 6: migration writes through a symlinked config.yaml.
func TestMergeConfigFile_MigrationKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("linking:\n  min_score: 0.1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	cfg := DefaultConfig()
	if err := mergeConfigFile(cfg, link); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config.yaml is no longer a symlink: %v %v", fi, err)
	}
	data, _ := os.ReadFile(target)
	if strings.Contains(string(data), "min_score: 0.1\n") {
		t.Errorf("symlink target not migrated: %q", data)
	}
}

// Finding 14: anchors/aliases/merge keys in unknown frontmatter keys re-save cleanly.
func TestParseMote_ExtraKeysWithAliasesRoundTrip(t *testing.T) {
	cases := map[string]string{
		"alias to typed field": "id: m1\ntitle: &t Hello\ntype: lesson\nalias_title: *t\n",
		"merge key":            "id: m1\ntitle: x\ntype: lesson\nbase: &base\n  a: 1\n  b: 2\nderived:\n  <<: *base\n  c: 3\n",
		"anchor in unknown":    "id: m1\ntitle: x\ntype: lesson\nfirst: &anc [1, 2]\nsecond: *anc\n",
		"merge of typed field": "id: m1\ntitle: x\ntype: lesson\nmeta: &m {k: v}\nother:\n  <<: *m\n",
	}
	for name, fm := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "m.md")
			if err := os.WriteFile(p, []byte("---\n"+fm+"---\nbody\n"), 0644); err != nil {
				t.Fatal(err)
			}
			m, err := ParseMote(p)
			if err != nil {
				t.Fatal(err)
			}
			out, err := SerializeMote(m)
			if err != nil {
				t.Fatal(err)
			}
			m2p := filepath.Join(t.TempDir(), "m2.md")
			if err := os.WriteFile(m2p, out, 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := ParseMote(m2p); err != nil {
				t.Fatalf("re-parse failed: %v\n%s", err, out)
			}
		})
	}
}

// Finding 15: two old defaults on one flow-style line.
func TestMigrateBM25Thresholds_FlowStyleTwoEdits(t *testing.T) {
	in := []byte("{dream: {pre_scan: {content_similarity: {min_score: 1}}}, linking: {min_score: 0.1}}\n")
	out, changed := migrateBM25Thresholds(in)
	if !changed {
		t.Fatal("expected change")
	}
	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("invalid YAML: %v\n%s", err, out)
	}
	if cfg.Linking.MinScore != DefaultLinkingMinScore || cfg.Dream.PreScan.ContentSimilarity.MinScore != DefaultContentSimilarityMinScore {
		t.Errorf("both values not replaced: %s", out)
	}
}
