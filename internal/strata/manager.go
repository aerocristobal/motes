// SPDX-License-Identifier: MIT
package strata

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"motes/internal/core"
	"motes/internal/security"
)

// maxChunksFileBytes caps the size of chunks.jsonl we will load for incremental
// reuse. Files larger than this are treated as corrupted (a basename-collision
// bug in v<0.4.18 could blow chunks.jsonl up to multiple GB) and the corpus is
// rebuilt from scratch instead of OOMing the process.
const maxChunksFileBytes = 512 * 1024 * 1024

// maxChunkLineBytes is the per-line scanner buffer for streaming chunks.jsonl.
// Individual chunks should not exceed this; oversized lines indicate corruption.
const maxChunkLineBytes = 16 * 1024 * 1024

// StrataManager coordinates corpus operations: ingest, query, list, remove.
type StrataManager struct {
	root    string // .memory/ root
	config  core.StrataConfig
	chunker *Chunker
}

// CorpusManifest holds metadata about a strata corpus.
type CorpusManifest struct {
	Name         string            `json:"name"`
	SourcePaths  []string          `json:"source_paths"`
	SourceHashes map[string]string `json:"source_hashes,omitempty"`
	ChunkCount   int               `json:"chunk_count"`
	CreatedAt    string            `json:"created_at"`
	LastUpdated  string            `json:"last_updated"`
}

// CorpusInfo is manifest + associated anchor mote ID.
type CorpusInfo struct {
	Manifest CorpusManifest
	AnchorID string
}

// QueryLogEntry records a strata query for dream cycle analysis.
type QueryLogEntry struct {
	Timestamp    string  `json:"timestamp"`
	Query        string  `json:"query"`
	Corpus       string  `json:"corpus"`
	ResultsCount int     `json:"results_count"`
	TopChunkID   string  `json:"top_chunk_id,omitempty"`
	TopScore     float64 `json:"top_score"`
}

// NewStrataManager creates a manager from the .memory root and strata config.
func NewStrataManager(root string, cfg core.StrataConfig) *StrataManager {
	return &StrataManager{
		root:   root,
		config: cfg,
		chunker: NewChunker(
			cfg.Chunking.Strategy,
			cfg.Chunking.MaxChunkTokens,
			cfg.Chunking.OverlapTokens,
		),
	}
}

func (sm *StrataManager) strataDir() string {
	return filepath.Join(sm.root, "strata")
}

func (sm *StrataManager) corpusDir(name string) (string, error) {
	if err := security.ValidateCorpusName(name); err != nil {
		return "", fmt.Errorf("invalid corpus name: %w", err)
	}
	return filepath.Join(sm.strataDir(), name), nil
}

// supportedExt returns true for file types we can ingest.
var supportedExts = map[string]bool{
	".md": true, ".txt": true, ".go": true, ".py": true,
	".js": true, ".ts": true, ".rs": true, ".sh": true,
	".rb": true, ".java": true, ".c": true, ".cpp": true,
	".h": true, ".css": true, ".html": true, ".yaml": true,
	".yml": true, ".json": true, ".toml": true, ".xml": true,
}

// IsCodeFile returns true if the file extension is a supported code/text type.
func IsCodeFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return supportedExts[ext]
}

