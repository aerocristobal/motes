# STORY-BM25-002 — Stale keyword indexes rebuild themselves

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-BM25-002` |
| **Epic / Feature** | Retrieval quality (Remediation wave 3) |
| **Persona / Role** | Tara, a developer upgrading motes across many projects |
| **Priority** | `[ ] Critical  [x] High  [ ] Medium  [ ] Low` |
| **Story Points** | 2 |
| **Sprint** | Remediation wave 3 (same release as STORY-BM25-001) |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer who upgrades motes without reading migration notes

I want:  keyword indexes built by older versions to be rebuilt automatically

So that: search and prompt context keep working right after the upgrade
```

**Additional Context:**
```
BM25 indexes are persisted in .memory/mote_bm25.json, .memory/strata/*/bm25.json
and ~/.motes/strata/*/bm25.json. BM25Index has no version field. Loaders:
loadMoteBM25 (cmd/mote/helpers.go:149), StrataManager.loadBM25 (manager.go:590).
Add `Version int` with CurrentBM25Version = 2. Missing (0) or older versions are
rebuilt from nodes/ or chunks.jsonl on load.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Old project index rebuilt on first use

```gherkin
Feature: Self-healing keyword indexes

  Scenario: A project index from an older version is rebuilt on first search
    Given a project whose keyword index was built by an older version
    When  the developer searches
    Then  the project index is rebuilt at the current version
    And   the search returns results scored by the current formula
```

### Scenario 2: Old corpus index rebuilt

```gherkin
  Scenario: A reference corpus index from an older version is rebuilt on first query
    Given a reference corpus whose index was built by an older version
    When  the developer queries that corpus
    Then  the corpus index is rebuilt at the current version
```

### Scenario 3: Current index used as-is

```gherkin
  Scenario: An index at the current version is not rebuilt
    Given a project whose keyword index is at the current version
    When  the developer searches
    Then  the index is not rewritten
```

### Scenario 4: Rebuild source missing

```gherkin
  Scenario: An old corpus index with no source chunks is reported, not silently used
    Given a reference corpus whose old index has no source chunks available
    When  the developer queries that corpus
    Then  the developer is told the corpus must be re-ingested
    But   the old index is not used for scoring
```

### Scenario 5: Rebuild includes global memories

```gherkin
  Scenario: Rebuilding the project index keeps global memories searchable
    Given a project with 10 local memories and 5 global memories
    When  the developer rebuilds the index
    Then  the keyword index covers 15 memories
```

### Scenario 6: Future version index

```gherkin
  Scenario: An index from a newer version is rebuilt rather than misread
    Given a project whose keyword index claims a version newer than this release
    When  the developer searches
    Then  the index is rebuilt at the current version
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 2, 3 | `[x] Written` |
| Boundary condition(s) | 6 | `[x] Written` |
| Error / rejection path(s) | 4 | `[x] Written` |
| Business rule edge case(s) | 5 | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Scenario 6: rebuild or refuse? Rebuilding loses nothing (indexes are derived
   data), but downgrading then upgrading again churns files.
2. Scenario 5: confirm `mote index rebuild` drops global motes today (not yet
   verified). If it already includes them, this scenario is a regression guard.
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1, 3, 6 | developer searches | When | `loadMoteBM25` | v0 → rebuild; current → no write; future → rebuild |
| 2, 4 | corpus queried | When | `StrataManager.loadBM25` | v0 → rebuild from chunks; no chunks → error |
| all | version stamped | Then | `BuildBM25Index` | sets `Version = CurrentBM25Version` |
| 5 | index rebuilt | When | `runIndexRebuild` / `rebuildMoteBM25` | includes `ReadGlobalMotes` |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/strata/bm25_version_test.go
// STORY: STORY-BM25-002
// ================================================================
package strata

import "testing"

func TestBuildBM25Index_StampsCurrentVersion(t *testing.T)                 { t.Fatal("not implemented") }
func TestStrataLoadBM25_LegacyIndexRebuiltFromChunks(t *testing.T)         { t.Fatal("not implemented") }
func TestStrataLoadBM25_LegacyIndexWithoutChunksReturnsError(t *testing.T) { t.Fatal("not implemented") }
func TestStrataLoadBM25_CurrentIndexNotRewritten(t *testing.T)             { t.Fatal("not implemented") }
```

```go
// FILE: cmd/mote/helpers_bm25_version_test.go
package main

import "testing"

func TestLoadMoteBM25_LegacyIndexRebuilt(t *testing.T)      { t.Fatal("not implemented") }
func TestLoadMoteBM25_CurrentIndexNotRewritten(t *testing.T) { t.Fatal("not implemented") }
func TestLoadMoteBM25_FutureVersionRebuilt(t *testing.T)    { t.Fatal("not implemented") }
func TestIndexRebuild_IncludesGlobalMotes(t *testing.T)     { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| `~/.motes` global dir | 5 | `HOME` set to temp dir | Same |
| Legacy index fixture | 1, 2 | `testdata/bm25_v1.json` (no version field) | Same |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Narrative, Three Amigos, coverage, Cardinal Rule, TDD map (before sprint)
- [ ] Unit tests Red → Green → Refactor; acceptance tests Red → Green (during sprint)
- [ ] All scenarios pass in CI; no drift (review)

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Ships in the same release as STORY-BM25-001
- [ ] `docs/internals.md` storage section documents the version field
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- Rebuild cost is O(motes). Fine at today's sizes, and it happens once per index.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| Future versions rebuild rather than error | Indexes are derived data, so rebuilding is lossless |
