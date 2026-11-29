// SPDX-License-Identifier: MIT
//go:build windows

package main

import "syscall"

const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
)

// detachedSysProcAttr detaches the child from the hook's console and process
// group. Note that the Windows FileLock stub returns an error, so the detached
// full routine fails at LockOps there (it is logged to .session_end.log);
// session-end is not supported on Windows until real file locking exists.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | detachedProcess}
}
