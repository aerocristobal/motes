# STORY-ACCS-001 — Primed and inspect-only reads don't count as accesses

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-ACCS-001` |
| **Epic / Feature** | Retrieval quality (Remediation wave 1) |
| **Persona / Role** | Tara, a developer relying on primed context |
| **Priority** | `[x] Critical  [ ] High  [ ] Medium  [ ] Low` |
| **Story Points** | 2 |
| **Sprint** | Remediation wave 1 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer whose agent is primed with memories at session start

I want:  only memories my agent actually used to gain popularity

So that: priming reflects what is useful, instead of re-priming the same
         memories forever because they were primed before
```

**Additional Context:**
```
`mote prime` logs Primed=true entries, and `mote show --execution-only` logs
Action="read_execution". processAndApplyBatch (mote_manager.go:1414) ignores both
fields. It bumps AccessCount, sets LastAccessed=now and writes a snapshot for
every entry. Scoring rewards AccessCount (retrieval bonus) and LastAccessed
(recency), so primed motes reinforce themselves. session-end also treats primed
IDs as session motes (cmd_session_end.go:110).
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: A real read counts

```gherkin
Feature: Access tracking reflects genuine use

  Scenario: Reading a memory increases its access count
    Given a memory that has been accessed 3 times
    When  a pending full read of that memory is applied
    Then  the memory has been accessed 4 times
    And   its last-accessed time is the time of the read
```

### Scenario 2: Being primed doesn't count

```gherkin
  Scenario: Priming a memory leaves its access history unchanged
    Given a memory that has been accessed 3 times and was last accessed 10 days ago
    When  a pending primed record for that memory is applied
    Then  the memory has still been accessed 3 times
    And   its last-accessed time is still 10 days ago
    And   no snapshot is saved for that memory
```

### Scenario 3: Inspect-only reads don't count

```gherkin
  Scenario: Inspecting execution metadata leaves access history unchanged
    Given a memory that has been accessed 3 times
    When  a pending inspect-only read of that memory is applied
    Then  the memory has still been accessed 3 times
```

### Scenario 4: Mixed records for one memory

```gherkin
  Scenario: Only genuine reads count when records are mixed
    Given a memory that has been accessed 0 times
    And   the pending log holds 2 primed records and 1 full read for that memory
    When  the pending log is applied
    Then  the memory has been accessed 1 time
```

### Scenario 5: Legacy records still count

```gherkin
  Scenario: Records written before read kinds existed count as full reads
    Given a pending record for a memory with no primed flag and no read kind
    When  the pending log is applied
    Then  the memory's access count increases by 1
```

### Scenario 6: Primed-only memories are not session memories

```gherkin
  Scenario: Session summary lists only memories that were actually read
    Given 4 memories were primed and 1 memory was read this session
    When  the developer runs the full session-end
    Then  no session summary memory is created
```

### Scenario 7: Malformed records are skipped

```gherkin
  Scenario: A corrupt record does not block the others
    Given the pending log holds 1 unreadable line and 1 full read of a memory
    When  the pending log is applied
    Then  the memory's access count increases by 1
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 2, 3, 5 | `[x] Written` |
| Boundary condition(s) | 4 | `[x] Written` |
| Error / rejection path(s) | 7 | `[x] Written` |
| Business rule edge case(s) | 6 | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Should existing inflated AccessCount values be reset or decayed by a one-off
   migration? (The report cites 618 accesses on one stub. Not verifiable here,
   because .memory/ is gitignored.)
2. Should primed records feed a separate `PrimeCount` for hit-rate analytics?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1–5, 7 | pending log is applied | When | `MoteManager.processAndApplyBatch` | full read counts; primed skipped; read_execution skipped; mixed; legacy; malformed line |
| 2 | no snapshot saved | Then | `processAndApplyBatch` | `SaveSnapshot` not called for skipped-only motes |
| 2 | file untouched | Then | `processAndApplyBatch` | node file mtime and bytes unchanged |
| 6 | session-end collects session motes | When | `collectSessionMoteIDs` (extracted from `runSessionEndInner`) | primed excluded; read_execution excluded; full reads included |
| all | classify entry | — | new `AccessBatchEntry.CountsAsAccess()` | `Primed`→false; `Action=="read_execution"`→false; `""`/`"read"`→true |

