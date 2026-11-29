// SPDX-License-Identifier: MIT
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"motes/internal/core"
	"motes/internal/dream"
	"motes/internal/format"
	"motes/internal/prime"
	"motes/internal/strata"
)

var (
	primeJSON         bool
	primeHook         bool
	primeMode         string
	primeDebug        bool
	primeMemoriesOnly bool
	primeMCP          bool
	primeFull         bool
	primeExport       bool
)

// truncationDirective re-exports prime.TruncationDirective under the
// pre-existing local name so existing references and downstream tests
// continue to compile unchanged. The canonical literal lives in
// internal/prime/render.go (STORY-ADAPRIME-001).
const truncationDirective = prime.TruncationDirective

// lastPrimeFilename re-exports prime.LastPrimeFilename for the same reason.
const lastPrimeFilename = prime.LastPrimeFilename

// PrimeOutput is the JSON output structure for mote prime --json.
//
// STORY-ADAPRIME-001 added Mode and ModeSource at the top so the JSON
// envelope leads with the resolved mode (auto-detected MCP/CLI or
// explicit --mcp/--full). Both use `omitempty`: pre-story consumers see
// the unchanged shape when the mode envelope is empty (which never
// happens in current code paths but keeps the addition formally
// non-breaking per Q5 / STORY-JSCHEMA-001).
type PrimeOutput struct {
	Mode             string             `json:"mode,omitempty"`
	ModeSource       string             `json:"mode_source,omitempty"`
	TruncationNotice string             `json:"truncation_notice"`
	ProseSection     string             `json:"prose_section,omitempty"`
	Memories         []MemoryEntry      `json:"memories"`
	ReadyTasks       []MoteEntry        `json:"ready_tasks,omitempty"`
	ActiveTasks      []MoteEntry        `json:"active_tasks"`
	Decisions        []MoteEntry        `json:"decisions"`
	Lessons          []MoteEntry        `json:"lessons"`
	Explores         []MoteEntry        `json:"explores"`
	ContentEchoes    []MoteEntry        `json:"content_echoes,omitempty"`
	Strata           []StrataEntry      `json:"strata,omitempty"`
	CodeContext      []CodeContextEntry `json:"code_context,omitempty"`
}

// MemoryEntry represents a single durable memory in JSON output.
type MemoryEntry struct {
	Key  string `json:"key"`
	Body string `json:"body"`
}

// CodeContextEntry represents a strata chunk surfaced by git-diff file analysis.
type CodeContextEntry struct {
	ChunkID    string  `json:"chunk_id"`
	Score      float64 `json:"score"`
	SourcePath string  `json:"source_path"`
	Snippet    string  `json:"snippet"`
}

// MoteEntry represents a single mote in JSON output.
type MoteEntry struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Score   float64  `json:"score"`
	Tags    []string `json:"tags"`
	Snippet string   `json:"snippet"`
	Action  string   `json:"action,omitempty"`
	Global  bool     `json:"global,omitempty"`
}

// StrataEntry represents a strata anchor in JSON output.
type StrataEntry struct {
	ID     string `json:"id"`
	Corpus string `json:"corpus"`
	Hint   string `json:"hint"`
}

var primeCmd = &cobra.Command{
	Use:   "prime [topic...]",
	Short: "Output context priming for the current session",
	RunE:  runPrime,
}

func init() {
	primeCmd.Flags().BoolVar(&primeJSON, "json", false, "Output in JSON format")
	primeCmd.Flags().BoolVar(&primeHook, "hook", false, "Wrap output in {\"additionalContext\": ...} JSON for hooks")
	primeCmd.Flags().StringVar(&primeMode, "mode", "startup", "Output mode: startup (full), resume (abbreviated), compact (full + body snippets)")
	primeCmd.Flags().BoolVar(&primeDebug, "debug", false, "Surface underlying errors instead of failing silently (also: MOTE_DEBUG=1)")
	primeCmd.Flags().BoolVar(&primeMemoriesOnly, "memories-only", false, "Emit only the persistent-memories section (compact hook contexts)")
	primeCmd.Flags().BoolVar(&primeMCP, "mcp", false, "Force brief MCP-mode payload (overrides auto-detection)")
	primeCmd.Flags().BoolVar(&primeFull, "full", false, "Force full CLI-mode payload (overrides auto-detection)")
	primeCmd.Flags().BoolVar(&primeExport, "export", false, "Print the baked-in default PRIME.md template to stdout for customization (no live data)")
	rootCmd.AddCommand(primeCmd)
}

// primeDebugEnabled reports whether the silent-failure escape hatch is active.
// Either the --debug flag or MOTE_DEBUG=1/true/yes (case-insensitive) opts in.
func primeDebugEnabled() bool {
	if primeDebug {
		return true
	}
	v := os.Getenv("MOTE_DEBUG")
	return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
}

