// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"motes/internal/core"
	"motes/internal/jsonenv"
	"motes/internal/security"
	"motes/internal/strata"
)

// FlowStats holds inflow/outflow counts for 7d, 30d, and 90d windows.
type FlowStats struct {
	Created7d, Created30d, Created90d          int
	Deprecated7d, Deprecated30d, Deprecated90d int
}

// computeFlowStats counts mote creation and status-transition outflows per time window.
// Outflow counts only motes with a recorded StatusChangedAt; pre-existing motes without
// that field are excluded from deprecated windows (backward-compatible).
func computeFlowStats(motes []*core.Mote) FlowStats {
	now := time.Now()
	var fs FlowStats
	for _, m := range motes {
		created := now.Sub(m.CreatedAt).Hours() / 24
		if created <= 7 {
			fs.Created7d++
		}
		if created <= 30 {
			fs.Created30d++
		}
		if created <= 90 {
			fs.Created90d++
		}
		if m.StatusChangedAt != nil &&
			(m.Status == "deprecated" || m.Status == "archived" || m.Status == "completed") {
			changed := now.Sub(*m.StatusChangedAt).Hours() / 24
			if changed <= 7 {
				fs.Deprecated7d++
			}
			if changed <= 30 {
				fs.Deprecated30d++
			}
			if changed <= 90 {
				fs.Deprecated90d++
			}
		}
	}
	return fs
}

// exitCodeError lets a RunE return an explicit process exit code that main()
// honors instead of the default 1. Use it when a command needs a distinct
// exit code to convey semantic meaning to shell callers — for example,
// `mote update --claim` returns code 2 on lost-race contention so shell
// loops can retry without confusing it with a real error.
type exitCodeError struct {
	code int
	err  error
}

func (e *exitCodeError) Error() string { return e.err.Error() }
func (e *exitCodeError) Unwrap() error { return e.err }

// jsonEnvErr returns the right error type for a JSON-emitting command's RunE.
// When the caller requested --json AND envelope mode is active, it returns a
// *jsonenv.EnvelopedError so main() emits the structured error envelope on
// stderr. Otherwise it returns an *exitCodeError so the prose-error behaviour
// is preserved byte-for-byte for legacy callers.
//
// Stable codes live in docs/JSON_SCHEMA.md §5; add new sites there at the same
// time as adding them here.
func jsonEnvErr(jsonFlag bool, code string, exit int, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if jsonFlag && jsonenv.Mode() == jsonenv.ModeEnvelope {
		return &jsonenv.EnvelopedError{Code: code, Message: msg, ExitCode: exit}
	}
	return &exitCodeError{code: exit, err: errors.New(msg)}
}

// findMemoryRoot walks cwd upward looking for a .memory/ directory.
func findMemoryRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := cwd
	for {
		candidate := filepath.Join(dir, ".memory")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("no .memory/ directory found (run 'mote init' to initialize)")
}

// mustFindRoot returns the .memory/ path or exits with an error message.
func mustFindRoot() string {
	root, err := findMemoryRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	return root
}

// initMemoryDir creates .memory/ and .memory/nodes/ if absent.
func initMemoryDir(root string) error {
	return os.MkdirAll(filepath.Join(root, "nodes"), 0755)
}

// readAllWithGlobal reads project-local motes and merges with global motes.
func readAllWithGlobal(mm *core.MoteManager) ([]*core.Mote, error) {
	return mm.ReadAllWithGlobal()
}

// openEditor opens the given file in $EDITOR (or vi as fallback).
func openEditor(path string) error {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}

	// Validate the editor command for security
	if err := security.ValidateCommand(editor); err != nil {
		return fmt.Errorf("invalid EDITOR command: %w", err)
	}

	cmd := exec.Command(editor, path)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// loadMoteBM25 loads the persistent BM25 index from disk. An index whose
