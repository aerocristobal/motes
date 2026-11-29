# STORY-HARD-001 — Concurrent writers never corrupt each other's files

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-HARD-001` |
| **Epic / Feature** | Write safety (Remediation wave 4) |
| **Persona / Role** | Tara, a developer running several agents on one project |
| **Priority** | `[ ] Critical  [x] High  [ ] Medium  [ ] Low` |
| **Story Points** | 1 |
| **Sprint** | Remediation wave 4 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer with multiple agents writing to the same project memory

I want:  every file write to land completely or not at all, even under contention

So that: indexes and memories are never left half-written or lost
```

**Additional Context:**
```
AtomicWrite (internal/core/atomic.go) writes to a fixed `path + ".tmp"`, then
renames it. Two concurrent writers share the temp file: one truncates the other's
bytes, and the loser's rename fails with ENOENT. Fix: os.CreateTemp in the same
directory, write, fsync [NEEDS CONFIRMATION], chmod, rename, and remove the temp
on any error.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Single write

```gherkin
Feature: Atomic file writes

  Scenario: A write replaces the file with the new content
    Given a file with old content
    When  new content is written atomically
    Then  the file contains exactly the new content
    And   the file keeps the requested permissions
```

### Scenario 2: Concurrent writers

```gherkin
  Scenario: Many simultaneous writes leave one complete version
    Given 20 writers each holding distinct content for the same file
    When  all writers write atomically at the same time
    Then  every write reports success
    And   the file contains exactly one writer's complete content
```

### Scenario 3: No leftovers

```gherkin
  Scenario: Successful writes leave no temporary files behind
    When  50 atomic writes complete in a directory
    Then  the directory contains no temporary files
```

### Scenario 4: Failure cleans up

```gherkin
  Scenario: A write into a read-only directory fails and leaves no debris
    Given a target directory that cannot be written to
    When  content is written atomically
    Then  the write reports an error
    And   no temporary file remains
    But   the original file is unchanged
```

### Scenario 5: New file

```gherkin
  Scenario: Writing to a path that does not exist creates it
    Given no file exists at the target path
    When  content is written atomically
    Then  the file exists with the content
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 5 | `[x] Written` |
| Boundary condition(s) | 2 | `[x] Written` |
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
1. fsync before rename: worth the latency on hot paths (access-batch flush writes
   many files)?
2. Windows: os.Rename over an existing file can fail if the target is open. Is that
   in scope?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1–5 | written atomically | When | `core.AtomicWrite` | replace; perms; 20 goroutines; no `.tmp*` leftovers; RO dir error + cleanup; new file |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/core/atomic_concurrency_test.go
// STORY: STORY-HARD-001
// ================================================================
package core

import "testing"

func TestAtomicWrite_ReplacesContent(t *testing.T)         { t.Fatal("not implemented") }
func TestAtomicWrite_KeepsPermissions(t *testing.T)        { t.Fatal("not implemented") }
func TestAtomicWrite_ConcurrentWritersAllSucceed(t *testing.T) { t.Fatal("not implemented") }
func TestAtomicWrite_ConcurrentResultIsOneWholeVersion(t *testing.T) { t.Fatal("not implemented") }
func TestAtomicWrite_LeavesNoTempFiles(t *testing.T)       { t.Fatal("not implemented") }
func TestAtomicWrite_ReadOnlyDirErrorsAndCleansUp(t *testing.T) { t.Fatal("not implemented") }
func TestAtomicWrite_CreatesMissingFile(t *testing.T)      { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| Filesystem | All | `t.TempDir()` | Same; `chmod 0555` for RO (skip as root) |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Before sprint: narrative, Three Amigos, coverage, TDD map
- [ ] During sprint: Red → Green → Refactor; run under `-race`
- [ ] Review: CI green; no drift

---

## 9. Definition of Done

- [ ] All tests pass in CI (with `-race`); `go vet ./...` clean
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- The read-only-dir test must be skipped when running as root, because CI
  containers often run as root.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| fsync before rename | Durability across a crash. Confirm the latency cost is acceptable |
| 20 concurrent writers | Enough contention to reproduce the shared-temp race reliably |
