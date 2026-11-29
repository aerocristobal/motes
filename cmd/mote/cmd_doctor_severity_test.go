// SPDX-License-Identifier: MIT
//
// STORY-DOC-001 — doctor fails only on integrity errors. Pure severity /
// exit-code tests plus binary-level acceptance tests that run the built
// `mote` against a throwaway project.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motes/internal/core"
	"motes/internal/jsonenv"
)

// ---------------------------------------------------------------- pure unit

func TestDoctorSeverity_ByCategory(t *testing.T) {
	cases := map[string]string{
		"broken_link":             "error",
		"circular_dep":            "error",
		"orphaned_edge":           "error",
		"unsafe_path":             "error",
		"git_hook_drift":          "error",
		"instruction_doc_drift":   "error",
		"undocumented_json_shape": "error",
		"json_schema_doc_missing": "error",
		"stale":                   "advisory",
		"isolated":                "advisory",
		"overloaded_tag":          "advisory",
		"bloat":                   "advisory",
		"contradiction":           "advisory",
		"deprecated_dep":          "advisory",
		"test_mote":               "advisory",
		"cross_project_ref":       "advisory",
		"git_hook_fix":            "error",
		"instruction_doc_fix":     "error",
		"git_hook_check":          "error",
		"brand_new_category":      "error", // unknown categories default to error
	}
	for cat, want := range cases {
		t.Run(cat, func(t *testing.T) {
			if got := doctorSeverity(cat); got != want {
				t.Errorf("doctorSeverity(%q) = %q, want %q", cat, got, want)
			}
		})
	}
}

func TestDoctorExitCode_CleanIsZero(t *testing.T) {
	for _, strict := range []bool{false, true} {
		if got := doctorExitCode(nil, strict); got != 0 {
			t.Errorf("clean, strict=%v: exit = %d, want 0", strict, got)
		}
	}
}

func TestDoctorExitCode_AdvisoryOnlyIsZero(t *testing.T) {
	issues := []doctorIssue{{Category: "stale"}, {Category: "isolated"}, {Category: "overloaded_tag"}, {Category: "bloat"}}
	if got := doctorExitCode(issues, false); got != 0 {
		t.Errorf("advisory-only exit = %d, want 0", got)
	}
}

func TestDoctorExitCode_ErrorIsOne(t *testing.T) {
	issues := []doctorIssue{{Category: "stale"}, {Category: "broken_link"}}
	for _, strict := range []bool{false, true} {
		if got := doctorExitCode(issues, strict); got != 1 {
			t.Errorf("error present, strict=%v: exit = %d, want 1", strict, got)
		}
	}
	if got := doctorExitCode([]doctorIssue{{Category: "mystery"}}, false); got != 1 {
		t.Errorf("unknown category exit = %d, want 1", got)
	}
}

func TestDoctorExitCode_StrictAdvisoryIsOne(t *testing.T) {
	issues := []doctorIssue{{Category: "stale"}}
	if got := doctorExitCode(issues, true); got != 1 {
		t.Errorf("strict + advisory exit = %d, want 1", got)
	}
	// Failure reports from --fix / hook classification are errors.
	for _, c := range []string{"git_hook_fix", "instruction_doc_fix", "git_hook_check", "unsafe_path"} {
		if got := doctorExitCode([]doctorIssue{{Category: c}}, false); got != 1 {
			t.Errorf("%s exit = %d, want 1", c, got)
		}
	}
}

// ------------------------------------------------- orphaned edge vs. global

