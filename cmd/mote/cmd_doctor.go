// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"motes/internal/core"
	"motes/internal/doctor"
	"motes/internal/format"
	"motes/internal/githooks"
	"motes/internal/jsonenv"
	"motes/internal/localmodel"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Validate graph integrity and surface issues",
	RunE:  runDoctor,
}

func init() {
	rootCmd.AddCommand(doctorCmd)
	doctorCmd.Flags().Bool("cross-project", false, "validate cross-project refs by loading all discovered projects under --projects-root")
	doctorCmd.Flags().String("projects-root", "", "root directory to scan for sibling projects (default: parent of current project)")
	doctorCmd.Flags().Bool("fix", false, "Repair mote-managed git-hook drift and instruction-doc divergence in place")
	doctorCmd.Flags().Bool("verbose", false, "Print per-section status lines for the instruction-doc reconciliation check")
	doctorCmd.Flags().Bool("strict", false, "Also exit 1 when advisory findings (stale, isolated, overloaded_tag, ...) are present")
	doctorCmd.Flags().Bool("json", false, "Output findings as JSON (shape doctor.report.v1)")
}

// extractMotePrefix returns the project prefix of a mote ID (e.g. "turingpi" from "turingpi-Txxx").
func extractMotePrefix(id string) string {
	if i := strings.IndexByte(id, '-'); i > 0 {
		return id[:i]
	}
	return ""
}

// discoverProjectMotes loads motes from all sibling projects under projectsRoot,
// excluding the project at currentMemRoot.
func discoverProjectMotes(projectsRoot, currentMemRoot string) ([]*core.Mote, error) {
	entries, err := os.ReadDir(projectsRoot)
	if err != nil {
		return nil, fmt.Errorf("read projects root %s: %w", projectsRoot, err)
	}
	var all []*core.Mote
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		projDir := filepath.Join(projectsRoot, e.Name())
		if _, err := os.Stat(filepath.Join(projDir, ".memory", "nodes")); err != nil {
			continue
		}
		if filepath.Clean(filepath.Join(projDir, ".memory")) == filepath.Clean(currentMemRoot) {
			continue
		}
		pm := core.NewMoteManager(filepath.Join(projDir, ".memory"))
		motes, err := pm.ReadAllParallel()
		if err != nil {
			fmt.Fprintln(os.Stderr, format.Warn(fmt.Sprintf("warning: cross-project: skipping %s: %v", projDir, err)))
			continue
		}
		all = append(all, motes...)
	}
	return all, nil
}

type doctorIssue struct {
	Category string
	MoteID   string
	Detail   string
	// Severity is one of severityError / severityAdvisory.
	// runDoctor fills it in via doctorSeverity before rendering; the exit
	// code is always derived from Category, never from this field.
	Severity string
}

// Severity tiers (STORY-DOC-001).
const (
	severityError    = "error"    // integrity failure: exit 1
	severityAdvisory = "advisory" // housekeeping: exit 0 (exit 1 with --strict)
)

// doctorSeverityByCategory classifies every finding category doctor emits.
var doctorSeverityByCategory = map[string]string{
	// Integrity errors.
	"broken_link":             severityError,
	"circular_dep":            severityError,
	"orphaned_edge":           severityError, // only genuinely missing local targets
	"unsafe_path":             severityError, // emitted by the instruction-doc check (STORY-HARD-003)
	"git_hook_drift":          severityError,
	"instruction_doc_drift":   severityError,
	"undocumented_json_shape": severityError,
	"json_schema_doc_missing": severityError,
	// Advisories.
	"stale":             severityAdvisory,
	"isolated":          severityAdvisory,
	"overloaded_tag":    severityAdvisory,
	"bloat":             severityAdvisory,
	"contradiction":     severityAdvisory,
	"deprecated_dep":    severityAdvisory,
	"test_mote":         severityAdvisory,
	"cross_project_ref": severityAdvisory,
	// A link to a global mote that exists but is deprecated, archived or a
	// context mote (hidden from the loaded set by the global intake filter).
	"retired_global_link": severityAdvisory,
	// Failure reports from the --fix / hook-classification paths: a repair
	// or check that could not run is an error, not a note.
	"git_hook_fix":        severityError,
	"instruction_doc_fix": severityError,
	"git_hook_check":      severityError,
}

// doctorSeverity returns the severity of a finding category. Unknown or new
// categories default to severityError: a check that was added without being
// classified must fail loudly rather than be silently ignored by CI gates.
func doctorSeverity(category string) string {
	if sev, ok := doctorSeverityByCategory[category]; ok {
		return sev
	}
	return severityError
}

// doctorExitCode maps findings to the process exit code: 1 when any error
// finding exists (or, with strict, any advisory finding), otherwise 0.
func doctorExitCode(issues []doctorIssue, strict bool) int {
	for _, iss := range issues {
		switch doctorSeverity(iss.Category) {
		case severityError:
			return 1
		case severityAdvisory:
			if strict {
				return 1
			}
		}
	}
	return 0
}

// DoctorFinding is one entry of the doctor.report.v1 JSON shape.
type DoctorFinding struct {
	Severity string `json:"severity"`
	Category string `json:"category"`
	MoteID   string `json:"mote_id"`
	Detail   string `json:"detail"`
}

// DoctorSummary holds per-severity counts for doctor.report.v1.
type DoctorSummary struct {
	Errors     int `json:"errors"`
	Advisories int `json:"advisories"`
	Total      int `json:"total"`
}