// emitSilentEnvelope writes the mode-appropriate empty payload to stdout for
// the silent-failure path. Default text mode emits nothing; --hook emits "{}"
// (matching emitHookEnvelope's empty-body behavior); --json emits an empty
// PrimeOutput envelope so downstream parsers see the stable schema.
func emitSilentEnvelope() {
	switch {
	case primeHook:
		fmt.Println("{}")
	case primeJSON:
		empty := PrimeOutput{
			Memories:    []MemoryEntry{},
			ActiveTasks: []MoteEntry{},
			Decisions:   []MoteEntry{},
			Lessons:     []MoteEntry{},
			Explores:    []MoteEntry{},
		}
		data, _ := json.Marshal(empty)
		fmt.Println(string(data))
	}
}

// runPrime is the cobra dispatcher. It captures runPrimeInner's stdout so
// the full prime body can be persisted to .memory/last_prime.txt for agents
// whose host truncates the displayed preview, then either wraps the body in
// the hook envelope (--hook) or writes it through to real stdout.
//
// Silent-failure contract (STORY-BR-23-4): any error from runPrimeInner —
// missing .memory/, corrupt index, permission denied, or a recovered panic —
// is converted into a silent exit 0 with the mode-appropriate empty payload
// on stdout. Set MOTE_DEBUG=1 or pass --debug to surface the underlying error.
//
// STORY-ADAPRIME-001: --mcp / --full mutex is checked BEFORE the silent-
// failure trap and BEFORE the stdout pipe so the error path produces no
// partial output (Scenario 6: stdout empty, no truncation directive leak).
// Flag misuse is a developer error, not an environmental condition, so it
// always surfaces regardless of --debug.
func runPrime(cmd *cobra.Command, args []string) (returnErr error) {
	if primeMCP && primeFull {
		return jsonEnvErr(primeJSON, "flag_conflict", 2,
			"--mcp and --full are mutually exclusive")
	}

	// STORY-PRIMEOVR-001 — handle --export BEFORE the silent-failure trap
	// and the stdout pipe. The export path emits a static template (no
	// project state involved), so silent-failure is unnecessary; and the
	// TTY hint (Scenario 9) needs the real stdout FD, not the pipe.
	if primeExport {
		return runPrimeExport()
	}

	defer func() {
		if r := recover(); r != nil {
			if primeDebugEnabled() {
				returnErr = fmt.Errorf("prime panic: %v", r)
				return
			}
			emitSilentEnvelope()
			returnErr = nil
		}
	}()

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		if primeDebugEnabled() {
			return err
		}
		emitSilentEnvelope()
		return nil
	}
	os.Stdout = w
	runErr := runPrimeInner(cmd, args)
	w.Close()
	os.Stdout = old

	captured, _ := io.ReadAll(r)
	if runErr != nil {
		if primeDebugEnabled() {
			return runErr
		}
		emitSilentEnvelope()
		return nil
	}

	persistLastPrime(captured)

	if primeHook {
		return emitHookEnvelope(captured)
	}
	_, _ = os.Stdout.Write(captured)
	return nil
}

// runPrimeExport implements `mote prime --export` (STORY-PRIMEOVR-001
// Scenarios 5 and 9). Writes the baked-in starter template to stdout
// and, when stdout is a TTY, appends a one-line redirect hint to
// stderr so an interactive user doesn't end up staring at the template
// wondering what just happened.
//
// Composition rules:
//   - Output does NOT include the truncation directive (mote-generated
//     at render time, not part of the user-customizable body).
//   - Output does NOT include any data section (memories, ready tasks,
//     decisions, lessons, ...) — this is a TEMPLATE, not a live render.
//   - Exit code is always 0.
//   - The TTY hint is suppressed when stdout is piped, so
//     `mote prime --export > .memory/PRIME.md` produces a clean file.
func runPrimeExport() error {
	_, _ = io.WriteString(os.Stdout, prime.DefaultExportTemplate())
	if format.IsTTY(os.Stdout.Fd()) {
		fmt.Fprintln(os.Stderr,
			"Hint: pipe to a file, e.g., `mote prime --export > .memory/PRIME.md`")
	}
	return nil
}

// emitHookEnvelope wraps body in {"additionalContext": "<body>"} for agent
// host SessionStart/PreCompact hooks. Preserves the prior runPrimeHook
// behavior of emitting "{}" when body is empty.
func emitHookEnvelope(body []byte) error {
	text := strings.TrimSpace(string(body))
	if text == "" {
		fmt.Println("{}")
		return nil
	}
	out := struct {
		AdditionalContext string `json:"additionalContext"`
	}{AdditionalContext: text}
	data, _ := json.Marshal(out)
	fmt.Println(string(data))
	return nil
}

