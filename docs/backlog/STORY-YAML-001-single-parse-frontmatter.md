# STORY-YAML-001 — Frontmatter is parsed once and unknown keys survive

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-YAML-001` |
| **Epic / Feature** | Storage correctness and performance (Remediation wave 4) |
| **Persona / Role** | Tara, a developer who adds custom metadata to memories |
| **Priority** | `[ ] Critical  [ ] High  [x] Medium  [ ] Low` |
| **Story Points** | 3 |
| **Sprint** | Remediation wave 4 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer who records custom metadata keys on memories

I want:  those keys kept when motes updates the memory, and reads to be fast

So that: my metadata isn't silently erased, and large projects stay responsive
```

**Additional Context:**
```
ParseMote (mote.go:251) runs yaml.Unmarshal twice: into Mote, and into
RawFrontmatter (used by --metadata-field / --has-metadata-key to tell `key: ""`
apart from a missing key, STORY-MQRY-001). RawFrontmatter is `yaml:"-"`, so
unknown keys are dropped by SerializeMote.
The review's suggested `Extra map[string]any yaml:",inline"` is NOT sufficient:
inline maps only capture keys the struct doesn't define, which breaks presence
detection for typed keys. Approach: parse once into a yaml.Node, then decode the
node into Mote and into the raw map, and keep unknown keys for serialization.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Custom keys survive an update

```gherkin
Feature: Faithful frontmatter round-trip

  Scenario: A custom metadata key is kept when a memory is updated
    Given a memory with the custom metadata key "jira" set to "ENG-42"
    When  the developer changes the memory's status
    Then  the memory still has "jira" set to "ENG-42"
```

### Scenario 2: Explicit empty vs missing

```gherkin
  Scenario: Metadata queries distinguish an explicitly empty key from a missing one
    Given one memory with "owner" explicitly empty and one memory without "owner"
    When  the developer lists memories that have the "owner" key
    Then  only the memory with the explicitly empty "owner" is listed
```

### Scenario 3: Typed keys keep presence semantics

```gherkin
  Scenario: Presence queries work for built-in fields too
    Given one memory with an explicitly empty action and one memory without an action
    When  the developer lists memories that have the "action" key
    Then  only the memory with the explicitly empty action is listed
```

### Scenario 4: Malformed frontmatter

```gherkin
  Scenario: A memory with malformed frontmatter is reported, not partially loaded
    Given a memory file whose frontmatter is not valid YAML
    When  the memory is read
    Then  the read fails naming the file
```

### Scenario 5: Faster reads

```gherkin
  Scenario: Parsing a memory takes measurably less time than before
    Given the benchmark memory fixture
    When  the parse benchmark runs
    Then  time per parse is at least 25% [NEEDS CONFIRMATION] lower than the recorded baseline
```

### Scenario 6: Unknown key order is stable

```gherkin
  Scenario: Re-saving an unchanged memory doesn't reorder custom keys
    Given a memory with custom keys "zeta" then "alpha"
    When  the memory is saved without changes
    Then  the saved file lists "zeta" before "alpha"
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 2 | `[x] Written` |
| Boundary condition(s) | 3, 6 | `[x] Written` |
| Error / rejection path(s) | 4 | `[x] Written` |
| Business rule edge case(s) | 5 (performance) | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Is Scenario 6 (key order) required, or is any stable order acceptable?
2. The review's "~50% speedup" is unmeasured. Record a baseline before starting.
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1, 6 | memory updated/saved | When | `SerializeMote` + new `Mote.extra` (unknown keys, ordered) | unknown key kept; order kept |
| 2, 3 | list with key | When | `ParseMote` (single node decode) + `matchesMetadata` | explicit empty vs absent, custom and typed |
| 4 | memory read | When | `ParseMote` | invalid YAML → error with path |
| 5 | parse benchmark | When | `BenchmarkParseMote` | baseline vs new |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/core/mote_roundtrip_test.go
// STORY: STORY-YAML-001
// ================================================================
package core

import "testing"

func TestSerializeMote_PreservesUnknownKeys(t *testing.T)         { t.Fatal("not implemented") }
func TestSerializeMote_PreservesUnknownKeyOrder(t *testing.T)     { t.Fatal("not implemented") }
func TestParseMote_RawFrontmatterExplicitEmptyCustomKey(t *testing.T) { t.Fatal("not implemented") }
func TestParseMote_RawFrontmatterExplicitEmptyTypedKey(t *testing.T)  { t.Fatal("not implemented") }
func TestParseMote_InvalidYAMLErrorNamesFile(t *testing.T)        { t.Fatal("not implemented") }

func BenchmarkParseMote(b *testing.B) { b.Skip("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| `gopkg.in/yaml.v3` Node API | All | Real | Real |
| Bench baseline | 5 | `bench/baseline.txt` refreshed on the same machine | `benchstat` comparison |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Before sprint: baseline recorded; narrative, Three Amigos, coverage, TDD map
- [ ] During sprint: Red → Green → Refactor
- [ ] Review: CI green; metadata-query tests from STORY-MQRY-001 still pass

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Benchmark delta recorded in the PR
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- Rejected alternative: `yaml:",inline"` Extra map (breaks typed-key presence).
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| 25% parse-time improvement | Conservative. Removing one of two unmarshals shouldn't double the speed, because node decoding still costs something |
