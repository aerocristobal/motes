// SPDX-License-Identifier: MIT
package dream

import (
	"errors"
	"testing"
)

// Client errors (400/401/403/404) are permanent even when the text mentions a
// transient-looking word or number, unless a definitive rate-limit marker exists.
func TestIsTransientError_ClientErrorWithTransientWords(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"400 Bad Request: invalid value for timeout", false},
		{"400: max_tokens must be <= 500", false},
		{"status 403: forbidden, retry after timeout 503", false},
		{"status 404: model 502 not found", false},
		{"status 400: rate limit parameter invalid", true},
		{"status 401: rate_limit policy", true},
		{"status 429: rate limit exceeded", true},
		{"status 503: timeout", true},
	}
	for _, tc := range cases {
		t.Run(tc.msg, func(t *testing.T) {
			if got := IsTransientError(errors.New(tc.msg)); got != tc.want {
				t.Fatalf("IsTransientError(%q) = %v, want %v", tc.msg, got, tc.want)
			}
		})
	}
}
