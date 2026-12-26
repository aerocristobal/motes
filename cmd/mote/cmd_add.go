// SPDX-License-Identifier: MIT
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"motes/internal/core"
	"motes/internal/security"
)

var addCmd = &cobra.Command{
	Use:   "add",
	Short: "Create a new mote",
	RunE:  runAdd,
}

var (
	addType   string
	addTitle  string
	addTags   []string
	addWeight float64
	addOrigin string
	addBody   string
	addParent string
	addAccept []string
	addSize   string
	addRefs   []string
	addStatus string
	addLocal  bool
	addForce  bool
	addQuiet  bool

	addExecutionAgentType       string
	addExecutionSuggestedModel  string
	addExecutionReasoningEffort string
	addExecutionMode            string
	addExecutionParallelGroup   string

	addDue   string
	addDefer string
)

func init() {
	addCmd.Flags().StringVar(&addType, "type", "", "Mote type (task|decision|lesson|context|question|constellation|anchor|explore)")
	addCmd.Flags().StringVar(&addTitle, "title", "", "Mote title")
	addCmd.Flags().StringSliceVar(&addTags, "tag", nil, "Tag (repeatable)")
	addCmd.Flags().Float64Var(&addWeight, "weight", 0.5, "Initial weight (0.0-1.0)")
	addCmd.Flags().StringVar(&addOrigin, "origin", "normal", "Origin (normal|failure|revert|hotfix|discovery)")
	addCmd.Flags().StringVar(&addBody, "body", "", "Mote body (use - for stdin)")
	addCmd.Flags().StringVar(&addParent, "parent", "", "Parent mote ID for hierarchy")
	addCmd.Flags().StringSliceVar(&addAccept, "accept", nil, "Acceptance criterion (repeatable)")
	addCmd.Flags().StringVar(&addSize, "size", "", "Effort size (xs|s|m|l|xl)")
	addCmd.Flags().StringSliceVar(&addRefs, "ref", nil, "External reference (format: provider:id[:url], repeatable)")
	addCmd.Flags().StringVar(&addStatus, "status", "", "Initial status (active|in_progress|completed|archived|deprecated)")
	addCmd.Flags().BoolVar(&addLocal, "local", false, "Force local storage for knowledge types (decision, lesson, explore, context, question)")
	addCmd.Flags().BoolVar(&addForce, "force", false, "Bypass security scan blocks (for false positives)")
	addCmd.Flags().BoolVar(&addQuiet, "quiet", false, "Suppress security scan warnings on stderr")

	addCmd.Flags().StringVar(&addExecutionAgentType, "execution-agent-type", "", "Orchestration hint: subagent type to dispatch with")
	addCmd.Flags().StringVar(&addExecutionSuggestedModel, "execution-suggested-model", "", "Orchestration hint: suggested model (e.g. haiku, sonnet, opus)")
	addCmd.Flags().StringVar(&addExecutionReasoningEffort, "execution-reasoning-effort", "", "Orchestration hint: reasoning effort (low|medium|high)")
	addCmd.Flags().StringVar(&addExecutionMode, "execution-mode", "", "Orchestration hint: dispatch mode (local|delegated|parallel)")
	addCmd.Flags().StringVar(&addExecutionParallelGroup, "execution-parallel-group", "", "Orchestration hint: parallel-group identifier")

	addCmd.Flags().StringVar(&addDue, "due", "", "Due date: +Nh|+Nd|+Nw|+Nm, tomorrow, next <weekday>, YYYY-MM-DD, or RFC3339. Past values allowed for back-dating.")
	addCmd.Flags().StringVar(&addDefer, "defer", "", "Defer-until: same formats as --due, but must be strictly in the future.")

	_ = addCmd.MarkFlagRequired("type")
	_ = addCmd.MarkFlagRequired("title")
	rootCmd.AddCommand(addCmd)
}

// parseExternalRef parses a "provider:id[:url]" string into an ExternalRef.
func parseExternalRef(s string) (core.ExternalRef, error) {
	parts := strings.SplitN(s, ":", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return core.ExternalRef{}, fmt.Errorf("expected format provider:id[:url]")
	}
	ref := core.ExternalRef{
		Provider: parts[0],
		ID:       parts[1],
	}
	if len(parts) == 3 {
		ref.URL = parts[2]
	}
	return ref, nil
}

