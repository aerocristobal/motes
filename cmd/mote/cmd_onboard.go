// SPDX-License-Identifier: MIT
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"motes/internal/core"
	"motes/internal/githooks"
	"motes/skills"
)

type onboardSource string

const (
	sourceMarkdown onboardSource = "markdown"
	sourceBeads    onboardSource = "beads"
	sourceGithub   onboardSource = "github"
	sourceFresh    onboardSource = "fresh"
)

type sourceDetection struct {
	beadsIssues     []beadsIssue
	openBeads       int
	closedBeads     int
	memoryMDPath    string
	memoryDirExists bool
	ghAvailable     bool
	claudeHasMotes  bool
	settingsHasBd   bool
}

type menuOption struct {
	source      onboardSource
	label       string
	description string
}

var onboardCmd = &cobra.Command{
	Use:   "onboard",
	Short: "Detect and migrate existing systems (beads, MEMORY.md) into motes",
	Long: `Onboards the current project (or global layer with --global) by:
  1. Detecting existing sources (.beads/, MEMORY.md, .memory/, gh CLI)
  2. Prompting which source to migrate from (or use --from to skip)
  3. Initializing .memory/ if absent
  4. Migrating the selected source into motes
  5. Rebuilding the index
  6. Updating CLAUDE.md with motes instructions`,
	RunE: runOnboard,
}

var (
	onboardGlobal        bool
	onboardDryRun        bool
	onboardIncludeClosed bool
	onboardCleanup       bool
	onboardFrom          string
	onboardRepo          string
	onboardPhaseParents  bool
	onboardCodex         bool
	onboardGemini        bool
)

func init() {
	onboardCmd.Flags().BoolVar(&onboardGlobal, "global", false, "Onboard the global layer (~/.motes/)")
	onboardCmd.Flags().BoolVar(&onboardDryRun, "dry-run", false, "Show what would happen without writing")
	onboardCmd.Flags().BoolVar(&onboardIncludeClosed, "include-closed", false, "Also import closed beads/github issues (default: open only)")
	onboardCmd.Flags().BoolVar(&onboardCleanup, "cleanup", false, "Remove .beads/ after successful import")
	onboardCmd.Flags().StringVar(&onboardFrom, "from", "", "Migration source: markdown, beads, github, fresh (skips interactive prompt)")
	onboardCmd.Flags().StringVar(&onboardRepo, "repo", "", "GitHub repo (owner/repo) for --from=github")
	onboardCmd.Flags().BoolVar(&onboardPhaseParents, "phase-parents", false, "Create parent task motes per phase label (github import)")
	onboardCmd.Flags().BoolVar(&onboardCodex, "codex", false, "Install OpenAI Codex hooks at ~/.codex/ and skills at ~/.agents/skills/ (auto-enabled if ~/.codex/ exists)")
	onboardCmd.Flags().BoolVar(&onboardGemini, "gemini", false, "Install Gemini CLI hooks at ~/.gemini/settings.json and skills at ~/.agents/skills/ (auto-enabled if ~/.gemini/ exists)")
	rootCmd.AddCommand(onboardCmd)
}

// codexEnabled returns true when the user explicitly opted in via --codex,
// or when ~/.codex/ already exists (auto-detect).
func codexEnabled(homeDir string) bool {
	if onboardCodex {
		return true
	}
	if _, err := os.Stat(filepath.Join(homeDir, ".codex")); err == nil {
		return true
	}
	return false
}

// geminiEnabled returns true when the user explicitly opted in via --gemini,
// or when ~/.gemini/ already exists (auto-detect).
func geminiEnabled(homeDir string) bool {
	if onboardGemini {
		return true
	}
	if _, err := os.Stat(filepath.Join(homeDir, ".gemini")); err == nil {
		return true
	}
	return false
}

// agentsSkillsEnabled is true when either Codex or Gemini CLI is enabled.
// Both honor ~/.agents/skills/ at higher precedence than their own tool-
// specific paths (~/.codex/skills/ doesn't exist; ~/.gemini/skills/ is
// dominated by ~/.agents/skills/), so the install logic is shared.
func agentsSkillsEnabled(homeDir string) bool {
	return codexEnabled(homeDir) || geminiEnabled(homeDir)
}

// claudePluginInstalled reports whether a marketplace-installed motes plugin
// is present under ~/.claude/plugins/. Detection walks the plugins tree
// (depth-capped) looking for any `.claude-plugin/plugin.json` whose top-level
// `name` field equals "mote". STORY-PLUGINS-001 Q1: walking the directory tree
// is more robust against marketplace path churn than a sentinel file.
//
// Returns false (no error, no stderr) when the plugins dir is missing or any
// manifest along the way is malformed — onboard's gating must never fail
// because a third-party plugin has a typo in its JSON.
func claudePluginInstalled(homeDir string) bool {
	return pluginInstalledIn(filepath.Join(homeDir, ".claude", "plugins"), ".claude-plugin")
}

// codexPluginInstalled mirrors claudePluginInstalled under ~/.codex/plugins/.
// Codex's marketplace and exact directory layout are still in flux; the
// detector matches whatever path the marketplace ends up using as long as a
// `.codex-plugin/plugin.json` with name == "mote" lives somewhere under
// ~/.codex/plugins/.
func codexPluginInstalled(homeDir string) bool {
	return pluginInstalledIn(filepath.Join(homeDir, ".codex", "plugins"), ".codex-plugin")
}