// DoctorOutput is the doctor.report.v1 JSON shape (docs/JSON_SCHEMA.md §4.10).
type DoctorOutput struct {
	Status   string          `json:"status"` // "pass" or "fail"
	ExitCode int             `json:"exit_code"`
	Strict   bool            `json:"strict"`
	Summary  DoctorSummary   `json:"summary"`
	Findings []DoctorFinding `json:"findings"`
	Warnings []string        `json:"warnings"`
}

// buildDoctorOutput assembles the JSON report. Findings and warnings are
// always non-nil so they serialize as [] rather than null.
func buildDoctorOutput(issues []doctorIssue, warnings []string, strict bool) DoctorOutput {
	out := DoctorOutput{
		Strict:   strict,
		Findings: make([]DoctorFinding, 0, len(issues)),
		Warnings: warnings,
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	for _, iss := range issues {
		sev := doctorSeverity(iss.Category)
		out.Findings = append(out.Findings, DoctorFinding{Severity: sev, Category: iss.Category, MoteID: iss.MoteID, Detail: iss.Detail})
		switch sev {
		case severityError:
			out.Summary.Errors++
		case severityAdvisory:
			out.Summary.Advisories++
		}
	}
	out.Summary.Total = len(issues)
	out.ExitCode = doctorExitCode(issues, strict)
	out.Status = "pass"
	if out.ExitCode != 0 {
		out.Status = "fail"
	}
	return out
}

// renderDoctorJSON marshals the report, wrapping it in the schema envelope
// when MOTE_JSON_ENVELOPE=1 (same contract as emitLsJSON).
func renderDoctorJSON(out DoctorOutput) ([]byte, error) {
	if jsonenv.Mode() == jsonenv.ModeEnvelope {
		return json.MarshalIndent(jsonenv.Wrap(out), "", "  ")
	}
	jsonenv.EmitDeprecationNotice(os.Stderr)
	return json.MarshalIndent(out, "", "  ")
}

func printDoctorTable(issues []doctorIssue) {
	fmt.Printf("%-16s  %-26s  %s\n", "ISSUE", "MOTE", "DETAIL")
	fmt.Println(strings.Repeat("-", 80))
	for _, iss := range issues {
		fmt.Printf("%-16s  %-26s  %s\n", iss.Category, iss.MoteID, iss.Detail)
	}
}

func runDoctor(cmd *cobra.Command, args []string) error {
	jsonFlag, _ := cmd.Flags().GetBool("json")
	strict, _ := cmd.Flags().GetBool("strict")
	mode, err := outputMode(jsonFlag)
	if err != nil {
		return err
	}
	jsonOut := mode == ModeJSON

	root := mustFindRoot()
	cfg, err := core.LoadConfig(root)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)
	idx, err := im.Load()
	if err != nil {
		return fmt.Errorf("load index: %w", err)
	}

	motes, err := readAllWithGlobal(mm)
	if err != nil {
		return fmt.Errorf("read motes: %w", err)
	}

	moteMap := make(map[string]*core.Mote, len(motes))
	for _, m := range motes {
		moteMap[m.ID] = m
	}

	// --cross-project: load motes from all sibling projects to validate cross-project refs.
	crossProject, _ := cmd.Flags().GetBool("cross-project")
	if crossProject {
		projectsRoot, _ := cmd.Flags().GetString("projects-root")
		if projectsRoot == "" {
			// Default: grandparent of .memory dir (e.g. ~/projects/ when root is ~/projects/myapp/.memory)
			projectsRoot = filepath.Dir(filepath.Dir(root))
		}
		extra, err := discoverProjectMotes(projectsRoot, root)
		if err != nil {
			fmt.Fprintln(os.Stderr, format.Warn(fmt.Sprintf("warning: cross-project scan: %v", err)))
		}
		for _, m := range extra {
			if _, exists := moteMap[m.ID]; !exists {
				moteMap[m.ID] = m
			}
		}
	}

	issues := runDoctorChecks(mm, im, idx, moteMap, cfg)
	advisories := runDoctorAdvisories(idx, moteMap, cfg)
	advisories = append(advisories, runDoctorProviderAdvisories(cfg)...)

	// STORY-HOOKINST-001: detect drift in mote-managed git hooks. When --fix
	// is set and drift is present, repair it in-place by re-invoking the
	// install path (which never touches user-authored hooks).
	cwd, _ := os.Getwd()
	fix, _ := cmd.Flags().GetBool("fix")
	verbose, _ := cmd.Flags().GetBool("verbose")
	driftIssues, fixedPaths := runGithookDriftCheck(cwd, fix)
	for _, p := range fixedPaths {
		if jsonOut {
			fmt.Fprintln(os.Stderr, format.Pass(fmt.Sprintf("Fixed git-hook drift: %s", p)))
			continue
		}
		fmt.Println(format.Pass(fmt.Sprintf("Fixed git-hook drift: %s", p)))
	}
	issues = append(issues, driftIssues...)

	// STORY-DIVRG-001: instruction-doc reconciliation. Compare H2 sections
	// declared in .memory/config.yaml across CLAUDE.md/AGENTS.md/CODEX.md/
	// GEMINI.md. Honors the <!-- mote-doctor-divergence: ok --> marker.
	// --verbose status lines go to stdout, so they are skipped in --json mode.
	docIssues := runInstructionDocsCheck(cwd, cfg.Doctor.InstructionDocs, fix, verbose && !jsonOut)
	issues = append(issues, docIssues...)

	for i := range issues {
		issues[i].Severity = doctorSeverity(issues[i].Category)
	}
	exitCode := doctorExitCode(issues, strict)

	if jsonOut {
		data, err := renderDoctorJSON(buildDoctorOutput(issues, advisories, strict))
		if err != nil {
			return fmt.Errorf("marshal json: %w", err)
		}
		fmt.Println(string(data))
		if exitCode != 0 {
			os.Exit(exitCode)
		}
		return nil
	}

	// Split findings by severity. cross_project_ref advisories get a compact
	// grouped summary below instead of one row each.
	var errorIssues, advisoryIssues, crossRefs []doctorIssue
	for _, iss := range issues {
		switch {
		case iss.Category == "cross_project_ref":
			crossRefs = append(crossRefs, iss)
		case iss.Severity == severityError:
			errorIssues = append(errorIssues, iss)
		case iss.Severity == severityAdvisory:
			advisoryIssues = append(advisoryIssues, iss)
		}
	}

	if len(issues) == 0 {
		fmt.Println(format.Pass("No issues found. Graph is healthy."))
	} else {
		if len(errorIssues) > 0 {
			fmt.Println("ERRORS (integrity failures, exit 1):")
			printDoctorTable(errorIssues)
			fmt.Println()
			fmt.Println(format.Fail(fmt.Sprintf("%d error(s) found.", len(errorIssues))))
		} else {
			fmt.Println(format.Pass("No integrity errors found."))
		}

		if len(advisoryIssues) > 0 {
			fmt.Println()
			if strict {
				fmt.Println("ADVISORIES (housekeeping, fail under --strict):")
			} else {
				fmt.Println("ADVISORIES (housekeeping, do not affect exit code; --strict to fail on them):")
			}
			printDoctorTable(advisoryIssues)
			fmt.Println()
			fmt.Println(format.Warn(fmt.Sprintf("%d advisory finding(s).", len(advisoryIssues))))
		}

		if len(crossRefs) > 0 {
			// Show a compact summary grouped by target project prefix.
			sourceMotes := map[string]bool{}
			targetPrefixCounts := map[string]int{}
			for _, iss := range crossRefs {
				sourceMotes[iss.MoteID] = true
				// Detail format: "<linkType> target <targetID> is in another project..."
				fields := strings.Fields(iss.Detail)
				for i, f := range fields {
					if f == "target" && i+1 < len(fields) {
						if p := extractMotePrefix(fields[i+1]); p != "" {
							targetPrefixCounts[p]++
						}
						break
					}
				}
			}
			prefixes := make([]string, 0, len(targetPrefixCounts))
			for p := range targetPrefixCounts {
				prefixes = append(prefixes, p)
			}
			sort.Strings(prefixes)
			fmt.Printf("\n%d cross-project reference(s) in %d mote(s) (advisory):\n", len(crossRefs), len(sourceMotes))
			for _, p := range prefixes {
				fmt.Printf("  %s: %d ref(s)\n", p, targetPrefixCounts[p])
			}
			fmt.Println("  Run `mote doctor --cross-project` to validate these references.")
		}
	}

	if len(advisories) > 0 {
		fmt.Println()
		for _, w := range advisories {
			fmt.Println(format.Warn(fmt.Sprintf("⚠ %s", w)))
		}
	}

	if exitCode != 0 {
		os.Exit(exitCode)
	}
	return nil
}

