// SPDX-License-Identifier: MIT
package dream

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"motes/internal/core"
)

type evalMote struct {
	Title string   `json:"title"`
	Type  string   `json:"type"`
	Tags  []string `json:"tags"`
	Body  string   `json:"body"`
}

func (e evalMote) mote() *core.Mote {
	return &core.Mote{Title: e.Title, Type: e.Type, Tags: e.Tags, Body: e.Body}
}

type evalPair struct {
	ID    string   `json:"id"`
	A     evalMote `json:"a"`
	B     evalMote `json:"b"`
	Label string   `json:"label"` // none, relates_to, builds_on, contradicts, duplicate
}

func newEvalPair(id string, a, b *core.Mote, relation string) evalPair {
	as := func(m *core.Mote) evalMote { return evalMote{m.Title, m.Type, m.Tags, m.Body} }
	if relation == RelBBuildsOnA {
		a, b = b, a
	}
	return evalPair{ID: id, A: as(a), B: as(b), Label: evalLabel(relation)}
}

// evalLabel folds the two build directions into one label.
func evalLabel(relation string) string {
	if relation == RelABuildsOnB || relation == RelBBuildsOnA {
		return "builds_on"
	}
	return relation
}

type evalSingle struct {
	ID             string     `json:"id"`
	Mote           evalMote   `json:"mote"`
	TagVocab       []string   `json:"tag_vocab"`
	WantTags       []string   `json:"want_tags"`
	ActionKeywords [][]string `json:"action_keywords"`
}

type evalRewrite struct {
	ID       string     `json:"id"`
	Mote     evalMote   `json:"mote"`
	Motes    []evalMote `json:"motes"`
	MustKeep []string   `json:"must_keep"`
}