// pluginInstalledIn walks pluginsDir (depth-capped) looking for any
// <manifestDir>/plugin.json whose top-level `name` is "mote". Returns false
// when pluginsDir is missing, when no matching manifest is found, or when
// every candidate manifest fails to parse.
func pluginInstalledIn(pluginsDir, manifestDir string) bool {
	if _, err := os.Stat(pluginsDir); err != nil {
		return false
	}
	rootDepth := strings.Count(filepath.Clean(pluginsDir), string(filepath.Separator))
	found := false
	_ = filepath.WalkDir(pluginsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return nil
		}
		if d.IsDir() {
			// Depth cap: marketplace layouts (~/.claude/plugins/marketplaces/
			// <name>/plugins/<plugin>/.claude-plugin/) and direct layouts
			// (~/.claude/plugins/<plugin>/.claude-plugin/) both fit within 5
			// levels under pluginsDir.
			depth := strings.Count(filepath.Clean(p), string(filepath.Separator)) - rootDepth
			if depth > 5 {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "plugin.json" || filepath.Base(filepath.Dir(p)) != manifestDir {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		var m struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(data, &m) == nil && m.Name == "mote" {
			found = true
		}
		return nil
	})
	return found
}

// ensureMoteSkillsGated installs mote skill files at the active skills
// locations not already supplied by a marketplace-installed plugin.
//
// Always writes to ~/.claude/skills/ unless `claudePlugin` is true. Writes
// to ~/.agents/skills/ when Codex or Gemini CLI is enabled, suppressing it
// only when Codex is the sole consumer AND the Codex plugin supplies it
// (Gemini has no plugin path in STORY-PLUGINS-001 — see Q7 non-goal).
func ensureMoteSkillsGated(homeDir string, claudePlugin, codexPlugin bool, dryRun bool) error {
	var targets []string
	if !claudePlugin {
		targets = append(targets, filepath.Join(homeDir, ".claude", "skills"))
	}
	agentsNeeded := codexEnabled(homeDir) && !codexPlugin

	if geminiEnabled(homeDir) {
		agentsNeeded = true
	}
	if agentsNeeded {
		targets = append(targets, filepath.Join(homeDir, ".agents", "skills"))
	}
	for _, dir := range targets {
		if err := installSkillsAt(dir, dryRun); err != nil {
			return err
		}
	}
	return nil
}

// printOnboardSummary emits one line per active agent host indicating whether
// the install path was plugin-mediated (marketplace plugin detected) or
// dotfile-mediated. Always emits for Claude Code; emits for Codex/Gemini only
// when the host is enabled. STORY-PLUGINS-001 Scenarios 2, 3, 7.
func printOnboardSummary(homeDir string, claudePlugin, codexPlugin bool) {
	fmt.Println()
	fmt.Println("Agent integration summary:")
	if claudePlugin {
		fmt.Println("  Claude Code: integrated via plugin (skipped dotfile install)")
	} else {
		fmt.Println("  Claude Code: dotfile install")
	}
	if codexEnabled(homeDir) {
		if codexPlugin {
			fmt.Println("  Codex: integrated via plugin (skipped dotfile install)")
		} else {
			fmt.Println("  Codex: dotfile install")
		}
	}
	if geminiEnabled(homeDir) {
		fmt.Println("  Gemini CLI: dotfile install")
	}
}

func runOnboard(cmd *cobra.Command, args []string) error {
	if onboardGlobal {
		return runOnboardGlobal()
	}
	return runOnboardProject()
}

// detectSources scans the environment for migration sources.
func detectSources(cwd string) sourceDetection {
	var d sourceDetection

	beadsPath := filepath.Join(cwd, ".beads", "issues.jsonl")
	d.beadsIssues, _ = parseBeadsFile(beadsPath)
	d.openBeads, d.closedBeads = countBeadsByStatus(d.beadsIssues)

	d.memoryMDPath = findMemoryMD(cwd)
	d.memoryDirExists = dirExists(filepath.Join(cwd, ".memory"))

	claudeMDPath := filepath.Join(cwd, "CLAUDE.md")
	d.claudeHasMotes = fileContains(claudeMDPath, "## Motes")

	_, err := exec.LookPath("gh")
	d.ghAvailable = err == nil

	home, _ := os.UserHomeDir()
	claudeDir := filepath.Join(home, ".claude")
	d.settingsHasBd = settingsHasBdRefs(filepath.Join(claudeDir, "settings.json"))

	return d
}

// printSourceSummary prints what was detected.
func printSourceSummary(d sourceDetection) {
	fmt.Println()
	if len(d.beadsIssues) > 0 {
		fmt.Printf("  .beads/       %d open, %d closed\n", d.openBeads, d.closedBeads)
	} else {
		fmt.Println("  .beads/       not found")
	}
	if d.memoryMDPath != "" {
		fmt.Printf("  %-14s found\n", filepath.Base(d.memoryMDPath))
	} else {
		fmt.Println("  MEMORY.md     not found")
	}
	if d.ghAvailable {
		fmt.Println("  gh CLI        available")
	} else {
		fmt.Println("  gh CLI        not found")
	}
	if d.memoryDirExists {
		fmt.Println("  .memory/      exists")
	} else {
		fmt.Println("  .memory/      will create")
	}
	if d.claudeHasMotes {
		fmt.Println("  CLAUDE.md     has ## Motes")
	} else {
		fmt.Println("  CLAUDE.md     needs ## Motes")
	}
	if d.settingsHasBd {
		fmt.Println("  settings.json has bd references")
	}
	fmt.Println()
}

// buildMenu builds numbered options from detected sources.
func buildMenu(d sourceDetection) []menuOption {
	var opts []menuOption

	if d.memoryMDPath != "" {
		opts = append(opts, menuOption{
			source:      sourceMarkdown,
			label:       "Markdown files (MEMORY.md)",
			description: "Splits sections into typed motes, archives the original.",
		})
	}

	if len(d.beadsIssues) > 0 {
		desc := fmt.Sprintf("Imports %d open issues as motes", d.openBeads)
		if d.closedBeads > 0 {
			desc += fmt.Sprintf(" (use --include-closed for all %d).", d.openBeads+d.closedBeads)
		} else {
			desc += "."
		}
		opts = append(opts, menuOption{
			source:      sourceBeads,
			label:       "Beads issues",
			description: desc,
		})
	}

	if d.ghAvailable {
		opts = append(opts, menuOption{
			source:      sourceGithub,
			label:       "GitHub Issues",
			description: "Fetches issues from a GitHub repo via the gh CLI.",
		})
	}

	// Fresh start is always last
	opts = append(opts, menuOption{
		source:      sourceFresh,
		label:       "Fresh start",
		description: "No migration — just initialize and configure.",
	})

	return opts
}

// promptSelection prints the menu and reads a choice from r.
func promptSelection(r io.Reader, opts []menuOption) (menuOption, error) {
	fmt.Println("Select a migration source:")
	fmt.Println()
	for i, opt := range opts {
		fmt.Printf("  %d) %s\n", i+1, opt.label)
		fmt.Printf("     %s\n", opt.description)
		fmt.Println()
	}
	fmt.Printf("Enter choice [1-%d]: ", len(opts))

	scanner := bufio.NewScanner(r)
	if !scanner.Scan() {
		return menuOption{}, fmt.Errorf("no input received")
	}
	input := strings.TrimSpace(scanner.Text())
	n, err := strconv.Atoi(input)
	if err != nil {
		return menuOption{}, fmt.Errorf("invalid choice: %q (not a number)", input)
	}
	if n < 1 || n > len(opts) {
		return menuOption{}, fmt.Errorf("invalid choice: %d (must be 1-%d)", n, len(opts))
	}
	return opts[n-1], nil
}

// promptRepo reads an owner/repo string from r.
func promptRepo(r io.Reader) (string, error) {
	fmt.Print("Enter GitHub repo (owner/repo): ")
	scanner := bufio.NewScanner(r)
	if !scanner.Scan() {
		return "", fmt.Errorf("no input received")
	}
	repo := strings.TrimSpace(scanner.Text())
	if !strings.Contains(repo, "/") || strings.Count(repo, "/") != 1 {
		return "", fmt.Errorf("invalid repo format: %q (expected owner/repo)", repo)
	}
	parts := strings.Split(repo, "/")
	if parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("invalid repo format: %q (expected owner/repo)", repo)
	}
	return repo, nil
}