// runGithookDriftCheck classifies mote-managed git hooks at cwd. Returns
// drift issues for any hook that has drifted from the binary-embedded
// template, plus (when fix is set) the paths of files just repaired. Files
// repaired in the same call do NOT appear in the returned issues slice.
//
// Not-a-git-repo is treated as silent (no findings) — `mote doctor` runs in
// many contexts where git is irrelevant. User-authored hooks (conflict)
// are also silent here; doctor's job is to surface mote-owned drift, not
// to second-guess the developer's own scripts.
func runGithookDriftCheck(cwd string, fix bool) ([]doctorIssue, []string) {
	report, err := githooks.Install(cwd, githooks.InstallOpts{DryRun: true})
	if errors.Is(err, githooks.ErrNotGitRepo) {
		return nil, nil
	}
	if err != nil && !errors.Is(err, githooks.ErrConflict) {
		// I/O or template-load failure — surface as a finding so it's not lost.
		return []doctorIssue{{
			Category: "git_hook_check",
			MoteID:   "-",
			Detail:   fmt.Sprintf("could not classify git hooks: %v", err),
		}}, nil
	}

	var drifted []string
	for _, ev := range report.Events {
		if ev.Action == githooks.ActionUpdate {
			drifted = append(drifted, ev.Path)
		}
	}
	if len(drifted) == 0 {
		return nil, nil
	}

	if fix {
		// Repair drifted hooks. Force is intentionally false: drift on
		// mote-managed files does not need force (the sentinel already
		// declares mote owns them), and we never want --fix to clobber
		// a genuine user-authored hook.
		_, fixErr := githooks.Install(cwd, githooks.InstallOpts{})
		if fixErr != nil && !errors.Is(fixErr, githooks.ErrConflict) {
			return []doctorIssue{{
				Category: "git_hook_fix",
				MoteID:   "-",
				Detail:   fmt.Sprintf("repair failed: %v", fixErr),
			}}, nil
		}
		return nil, drifted
	}

	out := make([]doctorIssue, 0, len(drifted))
	for _, p := range drifted {
		out = append(out, doctorIssue{
			Category: "git_hook_drift",
			MoteID:   "-",
			Detail:   fmt.Sprintf("%s drifted from embedded template (run `mote doctor --fix` or `mote githooks install`)", p),
		})
	}
	return out, nil
}

