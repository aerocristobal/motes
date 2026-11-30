// SPDX-License-Identifier: MIT
package dream

import (
	"errors"
	"fmt"
	"testing"
)

func TestHTTPStatusError_MessageAndUnwrap(t *testing.T) {
	e := &HTTPStatusError{Provider: "openai", Status: 429, Detail: "slow down"}
	if got, want := e.Error(), "openai HTTP 429: slow down"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	var target *HTTPStatusError
	if !errors.As(fmt.Errorf("wrap: %w", e), &target) || target.Status != 429 {
		t.Fatalf("errors.As failed to recover typed error")
	}
}

func TestIsTransientError_TypedHTTPStatus(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"408", &HTTPStatusError{Provider: "openai", Status: 408, Detail: "x"}, true},
		{"429", &HTTPStatusError{Provider: "openai", Status: 429, Detail: "x"}, true},
		{"500", &HTTPStatusError{Provider: "gemini", Status: 500, Detail: "x"}, true},
		{"501 permanent", &HTTPStatusError{Provider: "gemini", Status: 501, Detail: "x"}, false},
		{"505 permanent", &HTTPStatusError{Provider: "gemini", Status: 505, Detail: "x"}, false},
		{"511 permanent", &HTTPStatusError{Provider: "gemini", Status: 511, Detail: "x"}, false},
		{"504 (not in text regex)", &HTTPStatusError{Provider: "gemini", Status: 504, Detail: "x"}, true},
		{"400", &HTTPStatusError{Provider: "openai", Status: 400, Detail: "x"}, false},
		{"401", &HTTPStatusError{Provider: "openai", Status: 401, Detail: "x"}, false},
		{"422 (not in text regex)", &HTTPStatusError{Provider: "openai", Status: 422, Detail: "x"}, false},
		{"400 detail mentions timeout", &HTTPStatusError{Provider: "openai", Status: 400, Detail: "bad timeout value"}, false},
		{"400 detail mentions 503", &HTTPStatusError{Provider: "openai", Status: 400, Detail: "503"}, false},
		{"503 detail mentions 400", &HTTPStatusError{Provider: "openai", Status: 503, Detail: "upstream 400"}, true},
		{"wrapped 429", fmt.Errorf("invoke: %w", &HTTPStatusError{Provider: "openai", Status: 429}), true},
		{"double wrapped 404", fmt.Errorf("a: %w", fmt.Errorf("b: %w", &HTTPStatusError{Provider: "gemini", Status: 404})), false},
		{"joined 502", errors.Join(errors.New("x"), &HTTPStatusError{Provider: "gemini", Status: 502}), true},
		// untyped fallback unchanged
		{"untyped 503 text", errors.New("status 503"), true},
		{"untyped timeout", errors.New("dial tcp: i/o timeout"), true},
		{"untyped 400 text", errors.New("status 400"), false},
		{"untyped unknown", errors.New("boom"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsTransientError(tc.err); got != tc.want {
				t.Fatalf("IsTransientError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