// persistLastPrime writes body to .memory/last_prime.txt atomically.
// Best-effort: a missing project root or a write failure does not block stdout.
// (findMemoryRoot returns the .memory/ path itself, not the project parent.)
// Uses the non-fatal findMemoryRoot so it composes with the silent-failure
// trap in runPrime — a successful prime that races against rmdir doesn't
// crash the binary via os.Exit.
func persistLastPrime(body []byte) {
	root, err := findMemoryRoot()
	if err != nil {
		return
	}
	path := filepath.Join(root, lastPrimeFilename)
	_ = core.AtomicWrite(path, body, 0644)
}

func runPrimeInner(cmd *cobra.Command, args []string) error {
	root, err := findMemoryRoot()
	if err != nil {
		return err
	}
	cfg, err := core.LoadConfig(root)
	if err != nil {
		return err
	}

	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)

	motes, err := readAllWithGlobal(mm)
	if err != nil {
		return fmt.Errorf("read motes: %w", err)
	}

	// Build unified cross-scope edge index (transient, no disk write)
	idx := im.BuildInMemory(motes)

	// Read session state
	session := core.ReadSessionState(root)

	// Write/update session state on prime
	if session == nil {
		session = &core.SessionState{
			StartTime: time.Now().UTC().Format(time.RFC3339),
		}
	}
	if len(args) > 0 {
		session.Topics = args
	}
	_ = core.WriteSessionState(root, session)

	// Use session topics as fallback if no args given
	if len(args) == 0 && session != nil && len(session.Topics) > 0 {
		args = session.Topics
	}

	// Persistent memories — durable rules saved via `mote remember`. Always
	// rendered before any other section so they survive bottom-up truncation
	// by agent hosts (same rationale as truncationDirective below).
	memStore := core.NewMemoryStore(root)
	memories, memErr := memStore.List("")
	if memErr != nil && primeDebugEnabled() {
		return memErr
	}

	// STORY-ADAPRIME-001: resolve MCP-vs-CLI mode BEFORE printing the
	// truncation directive so the MCP-mode renderer can own its full
	// payload (including the directive). Detection failures are silent
	// by default; --debug surfaces them on stderr.
	homeDir, _ := os.UserHomeDir()
	var detected bool
	var detectWarnings []string
	if homeDir != "" {
		detected, detectWarnings = prime.DetectMCPServerVerbose(homeDir)
	}
	if primeDebugEnabled() {
		for _, w := range detectWarnings {
			fmt.Fprintln(os.Stderr, "mote prime: "+w)
		}
	}
	mode, source := prime.ResolveMode(primeMCP, primeFull, detected)

	if primeMemoriesOnly {
		return emitMemoriesOnly(memories, mode, source)
	}

	// STORY-PRIMEOVR-001 — resolve the optional PRIME.md prose preamble.
	// `--memories-only` short-circuits above (Sprint 1 contract), so
	// override resolution happens only for the CLI and MCP render paths.
	// Tier failures fall through silently; --debug surfaces them, even
	// when no override resolved (so an operator with three failing tiers
	// can still diagnose the misconfiguration).
	override, overrideDebug := prime.ResolveOverride(root, homeDir)
	if primeDebugEnabled() {
		for _, msg := range overrideDebug {
			fmt.Fprintln(os.Stderr, "mote prime: "+msg)
		}
	}
	overrideContent := ""
	if override != nil {
		overrideContent = override.Content
	}

	if mode == prime.ModeMCP {
		return emitMCPMode(memories, source, overrideContent)
	}

	// --- CLI mode below — byte-for-byte unchanged from pre-story baseline
	//     for the text/hook paths; --json additively gains mode/mode_source. ---

	// Truncation directive — first line of every text/hook output so that
	// head-N style truncation still preserves it. JSON output emits the
	// directive as the truncation_notice struct field instead, to keep the
	// payload valid JSON.
	if !primeJSON {
		fmt.Println(truncationDirective)
		fmt.Println()
		// STORY-PRIMEOVR-001 — PRIME.md prose preamble between the
		// truncation directive and the data sections. Verbatim, with a
		// trailing blank line so the next section header is offset.
		if overrideContent != "" {
			fmt.Println(overrideContent)
			fmt.Println()
		}
	}

	if len(memories) > 0 && !primeJSON {
		printMemoriesSection(memories)
	}

	// Resume mode: abbreviated output — active tasks + session-accessed motes only
	if primeMode == "resume" {
		return runPrimeResume(root, mm, motes, args)
	}

	// Get live tasks (active + in_progress) sorted by weight
	var activeTasks []*core.Mote
	for _, m := range motes {
		if m.Type == "task" && core.IsLive(m.Status) {
			activeTasks = append(activeTasks, m)
		}
	}
	sort.Slice(activeTasks, func(i, j int) bool {
		return activeTasks[i].Weight > activeTasks[j].Weight
	})

	// Fallback: no live tasks → show top 5 by weight (text/hook mode only).
	// JSON mode falls through to emit a PrimeOutput envelope with empty arrays
	// plus the truncation_notice field, so `mote prime --json` always produces
	// valid JSON parseable as a whole.
	if len(activeTasks) == 0 && !primeJSON {
		fmt.Println("No active tasks. Showing top motes by weight:")
		fmt.Println()
		var active []*core.Mote
		for _, m := range motes {
			if core.IsLive(m.Status) {
				active = append(active, m)
			}
		}
		sort.Slice(active, func(i, j int) bool {
			return active[i].Weight > active[j].Weight
		})
		if len(active) > 5 {
			active = active[:5]
		}
		for _, m := range active {
			fmt.Printf("  [%.2f] %s  %s — %s\n", m.Weight, m.ID, m.Type, m.Title)
		}
		return nil
	}

	// Take top 2 active tasks
	if len(activeTasks) > 2 {
		activeTasks = activeTasks[:2]
	}

	// Collect ready tasks (unblocked, actionable now)
	readyTasks, _ := mm.List(core.ListFilters{Ready: true, Type: "task"})
	sort.Slice(readyTasks, func(i, j int) bool {
		return readyTasks[i].Weight > readyTasks[j].Weight
	})
	if len(readyTasks) > 5 {
		readyTasks = readyTasks[:5]
	}

	// Collect ambient context
	ambient := core.CollectAmbientContext()

	// Build scoring/traversal
	scorer := core.NewScoreEngine(cfg.Scoring, idx.ConceptStats)
	ss := core.NewSeedSelector(motes, idx.TagStats, cfg.Priming.Signals, loadTextSearcher(root))
	ss.SetConceptIndex(core.BuildConceptIndex(idx))

	var allResults []core.ScoredMote
	seen := make(map[string]bool)

	// Print ready to start section (tasks with all blockers cleared).
	// Text-only — JSON mode emits these via PrimeOutput.ReadyTasks instead.
	if len(readyTasks) > 0 && !primeJSON {
		fmt.Println("## Ready to start")
		fmt.Println()
		for _, t := range readyTasks {
			fmt.Printf("  [%.2f] %s — %s\n", t.Weight, t.ID, t.Title)
			if len(t.Tags) > 0 {
				fmt.Printf("         tags: %s\n", format.TagList(t.Tags))
			}
		}
		fmt.Println()
	}

	// Active work section: text headers are gated on !primeJSON, but the
	// per-task traversal logic must keep running so allResults is populated
	// for both text rendering and the JSON envelope.
	if !primeJSON {
		fmt.Println("## Active work")
		fmt.Println()
	}
	for _, task := range activeTasks {
		if !primeJSON {
			fmt.Printf("  [%.2f] %s — %s\n", task.Weight, task.ID, task.Title)
			if len(task.Tags) > 0 {
				fmt.Printf("         tags: %s\n", format.TagList(task.Tags))
			}
			// Show concept terms from concept_ref edges
			conceptEdges := idx.Neighbors(task.ID, map[string]bool{"concept_ref": true})
			if len(conceptEdges) > 0 {
				var terms []string
				for _, e := range conceptEdges {
					terms = append(terms, "[["+e.Target+"]]")
				}
				fmt.Printf("         concepts: %s\n", strings.Join(terms, " "))
			}
		}

		if len(args) == 0 {
			// Build topic from task tags + title keywords
			topic := task.Title
			if len(task.Tags) > 0 {
				topic += " " + strings.Join(task.Tags, " ")
			}

			seeds := ss.SelectSeeds(topic, ambient)
			matchedTags := matchedTagsFor(topic, idx)
			traverser := core.NewGraphTraverser(idx, scorer, cfg.Scoring)
			results := traverser.Traverse(seeds, matchedTags, func(id string) (*core.Mote, error) {
				return mm.Read(id)
			})

			for _, sm := range results {
				if !seen[sm.Mote.ID] {
					seen[sm.Mote.ID] = true
					allResults = append(allResults, sm)
				}
			}
		}
	}
	if !primeJSON {
		fmt.Println()
	}

	// If topic args given, use them for seed selection instead of task-based
	if len(args) > 0 {
		topic := strings.Join(args, " ")
		seeds := ss.SelectSeeds(topic, ambient)
		matchedTags := matchedTagsFor(topic, idx)
		traverser := core.NewGraphTraverser(idx, scorer, cfg.Scoring)
		results := traverser.Traverse(seeds, matchedTags, func(id string) (*core.Mote, error) {
			return mm.Read(id)
		})
		for _, sm := range results {
			if !seen[sm.Mote.ID] {
				seen[sm.Mote.ID] = true
				allResults = append(allResults, sm)
			}
		}
	}

	// Content similarity expansion
	csCfg := cfg.Dream.PreScan.ContentSimilarity
	if csCfg.Enabled {
		bm25Idx, _ := loadMoteBM25(root)
		if bm25Idx != nil && bm25Idx.DocCount > 0 {
			topK := csCfg.TopK
			if topK <= 0 {
				topK = 3
			}
			minScore := csCfg.MinScore
			if minScore <= 0 {
				minScore = bm25Idx.ThresholdFor("content_similarity")
			}
			maxTerms := csCfg.MaxTerms
			if maxTerms <= 0 {
				maxTerms = 8
			}
			boost := csCfg.PrimingBoost
			if boost <= 0 {
				boost = 0.15
			}

			// Build mote lookup for results
			moteByID := make(map[string]*core.Mote, len(motes))
			for _, m := range motes {
				moteByID[m.ID] = m
			}

			// For each seed mote (active tasks + traversal results), find content-similar motes
			var contentEchoes []core.ScoredMote
			seeds := make([]string, 0, len(activeTasks)+len(allResults))
			for _, t := range activeTasks {
				if !seen[t.ID] {
					seeds = append(seeds, t.ID)
				}
			}
			for _, sm := range allResults {
				seeds = append(seeds, sm.Mote.ID)
			}
			for _, seedID := range seeds {
				similar := bm25Idx.FindSimilar(seedID, topK, minScore, maxTerms)
				for _, sr := range similar {
					if seen[sr.DocID] {
						continue
					}
					if m, ok := moteByID[sr.DocID]; ok && core.IsLive(m.Status) {
						seen[sr.DocID] = true
						contentEchoes = append(contentEchoes, core.ScoredMote{
							Mote:  m,
							Score: boost,
						})
					}
				}
			}
			allResults = append(allResults, contentEchoes...)
		}
	}

	// Group results by type
	decisions := filterByType(allResults, "decision")
	lessons := filterByType(allResults, "lesson")
	explores := filterByType(allResults, "explore")

	// Code context from git diff + strata
	codeContextResults := queryStrataForChangedFiles(root, ambient.RecentFiles, cfg)

	// JSON output mode
	if primeJSON {
		var jsonEchoes []core.ScoredMote
		if csCfg.Enabled && csCfg.PrimingBoost > 0 {
			for _, sm := range allResults {
				if sm.Score == csCfg.PrimingBoost {
					jsonEchoes = append(jsonEchoes, sm)
				}
			}
		}
		out := PrimeOutput{
			Mode:             string(mode),
			ModeSource:       string(source),
			TruncationNotice: truncationDirective,
			ProseSection:     overrideContent,
			Memories:         memoriesToEntries(memories),
			ReadyTasks:       scoredMotesToEntries(readyTasks, nil),
			ActiveTasks:      scoredMotesToEntries(activeTasks, nil),
			Decisions:        scoredMotesToEntriesFromScored(decisions),
			Lessons:          scoredMotesToEntriesFromScored(lessons),
			Explores:         scoredMotesToEntriesFromScored(explores),
			ContentEchoes:    scoredMotesToEntriesFromScored(jsonEchoes),
		}
		for _, sm := range allResults {
			if sm.Mote.Type == "anchor" && sm.Mote.StrataCorpus != "" {
				hint := sm.Mote.StrataQueryHint
				if hint == "" {
					hint = sm.Mote.Title
				}
				out.Strata = append(out.Strata, StrataEntry{
					ID:     sm.Mote.ID,
					Corpus: sm.Mote.StrataCorpus,
					Hint:   hint,
				})
			}
		}
		for _, cr := range codeContextResults {
			out.CodeContext = append(out.CodeContext, CodeContextEntry{
				ChunkID:    cr.Chunk.ID,
				Score:      cr.Score,
				SourcePath: cr.Chunk.SourcePath,
				Snippet:    format.Truncate(strings.ReplaceAll(cr.Chunk.Text, "\n", " "), 120),
			})
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal json: %w", err)
		}
		fmt.Println(string(data))
		// Batch access updates
		for _, sm := range allResults {
			_ = mm.AppendAccessBatchPrimed(sm.Mote.ID)
		}
		return nil
	}

	if len(decisions) > 0 {
		fmt.Println("## Relevant decisions")
		fmt.Println()
		for _, sm := range decisions {
			printScoredMote(sm)
		}
		fmt.Println()
	}

	if len(lessons) > 0 {
		fmt.Println("## Key lessons")
		fmt.Println()
		for _, sm := range lessons {
			printScoredMote(sm)
		}
		fmt.Println()
	}

	if len(explores) > 0 {
		fmt.Println("## Prior explorations")
		fmt.Println()
		for _, sm := range explores {
			printScoredMote(sm)
		}
		fmt.Println()
	}

	// Content echoes — motes surfaced by content similarity, not explicit links
	if csCfg.Enabled {
		var echoes []core.ScoredMote
		for _, sm := range allResults {
			if sm.Score == csCfg.PrimingBoost && sm.Score > 0 {
				echoes = append(echoes, sm)
			}
		}
		if len(echoes) > 0 {
			fmt.Println("## Content echoes")
			fmt.Println()
			for _, sm := range echoes {
				printScoredMote(sm)
			}
			fmt.Println()
		}
	}

	// Code context from changed files
	if len(codeContextResults) > 0 {
		fmt.Println("## Code context")
		fmt.Println()
		for _, cr := range codeContextResults {
			snippet := format.Truncate(strings.ReplaceAll(cr.Chunk.Text, "\n", " "), 120)
			fmt.Printf("  [%.2f] %s — %s\n", cr.Score, cr.Chunk.ID, snippet)
			fmt.Printf("         source: %s\n", cr.Chunk.SourcePath)
		}
		fmt.Println()
	}

	// Contradiction warnings
	printContradictions(allResults, idx)

	// Dream notices
	dreamDir := filepath.Join(root, "dream")
	printDreamNotices(dreamDir, cfg)

	// Available strata from anchor motes in results
	printStrataSection(allResults)

	// Proactive strata suggestions
	var effectiveTopic string
	if len(args) > 0 {
		effectiveTopic = strings.Join(args, " ")
	} else if len(activeTasks) > 0 {
		effectiveTopic = activeTasks[0].Title
		if len(activeTasks[0].Tags) > 0 {
			effectiveTopic += " " + strings.Join(activeTasks[0].Tags, " ")
		}
	}
	printProactiveStrata(motes, effectiveTopic)

	// Batch access updates
	for _, sm := range allResults {
		_ = mm.AppendAccessBatchPrimed(sm.Mote.ID)
	}

	return nil
}

