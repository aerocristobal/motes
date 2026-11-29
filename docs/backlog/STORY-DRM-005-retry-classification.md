# STORY-DRM-005 — Rate-limit errors are retried

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-DRM-005` |
| **Epic / Feature** | Dream cycle integrity (Remediation wave 2) |
| **Persona / Role** | Daniel, a maintainer running dream cycles against rate-limited providers |
| **Priority** | `[ ] Critical  [ ] High  [x] Medium  [ ] Low` |
| **Story Points** | 1 |
| **Sprint** | Remediation wave 2 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    maintainer whose dream batches sometimes hit provider limits

I want:  temporary failures retried and permanent ones failed fast

So that: a run isn't lost to a rate limit, and I don't pay for retrying requests
         that can never succeed
```

**Additional Context:**
```
IsTransientError (retry.go:70) checks permanent indicators ("400", "401", ...)
by substring BEFORE transient ones. "429: exceeded 4000 RPM" and
"dial tcp 127.0.0.1:4000: timeout" both contain "400" and are wrongly treated as
permanent. Matching should use the status code as a standalone token, and should
check transient signals first.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario Outline: Error classification

```gherkin
Feature: Retry classification for provider errors

  Scenario Outline: Provider errors are classified as temporary or permanent
    Given the provider fails with "<message>"
    When  the failure is classified
    Then  it is treated as <outcome>

    Examples:
      | message                                       | outcome   |
      | status 429: rate limit exceeded               | temporary |
      | status 429: exceeded 4000 RPM                 | temporary |
      | dial tcp 127.0.0.1:4000: i/o timeout          | temporary |
      | status 503: overloaded                        | temporary |
      | status 400: invalid request                   | permanent |
      | status 401: unauthorized                      | permanent |
      | gemini response blocked: SAFETY               | permanent |
      | prompt has 14000 tokens                       | permanent |
```

### Scenario 1: Temporary failure then success

```gherkin
  Scenario: A batch that hits a rate limit once succeeds on retry
    Given the provider rejects the first request with a rate limit
    And   accepts the second request
    When  the batch runs
    Then  the batch succeeds after 1 retry
```

### Scenario 2: Permanent failure is not retried

```gherkin
  Scenario: An invalid-request failure is not retried
    Given the provider rejects every request as invalid
    When  the batch runs
    Then  the batch fails after 1 attempt
```

### Scenario 3: Retries are bounded

```gherkin
  Scenario: Persistent rate limiting stops after the configured retry limit
    Given the provider rejects every request with a rate limit
    And   the retry limit is 3
    When  the batch runs
    Then  the batch fails after 4 attempts
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | Outline | `[x] Written` |
| Boundary condition(s) | 3 | `[x] Written` |
| Error / rejection path(s) | 2 | `[x] Written` |
| Business rule edge case(s) | Outline (4000 RPM, :4000, unknown → permanent) | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Should invokers return a typed error carrying the HTTP status, so classification
   doesn't depend on message text at all? (Preferred long term.)
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| Outline | failure classified | When | `IsTransientError` | every Examples row; word-boundary status match |
| 1–3 | batch runs | When | `RetryPolicy` / retry loop | succeeds after retry; no retry on permanent; bounded attempts |

---

## 6. TDD Unit Test Scaffold (Per Component)

```go
// ================================================================
// FILE: internal/dream/retry_classify_test.go
// STORY: STORY-DRM-005
// ================================================================
package dream

import (
	"errors"
	"testing"
)

func TestIsTransientError_Classification(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"status 429: rate limit exceeded", true},
		{"status 429: exceeded 4000 RPM", true},
		{"dial tcp 127.0.0.1:4000: i/o timeout", true},
		{"status 503: overloaded", true},
		{"status 400: invalid request", false},
		{"status 401: unauthorized", false},
		{"gemini response blocked: SAFETY", false},
		{"prompt has 14000 tokens", false},
	}
	for _, tc := range cases {
		t.Run(tc.msg, func(t *testing.T) {
			_ = errors.New(tc.msg)
			t.Fatal("not implemented")
		})
	}
}

func TestRetry_SucceedsAfterOneTransientFailure(t *testing.T) { t.Fatal("not implemented") }
func TestRetry_PermanentFailureNotRetried(t *testing.T)       { t.Fatal("not implemented") }
func TestRetry_StopsAtRetryLimit(t *testing.T)                { t.Fatal("not implemented") }
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| Provider `Invoker` | 1–3 | Fake invoker with a scripted error sequence | Same |
| Backoff sleep | 1, 3 | Zero-delay `RetryPolicy` | Same |

---

## 8. Integration Checklist: BDD + TDD

- [ ] Narrative, Three Amigos, coverage, Cardinal Rule, TDD map (before sprint)
- [ ] Unit tests Red → Green → Refactor (during sprint)
- [ ] All scenarios pass in CI (review)

---

## 9. Definition of Done

- [ ] All tests pass in CI; `go vet ./...` clean
- [ ] Code reviewed, product owner accepted

---

## 10. Notes and Observations

```
- "prompt has 14000 tokens" must stay permanent. It guards against loosening the
  matcher so far that any "400" substring counts as transient.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| Retry limit 3 in Scenario 3 | Illustrative. Use whatever the configured default is |
