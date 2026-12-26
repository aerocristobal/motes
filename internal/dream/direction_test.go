// SPDX-License-Identifier: MIT
package dream

import (
	"strings"
	"testing"

	"motes/internal/core"
)

func TestConfirmDirection(t *testing.T) {
	a := &core.Mote{Title: "Alpha", Body: "a"}
	b := &core.Mote{Title: "Beta", Body: "b"}
	firstIsA := func(req StructuredRequest) bool {
		return strings.Index(req.Prompt, "title: Alpha") < strings.Index(req.Prompt, "title: Beta")
	}
	answer := func(pick func(aFirst bool) string) func(StructuredRequest) (string, bool) {
		return func(req StructuredRequest) (string, bool) {
			return `{"what_happened":"x","earlier":"` + pick(firstIsA(req)) + `"}`, true
		}
	}
	cases := []struct {
		name string
		pick func(aFirst bool) string
		want string
	}{
		{"both say Alpha came first", func(f bool) string {
			if f {
				return "A"
			}
			return "B"
		}, RelBBuildsOnA},
		{"both say Beta came first", func(f bool) string {
			if f {
				return "B"
			}
			return "A"
		}, RelABuildsOnB},
		{"answers follow the position, not the note", func(bool) string { return "A" }, RelRelates},
	}
	for _, c := range cases {
		if got := confirmDirection(a, b, answer(c.pick)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestKeepsLayout(t *testing.T) {
	orig := &core.Mote{Body: "## Fix\n\nSome long explanation.\n\n```\nmake build\n```\n\n- one\n- two"}
	if !keepsLayout("## Fix\n```\nmake build\n```\n- one\n- two", orig) {
		t.Error("a shortened body with its layout was rejected")
	}
	if keepsLayout("Fix: make build; one, two.", orig) {
		t.Error("a flattened body was accepted")
	}
	if keepsLayout("## Fix\ntext\nmake it\n- one\n- two", orig) {
		t.Error("a body that lost a code line was accepted")
	}
}

func TestExtractJSONWithCodeFences(t *testing.T) {
	inner := `{"body":"run:\n` + "```" + `\nmake build\n` + "```" + `"}`
	for name, raw := range map[string]string{
		"bare":    inner,
		"wrapped": "```json\n" + inner + "\n```",
		"prose":   "Set {x} first:\n```json\n{\"ok\":true}\n```",
	} {
		var v map[string]any
		if !decodeAnswer(raw, &v) {
			t.Errorf("%s: not decoded from %q", name, raw)
		}
	}
}
