// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"motes/internal/core"
	"motes/internal/format"
	"motes/internal/jsonenv"
	"motes/internal/strata"
)

var contextCmd = &cobra.Command{
	Use:   "context <topic...>",
	Short: "Load context for a topic via scoring and graph traversal",
	Args:  cobra.ArbitraryArgs,
	RunE:  runContext,
}

var contextPlanning bool
var contextJSON bool

// ContextOutput is the JSON output structure for mote context --json.
type ContextOutput struct {
	Topic   string      `json:"topic"`
	Results []MoteEntry `json:"results"`
}

func init() {
	contextCmd.Flags().BoolVar(&contextPlanning, "planning", false, "Show dependency chain for a mote ID")
	contextCmd.Flags().BoolVar(&contextJSON, "json", false, "Output in JSON format")
	rootCmd.AddCommand(contextCmd)
}

func runContext(cmd *cobra.Command, args []string) error {
	mode, err := outputMode(contextJSON)
	if err != nil {
		return err
	}

	root := mustFindRoot()

	if len(args) == 0 {
		session := core.ReadSessionState(root)
		if session != nil && len(session.Topics) > 0 {
			args = session.Topics
		}
		if len(args) == 0 {
			return fmt.Errorf("no topic given and no session topics set (use 'mote prime <topic>' first)")
		}
	}

	topic := strings.Join(args, " ")
	cfg, lerr := core.LoadConfig(root)
	if lerr != nil {
		return lerr
	}

	if contextPlanning {
		return runPlanningContext(root, args[0])
	}

	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)

	motes, err := readAllWithGlobal(mm)
	if err != nil {
		return fmt.Errorf("read motes: %w", err)
	}

	// Build unified cross-scope edge index
	idx := im.BuildInMemory(motes)

	// Discovered children: when context is invoked with exactly one arg that is
	// a known mote ID, surface motes that were `discovered_from` it. Emitted
	// before seed selection so the section appears even when the ID itself
	// doesn't match any seed keywords.
	discoveredEmitted := false
	if len(args) == 1 {
		discoveredEmitted = printDiscoveredSection(mm, idx, args[0])
	}

	// Seed selection
	ss := core.NewSeedSelector(motes, idx.TagStats, cfg.Priming.Signals, loadTextSearcher(root))
	ss.SetConceptIndex(core.BuildConceptIndex(idx))
	seeds := ss.SelectSeeds(topic, nil)
	if len(seeds) == 0 {
		if !discoveredEmitted {
			fmt.Println("No matching motes found.")
		}
		return nil
	}

	// Matched tags for scoring context
	matchedTags := matchedTagsFor(topic, idx)

	// Score and traverse
	scorer := core.NewScoreEngine(cfg.Scoring, idx.ConceptStats)
	traverser := core.NewGraphTraverser(idx, scorer, cfg.Scoring)
	results := traverser.Traverse(seeds, matchedTags, func(id string) (*core.Mote, error) {
		return mm.Read(id)
	})

	if len(results) == 0 {
		fmt.Println("No matching motes found.")
		return nil
	}

	// Deprioritize completed tasks and deprecated motes — decisions/lessons age better
	for i := range results {
		m := results[i].Mote
		if m.Type == "task" && m.Status == "completed" {
			results[i].Score *= 0.5
		}
		if m.Status == "deprecated" {
			results[i].Score *= 0.1
		}
	}
	// Re-sort after score adjustment
	sort.Slice(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})

	// JSON output mode
	if mode == ModeJSON {
		out := ContextOutput{
			Topic:   topic,
			Results: scoredMotesToEntriesFromScored(results),
		}
		var data []byte
		if jsonenv.Mode() == jsonenv.ModeEnvelope {
			data, err = json.MarshalIndent(jsonenv.Wrap(out), "", "  ")
		} else {
			jsonenv.EmitDeprecationNotice(os.Stderr)
			data, err = json.MarshalIndent(out, "", "  ")
		}
		if err != nil {
			return fmt.Errorf("marshal json: %w", err)
		}
		fmt.Println(string(data))
		// Batch access updates
		for _, sm := range results {
			_ = mm.AppendAccessBatch(sm.Mote.ID)
		}
		return nil
	}

	// Plain mode — STORY-PLAIN-001. One result per line `<id> <type> <score> <title>`.
	// Contradictions become `contradiction: <id1> <id2>` rows so they remain in the
	// stream for greppers but stop dominating the visual flow.
	if mode == ModePlain {
		for _, sm := range results {
			fmt.Printf("%s %s %.3f %s\n", sm.Mote.ID, sm.Mote.Type, sm.Score, sm.Mote.Title)
		}
		emitContextContradictionsPlain(results, idx)
		for _, sm := range results {
			_ = mm.AppendAccessBatch(sm.Mote.ID)
		}
		return nil
	}

	// Print results
	fmt.Printf("%-8s  %-24s  %-14s  %s\n", "SCORE", "ID", "TYPE", "TITLE")
	fmt.Println(strings.Repeat("-", 76))
	for _, sm := range results {
		fmt.Printf("%-8.3f  %-24s  %-14s  %s\n",
			sm.Score,
			sm.Mote.ID,
			sm.Mote.Type,
			format.Truncate(sm.Mote.Title, 40))
		if sm.Mote.Action != "" {
			fmt.Printf("          -> %s\n", sm.Mote.Action)
		}
	}

	// Contradiction detection
	printContradictions(results, idx)

	// Strata augmentation: if anchor motes scored, query their corpora
	if cfg.Strata.ContextAugment.Enabled {
		augmentFromStrata(root, cfg, topic, results)
	}

	// Proactive strata suggestions
	printProactiveStrata(motes, topic)

	// Batch access updates
	for _, sm := range results {
		_ = mm.AppendAccessBatch(sm.Mote.ID)
	}

	return nil
}