func printDreamNotices(dreamDir string, cfg *core.Config) {
	// Check last dream run
	logPath := filepath.Join(dreamDir, "log.jsonl")
	if data, err := os.ReadFile(logPath); err == nil && len(data) > 0 {
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) > 0 {
			lastLine := lines[len(lines)-1]
			var entry dream.RunLogEntry
			if err := json.Unmarshal([]byte(lastLine), &entry); err == nil && entry.Timestamp != "" {
				if t, err := time.Parse(time.RFC3339, entry.Timestamp); err == nil {
					daysSince := int(time.Since(t).Hours() / 24)
					hint := cfg.Dream.ScheduleHintDays
					if hint <= 0 {
						hint = 2
					}
					if daysSince > hint {
						fmt.Printf("## Dream cycle\n\n")
						fmt.Printf("  Last dream run: %d days ago (hint: every %d days)\n", daysSince, hint)
						fmt.Printf("  Consider running: mote dream\n\n")
					}
				}
			}
		}
	}

	// Count pending visions
	vw := dream.NewVisionWriter(dreamDir)
	pending := vw.ReadFinal()
	if len(pending) > 0 {
		fmt.Printf("## Pending visions\n\n")
		fmt.Printf("  %d visions pending review — run: mote dream review\n\n", len(pending))
	}
}

