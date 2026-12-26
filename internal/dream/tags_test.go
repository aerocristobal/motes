// SPDX-License-Identifier: MIT
package dream

import (
	"slices"
	"testing"

	"motes/internal/core"
)

func TestNeedsTags(t *testing.T) {
	stats := map[string]int{"crypto": 8, "aad": 1, "misc": 1}
	for _, tc := range []struct {
		tags []string
		want bool
	}{
		{nil, true},
		{[]string{"aad", "misc"}, true},
		{[]string{"crypto"}, false},
		{[]string{"aad", "crypto"}, false},
	} {
		if got := needsTags(&core.Mote{Tags: tc.tags}, stats); got != tc.want {
			t.Errorf("needsTags(%v) = %v, want %v", tc.tags, got, tc.want)
		}
	}
}

func TestCheckTagsOnlyAdds(t *testing.T) {
	vocab := []string{"crypto", "swift", "build"}
	got, changed := checkTags([]string{"crypto", "nope", "crypto", "swift", "build"}, []string{"aad"}, vocab)
	if !changed || !slices.Equal(got, []string{"aad", "crypto", "swift"}) {
		t.Errorf("got %v, %v", got, changed)
	}
	for _, answer := range [][]string{nil, {"crypto"}} {
		if got, changed := checkTags(answer, []string{"crypto"}, vocab); changed || !slices.Equal(got, []string{"crypto"}) {
			t.Errorf("answer %v: got %v, %v", answer, got, changed)
		}
	}
}