func readEval[T any](dir, name string) []T {
	var out []T
	for _, line := range readLines(filepath.Join(dir, name)) {
		var v T
		if json.Unmarshal([]byte(line), &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

// EvalReport is the result of running the eval set against one model.
type EvalReport struct {
	Model     string  `json:"model"`
	Calls     int     `json:"calls"`
	Failed    int     `json:"failed"`
	Valid     int     `json:"valid_json"`
	Fallback  int     `json:"fallbacks"`
	Seconds   float64 `json:"seconds"`
	Input     int     `json:"input_tokens"`
	Output    int     `json:"output_tokens"`
	PeakRSS   int64   `json:"peak_rss_bytes,omitempty"`
	LastError string  `json:"last_error,omitempty"`

	Pairs     int                       `json:"pairs"`
	PairExact int                       `json:"pairs_exact"`
	Confusion map[string]map[string]int `json:"confusion"` // gold -> predicted
	// Links are the non-none answers that survive the evidence check: what
	// would actually reach the graph.
	Linked       int `json:"links_proposed"`
	LinkedReal   int `json:"links_real"`     // gold is not none
	LinkedExact  int `json:"links_exact"`    // and the relation matches
	Related      int `json:"links_possible"` // gold pairs that are not none
	EvidenceFail int `json:"evidence_rejected"`

	Actions, ActionsHit                 int
	TagChosen, TagCorrect, TagWanted    int
	Compress, CompressKept, CompressCut int
	Merge, MergeKept                    int
}

// LinkPrecision is the share of proposed links that are real links.
func (r EvalReport) LinkPrecision() float64 { return ratio(r.LinkedReal, r.Linked) }

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

// RunEval scores a model on the eval set in dir. writer, when not nil, is
// scored on the compression and merge cases.
func RunEval(dir string, inv, writer Invoker, limit int, progress io.Writer) (EvalReport, error) {
	r := EvalReport{Model: inv.Model(), Confusion: map[string]map[string]int{}}
	pairs := append(readEval[evalPair](dir, "pairs.jsonl"), readEval[evalPair](dir, evalLocal)...)
	singles := readEval[evalSingle](dir, "motes.jsonl")
	if len(pairs) == 0 && len(singles) == 0 {
		return r, fmt.Errorf("no eval cases in %s", dir)
	}
	cut := func(n int) int {
		if limit > 0 {
			return min(n, limit)
		}
		return n
	}
	pairs, singles = pairs[:cut(len(pairs))], singles[:cut(len(singles))]

	var lastErr error
	ask := func(with Invoker, req StructuredRequest, v any) (string, bool) {
		r.Calls++
		res, err := invokeStructured(with, req)
		if err != nil {
			r.Failed++
			lastErr = err
			return "", false
		}
		r.Input += res.InputTokens
		r.Output += res.OutputTokens
		if res.Fallback {
			r.Fallback++
		}
		if !decodeAnswer(res.Response, v) {
			return res.Response, false
		}
		r.Valid++
		return res.Response, true
	}
	start := time.Now()

	builds := 0
	for i, p := range pairs {
		a, b := p.A.mote(), p.B.mote()
		// Every other builds_on case is turned around, so that a model which
		// always answers one direction cannot pass.
		want := RelABuildsOnB
		if p.Label == "builds_on" {
			if builds%2 == 1 {
				a, b, want = b, a, RelBBuildsOnA
			}
			builds++
		}
		var ans pairAnswer
		_, ok := ask(inv, PairRequest(a, b), &ans)
		if r.Failed >= 3 && r.Failed == r.Calls {
			return r, fmt.Errorf("every model request failed: %w", lastErr)
		}
		got := "invalid"
		if ok {
			if evalLabel(ans.Relation) == "builds_on" && evidenceFound(ans.Evidence, a, b) {
				ans.Relation = confirmDirection(a, b, func(req StructuredRequest) (string, bool) {
					var d map[string]any
					return ask(inv, req, &d)
				})
			}
			got = evalLabel(ans.Relation)
		}
		r.Pairs++
		if r.Confusion[p.Label] == nil {
			r.Confusion[p.Label] = map[string]int{}
		}
		r.Confusion[p.Label][got]++
		exact := got == p.Label && (got != "builds_on" || ans.Relation == want)
		if exact {
			r.PairExact++
		}
		if p.Label != RelNone {
			r.Related++
		}
		if ok && got != RelNone {
			if !evidenceFound(ans.Evidence, a, b) {
				r.EvidenceFail++
			} else {
				r.Linked++
				if p.Label != RelNone {
					r.LinkedReal++
				}
				if exact {
					r.LinkedExact++
				}
			}
		}
		if (i+1)%20 == 0 {
			fmt.Fprintf(progress, "  %d/%d pairs\n", i+1, len(pairs))
		}
	}

	for _, s := range singles {
		m := s.Mote.mote()
		var act actionAnswer
		if _, ok := ask(inv, ActionRequest(m), &act); ok {
			action, usable := checkAction(act.Action)
			low := strings.ToLower(action)
			hit := usable
			for _, group := range s.ActionKeywords {
				hit = hit && slices.ContainsFunc(group, func(k string) bool { return strings.Contains(low, strings.ToLower(k)) })
			}
			if hit {
				r.ActionsHit++
			}
		}
		r.Actions++

		var tags tagAnswer
		if _, ok := ask(inv, TagRequest(m, s.TagVocab), &tags); ok {
			chosen, _ := checkTags(tags.Tags, nil, s.TagVocab)
			r.TagChosen += len(chosen)
			for _, t := range chosen {
				if slices.Contains(s.WantTags, t) {
					r.TagCorrect++
				}
			}
		}
		r.TagWanted += len(s.WantTags)
	}

	if writer != nil {
		kept := func(text string, want []string) bool {
			return !slices.ContainsFunc(want, func(s string) bool { return !strings.Contains(text, s) })
		}
		for _, c := range readEval[evalRewrite](dir, "compress.jsonl")[:cut(len(readEval[evalRewrite](dir, "compress.jsonl")))] {
			var ans proseAnswer
			ask(writer, CompressRequest(c.Mote.mote()), &ans)
			r.Compress++
			if ans.Body != "" && kept(ans.Body, c.MustKeep) && keepsLayout(ans.Body, c.Mote.mote()) {
				r.CompressKept++
				if len(ans.Body) < len(c.Mote.Body) {
					r.CompressCut++
				}
			}
		}
		for _, c := range readEval[evalRewrite](dir, "merge.jsonl")[:cut(len(readEval[evalRewrite](dir, "merge.jsonl")))] {
			var motes []*core.Mote
			for _, m := range c.Motes {
				motes = append(motes, m.mote())
			}
			var ans proseAnswer
			ask(writer, MergeRequest(motes), &ans)
			r.Merge++
			if kept(ans.Title+"\n"+ans.Body, c.MustKeep) && keepsLayout(ans.Body, motes...) {
				r.MergeKept++
			}
		}
	}
	r.Seconds = time.Since(start).Seconds()
	if lastErr != nil {
		r.LastError = lastErr.Error()
	}

	_ = closeInvoker(inv)
	if writer != nil {
		_ = closeInvoker(writer)
	}
	r.PeakRSS = peakRSS(inv)
	return r, nil
}

// Print writes the report as text.
func (r EvalReport) Print(w io.Writer) {
	fmt.Fprintf(w, "\nModel: %s\n", r.Model)
	fmt.Fprintf(w, "Calls: %d, failed %d, valid JSON %.1f%%, fallbacks %d\n", r.Calls, r.Failed, 100*ratio(r.Valid, r.Calls), r.Fallback)
	fmt.Fprintf(w, "Time: %.0f s (%.1f s/call), %d in / %d out tokens, %.1f output tok/s overall\n",
		r.Seconds, r.Seconds/float64(max(r.Calls, 1)), r.Input, r.Output, float64(r.Output)/max(r.Seconds, 0.001))
	if r.LastError != "" {
		fmt.Fprintf(w, "Last error: %s\n", r.LastError)
	}
	if r.PeakRSS > 0 {
		fmt.Fprintf(w, "Peak server memory: %.2f GB\n", float64(r.PeakRSS)/1e9)
	}
	fmt.Fprintf(w, "Pairs: %d, exact relation %.0f%%\n", r.Pairs, 100*ratio(r.PairExact, r.Pairs))
	fmt.Fprintf(w, "  link precision %.0f%% (%d/%d), with exact relation %.0f%%, recall %.0f%%, evidence check rejected %d\n",
		100*r.LinkPrecision(), r.LinkedReal, r.Linked, 100*ratio(r.LinkedExact, r.Linked), 100*ratio(r.LinkedReal, r.Related), r.EvidenceFail)
	labels := []string{"none", "relates_to", "builds_on", "contradicts", "duplicate"}
	fmt.Fprintf(w, "  %-12s", "gold\\got")
	for _, l := range labels {
		fmt.Fprintf(w, " %11s", l)
	}
	fmt.Fprintln(w)
	for _, gold := range labels {
		fmt.Fprintf(w, "  %-12s", gold)
		for _, got := range labels {
			fmt.Fprintf(w, " %11d", r.Confusion[gold][got])
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "Actions: %.0f%% (%d/%d)\n", 100*ratio(r.ActionsHit, r.Actions), r.ActionsHit, r.Actions)
	fmt.Fprintf(w, "Tags: precision %.0f%%, recall %.0f%%\n", 100*ratio(r.TagCorrect, r.TagChosen), 100*ratio(r.TagCorrect, r.TagWanted))
	if r.Compress+r.Merge > 0 {
		fmt.Fprintf(w, "Writer: compression kept every fact %d/%d (and shorter %d), merge %d/%d\n",
			r.CompressKept, r.Compress, r.CompressCut, r.MergeKept, r.Merge)
	}
}
