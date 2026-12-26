// SPDX-License-Identifier: MIT
package dream

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"motes/internal/core"
)

// DreamOrchestrator coordinates the 4-stage dream pipeline.
type DreamOrchestrator struct {
	root              string
	config            core.DreamConfig
	scanner           *PreScanner
	batcher           *BatchConstructor
	prompts           *PromptBuilder
	batchInvoker      Invoker
	reconInvoker      Invoker
	parser            *ResponseParser
	lucidLog          *LucidLog
	visions           *VisionWriter
	logger            *DreamLogger
	lastAvgConfidence float64 // Set by AutoApply
	writer            Invoker // large model for prose; nil when not configured
	cfg               core.Config
	runID             string
}

// NewDreamOrchestrator creates an orchestrator with all components wired.
// Returns an error when either provider backend cannot be constructed
// (unknown backend value, missing credentials, missing required options, etc.).
func NewDreamOrchestrator(root string, cfg *core.Config) (*DreamOrchestrator, error) {
	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)
	dreamDir := filepath.Join(root, "dream")

	reader := func(id string) (*core.Mote, error) {
		return mm.Read(id)
	}

	scanner := NewPreScanner(root, mm, im, cfg.Dream)
	scanner.SetScoringConfig(cfg.Scoring)

	batchInvoker, err := NewInvoker(cfg.Dream.Provider.Batch, cfg.Dream.Provider.RateLimitRPM)
	if err != nil {
		return nil, fmt.Errorf("batch invoker: %w", err)
	}
	batchInvoker = Gated(batchInvoker, cfg.Dream.Provider.MaxInFlight)
	reconInvoker, err := NewInvoker(cfg.Dream.Provider.Reconciliation, cfg.Dream.Provider.RateLimitRPM)
	if err != nil {
		return nil, fmt.Errorf("reconciliation invoker: %w", err)
	}
	reconInvoker = Gated(reconInvoker, cfg.Dream.Provider.MaxInFlight)

	var writer Invoker
	if w := cfg.Dream.Provider.Writer; w != nil {
		inv, err := NewInvoker(*w, cfg.Dream.Provider.RateLimitRPM)
		if err != nil {
			return nil, fmt.Errorf("writer invoker: %w", err)
		}
		writer = Gated(inv, cfg.Dream.Provider.MaxInFlight)
	}

	return &DreamOrchestrator{
		writer:       writer,
		cfg:          *cfg,
		root:         root,
		config:       cfg.Dream,
		scanner:      scanner,
		batcher:      NewBatchConstructor(cfg.Dream.Batching, reader),
		prompts:      NewPromptBuilder(reader),
		batchInvoker: batchInvoker,
		reconInvoker: reconInvoker,
		parser:       NewResponseParser(),
		lucidLog:     NewLucidLog(cfg.Dream.Journal.MaxTokens),
		visions:      NewVisionWriter(dreamDir),
		logger:       NewDreamLogger(nil, false),
	}, nil
}

// SetMoteLoader overrides the default mote loading for cross-scope dream scanning.
func (do *DreamOrchestrator) SetMoteLoader(loader func() ([]*core.Mote, error)) {
	do.scanner.SetMoteLoader(loader)
}

// LastAvgConfidence returns the average confidence from the most recent AutoApply call.
func (do *DreamOrchestrator) LastAvgConfidence() float64 {
	return do.lastAvgConfidence
}

// SetLogger configures the structured logger for machine-parseable output.
func (do *DreamOrchestrator) SetLogger(logger *DreamLogger) {
	if logger != nil {
		do.logger = logger
	}
}

// Approach returns "task" or "batch" for a config.
func Approach(cfg core.DreamConfig) string {
	switch {
	case cfg.Approach != "":
		return cfg.Approach
	case cfg.Provider.Batch.Backend == "local":
		return "task"
	}
	return "batch"
}

// Close stops any model server the run started.
func (do *DreamOrchestrator) Close() {
	for _, inv := range []Invoker{do.batchInvoker, do.reconInvoker, do.writer} {
		if inv != nil {
			_ = closeInvoker(inv)
		}
	}
}

