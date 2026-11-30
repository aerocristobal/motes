// SPDX-License-Identifier: MIT
package dream

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// RetryPolicy defines retry behavior with exponential backoff.
type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	Retryable   func(err error) bool
}

// DefaultRetryPolicy returns a policy for transient LLM/API errors. The
// backoff spans ~30s across all attempts so a backend that is briefly
// overloaded — or a self-hosted one still loading a model — gets time to
// recover instead of being written off in a few seconds.
func DefaultRetryPolicy() *RetryPolicy {
	return &RetryPolicy{
		MaxAttempts: 5,
		BaseDelay:   2 * time.Second,
		MaxDelay:    30 * time.Second,
		Retryable:   IsTransientError,
	}
}

// Do executes fn with retries according to the policy.
func Do[T any](rp *RetryPolicy, fn func() (T, error)) (T, error) {
	var zero T
	var lastErr error
	for attempt := 0; attempt < rp.MaxAttempts; attempt++ {
		result, err := fn()
		if err == nil {
			return result, nil
		}
		lastErr = err
		if !rp.Retryable(err) {
			return zero, err
		}
		if attempt < rp.MaxAttempts-1 {
			delay := rp.backoff(attempt)
			time.Sleep(delay)
		}
	}
	return zero, lastErr
}

func (rp *RetryPolicy) backoff(attempt int) time.Duration {
	delay := rp.BaseDelay
	for i := 0; i < attempt; i++ {
		delay *= 2
	}
	if delay > rp.MaxDelay {
		delay = rp.MaxDelay
	}
	return delay
}

// transientStatusRe matches retryable HTTP status codes as standalone tokens,
// so "4000 RPM", ":4000" or "14000 tokens" are not mistaken for 400/500.
var transientStatusRe = regexp.MustCompile(`\b(429|500|502|503)\b`)

// transientWords are substrings in error messages that indicate retryable failures.
var transientWords = []string{"rate limit", "rate_limit", "timeout"}

// clientErrorRe matches permanent HTTP client-error statuses as standalone tokens.
var clientErrorRe = regexp.MustCompile(`\b(400|401|403|404)\b`)

// rateLimitMarkers are definitive rate-limit signals that keep an error
// transient even when a client-error status is also present.
var rateLimitMarkers = []string{"429", "rate limit", "rate_limit"}

// permanentIndicators are substrings that are definitive permanent verdicts.
// Includes Gemini safety/recitation blocks — retrying won't change the verdict.
var permanentIndicators = []string{"gemini response blocked"}

// HTTPStatusError is returned by HTTP-based invokers on a non-2xx response.
// Error() preserves the historical "<provider> HTTP <status>: <detail>" text.
type HTTPStatusError struct {
	Provider string
	Status   int
	Detail   string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("%s HTTP %d: %s", e.Provider, e.Status, e.Detail)
}

// isTransientStatus reports whether an HTTP status is worth retrying. 501, 505
// and 511 are permanent server-side refusals, so they are not retried.
func isTransientStatus(status int) bool {
	switch status {
	case 501, 505, 511:
		return false
	}
	return status == 408 || status == 429 || status >= 500
}

// IsTransientError returns true if the error looks like a transient API failure.
//
// A typed *HTTPStatusError (found via errors.As) is decided by its status
// alone: 408, 429 and 5xx are transient, anything else is not. Untyped errors
// (CLI invokers, network errors) fall back to message-text classification:
//
// Ordering: a definitive permanent verdict ("gemini response blocked") wins
// first, since its message can embed arbitrary text; then transient signals
// (standalone 429/500/502/503, "rate limit", "timeout") are checked; anything
// else is permanent and not retried. A standalone 400/401/403/404 is
// permanent unless the message also carries a definitive rate-limit marker
// (429, "rate limit", "rate_limit"), so "400: invalid value for timeout" is
// not retried.
func IsTransientError(err error) bool {
	var he *HTTPStatusError
	if errors.As(err, &he) {
		return isTransientStatus(he.Status)
	}
	msg := strings.ToLower(err.Error())
	for _, ind := range permanentIndicators {
		if strings.Contains(msg, ind) {
			return false
		}
	}
	if clientErrorRe.MatchString(msg) {
		for _, m := range rateLimitMarkers {
			if strings.Contains(msg, m) {
				return true
			}
		}
		return false
	}
	if transientStatusRe.MatchString(msg) {
		return true
	}
	for _, w := range transientWords {
		if strings.Contains(msg, w) {
			return true
		}
	}
	// Default: don't retry unknown errors
	return false
}