// runCommonSetup performs post-migration setup: index rebuild, CLAUDE.md, hooks, skills.
func runCommonSetup(cwd, root string, mm *core.MoteManager, im *core.IndexManager, dryRun bool) error {
	home, _ := os.UserHomeDir()
	claudeDir := filepath.Join(home, ".claude")
	claudePlugin := claudePluginInstalled(home)
	codexPlugin := codexPluginInstalled(home)

	if dryRun {
		settingsHasBd := settingsHasBdRefs(filepath.Join(claudeDir, "settings.json"))
		if settingsHasBd {
			migrateClaudeSettings(claudeDir, true)
		}
		if !claudePlugin {
			_ = ensureClaudeHooks(claudeDir, true)
		}
		ensurePreToolUseHooks(claudeDir, true)
		if codexEnabled(home) && !codexPlugin {
			ensureCodexHooks(filepath.Join(home, ".codex"), true)
		}
		if geminiEnabled(home) {
			ensureGeminiSettings(filepath.Join(home, ".gemini"), true)
		}
		_ = ensureMoteSkillsGated(home, claudePlugin, codexPlugin, true)
		ensureClaudeGlobalShim(home, true)
		if codexEnabled(home) {
			ensureCodexGlobalShim(home, true)
		}
		if geminiEnabled(home) {
			ensureGeminiGlobalShim(home, true)
		}
		ensureProjectGithooks(cwd, true)
		printOnboardSummary(home, claudePlugin, codexPlugin)
		return nil
	}

	// Rebuild index
	if _, err := mm.RebuildIndexLocked(im); err != nil {
		fmt.Fprintf(os.Stderr, "warning: rebuild index: %v\n", err)
	}

	// Update CLAUDE.md
	modified, err := ensureClaudeMD(cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: CLAUDE.md: %v\n", err)
	} else if modified {
		fmt.Println("Updated CLAUDE.md with ## Motes section")
	}

	// Migrate settings.json hooks
	migrated, err := migrateClaudeSettings(claudeDir, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: settings migration: %v\n", err)
	} else if migrated > 0 {
		fmt.Printf("Migrated %d hook(s) in ~/.claude/settings.json\n", migrated)
	}

	// Install Claude hooks unless the marketplace plugin already supplies them
	// (STORY-PLUGINS-001 Scenario 2). PreToolUse safety hooks stay below — they
	// are not part of the plugin bundle.
	if !claudePlugin {
		if err := ensureClaudeHooks(claudeDir, false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: hooks installation: %v\n", err)
		}
	}

	// Install PreToolUse safety hooks (block-interactive-cmds, block-gh-watch,
	// block-mote-rm). See claudehooks/ and docs/beads-recommendations.md §1.
	if err := ensurePreToolUseHooks(claudeDir, false); err != nil {
		fmt.Fprintf(os.Stderr, "warning: pretooluse hooks installation: %v\n", err)
	}

	// Install Codex hooks when --codex set or ~/.codex/ exists, unless the
	// Codex plugin already supplies them (STORY-PLUGINS-001 Scenario 3).
	if codexEnabled(home) && !codexPlugin {
		if err := ensureCodexHooks(filepath.Join(home, ".codex"), false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: codex hooks installation: %v\n", err)
		}
	}

	// Install Gemini CLI hooks + context.fileName when --gemini set or ~/.gemini/ exists.
	// Gemini has no plugin path in this story (Q7 non-goal).
	if geminiEnabled(home) {
		if err := ensureGeminiSettings(filepath.Join(home, ".gemini"), false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: gemini settings installation: %v\n", err)
		}
	}

	// Install skills, gated per-host: Claude side is skipped when the Claude
	// plugin supplies them; the shared ~/.agents/skills/ path is skipped only
	// when Codex is the sole consumer and the Codex plugin supplies them.
	if err := ensureMoteSkillsGated(home, claudePlugin, codexPlugin, false); err != nil {
		fmt.Fprintf(os.Stderr, "warning: skills installation: %v\n", err)
	}

	// Install per-agent global shims pointing at MOTES.md.
	if err := ensureClaudeGlobalShim(home, false); err != nil {
		fmt.Fprintf(os.Stderr, "warning: claude shim: %v\n", err)
	}
	if codexEnabled(home) {
		if err := ensureCodexGlobalShim(home, false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: codex shim: %v\n", err)
		}
	}
	if geminiEnabled(home) {
		if err := ensureGeminiGlobalShim(home, false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: gemini shim: %v\n", err)
		}
	}

	// Install per-project git hooks (post-checkout, pre-commit) from
	// binary-embedded templates. See STORY-HOOKINST-001.
	ensureProjectGithooks(cwd, false)

	printOnboardSummary(home, claudePlugin, codexPlugin)

	return nil
}

// ensureProjectGithooks runs githooks.Install for the project at cwd,
// degrading expected failure modes (not a git repo, user-authored conflict)
// to non-fatal one-line notes so onboard continues. Returns nothing because
// onboard never fails on hook install — the same pattern as the other
// ensure* helpers in this file.
func ensureProjectGithooks(cwd string, dryRun bool) {
	report, err := githooks.Install(cwd, githooks.InstallOpts{DryRun: dryRun})
	if errors.Is(err, githooks.ErrNotGitRepo) {
		// One-line note (STORY-HOOKINST-001 Scenario 5): be explicit that
		// the step was skipped, but do not flag it as a warning — onboard
		// in a scratch dir is a legitimate use case.
		fmt.Println("  skipped githook install: not a git repository")
		return
	}
	if err != nil && !errors.Is(err, githooks.ErrConflict) {
		fmt.Fprintf(os.Stderr, "warning: githooks install: %v\n", err)
		return
	}
	prefix := ""
	if dryRun {
		prefix = "would "
	}
	for _, ev := range report.Events {
		switch ev.Action {
		case githooks.ActionConflict:
			fmt.Fprintf(os.Stderr,
				"warning: githook conflict at %s — run `mote githooks install --force` to overwrite\n",
				ev.Path)
		case githooks.ActionInstall:
			fmt.Printf("  %sinstall githook: %s\n", prefix, ev.Path)
		case githooks.ActionUpdate:
			fmt.Printf("  %supdate githook: %s\n", prefix, ev.Path)
		}
	}
}

