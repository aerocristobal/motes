// SPDX-License-Identifier: MIT
package main

import (
	"fmt"
	"strings"

	"motes/internal/core"
)

// runDoctorSignalAdvisories returns one advisory per co_access signal that
// cannot affect priming: no trigger tags, no boost tags, or boost tags that
// are all trigger tags (a self-boost). Report only; nothing is modified.
func runDoctorSignalAdvisories(cfg *core.Config) []string {
	var out []string
	for _, s := range cfg.Priming.Signals {
		if s.Type != "co_access" {
			continue
		}
		var reason string
		switch {
		case len(s.TriggerTags) == 0:
			reason = "it has no trigger_tags"
		case len(s.BoostTags) == 0:
			reason = "it has no boost_tags"
		case boostWithinTrigger(s):
			reason = "its boost_tags are all trigger_tags (self-boost)"
		default:
			continue
		}
		out = append(out, fmt.Sprintf("Signal %q cannot affect priming: %s. Remove it or give it distinct trigger_tags and boost_tags in config.yaml.", s.Name, reason))
	}
	return out
}

func boostWithinTrigger(s core.SignalConfig) bool {
	trig := make(map[string]bool, len(s.TriggerTags))
	for _, t := range s.TriggerTags {
		trig[strings.ToLower(t)] = true
	}
	for _, b := range s.BoostTags {
		if !trig[strings.ToLower(b)] {
			return false
		}
	}
	return true
}
