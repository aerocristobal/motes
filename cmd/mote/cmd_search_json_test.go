// SPDX-License-Identifier: MIT
//
// STORY-HARD-002 — `mote search --json` output is always valid JSON.
package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"motes/internal/core"
)

var searchSpecialQueries = []string{"plain words", `say "hello"`, `back\slash`, "line1\nline2", "émoji 🚀"}

// Scenario Outline: Searching with no matches returns valid JSON echoing the query.
func TestWriteSearchJSON_EmptyResultsValidForSpecialQueries(t *testing.T) {
	for _, q := range searchSpecialQueries {
		t.Run(q, func(t *testing.T) {
			var buf bytes.Buffer
			if err := writeSearchJSON(&buf, q, nil); err != nil {
				t.Fatalf("writeSearchJSON: %v", err)
			}
			if !json.Valid(buf.Bytes()) {
				t.Fatalf("invalid JSON: %q", buf.String())
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
				t.Fatal(err)
			}
			if string(raw["results"]) != "[]" {
				t.Errorf("results must be [] not null, got %s", raw["results"])
			}
			var out SearchOutput
			if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if out.Query != q {
				t.Errorf("query = %q, want %q", out.Query, q)
			}
			if len(out.Results) != 0 {
				t.Errorf("results = %v, want empty", out.Results)
			}
		})
	}
}

// Same outline, end to end through the cobra command (no-match path).
func TestRunSearch_NoMatchJSONValidForSpecialQueries(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)
	if _, err := mm.Create("decision", "zzzunrelated topic", core.CreateOpts{}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for _, q := range searchSpecialQueries {
		t.Run(q, func(t *testing.T) {
			stdout := runSearchJSON(t, q)
			var out SearchOutput
			if err := json.Unmarshal([]byte(stdout), &out); err != nil {
				t.Fatalf("invalid JSON %q: %v", stdout, err)
			}
			if out.Query != q {
				t.Errorf("query = %q, want %q", out.Query, q)
			}
			if len(out.Results) != 0 {
				t.Errorf("results = %v, want empty", out.Results)
			}
		})
	}
}

// Scenario 1: Results path unchanged.
func TestWriteSearchJSON_WithResultsValid(t *testing.T) {
	var buf bytes.Buffer
	in := []SearchResultEntry{{ID: "m-1", Type: "decision", Title: `a "quoted" title`, Score: 1.5}}
	if err := writeSearchJSON(&buf, `bm25 "x"`, in); err != nil {
		t.Fatal(err)
	}
	var out SearchOutput
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON %q: %v", buf.String(), err)
	}
	if len(out.Results) != 1 || out.Results[0] != in[0] || out.Query != `bm25 "x"` {
		t.Errorf("round trip mismatch: %+v", out)
	}
}

func TestRunSearch_MatchJSONOneResult(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)
	if _, err := mm.Create("decision", "bm25 ranking notes", core.CreateOpts{}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	stdout := runSearchJSON(t, "bm25")
	var out SearchOutput
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("invalid JSON %q: %v", stdout, err)
	}
	if len(out.Results) != 1 {
		t.Fatalf("want 1 result, got %d: %s", len(out.Results), stdout)
	}
}

// Scenario 2: An empty query is rejected with a clear message.
func TestRunSearch_EmptyQueryRejected(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	for _, q := range []string{"", "   "} {
		resetModeFlags(t)
		searchJSON = false
		rootCmd.SetArgs([]string{"search", q, "--json"})
		rootCmd.SilenceErrors = true
		rootCmd.SilenceUsage = true
		err := rootCmd.Execute()
		searchJSON = false
		if err == nil || !strings.Contains(err.Error(), "query is required") {
			t.Errorf("query %q: want 'query is required' error, got %v", q, err)
		}
	}
}

func runSearchJSON(t *testing.T, q string) string {
	t.Helper()
	resetModeFlags(t)
	defer func() { searchJSON = false }()
	stdout, _ := captureBothStreams(t, func() {
		rootCmd.SetArgs([]string{"search", q, "--json"})
		rootCmd.SilenceErrors = true
		rootCmd.SilenceUsage = true
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	return stdout
}

// STORY-HARD-002: filters that exclude every mote must still emit valid JSON
// (previously printed "No motes match the given filters." in --json mode).
func TestRunSearch_FilteredToNothingJSONValid(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)
	if _, err := mm.Create("decision", "bm25 ranking notes", core.CreateOpts{}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	q := `say "hello"`
	searchTag = "zzz-no-such-tag"
	defer func() { searchTag = "" }()
	stdout := runSearchJSON(t, q)
	var out SearchOutput
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("invalid JSON %q: %v", stdout, err)
	}
	if out.Query != q || len(out.Results) != 0 {
		t.Errorf("got %+v, want query %q with no results", out, q)
	}
}
