# STORY-BM25-001 — Keyword relevance doesn't penalise detailed motes

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-BM25-001` |
| **Epic / Feature** | Retrieval quality (Remediation wave 3) |
| **Persona / Role** | Tara, a developer who expects relevant memories surfaced per prompt |
| **Priority** | `[x] Critical  [ ] High  [ ] Medium  [ ] Low` |
| **Story Points** | 5 |
| **Sprint** | Remediation wave 3 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer whose prompts are matched against my memories by keyword

I want:  thorough, detailed memories to rank as well as short ones on the
         same terms

So that: the memories I invested effort in actually surface when they're
         relevant
```

**Additional Context:**
```
BuildBM25Index (bm25.go:77) stores tf = count/|D|, and Search/FindSimilar apply
BM25's own length normalisation again. Measured with N=551 and one rare term:
a 20-token doc scores 1.27, 200 tokens 0.046, 600 tokens 0.006. The adaptive
prompt-context threshold at N=551 is 3.35, so normal-length motes can never
surface via prompt-context. Fixing the formula changes score magnitudes about
100×, so all five threshold sites must be recalibrated in the SAME change:
  basePromptContext (2.0), baseContentSimilarity (1.0),
  Dream.PreScan.ContentSimilarity.MinScore (1.0), Linking.MinScore (0.1),
  Strata.Retrieval.MinRelevanceScore (0.3).
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Background

```gherkin
Feature: Length-fair keyword relevance

  Background:
    Given the golden relevance fixture of 60 [NEEDS CONFIRMATION] memories with labelled queries
```

### Scenario 1: Length doesn't dominate

```gherkin
  Scenario: A detailed memory and a stub memory with the same single match score comparably
    Given a 20-word memory and a 200-word memory that each mention "zebrafish" once
    When  the developer searches for "zebrafish"
    Then  the 200-word memory scores at least 40% [NEEDS CONFIRMATION] of the 20-word memory's score
```

### Scenario 2: More matches still rank higher

```gherkin
  Scenario: A memory mentioning a term more often ranks above one mentioning it once
    Given two 200-word memories mentioning "zebrafish" 5 times and 1 time
    When  the developer searches for "zebrafish"
    Then  the memory with 5 mentions ranks first
```

### Scenario 3: Golden queries meet the quality bar

```gherkin
  Scenario: Search quality on the golden fixture meets the bar
    When  every golden query is run
    Then  mean precision at 5 is at least 0.6 [NEEDS CONFIRMATION]
    And   mean recall at 10 is at least 0.7 [NEEDS CONFIRMATION]
```

### Scenario 4: Prompt context surfaces normal-length memories

```gherkin
  Scenario: A prompt sharing two distinctive terms with a 200-word memory surfaces it
    Given an active 200-word memory about "zebrafish spawning"
    When  the developer submits a prompt mentioning zebrafish spawning
    Then  that memory is surfaced as prompt context
```

### Scenario 5: One common word isn't enough

```gherkin
  Scenario: A prompt sharing only one common word surfaces nothing
    Given an active 200-word memory that mentions "update"
    When  the developer submits a prompt whose only overlap is "update"
    Then  no memory is surfaced as prompt context
```

### Scenario 6: Auto-linking stays selective

```gherkin
  Scenario: Adding a memory with one incidental word in common creates no auto-link
    Given an existing memory about BM25 thresholds
    When  the developer adds a memory about CI caching that shares only the word "threshold"
    Then  no automatic link is created between them
```

### Scenario 7: Empty and unknown queries

```gherkin
  Scenario: A query of only unknown words returns no results
    When  the developer searches for "qwxzv"
    Then  no results are returned
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1, 4 | `[x] Written` |
| Alternative success path(s) | 2 | `[x] Written` |
| Boundary condition(s) | 5, 6 | `[x] Written` |
| Error / rejection path(s) | 7 | `[x] Written` |
| Business rule edge case(s) | 3 (quality gate) | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Who builds the golden fixture, and from what? A sanitised slice of the dogfood
   graph, or synthetic memories?
2. Should explicit `min_score` overrides in users' config.yaml be migrated (scaled)
   or warned about? They'll be about 100× too low after the fix.