// AddCorpus ingests files from paths into a named corpus.
func (sm *StrataManager) AddCorpus(name string, paths []string, createAnchor bool, mm *core.MoteManager) error {
	corpusDir, err := sm.corpusDir(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(corpusDir, 0755); err != nil {
		return fmt.Errorf("create corpus dir: %w", err)
	}

	var allChunks []Chunk
	var sourcePaths []string

	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("stat %s: %w", p, err)
		}

		if info.IsDir() {
			err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				ext := strings.ToLower(filepath.Ext(path))
				if !supportedExts[ext] {
					return nil
				}
				chunks, readErr := sm.chunkFile(path, name)
				if readErr != nil {
					return readErr
				}
				allChunks = append(allChunks, chunks...)
				sourcePaths = append(sourcePaths, path)
				return nil
			})
			if err != nil {
				return fmt.Errorf("walk %s: %w", p, err)
			}
		} else {
			chunks, err := sm.chunkFile(p, name)
			if err != nil {
				return err
			}
			allChunks = append(allChunks, chunks...)
			sourcePaths = append(sourcePaths, p)
		}
	}

	if len(allChunks) == 0 {
		return fmt.Errorf("no content found in provided paths")
	}

	// Write chunks.jsonl
	if err := sm.writeChunks(name, allChunks); err != nil {
		return err
	}

	// Build and write BM25 index
	bm25Idx := BuildBM25Index(allChunks)
	if err := sm.writeBM25(name, bm25Idx); err != nil {
		return err
	}

	// Compute source hashes
	sourceHashes := make(map[string]string, len(sourcePaths))
	for _, p := range sourcePaths {
		if h, err := fileHash(p); err == nil {
			sourceHashes[p] = h
		}
	}

	// Write manifest
	now := time.Now().UTC().Format(time.RFC3339)
	manifest := CorpusManifest{
		Name:         name,
		SourcePaths:  sourcePaths,
		SourceHashes: sourceHashes,
		ChunkCount:   len(allChunks),
		CreatedAt:    now,
		LastUpdated:  now,
	}

	// Check for existing manifest to preserve CreatedAt
	existing, err := sm.loadManifest(name)
	if err == nil {
		manifest.CreatedAt = existing.CreatedAt
	}

	if err := sm.writeManifest(name, manifest); err != nil {
		return err
	}

	// Create anchor mote
	if createAnchor && mm != nil {
		_, err := mm.Create("anchor", name+" reference", core.CreateOpts{
			Weight:       0.3,
			Tags:         []string{name},
			StrataCorpus: name,
			Body:         fmt.Sprintf("Anchor mote for strata corpus '%s'. %d chunks from %d sources.", name, len(allChunks), len(sourcePaths)),
		})
		if err != nil {
			return fmt.Errorf("create anchor mote: %w", err)
		}
	}

	return nil
}

func (sm *StrataManager) chunkFile(path, corpus string) ([]Chunk, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return sm.chunker.ChunkFile(string(data), path, corpus), nil
}

// Query searches a specific corpus for relevant chunks.
func (sm *StrataManager) Query(topic, corpus string, topK int) ([]ChunkResult, error) {
	bm25Idx, err := sm.loadBM25(corpus)
	if err != nil {
		return nil, fmt.Errorf("load bm25 for %s: %w", corpus, err)
	}

	chunks, err := sm.loadChunks(corpus)
	if err != nil {
		return nil, fmt.Errorf("load chunks for %s: %w", corpus, err)
	}

	results := bm25Idx.Search(topic, topK)

	// Hydrate chunk text from chunks.jsonl
	chunkMap := make(map[string]Chunk, len(chunks))
	for _, c := range chunks {
		chunkMap[c.ID] = c
	}
	for i := range results {
		if full, ok := chunkMap[results[i].Chunk.ID]; ok {
			results[i].Chunk = full
		}
	}

	// Log query
	sm.logQuery(topic, corpus, results)

	return results, nil
}

// QueryAll searches all corpora and interleaves results by score.
func (sm *StrataManager) QueryAll(topic string, topK int) ([]ChunkResult, error) {
	corpora, err := sm.ListCorpora()
	if err != nil {
		return nil, err
	}
	if len(corpora) == 0 {
		return nil, nil
	}

	var allResults []ChunkResult
	var reingest []error
	for _, c := range corpora {
		results, err := sm.Query(topic, c.Manifest.Name, topK)
		if err != nil {
			if errors.Is(err, ErrReingestRequired) {
				reingest = append(reingest, err)
			}
			continue
		}
		allResults = append(allResults, results...)
	}

	// Sort by score descending, cap at topK
	sort.Slice(allResults, func(i, j int) bool {
		return allResults[i].Score > allResults[j].Score
	})
	if len(allResults) > topK {
		allResults = allResults[:topK]
	}
	// Results from healthy corpora are still returned alongside the error so
	// callers can report corpora that need re-ingesting without losing them.
	return allResults, errors.Join(reingest...)
}

