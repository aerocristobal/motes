// SPDX-License-Identifier: MIT

//go:build windows

package localmodel

import (
	"os"
	"os/exec"
)

func setProcessGroup(*exec.Cmd) {}

func terminate(cmd *exec.Cmd) { _ = cmd.Process.Kill() }

func kill(cmd *exec.Cmd) { _ = cmd.Process.Kill() }

func raise(os.Signal) { os.Exit(1) }

func peakRSS(*os.ProcessState) int64 { return 0 }
