// SPDX-License-Identifier: MIT
package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// The session ledger (.session_ledger.jsonl) is the durable record of every
// access-batch entry the per-turn flush applied during the current session.
// The Stop hook flushes and deletes .access_batch.jsonl every turn, so without
// the ledger the full `mote session-end` routine would only ever see the last
// turn's reads. Entries are appended under the batch lock as part of the same
// flush that applies them, so ledger == everything applied (primed entries
// included, for prime hit-rate stats). `mote session-end` drains the ledger via
// DrainSession and clears it only after the routine succeeds.

const (
	sessionLedgerName = ".session_ledger.jsonl"
	// sessionConsumingSuffix names the ledger snapshot a running session-end is
	// working through. It survives a crashed or failed run and is merged back in
	// by the next DrainSession.
	sessionConsumingSuffix = ".consuming"
	// maxLedgerBytes bounds the ledger when no SessionEnd event ever drains it
	// (Codex has none). Past this, the oldest half is dropped.
	maxLedgerBytes = 4 << 20
)

func (mm *MoteManager) sessionLedgerPath() string {
	return filepath.Join(mm.root, sessionLedgerName)
}

// appendSessionLedgerLocked appends raw batch lines to the ledger. The caller
// must hold LockBatch.
func (mm *MoteManager) appendSessionLedgerLocked(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if data[len(data)-1] != '\n' {
		data = append(append([]byte(nil), data...), '\n')
	}
	path := mm.sessionLedgerPath()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("open session ledger: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("append session ledger: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close session ledger: %w", err)
	}
	if info, err := os.Stat(path); err == nil && info.Size() > maxLedgerBytes {
		mm.trimSessionLedgerLocked(path)
	}
	return nil
}

// trimSessionLedgerLocked drops the oldest half of an oversized ledger,
// cutting at a line boundary. Best effort.
func (mm *MoteManager) trimSessionLedgerLocked(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	cut := len(data) / 2
	if i := bytes.IndexByte(data[cut:], '\n'); i >= 0 {
		cut += i + 1
	}
	_ = AtomicWrite(path, data[cut:], 0644)
}

// SessionDrain is the set of entries a full session-end works from.
type SessionDrain struct {
	// Entries are all raw entries recorded this session, oldest first.
	Entries []AccessBatchEntry

	consuming string // file to delete on Commit; "" for a peek
}

// Commit discards the drained entries. Call it only after the session routine
// succeeded; if it is never called (failure, crash) the entries are merged
// into the next DrainSession.
func (d *SessionDrain) Commit() error {
	if d == nil || d.consuming == "" {
		return nil
	}
	if err := os.Remove(d.consuming); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// DrainSession flushes pending access reads (recording them in the ledger),
// then collects the session ledger. With consume, the ledger is moved to
// .session_ledger.jsonl.consuming under the batch lock so reads recorded by
// concurrent hook flushes after this point land in a fresh ledger and are not
// lost when Commit deletes the snapshot; a leftover snapshot from a failed
// earlier run is merged in. Without consume (dry-run) nothing is moved and
// Commit is a no-op.
//
// The flush counts (applied accesses, motes touched) are returned for the
// caller's report. A flush error aborts before the ledger is touched.
//
// The caller MUST hold the ops lock (LockOps) from DrainSession through
// Commit, as `mote session-end` does: that is what keeps a second drain from
// treating this run's in-flight .consuming snapshot as a failed run's leftover
// and processing it twice. Do not call LockOps from inside; ops is not taken
// here.
func (mm *MoteManager) DrainSession(consume bool) (*SessionDrain, int, int, error) {
	batchLock, err := mm.LockBatch()
	if err != nil {
		return nil, 0, 0, err
	}
	defer func() { _ = batchLock.Unlock() }()

	accessCount, moteCount, err := mm.flushHeld()
	if err != nil {
		return nil, accessCount, moteCount, err
	}

	ledger := mm.sessionLedgerPath()
	consuming := ledger + sessionConsumingSuffix

	leftover, _ := os.ReadFile(consuming)
	current, _ := os.ReadFile(ledger)

	drain := &SessionDrain{}
	if consume {
		switch {
		case len(leftover) > 0 || fileExists(consuming):
			if len(current) > 0 {
				if len(leftover) > 0 && leftover[len(leftover)-1] != '\n' {
					leftover = append(leftover, '\n')
				}
				if err := AtomicWrite(consuming, append(leftover, current...), 0644); err != nil {
					return nil, accessCount, moteCount, fmt.Errorf("merge session ledger: %w", err)
				}
			}
			_ = os.Remove(ledger)
		case len(current) > 0:
			if err := os.Rename(ledger, consuming); err != nil {
				return nil, accessCount, moteCount, fmt.Errorf("claim session ledger: %w", err)
			}
		}
		if fileExists(consuming) {
			drain.consuming = consuming
		}
	}

	var all []byte
	all = append(all, leftover...)
	if len(all) > 0 && all[len(all)-1] != '\n' {
		all = append(all, '\n')
	}
	all = append(all, current...)
	for _, line := range bytes.Split(all, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e AccessBatchEntry
		if err := json.Unmarshal(line, &e); err != nil {
			continue
		}
		drain.Entries = append(drain.Entries, e)
	}
	return drain, accessCount, moteCount, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
