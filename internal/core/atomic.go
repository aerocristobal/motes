// SPDX-License-Identifier: MIT
package core

import (
	"fmt"
	"os"
	"path/filepath"
)

// AtomicWrite writes data to path using write-to-temp-then-rename for POSIX atomicity.
// The temp file is unique per call (dot-prefixed, in the target's directory), so
// concurrent writers never share it; the last rename wins with one complete version.
// The temp file is removed on any failure.
func AtomicWrite(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("atomic write %s: %w", path, err)
	}
	tmp := f.Name()

	// Each step runs only if the previous succeeded; os errors name the failing op.
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = f.Close()
	}
	if err == nil {
		err = os.Chmod(tmp, perm) // CreateTemp creates 0600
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