// Run executes the dream cycle. If dryRun is true, stops after pre-scan.
func (do *DreamOrchestrator) Run(dryRun bool) (*DreamResult, error) {
	dreamDir := filepath.Join(do.root, "dream")
	if err := os.MkdirAll(dreamDir, 0755); err != nil {
		return nil, fmt.Errorf("create dream dir: %w", err)
	}

	start := time.Now()
	do.runID = NewID()
	task := Approach(do.config) == "task"
	if dryRun {
		do.scanner.ReadOnly()
	}

	// Validate lens config before doing any work
	if err := validateLensConfig(do.config.Batching.LensMode); err != nil {
		return nil, err
	}

	// Stage 1: Pre-scan (deterministic, no LLM)
	candidates, err := do.scanner.Scan()
	if err != nil {
		return nil, fmt.Errorf("pre-scan failed: %w", err)
	}
	if task {
		return do.runTasks(candidates, dryRun, start)
	}
	if !candidates.HasWork() {
		result := &DreamResult{Status: "clean", Visions: 0}
		do.writeRunLog(result, time.Since(start))
		return result, nil
	}

	batches := do.batcher.Build(candidates)
	do.lucidLog.Initialize()

	if dryRun {
		do.printDryRun(candidates, batches)
		return &DreamResult{Status: "dry-run", Batches: len(batches)}, nil
	}

	// Clear previous draft visions
	do.visions.ClearDrafts()

	// Stage 2: Batch reasoning (Claude Sonnet, parallel)
	type batchResult struct {
		index        int
		visions      []Vision
		updates      LucidLogUpdates
		inputTokens  int
		outputTokens int
		err          error
	}

	results := make([]batchResult, len(batches))
	maxConcurrent := do.config.Batching.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = 4
	}
	scRuns := do.config.Batching.SelfConsistencyRuns
	if scRuns <= 0 {
		scRuns = 1
	}
	sem := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup

	for i, batch := range batches {
		wg.Add(1)
		go func(i int, batch Batch) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			fmt.Printf("  Batch %d/%d (%s, %d motes", i+1, len(batches), batch.Phase, len(batch.MoteIDs))
			if scRuns > 1 {
				fmt.Printf(", %dx voting", scRuns)
			}
			fmt.Println(")...")

			do.logger.Log(LogEntry{
				Level:      "info",
				Phase:      batch.Phase,
				BatchIndex: i + 1,
				Message:    "batch start",
				MoteCount:  len(batch.MoteIDs),
			})

			batchStart := time.Now()

			lensMode := do.config.Batching.LensMode
			if lensMode.Enabled {
				// Lens mode: one run per lens, collect tagged union (no voting)
				type lensRunResult struct {
					lens         string
					visions      []Vision
					updates      LucidLogUpdates
					inputTokens  int
					outputTokens int
					err          error
				}
				lensResults := make([]lensRunResult, len(lensMode.Lenses))
				var lensWg sync.WaitGroup
				for l, lensName := range lensMode.Lenses {
					lensWg.Add(1)
					go func(l int, lensName string) {
						defer lensWg.Done()
						prompt := do.prompts.BuildBatchPrompt(batch, do.lucidLog, lensName)
						ir, err := do.invoke("batch", do.batchInvoker, prompt, "sonnet")
						if err != nil {
							lensResults[l] = lensRunResult{lens: lensName, err: err}
							return
						}
						visions, updates, parseErr := do.parser.ParseBatchResponse(ir.Response)
						if parseErr != nil && strings.Contains(parseErr.Error(), "no JSON found") {
							do.logFailedResponse(i+1, ir.Response)
						}
						for vi := range visions {
							visions[vi].LensSource = lensName
						}
						lensResults[l] = lensRunResult{lens: lensName, visions: visions, updates: updates, inputTokens: ir.InputTokens, outputTokens: ir.OutputTokens}
					}(l, lensName)
				}
				lensWg.Wait()

				var allLensVisions [][]Vision
				var mergedUpdates LucidLogUpdates
				var batchInput, batchOutput int
				for _, lr := range lensResults {
					if lr.err != nil {
						fmt.Fprintf(os.Stderr, "  warning: lens %q failed for batch %d: %v\n", lr.lens, i+1, lr.err)
						continue
					}
					allLensVisions = append(allLensVisions, lr.visions)
					batchInput += lr.inputTokens
					batchOutput += lr.outputTokens
					mergedUpdates.ObservedPatterns = append(mergedUpdates.ObservedPatterns, lr.updates.ObservedPatterns...)
					mergedUpdates.Tensions = append(mergedUpdates.Tensions, lr.updates.Tensions...)
					mergedUpdates.VisionsSummary = append(mergedUpdates.VisionsSummary, lr.updates.VisionsSummary...)
					mergedUpdates.Interrupts = append(mergedUpdates.Interrupts, lr.updates.Interrupts...)
					mergedUpdates.StrataHealth = append(mergedUpdates.StrataHealth, lr.updates.StrataHealth...)
				}

				merged := MergeLensResults(allLensVisions)
				do.logger.Log(LogEntry{
					Level:        "info",
					Phase:        batch.Phase,
					BatchIndex:   i + 1,
					Message:      "batch complete (lens mode)",
					VisionCount:  len(merged),
					DurationMs:   time.Since(batchStart).Milliseconds(),
					InputTokens:  batchInput,
					OutputTokens: batchOutput,
				})
				results[i] = batchResult{index: i, visions: merged, updates: mergedUpdates, inputTokens: batchInput, outputTokens: batchOutput}

			} else if scRuns == 1 {
				// Single run (no voting, legacy mode)
				prompt := do.prompts.BuildBatchPrompt(batch, do.lucidLog, "")
				ir, err := do.invoke("batch", do.batchInvoker, prompt, "sonnet")
				if err != nil {
					do.logger.Log(LogEntry{
						Level:      "error",
						Phase:      batch.Phase,
						BatchIndex: i + 1,
						Message:    "batch invoke failed",
						Error:      err.Error(),
						PromptLen:  len(prompt),
					})
					results[i] = batchResult{index: i, err: err}
					return
				}
				visions, updates, err := do.parser.ParseBatchResponse(ir.Response)
				if err != nil && strings.Contains(err.Error(), "no JSON found") {
					do.logFailedResponse(i+1, ir.Response)
				}
				do.logger.Log(LogEntry{
					Level:        "info",
					Phase:        batch.Phase,
					BatchIndex:   i + 1,
					Message:      "batch complete",
					VisionCount:  len(visions),
					DurationMs:   time.Since(batchStart).Milliseconds(),
					InputTokens:  ir.InputTokens,
					OutputTokens: ir.OutputTokens,
				})
				results[i] = batchResult{index: i, visions: visions, updates: updates, inputTokens: ir.InputTokens, outputTokens: ir.OutputTokens, err: err}
			} else {
				// Self-consistency: invoke N times, vote on results (legacy mode)
				prompt := do.prompts.BuildBatchPrompt(batch, do.lucidLog, "")
				type runResult struct {
					visions      []Vision
					updates      LucidLogUpdates
					inputTokens  int
					outputTokens int
					err          error
				}
				runResults := make([]runResult, scRuns)
				var runWg sync.WaitGroup
				for r := 0; r < scRuns; r++ {
					runWg.Add(1)
					go func(r int) {
						defer runWg.Done()
						ir, err := do.invoke("batch", do.batchInvoker, prompt, "sonnet")
						if err != nil {
							runResults[r] = runResult{err: err}
							return
						}
						visions, updates, err := do.parser.ParseBatchResponse(ir.Response)
						if err != nil && strings.Contains(err.Error(), "no JSON found") {
							do.logFailedResponse(i+1, ir.Response)
						}
						runResults[r] = runResult{visions: visions, updates: updates, inputTokens: ir.InputTokens, outputTokens: ir.OutputTokens, err: err}
					}(r)
				}
				runWg.Wait()

				// Collect successful vision lists for voting
				var candidates [][]Vision
				var mergedUpdates LucidLogUpdates
				var batchInputTokens, batchOutputTokens int
				for _, rr := range runResults {
					if rr.err != nil {
						continue
					}
					candidates = append(candidates, rr.visions)
					batchInputTokens += rr.inputTokens
					batchOutputTokens += rr.outputTokens
					mergedUpdates.ObservedPatterns = append(mergedUpdates.ObservedPatterns, rr.updates.ObservedPatterns...)
					mergedUpdates.Tensions = append(mergedUpdates.Tensions, rr.updates.Tensions...)
					mergedUpdates.VisionsSummary = append(mergedUpdates.VisionsSummary, rr.updates.VisionsSummary...)
					mergedUpdates.Interrupts = append(mergedUpdates.Interrupts, rr.updates.Interrupts...)
					mergedUpdates.StrataHealth = append(mergedUpdates.StrataHealth, rr.updates.StrataHealth...)
				}

				if len(candidates) == 0 {
					results[i] = batchResult{index: i, err: fmt.Errorf("all %d self-consistency runs failed", scRuns)}
					return
				}

				voted := VoteVisions(candidates, 0.5)
				do.logger.Log(LogEntry{
					Level:        "info",
					Phase:        batch.Phase,
					BatchIndex:   i + 1,
					Message:      "batch complete",
					VisionCount:  len(voted),
					DurationMs:   time.Since(batchStart).Milliseconds(),
					InputTokens:  batchInputTokens,
					OutputTokens: batchOutputTokens,
				})
				results[i] = batchResult{index: i, visions: voted, updates: mergedUpdates, inputTokens: batchInputTokens, outputTokens: batchOutputTokens}
			}
		}(i, batch)
	}
	wg.Wait()

	// Merge results sequentially; tally per-lens vision counts for quality ledger
	var totalInput, totalOutput, batchVisionCount int
	lensBreakdown := make(map[string]int)
	for _, r := range results {
		if r.err != nil {
			fmt.Fprintf(os.Stderr, "  warning: batch %d failed: %v\n", r.index+1, r.err)
			do.lucidLog.RecordBatchFailure(r.index, r.err.Error())
			continue
		}
		if err := do.visions.WriteDrafts(r.visions); err != nil {
			fmt.Fprintf(os.Stderr, "  warning: failed to write draft visions: %v\n", err)
		}
		do.lucidLog.Update(r.updates)
		totalInput += r.inputTokens
		totalOutput += r.outputTokens
		batchVisionCount += len(r.visions)
		for _, v := range r.visions {
			if v.LensSource != "" {
				lensBreakdown[v.LensSource]++
			}
		}
		fmt.Printf("  Batch %d: %d visions\n", r.index+1, len(r.visions))
	}

	// Stage 3: Reconciliation
	// Skip for very small batch counts.
	var finalVisions []Vision
	var reconFailed bool
	batchCount := len(batches)
	skipThreshold := do.config.Reconciliation.SkipThreshold

	shouldReconcile := do.config.Reconciliation.Enabled && batchCount > skipThreshold
	if shouldReconcile {
		reconModel := do.reconInvoker.Model()
		fmt.Printf("  Reconciliation (%s, %d batches)...\n", reconModel, batchCount)
		do.logger.Log(LogEntry{Level: "info", Phase: "reconcile", Message: fmt.Sprintf("reconciliation start (model=%s)", reconModel)})
		reconStart := time.Now()
		drafts := do.visions.ReadDrafts()
		var reconPrompt string
		if do.config.Batching.LensMode.Enabled {
			reconPrompt = do.prompts.BuildReconciliationPrompt(do.lucidLog, drafts, do.config.Batching.LensMode.Lenses...)
		} else {
			reconPrompt = do.prompts.BuildReconciliationPrompt(do.lucidLog, drafts)
		}
		reconResult, invokeErr := do.invoke("reconcile", do.reconInvoker, reconPrompt, reconModel)
		if invokeErr == nil {
			reconInput := reconResult.InputTokens
			if reconInput == 0 {
				reconInput = EstimateTokens(reconPrompt)
			}
			totalInput += reconInput
			totalOutput += reconResult.OutputTokens
		}
		var reconErr error
		finalVisions, reconErr = resolveFinalVisions(drafts, reconAttempt{ran: true, response: reconResult.Response, err: invokeErr}, do.parser)
		if reconErr != nil {
			reconFailed = true
			do.logger.Log(LogEntry{Level: "error", Phase: "reconcile", Message: "reconciliation failed; using draft visions", Error: reconErr.Error()})
			fmt.Fprintf(os.Stderr, "  warning: reconciliation failed, using %d draft visions: %v\n", len(finalVisions), reconErr)
		}
		do.logger.Log(LogEntry{
			Level:       "info",
			Phase:       "reconcile",
			Message:     "reconciliation complete",
			VisionCount: len(finalVisions),
			DurationMs:  time.Since(reconStart).Milliseconds(),
		})
	} else {
		if do.config.Reconciliation.Enabled && batchCount <= skipThreshold {
			fmt.Printf("  Reconciliation skipped (%d batches <= skip threshold %d)\n", batchCount, skipThreshold)
		}
		finalVisions, _ = resolveFinalVisions(do.visions.ReadDrafts(), reconAttempt{}, do.parser)
	}

	// Stage 4: Write final + log
	do.recordBatchVerdicts(finalVisions)
	finalVisions, err = do.writeFinalVisions(finalVisions, candidates)
	if err != nil {
		return nil, err
	}

	// Save lucid log
	llPath := filepath.Join(dreamDir, "lucid_log.json")
	_ = do.lucidLog.Save(llPath)

	// Estimate cost using batch model pricing (dominant cost; recon is a single call)
	estimatedCost := EstimateCost(do.batchInvoker.Model(), totalInput, totalOutput)

	result := &DreamResult{
		Status:        "complete",
		Batches:       len(batches),
		Visions:       len(finalVisions),
		InputTokens:   totalInput,
		OutputTokens:  totalOutput,
		EstimatedCost: estimatedCost,
		BatchVisions:  batchVisionCount,
		ReconFailed:   reconFailed,
	}
	if len(lensBreakdown) > 0 {
		result.LensBreakdown = lensBreakdown
	}
	do.writeRunLog(result, time.Since(start))
	do.recordRun(do.runID, do.batchInvoker, do.approachLabel(), time.Since(start), totalInput, totalOutput, false)
	return result, nil
}

