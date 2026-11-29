# STORY-IDX-001 — Re-linked edges reappear without a rebuild

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-IDX-001` |
| **Epic / Feature** | Graph integrity (Remediation wave 5) |
| **Persona / Role** | Tara, a developer who reorganises links between memories |
| **Priority** | `[ ] Critical  [x] High  [ ] Medium  [ ] Low` |
| **Story Points** | 2 |
| **Sprint** | Remediation wave 5 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer who removes a link and later adds it back

I want:  the link to be present as soon as I add it again

So that: the graph reflects my latest decision without a manual rebuild
```

**Additional Context:**
```
IndexManager.Load (index.go:115) marks every tombstoned edge key in a set for the
whole file, then filters all additions against it. An edge that was added, removed,
then re-added stays hidden until `mote index rebuild`. Fix: replay index.jsonl in
order, so the last event per edge key wins.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Re-link after unlink

```gherkin
Feature: Edge history replays in order

  Scenario: A link removed and then added again is present
    Given memory A was linked to memory B, then unlinked
    When  the developer links A to B again
    Then  the graph shows A linked to B
```

### Scenario 2: Unlink still works

```gherkin
  Scenario: A link added and then removed is absent
    Given memory A was linked to memory B
    When  the developer unlinks A from B
    Then  the graph does not show A linked to B
```

### Scenario Outline: Last event wins

```gherkin
  Scenario Outline: The most recent change to a link decides whether it exists
    Given the link history for A to B is "<history>"
    When  the graph is loaded
    Then  A linked to B is <present>

    Examples:
      | history                            | present |
      | add                                | present |
      | add, remove                        | absent  |
      | add, remove, add                   | present |
      | add, remove, add, remove           | absent  |
      | remove                             | absent  |
```

### Scenario 3: Different link types are independent

```gherkin
  Scenario: Removing one kind of link leaves another kind between the same memories
    Given A "relates_to" B and A "depends_on" B
    When  the developer removes the "relates_to" link
    Then  A still "depends_on" B
```

### Scenario 4: Corrupt lines are skipped

```gherkin
  Scenario: An unreadable history line doesn't hide later links
    Given the link history has an unreadable line followed by "add A to B"
    When  the graph is loaded
    Then  A linked to B is present
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 2 | `[x] Written` |
| Boundary condition(s) | Outline | `[x] Written` |
| Error / rejection path(s) | 4 | `[x] Written` |
| Business rule edge case(s) | 3 | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Is file order a reliable chronology, given concurrent appends under the index
   lock? If not, add a sequence number or timestamp to Edge.
2. Should Load compact the file when tombstones exceed some ratio?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1–4, Outline | graph loaded | When | `IndexManager.Load` (ordered replay) | every Outline row; per-type independence; malformed line skipped |
| 1 | developer links again | When | `MoteManager.Link` | appends add event after tombstone |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/core/index_replay_test.go
// STORY: STORY-IDX-001
// ================================================================
package core

import "testing"

func TestIndexLoad_LastEventWins(t *testing.T) {
	cases := []struct {
		name    string
		history []string // "add" | "remove"
		present bool
	}{
		{"add", []string{"add"}, true},
		{"add remove", []string{"add", "remove"}, false},
		{"add remove add", []string{"add", "remove", "add"}, true},
		{"add remove add remove", []string{"add", "remove", "add", "remove"}, false},
		{"remove only", []string{"remove"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { t.Fatal("not implemented") })
	}
}

func TestIndexLoad_EdgeTypesIndependent(t *testing.T)   { t.Fatal("not implemented") }
func TestIndexLoad_MalformedLineSkipped(t *testing.T)   { t.Fatal("not implemented") }
func TestLink_RelinkAfterUnlinkVisibleWithoutRebuild(t *testing.T) { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| `index.jsonl` | All | Real file in temp root | Hand-written fixture lines |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Before sprint: narrative, Three Amigos, coverage, TDD map
- [ ] During sprint: Red → Green → Refactor
- [ ] Review: CI green; no drift

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- Duplicate adds of the same key should yield one edge. Check this while replaying.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| File order is chronology | True if every append holds the index lock. Verify that in discovery |