---

## 6. TDD Unit Test Scaffold (Per Component)

### Component: `AccessBatchEntry.CountsAsAccess` + `processAndApplyBatch` (internal/core)

```go
// ================================================================
// FILE: internal/core/access_batch_kind_test.go
// STORY: STORY-ACCS-001
// ================================================================
package core

import "testing"

func TestCountsAsAccess(t *testing.T) {
	cases := []struct {
		name  string
		entry AccessBatchEntry
		want  bool
	}{
		{"legacy entry", AccessBatchEntry{}, true},
		{"explicit read", AccessBatchEntry{Action: "read"}, true},
		{"primed", AccessBatchEntry{Primed: true}, false},
		{"read_execution", AccessBatchEntry{Action: "read_execution"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Fatal("not implemented")
		})
	}
}

func TestProcessAndApplyBatch_FullReadIncrementsCount(t *testing.T)        { t.Fatal("not implemented") }
func TestProcessAndApplyBatch_PrimedLeavesCountAndTimestamp(t *testing.T) { t.Fatal("not implemented") }
func TestProcessAndApplyBatch_PrimedWritesNoSnapshot(t *testing.T)        { t.Fatal("not implemented") }
func TestProcessAndApplyBatch_ReadExecutionSkipped(t *testing.T)          { t.Fatal("not implemented") }
func TestProcessAndApplyBatch_MixedCountsOnlyFullReads(t *testing.T)      { t.Fatal("not implemented") }
func TestProcessAndApplyBatch_MalformedLineSkipped(t *testing.T)          { t.Fatal("not implemented") }
```

### Component: `collectSessionMoteIDs` (cmd/mote/cmd_session_end.go)

```go
// FILE: cmd/mote/cmd_session_end_collect_test.go
package main

import "testing"

func TestCollectSessionMoteIDs_ExcludesPrimed(t *testing.T)        { t.Fatal("not implemented") }
func TestCollectSessionMoteIDs_ExcludesReadExecution(t *testing.T) { t.Fatal("not implemented") }
func TestCollectSessionMoteIDs_DedupesFullReads(t *testing.T)      { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| `.access_batch.jsonl` | All | Write fixture lines to temp root | Same |
| Snapshot store | 2 | Inspect `.snapshots/` dir | Inspect dir. Optional spy if extracted |
| Clock | 1, 2 | Fixed RFC3339 timestamps in fixtures | Same |

---

## 8. Integration Checklist: BDD + TDD

### Before Sprint
- [ ] Narrative complete
- [ ] Three Amigos done
- [ ] All scenario types present
- [ ] Cardinal Rule applied
- [ ] TDD map drafted

### During Sprint
- [ ] Acceptance tests Red → Green
- [ ] Unit tests Red → Green → Refactor
- [ ] `bash scripts/test.sh` green

### Sprint Review
- [ ] All scenarios pass in CI
- [ ] No unexplained skips
- [ ] No drift between scenarios and behaviour

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Coverage of changed files ≥ 80% `[NEEDS CONFIRMATION]`
- [ ] Code reviewed
- [ ] `docs/internals.md` access-tracking section updated
- [ ] Product owner accepted
- [ ] No TODOs or commented-out code

---

## 10. Notes and Observations

```
- Pairs naturally with STORY-HOOK-001 (same batch file, same wave).
- Decide on existing-data cleanup (Open Question 1) before release notes are written.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| Legacy entries count as full reads | Matches the existing comment on `AccessBatchEntry.Action` |
| 80% coverage | No team threshold documented |