// emitContextContradictionsPlain flattens the contradiction warnings into
// `contradiction: <id1> <id2>` lines. Skipped in plain mode if there are none,
// so the stream stays empty-output-on-empty-state for downstream loops.
func emitContextContradictionsPlain(results []core.ScoredMote, idx *core.EdgeIndex) {
	resultSet := make(map[string]*core.Mote)
	for _, sm := range results {
		resultSet[sm.Mote.ID] = sm.Mote
	}
	type pair struct{ a, b string }
	seen := make(map[pair]bool)
	for _, sm := range results {
		if sm.Mote.Status == "deprecated" {
			continue
		}
		for _, cID := range sm.Mote.Contradicts {
			other, ok := resultSet[cID]
			if !ok || other.Status == "deprecated" {
				continue
			}
			p := pair{sm.Mote.ID, cID}
			pr := pair{cID, sm.Mote.ID}
			if !seen[p] && !seen[pr] {
				seen[p] = true
				fmt.Printf("contradiction: %s %s\n", sm.Mote.ID, cID)
			}
		}
	}
	_ = idx // unused — kept for future cross-result contradictions via the index
}

func augmentFromStrata(root string, cfg *core.Config, topic string, results []core.ScoredMote) {
	sm := strata.NewStrataManager(root, cfg.Strata)
	augCfg := cfg.Strata.ContextAugment

	var corporaQueried int
	for _, r := range results {
		if corporaQueried >= augCfg.MaxAugmentCorpora {
			break
		}
		corpus := r.Mote.StrataCorpus
		if corpus == "" {
			continue
		}

		topK := augCfg.ChunksPerCorpus
		if topK <= 0 {
			topK = 3
		}
		chunks, err := sm.Query(topic, corpus, topK)
		if errors.Is(err, strata.ErrReingestRequired) {
			fmt.Fprintln(os.Stderr, "warning:", err)
		}
		if err != nil || len(chunks) == 0 {
			continue
		}

		// Filter by min relevance
		minScore := cfg.Strata.Retrieval.MinRelevanceScore
		var relevant []strata.ChunkResult
		for _, c := range chunks {
			if c.Score >= minScore {
				relevant = append(relevant, c)
			}
		}
		if len(relevant) == 0 {
			continue
		}

		fmt.Printf("\n--- Reference (from %s) ---\n", corpus)
		for _, c := range relevant {
			heading := c.Chunk.Heading
			if heading == "" {
				heading = c.Chunk.SourcePath
			}
			text := strings.ReplaceAll(c.Chunk.Text, "\n", " ")
			fmt.Printf("  [%.2f] %s\n", c.Score, heading)
			fmt.Printf("         %s\n", format.Truncate(text, 120))
		}
		corporaQueried++

		// Update anchor query count
		updateAnchorQueryCount(root, corpus)
	}
}

