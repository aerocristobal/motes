// SPDX-License-Identifier: MIT
package dream

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"motes/internal/core"
)

const verdictCacheFile = "verdict_cache.json"

// verdictCache remembers answers so unchanged notes are not asked about again.
// The key covers the task, the model, the prompt version and the whole prompt,
// which carries the note contents.
type verdictCache struct {
	mu      sync.Mutex
	path    string
	entries map[string]string
}

func loadVerdictCache(dreamDir string) *verdictCache {
	c := &verdictCache{path: filepath.Join(dreamDir, verdictCacheFile), entries: map[string]string{}}
	if data, err := os.ReadFile(c.path); err == nil {
		_ = json.Unmarshal(data, &c.entries)
	}
	return c
}

func cacheKey(task, model string, req StructuredRequest) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{task, model, PromptVersion, req.Prompt, string(req.Schema)}, "\x00")))
	return hex.EncodeToString(sum[:])
}

func (c *verdictCache) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	return v, ok
}

func (c *verdictCache) put(key, value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = value
}

func (c *verdictCache) save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := json.Marshal(c.entries)
	if err != nil {
		return err
	}
	return core.AtomicWrite(c.path, data, 0o600)
}

type question struct {
	task  string
	ids   []string
	req   StructuredRequest
	vocab []string
}

type answered struct {
	question
	response string
	cacheHit bool
	ok       bool // a parseable answer was received
}

// taskRun is one pass of the task approach with one model.
type taskRun struct {
	runID   string
	project string
	dream   string // the dream directory
	cache   *verdictCache

	mu            sync.Mutex
	input, output int
	calls, failed int
	lastErr       error
}

// ask sends one question, or answers it from the cache.
func (tr *taskRun) ask(inv Invoker, q question) answered {
	model := inv.Model()
	key := cacheKey(q.task, model, q.req)
	if resp, ok := tr.cache.get(key); ok {
		return answered{question: q, response: resp, cacheHit: true, ok: true}
	}
	start := time.Now()
	res, err := invokeStructured(inv, q.req)
	var probe map[string]any
	valid := err == nil && decodeAnswer(res.Response, &probe)
	record(callsFile, CallRecord{
		RunID: tr.runID, Task: q.task, Model: model, LatencyMs: time.Since(start).Milliseconds(),
		InputTokens: res.InputTokens, OutputTokens: res.OutputTokens,
		ValidJSON: valid, Fallback: res.Fallback, FinishReason: res.FinishReason, Failed: err != nil,
	})

	tr.mu.Lock()
	tr.calls++
	tr.input += res.InputTokens
	tr.output += res.OutputTokens
	if err != nil {
		tr.failed++
		tr.lastErr = err
	}
	tr.mu.Unlock()

	if valid {
		tr.cache.put(key, res.Response)
	}
	return answered{question: q, response: res.Response, ok: valid}
}

// askAll answers questions with at most concurrency in flight, in order. It
// stops early when the backend is plainly unreachable.
func (tr *taskRun) askAll(inv Invoker, qs []question, concurrency int) ([]answered, error) {
	out := make([]answered, len(qs))
	sem := make(chan struct{}, max(concurrency, 1))
	var wg sync.WaitGroup
	for i, q := range qs {
		sem <- struct{}{}
		tr.mu.Lock()
		dead := tr.failed >= 3 && tr.failed == tr.calls
		lastErr := tr.lastErr
		tr.mu.Unlock()
		if dead {
			<-sem
			wg.Wait()
			return nil, fmt.Errorf("every model request failed: %w", lastErr)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = tr.ask(inv, q)
			if (i+1)%10 == 0 {
				fmt.Printf("  %d/%d questions\n", i+1, len(qs))
			}
		}()
	}
	wg.Wait()
	if len(qs) > 0 && tr.failed == tr.calls && tr.calls > 0 {
		return nil, fmt.Errorf("every model request failed: %w", tr.lastErr)
	}
	return out, nil
}

// direction confirms which way a builds_on link points.
func (tr *taskRun) direction(inv Invoker, ids []string, first, second *core.Mote) string {
	return confirmDirection(first, second, func(req StructuredRequest) (string, bool) {
		d := tr.ask(inv, question{task: TaskDirection, ids: ids, req: req})
		return d.response, d.ok
	})
}

