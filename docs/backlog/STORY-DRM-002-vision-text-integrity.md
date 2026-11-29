# STORY-DRM-002 — Dream visions never corrupt mote content

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-DRM-002` |
| **Epic / Feature** | Dream cycle integrity (Remediation wave 2) |
| **Persona / Role** | Daniel, a maintainer who auto-applies dream visions |
| **Priority** | `[ ] Critical  [x] High  [ ] Medium  [ ] Low` |
| **Story Points** | 3 |
| **Sprint** | Remediation wave 2 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    maintainer who lets the dream cycle compress and annotate memories

I want:  applied changes to contain only the intended content, built from the
         whole memory

So that: I never lose the second half of a long lesson or find bookkeeping text
         written into my memories
```

**Additional Context:**
```
1. BuildBatchPrompt (prompt.go:115) truncates m.Body in place on the *Mote pointer
   shared through ReadCache. Concurrent lens goroutines race on it, and the LLM
   sees only 200 words.
2. Compression candidates are motes over 300 words (prescanner.go:316), so their
   compressed replacement body is written from a 200-word excerpt.
3. mergeAgreedVisions (voting.go:114) prefixes "[n/m runs agreed] " onto Rationale.
   ApplyVision then writes Rationale as a body (compression), an action
   (action_extraction) or a signal description.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Compression sees the whole memory

```gherkin
Feature: Dream changes preserve memory content

  Scenario: A long memory proposed for compression is shown to the model in full
    Given a memory of 650 words that is a compression candidate
    When  the batch request for that memory is prepared
    Then  the request contains all 650 words of the memory
```

### Scenario 2: Non-compression batches stay compact

```gherkin
  Scenario: Memories reviewed for other reasons are shortened in the request
    Given a memory of 650 words that is only a link candidate
    When  the batch request for that memory is prepared
    Then  the request contains the first 200 words of the memory and a truncation note
```

### Scenario 3: Preparing a request never alters the memory

```gherkin
  Scenario: Preparing batch requests leaves the in-memory copy untouched
    Given a memory of 650 words has been read in this run
    When  batch requests are prepared for three lenses at the same time
    Then  reading the memory again returns all 650 words
```

### Scenario 4: Agreement count stays out of content

```gherkin
  Scenario: A compression agreed by 3 of 3 runs writes only the compressed text
    Given a compression proposal agreed by 3 of 3 runs
    When  the proposal is applied
    Then  the memory body equals the proposed compressed text exactly
    And   the agreement count is recorded on the proposal
```

### Scenario Outline: Agreement text never reaches applied fields

```gherkin
  Scenario Outline: Applied text from a voted proposal is exactly the model's text
    Given a "<kind>" proposal agreed by 2 of 3 runs
    When  the proposal is applied
    Then  the "<field>" contains no agreement annotation

    Examples:
      | kind              | field              |
      | compression       | memory body        |
      | action_extraction | memory action      |
      | signal            | signal description |
```

### Scenario 5: Boundary at the word limit

```gherkin
  Scenario: A memory of exactly 200 words is not marked as truncated
    Given a memory of exactly 200 words that is only a link candidate
    When  the batch request is prepared
    Then  the request contains all 200 words and no truncation note
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 2 | `[x] Written` |
| Boundary condition(s) | 5 | `[x] Written` |
| Error / rejection path(s) | 3 (race / corruption) | `[x] Written` |
| Business rule edge case(s) | 4, Outline | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Should merge_suggestion candidates also be exempt from truncation?
2. Upper cap for full-body compression candidates, e.g. 3000 words [NEEDS CONFIRMATION]?
3. Where should agreement be shown: a new Vision.AgreementLabel used only by
   `mote dream --review` display?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1, 2, 5 | request is prepared | When | `PromptBuilder.BuildBatchPrompt` + `Batch` candidate kinds | compression full body; link candidate truncated; exactly-200 untouched |
| 3 | in-memory copy untouched | Then | `BuildBatchPrompt` (copy before truncate) | reader's pointer body unchanged; `go test -race` with 3 goroutines |
| 4, Outline | proposal applied | When | `mergeAgreedVisions` | Rationale unchanged; agreement stored in `Agreement`/display field |
| Outline | field has no annotation | Then | `ApplyVision` | compression body; action; signal description |

---

## 6. TDD Unit Test Scaffold (Per Component)

### Component: `BuildBatchPrompt` (internal/dream/prompt.go)

```go
// ================================================================
// FILE: internal/dream/prompt_truncation_test.go
// STORY: STORY-DRM-002
// ================================================================
package dream

import "testing"

func TestBuildBatchPrompt_CompressionCandidateKeepsFullBody(t *testing.T) { t.Fatal("not implemented") }
func TestBuildBatchPrompt_LinkCandidateTruncatedTo200Words(t *testing.T)  { t.Fatal("not implemented") }
func TestBuildBatchPrompt_Exactly200WordsNoTruncationNote(t *testing.T)   { t.Fatal("not implemented") }
func TestBuildBatchPrompt_DoesNotMutateReaderMote(t *testing.T)           { t.Fatal("not implemented") }

// Run under `go test -race`.
func TestBuildBatchPrompt_ConcurrentLensesNoRace(t *testing.T) { t.Fatal("not implemented") }
```

### Component: `mergeAgreedVisions` / `ApplyVision`

```go
// FILE: internal/dream/voting_rationale_test.go
package dream

import "testing"

func TestMergeAgreedVisions_RationaleHasNoAgreementPrefix(t *testing.T) { t.Fatal("not implemented") }
func TestMergeAgreedVisions_RecordsAgreementFraction(t *testing.T)     { t.Fatal("not implemented") }

func TestApplyVision_VotedTextIsExact(t *testing.T) {
	for _, kind := range []string{"compression", "action_extraction", "signal"} {
		t.Run(kind, func(t *testing.T) { t.Fatal("not implemented") })
	}
}
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| `MoteManager` + `ReadCache` | 3 | Real manager on temp root | Reader func returning a shared pointer |
| Fake `Invoker` | 4, Outline | Canned multi-run responses | Not needed (pure functions) |
| Race detector | 3 | `go test -race` in CI (see the CI item in the P2 backlog) | Same |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Narrative, Three Amigos, coverage, Cardinal Rule, TDD map (before sprint)
- [ ] Acceptance tests Red → Green; unit tests Red → Green → Refactor (during sprint)
- [ ] All scenarios pass in CI (including `-race`); no unexplained skips; no drift (review)

---

## 9. Definition of Done

- [ ] All tests pass in CI, including `go test -race ./internal/dream`
- [ ] `go vet ./...` clean
- [ ] Coverage of changed files ≥ 80% `[NEEDS CONFIRMATION]`
- [ ] `mote dream --review` still shows agreement counts
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- AutoApply builds a fresh MoteManager, so the truncated pointer itself is not
  persisted. The real loss is that the compressed body is written from a 200-word
  excerpt. Scenario 1 targets that.
- Bodies of past compressions may already be truncated. Restore them from
  .snapshots/ (out of scope; consider a follow-up `doctor` check).
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| 650-word fixture | Above the 300-word compression threshold and well above the 200-word cap |
| 80% coverage | No team threshold documented |