func printStrataSection(results []core.ScoredMote) {
	var anchors []core.ScoredMote
	for _, sm := range results {
		if sm.Mote.Type == "anchor" && sm.Mote.StrataCorpus != "" {
			anchors = append(anchors, sm)
		}
	}
	if len(anchors) == 0 {
		return
	}
	fmt.Println("## Available strata")
	fmt.Println()
	for _, sm := range anchors {
		hint := sm.Mote.StrataQueryHint
		if hint == "" {
			hint = sm.Mote.Title
		}
		fmt.Printf("  %s — corpus: %s (hint: %s)\n", sm.Mote.ID, sm.Mote.StrataCorpus, hint)
	}
	fmt.Println()
}

func printProactiveStrata(motes []*core.Mote, topic string) {
	if topic == "" {
		return
	}
	topicKeywords := core.ExtractKeywords(topic)
	if len(topicKeywords) == 0 {
		return
	}

	type suggestion struct {
		id      string
		corpus  string
		hint    string
		overlap int
	}
	var suggestions []suggestion

	for _, m := range motes {
		if m.Type != "anchor" || m.StrataCorpus == "" || m.StrataQueryHint == "" {
			continue
		}
		hintKeywords := core.ExtractKeywords(m.StrataQueryHint)
		overlap := 0
		for _, tk := range topicKeywords {
			for _, hk := range hintKeywords {
				if strings.EqualFold(tk, hk) {
					overlap++
					break
				}
			}
		}
		if overlap >= 2 {
			suggestions = append(suggestions, suggestion{
				id: m.ID, corpus: m.StrataCorpus, hint: m.StrataQueryHint, overlap: overlap,
			})
		}
	}

	if len(suggestions) == 0 {
		return
	}

	fmt.Println("## Suggested strata queries")
	fmt.Println()
	for _, s := range suggestions {
		fmt.Printf("  mote strata query %s %q  (overlap: %d keywords)\n",
			s.corpus, s.hint, s.overlap)
	}
	fmt.Println()
}