// verdict records one answer and returns its ID. text is the model output a
// later audit needs to see; it stays in the project's dream directory.
func (tr *taskRun) verdict(model, approach, task, verdict, disposition string, evidenceOK, cacheHit bool, ids []string, text string) string {
	id := NewID()
	record(verdictsFile, VerdictRecord{
		ID: id, RunID: tr.runID, Time: time.Now().UTC(), Project: tr.project,
		Task: task, Model: model, Approach: approach, PromptVersion: PromptVersion,
		Verdict: verdict, EvidenceOK: evidenceOK, CacheHit: cacheHit, Disposition: disposition, MoteIDs: ids,
	})
	appendAnswer(tr.dream, answerRecord{ID: id, Task: task, Verdict: verdict, Text: text, MoteIDs: ids})
	return id
}

// buildQuestions turns scan results into the questions this run will ask.
func (do *DreamOrchestrator) buildQuestions(sr *ScanResult, limits core.TaskConfig) (pairs, others []question, err error) {
	motes, err := do.scanner.loadMotes()
	if err != nil {
		return nil, nil, err
	}
	idx, err := do.scanner.indexManager.Load()
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]*core.Mote, len(motes))
	tagStats := map[string]int{}
	for _, m := range motes {
		if m.Status == "deprecated" {
			continue
		}
		byID[m.ID] = m
		for _, t := range m.Tags {
			tagStats[t]++
		}
	}
	linked := func(a, b string) bool {
		return slices.ContainsFunc(idx.Neighbors(a, nil), func(e core.Edge) bool { return e.Target == b }) ||
			slices.ContainsFunc(idx.Neighbors(b, nil), func(e core.Edge) bool { return e.Target == a })
	}

	maxPairs, maxActions, maxTags := orDefault(limits.MaxPairs, 80), orDefault(limits.MaxActions, 20), orDefault(limits.MaxTags, 20)
	for _, p := range taskPairs(sr, linked, maxPairs) {
		a, b := byID[p.A], byID[p.B]
		if a == nil || b == nil {
			continue
		}
		pairs = append(pairs, question{task: TaskPair, ids: []string{p.A, p.B}, req: PairRequest(a, b)})
	}

	for _, c := range sr.ActionCandidates {
		if m := byID[c.MoteID]; m != nil && maxActions > 0 {
			others = append(others, question{task: TaskAction, ids: []string{m.ID}, req: ActionRequest(m)})
			maxActions--
		}
	}

	// Notes with few tags, or a tag nothing else uses, are the ones worth asking about.
	var weak []*core.Mote
	for _, m := range byID {
		if m.Status == "active" && (len(m.Tags) < 2 || slices.ContainsFunc(m.Tags, func(t string) bool { return tagStats[t] == 1 })) {
			weak = append(weak, m)
		}
	}
	sort.Slice(weak, func(i, j int) bool {
		if weak[i].AccessCount != weak[j].AccessCount {
			return weak[i].AccessCount > weak[j].AccessCount
		}
		return weak[i].ID < weak[j].ID
	})
	for _, m := range weak[:min(len(weak), maxTags)] {
		vocab := tagVocabulary(tagStats, m.Tags)
		if len(vocab) > 1 {
			others = append(others, question{task: TaskTags, ids: []string{m.ID}, req: TagRequest(m, vocab), vocab: vocab})
		}
	}
	return pairs, others, nil
}

