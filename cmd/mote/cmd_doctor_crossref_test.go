// SPDX-License-Identifier: MIT
package main

import (
	"testing"

	"motes/internal/core"
)

// An inverse edge (foreign -> local) must not produce a second, bogus
// cross_project_ref keyed on the foreign mote.
func TestDoctorCrossRef_InverseEdgeNotDuplicated(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	seedMotes(t, root, []moteSpec{{Type: "task", Title: "Only"}})
	mm := core.NewMoteManager(root)
	im := core.NewIndexManager(root)
	motes, _ := mm.ReadAllParallel()
	a := motes[0].ID
	const foreign = "otherproj-Tabc123"
	for _, e := range []core.Edge{
		{Source: a, Target: foreign, EdgeType: "relates_to"},
		{Source: foreign, Target: a, EdgeType: "relates_to"},
	} {
		if err := im.AddEdge(e); err != nil {
			t.Fatal(err)
		}
	}
	idx, _ := im.Load()
	cfg, _ := core.LoadConfig(root)
	issues := runDoctorChecks(mm, im, idx, map[string]*core.Mote{a: motes[0]}, cfg)
	var cross []doctorIssue
	for _, iss := range issues {
		if iss.Category == "cross_project_ref" {
			cross = append(cross, iss)
		}
	}
	if len(cross) != 1 || cross[0].MoteID != a {
		t.Fatalf("want exactly one cross_project_ref on %s, got %+v", a, cross)
	}
	out := buildDoctorOutput(cross, nil, false)
	if out.Summary.Advisories != 1 {
		t.Errorf("summary advisories = %d, want 1 (%+v)", out.Summary.Advisories, out.Summary)
	}
}