// runTasks is the task approach: one question per candidate, no reconciliation.
func (do *DreamOrchestrator) runTasks(candidates *ScanResult, dryRun bool, start time.Time) (*DreamResult, error) {
	if dryRun {
		pairs, others, err := do.buildQuestions(candidates, do.config.Tasks)
		if err != nil {
			return nil, err
		}
		fmt.Printf("Dream cycle dry run (task approach, %s):\n  %d pair questions\n  %d single-mote questions\n  %d compression candidates\n",
			do.batchInvoker.Model(), len(pairs), len(others), len(candidates.CompressionCandidates))
		return &DreamResult{Status: "dry-run"}, nil
	}

	dreamDir := filepath.Join(do.root, "dream")
	tr := &taskRun{runID: do.runID, project: scopeFromRoot(do.root), dream: dreamDir, cache: loadVerdictCache(dreamDir)}
	visions, err := do.taskVisions(tr, candidates)
	if saveErr := tr.cache.save(); saveErr != nil {
		fmt.Fprintf(os.Stderr, "  warning: save verdict cache: %v\n", saveErr)
	}
	if err != nil {
		return nil, err
	}
	proposed := len(visions)
	visions, err = do.writeFinalVisions(visions, candidates)
	if err != nil {
		return nil, err
	}
	// Stop the server before recording the run, so its peak memory is known.
	do.Close()

	result := &DreamResult{
		Status: "complete", Visions: len(visions), BatchVisions: proposed,
		InputTokens: tr.input, OutputTokens: tr.output,
		EstimatedCost: EstimateCost(do.batchInvoker.Model(), tr.input, tr.output),
	}
	do.writeRunLog(result, time.Since(start))
	do.recordRun(do.runID, do.batchInvoker, "task", time.Since(start), tr.input, tr.output, false)
	return result, nil
}