// ListCorpora returns info about all available corpora.
func (sm *StrataManager) ListCorpora() ([]CorpusInfo, error) {
	strataDir := sm.strataDir()
	entries, err := os.ReadDir(strataDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var corpora []CorpusInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		manifest, err := sm.loadManifest(entry.Name())
		if err != nil {
			continue
		}
		corpora = append(corpora, CorpusInfo{Manifest: *manifest})
	}
	return corpora, nil
}

// UpdateCorpus re-ingests changed files for an existing corpus.
// Unchanged files (by SHA256 hash) are skipped.
func (sm *StrataManager) UpdateCorpus(name string) (changed int, err error) {
	manifest, err := sm.loadManifest(name)
	if err != nil {
		return 0, fmt.Errorf("load manifest for %s: %w", name, err)
	}

	// Stream existing chunks once, grouped by full SourcePath. See note in
	// EnsureCorpus about the basename-collision bug this fix addresses.
	chunksBySource, _ := sm.streamChunksBySource(name)

	var allChunks []Chunk
	var newPaths []string
	newHashes := make(map[string]string)

	for _, p := range manifest.SourcePaths {
		info, statErr := os.Stat(p)
		if statErr != nil {
			continue // deleted file — skip
		}
		if info.IsDir() {
			continue
		}
		h, _ := fileHash(p)
		newHashes[p] = h

		if chunksBySource != nil && manifest.SourceHashes != nil && manifest.SourceHashes[p] == h {
			if cached, ok := chunksBySource[p]; ok {
				allChunks = append(allChunks, cached...)
				newPaths = append(newPaths, p)
				continue
			}
		}

		chunks, readErr := sm.chunkFile(p, name)
		if readErr != nil {
			continue
		}
		allChunks = append(allChunks, chunks...)
		newPaths = append(newPaths, p)
		changed++
	}

	if len(allChunks) == 0 {
		return 0, fmt.Errorf("no content after update")
	}

	if err := sm.writeChunks(name, allChunks); err != nil {
		return 0, err
	}
	bm25Idx := BuildBM25Index(allChunks)
	if err := sm.writeBM25(name, bm25Idx); err != nil {
		return 0, err
	}

	manifest.SourcePaths = newPaths
	manifest.SourceHashes = newHashes
	manifest.ChunkCount = len(allChunks)
	manifest.LastUpdated = time.Now().UTC().Format(time.RFC3339)
	return changed, sm.writeManifest(name, *manifest)
}

// EnsureCorpus creates or updates a corpus with the given file paths.
// If the corpus exists, new paths are merged with existing ones and only
// changed/new files are re-chunked. Returns the count of changed/new files.
func (sm *StrataManager) EnsureCorpus(name string, paths []string) (int, error) {
	if len(paths) == 0 {
		return 0, nil
	}

	manifest, loadErr := sm.loadManifest(name)
	if loadErr != nil || manifest == nil {
		// Corpus doesn't exist — create it
		if err := sm.AddCorpus(name, paths, false, nil); err != nil {
			return 0, err
		}
		return len(paths), nil
	}

	// Union existing source paths with new paths
	pathSet := make(map[string]bool, len(manifest.SourcePaths)+len(paths))
	for _, p := range manifest.SourcePaths {
		pathSet[p] = true
	}
	for _, p := range paths {
		pathSet[p] = true
	}
	var unionPaths []string
	for p := range pathSet {
		unionPaths = append(unionPaths, p)
	}
	sort.Strings(unionPaths)

	// Re-chunk with hash-based skip for unchanged files.
	//
	// Group existing chunks by full SourcePath (not basename) to avoid the
	// O(N²) chunk-multiplication bug fixed in v0.4.18: when multiple files
	// shared a basename (e.g. services/*/install.sh), each unchanged-path
	// lookup pulled chunks for every colliding file, and those duplicates
	// were rewritten on each ensure run, ballooning chunks.jsonl to multiple
	// GB and OOMing session-end.
	chunksBySource, _ := sm.streamChunksBySource(name)

	var allChunks []Chunk
	var keptPaths []string
	newHashes := make(map[string]string)
	changed := 0

	for _, p := range unionPaths {
		if _, statErr := os.Stat(p); statErr != nil {
			continue // deleted file — drop
		}
		h, _ := fileHash(p)
		newHashes[p] = h

		if chunksBySource != nil && manifest.SourceHashes != nil && manifest.SourceHashes[p] == h {
			if cached, ok := chunksBySource[p]; ok {
				allChunks = append(allChunks, cached...)
				keptPaths = append(keptPaths, p)
				continue
			}
			// Hash matches but no chunks present for this exact path —
			// fall through and re-chunk to repair the corpus.
		}

		chunks, readErr := sm.chunkFile(p, name)
		if readErr != nil {
			continue
		}
		allChunks = append(allChunks, chunks...)
		keptPaths = append(keptPaths, p)
		changed++
	}

	if changed == 0 {
		return 0, nil
	}

	if len(allChunks) == 0 {
		return 0, fmt.Errorf("no content after ensure")
	}

	if err := sm.writeChunks(name, allChunks); err != nil {
		return 0, err
	}
	bm25Idx := BuildBM25Index(allChunks)
	if err := sm.writeBM25(name, bm25Idx); err != nil {
		return 0, err
	}

	manifest.SourcePaths = keptPaths
	manifest.SourceHashes = newHashes
	manifest.ChunkCount = len(allChunks)
	manifest.LastUpdated = time.Now().UTC().Format(time.RFC3339)
	return changed, sm.writeManifest(name, *manifest)
}

func fileHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}

// RemoveCorpus deletes a corpus and its files.
func (sm *StrataManager) RemoveCorpus(name string) error {
	dir, err := sm.corpusDir(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return fmt.Errorf("corpus %q not found", name)
	}
	return os.RemoveAll(dir)
}

// File I/O helpers

func (sm *StrataManager) writeChunks(corpus string, chunks []Chunk) error {
	corpusDir, err := sm.corpusDir(corpus)
	if err != nil {
		return err
	}
	path := filepath.Join(corpusDir, "chunks.jsonl")
	var buf strings.Builder
	for _, c := range chunks {
		line, err := json.Marshal(c)
		if err != nil {
			return fmt.Errorf("marshal chunk: %w", err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return core.AtomicWrite(path, []byte(buf.String()), 0644)
}

// streamChunksBySource reads chunks.jsonl line-by-line and groups chunks by
// their full SourcePath. Returns (nil, nil) if the file is missing or exceeds
// maxChunksFileBytes — both cases force the caller to rebuild from scratch
// rather than load a pathologically large (likely corrupted) corpus into RAM.
func (sm *StrataManager) streamChunksBySource(corpus string) (map[string][]Chunk, error) {
	corpusDir, err := sm.corpusDir(corpus)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(corpusDir, "chunks.jsonl")
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if info.Size() > maxChunksFileBytes {
		fmt.Fprintf(os.Stderr, "warning: strata corpus %q chunks.jsonl is %d bytes (>%d); rebuilding from scratch\n",
			corpus, info.Size(), maxChunksFileBytes)
		return nil, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	result := make(map[string][]Chunk)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxChunkLineBytes)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var c Chunk
		if err := json.Unmarshal(line, &c); err != nil {
			continue
		}
		result[c.SourcePath] = append(result[c.SourcePath], c)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan chunks.jsonl for %q: %w", corpus, err)
	}
	return result, nil
}

func (sm *StrataManager) loadChunks(corpus string) ([]Chunk, error) {
	corpusDir, err := sm.corpusDir(corpus)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(corpusDir, "chunks.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var chunks []Chunk
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var c Chunk
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			continue
		}
		chunks = append(chunks, c)
	}
	return chunks, nil
}

func (sm *StrataManager) writeBM25(corpus string, idx *BM25Index) error {
	corpusDir, err := sm.corpusDir(corpus)
	if err != nil {
		return err
	}
	path := filepath.Join(corpusDir, "bm25.json")
	data, err := json.Marshal(idx)
	if err != nil {
		return fmt.Errorf("marshal BM25 index: %w", err)
	}
	return core.AtomicWrite(path, data, 0644)
}

// ErrReingestRequired is returned when a corpus index is stale and cannot be
// rebuilt because its chunks.jsonl is missing.
var ErrReingestRequired = errors.New("corpus must be re-ingested")

// loadBM25 loads a corpus index. An index whose Version differs from
// CurrentBM25Version (older, missing or newer) is rebuilt from chunks.jsonl and
// persisted; a current index is returned untouched. If the stale index has no
// chunks.jsonl to rebuild from, ErrReingestRequired is returned and the old
// index is not used.
func (sm *StrataManager) loadBM25(corpus string) (*BM25Index, error) {
	corpusDir, err := sm.corpusDir(corpus)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(corpusDir, "bm25.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var idx BM25Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, err
	}
	if idx.Version == CurrentBM25Version {
		return &idx, nil
	}

	chunks, err := sm.loadChunks(corpus)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("keyword index for corpus %q is from an older version and its chunks are missing; re-ingest with `mote strata add <path> --corpus=%s`: %w", corpus, corpus, ErrReingestRequired)
	}
	if err != nil {
		return nil, err
	}
	rebuilt := BuildBM25Index(chunks)
	if err := sm.writeBM25(corpus, rebuilt); err != nil {
		return nil, err
	}
	return rebuilt, nil
}

