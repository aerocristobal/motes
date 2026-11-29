// SPDX-License-Identifier: MIT
package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The package tests must never touch the developer's real HOME: onboard and
// init install hooks into ~/.claude, ~/.gemini and ~/.codex, and prime reads
// those settings for MCP detection (motes-Tdiusbilfke93vtn3).

func TestTestMain_IsolatesHome(t *testing.T) {
	if realHome == "" {
		t.Skip("real HOME unknown")
	}
	if got := os.Getenv("HOME"); got == realHome {
		t.Fatalf("HOME is the real home %q during tests", got)
	}
}

func TestSetupIntegrationTest_IsolatesHomePerTest(t *testing.T) {
	before := os.Getenv("HOME")
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	home := os.Getenv("HOME")
	if home == before || (realHome != "" && home == realHome) {
		t.Fatalf("setupIntegrationTest left HOME at %q", home)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("isolated HOME %q does not exist: %v", home, err)
	}
}

func TestOnboard_WritesHooksOnlyUnderIsolatedHome(t *testing.T) {
	_, cleanup := setupIntegrationTest(t)
	defer cleanup()
	home := os.Getenv("HOME")

	onboardFrom = "fresh"
	onboardDryRun = false
	onboardGlobal = false
	defer func() { onboardFrom = "" }()
	if err := runOnboard(onboardCmd, nil); err != nil {
		t.Fatalf("onboard: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); err != nil {
		t.Errorf("onboard did not write hooks under the isolated HOME: %v", err)
	}
}

// The TestMain guard must notice a guarded file being created or changed.
func TestRealHomeGuard_DetectsChanges(t *testing.T) {
	saved := realHome
	realHome = t.TempDir()
	defer func() { realHome = saved }()

	settings := filepath.Join(realHome, ".claude", "settings.json")
	before := fingerprintRealHome()
	if changed := changedSince(before, fingerprintRealHome()); len(changed) != 0 {
		t.Fatalf("no-op reported changes: %v", changed)
	}
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	created := fingerprintRealHome()
	if changed := changedSince(before, created); len(changed) != 1 || changed[0] != settings {
		t.Fatalf("creation not detected: %v", changed)
	}
	if err := os.WriteFile(settings, []byte(`{"hooks":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed := changedSince(created, fingerprintRealHome()); len(changed) != 1 {
		t.Fatalf("modification not detected: %v", changed)
	}
}
