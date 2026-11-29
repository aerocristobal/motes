// SPDX-License-Identifier: MIT
//
// STORY-TAG-001 review follow-ups for extractKeywords / BM25 query building.
package core

import (
	"reflect"
	"testing"
)

func TestExtractKeywords_PathSeparatorSplitsFields(t *testing.T) {
	got := extractKeywords("cmd/session-end")
	want := []string{"cmd", "session-end", "session", "end"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestExtractKeywords_AbbreviationsNotCompound(t *testing.T) {
	for _, s := range []string{"e.g. foo", "i.e. foo", "use e.g, bar"} {
		for _, kw := range extractKeywords(s) {
			if kw == "e.g" || kw == "i.e" {
				t.Errorf("%q yielded junk compound %q", s, kw)
			}
		}
	}
	// Real compounds still survive.
	for _, s := range []string{"go1.25", "read_cache", "session-end"} {
		got := extractKeywords(s)
		if len(got) == 0 || got[0] != s {
			t.Errorf("%q: compound lost: %v", s, got)
		}
	}
}

func TestBM25QueryTerms_NoDuplicates(t *testing.T) {
	kws := extractKeywords("fix session-end hook")
	got := BM25QueryFromKeywords(kws)
	want := "fix session end hook"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