// writeFinalVisions adds the deterministic advisories and anything still
// awaiting review, drops rejected proposals and saves the list.
func (do *DreamOrchestrator) writeFinalVisions(visions []Vision, candidates *ScanResult) ([]Vision, error) {
	for _, dm := range candidates.DominantMotes {
		visions = append(visions, Vision{
			Type:        "dominant_mote_review",
			SourceMotes: []string{dm.MoteID},
			Rationale:   fmt.Sprintf("Primed in %d/10 sessions with AccessCount=%d (at cap). Hit rate below 60%%. Review whether this mote still earns its prime slot or is coasting on accumulated retrieval strength.", dm.PrimeFreq, dm.AccessCount),
			Severity:    "low",
		})
	}
	for _, dr := range candidates.DecayRiskMotes {
		visions = append(visions, Vision{
			Type:        "decay_risk",
			SourceMotes: []string{dr.MoteID},
			Rationale:   fmt.Sprintf("weight=%.2f, recency=%.2f, score=%.3f within %.3f of min_relevance_threshold. High-value mote approaching irrelevance. Re-access to refresh recency, or archive if no longer applicable.", dr.Weight, dr.RecencyFactor, dr.Score, dr.ScoreGap),
			Severity:    "medium",
		})
	}
	visions = pendingAndProposed(filepath.Join(do.root, "dream"), do.visions.ReadFinal(), visions)
	if err := do.visions.WriteFinal(visions); err != nil {
		return nil, fmt.Errorf("write final visions: %w", err)
	}
	return visions, nil
}