func runOnboardProject() error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}

	root := filepath.Join(cwd, ".memory")

	// --- Detection ---
	fmt.Println("Detecting sources...")
	d := detectSources(cwd)

	// --- Determine source ---
	var source onboardSource

	if onboardFrom != "" {
		// Validate --from flag
		switch onboardSource(onboardFrom) {
		case sourceMarkdown, sourceBeads, sourceGithub, sourceFresh:
			source = onboardSource(onboardFrom)
		default:
			return fmt.Errorf("invalid --from value: %q (must be markdown, beads, github, or fresh)", onboardFrom)
		}
	} else if onboardDryRun {
		// Dry run without --from: show all detected sources (current behavior)
		printSourceSummary(d)
		fmt.Println("Dry run — no changes made.")
		if d.memoryMDPath != "" {
			data, _ := os.ReadFile(d.memoryMDPath)
			sections := parseSections(string(data))
			fmt.Printf("  Would create %d motes from %s\n", len(sections), filepath.Base(d.memoryMDPath))
		}
		importCount := d.openBeads
		if onboardIncludeClosed {
			importCount += d.closedBeads
		}
		if importCount > 0 {
			fmt.Printf("  Would import %d beads issues\n", importCount)
		}

		home, _ := os.UserHomeDir()
		claudeDir := filepath.Join(home, ".claude")
		claudePlugin := claudePluginInstalled(home)
		codexPlugin := codexPluginInstalled(home)
		if d.settingsHasBd {
			migrateClaudeSettings(claudeDir, true)
		}
		if !claudePlugin {
			_ = ensureClaudeHooks(claudeDir, true)
		}
		ensurePreToolUseHooks(claudeDir, true)
		if codexEnabled(home) && !codexPlugin {
			ensureCodexHooks(filepath.Join(home, ".codex"), true)
		}
		if geminiEnabled(home) {
			ensureGeminiSettings(filepath.Join(home, ".gemini"), true)
		}
		_ = ensureMoteSkillsGated(home, claudePlugin, codexPlugin, true)
		ensureProjectGithooks(cwd, true)
		if onboardCleanup && dirExists(filepath.Join(cwd, ".beads")) {
			fmt.Println("  Would remove .beads/")
		}
		printOnboardSummary(home, claudePlugin, codexPlugin)
		return nil
	} else {
		// Interactive: show summary and prompt
		printSourceSummary(d)
		opts := buildMenu(d)
		chosen, err := promptSelection(os.Stdin, opts)
		if err != nil {
			return err
		}
		source = chosen.source
	}

	// --- Scaffold .memory/ ---
	if !d.memoryDirExists {
		fmt.Println("Initializing .memory/...")
		if err := scaffoldMemoryDir(root); err != nil {
			return err
		}
	}

	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)

	var totalCreated int

	// --- Execute selected migration ---
	switch source {
	case sourceMarkdown:
		if d.memoryMDPath == "" {
			return fmt.Errorf("no MEMORY.md found to migrate")
		}
		n, err := runMigrateMarkdown(mm, d.memoryMDPath)
		if err != nil {
			return err
		}
		totalCreated = n

	case sourceBeads:
		if len(d.beadsIssues) == 0 {
			return fmt.Errorf("no .beads/issues.jsonl found to migrate")
		}
		n, err := runMigrateBeads(mm, d.beadsIssues, onboardIncludeClosed)
		if err != nil {
			return err
		}
		totalCreated = n

	case sourceGithub:
		repo := onboardRepo
		if repo == "" {
			repo, err = promptRepo(os.Stdin)
			if err != nil {
				return err
			}
		}
		n, err := runImportGithub(mm, im, repo, onboardIncludeClosed, onboardPhaseParents)
		if err != nil {
			return err
		}
		totalCreated = n

	case sourceFresh:
		// No-op: just initialize and configure
	}

	// --- Common setup ---
	if err := runCommonSetup(cwd, root, mm, im, false); err != nil {
		return err
	}

	fmt.Printf("\nOnboarding complete: %d motes created.\n", totalCreated)

	// --- Cleanup ---
	if source == sourceBeads {
		beadsDir := filepath.Join(cwd, ".beads")
		if onboardCleanup && dirExists(beadsDir) {
			if err := os.RemoveAll(beadsDir); err != nil {
				fmt.Fprintf(os.Stderr, "warning: remove .beads/: %v\n", err)
			} else {
				fmt.Println("Removed .beads/")
			}
		} else if len(d.beadsIssues) > 0 && !onboardCleanup {
			fmt.Println(`
--- Manual steps ---
  - Remove .beads/ once you've verified the import (or use --cleanup)`)
		}
	}

	return nil
}

func runOnboardGlobal() error {
	gRoot, err := core.GlobalRoot()
	if err != nil {
		return err
	}

	// --- Detection ---
	fmt.Println("Detecting global sources...")

	globalBeadsPath := filepath.Join(os.Getenv("HOME"), ".beads", "issues.jsonl")
	beadsIssues, _ := parseBeadsFile(globalBeadsPath)
	openBeads, closedBeads := countBeadsByStatus(beadsIssues)

	memoryDirExists := dirExists(filepath.Join(gRoot, "nodes"))

	fmt.Println()
	if len(beadsIssues) > 0 {
		fmt.Printf("  ~/.beads/issues.jsonl  %d open, %d closed\n", openBeads, closedBeads)
	} else {
		fmt.Println("  ~/.beads/              not found")
	}
	if memoryDirExists {
		fmt.Printf("  %s   exists\n", gRoot)
	} else {
		fmt.Printf("  %s   will create\n", gRoot)
	}

	home, _ := os.UserHomeDir()
	claudeDir := filepath.Join(home, ".claude")
	settingsHasBd := settingsHasBdRefs(filepath.Join(claudeDir, "settings.json"))
	if settingsHasBd {
		fmt.Println("  settings.json          has bd references")
	}
	fmt.Println()

	claudePlugin := claudePluginInstalled(home)
	codexPlugin := codexPluginInstalled(home)

	if onboardDryRun {
		fmt.Println("Dry run — no changes made.")
		importCount := openBeads
		if onboardIncludeClosed {
			importCount += closedBeads
		}
		if importCount > 0 {
			fmt.Printf("  Would import %d beads issues\n", importCount)
		}
		if settingsHasBd {
			migrateClaudeSettings(claudeDir, true)
		}
		if !claudePlugin {
			_ = ensureClaudeHooks(claudeDir, true)
		}
		ensurePreToolUseHooks(claudeDir, true)
		if codexEnabled(home) && !codexPlugin {
			ensureCodexHooks(filepath.Join(home, ".codex"), true)
		}
		if geminiEnabled(home) {
			ensureGeminiSettings(filepath.Join(home, ".gemini"), true)
		}
		_ = ensureMoteSkillsGated(home, claudePlugin, codexPlugin, true)
		if onboardCleanup && dirExists(filepath.Join(home, ".beads")) {
			fmt.Println("  Would remove ~/.beads/")
		}
		printOnboardSummary(home, claudePlugin, codexPlugin)
		return nil
	}

	// --- Init global memory ---
	fmt.Println("Initializing global memory...")
	if err := scaffoldMemoryDir(gRoot); err != nil {
		return err
	}

	mm := core.NewMoteManager(gRoot)
	im := core.NewIndexManager(gRoot)
	existingSourceIssues := buildSourceIssueSet(mm)

	var totalCreated int

	// --- Migrate beads ---
	if len(beadsIssues) > 0 {
		fmt.Println("Importing global beads issues...")
		for _, issue := range beadsIssues {
			if issue.Status == "closed" && !onboardIncludeClosed {
				continue
			}
			if existingSourceIssues[issue.ID] {
				fmt.Printf("  skipped %s (already imported)\n", issue.ID)
				continue
			}

			moteType, origin := beadsTypeToMote(issue.IssueType)
			weight := beadsPriorityToWeight(issue.Priority)
			tags := inferTags(issue.Title)

			m, err := mm.Create(moteType, issue.Title, core.CreateOpts{
				Tags:        tags,
				Weight:      weight,
				Origin:      origin,
				Body:        issue.Description,
				SourceIssue: issue.ID,
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "  warning: %q: %v\n", issue.Title, err)
				continue
			}

			if issue.Status == "closed" {
				_ = mm.Update(m.ID, core.UpdateOpts{Status: core.StringPtr("completed")})
			}

			totalCreated++
			fmt.Printf("  created %s [%s] %s\n", m.ID, moteType, issue.Title)
		}
	}

	// --- Rebuild index ---
	if _, err := mm.RebuildIndexLocked(im); err != nil {
		fmt.Fprintf(os.Stderr, "warning: rebuild index: %v\n", err)
	}

	// --- Migrate settings.json hooks ---
	migrated, err := migrateClaudeSettings(claudeDir, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: settings migration: %v\n", err)
	} else if migrated > 0 {
		fmt.Printf("Migrated %d hook(s) in ~/.claude/settings.json\n", migrated)
	}

	// --- Install Claude hooks (skip when marketplace plugin supplies them) ---
	if !claudePlugin {
		if err := ensureClaudeHooks(claudeDir, false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: hooks installation: %v\n", err)
		}
	}

	// --- Install PreToolUse safety hooks ---
	// block-interactive-cmds, block-gh-watch, block-mote-rm.
	// See claudehooks/ and docs/beads-recommendations.md §1.
	if err := ensurePreToolUseHooks(claudeDir, false); err != nil {
		fmt.Fprintf(os.Stderr, "warning: pretooluse hooks installation: %v\n", err)
	}

	// --- Install Codex hooks (when --codex set or ~/.codex/ exists, unless plugin supplies them) ---
	if codexEnabled(home) && !codexPlugin {
		if err := ensureCodexHooks(filepath.Join(home, ".codex"), false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: codex hooks installation: %v\n", err)
		}
	}

	// --- Install Gemini CLI settings (when --gemini set or ~/.gemini/ exists) ---
	if geminiEnabled(home) {
		if err := ensureGeminiSettings(filepath.Join(home, ".gemini"), false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: gemini settings installation: %v\n", err)
		}
	}

	// --- Install skills (gated per-host) ---
	if err := ensureMoteSkillsGated(home, claudePlugin, codexPlugin, false); err != nil {
		fmt.Fprintf(os.Stderr, "warning: skills installation: %v\n", err)
	}

	// --- Install per-agent global shims ---
	if err := ensureClaudeGlobalShim(home, false); err != nil {
		fmt.Fprintf(os.Stderr, "warning: claude shim: %v\n", err)
	}
	if codexEnabled(home) {
		if err := ensureCodexGlobalShim(home, false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: codex shim: %v\n", err)
		}
	}
	if geminiEnabled(home) {
		if err := ensureGeminiGlobalShim(home, false); err != nil {
			fmt.Fprintf(os.Stderr, "warning: gemini shim: %v\n", err)
		}
	}

	// --- Seed MOTES.md index ---
	if err := core.GenerateMotesIndex(gRoot); err != nil {
		fmt.Fprintf(os.Stderr, "warning: MOTES.md generation: %v\n", err)
	}

	fmt.Printf("\nGlobal onboarding complete: %d motes created.\n", totalCreated)

	printOnboardSummary(home, claudePlugin, codexPlugin)

	globalBeadsDir := filepath.Join(home, ".beads")
	if onboardCleanup && dirExists(globalBeadsDir) {
		if err := os.RemoveAll(globalBeadsDir); err != nil {
			fmt.Fprintf(os.Stderr, "warning: remove ~/.beads/: %v\n", err)
		} else {
			fmt.Println("Removed ~/.beads/")
		}
	} else if len(beadsIssues) > 0 && !onboardCleanup {
		fmt.Println(`
--- Manual steps ---
  - Remove ~/.beads/ once you've verified the import (or use --cleanup)`)
	}

	return nil
}

