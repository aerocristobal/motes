// SPDX-License-Identifier: MIT
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// maxSessionEndLogBytes bounds .session_end.log; a larger file is truncated
// before the next detached run appends to it.
const maxSessionEndLogBytes = 256 << 10

// spawnSessionEnd starts the detached child. A package variable so tests can
// observe the spawn without forking.
var spawnSessionEnd = spawnDetachedSessionEnd

// runSessionEndDetach is the SessionEnd hook entry point (`--detach`). The full
// session-end routine can take minutes, far longer than an agent waits for a
// SessionEnd hook, so this only launches `mote session-end` in a detached
// background process (own session, output to .memory/.session_end.log) and
// returns at once with the same `{}` / exit-0 contract as the flush hook.
// Outside a motes project nothing is spawned. A spawn failure is reported on
// stderr but never fails the hook.
func runSessionEndDetach(out io.Writer) error {
	if root, err := findMemoryRoot(); err == nil {
		if err := spawnSessionEnd(root); err != nil {
			fmt.Fprintf(os.Stderr, "warning: mote session-end --detach: %v\n", err)
		}
	}
	_, _ = fmt.Fprintln(out, "{}")
	return nil
}

// spawnDetachedSessionEnd re-executes this binary as `session-end` in a new
// session with stdin closed and stdout/stderr appended to the log, then
// releases the child without waiting for it.
func spawnDetachedSessionEnd(root string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	logPath := filepath.Join(root, ".session_end.log")
	if info, err := os.Stat(logPath); err == nil && info.Size() > maxSessionEndLogBytes {
		_ = os.Truncate(logPath, 0)
	}
	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer func() { _ = logFile.Close() }()

	cmd := exec.Command(exe, "session-end")
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	return cmd.Process.Release()
}