// invoke is a batch-approach model request, recorded in telemetry.
func (do *DreamOrchestrator) invoke(task string, inv Invoker, prompt, tier string) (InvokeResult, error) {
	start := time.Now()
	res, err := inv.Invoke(prompt, tier)
	record(callsFile, CallRecord{
		RunID: do.runID, Task: task, Model: inv.Model(), LatencyMs: time.Since(start).Milliseconds(),
		InputTokens: res.InputTokens, OutputTokens: res.OutputTokens,
		ValidJSON:    err == nil && json.Valid([]byte(extractJSON(res.Response))),
		FinishReason: res.FinishReason, Failed: err != nil,
	})
	return res, err
}

func (do *DreamOrchestrator) approachLabel() string {
	if do.config.Batching.LensMode.Enabled {
		return VotingConfigLabel(do.config)
	}
	return "batch"
}

// recordBatchVerdicts makes each batch-approach vision a judgeable verdict.
func (do *DreamOrchestrator) recordBatchVerdicts(visions []Vision) {
	model, approach := do.batchInvoker.Model(), do.approachLabel()
	for i := range visions {
		v := &visions[i]
		v.RunID, v.Model, v.Approach, v.PromptVersion, v.VerdictID = do.runID, model, approach, "batch-v2", NewID()
		ids := AffectedMoteIDs(*v)
		record(verdictsFile, VerdictRecord{
			ID: v.VerdictID, RunID: do.runID, Time: time.Now().UTC(), Project: scopeFromRoot(do.root),
			Task: v.Type, Model: model, Approach: approach, PromptVersion: v.PromptVersion,
			Verdict: v.Type, Disposition: DispositionProposed, MoteIDs: ids,
		})
		appendAnswer(filepath.Join(do.root, "dream"), answerRecord{ID: v.VerdictID, Task: v.Type, Verdict: v.Type + " " + v.LinkType, Text: v.Rationale, MoteIDs: ids})
	}
}