// printMemoriesSection renders the `## Persistent memories` section in
// text mode. Caller checks len(memories) > 0 before invoking.
func printMemoriesSection(memories []core.MemoryRecord) {
	fmt.Println("## Persistent memories")
	fmt.Println()
	keyWidth := 0
	for _, m := range memories {
		if len(m.Key) > keyWidth {
			keyWidth = len(m.Key)
		}
	}
	for _, m := range memories {
		fmt.Printf("  %-*s  %s\n", keyWidth, m.Key, format.Truncate(m.Body, 200))
	}
	fmt.Println()
}

// memoriesToEntries converts MemoryRecord slices to the JSON envelope
// type. Always returns a non-nil slice so the JSON output is stable.
func memoriesToEntries(memories []core.MemoryRecord) []MemoryEntry {
	entries := make([]MemoryEntry, 0, len(memories))
	for _, m := range memories {
		entries = append(entries, MemoryEntry{Key: m.Key, Body: m.Body})
	}
	return entries
}

// emitMemoriesOnly renders the --memories-only short-circuit output.
// Text mode emits the truncation directive followed by the memories
// section. JSON mode emits a PrimeOutput envelope with only Memories and
// TruncationNotice populated; downstream parsers see the stable schema
// with empty arrays for the suppressed sections.
//
// STORY-ADAPRIME-001: mode/source are recorded on the JSON envelope so
// Scenario 5 ("--memories-only composes with both detection and the new
// flags") can pin precedence in the output even though the body is
// identical regardless of mode.
func emitMemoriesOnly(memories []core.MemoryRecord, mode prime.Mode, source prime.ModeSource) error {
	if primeJSON {
		out := PrimeOutput{
			Mode:             string(mode),
			ModeSource:       string(source),
			TruncationNotice: truncationDirective,
			Memories:         memoriesToEntries(memories),
			ActiveTasks:      []MoteEntry{},
			Decisions:        []MoteEntry{},
			Lessons:          []MoteEntry{},
			Explores:         []MoteEntry{},
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal memories-only: %w", err)
		}
		fmt.Println(string(data))
		return nil
	}
	fmt.Println(truncationDirective)
	fmt.Println()
	if len(memories) > 0 {
		printMemoriesSection(memories)
	}
	return nil
}

