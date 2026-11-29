// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motes/internal/core"
)

// Review finding 12: inspect-only "read_execution" entries are not reads, so a
// primed mote that was only inspected is not a prime hit.
func TestSessionEnd_InspectOnlyEntriesAreNotPrimeHits(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	ids := createLocalMotes(t, root, 2)
	mm := core.NewMoteManager(root)
	for _, id := range ids {
		if err := mm.AppendAccessBatchPrimed(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := mm.AppendAccessBatchExecution(ids[0]); err != nil { // inspect only
		t.Fatal(err)
	}
	if err := mm.AppendAccessBatch(ids[1]); err != nil { // real read
		t.Fatal(err)
	}
	out := runExplicitSessionEnd(t)
	if !strings.Contains(out, "Prime hit rate: 1/2 (50%)") {
		t.Errorf("want 1/2 hits (inspect-only does not count):\n%s", out)
	}
}

// Claude installs a SessionEnd hook that runs the full routine detached, next
// to the per-turn Stop flush.
func TestEnsureClaudeHooks_InstallsDetachedSessionEnd(t *testing.T) {
	dir := t.TempDir()
	if err := ensureClaudeHooks(dir, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{
		claudeAgentKindPrefix + "mote session-end --hook",
		claudeAgentKindPrefix + "mote session-end --detach",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("settings.json missing %q", want)
		}
	}
	var settings map[string]interface{}
	_ = json.Unmarshal(data, &settings)
	hooks := settings["hooks"].(map[string]interface{})
	if _, ok := hooks["SessionEnd"]; !ok {
		t.Error("SessionEnd event missing")
	}
}

// An existing Gemini install with the old flush-only SessionEnd hook is
// migrated to the detached full run, keeping unrelated user hooks.
func TestEnsureGeminiSettings_MigratesFlushOnlySessionEnd(t *testing.T) {
	dir := t.TempDir()
	old := `{"hooks":{"SessionEnd":[
	  {"hooks":[{"name":"mote-session-end","type":"command","command":"` + geminiAgentKindPrefix + `mote session-end --hook","timeout":300000}]},
	  {"hooks":[{"name":"mine","type":"command","command":"echo bye"}]}
	]}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(old), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ensureGeminiSettings(dir, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	s := string(data)
	if strings.Contains(s, "session-end --hook") {
		t.Errorf("old flush-only SessionEnd hook not removed:\n%s", s)
	}
	if !strings.Contains(s, "mote session-end --detach") || !strings.Contains(s, "echo bye") {
		t.Errorf("want detached hook added and user hook kept:\n%s", s)
	}
}
