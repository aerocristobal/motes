# STORY-DRM-001 — Reconciliation reviews the full draft visions

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-DRM-001` |
| **Epic / Feature** | Dream cycle integrity (Remediation wave 2) |
| **Persona / Role** | Daniel, a maintainer who runs the dream cycle |
| **Priority** | `[ ] Critical  [x] High  [ ] Medium  [ ] Low` |
| **Story Points** | 3 |
| **Sprint** | Remediation wave 2 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    maintainer paying for a reconciliation pass in every dream cycle

I want:  the reconciler to judge the actual proposals the batches made, and
         to have its verdict respected

So that: duplicate and low-value proposals are filtered out before they reach
         my memory graph, and the money I spend on that pass isn't wasted
```

**Additional Context:**
```
BuildReconciliationPrompt (prompt.go:160) serialises only the LucidLog, whose
VisionsSummary carries type + mote IDs + batch (and is pruned to 5 entries).
The full drafts in visions_draft.jsonl never reach the reconciler. Its template
still asks it to "synthesize rationales from all contributing visions".
Separately, filterValidVisions returns nil for an empty result, and
orchestrator.go:393 treats nil as failure, restoring ALL drafts.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Reconciler sees every draft

```gherkin
Feature: Reconciliation over draft visions

  Scenario: The reconciliation request includes every draft proposal
    Given three batches produced 7 draft proposals with rationales
    When  reconciliation is prepared
    Then  the reconciliation request contains all 7 proposals with their rationales
```

### Scenario 2: Reconciler rejects everything

```gherkin
  Scenario: An empty reconciliation verdict leaves nothing to apply
    Given three batches produced 7 draft proposals
    When  the reconciler returns no proposals
    Then  no proposals are queued for review
```

### Scenario 3: Reconciler fails

```gherkin
  Scenario: A failed reconciliation falls back to the drafts
    Given three batches produced 7 draft proposals
    When  the reconciler call fails
    Then  the 7 draft proposals are queued for review
    And   the run log records that reconciliation failed
```

### Scenario 4: Reconciler returns unreadable output

```gherkin
  Scenario: Unparseable reconciliation output falls back to the drafts
    Given three batches produced 7 draft proposals
    When  the reconciler returns text that contains no proposals list
    Then  the 7 draft proposals are queued for review
```

### Scenario 5: Very large draft sets stay within budget

```gherkin
  Scenario: Draft proposals beyond the reconciliation budget are trimmed by severity
    Given the batches produced 400 [NEEDS CONFIRMATION] draft proposals
    When  reconciliation is prepared
    Then  the reconciliation request stays within 60000 [NEEDS CONFIRMATION] tokens
    And   higher-severity proposals are kept before lower-severity ones
```

### Scenario 6: Reconciliation skipped for small runs

```gherkin
  Scenario: A run below the reconciliation threshold keeps all drafts
    Given one batch produced 3 draft proposals
    And   reconciliation is configured to skip runs of 1 batch
    When  the dream cycle completes
    Then  the 3 draft proposals are queued for review
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 6 | `[x] Written` |
| Boundary condition(s) | 5 | `[x] Written` |
| Error / rejection path(s) | 3, 4 | `[x] Written` |
| Business rule edge case(s) | 2 | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Token budget for drafts in the recon prompt. Is it a fixed cap or derived from
   the provider's context window?
2. Should drafts be passed as compact JSON (type, action, source/target, link_type,
   rationale truncated to N words) to keep cost predictable?
3. Does the lens-mode recon template need different framing than the legacy one?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1 | reconciliation is prepared | When | `PromptBuilder.BuildReconciliationPrompt(ll, drafts, lenses...)` | includes each draft; includes rationale; legacy + lens templates |
| 5 | stays within budget | Then | new `selectDraftsForRecon(drafts, budget)` | under budget keeps all; over budget trims low severity first; stable order |
| 2 | reconciler returns none | When | `filterValidVisions` / `ParseReconciliationResponse` | `{"visions":[]}` → non-nil empty slice, nil error |
| 2–4 | outcome queued | Then | `DreamOrchestrator` recon stage (extract `resolveFinalVisions`) | empty verdict → empty; invoke error → drafts; parse error → drafts |
| 6 | skip threshold | Then | `resolveFinalVisions` | skipped → drafts |

---

## 6. TDD Unit Test Scaffold (Per Component)

### Component: `BuildReconciliationPrompt` / `selectDraftsForRecon` (internal/dream/prompt.go)

```go
// ================================================================
// FILE: internal/dream/prompt_recon_drafts_test.go
// STORY: STORY-DRM-001
// ================================================================
package dream

import "testing"

func TestBuildReconciliationPrompt_IncludesAllDrafts(t *testing.T)         { t.Fatal("not implemented") }
func TestBuildReconciliationPrompt_IncludesDraftRationales(t *testing.T)   { t.Fatal("not implemented") }
func TestBuildReconciliationPrompt_LensModeIncludesDrafts(t *testing.T)    { t.Fatal("not implemented") }
func TestSelectDraftsForRecon_UnderBudgetKeepsAll(t *testing.T)            { t.Fatal("not implemented") }
func TestSelectDraftsForRecon_OverBudgetDropsLowSeverityFirst(t *testing.T) { t.Fatal("not implemented") }
func TestSelectDraftsForRecon_DeterministicOrder(t *testing.T)             { t.Fatal("not implemented") }
```

### Component: `ParseReconciliationResponse` / `resolveFinalVisions`

```go
// FILE: internal/dream/recon_outcome_test.go
package dream

import "testing"

func TestParseReconciliationResponse_EmptyListIsNonNilEmpty(t *testing.T) { t.Fatal("not implemented") }
func TestResolveFinalVisions_EmptyVerdictQueuesNothing(t *testing.T)      { t.Fatal("not implemented") }
func TestResolveFinalVisions_InvokeErrorFallsBackToDrafts(t *testing.T)   { t.Fatal("not implemented") }
func TestResolveFinalVisions_ParseErrorFallsBackToDrafts(t *testing.T)    { t.Fatal("not implemented") }
func TestResolveFinalVisions_SkippedReconKeepsDrafts(t *testing.T)        { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| `Invoker` (LLM) | 2–4 | Fake invoker returning canned JSON / error | Same fake (existing test pattern in `orchestrator_test.go`) |
| `visions_draft.jsonl` | 1, 3 | Temp dream dir | `VisionWriter` over temp dir |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Narrative, Three Amigos, coverage, Cardinal Rule, TDD map (before sprint)
- [ ] Acceptance tests Red → Green; unit tests Red → Green → Refactor (during sprint)
- [ ] All scenarios pass in CI; no unexplained skips; no drift (review)

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Coverage of changed files ≥ 80% `[NEEDS CONFIRMATION]`
- [ ] Code reviewed
- [ ] Recon templates updated to reference the drafts section
- [ ] Cost estimate in run log accounts for larger recon prompt
- [ ] Product owner accepted

---

## 10. Notes and Observations

```
- Watch recon cost. Passing drafts raises recon input tokens. Compare cost per run
  before and after on a fixed fixture.
- Related P2 item: EstimateCost bills recon tokens at the batch model's rate.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| 400 drafts | Upper bound for a large run with lens mode on |
| 60000-token recon budget | Comfortably inside current Opus- and Sonnet-class context windows |
| 80% coverage | No team threshold documented |
