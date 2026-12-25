// SPDX-License-Identifier: MIT

//go:build !darwin

package core

import "os"

// relaxedSync is a full Sync outside macOS.
func relaxedSync(f *os.File) error { return f.Sync() }
