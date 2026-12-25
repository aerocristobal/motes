// SPDX-License-Identifier: MIT
package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// createAtomicTemp creates the unique temp file for path with mode perm. The
// file is created with that mode directly (O_EXCL), so the kernel applies the
// process umask exactly as os.WriteFile would, with no chmod and no
// process-global umask read (syscall.Umask is racy under concurrency).
func createAtomicTemp(path string, perm os.FileMode) (*os.File, error) {
	dir, base := filepath.Dir(path), filepath.Base(path)
	for range 100 {
		var r [8]byte
		if _, err := rand.Read(r[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, "."+base+"."+hex.EncodeToString(r[:])+".tmp")
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return f, err
	}
	return nil, fmt.Errorf("could not create unique temp file in %s", dir)
}

// AtomicWrite writes data to path using write-to-temp-then-rename for POSIX atomicity.
// The temp file is unique per call (dot-prefixed, in the target's directory), so
// concurrent writers never share it; the last rename wins with one complete version.
// The temp file is removed on any failure.
func AtomicWrite(path string, data []byte, perm os.FileMode) error {
	return atomicWrite(path, data, perm, (*os.File).Sync)
}

// atomicWriteRelaxed is AtomicWrite with relaxedSync, for the access-metadata
// rewrites of a flush, which run inside a per-turn hook. It is still atomic for
// readers and across process crashes. On macOS a power cut can, rarely, lose or
// damage the file being rewritten.
func atomicWriteRelaxed(path string, data []byte, perm os.FileMode) error {
	return atomicWrite(path, data, perm, relaxedSync)
}

func atomicWrite(path string, data []byte, perm os.FileMode, sync func(*os.File) error) error {
	f, err := createAtomicTemp(path, perm)
	if err != nil {
		return fmt.Errorf("atomic write %s: %w", path, err)
	}
	tmp := f.Name()

	// Each step runs only if the previous succeeded; os errors name the failing op.
	_, err = f.Write(data)
	if err == nil {
		err = sync(f)
	}
	if err == nil {
		err = f.Close()
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = f.Close() // no-op error if already closed
		_ = os.Remove(tmp)
		return fmt.Errorf("atomic write %s: %w", path, err)
	}
	return nil
}
