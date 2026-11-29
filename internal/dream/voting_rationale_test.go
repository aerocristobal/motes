// SPDX-License-Identifier: MIT
package dream

import (
	"io"
	"math"
	"os"
	"strings"
	"testing"

	"motes/internal/core"
)

func votedCompression(sourceID, text string) Vision {
	return Vision{Type: "compression", Action: "compress", SourceMotes: []string{sourceID}, Rationale: text, Severity: "low"}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestMergeAgreedVisions_RationaleHasNoAgreementPrefix(t *testing.T) {
	group := []Vision{
		votedCompression("m1", "short"),
		votedCompression("m1", "the longest compressed text"),
		votedCompression("m1", "mid length"),
	}
	merged := mergeAgreedVisions(group, 3)
	if merged.Rationale != "the longest compressed text" {
		t.Errorf("rationale altered: %q", merged.Rationale)
	}
}

func TestMergeAgreedVisions_RecordsAgreementFraction(t *testing.T) {
	group := []Vision{votedCompression("m1", "a"), votedCompression("m1", "b")}
	merged := mergeAgreedVisions(group, 3)
	if math.Abs(merged.Agreement-2.0/3.0) > 1e-9 {
		t.Errorf("agreement = %v, want 2/3", merged.Agreement)
	}
	if merged.AgreementRuns != 3 {
		t.Errorf("agreement runs = %d, want 3", merged.AgreementRuns)
	}
	if got := agreementLabel(merged); got != "2/3 runs agreed" {
		t.Errorf("label = %q", got)
	}
}

func TestVisionReviewerDisplay_ShowsAgreementCount(t *testing.T) {
	_, mm, im, vw := setupApplyTest(t)
	vr := NewVisionReviewer(vw, mm, im)
	v := mergeAgreedVisions([]Vision{votedCompression("m1", "text"), votedCompression("m1", "text")}, 3)

	out := captureStdout(t, func() { vr.display(v) })
	if !strings.Contains(out, "2/3 runs agreed") {
		t.Errorf("display missing agreement count: %q", out)
	}
	if !strings.Contains(out, "Reason:   text\n") {
		t.Errorf("reason should be exactly the rationale: %q", out)
	}

	plain := captureStdout(t, func() { vr.display(Vision{Type: "compression", Rationale: "x"}) })
	if strings.Contains(plain, "runs agreed") {
		t.Errorf("unvoted vision must not show agreement: %q", plain)
	}
}

func TestApplyVision_VotedTextIsExact(t *testing.T) {
	const text = "Compressed text.\nSecond line."
	for _, kind := range []string{"compression", "action_extraction", "signal"} {
		t.Run(kind, func(t *testing.T) {
			root, mm, im, _ := setupApplyTest(t)
			m, err := mm.Create("lesson", "Voted target", core.CreateOpts{Tags: []string{"a"}, Body: "original body"})
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			cfg := core.DefaultConfig()
			one := Vision{Type: kind, Action: "sig_" + kind, SourceMotes: []string{m.ID}, Rationale: text, Tags: []string{"a", "b"}, Severity: "low"}
			v := mergeAgreedVisions([]Vision{one, one}, 3)
			if v.Agreement == 0 {
				t.Fatal("expected agreement recorded")
			}

			if err := ApplyVision(v, mm, im, root, cfg); err != nil {
				t.Fatalf("ApplyVision: %v", err)
			}

			switch kind {
			case "compression":
				got, _ := mm.Read(m.ID)
				if strings.TrimSpace(got.Body) != text {
					t.Errorf("body = %q, want %q", got.Body, text)
				}
			case "action_extraction":
				got, _ := mm.Read(m.ID)
				if got.Action != text {
					t.Errorf("action = %q, want %q", got.Action, text)
				}
			case "signal":
				last := cfg.Priming.Signals[len(cfg.Priming.Signals)-1]
				if last.Description != text {
					t.Errorf("description = %q, want %q", last.Description, text)
				}
			}
		})
	}
}