func (do *DreamOrchestrator) recordRun(runID string, inv Invoker, approach string, elapsed time.Duration, input, output int, shadow bool) {
	r := RunRecord{
		RunID: runID, Time: time.Now().UTC(), Project: scopeFromRoot(do.root),
		Model: inv.Model(), Server: do.config.Provider.Batch.Backend, Approach: approach,
		PromptVersion: PromptVersion, Hardware: Hardware(), DurationS: elapsed.Seconds(),
		InputTokens: input, OutputTokens: output, Shadow: shadow,
	}
	if approach != "task" {
		r.PromptVersion = "batch-v2"
	}
	if url := do.config.Provider.Batch.Options["base_url"]; url != "" {
		r.Server += " " + url
	}
	if do.writer != nil {
		r.Writer = do.writer.Model()
	}
	r.PeakRSSBytes = peakRSS(inv)
	record(runsFile, r)
}

// reconAttempt describes what the reconciliation stage produced. A zero value
// means reconciliation did not run.
type reconAttempt struct {
	ran      bool
	response string
	err      error
}

// resolveFinalVisions decides which visions go to review. A reconciler verdict
// is authoritative, including an empty one. When reconciliation was skipped the
// drafts are kept; when it failed (invoke error or unreadable output) the drafts
// are kept and the failure is returned so the caller can record it.
func resolveFinalVisions(drafts []Vision, attempt reconAttempt, parser *ResponseParser) ([]Vision, error) {
	if !attempt.ran {
		return drafts, nil
	}
	if attempt.err != nil {
		return drafts, fmt.Errorf("invoke reconciler: %w", attempt.err)
	}
	final, err := parser.ParseReconciliationResponse(attempt.response)
	if err != nil {
		return drafts, fmt.Errorf("parse reconciliation: %w", err)
	}
	return final, nil
}