// scaffoldMemoryDir creates the full .memory/ directory structure.
func scaffoldMemoryDir(root string) error {
	for _, dir := range []string{"nodes", "dream", "strata"} {
		if _, err := ensureDir(filepath.Join(root, dir)); err != nil {
			return err
		}
	}

	// config.yaml
	configPath := filepath.Join(root, "config.yaml")
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		if err := core.SaveConfig(root, core.DefaultConfig()); err != nil {
			return err
		}
	}

	// Empty JSONL files
	for _, rel := range []string{
		"index.jsonl",
		"constellations.jsonl",
		filepath.Join("dream", "log.jsonl"),
		filepath.Join("strata", "query_log.jsonl"),
	} {
		createFileIfAbsent(filepath.Join(root, rel), nil)
	}

	return nil
}

func findMemoryMD(dir string) string {
	for _, name := range []string{"MEMORY.md", "memory.md"} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func fileContains(path, substr string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), substr)
}

// settingsHasBdRefs checks if a settings.json file contains bd command references.
func settingsHasBdRefs(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), "\"bd ")
}

// hookSpec defines a desired hook entry.
type hookSpec struct {
	event   string
	matcher string
	command string
}

// claudeAgentKindPrefix is prefixed to every Claude-installed mote hook command
// so that LoadConfig can apply per-agent provider overrides.
const claudeAgentKindPrefix = "MOTE_AGENT_KIND=claude "

// desiredHooks returns the full set of hooks mote should install.
func desiredHooks() []hookSpec {
	return []hookSpec{
		// Differentiated SessionStart modes
		{"SessionStart", "startup", claudeAgentKindPrefix + "mote prime --hook --mode=startup"},
		{"SessionStart", "resume", claudeAgentKindPrefix + "mote prime --hook --mode=resume"},
		{"SessionStart", "compact", claudeAgentKindPrefix + "mote prime --hook --mode=compact"},
		{"SessionStart", "clear", claudeAgentKindPrefix + "mote prime --hook --mode=startup"},
		// PreCompact stays as-is
		{"PreCompact", "", claudeAgentKindPrefix + "mote prime --hook --mode=compact"},
		// UserPromptSubmit for per-prompt context
		{"UserPromptSubmit", "", claudeAgentKindPrefix + "mote prompt-context"},
		// Stop flushes pending reads every turn (and records them in the session
		// ledger); SessionEnd then runs the full routine detached, so the slow
		// work never blocks the agent's exit.
		{"Stop", "", claudeAgentKindPrefix + "mote session-end --hook"},
		{"SessionEnd", "", claudeAgentKindPrefix + "mote session-end --detach"},
	}
}

// ensureClaudeHooks installs SessionStart, PreCompact, and UserPromptSubmit hooks in settings.json.
// It migrates old catch-all matchers to differentiated ones and is idempotent.
func ensureClaudeHooks(claudeDir string, dryRun bool) error {
	settingsPath := filepath.Join(claudeDir, "settings.json")

	var settings map[string]interface{}

	data, err := os.ReadFile(settingsPath)
	if os.IsNotExist(err) {
		settings = map[string]interface{}{}
	} else if err != nil {
		return fmt.Errorf("read settings.json: %w", err)
	} else {
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("parse settings.json: %w", err)
		}
	}

	hooks, _ := settings["hooks"].(map[string]interface{})
	if hooks == nil {
		hooks = map[string]interface{}{}
	}

	// Migrate: remove old catch-all "mote prime" entries from SessionStart
	migrateOldHooks(hooks)

	var installed []string

	for _, spec := range desiredHooks() {
		if hookEventHasMatcherCommand(hooks, spec.event, spec.matcher, spec.command) {
			continue
		}

		entry := map[string]interface{}{
			"matcher": spec.matcher,
			"hooks": []interface{}{
				map[string]interface{}{
					"type":    "command",
					"command": spec.command,
				},
			},
		}

		existing, _ := hooks[spec.event].([]interface{})
		hooks[spec.event] = append(existing, entry)
		installed = append(installed, fmt.Sprintf("%s[%s]", spec.event, spec.matcher))
	}

	if len(installed) == 0 {
		return nil
	}

	if dryRun {
		fmt.Printf("  Would install hooks: %s\n", strings.Join(installed, ", "))
		return nil
	}

	settings["hooks"] = hooks

	newData, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal settings: %w", err)
	}
	newData = append(newData, '\n')

	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		return fmt.Errorf("create claude dir: %w", err)
	}
	if err := core.AtomicWrite(settingsPath, newData, 0644); err != nil {
		return fmt.Errorf("write settings.json: %w", err)
	}

	for _, name := range installed {
		fmt.Printf("  installed hook: %s\n", name)
	}
	return nil
}

