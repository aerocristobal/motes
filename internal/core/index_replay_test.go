// SPDX-License-Identifier: MIT
// STORY: STORY-IDX-001 — index.jsonl is replayed in file order; last event wins.
package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	lineAdd    = `{"source":"A","target":"B","edge_type":"relates_to"}`
	lineRemove = `{"source":"A","target":"B","edge_type":"relates_to","deleted":true}`
)

func loadFixture(t *testing.T, lines ...string) *EdgeIndex {
	t.Helper()
	root := t.TempDir()
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(root, "index.jsonl"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	idx, err := NewIndexManager(root).Load()
	if err != nil {
		t.Fatal(err)
	}
	return idx
}

func countEdges(idx *EdgeIndex, src, tgt, typ string) int {
	n := 0
	for _, e := range idx.Edges {
		if e.Source == src && e.Target == tgt && e.EdgeType == typ {
			n++
		}
	}
	return n
}

func TestIndexLoad_LastEventWins(t *testing.T) {
	cases := []struct {
		name    string
		history []string
		present bool
	}{
		{"add", []string{"add"}, true},
		{"add remove", []string{"add", "remove"}, false},
		{"add remove add", []string{"add", "remove", "add"}, true},
		{"add remove add remove", []string{"add", "remove", "add", "remove"}, false},
		{"remove only", []string{"remove"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var lines []string
			for _, h := range tc.history {
				if h == "add" {
					lines = append(lines, lineAdd)
				} else {
					lines = append(lines, lineRemove)
				}
			}
			idx := loadFixture(t, lines...)
			got := countEdges(idx, "A", "B", "relates_to")
			if tc.present && got != 1 {
				t.Errorf("want exactly 1 edge, got %d", got)
			}
			if !tc.present && got != 0 {
				t.Errorf("want no edge, got %d", got)
			}
			if tc.present != (len(idx.Neighbors("A", nil)) == 1) {
				t.Errorf("derived outgoing map disagrees with Edges")
			}
		})
	}
}

func TestIndexLoad_AddThenRemoveAbsent(t *testing.T) {
	idx := loadFixture(t, lineAdd, lineRemove)
	if countEdges(idx, "A", "B", "relates_to") != 0 {
		t.Fatal("unlinked edge must be absent")
	}
}

func TestIndexLoad_DuplicateAddsYieldOneEdge(t *testing.T) {
	idx := loadFixture(t, lineAdd, lineAdd, lineAdd)
	if got := countEdges(idx, "A", "B", "relates_to"); got != 1 {
		t.Fatalf("want 1 edge, got %d", got)
	}
}

func TestIndexLoad_EdgeTypesIndependent(t *testing.T) {
	dep := `{"source":"A","target":"B","edge_type":"depends_on"}`
	idx := loadFixture(t, lineAdd, dep, lineRemove)
	if countEdges(idx, "A", "B", "relates_to") != 0 {
		t.Error("relates_to should be removed")
	}
	if countEdges(idx, "A", "B", "depends_on") != 1 {
		t.Error("depends_on should remain")
	}
}

func TestIndexLoad_MalformedLineSkipped(t *testing.T) {
	idx := loadFixture(t, `{not json`, lineAdd)
	if countEdges(idx, "A", "B", "relates_to") != 1 {
		t.Fatal("edge after malformed line must be present")
	}
}

func TestLink_RelinkAfterUnlinkVisibleWithoutRebuild(t *testing.T) {
	root, mm, im := setupTestLink(t)
	a, _ := mm.Create("task", "A", CreateOpts{})
	b, _ := mm.Create("task", "B", CreateOpts{})

	if err := mm.Link(a.ID, "depends_on", b.ID, im); err != nil {
		t.Fatal(err)
	}
	if err := mm.Unlink(a.ID, "depends_on", b.ID, im); err != nil {
		t.Fatal(err)
	}
	if err := mm.Link(a.ID, "depends_on", b.ID, im); err != nil {
		t.Fatal(err)
	}

	// Fresh manager: reads index.jsonl from disk, no rebuild.
	idx, err := NewIndexManager(root).Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := countEdges(idx, a.ID, b.ID, "depends_on"); got != 1 {
		t.Fatalf("re-linked edge should be present once, got %d", got)
	}
}
