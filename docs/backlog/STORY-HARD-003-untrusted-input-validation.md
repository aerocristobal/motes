# STORY-HARD-003 — Untrusted config and environment input is validated

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-HARD-003` |
| **Epic / Feature** | Input hardening (Remediation wave 4) |
| **Persona / Role** | Tara, a developer who clones third-party repos that ship a `.memory/` |
| **Priority** | `[ ] Critical  [ ] High  [x] Medium  [ ] Low` |
| **Story Points** | 2 |
| **Sprint** | Remediation wave 4 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer who runs motes in repositories I didn't write

I want:  motes to refuse file paths and identifiers that escape the project or
         corrupt its records

So that: running a health check or repair in a cloned repo can't touch files
         outside it
```

**Additional Context:**
```
1. internal/doctor/instructiondocs.go joins cfg.AuthoritativeFile and
   cfg.ComparePeers (from .memory/config.yaml) onto root with no containment check.
   `doctor --fix` then writes to that path.
2. core.ResolveAgentID returns MOTE_AGENT_ID verbatim. It's written into
   frontmatter and audit records. security.ValidateAgentID exists but isn't
   called here.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Normal instruction files

```gherkin
Feature: Untrusted input validation

  Scenario: Instruction files inside the project are compared and repaired
    Given a project config naming "CLAUDE.md" and "AGENTS.md" as instruction files
    When  the developer runs the health check with repair
    Then  both files are compared and repaired as needed
```

### Scenario Outline: Escaping paths are refused

```gherkin
  Scenario Outline: Instruction file paths outside the project are refused
    Given a project config naming "<path>" as an instruction file
    When  the developer runs the health check with repair
    Then  the health check reports the path as unsafe
    But   no file outside the project is read or written

    Examples:
      | path                  |
      | ../outside.md         |
      | /etc/passwd           |
      | docs/../../escape.md  |
```

### Scenario 2: Nested project paths are allowed

```gherkin
  Scenario: An instruction file in a project subdirectory is allowed
    Given a project config naming "docs/AGENTS.md" as an instruction file
    When  the developer runs the health check
    Then  the file is compared normally
```

### Scenario 3: Valid agent identity

```gherkin
  Scenario: A valid agent identity is recorded
    Given the agent identity is set to "claude-worker-7"
    When  the agent reads a memory
    Then  the access record names "claude-worker-7"
```

### Scenario 4: Invalid agent identity

```gherkin
  Scenario: An agent identity containing control characters is replaced
    Given the agent identity is set to a value containing a newline
    When  the agent reads a memory
    Then  the access record names the default host-and-process identity
    And   a warning about the invalid identity is shown once
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1, 3 | `[x] Written` |
| Alternative success path(s) | 2 | `[x] Written` |
| Boundary condition(s) | Outline row 3 | `[x] Written` |
| Error / rejection path(s) | Outline, 4 | `[x] Written` |
| Business rule edge case(s) | 4 (fallback rule) | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Invalid MOTE_AGENT_ID: fall back (as written) or fail the command?
2. Should symlinks inside the project that point outside also be refused?
   (filepath.IsLocal doesn't resolve symlinks.)
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1, 2, Outline | health check with repair | When | `doctor` instruction-docs check + new `safeProjectPath(root, rel)` | local ok; nested ok; `..` refused; absolute refused; mixed refused |
| 3, 4 | agent reads a memory | When | `core.ResolveAgentID` | valid passes; newline → fallback; empty → fallback |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/doctor/instructiondocs_paths_test.go
// STORY: STORY-HARD-003
// ================================================================
package doctor

import "testing"

func TestSafeProjectPath(t *testing.T) {
	cases := []struct {
		rel string
		ok  bool
	}{
		{"CLAUDE.md", true},
		{"docs/AGENTS.md", true},
		{"../outside.md", false},
		{"/etc/passwd", false},
		{"docs/../../escape.md", false},
	}
	for _, tc := range cases {
		t.Run(tc.rel, func(t *testing.T) { t.Fatal("not implemented") })
	}
}

func TestFixInstructionDocs_RefusesEscapingPeer(t *testing.T) { t.Fatal("not implemented") }
```

```go
// FILE: internal/core/agent_validate_test.go
package core

import "testing"

func TestResolveAgentID_ValidEnvUsed(t *testing.T)             { t.Fatal("not implemented") }
func TestResolveAgentID_InvalidEnvFallsBack(t *testing.T)      { t.Fatal("not implemented") }
func TestResolveAgentID_EmptyEnvUsesHostPID(t *testing.T)      { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| Env var `MOTE_AGENT_ID` | 3, 4 | `t.Setenv` | Same |
| Files outside root | Outline | Sentinel file in parent temp dir; assert unchanged | Pure path check |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Before sprint: narrative, Three Amigos, coverage, TDD map
- [ ] During sprint: Red → Green → Refactor
- [ ] Review: CI green; no drift

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] `docs/configuration.md` states instruction-doc paths must be project-relative
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- Severity is medium. Exploiting it needs a malicious config plus the user
  running `doctor --fix`.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| Fall back rather than fail on an invalid agent ID | Keeps hooks from breaking. Warn once |
