// SPDX-License-Identifier: MIT

package core

import (
	"errors"
	"os"
	"syscall"
)

// relaxedSync issues a plain fsync(2). (*os.File).Sync uses F_FULLFSYNC on
// macOS, which flushes the drive cache and costs several milliseconds per file;
// fsync hands the data to the drive without forcing that flush.
func relaxedSync(f *os.File) error {
	for {
		err := syscall.Fsync(int(f.Fd()))
		if !errors.Is(err, syscall.EINTR) {
			if err != nil {
				return &os.PathError{Op: "fsync", Path: f.Name(), Err: err}
			}
			return nil
		}
	}
}
