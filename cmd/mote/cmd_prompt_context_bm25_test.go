// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motes/internal/core"
)

// STORY-BM25-001 acceptance tests (Scenarios 4 and 5) through the real
// prompt-context hook path: temp .memory, persisted BM25 index, HOME isolated.

// longBody returns ~200 words of neutral prose wrapped around the given
// sentence. The prose avoids vocabulary used by the prompts under test.
func longBody(sentence string) string {
	filler := "The maintainers keep a running record of observations so that later readers can follow the reasoning behind each choice and judge whether it still applies. "
	return strings.Repeat(filler, 5) + sentence + " " + strings.Repeat(filler, 2)
}

func runPromptContextWith(t *testing.T, dir, prompt string) string {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"prompt": prompt})

	oldIn, oldOut := os.Stdin, os.Stdout
	defer func() { os.Stdin, os.Stdout = oldIn, oldOut }()
	inR, inW, _ := os.Pipe()
	_, _ = inW.Write(payload)
	_ = inW.Close()
	os.Stdin = inR
	outR, outW, _ := os.Pipe()
	os.Stdout = outW

	origDir, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	err := runPromptContext(nil, nil)
	_ = outW.Close()
	out, _ := io.ReadAll(outR)
	if err != nil {
		t.Fatalf("runPromptContext: %v", err)
	}
	return string(out)
}

func promptContextFixture(t *testing.T) (dir string, mm *core.MoteManager) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir = t.TempDir()
	root := filepath.Join(dir, ".memory")
	setupTestMemory(t, root)
	mm = core.NewMoteManager(root)
	seedUnrelatedMotes(t, mm, 40)
	return dir, mm
}

func rebuildFixtureIndex(t *testing.T, mm *core.MoteManager, dir string) {
	t.Helper()
	motes, err := mm.ReadAllParallel()
	if err != nil {
		t.Fatal(err)
	}
	if err := rebuildMoteBM25(filepath.Join(dir, ".memory"), motes); err != nil {
		t.Fatal(err)
	}
}

// Scenario 4: a prompt sharing two distinctive terms with a 200-word memory
// surfaces it.
func TestPromptContext_TwoDistinctiveTermsSurface200WordMote(t *testing.T) {
	dir, mm := promptContextFixture(t)
	target, err := mm.Create("lesson", "Zebrafish spawning notes", core.CreateOpts{
		Body: longBody("Zebrafish spawning is triggered by the morning light cycle."),
	})
	if err != nil {
		t.Fatal(err)
	}
	rebuildFixtureIndex(t, mm, dir)

	out := runPromptContextWith(t, dir, "why does zebrafish spawning fail in the tank overnight")
	t.Logf("surfaced: %s", out)
	if !strings.Contains(out, target.ID) {
		t.Errorf("expected 200-word memory %s to surface as prompt context, got: %s", target.ID, out)
	}
}

// Scenario 5: a prompt whose only overlap is one common word surfaces nothing.
func TestPromptContext_OneCommonWordSurfacesNothing(t *testing.T) {
	dir, mm := promptContextFixture(t)
	// "update" appears in ~15% of the corpus, as a common word would.
	for i := 0; i < 8; i++ {
		if _, err := mm.Create("lesson", "Routine note "+string(rune('A'+i)), core.CreateOpts{
			Body: "Remember to update the checklist after each routine review number " + string(rune('A'+i)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mm.Create("lesson", "Release checklist notes", core.CreateOpts{
		Body: longBody("Release owners update the checklist."),
	}); err != nil {
		t.Fatal(err)
	}
	rebuildFixtureIndex(t, mm, dir)

	out := runPromptContextWith(t, dir, "please update everything somehow right now")
	if strings.TrimSpace(out) != "{}" {
		t.Errorf("expected no memory surfaced for a single common word, got: %s", out)
	}
}