func runPlanningContext(root, moteID string) error {
	mm := core.NewMoteManager(root)

	target, err := mm.Read(moteID)
	if err != nil {
		return fmt.Errorf("read mote %s: %w", moteID, err)
	}

	useColor := useColorOutput()

	// Show hierarchy context
	if target.Parent != "" {
		if parent, err := mm.Read(target.Parent); err == nil {
			parentLine := fmt.Sprintf("Parent: %s %q [%s]", parent.ID, parent.Title, parent.Status)
			if format.IsClosed(parent.Status) {
				parentLine = format.Muted(parentLine, useColor)
			}
			fmt.Println(parentLine)
			if siblings, err := mm.Children(target.Parent); err == nil {
				for _, s := range siblings {
					if s.ID == moteID {
						continue
					}
					sibLine := fmt.Sprintf("  Sibling: %s %q [%s]", s.ID, s.Title, s.Status)
					if format.IsClosed(s.Status) {
						sibLine = format.Muted(sibLine, useColor)
					}
					fmt.Println(sibLine)
				}
			}
			fmt.Println()
		}
	}

	// BFS backward through depends_on to find all prerequisites
	// BFS forward through blocks to find all dependents
	visited := map[string]*core.Mote{moteID: target}
	levels := map[string]int{moteID: 0}

	// Walk backwards (depends_on chain)
	queue := []string{moteID}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		m := visited[current]
		for _, depID := range m.DependsOn {
			if _, ok := visited[depID]; ok {
				continue
			}
			dep, err := mm.Read(depID)
			if err != nil {
				continue
			}
			visited[depID] = dep
			levels[depID] = levels[current] - 1
			queue = append(queue, depID)
		}
	}

	// Walk forwards (blocks chain)
	queue = []string{moteID}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		m := visited[current]
		for _, blockID := range m.Blocks {
			if _, ok := visited[blockID]; ok {
				continue
			}
			dep, err := mm.Read(blockID)
			if err != nil {
				continue
			}
			visited[blockID] = dep
			levels[blockID] = levels[current] + 1
			queue = append(queue, blockID)
		}
	}

	// Normalize levels so minimum is 0
	minLevel := 0
	for _, l := range levels {
		if l < minLevel {
			minLevel = l
		}
	}
	for id := range levels {
		levels[id] -= minLevel
	}

	// Group by level
	maxLevel := 0
	for _, l := range levels {
		if l > maxLevel {
			maxLevel = l
		}
	}

	fmt.Printf("Execution chain for %s %q:\n\n", target.ID, target.Title)
	totalMotes := 0
	maxParallel := 0
	for level := 0; level <= maxLevel; level++ {
		var atLevel []*core.Mote
		for id, l := range levels {
			if l == level {
				atLevel = append(atLevel, visited[id])
			}
		}
		if len(atLevel) > maxParallel {
			maxParallel = len(atLevel)
		}
		for i, m := range atLevel {
			marker := ""
			if m.ID == moteID {
				marker = " <- target"
			} else if len(atLevel) > 1 && i > 0 {
				marker = " <- parallel"
			}
			line := fmt.Sprintf("  Level %d: %s %q [%s]%s",
				level, m.ID, format.Truncate(m.Title, 40), m.Status, marker)
			if format.IsClosed(m.Status) {
				line = format.Muted(line, useColor)
			}
			fmt.Println(line)
		}
		totalMotes += len(atLevel)
	}
	fmt.Printf("\n  Chain: %d motes", totalMotes)
	if maxParallel > 1 {
		fmt.Printf(", max %d parallel at a level", maxParallel)
	}
	fmt.Println()

	return nil
}

// printDiscoveredSection prints the motes that were discovered while working
// on parentID. Returns true when at least one row was printed. Silent (and
// returns false) when the parent has no incoming discovered_ref edges.
func printDiscoveredSection(mm *core.MoteManager, idx *core.EdgeIndex, parentID string) bool {
	if idx == nil {
		return false
	}
	edges := idx.Neighbors(parentID, map[string]bool{"discovered_ref": true})
	if len(edges) == 0 {
		return false
	}
	fmt.Printf("Discovered while working on %s:\n", parentID)
	for _, e := range edges {
		title := ""
		if child, err := mm.Read(e.Target); err == nil {
			title = child.Title
		}
		if title != "" {
			fmt.Printf("  %s  %s\n", e.Target, title)
		} else {
			fmt.Printf("  %s\n", e.Target)
		}
	}
	return true
}

func printContradictions(results []core.ScoredMote, idx *core.EdgeIndex) {
	resultSet := make(map[string]*core.Mote)
	for _, sm := range results {
		resultSet[sm.Mote.ID] = sm.Mote
	}

	type pair struct{ a, b string }
	seen := make(map[pair]bool)
	var contradictions []pair

	for _, sm := range results {
		if sm.Mote.Status == "deprecated" {
			continue
		}
		for _, cID := range sm.Mote.Contradicts {
			other, ok := resultSet[cID]
			if !ok || other.Status == "deprecated" {
				continue
			}
			p := pair{sm.Mote.ID, cID}
			pr := pair{cID, sm.Mote.ID}
			if !seen[p] && !seen[pr] {
				seen[p] = true
				contradictions = append(contradictions, p)
			}
		}
	}

	if len(contradictions) > 0 {
		fmt.Printf("\nWarning: Contradictions\n")
		for _, c := range contradictions {
			aTitle := resultSet[c.a].Title
			bTitle := resultSet[c.b].Title
			fmt.Printf("  %s (%s) <-> %s (%s)\n", c.a, aTitle, c.b, bTitle)
		}
		fmt.Println("  Consider resolving: deprecate one, or create a superseding mote")
	}
}

// matchedTagsFor returns the topic keywords that are real tags of some mote.
// Only these feed the tag-rarity bonus in Traverse; ordinary words earn nothing.
func matchedTagsFor(topic string, idx *core.EdgeIndex) []string {
	return core.KnownTagKeywords(core.ExtractKeywords(topic), idx.TagStats)
}
