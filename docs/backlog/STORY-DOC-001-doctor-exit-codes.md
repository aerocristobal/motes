# STORY-DOC-001 — Doctor fails only on integrity errors

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-DOC-001` |
| **Epic / Feature** | Health-check usability (Remediation wave 5) |
| **Persona / Role** | Aisha, a CI user who gates builds on `mote doctor` |
| **Priority** | `[ ] Critical  [ ] High  [x] Medium  [ ] Low` |
| **Story Points** | 3 |
| **Sprint** | Remediation wave 5 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    CI author who runs the motes health check on every build

I want:  the check to fail only for real corruption, and to report findings in a
         machine-readable form

So that: builds aren't blocked by housekeeping suggestions, and real breakage is
         never missed
```

**Additional Context:**
```
cmd_doctor.go:145 treats every category except cross_project_ref as an error, so
`stale`, `isolated`, `overloaded_tag` and `bloat` exit 1. orphaned_edge fires for
edges whose targets are global or cross-project motes that simply weren't loaded,
although the frontmatter path treats those as advisories. There is no --json.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario Outline: Findings are classed by severity

```gherkin
Feature: Severity-aware health check

  Scenario Outline: A single finding sets the health-check outcome by its severity
    Given a project whose only finding is "<finding>"
    When  the developer runs the health check
    Then  the health check <outcome>

    Examples:
      | finding                         | outcome |
      | broken link                     | fails   |
      | circular dependency             | fails   |
      | link to a missing local memory  | fails   |
      | stale memory                    | passes with advisories |
      | isolated memory                 | passes with advisories |
      | overloaded tag                  | passes with advisories |
      | oversized memory                | passes with advisories |
```

### Scenario 1: Clean project

```gherkin
  Scenario: A project with no findings passes
    Given a project with no findings
    When  the developer runs the health check
    Then  the health check passes
```

### Scenario 2: Links to global memories aren't errors

```gherkin
  Scenario: A link to a global memory is not reported as orphaned
    Given a project memory linked to a memory in the global store
    When  the developer runs the health check
    Then  no orphaned-link error is reported
```

### Scenario 3: Machine-readable report

```gherkin
  Scenario: The health check reports findings as structured data
    Given a project with one broken link and one stale memory
    When  the developer runs the health check with JSON output
    Then  the output lists one error finding and one advisory finding
    And   each finding names its category, memory and detail
```

### Scenario 4: Strict mode for teams that want it

```gherkin
  Scenario: Strict mode fails on advisories
    Given a project whose only finding is a stale memory
    When  the developer runs the health check in strict mode
    Then  the health check fails
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 3, 4 | `[x] Written` |
| Boundary condition(s) | 2 | `[x] Written` |
| Error / rejection path(s) | Outline (error rows) | `[x] Written` |
| Business rule edge case(s) | Outline (advisory rows) | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Severity of `contradiction`, `deprecated_dep`, `test_mote`, `git_hook_drift`,
   `instruction_doc_drift`, `undocumented_json_shape`: error or advisory?
2. Is `--strict` wanted? (It's in the story because removing exit 1 for advisories
   is a behaviour change for anyone already gating on it.)
3. The JSON shape must be registered in internal/jsonenv and documented in
   docs/JSON_SCHEMA.md, because doctor itself checks that.
4. Adding --json and --strict raises the flag count. Check the docs/UI_PHILOSOPHY.md
   rules.
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| Outline, 1, 4 | health check runs | When | new `doctorIssue.Severity` + `doctorExitCode(issues, strict)` | each category → severity; exit codes |
| 2 | global link | Given/When | orphaned-edge check | loads global IDs before flagging |
| 3 | JSON output | When | `renderDoctorJSON` + `jsonenv` registration | shape; error/advisory split |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: cmd/mote/cmd_doctor_severity_test.go
// STORY: STORY-DOC-001
// ================================================================
package main

import "testing"

func TestDoctorSeverity_ByCategory(t *testing.T) {
	cases := map[string]string{
		"broken_link":    "error",
		"circular_dep":   "error",
		"orphaned_edge":  "error",
		"stale":          "advisory",
		"isolated":       "advisory",
		"overloaded_tag": "advisory",
		"bloat":          "advisory",
	}
	for cat := range cases {
		t.Run(cat, func(t *testing.T) { t.Fatal("not implemented") })
	}
}

func TestDoctorExitCode_CleanIsZero(t *testing.T)          { t.Fatal("not implemented") }
func TestDoctorExitCode_AdvisoryOnlyIsZero(t *testing.T)   { t.Fatal("not implemented") }
func TestDoctorExitCode_ErrorIsOne(t *testing.T)           { t.Fatal("not implemented") }
func TestDoctorExitCode_StrictAdvisoryIsOne(t *testing.T)  { t.Fatal("not implemented") }
func TestDoctorOrphanedEdge_GlobalTargetNotFlagged(t *testing.T) { t.Fatal("not implemented") }
func TestDoctorJSON_ShapeAndSplit(t *testing.T)            { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| `os.Exit` in `runDoctor` | All | Run the binary and check its exit code | Pure `doctorExitCode` function |
| Global store | 2 | `HOME` set to temp dir with a global mote | Same |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Before sprint: severity table agreed in Three Amigos; TDD map
- [ ] During sprint: Red → Green → Refactor
- [ ] Review: CI green; `docs/JSON_SCHEMA.md` updated

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] `mote check-doc-flags` passes for the new flags
- [ ] Release note for the exit-code change
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- STORY-DRM-004 Scenario 6 (unusable signals) relies on the advisory tier.
- DAG cycle prevention on `mote link` (the report's P1 item) is a separate story.
  This one only classifies the existing circular_dep finding.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| Severity table in the Outline | Derived from the report and the existing "advisory" comment at cmd_doctor.go:732 |
| `--strict` flag | Keeps a migration path for existing CI gates |
