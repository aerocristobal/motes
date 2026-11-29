// SPDX-License-Identifier: MIT
package main

import (
	"os"
	"path/filepath"
	"testing"
)

// prime --resume must still list motes read earlier in the session after the
// per-turn Stop hook has flushed them out of .access_batch.jsonl into the
// session ledger (cross-wave review of STORY-HOOK-001).
func TestReadAccessBatchIDs_IncludesSessionLedger(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".session_ledger.jsonl.consuming", `{"mote_id":"m-0","action":"read"}`+"\n")
	write(".session_ledger.jsonl", `{"mote_id":"m-1","action":"read"}`+"\n"+`{"mote_id":"m-2","action":"read","primed":true}`+"\n")
	write(".access_batch.jsonl", `{"mote_id":"m-3","action":"read"}`+"\n")

	ids := readAccessBatchIDs(root)
	for _, id := range []string{"m-0", "m-1", "m-2", "m-3"} {
		if !ids[id] {
			t.Errorf("missing %s in %v", id, ids)
		}
	}
}

func TestReadAccessBatchIDs_NothingRecordedIsNil(t *testing.T) {
	if ids := readAccessBatchIDs(t.TempDir()); ids != nil {
		t.Errorf("want nil, got %v", ids)
	}
}
