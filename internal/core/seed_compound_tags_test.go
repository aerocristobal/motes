// STORY: STORY-TAG-001
package core

import (
	"reflect"
	"testing"
)

func tagListHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func selectsSeed(t *testing.T, tag, prompt string) bool {
	t.Helper()
	m := &Mote{ID: "m1", Title: "zzz", Type: "lesson", Status: "active", Tags: []string{tag}}
	ss := NewSeedSelector([]*Mote{m}, map[string]int{tag: 1}, nil, nil)
	for _, s := range ss.SelectSeeds(prompt, nil) {
		if s.ID == "m1" {
			return true
		}
	}
	return false
}

// Scenario Outline: a prompt mentioning a compound tag seeds memories with that tag.
func TestCompoundTag_SeedsMemory(t *testing.T) {
	for _, c := range []struct{ tag, mention string }{
		{"session-end", "session-end"},
		{"claude-cli", "Claude-CLI"},
		{"go1.25", "go1.25"},
		{"read_cache", "read_cache"},
	} {
		t.Run(c.tag+"/"+c.mention, func(t *testing.T) {
			if !selectsSeed(t, c.tag, "about "+c.mention+" today") {
				t.Fatalf("tag %q not selected for mention %q", c.tag, c.mention)
			}
		})
	}
}

// Scenario 1: a compound word still matches tags for its parts.
func TestCompoundWord_MatchesPartTag(t *testing.T) {
	if !selectsSeed(t, "session", "fix session-end") {
		t.Fatal("tag \"session\" not selected for prompt mentioning session-end")
	}
}

// Scenario 2: mentioning only one part is not an exact compound match.
func TestPartOnly_NoExactCompoundCredit(t *testing.T) {
	if got := tagOverlap(extractKeywords("session"), []string{"session-end"}); got != 0 {
		t.Fatalf("overlap = %d, want 0", got)
	}
}

// Scenario 3: trailing sentence punctuation doesn't block the match.
func TestCompoundTag_TrailingPunctuation(t *testing.T) {
	for _, p := range []string{"use claude-cli.", "use claude-cli,", "is it claude-cli?", "wow claude-cli!", "claude-cli:", "claude-cli;"} {
		t.Run(p, func(t *testing.T) {
			if !selectsSeed(t, "claude-cli", p) {
				t.Fatalf("not selected for %q", p)
			}
		})
	}
}

func TestExtractKeywords_KeepsCompoundAndParts(t *testing.T) {
	cases := map[string][]string{
		"session-end":     {"session-end", "session", "end"},
		"Claude-CLI":      {"claude-cli", "claude", "cli"},
		"go1.25":          {"go1.25", "go1", "25"},
		"read_cache":      {"read_cache", "read", "cache"},
		"use claude-cli.": {"use", "claude-cli", "claude", "cli"},
	}
	for in, want := range cases {
		t.Run(in, func(t *testing.T) {
			if got := extractKeywords(in); !reflect.DeepEqual(got, want) {
				t.Fatalf("extractKeywords(%q) = %v, want %v", in, got, want)
			}
		})
	}
}

func TestTagOverlap_CompoundExactMatch(t *testing.T) {
	if got := tagOverlap(extractKeywords("session-end"), []string{"session-end"}); got < 1 {
		t.Fatalf("overlap = %d, want >= 1", got)
	}
}

func TestTagOverlap_PartOnlyNotExact(t *testing.T) {
	TestPartOnly_NoExactCompoundCredit(t)
}

// Scenario 4: only real tags earn the rarity bonus.
func TestMatchedTags_ExcludesNonTagWords(t *testing.T) {
	stats := map[string]int{"session-end": 2, "Go": 5}
	got := KnownTagKeywords(extractKeywords("please fix session-end in go"), stats)
	want := []string{"session-end", "Go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if tagListHas(got, "please") {
		t.Fatal("non-tag word leaked")
	}
	if len(KnownTagKeywords(extractKeywords("please thanks"), stats)) != 0 {
		t.Fatal("expected no matched tags")
	}
}

// A compound present in both query and target is credited once per part (not
// compound plus parts), so it never scores below matching the parts separately.
func TestKeywordOverlap_CompoundCountsOnce(t *testing.T) {
	q := extractKeywords("session-end")
	if got := keywordOverlap(q, extractKeywords("session-end")); got != 2 {
		t.Fatalf("keywordOverlap compound = %d, want 2", got)
	}
	if got := keywordOverlap(extractKeywords("flush"), extractKeywords("flush")); got != 1 {
		t.Fatalf("keywordOverlap plain = %d, want 1", got)
	}
	// Parts matching without the compound still earn their own credit.
	if got := keywordOverlap(q, extractKeywords("session end")); got != 2 {
		t.Fatalf("keywordOverlap parts only = %d, want 2", got)
	}
}

func TestTagOverlap_CompoundCountsOnce(t *testing.T) {
	q := extractKeywords("session-end")
	if got := tagOverlap(q, []string{"session-end"}); got != 2 {
		t.Fatalf("tagOverlap compound = %d, want 2", got)
	}
	if got := tagOverlap(q, []string{"session", "end"}); got != 2 {
		t.Fatalf("tagOverlap parts only = %d, want 2", got)
	}
}