// runInstructionDocsCheck runs the STORY-DIVRG-001 reconciliation check.
// When fix is true, drift is repaired in place first and the check is re-run
// against the post-fix state; any remaining drift (e.g., marked sections
// that fix intentionally skipped) is reported. Verbose prints per-section
// status lines (Scenarios 2, 3, 5, 6).
func runInstructionDocsCheck(root string, cfg core.InstructionDocsConfig, fix, verbose bool) []doctorIssue {
	if fix {
		fixVerbose, err := doctor.FixInstructionDocs(root, cfg)
		if err != nil && !errors.Is(err, doctor.ErrSkipped) {
			return []doctorIssue{{
				Category: "instruction_doc_fix",
				MoteID:   "-",
				Detail:   err.Error(),
			}}
		}
		if verbose {
			for _, line := range fixVerbose {
				fmt.Println(format.Pass("instruction_doc: " + line))
			}
		}
	}
	checkVerbose, err := doctor.CheckInstructionDocs(root, cfg)
	if errors.Is(err, doctor.ErrSkipped) {
		if verbose {
			fmt.Println("instruction-doc reconciliation: not configured (see docs/UI_PHILOSOPHY.md)")
		}
		return nil
	}
	if verbose {
		for _, line := range checkVerbose {
			fmt.Println("instruction_doc: " + line)
		}
	}
	if err == nil {
		return nil
	}
	// Convert each *DriftError / *MissingSectionError into a doctorIssue.
	// errors.Join exposes its wrapped errors via Unwrap() []error; if the
	// returned error isn't a join, treat it as a single finding.
	type unwrapper interface{ Unwrap() []error }
	var leaves []error
	if u, ok := err.(unwrapper); ok {
		leaves = u.Unwrap()
	} else {
		leaves = []error{err}
	}
	var issues []doctorIssue
	for _, leaf := range leaves {
		// Drift errors and missing-section errors get the multi-line block
		// on stderr so the user can read it cleanly (Scenario 4).
		fmt.Fprintln(os.Stderr, leaf.Error())
		var drift *doctor.DriftError
		var missing *doctor.MissingSectionError
		var unsafePath *doctor.UnsafePathError
		switch {
		case errors.As(leaf, &unsafePath):
			issues = append(issues, doctorIssue{Category: "unsafe_path", MoteID: "-", Detail: unsafePath.Error()})
		case errors.As(leaf, &drift):
			issues = append(issues, doctorIssue{
				Category: "instruction_doc_drift",
				MoteID:   "-",
				Detail:   fmt.Sprintf("%s diverged from %s: %s", drift.Section, drift.AuthoritativeFile, strings.Join(drift.DivergedFiles, ", ")),
			})
		case errors.As(leaf, &missing):
			issues = append(issues, doctorIssue{
				Category: "instruction_doc_drift",
				MoteID:   "-",
				Detail:   fmt.Sprintf("%s present in %s, missing from %s", missing.Section, missing.AuthoritativeFile, strings.Join(missing.MissingFrom, ", ")),
			})
		default:
			issues = append(issues, doctorIssue{
				Category: "instruction_doc_drift",
				MoteID:   "-",
				Detail:   leaf.Error(),
			})
		}
	}
	return issues
}

