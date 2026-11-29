// SPDX-License-Identifier: MIT
package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const signalFixture = `# Project config for motes
# keep this header

priming:
  # signals tuned by hand
  signals:
    - name: git_branch
      type: built_in # branch matcher
dream:
  # review mode comment
  review_mode: manual
`

// Scenario 7: Adding a signal keeps the comments in the project config.
func TestAppendProjectSignal_PreservesComments(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(path, []byte(signalFixture), 0644); err != nil {
		t.Fatal(err)
	}

	s := SignalConfig{Name: "bm25-strata", Type: "co_access", TriggerTags: []string{"bm25"}, BoostTags: []string{"strata"}, BoostAmount: 0.3}
	if err := AppendProjectSignal(root, s); err != nil {
		t.Fatal(err)
	}

	data, _ := os.ReadFile(path)
	out := string(data)
	for _, c := range []string{"# Project config for motes", "# keep this header", "# signals tuned by hand", "# branch matcher", "# review mode comment"} {
		if !strings.Contains(out, c) {
			t.Errorf("comment %q lost:\n%s", c, out)
		}
	}
	if strings.Index(out, "priming:") > strings.Index(out, "dream:") {
		t.Errorf("key order changed:\n%s", out)
	}
	sigs, err := LoadProjectSignals(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 2 || sigs[1].Name != "bm25-strata" || sigs[1].TriggerTags[0] != "bm25" || sigs[1].BoostTags[0] != "strata" {
		t.Errorf("unexpected signals: %+v", sigs)
	}
}

func TestAppendProjectSignal_CreatesMissingStructure(t *testing.T) {
	s := SignalConfig{Name: "a", Type: "co_access", TriggerTags: []string{"x"}, BoostTags: []string{"y"}}
	cases := map[string]string{
		"no file":        "",
		"no priming":     "dream:\n  review_mode: auto\n",
		"no signals":     "priming: {}\n",
		"null signals":   "priming:\n  signals:\n",
		"empty document": "# only a comment\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if name != "no file" {
				if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := AppendProjectSignal(root, s); err != nil {
				t.Fatal(err)
			}
			sigs, err := LoadProjectSignals(root)
			// A newly created signals list is seeded with the built-in defaults
			// (a project list replaces the default list on load).
			want := len(DefaultConfig().Priming.Signals) + 1
			if err != nil || len(sigs) != want || sigs[want-1].Name != "a" || sigs[0].Name != "git_branch" {
				t.Fatalf("got %+v, err %v", sigs, err)
			}
			loaded, err := LoadConfig(root)
			if err != nil || len(loaded.Priming.Signals) != want {
				t.Errorf("loaded config lost built-in signals: %+v, err %v", loaded.Priming.Signals, err)
			}
			if name == "no priming" {
				data, _ := os.ReadFile(filepath.Join(root, "config.yaml"))
				if !strings.Contains(string(data), "review_mode: auto") {
					t.Errorf("existing keys lost:\n%s", data)
				}
			}
			if _, err := LoadConfig(root); err != nil {
				t.Errorf("result not loadable: %v", err)
			}
		})
	}
}

func TestAppendProjectSignal_DoesNotMergeGlobalLayer(t *testing.T) {
	global := t.TempDir()
	t.Setenv("MOTE_GLOBAL_ROOT", global)
	if err := os.WriteFile(filepath.Join(global, "config.yaml"), []byte("dream:\n  review_mode: auto\n"), 0644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	s := SignalConfig{Name: "a", Type: "co_access", TriggerTags: []string{"x"}, BoostTags: []string{"y"}}
	if err := AppendProjectSignal(root, s); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "config.yaml"))
	if strings.Contains(string(data), "review_mode") || strings.Contains(string(data), "dream") {
		t.Errorf("global/default values leaked into project config:\n%s", data)
	}
}

func TestAppendProjectSignal_MalformedYAML(t *testing.T) {
	root := t.TempDir()
	bad := "priming: [unclosed\n"
	path := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(path, []byte(bad), 0644); err != nil {
		t.Fatal(err)
	}
	if err := AppendProjectSignal(root, SignalConfig{Name: "a"}); err == nil {
		t.Fatal("expected error")
	}
	if data, _ := os.ReadFile(path); string(data) != bad {
		t.Error("file modified on error")
	}
	if _, err := LoadProjectSignals(root); err == nil {
		t.Error("expected load error")
	}
}

func TestAppendProjectSignal_UnexpectedShapes(t *testing.T) {
	for name, content := range map[string]string{
		"root not mapping":    "- a\n- b\n",
		"priming not mapping": "priming: 3\n",
		"signals not seq":     "priming:\n  signals: nope\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "config.yaml")
			if err := os.WriteFile(path, []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
			if err := AppendProjectSignal(root, SignalConfig{Name: "a"}); err == nil {
				t.Fatal("expected error")
			}
			if data, _ := os.ReadFile(path); string(data) != content {
				t.Error("file modified on error")
			}
		})
	}
}

func TestLoadProjectSignals_ReadError(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "config.yaml"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProjectSignals(root); err == nil {
		t.Fatal("expected read error")
	}
	if sigs, err := LoadProjectSignals(t.TempDir()); err != nil || sigs != nil {
		t.Errorf("missing file: %v, %v", sigs, err)
	}
}