// AutoApply applies pending visions above the confidence threshold, deferring the rest.
func (do *DreamOrchestrator) AutoApply(cfg *core.Config) (applied int, failed int, deferred int, err error) {
	mm := core.NewMoteManager(do.root)
	im := core.NewIndexManager(do.root)
	if _, err := im.Load(); err != nil {
		return 0, 0, 0, fmt.Errorf("load index: %w", err)
	}

	visions := do.visions.ReadFinal()
	if len(visions) == 0 {
		return 0, 0, 0, nil
	}

	// Load feedback stats for confidence scoring
	stats := GetStats(do.root)

	threshold := cfg.Dream.ConfidenceThreshold
	if threshold <= 0 {
		threshold = 0.6
	}

	// Score and split visions
	var toApply, toDefer []Vision
	var totalConfidence float64
	for i := range visions {
		affectedIDs := AffectedMoteIDs(visions[i])
		preScores := SnapshotScores(mm, cfg, affectedIDs)
		visions[i].Confidence = ScoreConfidence(visions[i], stats, preScores)
		totalConfidence += visions[i].Confidence

		if needsReview(visions[i], cfg.Dream.AutoApplyDestructive) {
			toDefer = append(toDefer, visions[i])
		} else if visions[i].Confidence >= threshold {
			toApply = append(toApply, visions[i])
		} else {
			toDefer = append(toDefer, visions[i])
		}
	}
	if len(visions) > 0 {
		do.lastAvgConfidence = totalConfidence / float64(len(visions))
	}

	// Apply high-confidence visions
	for _, v := range toApply {
		affectedIDs := AffectedMoteIDs(v)
		preScores := SnapshotScores(mm, cfg, affectedIDs)

		if applyErr := ApplyVision(v, mm, im, do.root, cfg); applyErr != nil {
			fmt.Fprintf(os.Stderr, "  warning: auto-apply failed: %v\n", applyErr)
			failed++
		} else {
			applied++
			RecordApplied(do.root, v, preScores)
			RecordOutcome(v.VerdictID, OutcomeApplied, 0)
		}
	}

	deferred = len(toDefer)
	for _, v := range toDefer {
		RecordOutcome(v.VerdictID, OutcomeDeferred, 0)
	}

	// Write deferred visions back, or remove file if none remain
	if len(toDefer) > 0 {
		_ = do.visions.WriteFinal(toDefer)
	} else {
		os.Remove(filepath.Join(do.root, "dream", "visions.jsonl"))
	}

	return applied, failed, deferred, nil
}

// needsReview reports whether v waits for a person whatever its confidence.
func needsReview(v Vision, autoApplyDestructive bool) bool {
	// Small models find real conflicts but often mislabel them, and a
	// contradicts edge lowers how notes score.
	if v.Type == "contradiction" && v.Approach == "task" {
		return true
	}
	return destructive(v) && !autoApplyDestructive
}

// destructive reports whether applying v overwrites or retires existing
// content. Such visions wait for review unless the config opts in.
func destructive(v Vision) bool {
	switch v.Type {
	case "compression", "merge_suggestion", "staleness", "tag_refinement", "summarize":
		return true
	}
	return false
}

// UpdateRunLogAutoApply updates the most recent local run log entry with auto-apply stats.
func (do *DreamOrchestrator) UpdateRunLogAutoApply(applied, deferred int, avgConfidence float64) {
	logPath := filepath.Join(do.root, "dream", "log.jsonl")
	entries := readRunLog(logPath)
	if len(entries) == 0 {
		return
	}
	last := &entries[len(entries)-1]
	last.AutoApplied = applied
	last.Deferred = deferred
	last.AvgConfidence = avgConfidence

	var buf strings.Builder
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			continue
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	_ = core.AtomicWrite(logPath, []byte(buf.String()), 0644)
}

func readRunLog(path string) []RunLogEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var entries []RunLogEntry
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var e RunLogEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		entries = append(entries, e)
	}
	return entries
}

// printDryRun outputs the scan results and planned batches without executing.
func (do *DreamOrchestrator) printDryRun(sr *ScanResult, batches []Batch) {
	fmt.Println("Dream cycle dry run:")
	fmt.Println()
	fmt.Printf("  Link candidates:          %d\n", len(sr.LinkCandidates))
	fmt.Printf("  Contradiction candidates: %d\n", len(sr.ContradictionCandidates))
	fmt.Printf("  Overloaded tags:          %d\n", len(sr.OverloadedTags))
	fmt.Printf("  Stale motes:              %d\n", len(sr.StaleMotes))
	fmt.Printf("  Constellation evolution:  %d\n", len(sr.ConstellationEvolution))
	fmt.Printf("  Compression candidates:   %d\n", len(sr.CompressionCandidates))
	fmt.Printf("  Uncrystallized issues:    %d\n", len(sr.UncrystallizedIssues))
	fmt.Printf("  Strata crystallization:   %d\n", len(sr.StrataCrystallization))
	fmt.Printf("  Signal candidates:        %d\n", len(sr.SignalCandidates))
	fmt.Printf("  Merge candidates:         %d\n", len(sr.MergeCandidates))
	fmt.Printf("  Dominant mote candidates: %d\n", len(sr.DominantMotes))
	fmt.Printf("  Decay risk candidates:    %d\n", len(sr.DecayRiskMotes))
	fmt.Println()
	fmt.Printf("  Planned batches: %d\n", len(batches))
	for i, b := range batches {
		fmt.Printf("    Batch %d: %s (%d motes, tasks: %v)\n",
			i+1, b.Phase, len(b.MoteIDs), b.Tasks)
	}
}