func runDoctorChecks(mm *core.MoteManager, im *core.IndexManager, idx *core.EdgeIndex, moteMap map[string]*core.Mote, cfg *core.Config) []doctorIssue {
	var issues []doctorIssue

	// Build the set of project prefixes present in the loaded moteMap.
	// A broken link whose target prefix is absent from this set is a cross-project
	// reference — valid from its origin project but not resolvable in the current context.
	knownPrefixes := make(map[string]bool, 4)
	for id := range moteMap {
		if p := extractMotePrefix(id); p != "" {
			knownPrefixes[p] = true
		}
	}

	// crossRefSeen records (source|target) pairs already reported as
	// cross_project_ref so the edge-index pass does not duplicate them.
	crossRefSeen := map[string]bool{}

	// Collect motes as a slice for ordered iteration
	var motes []*core.Mote
	for _, m := range moteMap {
		motes = append(motes, m)
	}

	for _, m := range motes {
		// Broken links in frontmatter fields
		allLinks := collectAllLinks(m)
		for linkType, targets := range allLinks {
			for _, target := range targets {
				if _, ok := moteMap[target]; !ok {
					prefix := extractMotePrefix(target)
					if mm.GlobalMoteFileExists(target) {
						// Present in the global store but filtered out of the
						// loaded set (deprecated/archived/context): not broken.
						issues = append(issues, doctorIssue{
							Category: "retired_global_link",
							MoteID:   m.ID,
							Detail:   fmt.Sprintf("%s target %s is a retired global mote (deprecated, archived or context)", linkType, target),
						})
					} else if prefix != "" && !knownPrefixes[prefix] {
						// Target belongs to a project not loaded in this context.
						// Report as advisory rather than an integrity error.
						crossRefSeen[m.ID+"|"+target] = true
						issues = append(issues, doctorIssue{
							Category: "cross_project_ref",
							MoteID:   m.ID,
							Detail:   fmt.Sprintf("%s target %s is in another project (run --cross-project to validate)", linkType, target),
						})
					} else {
						issues = append(issues, doctorIssue{
							Category: "broken_link",
							MoteID:   m.ID,
							Detail:   fmt.Sprintf("%s target %s does not exist", linkType, target),
						})
					}
				}
			}
		}

		// Isolated motes (no edges in or out)
		if !idx.HasEdges(m.ID) {
			issues = append(issues, doctorIssue{
				Category: "isolated",
				MoteID:   m.ID,
				Detail:   "no incoming or outgoing edges",
			})
		}

		// Deprecated blockers: live motes depending on deprecated motes
		if core.IsLive(m.Status) {
			for _, depID := range m.DependsOn {
				if dep, ok := moteMap[depID]; ok && dep.Status == "deprecated" {
					issues = append(issues, doctorIssue{
						Category: "deprecated_dep",
						MoteID:   m.ID,
						Detail:   fmt.Sprintf("depends_on deprecated mote %s", depID),
					})
				}
			}
		}

		// Stale motes: live with last_accessed > threshold days or nil
		stalenessThreshold := cfg.Dream.PreScan.StalenessThresholdDays
		if stalenessThreshold <= 0 {
			stalenessThreshold = 180
		}
		if core.IsLive(m.Status) {
			if m.LastAccessed == nil {
				issues = append(issues, doctorIssue{
					Category: "stale",
					MoteID:   m.ID,
					Detail:   "never accessed",
				})
			} else if time.Since(*m.LastAccessed).Hours()/24 > float64(stalenessThreshold) {
				days := int(time.Since(*m.LastAccessed).Hours() / 24)
				issues = append(issues, doctorIssue{
					Category: "stale",
					MoteID:   m.ID,
					Detail:   fmt.Sprintf("last accessed %d days ago", days),
				})
			}
		}
	}

	// Test/scratch motes: live motes with test-like titles
	testPrefixes := []string{"test ", "access test", "tag test", "scratch "}
	for _, m := range motes {
		if !core.IsLive(m.Status) {
			continue
		}
		lower := strings.ToLower(m.Title)
		for _, prefix := range testPrefixes {
			if strings.HasPrefix(lower, prefix) {
				issues = append(issues, doctorIssue{
					Category: "test_mote",
					MoteID:   m.ID,
					Detail:   fmt.Sprintf("possible test/scratch mote still active: %q", m.Title),
				})
				break
			}
		}
	}

	// Active contradictions: pairs of active motes linked by contradicts
	type pair struct{ a, b string }
	seen := make(map[pair]bool)
	for _, m := range motes {
		if m.Status == "deprecated" || m.Status == "archived" {
			continue
		}
		for _, cID := range m.Contradicts {
			other, ok := moteMap[cID]
			if !ok || other.Status == "deprecated" || other.Status == "archived" {
				continue
			}
			p := pair{m.ID, cID}
			pr := pair{cID, m.ID}
			if !seen[p] && !seen[pr] {
				seen[p] = true
				issues = append(issues, doctorIssue{
					Category: "contradiction",
					MoteID:   m.ID,
					Detail:   fmt.Sprintf("%s <-> %s unresolved conflict", m.ID, cID),
				})
			}
		}
	}

	// Overloaded tags
	tagOverloadThreshold := cfg.Dream.PreScan.TagOverloadThreshold
	if tagOverloadThreshold <= 0 {
		tagOverloadThreshold = 15
	}
	for tag, count := range idx.TagStats {
		if count > tagOverloadThreshold {
			issues = append(issues, doctorIssue{
				Category: "overloaded_tag",
				MoteID:   "tag:" + tag,
				Detail:   fmt.Sprintf("%d motes (consider splitting)", count),
			})
		}
	}

	// Orphaned edges: edges pointing to motes not in the active graph.
	// concept_ref edges point to semantic concept terms, not mote IDs — skip them.
	trashedSet := make(map[string]bool)
	if trashed, err := mm.ListTrash(); err == nil {
		for _, m := range trashed {
			trashedSet[m.ID] = true
		}
	}
	// A target that lives in the global store is not orphaned, and neither is
	// one whose project prefix is not loaded (it is a cross-project reference,
	// the same advisory the frontmatter path above emits). Global IDs are
	// loaded lazily, only when an edge endpoint is unresolved.
	var globalIDs map[string]bool
	inGlobal := func(id string) bool {
		if globalIDs == nil {
			globalIDs = map[string]bool{}
			for _, gm := range mm.ReadGlobalMotes() {
				globalIDs[gm.ID] = true
			}
		}
		return globalIDs[id]
	}
	for _, e := range idx.Edges {
		if e.EdgeType == "concept_ref" {
			continue
		}
		for _, id := range []string{e.Source, e.Target} {
			if _, ok := moteMap[id]; ok {
				continue
			}
			if inGlobal(id) || mm.GlobalMoteFileExists(id) {
				continue
			}
			if prefix := extractMotePrefix(id); prefix != "" && !knownPrefixes[prefix] {
				// Skip if the frontmatter path already reported this link.
				// id is the unresolved endpoint; report from the other (local)
				// endpoint so inverse edges dedupe against the real link.
				local := e.Source
				if id == e.Source {
					local = e.Target
				}
				if !crossRefSeen[local+"|"+id] {
					crossRefSeen[local+"|"+id] = true
					issues = append(issues, doctorIssue{
						Category: "cross_project_ref",
						MoteID:   local,
						Detail:   fmt.Sprintf("%s target %s is in another project (run --cross-project to validate)", e.EdgeType, id),
					})
				}
				continue
			}
			detail := fmt.Sprintf("edge %s->%s (%s): %s", e.Source, e.Target, e.EdgeType, id)
			if trashedSet[id] {
				detail += " is in trash"
			} else {
				detail += " not found"
			}
			detail += " (run: mote index rebuild)"
			issues = append(issues, doctorIssue{
				Category: "orphaned_edge",
				MoteID:   e.Source + "->" + e.Target,
				Detail:   detail,
			})
		}
	}

	// Circular dependency detection
	for _, cycle := range detectDependsCycles(idx) {
		issues = append(issues, doctorIssue{
			Category: "circular_dep",
			MoteID:   cycle[0],
			Detail:   strings.Join(cycle, " -> ") + " -> " + cycle[0],
		})
	}

	// Bloat detection: high inflow with zero outflow over 30d
	if len(motes) >= 20 {
		fs := computeFlowStats(motes)
		if fs.Created30d >= 15 && fs.Deprecated30d == 0 {
			issues = append(issues, doctorIssue{
				Category: "bloat",
				MoteID:   "(graph)",
				Detail: fmt.Sprintf(
					"%d motes created in 30d with 0 deprecated. Run `mote ls --stale` or `mote dream`.",
					fs.Created30d,
				),
			})
		}
	}

	// STORY-JSCHEMA-001 Scenario 8: detect drift between the compile-time
	// registry of JSON shapes (internal/jsonenv.RegisteredShapes) and what
	// docs/JSON_SCHEMA.md actually documents. Missing docs → one finding;
	// individual missing shape names → one finding each. Both are integrity
	// errors that push doctor's exit code to 1.
	// Only meaningful inside the motes source tree; consumer projects have no
	// docs/JSON_SCHEMA.md of their own, so the check is skipped there.
	if isMotesSourceTree(".") {
		issues = append(issues, jsonSchemaDocDrift(jsonSchemaDocPath(), jsonenv.RegisteredShapes())...)
	}

	return issues
}

