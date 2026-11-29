# STORY-DRM-004 — Signal visions only apply with usable tags

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-DRM-004` |
| **Epic / Feature** | Dream cycle integrity (Remediation wave 2). Corrects the diagnosis in `EPIC-SIGNAL-001` |
| **Persona / Role** | Daniel, a maintainer whose project config is edited by the dream cycle |
| **Priority** | `[ ] Critical  [x] High  [ ] Medium  [ ] Low` |
| **Story Points** | 2 |
| **Sprint** | Remediation wave 2 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    maintainer whose project config gains priming signals from the dream cycle

I want:  only signals that can actually change priming to be added

So that: my config stays readable and every signal in it earns its place
```

**Additional Context:**
```
ApplyVision "signal" (vision.go:461) writes TriggerTags = BoostTags = v.Tags.
Empty tags give a signal that seed.go:220 skips (no effect). Identical trigger and
boost tags give a self-boost that adds nothing over normal tag matching. The
report says the dogfood config holds 54+ such entries (not verifiable here).
SaveConfig also rewrites the YAML and strips comments.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: A well-formed signal is added

```gherkin
Feature: Signal proposals are validated before they change config

  Scenario: A signal with distinct trigger and boost tags is added
    Given a signal proposal that triggers on "bm25" and boosts "strata"
    When  the proposal is applied
    Then  the project config contains a signal triggering on "bm25" and boosting "strata"
```

### Scenario 2: Empty tags are rejected

```gherkin
  Scenario: A signal with no tags is rejected
    Given a signal proposal with no tags
    When  the proposal is applied
    Then  the proposal is rejected as unusable
    But   the project config is unchanged
```

### Scenario 3: Self-boost is rejected

```gherkin
  Scenario: A signal whose trigger and boost tags are identical is rejected
    Given a signal proposal that triggers on "bm25" and boosts only "bm25"
    When  the proposal is applied
    Then  the proposal is rejected as unusable
    But   the project config is unchanged
```

### Scenario 4: Duplicate signals are not repeated

```gherkin
  Scenario: A signal identical to an existing one is not added twice
    Given the project config already has a signal triggering on "bm25" and boosting "strata"
    When  an identical signal proposal is applied
    Then  the project config still has exactly one such signal
```

### Scenario 5: Invalid tag text is rejected

```gherkin
  Scenario: A signal with a tag that is not a valid tag is rejected
    Given a signal proposal that boosts a tag containing a space
    When  the proposal is applied
    Then  the proposal is rejected as unusable
```

### Scenario 6: Existing dead signals are reported

```gherkin
  Scenario: Health check reports signals that cannot affect priming
    Given the project config contains 3 signals with no tags
    When  the developer runs the health check
    Then  3 unusable-signal advisories are reported
```

### Scenario 7: Config comments survive

```gherkin
  Scenario: Adding a signal keeps the comments in the project config
    Given the project config contains explanatory comments
    When  a valid signal proposal is applied
    Then  the comments are still present
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 4 | `[x] Written` |
| Boundary condition(s) | 3 | `[x] Written` |
| Error / rejection path(s) | 2, 5 | `[x] Written` |
| Business rule edge case(s) | 6, 7 | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Vision schema change: add `trigger_tags` and `boost_tags` to Vision and update
   the lens prompts, or derive them (first tag = trigger, rest = boost)?
2. Should `doctor --fix` remove dead signals, or only report them?
3. Is a comment-preserving yaml.Node edit acceptable for Scenario 7, or should
   signals move to a separate generated file (e.g. .memory/signals.yaml)?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1–5 | proposal applied | When | new `validateSignalVision(v, existing)` + `ApplyVision` | valid; empty; identical; duplicate; invalid tag via `security.ValidateTag` |
| 2, 3 | config unchanged | Then | `ApplyVision` | `SaveConfig` not called on rejection |
| 6 | health check | When | new doctor check `unusable_signal` | counts dead signals; advisory severity |
| 7 | comments preserved | Then | `core.SaveConfig` (or node-level editor) | comments round-trip |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/dream/vision_signal_test.go
// STORY: STORY-DRM-004
// ================================================================
package dream

import "testing"

func TestValidateSignalVision_DistinctTagsAccepted(t *testing.T)  { t.Fatal("not implemented") }
func TestValidateSignalVision_EmptyTagsRejected(t *testing.T)     { t.Fatal("not implemented") }
func TestValidateSignalVision_IdenticalTagsRejected(t *testing.T) { t.Fatal("not implemented") }
func TestValidateSignalVision_DuplicateRejected(t *testing.T)     { t.Fatal("not implemented") }
func TestValidateSignalVision_InvalidTagRejected(t *testing.T)    { t.Fatal("not implemented") }
func TestApplyVision_RejectedSignalLeavesConfigUntouched(t *testing.T) { t.Fatal("not implemented") }
```

```go
// FILE: internal/core/config_save_comments_test.go
package core

import "testing"

func TestSaveConfig_PreservesComments(t *testing.T) { t.Fatal("not implemented") }
```

```go
// FILE: cmd/mote/cmd_doctor_signal_test.go
package main

import "testing"

func TestDoctor_ReportsUnusableSignalsAsAdvisory(t *testing.T) { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| `.memory/config.yaml` | All | Temp root with fixture config | Same |
| `security.ValidateTag` | 5 | Real | Real (pure function) |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Narrative, Three Amigos, coverage, Cardinal Rule, TDD map (before sprint)
- [ ] Acceptance tests Red → Green; unit tests Red → Green → Refactor (during sprint)
- [ ] All scenarios pass in CI; no drift (review)

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Lens prompt templates updated if the schema changes
- [ ] `docs/backlog.md` EPIC-SIGNAL-001 description corrected (signal writing already exists)
- [ ] `docs/configuration.md` signal section updated
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- Depends on the doctor advisory tier from STORY-DOC-001 for Scenario 6 to exit 0.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| Reject rather than auto-repair malformed signals | Safer default for an unattended auto-apply |
