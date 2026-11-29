// SPDX-License-Identifier: MIT
package dream

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"motes/internal/core"
)

// STORY-DRM-003

func TestScoreAgreement_AgreementComponentByMode(t *testing.T) {
	cases := []struct {
		name string
		v    Vision
		want float64
	}{
		{"lens mode 1 lens", Vision{LensSource: "structural"}, 0.60},
		{"lens mode 1 lens self-listed", Vision{LensSource: "a", CrossLensAgreement: []string{"a"}}, 0.60},
		{"lens mode 2 lenses", Vision{LensSource: "a", CrossLensAgreement: []string{"a", "b"}}, 0.90},
		{"lens mode 3 lenses", Vision{LensSource: "a", CrossLensAgreement: []string{"a", "b", "c"}}, 1.00},
		{"voting mode 2 of 3 runs", Vision{Agreement: 2.0 / 3.0}, 2.0 / 3.0},
		{"single run no corroboration signal", Vision{}, 0.75},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := scoreAgreement(tc.v)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("scoreAgreement = %.4f, want %.4f", got, tc.want)
			}
		})
	}
}

func TestScoreAgreement_RecordedAgreementAboveOneIsCapped(t *testing.T) {
	got := scoreAgreement(Vision{Agreement: 1.4})
	if got != 1.0 {
		t.Errorf("scoreAgreement(Agreement=1.4) = %.4f, want 1.0", got)
	}
}

func TestScoreConfidence_ProposalTwoLensesAgreeOnOutranksLoneProposal(t *testing.T) {
	base := Vision{
		Type:        "link_suggestion",
		Action:      "add_link",
		Severity:    "medium",
		SourceMotes: []string{"a"},
		TargetMotes: []string{"b"},
		LinkType:    "relates_to",
		Rationale:   "otherwise identical proposal",
		LensSource:  "structural",
	}
	corroborated := base
	corroborated.CrossLensAgreement = []string{"structural", "inversion"}

	lone := ScoreConfidence(base, nil, nil)
	both := ScoreConfidence(corroborated, nil, nil)
	if both <= lone {
		t.Errorf("corroborated score %.4f should exceed lone score %.4f", both, lone)
	}
}

func TestAutoApply_LoneLensFindingAtOldThresholdEdgeIsDeferred(t *testing.T) {
	root, mm, im := setupTestMotes(t)
	dreamDir := filepath.Join(root, "dream")
	if err := os.MkdirAll(dreamDir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := mm.Create("context", "Tagged", core.CreateOpts{Tags: []string{"test"}}); err != nil {
		t.Fatal(err)
	}
	motes, _ := mm.ReadAllParallel()
	if err := im.Rebuild(motes); err != nil {
		t.Fatal(err)
	}

	cfg := core.DefaultConfig()
	cfg.Dream.ConfidenceThreshold = 0.6
	orch, err := NewDreamOrchestrator(root, cfg)
	if err != nil {
		t.Fatal(err)
	}

	v := Vision{
		Type:       "tag_refinement",
		Action:     "retag",
		Severity:   "low",
		Tags:       []string{"test"},
		Rationale:  "lone finding",
		LensSource: "structural",
	}
	// The vision names no source motes, so the mote-quality component is neutral (0.5).
	if ids := AffectedMoteIDs(v); len(ids) != 0 {
		t.Fatalf("test vision must not affect motes, got %v", ids)
	}

	// Old rule: a lone vision with no cross-lens agreement scored agreement 1.0.
	// Weights from ScoreConfidence: history .35, structure .20, severity .15,
	// mote quality .10, agreement .20.
	oldScore := 0.35*scoreHistorical(v.Type, nil) + 0.20*scoreStructure(v) +
		0.15*scoreSeverity(v.Severity) + 0.10*0.5 + 0.20*1.0
	if oldScore < 0.60 || oldScore >= 0.62 {
		t.Fatalf("old-rule score = %.4f, want about 0.61 (>= threshold 0.6)", oldScore)
	}
	newScore := ScoreConfidence(v, nil, nil)
	if newScore >= 0.6 {
		t.Fatalf("new-rule score = %.4f, want below threshold 0.6", newScore)
	}

	if err := NewVisionWriter(dreamDir).WriteFinal([]Vision{v}); err != nil {
		t.Fatal(err)
	}
	applied, failed, deferred, err := orch.AutoApply(cfg)
	if err != nil {
		t.Fatalf("AutoApply: %v", err)
	}
	if applied != 0 || failed != 0 || deferred != 1 {
		t.Errorf("got applied=%d failed=%d deferred=%d, want 0/0/1", applied, failed, deferred)
	}
	if left := NewVisionWriter(dreamDir).ReadFinal(); len(left) != 1 {
		t.Errorf("deferred vision should remain for review, got %d", len(left))
	}
}