// migrateOldHooks removes obsolete mote-managed hook entries so they can be
// replaced by current desiredHooks(). Two categories of obsolete entries:
//
//  1. Catch-all "mote prime" (no flags) — predates the differentiated mode
//     hooks. Stripped from SessionStart and PreCompact only.
//  2. Un-prefixed mote commands matching the old form of any currently-desired
//     hook — predates the MOTE_AGENT_KIND=claude prefix added for layered
//     config's per-agent overrides. Stripped across all events.
func migrateOldHooks(hooks map[string]interface{}) {
	// Collect the un-prefixed forms of currently-desired commands so we can
	// recognize and strip them.
	unprefixedDesired := map[string]bool{}
	for _, spec := range desiredHooks() {
		unprefixed := strings.TrimPrefix(spec.command, claudeAgentKindPrefix)
		if unprefixed != spec.command {
			unprefixedDesired[unprefixed] = true
		}
	}

	isObsolete := func(cmd string) bool {
		if cmd == "mote prime" {
			return true
		}
		return unprefixedDesired[cmd]
	}

	// Iterate every event so the prefix migration covers UserPromptSubmit and
	// Stop too (not just SessionStart/PreCompact).
	for eventName, raw := range hooks {
		entries, ok := raw.([]interface{})
		if !ok {
			continue
		}
		var kept []interface{}
		for _, entry := range entries {
			entryMap, ok := entry.(map[string]interface{})
			if !ok {
				kept = append(kept, entry)
				continue
			}
			hooksList, ok := entryMap["hooks"].([]interface{})
			if !ok {
				kept = append(kept, entry)
				continue
			}
			drop := false
			for _, h := range hooksList {
				hMap, ok := h.(map[string]interface{})
				if !ok {
					continue
				}
				cmd, _ := hMap["command"].(string)
				if isObsolete(cmd) {
					drop = true
					break
				}
			}
			if !drop {
				kept = append(kept, entry)
			}
		}
		if len(kept) == 0 {
			delete(hooks, eventName)
		} else {
			hooks[eventName] = kept
		}
	}
}

// hookEventHasCommand checks if a hook event already contains a hook with the given command.
func hookEventHasCommand(hooks map[string]interface{}, eventName, command string) bool {
	entries, ok := hooks[eventName].([]interface{})
	if !ok {
		return false
	}
	for _, entry := range entries {
		entryMap, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		hooksList, ok := entryMap["hooks"].([]interface{})
		if !ok {
			continue
		}
		for _, h := range hooksList {
			hMap, ok := h.(map[string]interface{})
			if !ok {
				continue
			}
			if cmd, ok := hMap["command"].(string); ok && cmd == command {
				return true
			}
		}
	}
	return false
}

// hookEventHasMatcherCommand checks if a hook event has an entry with both the given matcher and command.
func hookEventHasMatcherCommand(hooks map[string]interface{}, eventName, matcher, command string) bool {
	entries, ok := hooks[eventName].([]interface{})
	if !ok {
		return false
	}
	for _, entry := range entries {
		entryMap, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		entryMatcher, _ := entryMap["matcher"].(string)
		if entryMatcher != matcher {
			continue
		}
		hooksList, ok := entryMap["hooks"].([]interface{})
		if !ok {
			continue
		}
		for _, h := range hooksList {
			hMap, ok := h.(map[string]interface{})
			if !ok {
				continue
			}
			if cmd, ok := hMap["command"].(string); ok && cmd == command {
				return true
			}
		}
	}
	return false
}

// codexAgentKindPrefix is prefixed to every Codex-installed mote hook command
// so that LoadConfig can apply per-agent provider overrides keyed on
// MOTE_AGENT_KIND=codex.
const codexAgentKindPrefix = "MOTE_AGENT_KIND=codex "

// desiredCodexHooks returns the hook entries Codex should install.
//
// Codex's SessionStart matchers are startup, resume, clear (no separate
// compact event — Codex doesn't fire one), so a single combined matcher
// covers all three. UserPromptSubmit and Stop ignore matcher entirely per
// the Codex spec. The Stop hook gets an explicit 600s timeout to make the
// observed worst-case session-end runtime visible to anyone reading the file.
func desiredCodexHooks() []codexHookSpec {
	return []codexHookSpec{
		{event: "SessionStart", matcher: "startup|resume|clear", command: codexAgentKindPrefix + "mote prime --hook --mode=startup", statusMessage: "Loading mote context"},
		{event: "UserPromptSubmit", matcher: "", command: codexAgentKindPrefix + "mote prompt-context"},
		{event: "Stop", matcher: "", command: codexAgentKindPrefix + "mote session-end --hook", timeout: 600, statusMessage: "Flushing mote session state"},
	}
}

// codexHookSpec extends hookSpec with Codex-only fields (timeout, statusMessage).
// Kept separate from hookSpec to avoid leaking Codex concepts into the Claude
// install path; the two ecosystems use different JSON shapes for these fields.
type codexHookSpec struct {
	event         string
	matcher       string
	command       string
	timeout       int    // seconds; 0 means rely on Codex's 600s default
	statusMessage string // optional; surfaced in Codex's UI while the hook runs
}

// ensureCodexHooks installs Codex hooks in ~/.codex/hooks.json. Idempotent —
// matches the Claude install path's behavior: existing matching entries are
// left alone, missing ones are appended. Also writes the codex_hooks feature
// flag to ~/.codex/config.toml when that file is missing or doesn't yet have
// a [features] section. If [features] exists, prints a one-line advisory
// rather than risk corrupting arbitrary user TOML.
func ensureCodexHooks(codexDir string, dryRun bool) error {
	if err := ensureCodexFeatureFlag(codexDir, dryRun); err != nil {
		fmt.Fprintf(os.Stderr, "warning: codex feature flag: %v\n", err)
	}

	hooksPath := filepath.Join(codexDir, "hooks.json")

	var settings map[string]interface{}
	data, err := os.ReadFile(hooksPath)
	if os.IsNotExist(err) {
		settings = map[string]interface{}{}
	} else if err != nil {
		return fmt.Errorf("read codex hooks.json: %w", err)
	} else {
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("parse codex hooks.json: %w", err)
		}
	}

	hooks, _ := settings["hooks"].(map[string]interface{})
	if hooks == nil {
		hooks = map[string]interface{}{}
	}

	var installed []string
	for _, spec := range desiredCodexHooks() {
		if hookEventHasMatcherCommand(hooks, spec.event, spec.matcher, spec.command) {
			continue
		}

		hookCmd := map[string]interface{}{
			"type":    "command",
			"command": spec.command,
		}
		if spec.timeout > 0 {
			hookCmd["timeout"] = spec.timeout
		}
		if spec.statusMessage != "" {
			hookCmd["statusMessage"] = spec.statusMessage
		}

		entry := map[string]interface{}{
			"hooks": []interface{}{hookCmd},
		}
		if spec.matcher != "" {
			entry["matcher"] = spec.matcher
		}

		existing, _ := hooks[spec.event].([]interface{})
		hooks[spec.event] = append(existing, entry)
		installed = append(installed, fmt.Sprintf("%s[%s]", spec.event, spec.matcher))
	}

	if len(installed) == 0 {
		return nil
	}

	if dryRun {
		fmt.Printf("  Would install codex hooks: %s\n", strings.Join(installed, ", "))
		return nil
	}

	settings["hooks"] = hooks
	newData, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal codex hooks: %w", err)
	}
	newData = append(newData, '\n')

	if err := os.MkdirAll(codexDir, 0755); err != nil {
		return fmt.Errorf("create codex dir: %w", err)
	}
	if err := core.AtomicWrite(hooksPath, newData, 0644); err != nil {
		return fmt.Errorf("write codex hooks.json: %w", err)
	}
	for _, name := range installed {
		fmt.Printf("  installed codex hook: %s\n", name)
	}
	return nil
}