func (do *DreamOrchestrator) logFailedResponse(batch int, raw string) {
	logPath := filepath.Join(do.root, "dream", "failed_responses.jsonl")
	preview := raw
	if len(preview) > 2000 {
		preview = preview[:2000]
	}
	entry := struct {
		Timestamp       string `json:"timestamp"`
		Batch           int    `json:"batch"`
		ResponsePreview string `json:"response_preview"`
		ResponseLen     int    `json:"response_len"`
	}{
		Timestamp:       time.Now().UTC().Format(time.RFC3339),
		Batch:           batch,
		ResponsePreview: preview,
		ResponseLen:     len(raw),
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(line)
	f.Write([]byte{'\n'})
}

// validateLensConfig checks that all named lenses are recognized before the dream cycle starts.
func validateLensConfig(lm core.LensModeConfig) error {
	if !lm.Enabled {
		return nil
	}
	for _, name := range lm.Lenses {
		if !KnownLenses[name] {
			return fmt.Errorf("unknown lens %q: valid lenses are %v", name, sortedLensNames())
		}
	}
	return nil
}

func sortedLensNames() []string {
	names := make([]string, 0, len(KnownLenses))
	for k := range KnownLenses {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// scopeFromRoot derives the project name from the .memory root path.
func scopeFromRoot(root string) string {
	return filepath.Base(filepath.Dir(root))
}

func (do *DreamOrchestrator) writeRunLog(result *DreamResult, elapsed time.Duration) {
	now := time.Now().UTC().Format(time.RFC3339)
	votingCfg := VotingConfigLabel(do.config)

	var reconFilterRate float64
	if result.BatchVisions > 0 {
		reconFilterRate = 1.0 - float64(result.Visions)/float64(result.BatchVisions)
	}

	// Compute average agreement from final visions
	var avgAgreement float64
	finalVisions := do.visions.ReadFinal()
	if len(finalVisions) > 0 {
		var totalAgreement float64
		for _, v := range finalVisions {
			totalAgreement += v.Agreement
		}
		avgAgreement = totalAgreement / float64(len(finalVisions))
	}

	logPath := filepath.Join(do.root, "dream", "log.jsonl")
	entry := RunLogEntry{
		Timestamp:       now,
		Status:          result.Status,
		Batches:         result.Batches,
		Visions:         result.Visions,
		DurationS:       elapsed.Seconds(),
		InputTokens:     result.InputTokens,
		OutputTokens:    result.OutputTokens,
		EstimatedCost:   result.EstimatedCost,
		VotingConfig:    votingCfg,
		BatchVisions:    result.BatchVisions,
		ReconVisions:    result.Visions,
		ReconFilterRate: reconFilterRate,
		AvgAgreement:    avgAgreement,
		ReconFailed:     result.ReconFailed,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')

	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(line)

	// Write to global quality ledger (best-effort)
	project := scopeFromRoot(do.root)
	var costPerVision float64
	if result.Visions > 0 {
		costPerVision = result.EstimatedCost / float64(result.Visions)
	}
	qe := QualityEntry{
		Timestamp:       now,
		Project:         project,
		VotingConfig:    votingCfg,
		Model:           do.batchInvoker.Model(),
		Batches:         result.Batches,
		BatchVisions:    result.BatchVisions,
		ReconVisions:    result.Visions,
		ReconFilterRate: reconFilterRate,
		AvgAgreement:    avgAgreement,
		DurationS:       elapsed.Seconds(),
		InputTokens:     result.InputTokens,
		OutputTokens:    result.OutputTokens,
		EstimatedCost:   result.EstimatedCost,
		CostPerVision:   costPerVision,
	}
	if len(result.LensBreakdown) > 0 {
		qe.LensBreakdown = result.LensBreakdown
	}
	_ = AppendQualityEntry(qe) // Non-critical
}
