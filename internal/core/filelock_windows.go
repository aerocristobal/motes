// SPDX-License-Identifier: MIT
//go:build windows

package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// FileLock provides file-based advisory locking using LockFileEx.
// Lock hierarchy (acquire in this order): ops > batch > mote locks (ascending
// ID) > audit. Never go backwards, never take the same lock twice.
// See docs/internals.md "Lock hierarchy".
type FileLock struct {
	path string
	file *os.File
}

// NewFileLock creates a FileLock for the given path.
// The lock file is created if it doesn't exist.
func NewFileLock(path string) *FileLock {
	return &FileLock{path: path}
}

func (fl *FileLock) acquire(flags uint32) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(fl.path), 0755); err != nil {
		return false, fmt.Errorf("create lock dir: %w", err)
	}
	f, err := os.OpenFile(fl.path, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return false, fmt.Errorf("open lock file: %w", err)
	}
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, ol); err != nil {
		f.Close()
		if flags&windows.LOCKFILE_FAIL_IMMEDIATELY != 0 && errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return false, nil // Lock held by another process/handle
		}
		return false, fmt.Errorf("LockFileEx: %w", err)
	}
	fl.file = f
	return true, nil
}

// Lock acquires an exclusive lock, blocking until available.
func (fl *FileLock) Lock() error {
	_, err := fl.acquire(windows.LOCKFILE_EXCLUSIVE_LOCK)
	return err
}

// TryLock attempts to acquire an exclusive lock without blocking.
// Returns true if the lock was acquired, false if held by another process.
func (fl *FileLock) TryLock() (bool, error) {
	return fl.acquire(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
}

// Unlock releases the lock and closes the file handle.
// Safe to call multiple times.
func (fl *FileLock) Unlock() error {
	if fl.file == nil {
		return nil
	}
	ol := new(windows.Overlapped)
	err := windows.UnlockFileEx(windows.Handle(fl.file.Fd()), 0, 1, 0, ol)
	fl.file.Close()
	fl.file = nil
	return err
}