3. Keep adaptive (corpus-size-scaled) thresholds, or switch to a fixed
   "N distinctive terms" rule?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1, 2, 7 | developer searches | When | `BuildBM25Index` + `BM25Index.Search` | raw counts stored; length ratio bound; more mentions rank higher; unknown → empty |
| 3 | golden queries | When | new `internal/strata/golden_test.go` harness | P@5, R@10 computed; fixture loaded from `testdata/` |
| 4, 5 | prompt submitted | When | `computeAdaptiveThresholds` + `cmd_prompt_context` | two-term hit clears; one-common-word miss |
| 6 | memory added | When | `appendAutoLinks` with `Linking.MinScore` | single incidental overlap → no link |
| — | similarity | — | `BM25Index.FindSimilar` + `DistinctiveTerms` | ranking invariant check; threshold re-tuned |
| — | config defaults | — | `core.DefaultConfig` | new default values asserted |

---

## 6. TDD Unit Test Scaffold (Per Component)

### Component: `BM25Index` (internal/strata/bm25.go)

```go
// ================================================================
// FILE: internal/strata/bm25_length_test.go
// STORY: STORY-BM25-001
// ================================================================
package strata

import "testing"

func TestBuildBM25Index_StoresRawTermCounts(t *testing.T)          { t.Fatal("not implemented") }
func TestSearch_LongDocNotQuadraticallyPenalised(t *testing.T)     { t.Fatal("not implemented") }
func TestSearch_MoreMentionsRankHigher(t *testing.T)               { t.Fatal("not implemented") }
func TestSearch_UnknownTermsReturnEmpty(t *testing.T)              { t.Fatal("not implemented") }
func TestFindSimilar_ThresholdRecalibrated(t *testing.T)           { t.Fatal("not implemented") }
func TestDistinctiveTerms_OrderUnchangedByFix(t *testing.T)        { t.Fatal("not implemented") }
func TestAdaptiveThresholds_TwoDistinctiveTermsClearPromptContext(t *testing.T) {
	t.Fatal("not implemented")
}
func TestAdaptiveThresholds_OneCommonTermDoesNotClear(t *testing.T) { t.Fatal("not implemented") }
```

### Component: golden-query harness

```go
// FILE: internal/strata/golden_test.go
package strata

import "testing"

// Fixture: internal/strata/testdata/golden/{docs.jsonl,queries.jsonl}
func TestGoldenQueries_PrecisionAt5(t *testing.T) { t.Fatal("not implemented") }
func TestGoldenQueries_RecallAt10(t *testing.T)   { t.Fatal("not implemented") }
```

### Component: auto-link + config defaults

```go
// FILE: cmd/mote/helpers_autolink_test.go
package main

import "testing"

func TestAppendAutoLinks_SingleIncidentalOverlapNoLink(t *testing.T) { t.Fatal("not implemented") }
```

```go
// FILE: internal/core/config_bm25_defaults_test.go
package core

import "testing"

func TestDefaultConfig_BM25ThresholdsRecalibrated(t *testing.T) { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| Golden fixture | 3 | `testdata/golden/` checked in | Same |
| Persisted index files | 4–6 | Rebuilt in temp root (STORY-BM25-002 handles migration) | In-memory index |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Narrative, Three Amigos, coverage, Cardinal Rule, TDD map (before sprint)
- [ ] Golden fixture committed BEFORE the formula change, with "before" metrics recorded
- [ ] Unit tests Red → Green → Refactor; acceptance tests Red → Green (during sprint)
- [ ] All scenarios pass in CI; no drift (review)

---

## 9. Definition of Done

- [ ] Formula fix and all 5 threshold changes ship in one PR
- [ ] Before/after golden metrics recorded in the PR description
- [ ] Existing `bm25_test.go` range assertions updated with justification
- [ ] `docs/configuration.md` defaults updated; release note on `min_score` overrides
- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- Must not ship without STORY-BM25-002. Old on-disk indexes plus new thresholds
  would return zero hits.
- The report's "∝ 1/|D|²" is an approximation. The measured ratios (27×, 200×)
  are what matter.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| 60-memory golden fixture | Big enough for stable P@5 and still reviewable by hand |
| 40% length-ratio bound | Standard BM25 with b=0.75 gives about 45–60% here |
| P@5 ≥ 0.6, R@10 ≥ 0.7 | Placeholder bar until "before" metrics exist |
