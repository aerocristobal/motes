// SPDX-License-Identifier: MIT
package dream

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"

	"motes/internal/core"
)

// Dream telemetry is a local record of what each model was asked, what it
// answered and whether that answer held up. It lives under the global root,
// holds IDs and measurements only (never mote text) and is never sent anywhere.

// Telemetry files.
const (
	runsFile     = "runs.jsonl"
	callsFile    = "calls.jsonl"
	verdictsFile = "verdicts.jsonl"
	outcomesFile = "outcomes.jsonl"
)

// RunRecord describes one dream run.
type RunRecord struct {
	RunID         string    `json:"run_id"`
	Time          time.Time `json:"time"`
	Project       string    `json:"project"`
	Model         string    `json:"model"`
	Writer        string    `json:"writer,omitempty"`
	Server        string    `json:"server"`
	Approach      string    `json:"approach"`
	PromptVersion string    `json:"prompt_version"`
	Hardware      string    `json:"hardware"`
	DurationS     float64   `json:"duration_s"`
	PeakRSSBytes  int64     `json:"peak_rss_bytes,omitempty"`
	InputTokens   int       `json:"input_tokens"`
	OutputTokens  int       `json:"output_tokens"`
	Shadow        bool      `json:"shadow,omitempty"`
}

// CallRecord describes one model request.
type CallRecord struct {
	RunID        string `json:"run_id"`
	Task         string `json:"task"`
	Model        string `json:"model"`
	LatencyMs    int64  `json:"latency_ms"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	ValidJSON    bool   `json:"valid_json"`
	Fallback     bool   `json:"fallback,omitempty"`
	FinishReason string `json:"finish_reason,omitempty"`
	Failed       bool   `json:"failed,omitempty"`
}

// Verdict dispositions.
const (
	DispositionProposed = "proposed" // became a vision
	DispositionNone     = "none"     // the model found nothing to change
	DispositionDropped  = "dropped"  // failed a deterministic check
	DispositionShadow   = "shadow"   // from a challenger; never applied
)

// VerdictRecord is one answer, or one vision in the batch approach.
type VerdictRecord struct {
	ID            string    `json:"id"`
	RunID         string    `json:"run_id"`
	Time          time.Time `json:"time"`
	Project       string    `json:"project"`
	Task          string    `json:"task"`
	Model         string    `json:"model"`
	Approach      string    `json:"approach"`
	PromptVersion string    `json:"prompt_version"`
	Verdict       string    `json:"verdict"`
	EvidenceOK    bool      `json:"evidence_ok,omitempty"`
	CacheHit      bool      `json:"cache_hit,omitempty"`
	Disposition   string    `json:"disposition"`
	MoteIDs       []string  `json:"mote_ids"`
}

// Outcome kinds.
const (
	OutcomeAccept      = "accept"
	OutcomeEdit        = "edit"
	OutcomeReject      = "reject"
	OutcomeApplied     = "applied" // auto-applied, not judged
	OutcomeDeferred    = "deferred"
	OutcomeReverted    = "reverted"
	OutcomePersisted7  = "persisted_7d"
	OutcomePersisted30 = "persisted_30d"
	OutcomeCoUsed      = "co_used"
	OutcomeAuditRight  = "audit_correct"
	OutcomeAuditWrong  = "audit_wrong"
)

// OutcomeRecord is what later happened to a verdict.
type OutcomeRecord struct {
	Time      time.Time `json:"time"`
	VerdictID string    `json:"verdict_id"`
	Kind      string    `json:"kind"`
	// EditRatio is the share of the proposed text a reviewer changed.
	EditRatio float64 `json:"edit_ratio,omitempty"`
}

// NewID returns a short random identifier for runs and verdicts.
func NewID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Hardware describes the machine a run was made on.
func Hardware() string {
	return fmt.Sprintf("%s/%s %d cpu", runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
}

// TelemetryDir returns <GlobalRoot>/dream_telemetry.
func TelemetryDir() (string, error) {
	root, err := core.GlobalRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "dream_telemetry"), nil
}

// record appends one record. Telemetry is best-effort: a failure to write it
// never fails a dream run.
func record[T any](file string, v T) {
	dir, err := TelemetryDir()
	if err != nil || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	line, err := json.Marshal(v)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

// RecordOutcome notes what happened to a verdict. Visions made before
// telemetry have no verdict ID and are skipped.
func RecordOutcome(verdictID, kind string, editRatio float64) {
	if verdictID == "" {
		return
	}
	record(outcomesFile, OutcomeRecord{Time: time.Now().UTC(), VerdictID: verdictID, Kind: kind, EditRatio: editRatio})
}

func readRecords[T any](file string) []T {
	dir, err := TelemetryDir()
	if err != nil {
		return nil
	}
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []T
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		var v T
		if json.Unmarshal(scanner.Bytes(), &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

// MinJudged is how many judged verdicts each side needs before a comparison
// names a winner.
const MinJudged = 30

// ModelStats aggregates one model used with one approach.
type ModelStats struct {
	Model, Approach     string
	Runs                int
	Correct, Wrong      int // judged by review or audit
	Accepted, Reviewed  int
	Calls, ValidJSON    int
	LatencyMs           int64
	DurationS           float64
	PeakRSSBytes        int64
	Reverted, Persisted int
	CoUsed              int
}

// Judged is the number of verdicts a person has ruled on.
func (s ModelStats) Judged() int { return s.Correct + s.Wrong }

// Interval is the 95% Wilson score interval for precision.
func (s ModelStats) Interval() (lo, hi float64) {
	n := float64(s.Judged())
	if n == 0 {
		return 0, 1
	}
	const z = 1.96
	p := float64(s.Correct) / n
	den := 1 + z*z/n
	mid := p + z*z/(2*n)
	half := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n))
	return math.Max(0, (mid-half)/den), math.Min(1, (mid+half)/den)
}

// CompareModels aggregates telemetry by model and approach. since limits it to
// verdicts and runs after that time; the zero time means all.
func CompareModels(project string, since, until time.Time) []ModelStats {
	in := func(t time.Time, p string) bool {
		return (project == "" || p == project) && !t.Before(since) && (until.IsZero() || t.Before(until))
	}
	stats := map[[2]string]*ModelStats{}
	get := func(model, approach string) *ModelStats {
		k := [2]string{model, approach}
		if stats[k] == nil {
			stats[k] = &ModelStats{Model: model, Approach: approach}
		}
		return stats[k]
	}

	runs := map[string]*ModelStats{}
	for _, r := range readRecords[RunRecord](runsFile) {
		if !in(r.Time, r.Project) {
			continue
		}
		s := get(r.Model, r.Approach)
		s.Runs++
		s.DurationS += r.DurationS
		s.PeakRSSBytes = max(s.PeakRSSBytes, r.PeakRSSBytes)
		runs[r.RunID] = s
	}
	for _, c := range readRecords[CallRecord](callsFile) {
		if s := runs[c.RunID]; s != nil {
			s.Calls++
			s.LatencyMs += c.LatencyMs
			if c.ValidJSON {
				s.ValidJSON++
			}
		}
	}

	kinds := map[string]map[string]bool{}
	for _, o := range readRecords[OutcomeRecord](outcomesFile) {
		if kinds[o.VerdictID] == nil {
			kinds[o.VerdictID] = map[string]bool{}
		}
		kinds[o.VerdictID][o.Kind] = true
	}
	for _, v := range readRecords[VerdictRecord](verdictsFile) {
		if !in(v.Time, v.Project) {
			continue
		}
		s, k := get(v.Model, v.Approach), kinds[v.ID]
		// A blind audit overrides a review decision on the same verdict.
		switch {
		case k[OutcomeAuditWrong]:
			s.Wrong++
		case k[OutcomeAuditRight]:
			s.Correct++
		case k[OutcomeReject]:
			s.Wrong++
		case k[OutcomeAccept] || k[OutcomeEdit]:
			s.Correct++
		}
		if k[OutcomeAccept] || k[OutcomeEdit] || k[OutcomeReject] {
			s.Reviewed++
			if !k[OutcomeReject] {
				s.Accepted++
			}
		}
		if k[OutcomeReverted] {
			s.Reverted++
		}
		if k[OutcomePersisted7] || k[OutcomePersisted30] {
			s.Persisted++
		}
		if k[OutcomeCoUsed] {
			s.CoUsed++
		}
	}

	out := make([]ModelStats, 0, len(stats))
	for _, s := range stats {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Model != out[j].Model {
			return out[i].Model < out[j].Model
		}
		return out[i].Approach < out[j].Approach
	})
	return out
}

// TelemetryMonths lists the months that have runs, oldest first.
func TelemetryMonths(project string) []time.Time {
	seen := map[time.Time]bool{}
	var months []time.Time
	for _, r := range readRecords[RunRecord](runsFile) {
		m := time.Date(r.Time.Year(), r.Time.Month(), 1, 0, 0, 0, 0, time.UTC)
		if (project == "" || r.Project == project) && !seen[m] {
			seen[m] = true
			months = append(months, m)
		}
	}
	sort.Slice(months, func(i, j int) bool { return months[i].Before(months[j]) })
	return months
}
