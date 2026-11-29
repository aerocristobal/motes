// SPDX-License-Identifier: MIT
//go:build !windows

package main

import "syscall"

// detachedSysProcAttr puts the child in its own session so it survives the
// agent tearing down the hook's process group.
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
