// SPDX-License-Identifier: MIT
package eval

import "testing"

func TestEvaluate(t *testing.T) {
	ranked := map[string][]string{
		"first":  {"a", "b"},
		"second": {"x", "b"},
		"beyond": {"x", "y", "c"},
	}
	cases := []Case{
		{Query: "first", Relevant: []string{"a"}},
		{Query: "second", Relevant: []string{"b"}},
		{Query: "beyond", Relevant: []string{"c"}},
	}
	got := Evaluate(cases, func(q string) []string { return ranked[q] }, 2)
	want := Metrics{N: 3, RecallK: 2.0 / 3, MRR: 0.5}
	if got != want {
		t.Fatalf("Evaluate = %+v, want %+v", got, want)
	}
}

func TestEvaluateEmpty(t *testing.T) {
	if got := Evaluate(nil, nil, 5); got != (Metrics{}) {
		t.Fatalf("Evaluate(nil) = %+v, want zero", got)
	}
}
