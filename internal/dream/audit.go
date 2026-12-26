// SPDX-License-Identifier: MIT
package dream

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"motes/internal/core"
)

const (
	answersFile  = "answers.jsonl"
	rejectedFile = "rejected.jsonl"
	evalLocal    = "eval_local.jsonl"
)

// answerRecord is the model output behind a verdict ID. It stays in the
// project's dream directory because it derives from mote text.
type answerRecord struct {
	ID      string   `json:"id"`
	Task    string   `json:"task"`
	Verdict string   `json:"verdict"`
	Text    string   `json:"text,omitempty"`
	MoteIDs []string `json:"mote_ids"`
}

func appendLine(dreamDir, name string, v any) {
	line, err := json.Marshal(v)
	if err != nil || os.MkdirAll(dreamDir, 0o755) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dreamDir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

func readLines(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func appendAnswer(dreamDir string, a answerRecord) { appendLine(dreamDir, answersFile, a) }

// rememberRejected stops a rejected proposal from being offered again.
func rememberRejected(dreamDir string, v Vision) { appendLine(dreamDir, rejectedFile, visionKey(v)) }

// pendingAndProposed combines visions still awaiting review with this run's,
// without repeats and without proposals a reviewer has rejected.
func pendingAndProposed(dreamDir string, pending, proposed []Vision) []Vision {
	rejected := map[string]bool{}
	for _, line := range readLines(filepath.Join(dreamDir, rejectedFile)) {
		var key string
		if json.Unmarshal([]byte(line), &key) == nil {
			rejected[key] = true
		}
	}
	var out []Vision
	seen := map[string]bool{}
	for _, v := range append(append([]Vision{}, pending...), proposed...) {
		key := visionKey(v)
		if !seen[key] && !rejected[key] {
			seen[key] = true
			out = append(out, v)
		}
	}
	return out
}

// Audit shows a random sample of this project's verdicts, including applied and
// "none" ones, without naming the model, and records whether each is right.
// Judged pairs are also saved as eval cases.
func Audit(root string, mm *core.MoteManager, n int, in io.Reader, out io.Writer) (int, error) {
	dreamDir := filepath.Join(root, "dream")
	judged := map[string]bool{}
	for _, o := range readRecords[OutcomeRecord](outcomesFile) {
		if o.Kind == OutcomeAuditRight || o.Kind == OutcomeAuditWrong {
			judged[o.VerdictID] = true
		}
	}
	var open []answerRecord
	for _, line := range readLines(filepath.Join(dreamDir, answersFile)) {
		var a answerRecord
		if json.Unmarshal([]byte(line), &a) == nil && a.ID != "" && !judged[a.ID] {
			open = append(open, a)
		}
	}
	rand.Shuffle(len(open), func(i, j int) { open[i], open[j] = open[j], open[i] })

	reader := bufio.NewReader(in)
	ask := func(prompt string) (string, error) {
		fmt.Fprint(out, prompt)
		s, err := reader.ReadString('\n')
		return strings.ToLower(strings.TrimSpace(s)), err
	}

	done := 0
	for _, a := range open {
		if done >= n {
			break
		}
		var motes []*core.Mote
		for _, id := range a.MoteIDs {
			if m, err := mm.Read(id); err == nil {
				motes = append(motes, m)
			}
		}
		if len(motes) != len(a.MoteIDs) || len(motes) == 0 {
			continue // a note was since removed
		}
		fmt.Fprintf(out, "\n=== %d/%d · %s ===\n", done+1, n, a.Task)
		for i, m := range motes {
			fmt.Fprintf(out, "\n[%c] %s (%s) tags %v\n%s\n", 'A'+i, m.Title, m.Type, m.Tags, truncateBody(m.Body, taskBodyWords))
		}
		fmt.Fprintf(out, "\nProposed: %s\n%s\n", a.Verdict, a.Text)
		choice, err := ask("[c]orrect / [w]rong / [s]kip / [q]uit: ")
		if choice == "q" || (err != nil && choice == "") {
			break
		}
		label := a.Verdict
		switch choice {
		case "c":
			RecordOutcome(a.ID, OutcomeAuditRight, 0)
		case "w":
			RecordOutcome(a.ID, OutcomeAuditWrong, 0)
			label = ""
			if a.Task == TaskPair {
				answer, _ := ask("Right relation (none, relates_to, a_builds_on_b, b_builds_on_a, contradicts, duplicate; empty to skip): ")
				if slices.Contains([]string{RelNone, RelRelates, RelABuildsOnB, RelBBuildsOnA, RelConflict, RelDuplicate}, answer) {
					label = answer
				}
			}
		default:
			continue
		}
		done++
		if a.Task == TaskPair && label != "" && len(motes) == 2 {
			appendLine(dreamDir, evalLocal, newEvalPair(a.ID, motes[0], motes[1], label))
		}
	}
	return done, nil
}