// ensureCodexFeatureFlag enables `codex_hooks = true` in ~/.codex/config.toml.
// Codex ignores hooks unless this flag is set. To avoid clobbering arbitrary
// user TOML structure, we only write when the file is missing or has no
// [features] section. Otherwise we emit an advisory and let the user merge
// the flag themselves.
func ensureCodexFeatureFlag(codexDir string, dryRun bool) error {
	configPath := filepath.Join(codexDir, "config.toml")
	data, err := os.ReadFile(configPath)
	if os.IsNotExist(err) {
		if dryRun {
			fmt.Printf("  Would create %s with codex_hooks = true\n", configPath)
			return nil
		}
		if err := os.MkdirAll(codexDir, 0755); err != nil {
			return fmt.Errorf("create codex dir: %w", err)
		}
		body := "[features]\ncodex_hooks = true\n"
		if err := core.AtomicWrite(configPath, []byte(body), 0644); err != nil {
			return fmt.Errorf("write codex config.toml: %w", err)
		}
		fmt.Printf("  created %s with codex_hooks = true\n", configPath)
		return nil
	}
	if err != nil {
		return fmt.Errorf("read codex config.toml: %w", err)
	}

	if strings.Contains(string(data), "codex_hooks") {
		return nil
	}
	if strings.Contains(string(data), "[features]") {
		fmt.Fprintf(os.Stderr,
			"  ⚠ ~/.codex/config.toml has [features] but no codex_hooks key — add `codex_hooks = true` manually for hooks to fire\n")
		return nil
	}

	if dryRun {
		fmt.Printf("  Would append [features]\\ncodex_hooks = true to %s\n", configPath)
		return nil
	}
	appended := string(data)
	if !strings.HasSuffix(appended, "\n") {
		appended += "\n"
	}
	appended += "\n[features]\ncodex_hooks = true\n"
	if err := core.AtomicWrite(configPath, []byte(appended), 0644); err != nil {
		return fmt.Errorf("write codex config.toml: %w", err)
	}
	fmt.Printf("  appended codex_hooks = true to %s\n", configPath)
	return nil
}

// geminiHookSpec carries the Gemini CLI hook fields. Distinct from hookSpec
// (Claude) and codexHookSpec because Gemini's timeouts are in milliseconds
// rather than seconds, and the spec includes a `name` field for /hooks panel
// management. Keeping the type separate avoids leaking units across ecosystems.
type geminiHookSpec struct {
	event     string
	matcher   string
	name      string
	command   string
	timeoutMs int
}

// geminiAgentKindPrefix is prefixed to every Gemini-installed mote hook command
// so that LoadConfig can apply per-agent provider overrides keyed on
// MOTE_AGENT_KIND=gemini.
const geminiAgentKindPrefix = "MOTE_AGENT_KIND=gemini "

// desiredGeminiHooks returns the hook entries Gemini CLI should install.
//
// Three differences from desiredCodexHooks:
//   - BeforeAgent (Gemini's name for the user-prompt-submit lifecycle moment)
//     instead of UserPromptSubmit.
//   - SessionEnd (per-session) instead of Stop (per-turn). Gemini has no
//     per-turn flush hook here, so reads accumulate in .access_batch.jsonl for
//     the whole session and the single SessionEnd hook runs the full routine
//     via `session-end --detach` (background process; the hook returns at once,
//     so the 300000ms timeout is only headroom).
//   - Timeouts in milliseconds. Gemini's default is 60000ms.
func desiredGeminiHooks() []geminiHookSpec {
	return []geminiHookSpec{
		{event: "SessionStart", matcher: "startup|resume|clear",
			name: "mote-prime", command: geminiAgentKindPrefix + "mote prime --hook --mode=startup", timeoutMs: 60000},
		{event: "BeforeAgent", matcher: "",
			name: "mote-prompt-context", command: geminiAgentKindPrefix + "mote prompt-context", timeoutMs: 30000},
		{event: "SessionEnd", matcher: "",
			name: "mote-session-end", command: geminiAgentKindPrefix + "mote session-end --detach", timeoutMs: 300000},
	}
}

// ensureGeminiSettings installs hooks and configures context.fileName in
// ~/.gemini/settings.json. Idempotent: existing hook entries are left alone,
// missing ones are appended. context.fileName is augmented to include
// GEMINI.md and AGENTS.md without removing any user-defined entries.
//
// Gemini CLI uses settings.json (like Claude), not a separate hooks.json
// (like Codex), so this function merges into a JSON file with multiple
// top-level keys.
func ensureGeminiSettings(geminiDir string, dryRun bool) error {
	settingsPath := filepath.Join(geminiDir, "settings.json")

	var settings map[string]interface{}
	data, err := os.ReadFile(settingsPath)
	if os.IsNotExist(err) {
		settings = map[string]interface{}{}
	} else if err != nil {
		return fmt.Errorf("read gemini settings.json: %w", err)
	} else {
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("parse gemini settings.json: %w", err)
		}
	}

	hooks, _ := settings["hooks"].(map[string]interface{})
	if hooks == nil {
		hooks = map[string]interface{}{}
	}

	removed := migrateGeminiLegacyHooks(hooks)

	var installed []string
	for _, spec := range desiredGeminiHooks() {
		if hookEventHasMatcherCommand(hooks, spec.event, spec.matcher, spec.command) {
			continue
		}
		hookCmd := map[string]interface{}{
			"name":    spec.name,
			"type":    "command",
			"command": spec.command,
			"timeout": spec.timeoutMs,
		}
		entry := map[string]interface{}{
			"hooks": []interface{}{hookCmd},
		}
		if spec.matcher != "" {
			entry["matcher"] = spec.matcher
		}
		existing, _ := hooks[spec.event].([]interface{})
		hooks[spec.event] = append(existing, entry)
		installed = append(installed, fmt.Sprintf("%s[%s]", spec.event, spec.matcher))
	}

	// Merge context.fileName — preserve user entries; ensure GEMINI.md and
	// AGENTS.md are present.
	ctx, _ := settings["context"].(map[string]interface{})
	if ctx == nil {
		ctx = map[string]interface{}{}
	}
	fileNames, _ := ctx["fileName"].([]interface{})
	contextChanged := false
	for _, want := range []string{"GEMINI.md", "AGENTS.md"} {
		if !stringInArray(fileNames, want) {
			fileNames = append(fileNames, want)
			contextChanged = true
		}
	}
	if contextChanged {
		ctx["fileName"] = fileNames
	}

	if len(installed) == 0 && !contextChanged && len(removed) == 0 {
		return nil
	}

	if dryRun {
		if len(removed) > 0 {
			fmt.Printf("  Would remove legacy gemini hooks: %s\n", strings.Join(removed, ", "))
		}
		if len(installed) > 0 {
			fmt.Printf("  Would install gemini hooks: %s\n", strings.Join(installed, ", "))
		}
		if contextChanged {
			fmt.Printf("  Would configure gemini context.fileName: %v\n", fileNames)
		}
		return nil
	}

	settings["hooks"] = hooks
	settings["context"] = ctx

	newData, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal gemini settings: %w", err)
	}
	newData = append(newData, '\n')

	if err := os.MkdirAll(geminiDir, 0755); err != nil {
		return fmt.Errorf("create gemini dir: %w", err)
	}
	if err := core.AtomicWrite(settingsPath, newData, 0644); err != nil {
		return fmt.Errorf("write gemini settings.json: %w", err)
	}
	for _, r := range removed {
		fmt.Printf("  removed legacy gemini hook: %s\n", r)
	}
	for _, name := range installed {
		fmt.Printf("  installed gemini hook: %s\n", name)
	}
	if contextChanged {
		fmt.Printf("  configured gemini context.fileName: %v\n", fileNames)
	}
	return nil
}

