# STORY-TAG-001 — Compound tags match prompts

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-TAG-001` |
| **Epic / Feature** | Retrieval quality (Remediation wave 5) |
| **Persona / Role** | Tara, a developer who tags memories with names like `session-end` and `claude-cli` |
| **Priority** | `[ ] Critical  [ ] High  [x] Medium  [ ] Low` |
| **Story Points** | 2 |
| **Sprint** | Remediation wave 5 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer who uses hyphenated, dotted or underscored tags

I want:  prompts that mention those tags to seed memories carrying them

So that: my most precise tags work as well as single-word ones
```

**Additional Context:**
```
ValidateTag allows [a-zA-Z0-9._-]+, but extractKeywords (seed.go:349) splits on
every non-alphanumeric character. "session-end" becomes "session" and "end", and
tagOverlap (exact match) never hits the tag "session-end". Separately,
core.MatchedTags (seed.go:180) is unused, and callers pass all prompt keywords as
MatchedTags into scoring.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario Outline: Compound tags match as written

```gherkin
Feature: Compound tag matching

  Scenario Outline: A prompt mentioning a compound tag seeds memories with that tag
    Given a memory tagged "<tag>"
    When  the developer's prompt mentions "<mention>"
    Then  the memory is selected as a seed

    Examples:
      | tag          | mention         |
      | session-end  | session-end     |
      | claude-cli   | Claude-CLI      |
      | go1.25       | go1.25          |
      | read_cache   | read_cache      |
```

### Scenario 1: Parts still match single-word tags

```gherkin
  Scenario: A compound word in a prompt still matches tags for its parts
    Given a memory tagged "session"
    When  the developer's prompt mentions "session-end"
    Then  the memory is selected as a seed
```

### Scenario 2: No false compound match

```gherkin
  Scenario: Mentioning only one part doesn't match a compound tag exactly
    Given a memory tagged "session-end" and nothing else
    When  the developer's prompt mentions only "session"
    Then  the memory is not credited with an exact tag match
```

### Scenario 3: Trailing punctuation

```gherkin
  Scenario: Sentence punctuation after a compound tag doesn't block the match
    Given a memory tagged "claude-cli"
    When  the developer's prompt ends with "use claude-cli."
    Then  the memory is selected as a seed
```

### Scenario 4: Only real tags earn the rarity bonus

```gherkin
  Scenario: Ordinary prompt words don't earn a tag-rarity bonus
    Given a prompt containing the word "please" which is no memory's tag
    When  memories are scored for that prompt
    Then  "please" contributes nothing to any memory's tag-rarity bonus
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | Outline | `[x] Written` |
| Alternative success path(s) | 1 | `[x] Written` |
| Boundary condition(s) | 3 | `[x] Written` |
| Error / rejection path(s) | 2 | `[x] Written` |
| Business rule edge case(s) | 4 | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Scenario 2: should a partial match earn a reduced boost (e.g. 0.5×) [NEEDS CONFIRMATION],
   or none?
2. Scenario 4 changes absolute scores (today the bonus is uniform across motes in a
   traversal, so ranking barely moves). Check the min-relevance threshold isn't
   pushed out of balance.
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| Outline, 1–3 | prompt mentions | When | `extractKeywords` (emit compound token + parts; trim trailing punctuation) | hyphen; dot; underscore; case; trailing period |
| Outline, 2 | seed selected | Then | `tagOverlap` / `matchKeywordsToTags` | compound exact; part-only no exact |
| 4 | memories scored | When | callers of `GraphTraverser.Traverse` → `core.MatchedTags` | only real tags passed; non-tag words excluded |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/core/seed_compound_tags_test.go
// STORY: STORY-TAG-001
// ================================================================
package core

import "testing"

func TestExtractKeywords_KeepsCompoundAndParts(t *testing.T) {
	for _, in := range []string{"session-end", "Claude-CLI", "go1.25", "read_cache", "use claude-cli."} {
		t.Run(in, func(t *testing.T) { t.Fatal("not implemented") })
	}
}

func TestTagOverlap_CompoundExactMatch(t *testing.T)        { t.Fatal("not implemented") }
func TestTagOverlap_PartOnlyNotExact(t *testing.T)          { t.Fatal("not implemented") }
func TestMatchedTags_ExcludesNonTagWords(t *testing.T)      { t.Fatal("not implemented") }
func TestTraverseCallers_PassOnlyMatchedTags(t *testing.T)  { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| Tag stats | 4 | Temp project with known tags | In-memory `tagStats` map |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Before sprint: narrative, Three Amigos, coverage, TDD map
- [ ] During sprint: Red → Green → Refactor
- [ ] Review: CI green; golden queries (STORY-BM25-001) don't regress

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- Keyword extraction is shared with prompt-context and BM25 queries. Run the golden
  fixture to catch side effects.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| No partial-match boost | Simplest rule. Revisit if recall drops |
