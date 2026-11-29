// SPDX-License-Identifier: MIT
package dream

import (
	"errors"
	"testing"
	"time"
)

// zeroDelayPolicy returns a policy that never sleeps, so tests are instant.
func zeroDelayPolicy(maxAttempts int) *RetryPolicy {
	return &RetryPolicy{MaxAttempts: maxAttempts, Retryable: IsTransientError}
}

// errScript returns each scripted error in order (the last entry repeats);
// a nil entry succeeds. It records how many times it was called.
type errScript struct {
	script []error
	calls  int
}

func (s *errScript) invoke() (string, error) {
	i := s.calls
	s.calls++
	if i >= len(s.script) {
		i = len(s.script) - 1
	}
	if err := s.script[i]; err != nil {
		return "", err
	}
	return "ok", nil
}

// Scenario Outline: Provider errors are classified as temporary or permanent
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
		// extra edge cases beyond the Examples table
		{"status 500: internal error", true},
		{"status 502: bad gateway", true},
		{"status 403: forbidden", false},
		{"status 404: not found", false},
		{"Rate Limit hit", true},
		{"something unknown happened", false},
		{"gemini response blocked: RECITATION (timeout 429)", false},
		{"dial tcp 127.0.0.1:4000: connection refused", false},
		{"port 4290 closed", false},
	}
	for _, tc := range cases {
		t.Run(tc.msg, func(t *testing.T) {
			if got := IsTransientError(errors.New(tc.msg)); got != tc.want {
				t.Fatalf("IsTransientError(%q) = %v, want %v", tc.msg, got, tc.want)
			}
		})
	}
}

// Scenario 1: A batch that hits a rate limit once succeeds on retry
func TestRetry_SucceedsAfterOneTransientFailure(t *testing.T) {
	inv := &errScript{script: []error{errors.New("status 429: rate limit exceeded"), nil}}
	got, err := Do(zeroDelayPolicy(4), inv.invoke)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "ok" {
		t.Fatalf("got %q, want ok", got)
	}
	if retries := inv.calls - 1; retries != 1 {
		t.Fatalf("retries = %d, want 1", retries)
	}
}

// Scenario 2: An invalid-request failure is not retried
func TestRetry_PermanentFailureNotRetried(t *testing.T) {
	inv := &errScript{script: []error{errors.New("status 400: invalid request")}}
	_, err := Do(zeroDelayPolicy(4), inv.invoke)
	if err == nil {
		t.Fatal("expected error")
	}
	if inv.calls != 1 {
		t.Fatalf("attempts = %d, want 1", inv.calls)
	}
}

// Scenario 3: Persistent rate limiting stops after the configured retry limit
// (retry limit 3 == 1 initial attempt + 3 retries == MaxAttempts 4).
func TestRetry_StopsAtRetryLimit(t *testing.T) {
	inv := &errScript{script: []error{errors.New("status 429: rate limit exceeded")}}
	start := time.Now()
	_, err := Do(zeroDelayPolicy(4), inv.invoke)
	if err == nil {
		t.Fatal("expected error")
	}
	if inv.calls != 4 {
		t.Fatalf("attempts = %d, want 4", inv.calls)
	}
	if time.Since(start) > time.Second {
		t.Fatal("zero-delay policy should not sleep")
	}
}