func TestDoctorOrphanedEdge_GlobalTargetNotFlagged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MOTE_GLOBAL_ROOT", "") // resolve the global store from HOME

	root := filepath.Join(t.TempDir(), ".memory")
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)

	local, err := mm.Create("task", "Local task", core.CreateOpts{Local: true, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	global, err := mm.Create("lesson", "Shared lesson", core.CreateOpts{Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".motes", "nodes", global.ID+".md")); err != nil {
		t.Fatalf("expected lesson in the global store under HOME: %v", err)
	}
	if err := im.Rebuild([]*core.Mote{local}); err != nil {
		t.Fatal(err)
	}
	if err := im.AddEdge(core.Edge{Source: local.ID, Target: global.ID, EdgeType: "relates_to"}); err != nil {
		t.Fatal(err)
	}
	idx, err := im.Load()
	if err != nil {
		t.Fatal(err)
	}

	// The map deliberately holds only the local mote: the check itself must
	// consult the global store before flagging.
	moteMap := map[string]*core.Mote{local.ID: local}
	cfg, _ := core.LoadConfig(root)
	for _, iss := range runDoctorChecks(mm, im, idx, moteMap, cfg) {
		if iss.Category == "orphaned_edge" || iss.Category == "cross_project_ref" {
			t.Errorf("global link produced %s finding: %+v", iss.Category, iss)
		}
	}
}

func TestDoctorOrphanedEdge_UnloadedProjectIsAdvisoryNotError(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	seedMotes(t, root, []moteSpec{{Type: "task", Title: "Only"}})
	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)
	motes, _ := mm.ReadAllParallel()
	if err := im.AddEdge(core.Edge{Source: motes[0].ID, Target: "otherproj-Tabc123", EdgeType: "relates_to"}); err != nil {
		t.Fatal(err)
	}
	idx, _ := im.Load()
	cfg, _ := core.LoadConfig(root)
	var orphans, cross int
	for _, iss := range runDoctorChecks(mm, im, idx, map[string]*core.Mote{motes[0].ID: motes[0]}, cfg) {
		switch iss.Category {
		case "orphaned_edge":
			orphans++
		case "cross_project_ref":
			cross++
		}
	}
	if orphans != 0 || cross != 1 {
		t.Errorf("orphans=%d cross=%d, want 0 and 1", orphans, cross)
	}
}

// ------------------------------------------------------------ JSON (unit)