func orDefault(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

// taskVisions asks every question and turns the answers that pass their checks
// into visions.
func (do *DreamOrchestrator) taskVisions(tr *taskRun, sr *ScanResult) ([]Vision, error) {
	pairs, others, err := do.buildQuestions(sr, do.config.Tasks)
	if err != nil {
		return nil, err
	}
	fmt.Printf("  %d pair and %d single-mote questions for %s\n", len(pairs), len(others), do.batchInvoker.Model())
	results, err := tr.askAll(do.batchInvoker, append(pairs, others...), do.config.Batching.MaxConcurrent)
	if err != nil {
		return nil, err
	}

	model := do.batchInvoker.Model()
	var visions []Vision
	var duplicates [][2]string
	propose := func(a answered, verdict string, evidenceOK bool, text string, v Vision) {
		v.RunID, v.Model, v.Approach, v.PromptVersion = tr.runID, model, "task", PromptVersion
		v.VerdictID = tr.verdict(model, "task", a.task, verdict, DispositionProposed, evidenceOK, a.cacheHit, a.ids, text)
		visions = append(visions, v)
	}
	skip := func(a answered, verdict, disposition, text string) {
		tr.verdict(model, "task", a.task, verdict, disposition, false, a.cacheHit, a.ids, text)
	}

	for _, a := range results {
		if !a.ok {
			continue
		}
		switch a.task {
		case TaskPair:
			var ans pairAnswer
			decodeAnswer(a.response, &ans)
			first, err1 := do.scanner.moteManager.Read(a.ids[0])
			second, err2 := do.scanner.moteManager.Read(a.ids[1])
			if (ans.Relation == RelABuildsOnB || ans.Relation == RelBBuildsOnA) && err1 == nil && err2 == nil && evidenceFound(ans.Evidence, first, second) {
				ans.Relation = tr.direction(do.batchInvoker, a.ids, first, second)
			}
			switch {
			case ans.Relation == RelNone:
				skip(a, RelNone, DispositionNone, ans.Reason)
			case err1 != nil || err2 != nil || !evidenceFound(ans.Evidence, first, second):
				skip(a, ans.Relation, DispositionDropped, ans.Reason)
			default:
				v, ok := pairVision(ans, a.ids[0], a.ids[1])
				if !ok {
					skip(a, ans.Relation, DispositionDropped, ans.Reason)
					continue
				}
				if ans.Relation == RelDuplicate {
					duplicates = append(duplicates, [2]string{a.ids[0], a.ids[1]})
				}
				propose(a, ans.Relation, true, ans.Reason, v)
			}
		case TaskAction:
			var ans actionAnswer
			decodeAnswer(a.response, &ans)
			action, ok := checkAction(ans.Action)
			switch {
			case action == "":
				skip(a, RelNone, DispositionNone, "")
			case !ok:
				skip(a, "action", DispositionDropped, action)
			default:
				propose(a, "action", false, action, Vision{Type: "action_extraction", Action: "add_action", SourceMotes: a.ids, Rationale: action, Severity: "low"})
			}
		case TaskTags:
			var ans tagAnswer
			decodeAnswer(a.response, &ans)
			m, err := do.scanner.moteManager.Read(a.ids[0])
			if err != nil {
				continue
			}
			tags, changed := checkTags(ans.Tags, m.Tags, a.vocab)
			if !changed {
				skip(a, RelNone, DispositionNone, strings.Join(tags, ", "))
				continue
			}
			why := fmt.Sprintf("tags %v become %v", m.Tags, tags)
			propose(a, "tags", false, strings.Join(tags, ", "), Vision{Type: "tag_refinement", Action: "split_tag", SourceMotes: a.ids, Tags: tags, Rationale: why, Severity: "low"})
		}
	}

	visions = append(visions, do.writerVisions(tr, sr, duplicates)...)
	return visions, nil
}

func pairVision(ans pairAnswer, a, b string) (Vision, bool) {
	rationale := fmt.Sprintf("%s (evidence: %q)", strings.TrimSpace(ans.Reason), ans.Evidence)
	link := func(src, dst, linkType string) Vision {
		return Vision{Type: "link_suggestion", Action: "add_link", SourceMotes: []string{src}, TargetMotes: []string{dst}, LinkType: linkType, Rationale: rationale, Severity: "medium"}
	}
	switch ans.Relation {
	case RelRelates:
		return link(a, b, "relates_to"), true
	case RelABuildsOnB:
		return link(a, b, "builds_on"), true
	case RelBBuildsOnA:
		return link(b, a, "builds_on"), true
	case RelDuplicate:
		v := link(a, b, "relates_to")
		v.Rationale = "Possible duplicate: " + rationale
		return v, true
	case RelConflict:
		return Vision{Type: "contradiction", Action: "add_link", SourceMotes: []string{a, b}, Rationale: rationale, Severity: "medium"}, true
	}
	return Vision{}, false
}

// writerVisions asks the large model for the prose a small one should not
// write. Without a writer the work is reported and left undone.
func (do *DreamOrchestrator) writerVisions(tr *taskRun, sr *ScanResult, duplicates [][2]string) []Vision {
	var clusters [][]string
	for _, c := range duplicateClusters(duplicates) {
		if len(c) >= 3 {
			clusters = append(clusters, c)
		}
	}
	if do.writer == nil {
		if n := len(sr.CompressionCandidates) + len(clusters); n > 0 {
			fmt.Printf("  Skipped %d compression and %d merge rewrites: no dream.provider.writer configured\n",
				len(sr.CompressionCandidates), len(clusters))
		}
		return nil
	}

	model := do.writer.Model()
	failedBefore := tr.failed
	var visions []Vision
	write := func(task string, ids []string, req StructuredRequest, originals []*core.Mote, build func(proseAnswer) (Vision, bool)) {
		a := tr.ask(do.writer, question{task: task, ids: ids, req: req})
		var ans proseAnswer
		if !a.ok || !decodeAnswer(a.response, &ans) {
			return
		}
		v, shorter := build(ans)
		if !shorter || !keepsFacts(ans.Title+"\n"+ans.Body, originals...) || !keepsLayout(ans.Body, originals...) {
			tr.verdict(model, "task", task, task, DispositionDropped, false, a.cacheHit, ids, ans.Body)
			return
		}
		v.RunID, v.Model, v.Approach, v.PromptVersion = tr.runID, model, "task", PromptVersion
		v.VerdictID = tr.verdict(model, "task", task, task, DispositionProposed, true, a.cacheHit, ids, v.Rationale)
		visions = append(visions, v)
	}

	for _, id := range sr.CompressionCandidates {
		m, err := do.scanner.moteManager.Read(id)
		if err != nil {
			continue
		}
		write(TaskCompress, []string{id}, CompressRequest(m), []*core.Mote{m}, func(ans proseAnswer) (Vision, bool) {
			return Vision{Type: "compression", Action: "compress", SourceMotes: []string{id}, Rationale: ans.Body, Severity: "low"},
				ans.Body != "" && savesEnough(ans.Body, m.Body)
		})
	}
	for _, ids := range clusters {
		var motes []*core.Mote
		var tags []string
		for _, id := range ids {
			if m, err := do.scanner.moteManager.Read(id); err == nil {
				motes = append(motes, m)
				for _, t := range m.Tags {
					if !slices.Contains(tags, t) {
						tags = append(tags, t)
					}
				}
			}
		}
		if len(motes) < 3 {
			continue
		}
		write(TaskMerge, ids, MergeRequest(motes), motes, func(ans proseAnswer) (Vision, bool) {
			return Vision{Type: "merge_suggestion", Action: "merge", SourceMotes: ids, Tags: tags, Rationale: ans.Title + "\n" + ans.Body, Severity: "medium"},
				ans.Title != "" && ans.Body != ""
		})
	}
	if n := tr.failed - failedBefore; n > 0 {
		fmt.Printf("  %d rewrites failed on %s and were skipped: %v\n", n, model, tr.lastErr)
	}
	return visions
}

// Shadow sends a sample of this run's questions to the current model and to a
// challenger. Both sets of answers are recorded for audit; nothing is applied.
func (do *DreamOrchestrator) Shadow(challenger Invoker) (int, error) {
	start := time.Now()
	do.scanner.ReadOnly()
	sr, err := do.scanner.Scan()
	if err != nil {
		return 0, fmt.Errorf("pre-scan failed: %w", err)
	}
	dreamDir := filepath.Join(do.root, "dream")
	if err := os.MkdirAll(dreamDir, 0o755); err != nil {
		return 0, err
	}
	pairs, others, err := do.buildQuestions(sr, core.TaskConfig{MaxPairs: 20, MaxActions: 5, MaxTags: 5})
	if err != nil {
		return 0, err
	}
	qs := append(pairs, others...)
	var asked int
	for _, inv := range []Invoker{do.batchInvoker, challenger} {
		tr := &taskRun{runID: NewID(), project: scopeFromRoot(do.root), dream: dreamDir, cache: loadVerdictCache(dreamDir)}
		results, err := tr.askAll(inv, qs, do.config.Batching.MaxConcurrent)
		if err != nil {
			return asked, fmt.Errorf("%s: %w", inv.Model(), err)
		}
		for _, a := range results {
			if !a.ok {
				continue
			}
			verdict, text := describeAnswer(a)
			if a.task == TaskPair && (verdict == RelABuildsOnB || verdict == RelBBuildsOnA) {
				first, err1 := do.scanner.moteManager.Read(a.ids[0])
				second, err2 := do.scanner.moteManager.Read(a.ids[1])
				if err1 == nil && err2 == nil {
					verdict = tr.direction(inv, a.ids, first, second)
				}
			}
			tr.verdict(inv.Model(), "task", a.task, verdict, DispositionShadow, false, a.cacheHit, a.ids, text)
			asked++
		}
		if err := tr.cache.save(); err != nil {
			return asked, err
		}
		do.recordRun(tr.runID, inv, "task", time.Since(start), tr.input, tr.output, true)
	}
	return asked, nil
}

// describeAnswer renders an answer as a verdict label and reviewable text.
func describeAnswer(a answered) (verdict, text string) {
	switch a.task {
	case TaskPair:
		var ans pairAnswer
		decodeAnswer(a.response, &ans)
		return ans.Relation, ans.Reason
	case TaskAction:
		var ans actionAnswer
		decodeAnswer(a.response, &ans)
		return "action", ans.Action
	default:
		var ans tagAnswer
		decodeAnswer(a.response, &ans)
		return "tags", strings.Join(ans.Tags, ", ")
	}
}
