// STORY: STORY-TAG-001
package main

import (
	"reflect"
	"testing"

	"motes/internal/core"
)

// Traverse callers (context, prime) must pass only keywords that are real tags.
func TestTraverseCallers_PassOnlyMatchedTags(t *testing.T) {
	idx := &core.EdgeIndex{TagStats: map[string]int{"session-end": 3, "hooks": 1}}
	got := matchedTagsFor("please fix session-end hooks, thanks", idx)
	want := []string{"session-end", "hooks"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := matchedTagsFor("please thanks", idx); len(got) != 0 {
		t.Fatalf("non-tag words leaked: %v", got)
	}
}