// isMotesSourceTree reports whether dir is the root of the motes source
// checkout: go.mod declares `module motes` and internal/jsonenv exists.
func isMotesSourceTree(dir string) bool {
	body, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false
	}
	isMotes := false
	for _, line := range strings.Split(string(body), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "module" && f[1] == "motes" {
			isMotes = true
			break
		}
	}
	if !isMotes {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "internal", "jsonenv"))
	return err == nil && info.IsDir()
}

// jsonSchemaDocPath resolves docs/JSON_SCHEMA.md relative to the current
// working directory. Doctor is typically invoked from a project root, so a
// simple relative path is sufficient — we don't try to walk up to a repo root
// because the file lives in the consumer's own checkout, not in .memory/.
func jsonSchemaDocPath() string {
	return filepath.Join("docs", "JSON_SCHEMA.md")
}

// jsonSchemaDocDrift returns findings when registered shapes are missing from
// the JSON schema docs file. Exposed so cmd_doctor_schema_test.go can drive it
// against arbitrary inputs without needing a real working directory.
func jsonSchemaDocDrift(docPath string, shapes []string) []doctorIssue {
	body, err := os.ReadFile(docPath)
	if err != nil {
		if os.IsNotExist(err) {
			return []doctorIssue{{
				Category: "json_schema_doc_missing",
				MoteID:   docPath,
				Detail:   "docs/JSON_SCHEMA.md is missing; every shape in internal/jsonenv.RegisteredShapes() must be documented there",
			}}
		}
		// Unreadable doc file — surface as a finding so it doesn't pass silently.
		return []doctorIssue{{
			Category: "json_schema_doc_missing",
			MoteID:   docPath,
			Detail:   fmt.Sprintf("cannot read %s: %v", docPath, err),
		}}
	}
	doc := string(body)
	var out []doctorIssue
	for _, shape := range shapes {
		if !strings.Contains(doc, shape) {
			out = append(out, doctorIssue{
				Category: "undocumented_json_shape",
				MoteID:   shape,
				Detail:   fmt.Sprintf("%q is registered in internal/jsonenv but not mentioned in %s", shape, docPath),
			})
		}
	}
	return out
}

