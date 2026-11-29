// SPDX-License-Identifier: MIT
package dream

import (
	"math"
	"strings"
	"testing"
)

// Component-level coverage for ScoreConfidence inputs (STORY-DRM-003 coverage gate).

func TestScoreStructure_TypeSpecificFields(t *testing.T) {
	long := strings.Repeat("x", 101)
	cases := []struct {
		name string
		v    Vision
		want float64
	}{
		{"contradiction with two sources", Vision{Type: "contradiction", Action: "flag", Rationale: "r", SourceMotes: []string{"a", "b"}}, 4.0 / 4.5},
		{"contradiction with one source", Vision{Type: "contradiction", Action: "flag", Rationale: "r", SourceMotes: []string{"a"}}, 3.0 / 4.5},
		{"staleness with source", Vision{Type: "staleness", Action: "deprecate", Rationale: "r", SourceMotes: []string{"a"}}, 4.0 / 4.5},
		{"compression complete", Vision{Type: "compression", Action: "compress", Rationale: long, SourceMotes: []string{"a"}}, 1.0},
		{"signal complete", Vision{Type: "signal", Action: "sig", Rationale: "r", Tags: []string{"t"}}, 5.0 / 5.5},
		{"merge_suggestion complete", Vision{Type: "merge_suggestion", Action: "merge", Rationale: long, SourceMotes: []string{"a", "b", "c"}, Tags: []string{"t"}}, 1.0},
		{"unknown type with source", Vision{Type: "decompose_suggestion", Action: "split", Rationale: "r", SourceMotes: []string{"a"}}, 4.0 / 4.5},
		{"empty vision", Vision{}, 0.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scoreStructure(tc.v); math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("scoreStructure = %.4f, want %.4f", got, tc.want)
			}
		})
	}
}

func TestScoreHistorical_ClampsSubSignals(t *testing.T) {
	cases := []struct {
		name string
		s    FeedbackStats
		want float64
	}{
		// unchecked → persist 0.5; positive 150% → 1.0; delta -1 → 0.0
		{"unchecked, clamps high pct and low delta", FeedbackStats{Total: 3, PositivePct: 150, AvgDelta: -1}, 0.5},
		// persist 2/4 = 0.5; positive 0.5; delta 0.9 → 1.0
		{"checked, clamps high delta", FeedbackStats{Total: 4, Checked: 4, Persisted: 2, PositivePct: 50, AvgDelta: 0.9}, 2.0 / 3.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.s
			got := scoreHistorical("link_suggestion", map[string]*FeedbackStats{"link_suggestion": &s})
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("scoreHistorical = %.4f, want %.4f", got, tc.want)
			}
		})
	}
}

func TestScoreMoteQuality_NormalizesAndClamps(t *testing.T) {
	v := Vision{Type: "staleness", SourceMotes: []string{"a"}}
	cases := []struct {
		name      string
		preScores map[string]float64
		want      float64
	}{
		{"affected mote has no score", map[string]float64{"other": 1.0}, 0.5},
		{"score above range clamps to 1", map[string]float64{"a": 4.0}, 1.0},
		{"negative score clamps to 0", map[string]float64{"a": -2.0}, 0.0},
		{"in-range score is halved", map[string]float64{"a": 1.0}, 0.5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scoreMoteQuality(v, tc.preScores); math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("scoreMoteQuality = %.4f, want %.4f", got, tc.want)
			}
		})
	}
}