// Version differs from strata.CurrentBM25Version (older, missing or newer) is
// rebuilt from local + global motes and persisted; a current index is returned
// as-is without rewriting.
func loadMoteBM25(root string) (*strata.BM25Index, error) {
	bm25m := core.NewMoteBM25Manager(root)
	data, err := bm25m.LoadRaw()
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, nil
	}
	var idx strata.BM25Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, err
	}
	if idx.Version == strata.CurrentBM25Version {
		return &idx, nil
	}
	motes, err := readAllWithGlobal(core.NewMoteManager(root))
	if err != nil {
		return nil, fmt.Errorf("rebuild stale BM25 index: %w", err)
	}
	rebuilt, err := rebuildMoteBM25Index(root, motes)
	if rebuilt != nil {
		if err != nil {
			warnBM25PersistOnce.Do(func() {
				fmt.Fprintf(os.Stderr, "warning: BM25 index rebuilt in memory but not saved: %v\n", err)
			})
		}
		return rebuilt, nil
	}
	return nil, err
}

var warnBM25PersistOnce sync.Once

// bm25TextSearcher adapts *strata.BM25Index to core.TextSearcher.
type bm25TextSearcher struct {
	idx *strata.BM25Index
}

func (b *bm25TextSearcher) Search(query string, topK int) []core.TextSearchResult {
	results := b.idx.Search(query, topK)
	out := make([]core.TextSearchResult, len(results))
	for i, r := range results {
		out[i] = core.TextSearchResult{ID: r.Chunk.ID, Score: r.Score}
	}
	return out
}

// loadTextSearcher loads BM25 and wraps it as a core.TextSearcher. Returns nil on error.
func loadTextSearcher(root string) core.TextSearcher {
	idx, err := loadMoteBM25(root)
	if err != nil || idx == nil {
		return nil
	}
	return &bm25TextSearcher{idx: idx}
}

// rebuildMoteBM25 builds a BM25 index from motes and saves it to disk.
func rebuildMoteBM25(root string, motes []*core.Mote) error {
	_, err := rebuildMoteBM25Index(root, motes)
	return err
}

// rebuildMoteBM25Index is rebuildMoteBM25 that also returns the built index.
func rebuildMoteBM25Index(root string, motes []*core.Mote) (*strata.BM25Index, error) {
	chunks := make([]strata.Chunk, len(motes))
	for i, m := range motes {
		chunks[i] = strata.Chunk{
			ID:   m.ID,
			Text: m.Title + " " + m.Body,
		}
	}
	idx := strata.BuildBM25Index(chunks)
	data, err := json.Marshal(idx)
	if err != nil {
		return nil, err
	}
	// On a persist failure the built index is still returned alongside the error.
	return idx, core.NewMoteBM25Manager(root).SaveRaw(data)
}

// appendAutoLinks BM25-searches allMotes for matches to m's title+body,
// then appends top matches as [[id]] wikilinks to m's body.
func appendAutoLinks(mm *core.MoteManager, m *core.Mote, allMotes []*core.Mote, cfg *core.Config) error {
	if cfg.Linking.MaxAutoLinks <= 0 {
		return nil
	}

	// Build ephemeral BM25 index from all motes
	chunks := make([]strata.Chunk, len(allMotes))
	for i, am := range allMotes {
		chunks[i] = strata.Chunk{
			ID:   am.ID,
			Text: am.Title + " " + am.Body,
		}
	}
	idx := strata.BuildBM25Index(chunks)

	// Search using the new mote's content
	query := m.Title + " " + m.Body
	results := idx.Search(query, cfg.Linking.MaxAutoLinks+1) // +1 to allow for self-filtering

	// linking.min_score at its default (or unset) means "adaptive": scale the
	// bar with corpus size. An explicit non-default value is honoured as is.
	minScore := cfg.Linking.MinScore
	if minScore <= 0 || minScore == core.DefaultLinkingMinScore {
		minScore = idx.ThresholdFor("linking")
	}

	// Filter: exclude self, below threshold
	var links []string
	for _, r := range results {
		if r.Chunk.ID == m.ID {
			continue
		}
		if r.Score < minScore {
			continue
		}
		links = append(links, r.Chunk.ID)
		if len(links) >= cfg.Linking.MaxAutoLinks {
			break
		}
	}

	if len(links) == 0 {
		return nil
	}

	// Build "See also:" line
	seeAlso := "See also:"
	for _, id := range links {
		seeAlso += " [[" + id + "]]"
	}

	// Append under the mote lock as a read-modify-write of the file, so a
	// concurrent Update of this mote is not overwritten by the stale m.
	if err := mm.AppendBody(m.ID, "\n"+seeAlso); err != nil {
		return err
	}
	m.Body += "\n" + seeAlso
	return nil
}