// migrateGeminiLegacyHooks drops hook entries that earlier mote versions
// installed and the current desiredGeminiHooks replace:
//   - the un-prefixed form of every desired command (installs from before the
//     MOTE_AGENT_KIND prefix), which would otherwise run beside the prefixed
//     one, so prime and prompt-context injected their context twice;
//   - the flush-only SessionEnd `mote session-end --hook`, in both forms,
//     replaced by the detached full run.
//
// User-defined hooks are never touched. Returns the removed commands, in
// event order, so the caller can report and persist the change.
func migrateGeminiLegacyHooks(hooks map[string]interface{}) []string {
	obsolete := map[string]bool{
		"mote session-end --hook":                         true,
		geminiAgentKindPrefix + "mote session-end --hook": true,
	}
	for _, spec := range desiredGeminiHooks() {
		if bare := strings.TrimPrefix(spec.command, geminiAgentKindPrefix); bare != spec.command {
			obsolete[bare] = true
		}
	}

	events := make([]string, 0, len(hooks))
	for ev := range hooks {
		events = append(events, ev)
	}
	sort.Strings(events)

	var removed []string
	for _, ev := range events {
		entries, ok := hooks[ev].([]interface{})
		if !ok {
			continue
		}
		var kept []interface{}
		for _, entry := range entries {
			if cmd, ok := entryObsoleteCommand(entry, obsolete); ok {
				removed = append(removed, fmt.Sprintf("%s: %s", ev, cmd))
				continue
			}
			kept = append(kept, entry)
		}
		if len(kept) == len(entries) {
			continue
		}
		if len(kept) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = kept
		}
	}
	return removed
}

// entryObsoleteCommand returns the first command in a hook entry that is in
// obsolete.
func entryObsoleteCommand(entry interface{}, obsolete map[string]bool) (string, bool) {
	entryMap, ok := entry.(map[string]interface{})
	if !ok {
		return "", false
	}
	hooksList, _ := entryMap["hooks"].([]interface{})
	for _, h := range hooksList {
		if hMap, ok := h.(map[string]interface{}); ok {
			if c, _ := hMap["command"].(string); obsolete[c] {
				return c, true
			}
		}
	}
	return "", false
}

// stringInArray returns true if needle (a string) appears in arr. Used for
// idempotency on context.fileName entries. Case-sensitive — Gemini CLI
// treats filenames case-sensitively on case-sensitive filesystems.
func stringInArray(arr []interface{}, needle string) bool {
	for _, v := range arr {
		if s, ok := v.(string); ok && s == needle {
			return true
		}
	}
	return false
}

// ensureMoteSkills installs mote skill files at every active skills location.
// Always writes to ~/.claude/skills/ (Claude Code). When either Codex or
// Gemini CLI is enabled (--codex, --gemini, or auto-detect of ~/.codex/ or
// ~/.gemini/), also writes to ~/.agents/skills/ — the path both tools scan
// per the open agent skills standard.
func ensureMoteSkills(homeDir string, dryRun bool) error {
	targets := []string{filepath.Join(homeDir, ".claude", "skills")}
	if agentsSkillsEnabled(homeDir) {
		targets = append(targets, filepath.Join(homeDir, ".agents", "skills"))
	}
	for _, dir := range targets {
		if err := installSkillsAt(dir, dryRun); err != nil {
			return err
		}
	}
	return nil
}

// installSkillsAt writes the bundled mote skills under skillsDir. Idempotent:
// skips files whose content is already up to date. Used for both the Claude
// (~/.claude/skills) and Codex (~/.agents/skills) install paths.
func installSkillsAt(skillsDir string, dryRun bool) error {
	type skillDef struct {
		name    string
		content []byte
	}
	defs := []skillDef{
		{"mote-capture", skills.MoteCapture},
		{"mote-retrieve", skills.MoteRetrieve},
		{"mote-subagent", skills.MoteSubagent},
		{"mote-plan", skills.MotePlan},
	}

	for _, s := range defs {
		targetDir := filepath.Join(skillsDir, s.name)
		targetFile := filepath.Join(targetDir, "SKILL.md")

		existing, err := os.ReadFile(targetFile)
		if err == nil && bytes.Equal(existing, s.content) {
			continue
		}

		action := "installed"
		if err == nil {
			action = "updated"
		}

		if dryRun {
			fmt.Printf("  Would install skill: %s (%s)\n", s.name, skillsDir)
			continue
		}

		if err := os.MkdirAll(targetDir, 0755); err != nil {
			return fmt.Errorf("create skill dir %s: %w", s.name, err)
		}
		if err := core.AtomicWrite(targetFile, s.content, 0644); err != nil {
			return fmt.Errorf("write skill %s: %w", s.name, err)
		}
		fmt.Printf("  %s skill: %s (%s)\n", action, s.name, skillsDir)
	}

	return nil
}

// migrateClaudeSettings detects and migrates bd references in settings.json hooks.
// claudeDir is the directory containing settings.json (e.g. ~/.claude/).
// Returns the number of hooks migrated.
func migrateClaudeSettings(claudeDir string, dryRun bool) (int, error) {
	settingsPath := filepath.Join(claudeDir, "settings.json")
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read settings.json: %w", err)
	}

	var settings map[string]interface{}
	if err := json.Unmarshal(data, &settings); err != nil {
		return 0, fmt.Errorf("parse settings.json: %w", err)
	}

	hooksRaw, ok := settings["hooks"]
	if !ok {
		return 0, nil
	}
	hooks, ok := hooksRaw.(map[string]interface{})
	if !ok {
		return 0, nil
	}

	cmdMap := map[string]string{
		"bd prime": "mote prime",
		"bd sync":  "mote session-end",
	}

	migrated := 0

	for eventName, eventVal := range hooks {
		entries, ok := eventVal.([]interface{})
		if !ok {
			continue
		}
		for _, entry := range entries {
			entryMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			hooksList, ok := entryMap["hooks"].([]interface{})
			if !ok {
				continue
			}
			for _, h := range hooksList {
				hMap, ok := h.(map[string]interface{})
				if !ok {
					continue
				}
				cmd, ok := hMap["command"].(string)
				if !ok {
					continue
				}
				if replacement, found := cmdMap[cmd]; found {
					fmt.Printf("  Migrated hook: %s → %s (%s)\n", cmd, replacement, eventName)
					if !dryRun {
						hMap["command"] = replacement
					}
					migrated++
				} else if strings.HasPrefix(cmd, "bd ") {
					fmt.Printf("  Warning: unknown bd command %q in %s — manual migration needed\n", cmd, eventName)
				}
			}
		}
	}

	if migrated > 0 && !dryRun {
		newData, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			return migrated, fmt.Errorf("marshal settings: %w", err)
		}
		newData = append(newData, '\n')
		if err := core.AtomicWrite(settingsPath, newData, 0644); err != nil {
			return migrated, fmt.Errorf("write settings.json: %w", err)
		}
	}

	// Check for stale permissions in settings.local.json
	localSettingsPath := filepath.Join(claudeDir, "settings.local.json")
	if localData, err := os.ReadFile(localSettingsPath); err == nil {
		if strings.Contains(string(localData), "\"bd ") {
			fmt.Println("  Note: settings.local.json contains stale bd permissions — clean up manually if desired")
		}
	}

	return migrated, nil
}
