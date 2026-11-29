// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// geminiCommands returns every hook command per event in a Gemini settings file.
func geminiCommands(t *testing.T, dir string) map[string][]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for ev, entries := range s.Hooks {
		for _, e := range entries {
			for _, h := range e.Hooks {
				out[ev] = append(out[ev], h.Command)
			}
		}
	}
	return out
}

func writeGeminiSettings(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertCommands(t *testing.T, got map[string][]string, event string, want ...string) {
	t.Helper()
	if len(got[event]) != len(want) {
		t.Errorf("%s: got %q, want %q", event, got[event], want)
		return
	}
	for i := range want {
		if got[event][i] != want[i] {
			t.Errorf("%s: got %q, want %q", event, got[event], want)
			return
		}
	}
}

// Installs from before the MOTE_AGENT_KIND prefix used bare commands. After an
// upgrade each must be replaced, not left running beside the prefixed one
// (prime and prompt-context would inject context twice; motes-Tdn7ywjubfmdm3f93).
func TestEnsureGeminiSettings_ReplacesUnprefixedLegacyHooks(t *testing.T) {
	dir := t.TempDir()
	writeGeminiSettings(t, dir, `{"hooks":{
	  "SessionStart":[{"matcher":"startup|resume|clear","hooks":[{"name":"mote-prime","type":"command","command":"mote prime --hook --mode=startup"}]}],
	  "BeforeAgent":[{"hooks":[{"name":"mote-prompt-context","type":"command","command":"mote prompt-context"}]}],
	  "SessionEnd":[
	    {"hooks":[{"name":"mote-session-end","type":"command","command":"mote session-end --hook","timeout":300000}]},
	    {"hooks":[{"name":"mine","type":"command","command":"echo bye"}]}
	  ]}}`)
	if err := ensureGeminiSettings(dir, false); err != nil {
		t.Fatal(err)
	}
	got := geminiCommands(t, dir)
	assertCommands(t, got, "SessionStart", geminiAgentKindPrefix+"mote prime --hook --mode=startup")
	assertCommands(t, got, "BeforeAgent", geminiAgentKindPrefix+"mote prompt-context")
	assertCommands(t, got, "SessionEnd", "echo bye", geminiAgentKindPrefix+"mote session-end --detach")
}

// The state left on an upgraded machine: the prefixed hooks are already
// installed next to the legacy ones. Removing the legacy entries is the only
// change, and it must still be written.
func TestEnsureGeminiSettings_CleanupOnlyRunIsPersisted(t *testing.T) {
	dir := t.TempDir()
	writeGeminiSettings(t, dir, `{"context":{"fileName":["GEMINI.md","AGENTS.md"]},"hooks":{
	  "SessionStart":[
	    {"matcher":"startup|resume|clear","hooks":[{"name":"mote-prime","type":"command","command":"mote prime --hook --mode=startup"}]},
	    {"matcher":"startup|resume|clear","hooks":[{"name":"mote-prime","type":"command","command":"`+geminiAgentKindPrefix+`mote prime --hook --mode=startup"}]}
	  ],
	  "BeforeAgent":[
	    {"hooks":[{"name":"mote-prompt-context","type":"command","command":"mote prompt-context"}]},
	    {"hooks":[{"name":"mote-prompt-context","type":"command","command":"`+geminiAgentKindPrefix+`mote prompt-context"}]}
	  ],
	  "SessionEnd":[
	    {"hooks":[{"name":"mote-session-end","type":"command","command":"mote session-end --hook"}]},
	    {"hooks":[{"name":"mote-session-end","type":"command","command":"`+geminiAgentKindPrefix+`mote session-end --detach"}]}
	  ]}}`)
	if err := ensureGeminiSettings(dir, false); err != nil {
		t.Fatal(err)
	}
	got := geminiCommands(t, dir)
	assertCommands(t, got, "SessionStart", geminiAgentKindPrefix+"mote prime --hook --mode=startup")
	assertCommands(t, got, "BeforeAgent", geminiAgentKindPrefix+"mote prompt-context")
	assertCommands(t, got, "SessionEnd", geminiAgentKindPrefix+"mote session-end --detach")
}

func TestEnsureGeminiSettings_DryRunDoesNotWriteCleanup(t *testing.T) {
	dir := t.TempDir()
	body := `{"context":{"fileName":["GEMINI.md","AGENTS.md"]},"hooks":{
	  "SessionEnd":[
	    {"hooks":[{"command":"mote session-end --hook"}]},
	    {"hooks":[{"command":"` + geminiAgentKindPrefix + `mote session-end --detach"}]}
	  ],
	  "SessionStart":[{"matcher":"startup|resume|clear","hooks":[{"command":"` + geminiAgentKindPrefix + `mote prime --hook --mode=startup"}]}],
	  "BeforeAgent":[{"hooks":[{"command":"` + geminiAgentKindPrefix + `mote prompt-context"}]}]}}`
	writeGeminiSettings(t, dir, body)
	if err := ensureGeminiSettings(dir, true); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	if string(data) != body {
		t.Errorf("dry run rewrote settings:\n%s", data)
	}
}
