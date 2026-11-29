// SPDX-License-Identifier: MIT
// STORY-ACCS-001: session motes are only the ones the agent genuinely read.
package main

import (
	"reflect"
	"strings"
	"testing"

	"motes/internal/core"
)

func TestCollectSessionMoteIDs_ExcludesPrimed(t *testing.T) {
	got := collectSessionMoteIDs([]core.AccessBatchEntry{
		{MoteID: "a", Primed: true},
		{MoteID: "b"},
	})
	if want := []string{"b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCollectSessionMoteIDs_ExcludesReadExecution(t *testing.T) {
	got := collectSessionMoteIDs([]core.AccessBatchEntry{
		{MoteID: "a", Action: "read_execution"},
		{MoteID: "b", Action: "read"},
	})
	if want := []string{"b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCollectSessionMoteIDs_DedupesFullReads(t *testing.T) {
	got := collectSessionMoteIDs([]core.AccessBatchEntry{
		{MoteID: "b"},
		{MoteID: "a", Primed: true},
		{MoteID: "a"},
		{MoteID: "b", Action: "read"},
	})
	if want := []string{"b", "a"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Scenario 6: Session summary lists only memories that were actually read.
func TestScenario_SessionSummaryListsOnlyMemoriesThatWereActuallyRead(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 5)
	mm := core.NewMoteManager(root)
	for _, id := range ids[:4] {
		if err := mm.AppendAccessBatchPrimed(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := mm.AppendAccessBatch(ids[4]); err != nil {
		t.Fatal(err)
	}

	out := runExplicitSessionEnd(t)

	if strings.Contains(out, "Created session summary:") {
		t.Errorf("session summary must not be created (1 read < 3 session motes):\n%s", out)
	}
	for _, m := range readAllMotes(t, root) {
		if strings.HasPrefix(m.Title, "Session: ") {
			t.Errorf("unexpected session summary mote %s", m.ID)
		}
	}
	stats, err := mm.ReadPrimeSessionStats(0)
	if err != nil || len(stats) != 1 || stats[0].PrimedCount != 4 || stats[0].HitCount != 0 {
		t.Errorf("prime stats must still record the 4 primed motes: %+v err=%v", stats, err)
	}
}
