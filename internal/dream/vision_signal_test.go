// SPDX-License-Identifier: MIT
package dream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motes/internal/core"
)

const signalConfigFixture = `# Project config
# hand-written comment
priming:
  # signals live here
  signals:
    - name: git_branch
      type: built_in
`

func sig(trigger, boost []string) core.SignalConfig {
	return core.SignalConfig{Name: "s", Type: "co_access", TriggerTags: trigger, BoostTags: boost}
}

// Scenario 1: A signal with distinct trigger and boost tags is added.
func TestValidateSignalVision_DistinctTagsAccepted(t *testing.T) {
	trigger, boost, err := validateSignalVision(Vision{Type: "signal", Tags: []string{"bm25", "strata", "bm25", "scoring"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(trigger) != 1 || trigger[0] != "bm25" {
		t.Errorf("trigger = %v", trigger)
	}
	if len(boost) != 2 || boost[0] != "strata" || boost[1] != "scoring" {
		t.Errorf("boost = %v", boost)
	}
}

// Scenario 2: A signal with no tags is rejected.
func TestValidateSignalVision_EmptyTagsRejected(t *testing.T) {
	if _, _, err := validateSignalVision(Vision{Type: "signal"}, nil); err == nil {
		t.Fatal("expected rejection")
	}
}

// Scenario 3: A signal whose trigger and boost tags are identical is rejected.
func TestValidateSignalVision_IdenticalTagsRejected(t *testing.T) {
	for name, tags := range map[string][]string{
		"single tag":     {"bm25"},
		"repeated tag":   {"bm25", "bm25"},
		"repeated twice": {"bm25", "bm25", "bm25"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := validateSignalVision(Vision{Type: "signal", Tags: tags}, nil); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

// Scenario 4: A signal identical to an existing one is not added twice.
func TestValidateSignalVision_DuplicateRejected(t *testing.T) {
	existing := []core.SignalConfig{sig([]string{"bm25"}, []string{"strata", "scoring"})}
	v := Vision{Type: "signal", Tags: []string{"bm25", "scoring", "strata"}} // boost order differs
	if _, _, err := validateSignalVision(v, existing); err == nil {
		t.Fatal("expected duplicate rejection")
	}
	// A different boost set is not a duplicate.
	v2 := Vision{Type: "signal", Tags: []string{"bm25", "strata"}}
	if _, _, err := validateSignalVision(v2, existing); err != nil {
		t.Fatalf("unexpected rejection: %v", err)
	}
}

// Scenario 5: A signal with a tag that is not a valid tag is rejected.
func TestValidateSignalVision_InvalidTagRejected(t *testing.T) {
	v := Vision{Type: "signal", Tags: []string{"bm25", "has space"}}
	if _, _, err := validateSignalVision(v, nil); err == nil {
		t.Fatal("expected rejection")
	}
}

func writeSignalFixture(t *testing.T) (string, string) {
	t.Helper()
	root, _, _, _ := setupApplyTest(t)
	path := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(path, []byte(signalConfigFixture), 0644); err != nil {
		t.Fatal(err)
	}
	return root, path
}

func projectSignals(t *testing.T, root string) []core.SignalConfig {
	t.Helper()
	s, err := core.LoadProjectSignals(root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Scenarios 1 and 7 through ApplyVision: valid signal lands in the project file with comments intact.
func TestApplyVision_ValidSignalWritten_CommentsPreserved(t *testing.T) {
	root, path := writeSignalFixture(t)
	cfg := core.DefaultConfig()
	before := len(cfg.Priming.Signals)

	v := Vision{Type: "signal", Action: "bm25-strata", Tags: []string{"bm25", "strata"}, Rationale: "co-accessed"}
	if err := ApplyVision(v, nil, nil, root, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, c := range []string{"# Project config", "# hand-written comment", "# signals live here"} {
		if !strings.Contains(string(data), c) {
			t.Errorf("comment %q lost:\n%s", c, data)
		}
	}
	sigs := projectSignals(t, root)
	last := sigs[len(sigs)-1]
	if len(sigs) != 2 || last.TriggerTags[0] != "bm25" || last.BoostTags[0] != "strata" || last.Type != "co_access" {
		t.Errorf("unexpected signals %+v", sigs)
	}
	if len(cfg.Priming.Signals) != before+1 {
		t.Errorf("in-memory signals not appended")
	}
	// Merged defaults must not leak into the project file.
	if strings.Contains(string(data), "dream:") {
		t.Errorf("merged config leaked into project file:\n%s", data)
	}
}

// Scenario 4 end to end, including in-batch dedupe via the in-memory config.
func TestApplyVision_DuplicateSignalsInBatchAndFile(t *testing.T) {
	root, _ := writeSignalFixture(t)
	cfg := core.DefaultConfig()
	v := Vision{Type: "signal", Action: "a", Tags: []string{"bm25", "strata"}}
	if err := ApplyVision(v, nil, nil, root, cfg); err != nil {
		t.Fatal(err)
	}
	if err := ApplyVision(v, nil, nil, root, cfg); err == nil {
		t.Fatal("in-batch duplicate should be rejected")
	}
	// Fresh in-memory cfg: duplicate is still caught from the project file.
	if err := ApplyVision(v, nil, nil, root, core.DefaultConfig()); err == nil {
		t.Fatal("file duplicate should be rejected")
	}
	if n := len(projectSignals(t, root)); n != 2 {
		t.Errorf("expected 2 signals (builtin + one), got %d", n)
	}
}

// Scenarios 2, 3, 5: rejected proposals leave config untouched.
func TestApplyVision_RejectedSignalLeavesConfigUntouched(t *testing.T) {
	for name, tags := range map[string][]string{
		"empty":    nil,
		"self":     {"bm25"},
		"bad tag":  {"bm25", "bad tag"},
		"all same": {"bm25", "bm25"},
	} {
		t.Run(name, func(t *testing.T) {
			root, path := writeSignalFixture(t)
			cfg := core.DefaultConfig()
			before := len(cfg.Priming.Signals)
			err := ApplyVision(Vision{Type: "signal", Action: "x", Tags: tags}, nil, nil, root, cfg)
			if err == nil {
				t.Fatal("expected rejection")
			}
			data, _ := os.ReadFile(path)
			if string(data) != signalConfigFixture {
				t.Errorf("config file changed:\n%s", data)
			}
			if len(cfg.Priming.Signals) != before {
				t.Error("in-memory config changed")
			}
		})
	}
}

func TestApplyVision_SignalRequiresConfig(t *testing.T) {
	if err := ApplyVision(Vision{Type: "signal", Tags: []string{"a", "b"}}, nil, nil, "", nil); err == nil {
		t.Fatal("expected error without config")
	}
}

func TestApplyVision_SignalMalformedProjectConfig(t *testing.T) {
	root, _, _, _ := setupApplyTest(t)
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("priming: [x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	err := ApplyVision(Vision{Type: "signal", Tags: []string{"a", "b"}}, nil, nil, root, core.DefaultConfig())
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestLensPrompt_ExplainsSignalTagOrder(t *testing.T) {
	if !strings.Contains(lensPromptFooter, "first tag is the trigger") {
		t.Error("footer should explain signal tag order")
	}
}
