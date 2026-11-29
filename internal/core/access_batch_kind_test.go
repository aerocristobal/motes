// SPDX-License-Identifier: MIT
// STORY-ACCS-001: primed and inspect-only records never count as accesses.
package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCountsAsAccess(t *testing.T) {
	cases := []struct {
		name  string
		entry AccessBatchEntry
		want  bool
	}{
		{"legacy entry", AccessBatchEntry{}, true},
		{"explicit read", AccessBatchEntry{Action: "read"}, true},
		{"primed", AccessBatchEntry{Primed: true}, false},
		{"read_execution", AccessBatchEntry{Action: "read_execution"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.entry.CountsAsAccess(); got != tc.want {
				t.Errorf("CountsAsAccess() = %v, want %v", got, tc.want)
			}
		})
	}
}

// seedMote creates a task mote with the given access history written straight
// to its file, and returns its ID and file path.
func seedMote(t *testing.T, mm *MoteManager, accessCount int, last *time.Time) (string, string) {
	t.Helper()
	m, err := mm.Create("task", "Access fixture", CreateOpts{})
	if err != nil {
		t.Fatal(err)
	}
	m.AccessCount = accessCount
	m.LastAccessed = last
	data, err := SerializeMote(m)
	if err != nil {
		t.Fatal(err)
	}
	path, err := mm.moteFilePath(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	return m.ID, path
}

func batchLine(t *testing.T, e AccessBatchEntry) string {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// applyBatch writes lines to a pending batch file and applies it, returning
// processAndApplyBatch's (accessCount, moteCount).
func applyBatch(t *testing.T, mm *MoteManager, lines ...string) (int, int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "batch.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ac, mc, err := mm.processAndApplyBatch(path)
	if err != nil {
		t.Fatalf("processAndApplyBatch: %v", err)
	}
	return ac, mc
}

func snapshotExists(mm *MoteManager, id string) bool {
	_, err := os.Stat(filepath.Join(mm.snapshotsDir(), id+".json"))
	return err == nil
}

func TestProcessAndApplyBatch_FullReadIncrementsCount(t *testing.T) {
	_, mm := setupTestMemory(t)
	prev := time.Now().UTC().AddDate(0, 0, -10).Truncate(time.Second)
	id, _ := seedMote(t, mm, 3, &prev)
	readAt := time.Now().UTC().Truncate(time.Second)

	ac, mc := applyBatch(t, mm, batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: readAt.Format(time.RFC3339)}))

	m, err := mm.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.AccessCount != 4 {
		t.Errorf("AccessCount = %d, want 4", m.AccessCount)
	}
	if m.LastAccessed == nil || !m.LastAccessed.Equal(readAt) {
		t.Errorf("LastAccessed = %v, want the read time %v", m.LastAccessed, readAt)
	}
	if ac != 1 || mc != 1 {
		t.Errorf("returned counts = (%d, %d), want (1, 1)", ac, mc)
	}
	if !snapshotExists(mm, id) {
		t.Error("a full read should save a snapshot")
	}
}

func TestProcessAndApplyBatch_PrimedLeavesCountAndTimestamp(t *testing.T) {
	_, mm := setupTestMemory(t)
	prev := time.Now().UTC().AddDate(0, 0, -10).Truncate(time.Second)
	id, _ := seedMote(t, mm, 3, &prev)

	ac, mc := applyBatch(t, mm, batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: time.Now().UTC().Format(time.RFC3339), Primed: true}))

	m, err := mm.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.AccessCount != 3 {
		t.Errorf("AccessCount = %d, want 3", m.AccessCount)
	}
	if m.LastAccessed == nil || !m.LastAccessed.Equal(prev) {
		t.Errorf("LastAccessed = %v, want unchanged %v", m.LastAccessed, prev)
	}
	if ac != 0 || mc != 0 {
		t.Errorf("returned counts = (%d, %d), want (0, 0)", ac, mc)
	}
}

