// SPDX-License-Identifier: MIT
package dream

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"motes/internal/core"
)

func wordsBody(n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = fmt.Sprintf("w%d", i+1)
	}
	return strings.Join(w, " ")
}

func sharedReader(m *core.Mote) func(string) (*core.Mote, error) {
	return func(string) (*core.Mote, error) { return m, nil }
}

func TestBuildBatchPrompt_CompressionCandidateKeepsFullBody(t *testing.T) {
	m := &core.Mote{ID: "m1", Title: "Long", Body: wordsBody(650)}
	pb := NewPromptBuilder(sharedReader(m))
	batch := Batch{Phase: "interleaved", MoteIDs: []string{"m1"}, Tasks: []string{"compression"}, CompressionIDs: []string{"m1"}}

	got := pb.BuildBatchPrompt(batch, NewLucidLog(2000), "")
	if !strings.Contains(got, "w650") {
		t.Error("expected last word of the 650-word body in the prompt")
	}
	if strings.Contains(got, "truncated") {
		t.Error("compression candidate must not be truncated")
	}
}

func TestBuildBatchPrompt_CompressionCandidateCappedAt3000Words(t *testing.T) {
	m := &core.Mote{ID: "m1", Title: "Huge", Body: wordsBody(3050)}
	pb := NewPromptBuilder(sharedReader(m))
	batch := Batch{MoteIDs: []string{"m1"}, CompressionIDs: []string{"m1"}}

	got := pb.BuildBatchPrompt(batch, NewLucidLog(2000), "")
	if !strings.Contains(got, "w3000") || strings.Contains(got, "w3001") {
		t.Error("expected exactly the first 3000 words")
	}
	if !strings.Contains(got, "[...truncated, 50 more words]") {
		t.Error("expected truncation note for 50 words")
	}
}

func TestBuildBatchPrompt_LinkCandidateTruncatedTo200Words(t *testing.T) {
	m := &core.Mote{ID: "m1", Title: "Long", Body: wordsBody(650)}
	pb := NewPromptBuilder(sharedReader(m))
	batch := Batch{MoteIDs: []string{"m1"}, Tasks: []string{"link_inference"}}

	got := pb.BuildBatchPrompt(batch, NewLucidLog(2000), "")
	if !strings.Contains(got, "w200") || strings.Contains(got, "w201") {
		t.Error("expected exactly the first 200 words")
	}
	if !strings.Contains(got, "[...truncated, 450 more words]") {
		t.Error("expected truncation note for 450 words")
	}
}

func TestBuildBatchPrompt_MergeCandidateKeeps200WordCap(t *testing.T) {
	m := &core.Mote{ID: "m1", Title: "Long", Body: wordsBody(650)}
	pb := NewPromptBuilder(sharedReader(m))
	batch := Batch{MoteIDs: []string{"m1"}, Tasks: []string{"merge_review"}}

	got := pb.BuildBatchPrompt(batch, NewLucidLog(2000), "")
	if strings.Contains(got, "w201") {
		t.Error("merge candidate must keep the 200-word cap")
	}
}

func TestBuildBatchPrompt_Exactly200WordsNoTruncationNote(t *testing.T) {
	m := &core.Mote{ID: "m1", Title: "Edge", Body: wordsBody(200)}
	pb := NewPromptBuilder(sharedReader(m))
	batch := Batch{MoteIDs: []string{"m1"}, Tasks: []string{"link_inference"}}

	got := pb.BuildBatchPrompt(batch, NewLucidLog(2000), "")
	if !strings.Contains(got, "w200") {
		t.Error("expected all 200 words")
	}
	if strings.Contains(got, "truncated") {
		t.Error("200-word body must not be marked truncated")
	}
}

func TestBuildBatchPrompt_DoesNotMutateReaderMote(t *testing.T) {
	body := wordsBody(650)
	m := &core.Mote{ID: "m1", Title: "Long", Body: body}
	pb := NewPromptBuilder(sharedReader(m))
	batch := Batch{MoteIDs: []string{"m1"}}

	pb.BuildBatchPrompt(batch, NewLucidLog(2000), "")
	if m.Body != body {
		t.Errorf("reader's mote body mutated: %d words remain", len(strings.Fields(m.Body)))
	}
}

func TestBuildBatchPrompt_ConcurrentLensesNoRace(t *testing.T) {
	m := &core.Mote{ID: "m1", Title: "Long", Body: wordsBody(650)}
	pb := NewPromptBuilder(sharedReader(m))
	batch := Batch{MoteIDs: []string{"m1"}, Tasks: []string{"link_inference"}}

	var wg sync.WaitGroup
	for _, lens := range []string{"structural", "inversion", "occams_razor"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pb.BuildBatchPrompt(batch, NewLucidLog(2000), lens)
		}()
	}
	wg.Wait()

	if len(strings.Fields(m.Body)) != 650 {
		t.Errorf("expected 650 words after concurrent prompts, got %d", len(strings.Fields(m.Body)))
	}
}

func TestBatchConstructor_MarksCompressionCandidates(t *testing.T) {
	reader := func(id string) (*core.Mote, error) { return &core.Mote{ID: id, Tags: []string{"t"}}, nil }
	bc := NewBatchConstructor(core.BatchingConfig{}, reader)

	batches := bc.Build(&ScanResult{
		CompressionCandidates: []string{"long1"},
		StaleMotes:            []string{"long1", "other"},
	})
	var marked []string
	for _, b := range batches {
		marked = append(marked, b.CompressionIDs...)
	}
	if len(marked) != 1 || marked[0] != "long1" {
		t.Errorf("expected only long1 marked as compression, got %v", marked)
	}
}
