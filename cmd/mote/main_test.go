// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// testBinaryPath is the path to a freshly built `mote` binary, populated by
// TestMain. Tests that need to assert real exit codes or subprocess stderr
// (e.g. non-prime commands that call os.Exit via mustFindRoot) use this.
var testBinaryPath string

// realHome is the developer's HOME before TestMain isolates it.
var realHome string

// packageHome is the temp HOME TestMain installs for the whole package.
var packageHome string

// realHomeGuarded lists the agent settings files that onboard/init write.
// TestMain fails the run if any of them changes while the tests execute.
var realHomeGuarded = []string{
	filepath.Join(".claude", "settings.json"),
	filepath.Join(".gemini", "settings.json"),
	filepath.Join(".codex", "hooks.json"),
}

func TestMain(m *testing.M) {
	realHome = os.Getenv("HOME")

	tmp, err := os.MkdirTemp("", "motes-cli-tests-")
	if err != nil {
		panic(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "nodes"), 0o755); err != nil {
		panic(err)
	}
	os.Setenv("MOTE_GLOBAL_ROOT", tmp)

	// Build a binary once per package run for subprocess-based tests.
	testBinaryPath = filepath.Join(tmp, "mote")
	build := exec.Command("go", "build", "-o", testBinaryPath, ".")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		panic("test setup: go build failed: " + err.Error())
	}

	// Isolate HOME for the whole package so no test (or subprocess) can read
	// or write the developer's ~/.claude, ~/.gemini, ~/.codex or ~/.motes.
	// Pin the Go caches first: they default to paths under HOME, and some
	// tests run `go build` themselves.
	pinGoEnv("GOCACHE", "GOMODCACHE", "GOPATH")
	packageHome = filepath.Join(tmp, "home")
	if err := os.MkdirAll(packageHome, 0o755); err != nil {
		panic(err)
	}
	if err := os.Setenv("HOME", packageHome); err != nil {
		panic(err)
	}

	before := fingerprintRealHome()
	code := m.Run()
	if changed := changedSince(before, fingerprintRealHome()); len(changed) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: tests modified the real HOME: %s\n", strings.Join(changed, ", "))
		code = 1
	}
	os.RemoveAll(tmp)
	os.Exit(code)
}

// pinGoEnv sets each Go env var to its current resolved value so changing HOME
// later does not move it.
func pinGoEnv(names ...string) {
	out, err := exec.Command("go", append([]string{"env"}, names...)...).Output()
	if err != nil {
		return
	}
	for i, v := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if i < len(names) && v != "" {
			if err := os.Setenv(names[i], v); err != nil {
				panic(err)
			}
		}
	}
}

// fingerprintRealHome hashes the guarded files under the real HOME. A missing
// file hashes to nil, so creating one is also detected.
func fingerprintRealHome() map[string][]byte {
	fp := map[string][]byte{}
	if realHome == "" {
		return fp
	}
	for _, rel := range realHomeGuarded {
		path := filepath.Join(realHome, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			fp[path] = nil
			continue
		}
		sum := sha256.Sum256(data)
		fp[path] = sum[:]
	}
	return fp
}

func changedSince(before, after map[string][]byte) []string {
	var changed []string
	for path, sum := range before {
		if !bytes.Equal(sum, after[path]) {
			changed = append(changed, path)
		}
	}
	return changed
}