// detectDependsCycles finds cycles in depends_on edges using three-color DFS.
// Returns deduplicated cycles, each normalized by rotation to smallest ID.
func detectDependsCycles(idx *core.EdgeIndex) [][]string {
	// Build adjacency list from depends_on edges only
	adj := make(map[string][]string)
	nodes := make(map[string]bool)
	for _, e := range idx.Edges {
		if e.EdgeType != "depends_on" {
			continue
		}
		adj[e.Source] = append(adj[e.Source], e.Target)
		nodes[e.Source] = true
		nodes[e.Target] = true
	}

	const (
		white = 0 // unvisited
		gray  = 1 // in current DFS path
		black = 2 // fully processed
	)

	color := make(map[string]int)
	parent := make(map[string]string)
	var cycles [][]string
	seen := make(map[string]bool) // normalized cycle keys for dedup

	var dfs func(node string)
	dfs = func(node string) {
		color[node] = gray
		for _, next := range adj[node] {
			switch color[next] {
			case white:
				parent[next] = node
				dfs(next)
			case gray:
				// Back edge found — reconstruct cycle
				cycle := []string{next}
				cur := node
				for cur != next {
					cycle = append(cycle, cur)
					cur = parent[cur]
				}
				// Reverse so cycle reads in dependency order
				for i, j := 0, len(cycle)-1; i < j; i, j = i+1, j-1 {
					cycle[i], cycle[j] = cycle[j], cycle[i]
				}
				// Normalize: rotate so smallest ID is first
				cycle = normalizeCycle(cycle)
				key := strings.Join(cycle, "|")
				if !seen[key] {
					seen[key] = true
					cycles = append(cycles, cycle)
				}
			}
			// black: already fully processed, skip (diamond dep is safe)
		}
		color[node] = black
	}

	// Sort nodes for deterministic output
	sortedNodes := make([]string, 0, len(nodes))
	for n := range nodes {
		sortedNodes = append(sortedNodes, n)
	}
	sort.Strings(sortedNodes)

	for _, n := range sortedNodes {
		if color[n] == white {
			dfs(n)
		}
	}

	return cycles
}

// normalizeCycle rotates a cycle so the smallest ID is first.
func normalizeCycle(cycle []string) []string {
	if len(cycle) == 0 {
		return cycle
	}
	minIdx := 0
	for i, id := range cycle {
		if id < cycle[minIdx] {
			minIdx = i
		}
	}
	if minIdx == 0 {
		return cycle
	}
	rotated := make([]string, len(cycle))
	copy(rotated, cycle[minIdx:])
	copy(rotated[len(cycle)-minIdx:], cycle[:minIdx])
	return rotated
}

func collectAllLinks(m *core.Mote) map[string][]string {
	links := map[string][]string{}
	if len(m.DependsOn) > 0 {
		links["depends_on"] = m.DependsOn
	}
	if len(m.Blocks) > 0 {
		links["blocks"] = m.Blocks
	}
	if len(m.RelatesTo) > 0 {
		links["relates_to"] = m.RelatesTo
	}
	if len(m.BuildsOn) > 0 {
		links["builds_on"] = m.BuildsOn
	}
	if len(m.Contradicts) > 0 {
		links["contradicts"] = m.Contradicts
	}
	if len(m.Supersedes) > 0 {
		links["supersedes"] = m.Supersedes
	}
	if len(m.CausedBy) > 0 {
		links["caused_by"] = m.CausedBy
	}
	if len(m.InformedBy) > 0 {
		links["informed_by"] = m.InformedBy
	}
	if len(m.DiscoveredFrom) > 0 {
		links["discovered_from"] = m.DiscoveredFrom
	}
	return links
}

// runDoctorAdvisories returns advisory warnings about graph complexity.
// These are structural notices — not integrity failures — and do not affect exit code.
func runDoctorAdvisories(idx *core.EdgeIndex, moteMap map[string]*core.Mote, cfg *core.Config) []string {
	if len(moteMap) == 0 {
		return nil
	}
	advisories := runDoctorSignalAdvisories(cfg)
	advisories = append(advisories, runDoctorBM25Advisories()...)

	maxAvgLinks := cfg.Doctor.MaxAvgLinks
	if maxAvgLinks <= 0 {
		maxAvgLinks = 8.0
	}
	maxChainDepth := cfg.Doctor.MaxChainDepth
	if maxChainDepth <= 0 {
		maxChainDepth = 10
	}
	singletonPct := cfg.Doctor.SingletonPct
	if singletonPct <= 0 {
		singletonPct = 50.0
	}

	// Check 1: average link density
	avgLinks := float64(len(idx.Edges)) / float64(len(moteMap))
	if avgLinks > maxAvgLinks {
		advisories = append(advisories, fmt.Sprintf(
			"High link density: avg %.1f links/mote (threshold: %.0f). Dense graphs slow traversal and dilute edge bonuses. Consider whether all links are meaningful.",
			avgLinks, maxAvgLinks))
	}

	// Check 2: deep dependency chains
	depth := maxDependsOnDepth(idx)
	if depth > maxChainDepth {
		advisories = append(advisories, fmt.Sprintf(
			"Deep dependency chain: max depth %d (threshold: %d). Deep chains complicate planning view and slow traversal.",
			depth, maxChainDepth))
	}

	// Check 3: tag fragmentation
	if len(idx.TagStats) > 0 {
		singletons := 0
		for _, count := range idx.TagStats {
			if count == 1 {
				singletons++
			}
		}
		pct := float64(singletons) / float64(len(idx.TagStats)) * 100
		if pct > singletonPct {
			advisories = append(advisories, fmt.Sprintf(
				"Tag fragmentation: %.0f%% of tags used by only one mote (%d/%d). Singleton tags don't improve retrieval. Consider consolidating.",
				pct, singletons, len(idx.TagStats)))
		}
	}

	return advisories
}

