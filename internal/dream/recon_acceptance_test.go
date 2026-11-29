// SPDX-License-Identifier: MIT
package dream

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"motes/internal/core"
)

// scriptedInvoker is a fake Invoker. respond receives the 0-based call number
// and the prompt, and returns the canned result.
type scriptedInvoker struct {
	mu      sync.Mutex
	calls   int
	prompts []string
	respond func(call int, prompt string) (InvokeResult, error)
}

func (s *scriptedInvoker) Invoke(prompt string, tier string) (InvokeResult, error) {
	s.mu.Lock()
	call := s.calls
	s.calls++
	s.prompts = append(s.prompts, prompt)
	s.mu.Unlock()
	return s.respond(call, prompt)
}

func (s *scriptedInvoker) Model() string { return "fake-model" }

// batchVisionsJSON renders a batch response holding n visions whose rationales
// are "<prefix> <i>" with the given severity.
func batchVisionsJSON(prefix string, n int, severity string) string {
	vs := make([]Vision, n)
	for i := range vs {
		vs[i] = Vision{
			Type:        "link_suggestion",
			Action:      "add_link",
			SourceMotes: []string{fmt.Sprintf("%s-src-%d", prefix, i)},
			TargetMotes: []string{fmt.Sprintf("%s-tgt-%d", prefix, i)},
			Rationale:   fmt.Sprintf("%s rationale %d", prefix, i),
			Severity:    severity,
		}
	}
	out, _ := json.Marshal(map[string]any{"visions": vs})
	return string(out)
}

// newReconRun builds an orchestrator over stale motes (one batch each) wired to
// the given fake invokers.
func newReconRun(t *testing.T, batches, skipThreshold int, batch, recon Invoker) (*DreamOrchestrator, string) {
	t.Helper()
	root, mm, _ := setupTestMotes(t)
	old := time.Now().Add(-400 * 24 * time.Hour)
	for i := 0; i < batches; i++ {
		m := createTestMote(t, mm, "context", fmt.Sprintf("Stale mote %d", i), []string{fmt.Sprintf("tag%d", i)})
		if err := mm.Update(m.ID, core.UpdateOpts{LastAccessed: &old}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := core.DefaultConfig()
	cfg.Dream.Batching.MaxMotesPerBatch = 1
	cfg.Dream.Batching.SelfConsistencyRuns = 1
	cfg.Dream.Reconciliation.Enabled = true
	cfg.Dream.Reconciliation.SkipThreshold = skipThreshold
	cfg.Dream.Reconciliation.SonnetThreshold = 0

	orch, err := NewDreamOrchestrator(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	orch.batchInvoker = batch
	orch.reconInvoker = recon
	return orch, root
}

// threeBatchesSevenDrafts answers its three batch calls with 3, 2 and 2 visions.
func threeBatchesSevenDrafts() *scriptedInvoker {
	sizes := []int{3, 2, 2}
	return &scriptedInvoker{respond: func(call int, _ string) (InvokeResult, error) {
		return InvokeResult{Response: batchVisionsJSON(fmt.Sprintf("b%d", call), sizes[call%3], "medium"), InputTokens: 100, OutputTokens: 10}, nil
	}}
}

func finalRationales(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, v := range NewVisionWriter(filepath.Join(root, "dream")).ReadFinal() {
		out = append(out, v.Rationale)
	}
	return out
}

func lastRunLog(t *testing.T, root string) RunLogEntry {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "dream", "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var entry RunLogEntry
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestAcceptance_TheReconciliationRequestIncludesEveryDraftProposal(t *testing.T) {
	recon := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		return InvokeResult{Response: `{"visions":[]}`, InputTokens: 500}, nil
	}}
	orch, _ := newReconRun(t, 3, 0, threeBatchesSevenDrafts(), recon)

	result, err := orch.Run(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Batches != 3 || result.BatchVisions != 7 {
		t.Fatalf("setup: want 3 batches / 7 drafts, got %d / %d", result.Batches, result.BatchVisions)
	}
	if len(recon.prompts) != 1 {
		t.Fatalf("expected one reconciliation call, got %d", len(recon.prompts))
	}
	prompt := recon.prompts[0]
	for b, n := range []int{3, 2, 2} {
		for i := 0; i < n; i++ {
			if want := fmt.Sprintf("b%d rationale %d", b, i); !strings.Contains(prompt, want) {
				t.Errorf("reconciliation request missing %q", want)
			}
		}
	}
}

func TestAcceptance_AnEmptyReconciliationVerdictLeavesNothingToApply(t *testing.T) {
	recon := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		return InvokeResult{Response: `{"visions":[]}`}, nil
	}}
	orch, root := newReconRun(t, 3, 0, threeBatchesSevenDrafts(), recon)

	result, err := orch.Run(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Visions != 0 || len(finalRationales(t, root)) != 0 {
		t.Errorf("expected no queued visions, got %d (file: %v)", result.Visions, finalRationales(t, root))
	}
	if lastRunLog(t, root).ReconFailed {
		t.Error("an empty verdict is not a failure")
	}
}

func TestAcceptance_AFailedReconciliationFallsBackToTheDrafts(t *testing.T) {
	recon := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		return InvokeResult{}, errors.New("reconciler unavailable")
	}}
	orch, root := newReconRun(t, 3, 0, threeBatchesSevenDrafts(), recon)

	result, err := orch.Run(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Visions != 7 || len(finalRationales(t, root)) != 7 {
		t.Errorf("expected 7 drafts queued, got %d", result.Visions)
	}
	if !result.ReconFailed || !lastRunLog(t, root).ReconFailed {
		t.Error("run log should record that reconciliation failed")
	}
}

func TestAcceptance_UnparseableReconciliationOutputFallsBackToTheDrafts(t *testing.T) {
	recon := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		return InvokeResult{Response: `{"summary":"nothing to report"}`}, nil
	}}
	orch, root := newReconRun(t, 3, 0, threeBatchesSevenDrafts(), recon)

	result, err := orch.Run(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Visions != 7 || len(finalRationales(t, root)) != 7 {
		t.Errorf("expected 7 drafts queued, got %d", result.Visions)
	}
	if !lastRunLog(t, root).ReconFailed {
		t.Error("unreadable output should be recorded as a reconciliation failure")
	}
}