func (sm *StrataManager) writeManifest(corpus string, m CorpusManifest) error {
	corpusDir, err := sm.corpusDir(corpus)
	if err != nil {
		return err
	}
	path := filepath.Join(corpusDir, "manifest.json")
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	return core.AtomicWrite(path, data, 0644)
}

func (sm *StrataManager) loadManifest(corpus string) (*CorpusManifest, error) {
	corpusDir, err := sm.corpusDir(corpus)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(corpusDir, "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m CorpusManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// CheckStaleness checks whether a corpus's source files have changed since last ingest.
// Returns stale=true if any source file has a different SHA256 hash or no longer exists.
func (sm *StrataManager) CheckStaleness(name string) (stale bool, changedFiles []string, missingFiles []string, err error) {
	manifest, err := sm.loadManifest(name)
	if err != nil {
		return false, nil, nil, fmt.Errorf("load manifest for %s: %w", name, err)
	}

	for path, oldHash := range manifest.SourceHashes {
		newHash, hashErr := fileHash(path)
		if hashErr != nil {
			missingFiles = append(missingFiles, path)
			continue
		}
		if newHash != oldHash {
			changedFiles = append(changedFiles, path)
		}
	}

	stale = len(changedFiles) > 0 || len(missingFiles) > 0
	return stale, changedFiles, missingFiles, nil
}

// FeedbackEntry records user relevance feedback on a strata query result.
type FeedbackEntry struct {
	Timestamp  string `json:"timestamp"`
	ChunkID    string `json:"chunk_id"`
	Corpus     string `json:"corpus"`
	QueryTerms string `json:"query_terms"`
	Useful     bool   `json:"useful"`
}

// RecordFeedback appends a relevance feedback entry to feedback.jsonl.
func (sm *StrataManager) RecordFeedback(chunkID, corpus, queryTerms string, useful bool) error {
	entry := FeedbackEntry{
		Timestamp:  time.Now().UTC().Format(time.RFC3339),
		ChunkID:    chunkID,
		Corpus:     corpus,
		QueryTerms: queryTerms,
		Useful:     useful,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal feedback: %w", err)
	}
	line = append(line, '\n')

	feedbackPath := filepath.Join(sm.strataDir(), "feedback.jsonl")
	f, err := os.OpenFile(feedbackPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("open feedback file: %w", err)
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}

// ReadFeedback reads all feedback entries from feedback.jsonl.
func (sm *StrataManager) ReadFeedback() ([]FeedbackEntry, error) {
	feedbackPath := filepath.Join(sm.strataDir(), "feedback.jsonl")
	data, err := os.ReadFile(feedbackPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var entries []FeedbackEntry
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var e FeedbackEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func (sm *StrataManager) logQuery(topic, corpus string, results []ChunkResult) {
	logPath := filepath.Join(sm.strataDir(), "query_log.jsonl")
	entry := QueryLogEntry{
		Timestamp:    time.Now().UTC().Format(time.RFC3339),
		Query:        topic,
		Corpus:       corpus,
		ResultsCount: len(results),
	}
	if len(results) > 0 {
		entry.TopChunkID = results[0].Chunk.ID
		entry.TopScore = results[0].Score
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return // Skip logging if marshal fails
	}
	line = append(line, '\n')
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(line) // Query logging is non-critical
}