// emitMCPMode renders the brief MCP-mode prime payload — STORY-ADAPRIME-001
// Scenario 1. Text mode delegates to prime.RenderMCPModeText (truncation
// directive + memories + MCP notice line, ≤ MCPModeTokenBudget). JSON mode
// emits a PrimeOutput envelope with mode/mode_source set, memories
// populated, and the CLI-mode arrays empty.
func emitMCPMode(memories []core.MemoryRecord, source prime.ModeSource, overrideContent string) error {
	if primeJSON {
		out := PrimeOutput{
			Mode:             string(prime.ModeMCP),
			ModeSource:       string(source),
			TruncationNotice: truncationDirective,
			ProseSection:     overrideContent,
			Memories:         memoriesToEntries(memories),
			ActiveTasks:      []MoteEntry{},
			Decisions:        []MoteEntry{},
			Lessons:          []MoteEntry{},
			Explores:         []MoteEntry{},
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal mcp-mode: %w", err)
		}
		fmt.Println(string(data))
		return nil
	}
	_, _ = os.Stdout.Write(prime.RenderMCPModeText(memories, overrideContent))
	return nil
}

func filterByType(results []core.ScoredMote, moteType string) []core.ScoredMote {
	var filtered []core.ScoredMote
	for _, sm := range results {
		if sm.Mote.Type == moteType {
			filtered = append(filtered, sm)
		}
	}
	return filtered
}

func isGlobalMote(m *core.Mote) bool {
	return strings.HasPrefix(m.ID, "global-")
}

func motePrefix(m *core.Mote) string {
	if isGlobalMote(m) {
		return "[global] "
	}
	return ""
}

func moteToEntry(m *core.Mote, score float64) MoteEntry {
	return MoteEntry{
		ID:      m.ID,
		Title:   m.Title,
		Score:   score,
		Tags:    m.Tags,
		Snippet: format.Truncate(m.Body, 200),
		Action:  m.Action,
		Global:  isGlobalMote(m),
	}
}

func scoredMotesToEntries(motes []*core.Mote, scores map[string]float64) []MoteEntry {
	entries := make([]MoteEntry, 0, len(motes))
	for _, m := range motes {
		score := m.Weight
		if scores != nil {
			if s, ok := scores[m.ID]; ok {
				score = s
			}
		}
		entries = append(entries, moteToEntry(m, score))
	}
	return entries
}