func TestProcessAndApplyBatch_PrimedWritesNoSnapshot(t *testing.T) {
	_, mm := setupTestMemory(t)
	prev := time.Now().UTC().AddDate(0, 0, -10).Truncate(time.Second)
	id, filePath := seedMote(t, mm, 3, &prev)
	before, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	infoBefore, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}

	applyBatch(t, mm, batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: time.Now().UTC().Format(time.RFC3339), Primed: true}))

	if snapshotExists(mm, id) {
		t.Error("a primed-only mote must not get a snapshot")
	}
	after, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("node file bytes changed for a primed-only mote")
	}
	infoAfter, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Errorf("node file mtime changed: %v -> %v", infoBefore.ModTime(), infoAfter.ModTime())
	}
}

func TestProcessAndApplyBatch_ReadExecutionSkipped(t *testing.T) {
	_, mm := setupTestMemory(t)
	id, _ := seedMote(t, mm, 3, nil)

	ac, mc := applyBatch(t, mm, batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: time.Now().UTC().Format(time.RFC3339), Action: "read_execution"}))

	m, err := mm.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.AccessCount != 3 {
		t.Errorf("AccessCount = %d, want 3", m.AccessCount)
	}
	if m.LastAccessed != nil {
		t.Errorf("LastAccessed = %v, want nil", m.LastAccessed)
	}
	if snapshotExists(mm, id) {
		t.Error("an inspect-only mote must not get a snapshot")
	}
	if ac != 0 || mc != 0 {
		t.Errorf("returned counts = (%d, %d), want (0, 0)", ac, mc)
	}
}

func TestProcessAndApplyBatch_MixedCountsOnlyFullReads(t *testing.T) {
	_, mm := setupTestMemory(t)
	id, _ := seedMote(t, mm, 0, nil)
	now := time.Now().UTC().Format(time.RFC3339)

	ac, mc := applyBatch(t, mm,
		batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: now, Primed: true}),
		batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: now, Primed: true}),
		batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: now}),
	)

	m, err := mm.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.AccessCount != 1 {
		t.Errorf("AccessCount = %d, want 1", m.AccessCount)
	}
	if ac != 1 || mc != 1 {
		t.Errorf("returned counts = (%d, %d), want (1, 1)", ac, mc)
	}
}

func TestProcessAndApplyBatch_LegacyEntryCountsAsRead(t *testing.T) {
	_, mm := setupTestMemory(t)
	id, _ := seedMote(t, mm, 2, nil)

	applyBatch(t, mm, `{"mote_id":"`+id+`","accessed_at":"`+time.Now().UTC().Format(time.RFC3339)+`"}`)

	m, err := mm.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.AccessCount != 3 {
		t.Errorf("AccessCount = %d, want 3", m.AccessCount)
	}
}

func TestProcessAndApplyBatch_MalformedLineSkipped(t *testing.T) {
	_, mm := setupTestMemory(t)
	id, _ := seedMote(t, mm, 0, nil)

	ac, _ := applyBatch(t, mm,
		"{this is not json",
		batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: "not-a-time"}),
		batchLine(t, AccessBatchEntry{MoteID: id, AccessedAt: time.Now().UTC().Format(time.RFC3339)}),
	)

	m, err := mm.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.AccessCount != 1 {
		t.Errorf("AccessCount = %d, want 1", m.AccessCount)
	}
	if ac != 1 {
		t.Errorf("applied access count = %d, want 1", ac)
	}
}

func TestFlushAccessBatchStats_ReportsOnlyAppliedAccesses(t *testing.T) {
	_, mm := setupTestMemory(t)
	read, _ := seedMote(t, mm, 0, nil)
	primed, _ := seedMote(t, mm, 0, nil)
	if err := mm.AppendAccessBatchPrimed(primed); err != nil {
		t.Fatal(err)
	}
	if err := mm.AppendAccessBatch(read); err != nil {
		t.Fatal(err)
	}
	if err := mm.AppendAccessBatchExecution(primed); err != nil {
		t.Fatal(err)
	}

	ac, mc, err := mm.FlushAccessBatchStats()
	if err != nil {
		t.Fatal(err)
	}
	if ac != 1 || mc != 1 {
		t.Errorf("FlushAccessBatchStats = (%d, %d), want (1, 1)", ac, mc)
	}
}
