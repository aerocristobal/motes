// SPDX-License-Identifier: MIT
// STORY-HARD-003 — MOTE_AGENT_ID validation

package core

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
)

func hostPIDDefault() string {
	h, _ := os.Hostname()
	return fmt.Sprintf("%s-%d", h, os.Getpid())
}

// captureStderr runs fn with os.Stderr redirected and returns what was written.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	fn()
	os.Stderr = old
	_ = w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func TestResolveAgentID_ValidEnvUsed(t *testing.T) {
	t.Setenv("MOTE_AGENT_ID", "claude-worker-7")
	if got := ResolveAgentID(); got != "claude-worker-7" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveAgentID_InvalidEnvFallsBack(t *testing.T) {
	for name, bad := range map[string]string{
		"newline":   "evil\nINJECTED",
		"slash":     "a/b",
		"traversal": "..",
		"bidi":      "a\u202eb",
		"too long":  strings.Repeat("a", 101),
		"space":     "has space",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MOTE_AGENT_ID", bad)
			invalidAgentIDWarn = sync.Once{}
			var got string
			captureStderr(t, func() { got = ResolveAgentID() })
			if got != hostPIDDefault() {
				t.Fatalf("got %q, want default %q", got, hostPIDDefault())
			}
		})
	}
}

func TestResolveAgentID_WarnsOncePerProcess(t *testing.T) {
	t.Setenv("MOTE_AGENT_ID", "bad\nid")
	invalidAgentIDWarn = sync.Once{}
	out := captureStderr(t, func() {
		ResolveAgentID()
		ResolveAgentID()
		ResolveAgentID()
	})
	if n := strings.Count(out, "invalid MOTE_AGENT_ID"); n != 1 {
		t.Fatalf("expected exactly one warning, got %d: %q", n, out)
	}
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("warning must be one line: %q", out)
	}
}

func TestResolveAgentID_EmptyEnvUsesHostPID(t *testing.T) {
	t.Setenv("MOTE_AGENT_ID", "")
	invalidAgentIDWarn = sync.Once{}
	var got string
	out := captureStderr(t, func() { got = ResolveAgentID() })
	if got != hostPIDDefault() {
		t.Fatalf("got %q", got)
	}
	if out != "" {
		t.Fatalf("empty env must not warn: %q", out)
	}
}
