# STORY-DRM-003 — Corroborated visions score higher than single-lens ones

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-DRM-003` |
| **Epic / Feature** | Dream cycle integrity (Remediation wave 2) |
| **Persona / Role** | Daniel, a maintainer relying on the auto-apply confidence threshold |
| **Priority** | `[ ] Critical  [x] High  [ ] Medium  [ ] Low` |
| **Story Points** | 1 |
| **Sprint** | Remediation wave 2 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    maintainer who auto-applies visions above a confidence threshold

I want:  independent agreement between lenses to raise confidence, and lone
         findings to lower it

So that: the proposals applied without my review are the best-supported ones
```

**Additional Context:**
```
scoreAgreement (confidence.go:38) returns 0.85 when 2+ lenses agree but 1.0 when
nothing corroborates a vision, so single-lens findings outrank corroborated ones.
Agreement carries 20% weight in ScoreConfidence. Single-run, non-lens mode has
no corroboration signal at all and should stay neutral.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Corroboration wins

```gherkin
Feature: Agreement-aware confidence

  Scenario: A proposal two lenses agree on outranks an otherwise identical lone proposal
    Given lens mode is on
    And   two otherwise identical proposals, one found by two lenses and one by a single lens
    When  confidence is scored
    Then  the corroborated proposal scores higher than the lone proposal
```

### Scenario Outline: Agreement component by mode

```gherkin
  Scenario Outline: Agreement score reflects how the proposal was corroborated
    Given a proposal produced in "<mode>" with "<support>"
    When  its agreement component is scored
    Then  the agreement component is <score>

    Examples:
      | mode        | support                 | score                       |
      | lens mode   | 1 lens                  | 0.60 [NEEDS CONFIRMATION]   |
      | lens mode   | 2 lenses                | 0.90 [NEEDS CONFIRMATION]   |
      | lens mode   | 3 lenses                | 1.00 [NEEDS CONFIRMATION]   |
      | voting mode | 2 of 3 runs             | 0.67                        |
      | single run  | no corroboration signal | 0.75 [NEEDS CONFIRMATION]   |
```

### Scenario 2: Threshold effect

```gherkin
  Scenario: A lone lens finding at the old threshold edge is deferred for review
    Given lens mode is on and the auto-apply threshold is 0.6
    And   a single-lens proposal that scored 0.61 under the old rule
    When  auto-apply runs
    Then  the proposal is deferred for review
```

### Scenario 3: Malformed agreement data

```gherkin
  Scenario: A recorded agreement above 1 is capped
    Given a voting-mode proposal whose recorded agreement is 1.4
    When  its agreement component is scored
    Then  the agreement component is 1.0
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | Outline | `[x] Written` |
| Boundary condition(s) | 2 | `[x] Written` |
| Error / rejection path(s) | 3 | `[x] Written` |
| Business rule edge case(s) | Outline (single run) | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Confirm the agreement values in the Outline. They were proposed in the review,
   not derived from data.
2. Should scoreAgreement know whether lens mode was on? Today a lone lens vision is
   indistinguishable from a single-run vision except via LensSource != "".
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| Outline, 3 | agreement component scored | When | `scoreAgreement` | 1/2/3 lenses; voting fraction; single run; >1 capped |
| 1 | confidence scored | When | `ScoreConfidence` | corroborated > lone, all else equal |
| 2 | auto-apply runs | When | `DreamOrchestrator.AutoApply` | lone vision near threshold deferred |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/dream/confidence_agreement_test.go
// STORY: STORY-DRM-003
// ================================================================
package dream

import "testing"

func TestScoreAgreement(t *testing.T) {
	cases := []struct {
		name string
		v    Vision
		want float64
	}{
		{"single lens", Vision{LensSource: "structural"}, 0.60},
		{"two lenses", Vision{LensSource: "a", CrossLensAgreement: []string{"a", "b"}}, 0.90},
		{"three lenses", Vision{LensSource: "a", CrossLensAgreement: []string{"a", "b", "c"}}, 1.00},
		{"voting 2 of 3", Vision{Agreement: 2.0 / 3.0}, 2.0 / 3.0},
		{"single run", Vision{}, 0.75},
		{"agreement capped", Vision{Agreement: 1.4}, 1.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { t.Fatal("not implemented") })
	}
}

func TestScoreConfidence_CorroboratedOutranksLone(t *testing.T) { t.Fatal("not implemented") }
func TestAutoApply_LoneLensNearThresholdDeferred(t *testing.T)  { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| Feedback stats | 1, 2 | Empty stats (cold start) | Pass `nil` map |
| `visions.jsonl` | 2 | Temp dream dir | Same |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Narrative, Three Amigos, coverage, Cardinal Rule, TDD map (before sprint)
- [ ] Unit tests Red → Green → Refactor; acceptance test for Scenario 2 (during sprint)
- [ ] All scenarios pass in CI; no drift (review)

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Existing `confidence_test.go` expectations updated, not deleted
- [ ] `docs/internals.md` confidence description updated
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- Expect the auto-apply rate to drop in lens mode after this change. Note it in
  release notes.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| 0.60 / 0.90 / 1.00 lens scores | Proposed in the review. They keep the ordering monotonic |
| 0.75 single-run neutral | Midway. It avoids rewarding the absence of a signal |
