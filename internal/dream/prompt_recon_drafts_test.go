// SPDX-License-Identifier: MIT
package dream

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"motes/internal/core"
)

func reconTestBuilder() *PromptBuilder {
	return NewPromptBuilder(func(id string) (*core.Mote, error) { return nil, fmt.Errorf("unused") })
}

func makeDrafts(n int, severity string) []Vision {
	drafts := make([]Vision, n)
	for i := range drafts {
		drafts[i] = Vision{
			Type:        "link_suggestion",
			Action:      "add_link",
			SourceMotes: []string{fmt.Sprintf("src-%d", i)},
			TargetMotes: []string{fmt.Sprintf("tgt-%d", i)},
			LinkType:    "relates_to",
			Rationale:   fmt.Sprintf("unique rationale number %d", i),
			Severity:    severity,
		}
	}
	return drafts
}

func TestBuildReconciliationPrompt_IncludesAllDrafts(t *testing.T) {
	drafts := makeDrafts(7, "medium")
	prompt := reconTestBuilder().BuildReconciliationPrompt(NewLucidLog(2000), drafts)

	for i := range drafts {
		for _, want := range []string{fmt.Sprintf("src-%d", i), fmt.Sprintf("tgt-%d", i)} {
			if !strings.Contains(prompt, `"`+want+`"`) {
				t.Errorf("prompt missing %s", want)
			}
		}
	}
	if !strings.Contains(prompt, "7 proposed by the batches") {
		t.Error("prompt should state the draft count")
	}
	if strings.Contains(prompt, "omitted") {
		t.Error("nothing should be reported omitted under budget")
	}
}

func TestBuildReconciliationPrompt_IncludesDraftRationales(t *testing.T) {
	drafts := makeDrafts(3, "high")
	drafts[1].LinkType = "reinforces"
	prompt := reconTestBuilder().BuildReconciliationPrompt(NewLucidLog(2000), drafts)

	for i := range drafts {
		if !strings.Contains(prompt, fmt.Sprintf("unique rationale number %d", i)) {
			t.Errorf("prompt missing rationale %d", i)
		}
	}
	if !strings.Contains(prompt, `"link_type":"reinforces"`) || !strings.Contains(prompt, `"severity":"high"`) {
		t.Error("prompt should carry link_type and severity per draft")
	}
	if strings.Contains(prompt, "\n{\n") {
		t.Error("drafts should be compact single-line JSON")
	}
}

func TestBuildReconciliationPrompt_LensModeIncludesDrafts(t *testing.T) {
	drafts := makeDrafts(4, "medium")
	drafts[2].LensSource = "inversion"
	drafts[2].CrossLensAgreement = []string{"survivorship_bias"}
	prompt := reconTestBuilder().BuildReconciliationPrompt(NewLucidLog(2000), drafts, "survivorship_bias", "inversion")

	if !strings.Contains(prompt, "Lens Mode Synthesis Context") {
		t.Fatal("expected the lens-mode template")
	}
	for i := range drafts {
		if !strings.Contains(prompt, fmt.Sprintf("unique rationale number %d", i)) {
			t.Errorf("lens prompt missing rationale %d", i)
		}
	}
	if !strings.Contains(prompt, `"lens_source":"inversion"`) || !strings.Contains(prompt, `"cross_lens_agreement":["survivorship_bias"]`) {
		t.Error("lens prompt should carry lens_source and cross_lens_agreement")
	}
}

func TestBuildReconciliationPrompt_OverBudgetReportsOmitted(t *testing.T) {
	drafts := makeDrafts(400, "low")
	for i := range drafts {
		drafts[i].Rationale += " " + strings.Repeat("padding ", 60)
	}
	prompt := reconTestBuilder().BuildReconciliationPrompt(NewLucidLog(2000), drafts)
	if !strings.Contains(prompt, "lower-severity drafts were omitted") {
		t.Error("prompt should say drafts were omitted")
	}
}

func TestSelectDraftsForRecon_UnderBudgetKeepsAll(t *testing.T) {
	drafts := makeDrafts(10, "medium")
	got := selectDraftsForRecon(drafts, reconDraftBudgetTokens)
	if !reflect.DeepEqual(got, drafts) {
		t.Errorf("expected all %d drafts kept in order, got %d", len(drafts), len(got))
	}
}

func TestSelectDraftsForRecon_OverBudgetDropsLowSeverityFirst(t *testing.T) {
	var drafts []Vision
	drafts = append(drafts, makeDrafts(10, "low")...)
	drafts = append(drafts, makeDrafts(10, "high")...)
	drafts = append(drafts, makeDrafts(10, "medium")...)
	perDraft := EstimateTokens(draftLine(drafts[0])) + 1

	// Room for 15 drafts: all 10 high plus 5 of the 10 medium; every low is dropped.
	got := selectDraftsForRecon(drafts, perDraft*15+perDraft/2)
	counts := map[string]int{}
	for _, v := range got {
		counts[v.Severity]++
	}
	if counts["high"] != 10 || counts["medium"] != 5 || counts["low"] != 0 {
		t.Errorf("unexpected severity mix %v", counts)
	}
}

func TestSelectDraftsForRecon_DeterministicOrder(t *testing.T) {
	var drafts []Vision
	for i, sev := range []string{"low", "high", "medium", "high", "low", "medium", "high", ""} {
		d := makeDrafts(1, sev)[0]
		d.SourceMotes = []string{fmt.Sprintf("m%d", i)}
		drafts = append(drafts, d)
	}
	perDraft := EstimateTokens(draftLine(drafts[0])) + 1
	budget := perDraft*5 + perDraft/2

	first := selectDraftsForRecon(drafts, budget)
	for i := 0; i < 20; i++ {
		if again := selectDraftsForRecon(drafts, budget); !reflect.DeepEqual(first, again) {
			t.Fatal("selection is not deterministic")
		}
	}
	var ids []string
	for _, v := range first {
		ids = append(ids, v.SourceMotes[0])
	}
	if want := []string{"m1", "m2", "m3", "m5", "m6"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("kept %v, want %v", ids, want)
	}
}

func TestSelectDraftsForRecon_Empty(t *testing.T) {
	if got := selectDraftsForRecon(nil, 10); len(got) != 0 {
		t.Errorf("expected no drafts, got %d", len(got))
	}
}