// runDoctorProviderAdvisories returns config-level warnings about the dream
// LLM provider configuration. These are non-fatal — they alert the user to
// likely-broken setups before the next dream run discovers them at runtime.
//
// All checks are local: no network calls, no shell-outs. The intent is that
// running `mote doctor` on a fresh machine flags the obvious mistakes (forgot
// to set OPENAI_API_KEY, didn't fill in gcp_project) without depending on
// internet access.
func runDoctorProviderAdvisories(cfg *core.Config) []string {
	var advisories []string
	for _, stage := range []struct {
		name  string
		entry core.ProviderEntry
	}{
		{"batch", cfg.Dream.Provider.Batch},
		{"reconciliation", cfg.Dream.Provider.Reconciliation},
	} {
		advisories = append(advisories, providerStageAdvisories(stage.name, stage.entry)...)
	}
	if w := cfg.Dream.Provider.Writer; w != nil {
		advisories = append(advisories, providerStageAdvisories("writer", *w)...)
	}
	return advisories
}

func providerStageAdvisories(stage string, entry core.ProviderEntry) []string {
	var out []string
	prefix := "dream.provider." + stage
	switch entry.Backend {
	case "", "claude-cli":
		// claude-cli takes its credentials from the claude binary itself; the
		// auth field is decorative. Nothing to advise on.
	case "codex-cli":
		if _, err := exec.LookPath("codex"); err != nil {
			out = append(out, fmt.Sprintf(
				"%s.backend=%q but the codex CLI is not on PATH; install it from https://developers.openai.com/codex and run `codex login`.",
				prefix, entry.Backend))
		}
	case "gemini-cli":
		if _, err := exec.LookPath("gemini"); err != nil {
			out = append(out, fmt.Sprintf(
				"%s.backend=%q but the gemini CLI is not on PATH; install it from https://geminicli.com and run it once to authenticate.",
				prefix, entry.Backend))
		}
	case "local":
		model := entry.Model
		if model == "" {
			model = localmodel.DefaultModel
		}
		if store, err := localmodel.DefaultStore(); err == nil && !store.Installed(model) {
			out = append(out, fmt.Sprintf("%s.backend=local but %s is not downloaded; run `mote model pull %s`.", prefix, model, model))
		}
	case "openai":
		if entry.Auth == "" && entry.Options["base_url"] == "" {
			out = append(out, fmt.Sprintf(
				"%s.auth is empty; set it to the env var holding your OpenAI key (e.g. OPENAI_API_KEY).", prefix))
		} else if looksLikeProviderEnvVar(entry.Auth) && os.Getenv(entry.Auth) == "" {
			out = append(out, fmt.Sprintf(
				"%s.auth=%q but $%s is not set; export it before running mote dream.",
				prefix, entry.Auth, entry.Auth))
		}
		if entry.Model == "" {
			out = append(out, fmt.Sprintf("%s.model is empty; set it to an OpenAI model id (e.g. gpt-4o).", prefix))
		}
	case "gemini":
		if entry.Auth != "vertex-ai" {
			out = append(out, fmt.Sprintf(
				"%s.auth=%q is not supported; only %q (Vertex AI ADC) works for the gemini backend in this release.",
				prefix, entry.Auth, "vertex-ai"))
		}
		if entry.Options["gcp_project"] == "" {
			out = append(out, fmt.Sprintf("%s.options.gcp_project is required for the gemini backend.", prefix))
		}
		if entry.Model == "" {
			out = append(out, fmt.Sprintf("%s.model is empty; set it to a Gemini model id (e.g. gemini-2.5-flash).", prefix))
		}
	default:
		// Unknown backends are blocked at config-load time, but emit an advisory
		// in case a user is staring at `mote doctor` output mid-edit.
		out = append(out, fmt.Sprintf(
			"%s.backend=%q is not recognized (valid: claude-cli, openai, gemini, codex-cli, gemini-cli, local).",
			prefix, entry.Backend))
	}
	return out
}

// looksLikeProviderEnvVar mirrors the heuristic in internal/dream/auth.go's
// looksLikeEnvVarName. Duplicated here rather than exported because the
// detection rule is intentionally narrow and may diverge later (e.g. if doctor
// wants to be stricter than runtime).
func looksLikeProviderEnvVar(s string) bool {
	if s == "" {
		return false
	}
	hasUnderscore := false
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_':
			hasUnderscore = true
		default:
			return false
		}
	}
	return hasUnderscore
}

// maxDependsOnDepth returns the maximum depth of any depends_on chain in the graph.
// Uses BFS from root nodes (no incoming depends_on edges) to find the longest path.
func maxDependsOnDepth(idx *core.EdgeIndex) int {
	// Build adjacency list and track nodes with incoming depends_on edges
	adj := make(map[string][]string)
	hasIncoming := make(map[string]bool)
	allNodes := make(map[string]bool)

	for _, e := range idx.Edges {
		if e.EdgeType != "depends_on" {
			continue
		}
		adj[e.Source] = append(adj[e.Source], e.Target)
		hasIncoming[e.Target] = true
		allNodes[e.Source] = true
		allNodes[e.Target] = true
	}

	if len(allNodes) == 0 {
		return 0
	}

	// BFS from each root node (no incoming depends_on edge)
	maxDepth := 0
	for node := range allNodes {
		if hasIncoming[node] {
			continue
		}
		// BFS tracking depth
		type item struct {
			id    string
			depth int
		}
		visited := map[string]bool{node: true}
		queue := []item{{node, 0}}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if cur.depth > maxDepth {
				maxDepth = cur.depth
			}
			for _, next := range adj[cur.id] {
				if !visited[next] {
					visited[next] = true
					queue = append(queue, item{next, cur.depth + 1})
				}
			}
		}
	}
	return maxDepth
}
