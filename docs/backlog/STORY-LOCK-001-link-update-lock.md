# STORY-LOCK-001 — Linking and updating the same mote never lose writes

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-LOCK-001` |
| **Epic / Feature** | Lock discipline (Remediation wave 5) |
| **Persona / Role** | Tara, a developer running parallel agents on one project |
| **Priority** | `[ ] Critical  [x] High  [ ] Medium  [ ] Low` |
| **Story Points** | 3 |
| **Sprint** | Remediation wave 5 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer whose agents edit and link memories at the same time

I want:  every change to a memory preserved when two happen together

So that: links and status updates from parallel agents never silently vanish
```

**Additional Context:**
```
LinkLocked (mote_manager.go:1912) takes only LockOps(). Update() and Claim()
take only LockMote(id). The locks are disjoint, so a concurrent link and update
of the same mote can each read-modify-write the file and lose the other's change.
Also: cmd_update.go:208-238 reads m.Tags/m.Acceptance outside LockMote, and
prepareBatchForProcessing applies a leftover .processing file before taking
LockBatch().
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Concurrent link and update

```gherkin
Feature: Consistent concurrent edits

  Scenario: A link and a status change on the same memory both persist
    Given a memory with status "active" and no links
    When  one agent links it to another memory while a second agent marks it completed at the same time
    Then  the memory is completed
    And   the memory has the new link
```

### Scenario 2: Repeated contention

```gherkin
  Scenario: Many interleaved links and updates lose nothing
    Given a memory and 20 other memories
    When  20 agents each link it to a different memory while 20 agents each add a different tag at the same time
    Then  the memory has all 20 links and all 20 tags
```

### Scenario 3: Different memories stay parallel

```gherkin
  Scenario: Edits to different memories don't wait on each other
    Given two unrelated memories
    When  one agent updates the first while another updates the second
    Then  neither edit waits for the other's lock
```

### Scenario 4: Lock timeout

```gherkin
  Scenario: An edit blocked by a stuck lock fails clearly
    Given a memory whose lock has been held for longer than 10 seconds [NEEDS CONFIRMATION]
    When  an agent tries to update it
    Then  the update fails with a message naming the locked memory
    But   the memory is unchanged
```

### Scenario 5: Leftover batch processed under lock

```gherkin
  Scenario: A leftover access batch from a crash is applied exactly once
    Given a leftover access batch from an interrupted flush
    When  two agents flush access data at the same time
    Then  each leftover record is applied exactly once
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 3 | `[x] Written` |
| Boundary condition(s) | 2 | `[x] Written` |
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
1. Lock ordering for links: always lock source and target mote locks in ID order to
   avoid deadlock, then the ops/index lock. Agreed?
2. Move .lock files to .memory/.locks/ in this story or a separate one?
3. Does Scenario 4 match the current lock-acquire timeout, or do we need one?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1, 2 | link while update | When | `LinkLocked` (takes mote locks for source+target in ID order) | link+update both persist; 20×20 stress |
| 3 | different memories | When | `LockMote` | no shared lock between unrelated IDs |
| 4 | stuck lock | When | `LockMote` acquire timeout | error names ID; file unchanged |
| 5 | concurrent flush | When | `prepareBatchForProcessing` | leftover processed under `LockBatch` exactly once |
| — | update reads | — | `cmd_update` read-modify-write | reads happen inside `LockMote` |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/core/mote_manager_link_lock_test.go
// STORY: STORY-LOCK-001
// Run with -race.
// ================================================================
package core

import "testing"

func TestLinkLocked_ConcurrentWithUpdatePreservesBoth(t *testing.T) { t.Fatal("not implemented") }
func TestLinkLocked_StressLinksAndTags(t *testing.T)                { t.Fatal("not implemented") }
func TestLinkLocked_LockOrderNoDeadlock(t *testing.T)               { t.Fatal("not implemented") }
func TestLockMote_UnrelatedIDsIndependent(t *testing.T)             { t.Fatal("not implemented") }
func TestLockMote_TimeoutErrorNamesMote(t *testing.T)               { t.Fatal("not implemented") }
func TestPrepareBatch_LeftoverProcessedOnceUnderLock(t *testing.T)  { t.Fatal("not implemented") }
```

```go
// FILE: cmd/mote/cmd_update_lock_test.go
package main

import "testing"

func TestUpdate_TagMergeHappensInsideMoteLock(t *testing.T) { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| File locks | All | Real locks in temp root, goroutines | Same, plus separate processes for one acceptance test |
| Clock / timeout | 4 | Short configurable timeout | Same |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Before sprint: narrative, Three Amigos (lock-order decision), coverage, TDD map
- [ ] During sprint: Red → Green → Refactor under `-race`
- [ ] Review: CI green; stress test stable over 20 runs `[NEEDS CONFIRMATION]`

---

## 9. Definition of Done

- [ ] All tests pass in CI with `-race`; `go vet ./...` clean
- [ ] Lock hierarchy documented in `docs/internals.md`
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- dream.ApplyVision writes motes too. Audit it for the same lock in a follow-up.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| 10 s lock timeout | Longer than any normal edit and shorter than a hook timeout |
| 20 stable runs | Catches flaky interleavings without slowing CI too much |