func scoredMotesToEntriesFromScored(scored []core.ScoredMote) []MoteEntry {
	entries := make([]MoteEntry, 0, len(scored))
	for _, sm := range scored {
		entries = append(entries, moteToEntry(sm.Mote, sm.Score))
	}
	return entries
}

// printScoredMote prints a scored mote line, with body snippet in compact mode.
func printScoredMote(sm core.ScoredMote) {
	fmt.Printf("  %s[%.3f] %s — %s\n", motePrefix(sm.Mote), sm.Score, sm.Mote.ID, sm.Mote.Title)
	if sm.Mote.Action != "" {
		fmt.Printf("           -> %s\n", sm.Mote.Action)
	}
	if primeMode == "compact" && sm.Mote.Body != "" {
		snippet := format.Truncate(strings.ReplaceAll(sm.Mote.Body, "\n", " "), 200)
		fmt.Printf("           %s\n", snippet)
	}
}

// runPrimeResume outputs abbreviated prime: active tasks + motes accessed this session.
func runPrimeResume(root string, mm *core.MoteManager, motes []*core.Mote, args []string) error {
	// Read session access batch to find accessed mote IDs
	accessedIDs := readAccessBatchIDs(root)

	// Live tasks (active + in_progress)
	var activeTasks []*core.Mote
	for _, m := range motes {
		if m.Type == "task" && core.IsLive(m.Status) {
			activeTasks = append(activeTasks, m)
		}
	}
	sort.Slice(activeTasks, func(i, j int) bool {
		return activeTasks[i].Weight > activeTasks[j].Weight
	})

	if len(activeTasks) > 0 {
		fmt.Println("## Active work (resume)")
		fmt.Println()
		for _, task := range activeTasks {
			fmt.Printf("  [%.2f] %s — %s\n", task.Weight, task.ID, task.Title)
		}
		fmt.Println()
	}

	// Motes accessed this session
	if len(accessedIDs) > 0 {
		moteByID := make(map[string]*core.Mote, len(motes))
		for _, m := range motes {
			moteByID[m.ID] = m
		}

		fmt.Println("## Session context (accessed this session)")
		fmt.Println()
		for id := range accessedIDs {
			if m, ok := moteByID[id]; ok && core.IsLive(m.Status) {
				fmt.Printf("  %s (%s) — %s\n", m.ID, m.Type, m.Title)
			}
		}
		fmt.Println()
	}

	return nil
}

// readAccessBatchIDs returns the unique mote IDs recorded this session. The
// per-turn Stop hook flushes .access_batch.jsonl into the session ledger, so
// both are read (plus a ledger snapshot a session-end run is consuming).
func readAccessBatchIDs(root string) map[string]bool {
	var ids map[string]bool
	for _, name := range []string{
		".session_ledger.jsonl.consuming",
		".session_ledger.jsonl",
		".access_batch.jsonl",
	} {
		f, err := os.Open(filepath.Join(root, name))
		if err != nil {
			continue
		}
		if ids == nil {
			ids = make(map[string]bool)
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			var entry struct {
				MoteID string `json:"mote_id"`
			}
			if json.Unmarshal(scanner.Bytes(), &entry) == nil && entry.MoteID != "" {
				ids[entry.MoteID] = true
			}
		}
		_ = f.Close()
	}
	return ids
}

// queryStrataForChangedFiles queries strata corpora using keywords from changed file paths.
func queryStrataForChangedFiles(root string, changedFiles []string, cfg *core.Config) []strata.ChunkResult {
	// Filter to code files only
	var codeFiles []string
	for _, f := range changedFiles {
		if strata.IsCodeFile(f) {
			codeFiles = append(codeFiles, f)
		}
	}
	if len(codeFiles) == 0 {
		return nil
	}

	// Cap to avoid latency issues with large diffs
	if len(codeFiles) > 10 {
		codeFiles = codeFiles[:10]
	}

	// Extract path-component keywords (e.g. "internal/strata/manager.go" → "strata manager")
	keywordSet := make(map[string]bool)
	for _, f := range codeFiles {
		parts := strings.Split(f, string(filepath.Separator))
		for _, p := range parts {
			name := strings.TrimSuffix(p, filepath.Ext(p))
			if len(name) > 2 {
				keywordSet[strings.ToLower(name)] = true
			}
		}
	}

	var keywords []string
	for kw := range keywordSet {
		keywords = append(keywords, kw)
	}
	if len(keywords) == 0 {
		return nil
	}

	query := strings.Join(keywords, " ")
	sm := strata.NewStrataManager(root, cfg.Strata)
	results, err := sm.QueryAll(query, 3)
	if errors.Is(err, strata.ErrReingestRequired) {
		fmt.Fprintln(os.Stderr, "warning:", err)
	} else if err != nil {
		return nil
	}
	return results
}
