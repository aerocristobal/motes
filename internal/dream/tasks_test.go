// SPDX-License-Identifier: MIT
package dream

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"motes/internal/core"
)

// chatServer answers chat completions with reply(body).
func chatServer(t *testing.T, reply func(req openAIChatRequest) (status int, content, finish string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req openAIChatRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Errorf("bad request: %v", err)
		}
		status, content, finish := reply(req)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}, "finish_reason": finish}},
			"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestStructuredInvoke_NoAuthSendsSchemaAndFallsBack(t *testing.T) {
	var constrained, plain int32
	srv := chatServer(t, func(req openAIChatRequest) (int, string, string) {
		if req.ResponseFormat != nil {
			atomic.AddInt32(&constrained, 1)
			return 200, "", "length"
		}
		atomic.AddInt32(&plain, 1)
		return 200, `{"action":"x"}`, "stop"
	})
	inv, err := NewOpenAIInvoker(core.ProviderEntry{Model: "m", Options: map[string]string{"base_url": srv.URL}}, 0)
	if err != nil {
		t.Fatalf("auth should be optional with base_url: %v", err)
	}
	res, err := inv.InvokeStructured(StructuredRequest{Prompt: "p", Schema: json.RawMessage(`{"type":"object"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if constrained != 1 || plain != 1 || !res.Fallback || res.Response != `{"action":"x"}` {
		t.Errorf("constrained=%d plain=%d result=%+v", constrained, plain, res)
	}
	if _, err := NewOpenAIInvoker(core.ProviderEntry{Model: "m"}, 0); err == nil {
		t.Error("the hosted API must still require auth")
	}
}

func TestPhase1_PairsReachThePrompt(t *testing.T) {
	sr := &ScanResult{LinkCandidates: []MotePair{{A: "a1", B: "b2"}}}
	read := func(id string) (*core.Mote, error) {
		return &core.Mote{ID: id, Title: id, Type: "lesson"}, nil
	}
	pb := NewPromptBuilder(read)
	batches := NewBatchConstructor(core.BatchingConfig{Strategy: "hybrid", MaxMotesPerBatch: 10, MaxBatches: 4}, read).Build(sr)
	if len(batches) == 0 {
		t.Fatal("no batches")
	}
	prompt := pb.BuildBatchPrompt(batches[0], &LucidLog{}, "")
	if !strings.Contains(prompt, "a1 <-> b2 (link_inference)") {
		t.Errorf("candidate pair missing from prompt:\n%s", prompt)
	}
}

func TestPhase1_ContradictionSignalIsWholeWord(t *testing.T) {
	if opposedWording(wordSet("see the note on caching"), wordSet("caching works")) {
		t.Error(`"note" must not count as "not"`)
	}
	if !opposedWording(wordSet("do not cache"), wordSet("cache it")) {
		t.Error("a real negation should count")
	}
}

func TestPhase1_DestructiveVisionsAreNotAutoApplied(t *testing.T) {
	for _, kind := range []string{"compression", "merge_suggestion", "staleness", "tag_refinement", "summarize"} {
		if !destructive(Vision{Type: kind}) {
			t.Errorf("%s should need review", kind)
		}
	}
	if destructive(Vision{Type: "link_suggestion"}) {
		t.Error("adding a link is not destructive")
	}
}

func TestPhase1_LinkAppliesEveryPair(t *testing.T) {
	_, mm, im, vw := setupApplyTest(t)
	var ids []string
	for _, title := range []string{"one", "two", "three"} {
		m, err := mm.Create("lesson", title, core.CreateOpts{Body: "body", Local: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	err := ApplyVision(Vision{Type: "link_suggestion", LinkType: "relates_to", SourceMotes: ids[:1], TargetMotes: ids[1:]}, mm, im, vw.dreamDir, core.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	m, _ := mm.Read(ids[0])
	if len(m.RelatesTo) != 2 {
		t.Errorf("relates_to = %v, want both targets", m.RelatesTo)
	}
}

func TestTaskPath_EndToEnd(t *testing.T) {
	root, mm, _ := setupTestMotes(t)
	global := t.TempDir()
	t.Setenv("MOTE_GLOBAL_ROOT", global)
	body := "Refresh tokens must be rotated on every use. SECRETBODY marker."
	var ids []string
	for _, title := range []string{"Rotate refresh tokens", "Token rotation policy"} {
		m, err := mm.Create("lesson", title, core.CreateOpts{Body: body, Tags: []string{"auth", "oauth", "tokens"}, Local: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	if err := core.NewIndexManager(root).Rebuild(mustReadAll(t, mm)); err != nil {
		t.Fatal(err)
	}

	var calls int32
	srv := chatServer(t, func(req openAIChatRequest) (int, string, string) {
		atomic.AddInt32(&calls, 1)
		prompt := req.Messages[1].Content
		switch {
		case strings.Contains(prompt, "NOTE A"):
			return 200, `{"reason":"same rule","evidence":"rotated on every use","relation":"relates_to"}`, "stop"
		case strings.Contains(prompt, "single action"):
			return 200, `{"action":"Rotate refresh tokens on every use."}`, "stop"
		}
		return 200, `{"tags":["auth","oauth","tokens"]}`, "stop"
	})
	cfg := core.DefaultConfig()
	cfg.Dream.Approach = "task"
	entry := core.ProviderEntry{Backend: "openai", Model: "tiny", Options: map[string]string{"base_url": srv.URL}}
	cfg.Dream.Provider.Batch, cfg.Dream.Provider.Reconciliation = entry, entry

	run := func() []Vision {
		t.Helper()
		orch, err := NewDreamOrchestrator(root, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := orch.Run(false); err != nil {
			t.Fatal(err)
		}
		return NewVisionWriter(filepath.Join(root, "dream")).ReadFinal()
	}

	var links []Vision
	for _, v := range run() {
		if v.Type == "link_suggestion" {
			links = append(links, v)
		}
	}
	if len(links) != 1 || links[0].Model != "tiny" || links[0].VerdictID == "" {
		t.Fatalf("link visions = %+v", links)
	}

	// A second run over unchanged notes asks nothing and repeats nothing.
	first := atomic.LoadInt32(&calls)
	if err := os.RemoveAll(filepath.Join(root, "dream", "scan_cache.json")); err != nil {
		t.Fatal(err)
	}
	again := run()
	if got := atomic.LoadInt32(&calls); got != first {
		t.Errorf("cached verdicts were asked again: %d then %d calls", first, got)
	}

	// Judgments show up in the comparison; telemetry carries no note text.
	RecordOutcome(links[0].VerdictID, OutcomeReject, 0)
	rememberRejected(filepath.Join(root, "dream"), links[0])
	stats := CompareModels("", time.Time{}, time.Time{})
	if len(stats) != 1 || stats[0].Wrong != 1 || stats[0].Reviewed != 1 {
		t.Errorf("stats = %+v (visions on second run: %d)", stats, len(again))
	}
	for _, v := range run() {
		if visionKey(v) == visionKey(links[0]) {
			t.Error("a rejected proposal came back")
		}
	}
	files, err := filepath.Glob(filepath.Join(global, "dream_telemetry", "*.jsonl"))
	if err != nil || len(files) != 4 {
		t.Fatalf("telemetry files = %v (%v)", files, err)
	}
	for _, f := range files {
		data, _ := os.ReadFile(f)
		if strings.Contains(string(data), "SECRETBODY") || strings.Contains(string(data), "Rotate refresh") {
			t.Errorf("%s holds note text", filepath.Base(f))
		}
	}
}

func mustReadAll(t *testing.T, mm *core.MoteManager) []*core.Mote {
	t.Helper()
	motes, err := mm.ReadAllParallel()
	if err != nil {
		t.Fatal(err)
	}
	return motes
}

func TestTaskContradictionsWaitForReview(t *testing.T) {
	v := Vision{Type: "contradiction", Approach: "task"}
	if !needsReview(v, true) {
		t.Error("a task-approach contradiction must not auto-apply")
	}
	v.Approach = "batch"
	if needsReview(v, false) {
		t.Error("batch contradictions keep their confidence gate")
	}
}

func TestShadowThenBlindAudit(t *testing.T) {
	root, mm, _ := setupTestMotes(t)
	t.Setenv("MOTE_GLOBAL_ROOT", t.TempDir())
	for _, title := range []string{"Rotate refresh tokens", "Token rotation policy"} {
		if _, err := mm.Create("lesson", title, core.CreateOpts{Body: "Rotated on every use.", Tags: []string{"auth", "oauth", "tokens"}, Local: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := core.NewIndexManager(root).Rebuild(mustReadAll(t, mm)); err != nil {
		t.Fatal(err)
	}
	srv := chatServer(t, func(openAIChatRequest) (int, string, string) {
		return 200, `{"relation":"none","action":"","tags":["auth"]}`, "stop"
	})
	cfg := core.DefaultConfig()
	cfg.Dream.Approach = "task"
	entry := core.ProviderEntry{Backend: "openai", Model: "current", Options: map[string]string{"base_url": srv.URL}}
	cfg.Dream.Provider.Batch, cfg.Dream.Provider.Reconciliation = entry, entry
	orch, err := NewDreamOrchestrator(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	entry.Model = "challenger"
	challenger, err := NewInvoker(entry, 0)
	if err != nil {
		t.Fatal(err)
	}
	asked, err := orch.Shadow(challenger)
	if err != nil || asked == 0 {
		t.Fatalf("shadow asked %d: %v", asked, err)
	}
	if got := NewVisionWriter(filepath.Join(root, "dream")).ReadFinal(); len(got) != 0 {
		t.Errorf("shadow must propose nothing, got %+v", got)
	}

	var out strings.Builder
	judged, err := Audit(root, mm, asked, strings.NewReader(strings.Repeat("c\n", asked)), &out)
	if err != nil || judged != asked {
		t.Fatalf("judged %d of %d: %v", judged, asked, err)
	}
	if s := out.String(); strings.Contains(s, "current") || strings.Contains(s, "challenger") {
		t.Error("audit must not name the model")
	}
	stats := CompareModels("", time.Time{}, time.Time{})
	if len(stats) != 2 || stats[0].Correct == 0 || stats[1].Correct == 0 {
		t.Errorf("both models should be judged: %+v", stats)
	}
}