func TestAcceptance_DraftProposalsBeyondTheReconciliationBudgetAreTrimmedBySeverity(t *testing.T) {
	const total = 400
	batch := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		vs := make([]Vision, total)
		for i := range vs {
			sev := "low"
			if i%4 == 0 {
				sev = "high"
			}
			vs[i] = Vision{
				Type:        "link_suggestion",
				Action:      "add_link",
				SourceMotes: []string{fmt.Sprintf("m%03d", i)},
				Rationale:   fmt.Sprintf("draft %03d %s %s", i, sev, strings.Repeat("detail ", 80)),
				Severity:    sev,
			}
		}
		out, _ := json.Marshal(map[string]any{"visions": vs})
		return InvokeResult{Response: string(out)}, nil
	}}
	recon := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		return InvokeResult{Response: `{"visions":[]}`}, nil
	}}
	orch, _ := newReconRun(t, 1, 0, batch, recon)

	result, err := orch.Run(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.BatchVisions != total || len(recon.prompts) != 1 {
		t.Fatalf("setup: want %d drafts and one recon call, got %d / %d", total, result.BatchVisions, len(recon.prompts))
	}
	prompt := recon.prompts[0]

	start := strings.Index(prompt, "## Draft Visions")
	end := strings.Index(prompt, "Review the draft visions above")
	if start < 0 || end < start {
		t.Fatal("drafts section not found")
	}
	if tokens := EstimateTokens(prompt[start:end]); tokens > reconDraftBudgetTokens+200 {
		t.Errorf("drafts section is %d tokens, budget %d", tokens, reconDraftBudgetTokens)
	}

	highKept, lowKept := 0, 0
	for i := 0; i < total; i++ {
		if strings.Contains(prompt, fmt.Sprintf("draft %03d ", i)) {
			if i%4 == 0 {
				highKept++
			} else {
				lowKept++
			}
		}
	}
	if lowKept >= total*3/4 {
		t.Fatalf("expected some low-severity drafts to be trimmed, kept %d", lowKept)
	}
	if highKept != total/4 {
		t.Errorf("all %d high-severity drafts should be kept before any low one is dropped, kept %d", total/4, highKept)
	}
}

func TestAcceptance_ARunBelowTheReconciliationThresholdKeepsAllDrafts(t *testing.T) {
	batch := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		return InvokeResult{Response: batchVisionsJSON("solo", 3, "medium")}, nil
	}}
	recon := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		t.Error("reconciler must not be called for a skipped run")
		return InvokeResult{Response: `{"visions":[]}`}, nil
	}}
	orch, root := newReconRun(t, 1, 1, batch, recon)

	result, err := orch.Run(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Visions != 3 || len(finalRationales(t, root)) != 3 {
		t.Errorf("expected 3 drafts queued, got %d", result.Visions)
	}
	if lastRunLog(t, root).ReconFailed {
		t.Error("a skipped reconciliation is not a failure")
	}
}

func TestAcceptance_RunLogCostCountsTheReconciliationPrompt(t *testing.T) {
	recon := &scriptedInvoker{respond: func(int, string) (InvokeResult, error) {
		return InvokeResult{Response: `{"visions":[]}`}, nil // invoker reported no usage
	}}
	orch, _ := newReconRun(t, 3, 0, threeBatchesSevenDrafts(), recon)

	result, err := orch.Run(false)
	if err != nil {
		t.Fatal(err)
	}
	batchTokens := 3 * 100
	if want := batchTokens + EstimateTokens(recon.prompts[0]); result.InputTokens != want {
		t.Errorf("input tokens = %d, want %d (batches + estimated recon prompt)", result.InputTokens, want)
	}
}
