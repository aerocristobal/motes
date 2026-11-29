// SPDX-License-Identifier: MIT
package main

import (
	"strings"
	"testing"

	"motes/internal/core"
)

// Scenario 6: Health check reports signals that cannot affect priming.
func TestDoctor_ReportsUnusableSignalsAsAdvisory(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Priming.Signals = append(cfg.Priming.Signals,
		core.SignalConfig{Name: "dead1", Type: "co_access"},
		core.SignalConfig{Name: "dead2", Type: "co_access"},
		core.SignalConfig{Name: "dead3", Type: "co_access"},
		core.SignalConfig{Name: "ok", Type: "co_access", TriggerTags: []string{"a"}, BoostTags: []string{"b"}},
	)
	adv := runDoctorSignalAdvisories(cfg)
	if len(adv) != 3 {
		t.Fatalf("expected 3 advisories, got %d: %v", len(adv), adv)
	}
	for _, a := range adv {
		if !strings.Contains(a, "cannot affect priming") {
			t.Errorf("unexpected advisory text: %s", a)
		}
	}
}

func TestDoctorSignalAdvisories_Cases(t *testing.T) {
	cases := []struct {
		name string
		s    core.SignalConfig
		want int
	}{
		{"no trigger", core.SignalConfig{Name: "a", Type: "co_access", BoostTags: []string{"x"}}, 1},
		{"no boost", core.SignalConfig{Name: "a", Type: "co_access", TriggerTags: []string{"x"}}, 1},
		{"self boost", core.SignalConfig{Name: "a", Type: "co_access", TriggerTags: []string{"X", "y"}, BoostTags: []string{"x", "Y"}}, 1},
		{"valid", core.SignalConfig{Name: "a", Type: "co_access", TriggerTags: []string{"x"}, BoostTags: []string{"x", "z"}}, 0},
		{"built_in ignored", core.SignalConfig{Name: "git_branch", Type: "built_in"}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := &core.Config{}
			cfg.Priming.Signals = []core.SignalConfig{c.s}
			if got := runDoctorSignalAdvisories(cfg); len(got) != c.want {
				t.Errorf("got %d advisories: %v", len(got), got)
			}
		})
	}
}