func TestDoctorJSON_ShapeAndSplit(t *testing.T) {
	issues := []doctorIssue{
		{Category: "broken_link", MoteID: "p-T1", Detail: "relates_to target p-T9 does not exist"},
		{Category: "stale", MoteID: "p-T2", Detail: "never accessed"},
	}
	data, err := renderDoctorJSON(buildDoctorOutput(issues, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Status   string `json:"status"`
		ExitCode int    `json:"exit_code"`
		Summary  struct {
			Errors, Advisories, Total int
		} `json:"summary"`
		Findings []map[string]string `json:"findings"`
		Warnings []string            `json:"warnings"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, data)
	}
	if got.Status != "fail" || got.ExitCode != 1 {
		t.Errorf("status/exit = %s/%d, want fail/1", got.Status, got.ExitCode)
	}
	if got.Summary.Errors != 1 || got.Summary.Advisories != 1 || got.Summary.Total != 2 {
		t.Errorf("summary = %+v", got.Summary)
	}
	if len(got.Findings) != 2 || got.Warnings == nil {
		t.Fatalf("findings=%d warnings=%v", len(got.Findings), got.Warnings)
	}
	for _, f := range got.Findings {
		for _, k := range []string{"severity", "category", "mote_id", "detail"} {
			if f[k] == "" {
				t.Errorf("finding %v missing %q", f, k)
			}
		}
	}
	if got.Findings[0]["severity"] != "error" || got.Findings[1]["severity"] != "advisory" {
		t.Errorf("severities: %v", got.Findings)
	}

	// Clean report: arrays are [] not null.
	clean, _ := renderDoctorJSON(buildDoctorOutput(nil, nil, false))
	if !bytes.Contains(clean, []byte(`"findings": []`)) || !bytes.Contains(clean, []byte(`"warnings": []`)) {
		t.Errorf("clean report should use empty arrays:\n%s", clean)
	}
}

func TestDoctorJSON_ShapeRegisteredAndDocumented(t *testing.T) {
	found := false
	for _, s := range jsonenv.RegisteredShapes() {
		if s == "doctor.report.v1" {
			found = true
		}
	}
	if !found {
		t.Fatal("doctor.report.v1 not registered in internal/jsonenv")
	}
	body, err := os.ReadFile(filepath.Join("..", "..", "docs", "JSON_SCHEMA.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "doctor.report.v1") {
		t.Error("doctor.report.v1 not documented in docs/JSON_SCHEMA.md")
	}
}

// ------------------------------------------- binary-level acceptance tests

type doctorFixture struct {
	dir    string
	root   string // .memory
	global string
	mm     *core.MoteManager
	im     *core.IndexManager
}

// newDoctorFixture builds a throwaway consumer project (no go.mod, no
// docs/JSON_SCHEMA.md) with an empty graph.
func newDoctorFixture(t *testing.T) *doctorFixture {
	t.Helper()
	dir := t.TempDir()
	f := &doctorFixture{dir: dir, root: filepath.Join(dir, ".memory"), global: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(f.root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := core.SaveConfig(f.root, core.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTE_GLOBAL_ROOT", f.global) // seeding writes must not touch a real store
	f.mm = core.NewMoteManager(f.root)
	f.im = core.NewIndexManager(f.root)
	return f
}

// add creates a recently-accessed local task.
func (f *doctorFixture) add(t *testing.T, title string, tags ...string) *core.Mote {
	t.Helper()
	m, err := f.mm.Create("task", title, core.CreateOpts{Local: true, Quiet: true, Tags: tags})
	if err != nil {
		t.Fatal(err)
	}
	f.touch(t, m.ID, time.Now())
	return m
}

func (f *doctorFixture) touch(t *testing.T, id string, at time.Time) {
	t.Helper()
	if err := f.mm.Update(id, core.UpdateOpts{LastAccessed: &at}); err != nil {
		t.Fatal(err)
	}
}

// finish rebuilds the index from the motes on disk, then adds index-only edges.
func (f *doctorFixture) finish(t *testing.T, edges ...core.Edge) {
	t.Helper()
	motes, err := f.mm.ReadAllParallel()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.im.Rebuild(motes); err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if err := f.im.AddEdge(e); err != nil {
			t.Fatal(err)
		}
	}
}

// addFrontmatterLink writes a relates_to link into a mote file without
// touching the index.
func (f *doctorFixture) addFrontmatterLink(t *testing.T, id, target string) {
	t.Helper()
	p := filepath.Join(f.root, "nodes", id+".md")
	m, err := core.ParseMote(p)
	if err != nil {
		t.Fatal(err)
	}
	m.RelatesTo = append(m.RelatesTo, target)
	out, err := core.SerializeMote(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// run executes the built binary: returns stdout, stderr and the exit code.
func (f *doctorFixture) run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	if testBinaryPath == "" {
		t.Skip("test binary not built")
	}
	cmd := exec.Command(testBinaryPath, append([]string{"doctor"}, args...)...)
	cmd.Dir = f.dir
	cmd.Env = append(os.Environ(), "MOTE_GLOBAL_ROOT="+f.global, "HOME="+f.dir, "NO_COLOR=1")
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("exec: %v", err)
		}
		code = ee.ExitCode()
	}
	return so.String(), se.String(), code
}

type doctorReport struct {
	Status   string `json:"status"`
	ExitCode int    `json:"exit_code"`
	Summary  struct {
		Errors, Advisories, Total int
	} `json:"summary"`
	Findings []struct {
		Severity string `json:"severity"`
		Category string `json:"category"`
		MoteID   string `json:"mote_id"`
		Detail   string `json:"detail"`
	} `json:"findings"`
}

func (f *doctorFixture) report(t *testing.T, args ...string) (doctorReport, int) {
	t.Helper()
	stdout, stderr, code := f.run(t, append([]string{"--json"}, args...)...)
	var r doctorReport
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatalf("stdout is not JSON: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	return r, code
}

func (r doctorReport) categories() map[string]int {
	m := map[string]int{}
	for _, f := range r.Findings {
		m[f.Category]++
	}
	return m
}

// healthyPair seeds two accessed motes: the "no findings" baseline once linked.
func (f *doctorFixture) healthyPair(t *testing.T) (*core.Mote, *core.Mote) {
	a := f.add(t, "Alpha")
	b := f.add(t, "Beta")
	return a, b
}

// Scenario Outline: A single finding sets the health-check outcome by its severity.
func TestDoctorOutline_SingleFindingSetsOutcome(t *testing.T) {
	rows := []struct {
		name     string
		category string
		wantExit int
		setup    func(t *testing.T, f *doctorFixture)
	}{
		{"broken link", "broken_link", 1, func(t *testing.T, f *doctorFixture) {
			a, b := f.healthyPair(t)
			f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})
			f.addFrontmatterLink(t, a.ID, extractMotePrefix(a.ID)+"-Tghost0001")
		}},
		{"circular dependency", "circular_dep", 1, func(t *testing.T, f *doctorFixture) {
			a, b := f.healthyPair(t)
			f.finish(t,
				core.Edge{Source: a.ID, Target: b.ID, EdgeType: "depends_on"},
				core.Edge{Source: b.ID, Target: a.ID, EdgeType: "depends_on"})
		}},
		{"link to a missing local memory", "orphaned_edge", 1, func(t *testing.T, f *doctorFixture) {
			a, b := f.healthyPair(t)
			f.finish(t,
				core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"},
				core.Edge{Source: a.ID, Target: extractMotePrefix(a.ID) + "-Tghost0002", EdgeType: "relates_to"})
		}},
		{"stale memory", "stale", 0, func(t *testing.T, f *doctorFixture) {
			a, b := f.healthyPair(t)
			f.touch(t, b.ID, time.Now().AddDate(0, 0, -400))
			f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})
		}},
		{"isolated memory", "isolated", 0, func(t *testing.T, f *doctorFixture) {
			a, b := f.healthyPair(t)
			f.add(t, "Loner")
			f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})
		}},
		{"overloaded tag", "overloaded_tag", 0, func(t *testing.T, f *doctorFixture) {
			cfg := core.DefaultConfig()
			cfg.Dream.PreScan.TagOverloadThreshold = 1
			if err := core.SaveConfig(f.root, cfg); err != nil {
				t.Fatal(err)
			}
			a := f.add(t, "Alpha", "crowded")
			b := f.add(t, "Beta", "crowded")
			f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})
		}},
		{"oversized memory", "bloat", 0, func(t *testing.T, f *doctorFixture) {
			var edges []core.Edge
			var prev *core.Mote
			for i := 0; i < 20; i++ {
				m := f.add(t, fmt.Sprintf("Mote number %d", i))
				if prev != nil {
					edges = append(edges, core.Edge{Source: prev.ID, Target: m.ID, EdgeType: "relates_to"})
				}
				prev = m
			}
			f.finish(t, edges...)
		}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			f := newDoctorFixture(t)
			row.setup(t, f)
			r, code := f.report(t)
			if r.Summary.Total == 0 || r.categories()[row.category] == 0 {
				t.Fatalf("expected a %s finding, got %v", row.category, r.categories())
			}
			if code != row.wantExit {
				t.Errorf("exit = %d, want %d (findings %v)", code, row.wantExit, r.categories())
			}
			if r.ExitCode != code {
				t.Errorf("report exit_code %d != process exit %d", r.ExitCode, code)
			}
			if row.wantExit == 0 && r.Summary.Errors != 0 {
				t.Errorf("advisory row produced errors: %v", r.categories())
			}
		})
	}
}

// Scenario 1: A project with no findings passes.
func TestDoctorScenario1_CleanProjectPasses(t *testing.T) {
	f := newDoctorFixture(t)
	a, b := f.healthyPair(t)
	f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})

	stdout, stderr, code := f.run(t)
	if code != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "No issues found") {
		t.Errorf("expected healthy message, got:\n%s", stdout)
	}
	if _, _, code := f.run(t, "--strict"); code != 0 {
		t.Errorf("clean project failed under --strict: exit %d", code)
	}
}

// Scenario 2: A link to a global memory is not reported as orphaned.
func TestDoctorScenario2_GlobalLinkNotOrphaned(t *testing.T) {
	f := newDoctorFixture(t)
	a, b := f.healthyPair(t)
	global, err := f.mm.Create("lesson", "Shared lesson", core.CreateOpts{Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	f.finish(t,
		core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"},
		core.Edge{Source: a.ID, Target: global.ID, EdgeType: "relates_to"})

	r, code := f.report(t)
	if n := r.categories()["orphaned_edge"]; n != 0 {
		t.Errorf("global link reported as orphaned_edge (%d): %+v", n, r.Findings)
	}
	if code != 0 {
		t.Errorf("exit = %d, findings %v", code, r.categories())
	}
}

// Scenario 3: The health check reports findings as structured data.
func TestDoctorScenario3_JSONOneErrorOneAdvisory(t *testing.T) {
	f := newDoctorFixture(t)
	a, b := f.healthyPair(t)
	f.touch(t, b.ID, time.Now().AddDate(0, 0, -400))
	f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})
	f.addFrontmatterLink(t, a.ID, extractMotePrefix(a.ID)+"-Tghost0003")

	r, code := f.report(t)
	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if r.Summary.Errors != 1 || r.Summary.Advisories != 1 || r.Summary.Total != 2 {
		t.Fatalf("summary = %+v, findings %+v", r.Summary, r.Findings)
	}
	for _, fd := range r.Findings {
		if fd.Category == "" || fd.MoteID == "" || fd.Detail == "" || fd.Severity == "" {
			t.Errorf("incomplete finding: %+v", fd)
		}
		switch fd.Category {
		case "broken_link":
			if fd.Severity != "error" || fd.MoteID != a.ID {
				t.Errorf("broken_link finding: %+v", fd)
			}
		case "stale":
			if fd.Severity != "advisory" || fd.MoteID != b.ID {
				t.Errorf("stale finding: %+v", fd)
			}
		default:
			t.Errorf("unexpected category %q", fd.Category)
		}
	}
}

// Scenario 4: Strict mode fails on advisories.
func TestDoctorScenario4_StrictFailsOnAdvisory(t *testing.T) {
	f := newDoctorFixture(t)
	a, b := f.healthyPair(t)
	f.touch(t, b.ID, time.Now().AddDate(0, 0, -400))
	f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})

	if _, _, code := f.run(t); code != 0 {
		t.Errorf("default mode exit = %d, want 0", code)
	}
	stdout, _, code := f.run(t, "--strict")
	if code != 1 {
		t.Errorf("--strict exit = %d, want 1", code)
	}
	if !strings.Contains(stdout, "ADVISORIES") {
		t.Errorf("human output should show an advisories section:\n%s", stdout)
	}
	r, code := f.report(t, "--strict")
	if code != 1 || r.Status != "fail" || r.categories()["stale"] != 1 {
		t.Errorf("--json --strict: code=%d status=%s findings=%+v", code, r.Status, r.Findings)
	}
}

// Human output keeps errors and advisories in separate sections.
func TestDoctorHumanOutput_SeparatesErrorsAndAdvisories(t *testing.T) {
	f := newDoctorFixture(t)
	a, b := f.healthyPair(t)
	f.touch(t, b.ID, time.Now().AddDate(0, 0, -400))
	f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})
	f.addFrontmatterLink(t, a.ID, extractMotePrefix(a.ID)+"-Tghost0004")

	stdout, _, code := f.run(t)
	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	ei, ai := strings.Index(stdout, "ERRORS"), strings.Index(stdout, "ADVISORIES")
	if ei < 0 || ai < 0 || ei > ai {
		t.Fatalf("expected ERRORS section before ADVISORIES:\n%s", stdout)
	}
	if !strings.Contains(stdout[ei:ai], "broken_link") || strings.Contains(stdout[ei:ai], "stale") {
		t.Errorf("errors section should hold only broken_link:\n%s", stdout[ei:ai])
	}
	if !strings.Contains(stdout[ai:], "stale") {
		t.Errorf("advisories section should hold stale:\n%s", stdout[ai:])
	}
}

func TestDoctorJSON_ConflictsWithPlain(t *testing.T) {
	f := newDoctorFixture(t)
	f.healthyPair(t)
	f.finish(t)
	if _, _, code := f.run(t, "--json", "--plain"); code != 2 {
		t.Errorf("--json --plain exit = %d, want 2", code)
	}
}

// A consumer project has no docs/JSON_SCHEMA.md; the schema checks must not run.
func TestDoctorSchemaCheck_SkippedInConsumerProject(t *testing.T) {
	f := newDoctorFixture(t)
	a, b := f.healthyPair(t)
	f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})
	stdout, stderr, code := f.run(t)
	if code != 0 {
		t.Fatalf("consumer project exit = %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestDoctorSchemaCheck_RunsInMotesSourceTree(t *testing.T) {
	f := newDoctorFixture(t)
	a, b := f.healthyPair(t)
	f.finish(t, core.Edge{Source: a.ID, Target: b.ID, EdgeType: "relates_to"})
	if err := os.WriteFile(filepath.Join(f.dir, "go.mod"), []byte("module motes\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "internal", "jsonenv"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, code := f.report(t)
	if code != 1 || r.categories()["json_schema_doc_missing"] != 1 {
		t.Errorf("code=%d findings=%v, want exit 1 with json_schema_doc_missing", code, r.categories())
	}
}

func TestIsMotesSourceTree(t *testing.T) {
	mk := func(gomod string, withDir bool) string {
		d := t.TempDir()
		if gomod != "" {
			if err := os.WriteFile(filepath.Join(d, "go.mod"), []byte(gomod), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if withDir {
			if err := os.MkdirAll(filepath.Join(d, "internal", "jsonenv"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	if !isMotesSourceTree(mk("module motes\n", true)) {
		t.Error("motes tree not detected")
	}
	if isMotesSourceTree(mk("module motes\n", false)) {
		t.Error("go.mod alone must not match")
	}
	if isMotesSourceTree(mk("module other\n", true)) {
		t.Error("other module must not match")
	}
	if isMotesSourceTree(mk("", true)) {
		t.Error("missing go.mod must not match")
	}
}

// STORY-HARD-003: an unsafe_path finding fails doctor.
func TestDoctorExitCode_UnsafePathFails(t *testing.T) {
	for _, strict := range []bool{false, true} {
		if got := doctorExitCode([]doctorIssue{{Category: "unsafe_path", MoteID: "-", Detail: "../x"}}, strict); got != 1 {
			t.Errorf("unsafe_path strict=%v exit = %d, want 1", strict, got)
		}
	}
}

// A frontmatter link to a deprecated global mote (hidden from the loaded set
// by the global intake filter) is an advisory, not a broken_link; a link to a
// mote that does not exist at all is still broken.
func TestDoctorChecks_RetiredGlobalLinkIsAdvisory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MOTE_GLOBAL_ROOT", "")

	root := filepath.Join(t.TempDir(), ".memory")
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)

	local, err := mm.Create("task", "Local task", core.CreateOpts{Local: true, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	retired, err := mm.Create("lesson", "Old lesson", core.CreateOpts{Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := mm.Update(retired.ID, core.UpdateOpts{Status: core.StringPtr("deprecated")}); err != nil {
		t.Fatal(err)
	}
	ghost := extractMotePrefix(local.ID) + "-Tnosuchmote"
	if err := mm.Update(local.ID, core.UpdateOpts{}); err != nil {
		t.Fatal(err)
	}
	local, err = mm.Read(local.ID)
	if err != nil {
		t.Fatal(err)
	}
	local.InformedBy = []string{retired.ID, ghost}
	data, err := core.SerializeMote(local)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.AtomicWrite(local.FilePath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := im.Rebuild([]*core.Mote{local}); err != nil {
		t.Fatal(err)
	}
	idx, _ := im.Load()
	cfg, _ := core.LoadConfig(root)

	var retiredN, brokenRetired, brokenGhost int
	for _, iss := range runDoctorChecks(mm, im, idx, map[string]*core.Mote{local.ID: local}, cfg) {
		switch {
		case iss.Category == "retired_global_link" && strings.Contains(iss.Detail, retired.ID):
			retiredN++
		case iss.Category == "broken_link" && strings.Contains(iss.Detail, retired.ID):
			brokenRetired++
		case iss.Category == "broken_link" && strings.Contains(iss.Detail, ghost):
			brokenGhost++
		}
	}
	if retiredN != 1 || brokenRetired != 0 || brokenGhost != 1 {
		t.Errorf("retired advisory=%d (want 1), broken retired=%d (want 0), broken ghost=%d (want 1)", retiredN, brokenRetired, brokenGhost)
	}
	if doctorSeverity("retired_global_link") != severityAdvisory {
		t.Error("retired_global_link must be an advisory")
	}
}