func runAdd(cmd *cobra.Command, args []string) error {
	// Validate input parameters
	if err := security.ValidateEnum(addType, core.ValidTypes, "type"); err != nil {
		return fmt.Errorf("invalid type: %w", err)
	}

	if addTitle == "" {
		return fmt.Errorf("title cannot be empty")
	}
	if len(addTitle) > 200 {
		return fmt.Errorf("title too long (max 200 characters)")
	}

	for _, tag := range addTags {
		if err := security.ValidateTag(tag); err != nil {
			return fmt.Errorf("invalid tag %q: %w", tag, err)
		}
	}

	if err := security.ValidateWeight(addWeight); err != nil {
		return fmt.Errorf("invalid weight: %w", err)
	}

	if addParent != "" {
		if err := security.ValidateMoteID(addParent); err != nil {
			return fmt.Errorf("invalid parent ID: %w", err)
		}
	}

	if addSize != "" {
		if err := security.ValidateEnum(addSize, core.ValidSizes, "size"); err != nil {
			return fmt.Errorf("invalid size: %w", err)
		}
	}

	if addStatus != "" {
		if err := security.ValidateEnum(addStatus, core.ValidStatuses, "status"); err != nil {
			return fmt.Errorf("invalid status: %w", err)
		}
	}

	if err := security.ValidateEnum(addOrigin, core.ValidOrigins, "origin"); err != nil {
		return fmt.Errorf("invalid origin: %w", err)
	}

	// Validate execution metadata flags (STORY-EXEC-001).
	for _, ef := range []struct {
		name, value string
	}{
		{"execution_agent_type", addExecutionAgentType},
		{"execution_suggested_model", addExecutionSuggestedModel},
		{"execution_reasoning_effort", addExecutionReasoningEffort},
		{"execution_mode", addExecutionMode},
		{"execution_parallel_group", addExecutionParallelGroup},
	} {
		if ef.value == "" {
			continue
		}
		if err := security.ValidateExecutionField(ef.name, ef.value); err != nil {
			return err
		}
	}

	// Parse external refs
	var refs []core.ExternalRef
	for _, r := range addRefs {
		ref, err := parseExternalRef(r)
		if err != nil {
			return fmt.Errorf("invalid --ref %q: %w", r, err)
		}
		refs = append(refs, ref)
	}

	root, err := findMemoryRoot()
	if err != nil {
		cwd, _ := os.Getwd()
		root = filepath.Join(cwd, ".memory")
	}
	if err := initMemoryDir(root); err != nil {
		return fmt.Errorf("init memory dir: %w", err)
	}

	// Get body from --body flag, stdin, or editor
	var bodyBytes []byte
	stdinStat, _ := os.Stdin.Stat()
	stdinIsPipe := stdinStat != nil && (stdinStat.Mode()&os.ModeCharDevice) == 0
	if addBody == "-" || (addBody == "" && stdinIsPipe) {
		// Read from stdin
		bodyBytes, err = io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
	} else if addBody != "" {
		bodyBytes = []byte(addBody)
	} else {
		// Open editor for body
		tmp, err := os.CreateTemp("", "mote-*.md")
		if err != nil {
			return fmt.Errorf("create temp file: %w", err)
		}
		tmpPath := tmp.Name()
		tmp.Close()
		defer os.Remove(tmpPath)

		if err := openEditor(tmpPath); err != nil {
			return fmt.Errorf("editor: %w", err)
		}

		bodyBytes, err = os.ReadFile(tmpPath)
		if err != nil {
			return fmt.Errorf("read body: %w", err)
		}
	}

	// Validate body size
	if err := security.ValidateBodySize(string(bodyBytes)); err != nil {
		return fmt.Errorf("invalid body: %w", err)
	}

	mm := core.NewMoteManager(root)

	// Parse --due / --defer against the manager's clock so production and
	// test code agree on "now". An empty flag value means "not set".
	var duePtr, deferPtr *time.Time
	if addDue != "" {
		t, perr := core.ParseTimeSpec(addDue, mm.Now())
		if perr != nil {
			return perr // already prefixed with "invalid time"
		}
		duePtr = &t
	}
	if addDefer != "" {
		t, perr := core.ParseTimeSpec(addDefer, mm.Now())
		if perr != nil {
			return perr
		}
		if !t.After(mm.Now()) {
			return fmt.Errorf("defer must be in the future")
		}
		deferPtr = &t
	}

	m, err := mm.Create(addType, addTitle, core.CreateOpts{
		Tags:       addTags,
		Weight:     addWeight,
		Origin:     addOrigin,
		Body:       string(bodyBytes),
		Parent:     addParent,
		Acceptance: addAccept,
		Size:       addSize,
		Local:      addLocal,
		Force:      addForce,
		Quiet:      addQuiet,
		DueAt:      duePtr,
		DeferUntil: deferPtr,
	})
	if err != nil {
		return fmt.Errorf("create mote: %w", err)
	}

	// Apply post-create overrides under the per-mote lock.
	post := core.UpdateOpts{Force: addForce, Quiet: addQuiet}
	touched := false
	if addStatus != "" {
		post.Status = &addStatus
		touched = true
	}
	if len(refs) > 0 {
		post.ExternalRefs = refs
		touched = true
	}
	if addExecutionAgentType != "" {
		post.ExecutionAgentType = &addExecutionAgentType
		touched = true
	}
	if addExecutionSuggestedModel != "" {
		post.ExecutionSuggestedModel = &addExecutionSuggestedModel
		touched = true
	}
	if addExecutionReasoningEffort != "" {
		post.ExecutionReasoningEffort = &addExecutionReasoningEffort
		touched = true
	}
	if addExecutionMode != "" {
		post.ExecutionMode = &addExecutionMode
		touched = true
	}
	if addExecutionParallelGroup != "" {
		post.ExecutionParallelGroup = &addExecutionParallelGroup
		touched = true
	}
	if touched {
		if err := applyPostCreate(mm, m.ID, post); err != nil {
			return err
		}
		if updated, rerr := mm.Read(m.ID); rerr == nil {
			m = updated
		}
	}

	// Auto-link and update BM25 index (include global motes)
	allMotes, _ := readAllWithGlobal(mm)
	if allMotes != nil {
		cfg, cfgErr := core.LoadConfig(root)
		if cfgErr != nil {
			// The mote is already saved; a bad config only costs auto-linking.
			fmt.Fprintf(os.Stderr, "warning: skipping auto-link: %v\n", cfgErr)
		} else if cfg.Linking.MaxAutoLinks > 0 {
			if err := appendAutoLinks(mm, m, allMotes, cfg); err != nil {
				fmt.Fprintf(os.Stderr, "warning: auto-link %s: %v\n", m.ID, err)
			}
		}
		_ = rebuildMoteBM25(root, allMotes)
	}

	// Warn if parent already has many live children
	if addParent != "" {
		if children, err := mm.Children(addParent); err == nil {
			activeCount := 0
			for _, c := range children {
				if core.IsLive(c.Status) {
					activeCount++
				}
			}
			if activeCount >= 5 {
				fmt.Fprintf(os.Stderr, "Note: parent %s has %d active children. Consider coarser tasks.\n", addParent, activeCount)
			}
		}
	}

	fmt.Println("Created mote", m.ID)

	// R3: hint for substantial tasks without a body
	if (addSize == "m" || addSize == "l" || addSize == "xl") && addBody == "" {
		fmt.Fprintf(os.Stderr, "tip: size=%s tasks benefit from --body describing the intent\n", addSize)
	}

	return nil
}

// applyPostCreate applies the --status/--ref/--execution-* overrides to a
// just-created mote. The update is all-or-nothing, so on failure none of them
// were applied; the error says so (the mote itself exists).
func applyPostCreate(mm *core.MoteManager, id string, opts core.UpdateOpts) error {
	if err := mm.Update(id, opts); err != nil {
		return fmt.Errorf("created %s but could not apply --status/--ref/--execution-* fields (none were applied): %w", id, err)
	}
	return nil
}
