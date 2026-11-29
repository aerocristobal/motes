# STORY-HARD-002 — Search JSON output is always valid

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-HARD-002` |
| **Epic / Feature** | Machine-readable output (Remediation wave 4) |
| **Persona / Role** | Aisha, a scripting user who pipes `mote search --json` into tools |
| **Priority** | `[ ] Critical  [ ] High  [x] Medium  [ ] Low` |
| **Story Points** | 1 |
| **Sprint** | Remediation wave 4 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    script author consuming search results as JSON

I want:  the output to be valid JSON whatever I search for

So that: my pipelines never break on an unusual query
```

**Additional Context:**
```
cmd_search.go:144 builds the empty-results payload by string concatenation:
`{"query":"` + query + `","results":[]}`. A query containing `"` or `\` breaks
the JSON. The non-empty path already marshals properly. Use the same encoder
for both, and check the payload against the shape documented in
docs/JSON_SCHEMA.md.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario Outline: Any query yields valid JSON when nothing matches

```gherkin
Feature: Valid JSON search output

  Scenario Outline: Searching with no matches returns valid JSON echoing the query
    Given a project with no memories matching <query>
    When  the user searches for <query> with JSON output
    Then  the output is valid JSON
    And   the reported query equals <query>
    And   the reported results are empty

    Examples:
      | query                 |
      | plain words           |
      | say "hello"           |
      | back\slash            |
      | line1\nline2          |
      | émoji 🚀              |
```

### Scenario 1: Results path unchanged

```gherkin
  Scenario: Searching with matches returns the same JSON shape
    Given a project with a memory matching "bm25"
    When  the user searches for "bm25" with JSON output
    Then  the output is valid JSON with one result
```

### Scenario 2: Empty query

```gherkin
  Scenario: An empty query is rejected with a clear message
    When  the user searches for an empty string with JSON output
    Then  the command reports that a query is required
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | Outline row 1 | `[x] Written` |
| Alternative success path(s) | 1 | `[x] Written` |
| Boundary condition(s) | Outline rows 2–5 | `[x] Written` |
| Error / rejection path(s) | 2 | `[x] Written` |
| Business rule edge case(s) | N/A: no business rules beyond encoding | `[x] N/A` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Scenario 2: confirm current behaviour for an empty query. Keep it if it's
   already an error.
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| Outline, 1 | searches with JSON | When | `runSearch` JSON branch → shared `writeSearchJSON(w, query, results)` | quotes; backslash; newline; unicode; non-empty |
| 2 | empty query | When | `runSearch` arg validation | error message |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: cmd/mote/cmd_search_json_test.go
// STORY: STORY-HARD-002
// ================================================================
package main

import "testing"

func TestWriteSearchJSON_EmptyResultsValidForSpecialQueries(t *testing.T) {
	for _, q := range []string{"plain words", `say "hello"`, `back\slash`, "line1\nline2", "émoji 🚀"} {
		t.Run(q, func(t *testing.T) { t.Fatal("not implemented") })
	}
}

func TestWriteSearchJSON_WithResultsValid(t *testing.T) { t.Fatal("not implemented") }
func TestRunSearch_EmptyQueryRejected(t *testing.T)     { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| stdout | All | Cobra command with buffer | `io.Writer` param |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Before sprint: narrative, Three Amigos, coverage, TDD map
- [ ] During sprint: Red → Green → Refactor
- [ ] Review: CI green; JSON shape still matches docs/JSON_SCHEMA.md

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] No remaining string-concatenated JSON in `cmd/mote` (grep check)
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- While here, grep cmd/mote for other `fmt.Print*("{\"` patterns.
```

## Assumptions to confirm

None.
