// SPDX-License-Identifier: MIT
package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"motes/internal/security"
)

// Sentinel errors for the atomic-claim primitive. Callers use errors.Is
// to distinguish lost-race contention (ErrAlreadyClaimed → CLI exit 2)
// from real errors (everything else → exit 1).
var (
	ErrAlreadyClaimed = errors.New("mote already claimed")
	ErrNotClaimable   = errors.New("mote not claimable")
	ErrNotReady       = errors.New("mote not ready")
)

// ClaimResult is returned by MoteManager.Claim. On success Claimed is true
// and ClaimedBy carries the winning agent ID. On ErrAlreadyClaimed the
// result is non-nil with Claimed=false and CurrentClaimedBy/CurrentStatus
// populated for the caller's JSON output.
type ClaimResult struct {
	Claimed          bool   `json:"claimed"`
	ClaimedBy        string `json:"claimed_by,omitempty"`
	CurrentClaimedBy string `json:"current_claimed_by,omitempty"`
	CurrentStatus    string `json:"current_status,omitempty"`
}

type MoteManager struct {
	root           string
	globalRoot     string // Override for global nodes dir; empty = default (~/.motes/nodes/)
	cache          *ReadCache
	accessBatchMux sync.Mutex // Protects access batch operations
	audit          *AuditLogger
	clock          Clock // Wall clock; tests inject a FixedClock.
}

type CreateOpts struct {
	Tags          []string
	Weight        float64
	Origin        string
	Body          string
	StrataCorpus  string
	SourceIssue   string
	Parent        string
	Acceptance    []string
	Size          string
	Local         bool // Force local storage for knowledge types
	CodeFilePaths []string
	Force         bool // Bypass security scan blocks
	Quiet         bool // Suppress security scan warnings on stderr

	// Temporal scheduling (STORY-TIME-001). Non-nil = set the field.
	// DeferUntil must be strictly in the future or Create returns an error.
	// DueAt may be in the past (back-dating a missed deadline is valid).
	DueAt      *time.Time
	DeferUntil *time.Time
}

type ListFilters struct {
	Type   string
	Tag    string
	Status string
	Stale  bool
	Ready  bool
	Parent string

	// Temporal scheduling (STORY-TIME-001).
	// Overdue keeps only motes with DueAt < now AND IsLive(status).
	// IncludeDeferred, when combined with Ready, suppresses the
	// "DeferUntil > now hides this mote" filter.
	// DueBefore / DueAfter are inclusive-of-now query bounds; nil means no
	// filter. Both may be set; the AND is enforced.
	Overdue         bool
	IncludeDeferred bool
	DueBefore       *time.Time
	DueAfter        *time.Time

	// Structured metadata filter (STORY-MQRY-001).
	// MetadataFields keeps motes whose RawFrontmatter[k] equals v (string-
	// compared, case-sensitive) for every (k, v) entry. An empty value v
	// matches motes where the key is present and the YAML value is the empty
	// string (or YAML null — both are "the key was set but empty").
	// HasMetadataKeys keeps motes whose RawFrontmatter contains every listed
	// key (presence-check, regardless of value).
	// Both AND across entries; both AND with each other and with all other
	// filters. Keys must be pre-validated by security.ValidateMetadataKey;
	// values by security.ValidateMetadataValue. List() does NOT re-validate.
	MetadataFields  map[string]string
	HasMetadataKeys []string
}

type AccessBatchEntry struct {
	MoteID     string `json:"mote_id"`
	AccessedAt string `json:"accessed_at"`
	AgentID    string `json:"agent_id,omitempty"`
	Primed     bool   `json:"primed,omitempty"`
	// Action distinguishes read kinds for downstream audit. "" / "read" are a
	// normal full read; "read_execution" is an inspect-only trace emitted by
	// `mote show --execution-only` (STORY-EREAD-001). Older entries written
	// before this field existed deserialize with Action == "".
	Action string `json:"action,omitempty"`
}

// CountsAsAccess reports whether this entry is a genuine read that should
// raise AccessCount and LastAccessed. Prime injections and inspect-only
// traces are recorded but never count; legacy entries (no Action) are reads.
func (e AccessBatchEntry) CountsAsAccess() bool {
	return !e.Primed && e.Action != "read_execution"
}

// PrimeSessionStats records which motes were primed vs. actually accessed in a session.
type PrimeSessionStats struct {
	SessionAt      string   `json:"session_at"`
	PrimedCount    int      `json:"primed_count"`
	HitCount       int      `json:"hit_count"`
	HitRate        float64  `json:"hit_rate"`
	PrimedIDs      []string `json:"primed_ids"`
	HitIDs         []string `json:"hit_ids"`
	LingeringNudge bool     `json:"lingering_nudge,omitempty"`
}

func NewMoteManager(root string) *MoteManager {
	return &MoteManager{
		root:  root,
		cache: NewReadCache(),
		audit: NewAuditLogger(root),
		clock: RealClock{},
	}
}

// NewMoteManagerWithClock is the test-only constructor that lets callers
// inject a deterministic clock. Production code uses NewMoteManager.
func NewMoteManagerWithClock(root string, clock Clock) *MoteManager {
	mm := NewMoteManager(root)
	mm.clock = clock
	return mm
}

// Now returns the current time from the manager's clock. Exposed so callers
// (CLI flag handlers, tests) can resolve relative time specs against the same
// clock the manager uses to apply them.
func (mm *MoteManager) Now() time.Time { return mm.clock.Now() }

// SetGlobalRoot overrides the global nodes directory. Used by tests to avoid
// writing to ~/.motes/nodes/.
func (mm *MoteManager) SetGlobalRoot(dir string) {
	mm.globalRoot = dir
}

// globalNodesDir returns the directory for global motes, creating it if needed.
func (mm *MoteManager) globalNodesDir() (string, error) {
	if mm.globalRoot != "" {
		dir := filepath.Join(mm.globalRoot, "nodes")
		if err := os.MkdirAll(dir, 0755); err != nil {
			return "", err
		}
		return dir, nil
	}
	return GlobalNodesDir()
}

// auditLog is a best-effort helper to log an audit entry.
func (mm *MoteManager) auditLog(op, moteID string, fieldsSet []string) {
	mm.audit.Log(AuditEntry{
		Operation: op,
		MoteID:    moteID,
		FieldsSet: fieldsSet,
	})
}

// auditLogWithFlag is auditLog plus a change_after_launch marker, set when an
// execution_* field is mutated on a mote that was already claimed by a
// subagent (STORY-EXEC-001 Scenario "A subagent CANNOT silently rewrite...").
func (mm *MoteManager) auditLogWithFlag(op, moteID string, fieldsSet []string, changeAfterLaunch bool) {
	_ = mm.audit.Log(AuditEntry{
		Operation:         op,
		MoteID:            moteID,
		FieldsSet:         fieldsSet,
		ChangeAfterLaunch: changeAfterLaunch,
	})
}

// Root returns the .memory root path.
func (mm *MoteManager) Root() string {
	return mm.root
}

// moteLockTimeout bounds how long LockMote waits for a per-mote lock before
// failing. Package-level so tests can shorten it. Only mote locks time out;
// batch, ops and index locks keep blocking (STORY-LOCK-001).
var moteLockTimeout = 10 * time.Second

// LockMote returns a FileLock for a specific mote. It polls TryLock until
// moteLockTimeout elapses, then fails with an error naming the mote. A TryLock
// error (e.g. the Windows stub) is surfaced immediately rather than retried.
//
// flock is per open file description: locking the same mote twice from one
// process (even from the same goroutine) deadlocks against itself until the
// timeout. Callers must never nest LockMote on the same ID.
func (mm *MoteManager) LockMote(moteID string) (*FileLock, error) {
	return mm.lockMoteWithin(moteID, moteLockTimeout)
}

// flushMoteLockTimeout is the shorter wait the access-batch flush gives a
// contended mote: the flush runs on every agent turn and a skipped mote is
// simply retried on the next flush, so it should not stall the turn for 10s.
const flushMoteLockTimeout = 2 * time.Second

func (mm *MoteManager) lockMoteWithin(moteID string, timeout time.Duration) (*FileLock, error) {
	path, err := mm.moteFilePath(moteID)
	if err != nil {
		return nil, err
	}
	lock := NewFileLock(path + ".lock")
	deadline := time.Now().Add(timeout)
	delay := time.Millisecond
	for {
		acquired, err := lock.TryLock()
		if err != nil {
			return nil, fmt.Errorf("lock mote %s: %w", moteID, err)
		}
		if acquired {
			return lock, nil
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("lock mote %s: timed out after %s", moteID, timeout)
		}
		time.Sleep(delay)
		if delay < 20*time.Millisecond {
			delay *= 2
		}
	}
}

// lockMotes acquires the mote locks for ids in ascending ID order (deduped, so
// a single ID yields a single lock). The returned func releases them all.
func (mm *MoteManager) lockMotes(ids ...string) (func(), error) {
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	var held []*FileLock
	release := func() {
		for i := len(held) - 1; i >= 0; i-- {
			_ = held[i].Unlock()
		}
	}
	for i, id := range sorted {
		if i > 0 && id == sorted[i-1] {
			continue
		}
		l, err := mm.LockMote(id)
		if err != nil {
			release()
			return nil, err
		}
		held = append(held, l)
	}
	return release, nil
}

// LockBatch returns a FileLock for the access batch file.
func (mm *MoteManager) LockBatch() (*FileLock, error) {
	lock := NewFileLock(filepath.Join(mm.root, ".batch.lock"))
	if err := lock.Lock(); err != nil {
		return nil, fmt.Errorf("lock batch: %w", err)
	}
	return lock, nil
}

// LockOps returns a FileLock for multi-file operations.
func (mm *MoteManager) LockOps() (*FileLock, error) {
	lock := NewFileLock(filepath.Join(mm.root, ".ops.lock"))
	if err := lock.Lock(); err != nil {
		return nil, fmt.Errorf("lock ops: %w", err)
	}
	return lock, nil
}

// TryLockDream attempts a non-blocking lock for dream cycles.
func (mm *MoteManager) TryLockDream() (*FileLock, bool, error) {
	lock := NewFileLock(filepath.Join(mm.root, ".dream.lock"))
	acquired, err := lock.TryLock()
	if err != nil {
		return nil, false, fmt.Errorf("try lock dream: %w", err)
	}
	if !acquired {
		return nil, false, nil
	}
	return lock, true, nil
}

func (mm *MoteManager) nodesDir() string {
	return filepath.Join(mm.root, "nodes")
}

// GlobalRoot returns the resolved global memory root directory and ensures it
// exists. Resolution order:
//
//  1. MOTE_GLOBAL_ROOT env var (highest priority — used by tests).
//  2. ~/.motes/ if it already contains motes-owned content.
//  3. ~/.claude/memory/ if it contains motes-owned content (legacy install) —
//     also triggers a one-time lazy migration to ~/.motes/. After successful
//     migration, the new path becomes authoritative.
//  4. ~/.motes/ (default for fresh installs).
func GlobalRoot() (string, error) {
	if override := os.Getenv("MOTE_GLOBAL_ROOT"); override != "" {
		if err := os.MkdirAll(override, 0755); err != nil {
			return "", fmt.Errorf("create global root: %w", err)
		}
		return override, nil
	}
	assertTestSafeHome()
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("get home dir: %w", err)
	}
	motesPath := filepath.Join(home, ".motes")
	legacyPath := filepath.Join(home, ".claude", "memory")

	if hasMotesContent(motesPath) {
		return motesPath, nil
	}
	if hasMotesContent(legacyPath) {
		if _, err := MigrateLegacyGlobal(legacyPath, motesPath); err != nil {
			// On migration failure, fall back to legacy path so we don't lose data.
			fmt.Fprintf(os.Stderr, "motes: legacy migration failed: %v; using %s\n", err, legacyPath)
			return legacyPath, nil
		}
		return motesPath, nil
	}
	if err := os.MkdirAll(motesPath, 0755); err != nil {
		return "", fmt.Errorf("create global root: %w", err)
	}
	return motesPath, nil
}

// hasMotesContent reports whether dir exists and contains motes-owned files
// (a populated nodes/ dir or an index.jsonl). Auto-memory files (MEMORY.md,
// top-level *.md, etc.) do NOT count as motes content.
func hasMotesContent(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "nodes")); err == nil && len(entries) > 0 {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, "index.jsonl")); err == nil {
		return true
	}
	return false
}

// GlobalNodesDir returns the global mote storage path (<GlobalRoot>/nodes/) and
// ensures the directory exists.
func GlobalNodesDir() (string, error) {
	root, err := GlobalRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "nodes")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("create global nodes dir: %w", err)
	}
	return dir, nil
}

func (mm *MoteManager) trashDir() string {
	return filepath.Join(mm.root, "trash")
}

func (mm *MoteManager) moteFilePath(moteID string) (string, error) {
	if err := security.ValidateMoteID(moteID); err != nil {
		return "", fmt.Errorf("invalid mote ID: %w", err)
	}
	if strings.HasPrefix(moteID, "global-") {
		gDir, err := mm.globalNodesDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(gDir, moteID+".md"), nil
	}
	return filepath.Join(mm.nodesDir(), moteID+".md"), nil
}

// MoteFilePath returns the file path for a mote by ID.
func (mm *MoteManager) MoteFilePath(moteID string) (string, error) {
	return mm.moteFilePath(moteID)
}

func scopeFromRoot(root string) string {
	return filepath.Base(filepath.Dir(root))
}

// Create makes a new mote file and returns the mote.
func (mm *MoteManager) Create(moteType, title string, opts CreateOpts) (*Mote, error) {
	// Validate inputs
	if err := security.ValidateEnum(moteType, ValidTypes, "type"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(title) == "" {
		return nil, fmt.Errorf("title cannot be empty")
	}
	for _, tag := range opts.Tags {
		if err := security.ValidateTag(tag); err != nil {
			return nil, fmt.Errorf("invalid tag: %w", err)
		}
	}
	if opts.Weight != 0 {
		if err := security.ValidateWeight(opts.Weight); err != nil {
			return nil, err
		}
	}
	if opts.Origin != "" {
		if err := security.ValidateEnum(opts.Origin, ValidOrigins, "origin"); err != nil {
			return nil, err
		}
	}
	if opts.Size != "" {
		if err := security.ValidateEnum(opts.Size, ValidSizes, "size"); err != nil {
			return nil, err
		}
	}
	if opts.Body != "" {
		if err := security.ValidateBodySize(opts.Body); err != nil {
			return nil, err
		}
	}

	scope := scopeFromRoot(mm.root)
	// Route knowledge types to global storage by default
	isGlobal := KnowledgeTypes[moteType] && !opts.Local
	if isGlobal {
		scope = "global"
	}
	id := GenerateID(scope, moteType)

	// Scan body for secrets after ID generation so audit entries have the real ID
	if opts.Body != "" {
		scanResult := security.ScanBodyContent(opts.Body)
		if scanResult.HasBlocks() {
			if !opts.Force {
				return nil, fmt.Errorf("body contains blocked content: %s",
					strings.Join(scanResult.BlockedPatterns, "; "))
			}
			mm.auditLog("security_override", id, scanResult.BlockedPatterns)
		}
		if scanResult.HasWarnings() {
			mm.auditLog("security_warning", id, scanResult.Warnings)
			if !opts.Quiet {
				for _, w := range scanResult.Warnings {
					fmt.Fprintf(os.Stderr, "warning: %s\n", w)
				}
			}
		}
	}

	weight := opts.Weight
	if weight == 0 {
		weight = 0.5
	}
	origin := opts.Origin
	if origin == "" {
		origin = "normal"
	}

	now := mm.clock.Now().UTC()
	agentID := ResolveAgentID()
	m := &Mote{
		ID:            id,
		Type:          moteType,
		Status:        "active",
		Title:         title,
		Tags:          opts.Tags,
		Weight:        weight,
		Origin:        origin,
		CreatedAt:     now,
		AccessCount:   0,
		Body:          opts.Body,
		StrataCorpus:  opts.StrataCorpus,
		CodeFilePaths: opts.CodeFilePaths,
		SourceIssue:   opts.SourceIssue,
		Parent:        opts.Parent,
		Acceptance:    opts.Acceptance,
		Size:          opts.Size,
		CreatedBy:     agentID,
		ModifiedBy:    agentID,
	}
	if isGlobal {
		m.OriginProject = scopeFromRoot(mm.root)
	}

	// Temporal scheduling (STORY-TIME-001). Defer must be in the future;
	// due may be in the past (back-dating a missed deadline is valid).
	var scheduleFields []string
	if opts.DueAt != nil {
		due := opts.DueAt.UTC()
		m.DueAt = &due
		scheduleFields = append(scheduleFields, "due_at")
	}
	if opts.DeferUntil != nil {
		if !opts.DeferUntil.After(now) {
			return nil, fmt.Errorf("defer must be in the future")
		}
		def := opts.DeferUntil.UTC()
		m.DeferUntil = &def
		scheduleFields = append(scheduleFields, "defer_until")
	}

	data, err := SerializeMote(m)
	if err != nil {
		return nil, fmt.Errorf("serialize: %w", err)
	}
	path, err := mm.moteFilePath(id)
	if err != nil {
		return nil, fmt.Errorf("get file path: %w", err)
	}
	if err := AtomicWrite(path, data, 0644); err != nil {
		return nil, fmt.Errorf("write mote: %w", err)
	}
	m.FilePath = path
	mm.auditLog("create", m.ID, scheduleFields)
	return m, nil
}

// Read loads a mote by ID, using the in-memory cache when the file is unchanged.
// If the mote is a tombstone (has ForwardedTo set), follows the redirect to the global mote.
func (mm *MoteManager) Read(moteID string) (*Mote, error) {
	path, err := mm.moteFilePath(moteID)
	if err != nil {
		return nil, fmt.Errorf("get file path: %w", err)
	}
	if m, ok := mm.cache.Get(moteID, path); ok {
		return m, nil
	}
	m, err := ParseMote(path)
	if err != nil {
		return nil, err
	}
	// Follow tombstone forwarding to global mote
	if m.ForwardedTo != "" {
		return mm.Read(m.ForwardedTo)
	}
	mm.cache.Put(moteID, path, m)
	return m, nil
}

// UpdateOpts specifies which fields to update on a mote.
// Pointer fields: nil means "leave unchanged".
// Slice fields: nil means "leave unchanged", non-nil (even empty) means "replace".
type UpdateOpts struct {
	Status        *string
	Title         *string
	Weight        *float64
	Tags          []string // nil = no change, non-nil = replace
	AddTags       []string // appended to the tags read under the mote lock
	Body          *string
	DeprecatedBy  *string
	Parent        *string
	Acceptance    []string // nil = no change, non-nil = replace
	AcceptanceMet []bool   // nil = no change, non-nil = replace
	// AddAcceptance appends criteria (each unmet) to the list read under the
	// mote lock, so concurrent additions are never lost.
	AddAcceptance []string
	Size          *string
	Action        *string
	LastAccessed  *time.Time
	AccessCount   *int
	ExternalRefs  []ExternalRef // nil = no change, non-nil = replace

	// Execution metadata (STORY-EXEC-001). Non-nil pointer = set/clear (empty string = clear).
	ExecutionAgentType       *string
	ExecutionSuggestedModel  *string
	ExecutionReasoningEffort *string
	ExecutionMode            *string
	ExecutionParallelGroup   *string

	// Temporal scheduling (STORY-TIME-001). DueAt / DeferUntil are pointer
	// fields, so nil normally means "no change". Use the explicit Clear*
	// booleans to distinguish "set to a value" from "remove the field".
	DueAt           *time.Time
	DeferUntil      *time.Time
	ClearDueAt      bool
	ClearDeferUntil bool

	Force bool // Bypass security scan blocks
	Quiet bool // Suppress security scan warnings on stderr
}

// StringPtr returns a pointer to the given string. Useful for building UpdateOpts
// from string literals.
func StringPtr(s string) *string { return &s }

// Float64Ptr returns a pointer to the given float64.
func Float64Ptr(f float64) *float64 { return &f }

// IntPtr returns a pointer to the given int.
func IntPtr(i int) *int { return &i }

// Update applies field changes to a mote and persists them.
// Acquires a per-mote lock to prevent lost updates from concurrent agents.
func (mm *MoteManager) Update(moteID string, opts UpdateOpts) error {
	lock, err := mm.LockMote(moteID)
	if err != nil {
		return err
	}
	defer lock.Unlock()

	return mm.updateUnlocked(moteID, opts)
}

// updateUnlocked applies field changes without acquiring the per-mote lock.
// The caller must already hold this mote's per-mote lock (LockMote). The ops
// lock does not protect a mote file: Update, Claim and the access-batch flush
// serialise on the per-mote lock alone.
func (mm *MoteManager) updateUnlocked(moteID string, opts UpdateOpts) error {
	m, err := mm.Read(moteID)
	if err != nil {
		return err
	}
	if opts.Status != nil {
		if err := security.ValidateEnum(*opts.Status, ValidStatuses, "status"); err != nil {
			return err
		}
		if *opts.Status != m.Status {
			now := mm.clock.Now().UTC()
			m.StatusChangedAt = &now
		}
		m.Status = *opts.Status
	}
	if opts.Title != nil {
		if strings.TrimSpace(*opts.Title) == "" {
			return fmt.Errorf("title cannot be empty")
		}
		m.Title = *opts.Title
	}
	if opts.Weight != nil {
		if err := security.ValidateWeight(*opts.Weight); err != nil {
			return err
		}
		m.Weight = *opts.Weight
	}
	if opts.Tags != nil {
		for _, tag := range opts.Tags {
			if err := security.ValidateTag(tag); err != nil {
				return fmt.Errorf("invalid tag: %w", err)
			}
		}
		m.Tags = opts.Tags
	}
	if len(opts.AddTags) > 0 {
		for _, tag := range opts.AddTags {
			if err := security.ValidateTag(tag); err != nil {
				return fmt.Errorf("invalid tag: %w", err)
			}
		}
		m.Tags = append(m.Tags, opts.AddTags...)
	}
	if opts.LastAccessed != nil {
		m.LastAccessed = opts.LastAccessed
	}
	if opts.AccessCount != nil {
		m.AccessCount = *opts.AccessCount
	}
	if opts.Body != nil {
		if err := security.ValidateBodySize(*opts.Body); err != nil {
			return err
		}
		scanResult := security.ScanBodyContent(*opts.Body)
		if scanResult.HasBlocks() {
			if !opts.Force {
				return fmt.Errorf("body contains blocked content: %s",
					strings.Join(scanResult.BlockedPatterns, "; "))
			}
			mm.auditLog("security_override", m.ID, scanResult.BlockedPatterns)
		}
		if scanResult.HasWarnings() {
			mm.auditLog("security_warning", m.ID, scanResult.Warnings)
			if !opts.Quiet {
				for _, w := range scanResult.Warnings {
					fmt.Fprintf(os.Stderr, "warning: %s\n", w)
				}
			}
		}
		m.Body = *opts.Body
	}
	if opts.DeprecatedBy != nil {
		m.DeprecatedBy = *opts.DeprecatedBy
	}
	if opts.Parent != nil {
		m.Parent = *opts.Parent
	}
	if opts.Acceptance != nil {
		m.Acceptance = opts.Acceptance
	}
	if opts.AcceptanceMet != nil {
		m.AcceptanceMet = opts.AcceptanceMet
	}
	if len(opts.AddAcceptance) > 0 {
		for range opts.AddAcceptance {
			m.AcceptanceMet = append(m.AcceptanceMet, false)
		}
		m.Acceptance = append(m.Acceptance, opts.AddAcceptance...)
	}
	if opts.Size != nil {
		if *opts.Size != "" {
			if err := security.ValidateEnum(*opts.Size, ValidSizes, "size"); err != nil {
				return err
			}
		}
		m.Size = *opts.Size
	}
	if opts.Action != nil {
		m.Action = *opts.Action
	}

	// Execution metadata (STORY-EXEC-001).
	// Capture claim state BEFORE applying changes so the "change after launch"
	// audit flag reflects whether dispatch had already happened.
	wasClaimed := m.ClaimedBy != ""
	if opts.ExternalRefs != nil {
		m.ExternalRefs = opts.ExternalRefs
	}
	if opts.ExecutionAgentType != nil {
		if err := security.ValidateExecutionField("execution_agent_type", *opts.ExecutionAgentType); err != nil {
			return err
		}
		m.ExecutionAgentType = *opts.ExecutionAgentType
	}
	if opts.ExecutionSuggestedModel != nil {
		if err := security.ValidateExecutionField("execution_suggested_model", *opts.ExecutionSuggestedModel); err != nil {
			return err
		}
		m.ExecutionSuggestedModel = *opts.ExecutionSuggestedModel
	}
	if opts.ExecutionReasoningEffort != nil {
		if err := security.ValidateExecutionField("execution_reasoning_effort", *opts.ExecutionReasoningEffort); err != nil {
			return err
		}
		m.ExecutionReasoningEffort = *opts.ExecutionReasoningEffort
	}
	if opts.ExecutionMode != nil {
		if err := security.ValidateExecutionField("execution_mode", *opts.ExecutionMode); err != nil {
			return err
		}
		m.ExecutionMode = *opts.ExecutionMode
	}
	if opts.ExecutionParallelGroup != nil {
		if err := security.ValidateExecutionField("execution_parallel_group", *opts.ExecutionParallelGroup); err != nil {
			return err
		}
		m.ExecutionParallelGroup = *opts.ExecutionParallelGroup
	}

	// Temporal scheduling (STORY-TIME-001). Set or clear, never both.
	if opts.DueAt != nil && opts.ClearDueAt {
		return fmt.Errorf("cannot both set and clear due_at")
	}
	if opts.DeferUntil != nil && opts.ClearDeferUntil {
		return fmt.Errorf("cannot both set and clear defer_until")
	}
	if opts.DueAt != nil {
		due := opts.DueAt.UTC()
		m.DueAt = &due
	}
	if opts.ClearDueAt {
		m.DueAt = nil
	}
	if opts.DeferUntil != nil {
		if !opts.DeferUntil.After(mm.clock.Now()) {
			return fmt.Errorf("defer must be in the future")
		}
		def := opts.DeferUntil.UTC()
		m.DeferUntil = &def
	}
	if opts.ClearDeferUntil {
		m.DeferUntil = nil
	}

	m.ModifiedBy = ResolveAgentID()

	// Build changedFields from non-nil opts
	var changedFields []string
	if opts.Status != nil {
		changedFields = append(changedFields, "status")
	}
	if opts.Title != nil {
		changedFields = append(changedFields, "title")
	}
	if opts.Weight != nil {
		changedFields = append(changedFields, "weight")
	}
	if opts.Tags != nil || len(opts.AddTags) > 0 {
		changedFields = append(changedFields, "tags")
	}
	if opts.Body != nil {
		changedFields = append(changedFields, "body")
	}
	if opts.DeprecatedBy != nil {
		changedFields = append(changedFields, "deprecated_by")
	}
	if opts.Parent != nil {
		changedFields = append(changedFields, "parent")
	}
	if opts.Acceptance != nil || len(opts.AddAcceptance) > 0 {
		changedFields = append(changedFields, "acceptance")
	}
	if opts.AcceptanceMet != nil || len(opts.AddAcceptance) > 0 {
		changedFields = append(changedFields, "acceptance_met")
	}
	if opts.Size != nil {
		changedFields = append(changedFields, "size")
	}
	if opts.Action != nil {
		changedFields = append(changedFields, "action")
	}
	if opts.ExternalRefs != nil {
		changedFields = append(changedFields, "external_refs")
	}
	executionTouched := false
	if opts.ExecutionAgentType != nil {
		changedFields = append(changedFields, "execution_agent_type")
		executionTouched = true
	}
	if opts.ExecutionSuggestedModel != nil {
		changedFields = append(changedFields, "execution_suggested_model")
		executionTouched = true
	}
	if opts.ExecutionReasoningEffort != nil {
		changedFields = append(changedFields, "execution_reasoning_effort")
		executionTouched = true
	}
	if opts.ExecutionMode != nil {
		changedFields = append(changedFields, "execution_mode")
		executionTouched = true
	}
	if opts.ExecutionParallelGroup != nil {
		changedFields = append(changedFields, "execution_parallel_group")
		executionTouched = true
	}
	if opts.DueAt != nil || opts.ClearDueAt {
		changedFields = append(changedFields, "due_at")
	}
	if opts.DeferUntil != nil || opts.ClearDeferUntil {
		changedFields = append(changedFields, "defer_until")
	}

	data, err := SerializeMote(m)
	if err != nil {
		return err
	}
	path, err := mm.moteFilePath(moteID)
	if err != nil {
		return fmt.Errorf("get file path: %w", err)
	}
	if err := AtomicWrite(path, data, 0644); err != nil {
		return err
	}

	changeAfterLaunch := executionTouched && wasClaimed
	if changeAfterLaunch {
		fmt.Fprintln(os.Stderr, "warning: changing execution metadata after dispatch has no effect on the running subagent")
	}
	mm.auditLogWithFlag("update", moteID, changedFields, changeAfterLaunch)
	return nil
}

// List returns motes matching the given filters.
func (mm *MoteManager) List(filters ListFilters) ([]*Mote, error) {
	motes, err := mm.ReadAllWithGlobal()
	if err != nil {
		return nil, err
	}

	now := mm.clock.Now()
	staleThreshold := 90 * 24 * time.Hour

	var result []*Mote
	for _, m := range motes {
		if filters.Type != "" && m.Type != filters.Type {
			continue
		}
		if filters.Status != "" && m.Status != filters.Status {
			continue
		}
		if filters.Tag != "" && !hasTag(m, filters.Tag) {
			continue
		}
		if filters.Parent != "" && m.Parent != filters.Parent {
			continue
		}
		if filters.Stale {
			isStale := m.LastAccessed == nil || now.Sub(*m.LastAccessed) >= staleThreshold
			if !isStale {
				continue
			}
		}
		if !MotePassesMetadata(m, filters.MetadataFields, filters.HasMetadataKeys) {
			continue
		}
		result = append(result, m)
	}

	if filters.Ready {
		// Build mote map for BFS lookups
		moteMap := make(map[string]*Mote, len(motes))
		for _, m := range motes {
			moteMap[m.ID] = m
		}

		var ready []*Mote
		for _, m := range result {
			if m.Type != "task" || m.Status != "active" {
				continue
			}
			// STORY-TIME-001: deferred motes are hidden from --ready unless
			// the caller passes --include-deferred. Defer values strictly in
			// the past have no effect (the field is not auto-cleared; we
			// just stop filtering on it).
			if !filters.IncludeDeferred && m.DeferUntil != nil && m.DeferUntil.After(now) {
				continue
			}
			if len(m.DependsOn) == 0 {
				ready = append(ready, m)
				continue
			}
			if transitiveReady(m, moteMap) {
				ready = append(ready, m)
			}
		}
		result = ready
	}

	// STORY-TIME-001: temporal query filters. Applied after the ready filter
	// so they compose. None of these mutate the underlying mote files.
	if filters.Overdue {
		var overdue []*Mote
		for _, m := range result {
			if m.DueAt == nil {
				continue
			}
			if !m.DueAt.Before(now) {
				continue
			}
			if !IsLive(m.Status) {
				continue
			}
			overdue = append(overdue, m)
		}
		sort.Slice(overdue, func(i, j int) bool {
			return overdue[i].DueAt.Before(*overdue[j].DueAt)
		})
		result = overdue
	}

	if filters.DueBefore != nil {
		bound := *filters.DueBefore
		var kept []*Mote
		for _, m := range result {
			if m.DueAt == nil {
				continue
			}
			if m.DueAt.Before(bound) {
				kept = append(kept, m)
			}
		}
		result = kept
	}

	if filters.DueAfter != nil {
		bound := *filters.DueAfter
		var kept []*Mote
		for _, m := range result {
			if m.DueAt == nil {
				continue
			}
			if m.DueAt.After(bound) {
				kept = append(kept, m)
			}
		}
		result = kept
	}

	return result, nil
}

// Children returns all motes whose Parent field matches parentID.
func (mm *MoteManager) Children(parentID string) ([]*Mote, error) {
	motes, err := mm.ReadAllParallel()
	if err != nil {
		return nil, err
	}
	var children []*Mote
	for _, m := range motes {
		if m.Parent == parentID {
			children = append(children, m)
		}
	}
	return children, nil
}

// transitiveReady returns true if no transitive dependency is still live.
// A "live" dep (active or in_progress) means the work isn't finished yet,
// so the dependent task cannot be picked up.
func transitiveReady(m *Mote, moteMap map[string]*Mote) bool {
	visited := map[string]bool{m.ID: true}
	queue := make([]string, len(m.DependsOn))
	copy(queue, m.DependsOn)

	for len(queue) > 0 {
		depID := queue[0]
		queue = queue[1:]
		if visited[depID] {
			continue
		}
		visited[depID] = true

		dep, ok := moteMap[depID]
		if !ok {
			return false // can't verify, assume not ready
		}
		if IsLive(dep.Status) {
			return false
		}
		// Continue BFS through this dep's dependencies
		queue = append(queue, dep.DependsOn...)
	}
	return true
}

// countUnfinishedBlockers BFS-counts transitive dependencies that are still
// live (active or in_progress). Mirrors transitiveReady's traversal shape.
func countUnfinishedBlockers(m *Mote, moteMap map[string]*Mote) int {
	visited := map[string]bool{m.ID: true}
	queue := make([]string, len(m.DependsOn))
	copy(queue, m.DependsOn)

	count := 0
	for len(queue) > 0 {
		depID := queue[0]
		queue = queue[1:]
		if visited[depID] {
			continue
		}
		visited[depID] = true

		dep, ok := moteMap[depID]
		if !ok {
			count++
			continue
		}
		if IsLive(dep.Status) {
			count++
			continue
		}
		queue = append(queue, dep.DependsOn...)
	}
	return count
}

// Claim atomically transitions a ready task mote from status=active to
// status=in_progress and stamps claimedBy as the assignee. The transition
// is compare-and-swap under the existing per-mote file lock: between any
// two concurrent callers, exactly one returns Claimed=true and the rest
// receive ErrAlreadyClaimed.
//
// Returns ErrNotClaimable (wrapped) for non-task types or terminal statuses
// (completed, archived, deprecated). Returns ErrNotReady (wrapped) when
// blockers are unfinished. Returns ErrAlreadyClaimed (wrapped) when another
// agent already holds the mote — in that case ClaimResult is non-nil with
// current claim metadata for the caller's JSON output.
func (mm *MoteManager) Claim(moteID, claimedBy string) (*ClaimResult, error) {
	lock, err := mm.LockMote(moteID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Unlock() }()

	m, err := mm.Read(moteID)
	if err != nil {
		return nil, err
	}

	if m.Type != "task" {
		return nil, fmt.Errorf("%w: only task motes can be claimed (got type=%s)",
			ErrNotClaimable, m.Type)
	}

	switch m.Status {
	case "active":
		// fall through to claim
	case "in_progress":
		return &ClaimResult{
				Claimed:          false,
				CurrentClaimedBy: m.ClaimedBy,
				CurrentStatus:    m.Status,
			},
			fmt.Errorf("%w by %s", ErrAlreadyClaimed, m.ClaimedBy)
	default:
		return nil, fmt.Errorf("%w: status=%s", ErrNotClaimable, m.Status)
	}

	if len(m.DependsOn) > 0 {
		all, err := mm.ReadAllWithGlobal()
		if err != nil {
			return nil, err
		}
		moteMap := make(map[string]*Mote, len(all))
		for _, x := range all {
			moteMap[x.ID] = x
		}
		if !transitiveReady(m, moteMap) {
			n := countUnfinishedBlockers(m, moteMap)
			return nil, fmt.Errorf("%w: %d unfinished blocker(s)", ErrNotReady, n)
		}
	}

	now := mm.clock.Now().UTC()
	m.Status = "in_progress"
	m.ClaimedBy = claimedBy
	m.StatusChangedAt = &now
	m.ModifiedBy = ResolveAgentID()

	data, err := SerializeMote(m)
	if err != nil {
		return nil, err
	}
	path, err := mm.moteFilePath(moteID)
	if err != nil {
		return nil, fmt.Errorf("get file path: %w", err)
	}
	if err := AtomicWrite(path, data, 0644); err != nil {
		return nil, err
	}

	mm.auditLog("claim", moteID, []string{"status", "claimed_by"})
	return &ClaimResult{Claimed: true, ClaimedBy: claimedBy}, nil
}

func hasTag(m *Mote, tag string) bool {
	for _, t := range m.Tags {
		if t == tag {
			return true
		}
	}
	return false
}

// MotePassesMetadata reports whether m's frontmatter satisfies every
// (key, value) entry in fields AND has every key listed in hasKeys.
// Empty filters return true. Used by `mote ls`, `mote ls --ready`, and
// `mote search` to AND a structured-metadata predicate onto the existing
// filter pipeline (STORY-MQRY-001).
//
// Lookup is against m.RawFrontmatter (populated by ParseMote). A nil map is
// equivalent to an empty frontmatter — only an empty filter matches. Value
// comparison is case-sensitive; non-string scalars are stringified via
// fmt.Sprintf("%v", v). YAML null and the empty string both compare equal
// to "" so `key=` matches both the explicit empty string and a bare `key:`.
func MotePassesMetadata(m *Mote, fields map[string]string, hasKeys []string) bool {
	if len(fields) == 0 && len(hasKeys) == 0 {
		return true
	}
	raw := m.RawFrontmatter
	for k, want := range fields {
		v, ok := raw[k]
		if !ok {
			return false
		}
		if metadataValueString(v) != want {
			return false
		}
	}
	for _, k := range hasKeys {
		if _, ok := raw[k]; !ok {
			return false
		}
	}
	return true
}

// metadataValueString converts a YAML-decoded scalar into the comparable
// string form used by --metadata-field. nil → "" so YAML null and `key: ""`
// are indistinguishable to the filter (both are "the key was set but empty").
func metadataValueString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// Deprecate sets a mote's status to deprecated and records who deprecated it.
func (mm *MoteManager) Deprecate(moteID, supersededBy string) error {
	return mm.Update(moteID, UpdateOpts{
		Status:       StringPtr("deprecated"),
		DeprecatedBy: &supersededBy,
	})
}

// ReadAll reads all motes sequentially. Malformed files are skipped.
func (mm *MoteManager) ReadAll() ([]*Mote, error) {
	entries, err := os.ReadDir(mm.nodesDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var motes []*Mote
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		m, err := ParseMote(filepath.Join(mm.nodesDir(), entry.Name()))
		if err != nil {
			continue
		}
		motes = append(motes, m)
	}
	return motes, nil
}

// ReadAllParallel reads all motes using goroutines. Malformed files produce
// a stderr warning and are skipped.
func (mm *MoteManager) ReadAllParallel() ([]*Mote, error) {
	entries, err := os.ReadDir(mm.nodesDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	type result struct {
		mote *Mote
		err  error
		name string
	}

	var mdEntries []os.DirEntry
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			mdEntries = append(mdEntries, entry)
		}
	}

	results := make([]result, len(mdEntries))
	var wg sync.WaitGroup

	for i, entry := range mdEntries {
		wg.Add(1)
		go func(idx int, name string) {
			defer wg.Done()
			path := filepath.Join(mm.nodesDir(), name)
			moteID := strings.TrimSuffix(name, ".md")
			if m, ok := mm.cache.Get(moteID, path); ok {
				results[idx] = result{mote: m, name: name}
				return
			}
			m, parseErr := ParseMote(path)
			if parseErr == nil {
				mm.cache.Put(moteID, path, m)
			}
			results[idx] = result{mote: m, err: parseErr, name: name}
		}(i, entry.Name())
	}
	wg.Wait()

	var motes []*Mote
	for _, r := range results {
		if r.err != nil {
			fmt.Fprintf(os.Stderr, "warning: skipping %s: %v\n", r.name, r.err)
			continue
		}
		motes = append(motes, r.mote)
	}
	return motes, nil
}

// ReadGlobalMotes reads all motes from the global nodes directory.
func (mm *MoteManager) ReadGlobalMotes() []*Mote {
	gDir, err := mm.globalNodesDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(gDir)
	if err != nil {
		return nil
	}
	var motes []*Mote
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		m, err := ParseMote(filepath.Join(gDir, entry.Name()))
		if err != nil {
			continue
		}
		// Global intake filter: session-bound and retired motes never surface
		// from the global layer regardless of scoring. They can still exist in
		// project-local stores; they just don't pollute cross-project signal.
		if m.Type == "context" || m.Status == "deprecated" || m.Status == "archived" {
			continue
		}
		motes = append(motes, m)
	}
	return motes
}

// GlobalMoteFileExists reports whether a global mote file exists for id,
// including deprecated, archived and context motes that ReadGlobalMotes
// filters out. Non-global IDs report false.
func (mm *MoteManager) GlobalMoteFileExists(id string) bool {
	if !strings.HasPrefix(id, "global-") {
		return false
	}
	path, err := mm.moteFilePath(id)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// ReadAllWithGlobal reads project-local motes and merges with global motes,
// deduplicating by ID (local takes precedence).
func (mm *MoteManager) ReadAllWithGlobal() ([]*Mote, error) {
	local, err := mm.ReadAllParallel()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(local))
	for _, m := range local {
		seen[m.ID] = true
	}
	global := mm.ReadGlobalMotes()
	for _, m := range global {
		if !seen[m.ID] {
			local = append(local, m)
			seen[m.ID] = true
		}
	}
	return local, nil
}

// AppendAccessBatch appends a normal read record to .access_batch.jsonl.
// Uses flock to serialize across processes.
func (mm *MoteManager) AppendAccessBatch(moteID string) error {
	return mm.appendAccessBatchEntry(moteID, "read", false)
}

// AppendAccessBatchPrimed appends a primed access record to .access_batch.jsonl.
// Used by mote prime to mark motes that were surfaced (not explicitly accessed).
func (mm *MoteManager) AppendAccessBatchPrimed(moteID string) error {
	return mm.appendAccessBatchEntry(moteID, "read", true)
}

// AppendAccessBatchExecution appends an inspect-only "read_execution" event.
// Emitted by `mote show <id> --execution-only` so an auditor can later
// reconstruct that an orchestrator inspected dispatch metadata before
// launching a subagent (STORY-EREAD-001). The event is append-only and is
// NOT de-duplicated: each call is a discrete inspect.
func (mm *MoteManager) AppendAccessBatchExecution(moteID string) error {
	return mm.appendAccessBatchEntry(moteID, "read_execution", false)
}

func (mm *MoteManager) appendAccessBatchEntry(moteID, action string, primed bool) error {
	batchLock, err := mm.LockBatch()
	if err != nil {
		return err
	}
	defer func() { _ = batchLock.Unlock() }()

	mm.accessBatchMux.Lock()
	defer mm.accessBatchMux.Unlock()

	entry := AccessBatchEntry{
		MoteID:     moteID,
		AccessedAt: mm.clock.Now().UTC().Format(time.RFC3339),
		AgentID:    ResolveAgentID(),
		Primed:     primed,
		Action:     action,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal access entry: %w", err)
	}
	line = append(line, '\n')

	batchPath := filepath.Join(mm.root, ".access_batch.jsonl")
	f, err := os.OpenFile(batchPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}

// WritePrimeSessionStats appends a session's prime hit-rate record to prime_stats.jsonl.
func (mm *MoteManager) WritePrimeSessionStats(stats PrimeSessionStats) error {
	path := filepath.Join(mm.root, "prime_stats.jsonl")
	line, err := json.Marshal(stats)
	if err != nil {
		return fmt.Errorf("marshal prime stats: %w", err)
	}
	line = append(line, '\n')
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}

// ReadPrimeSessionStats reads prime session stats from prime_stats.jsonl.
// If n > 0, returns only the last n records. Returns nil, nil if the file doesn't exist.
func (mm *MoteManager) ReadPrimeSessionStats(n int) ([]PrimeSessionStats, error) {
	path := filepath.Join(mm.root, "prime_stats.jsonl")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []PrimeSessionStats
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var s PrimeSessionStats
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			continue
		}
		all = append(all, s)
	}
	if n > 0 && len(all) > n {
		all = all[len(all)-n:]
	}
	return all, nil
}

// FlushAccessBatch reads the access batch, updates mote files, and removes the batch.
// Uses flock + atomic rename to prevent TOCTOU races with concurrent appends.
func (mm *MoteManager) FlushAccessBatch() error {
	_, _, err := mm.flushBatchLocked()
	return err
}

// FlushAccessBatchStats flushes the batch and returns stats (access count, mote count).
// Uses flock + atomic rename to prevent TOCTOU races.
func (mm *MoteManager) FlushAccessBatchStats() (accessCount, moteCount int, err error) {
	return mm.flushBatchLocked()
}

// ErrFlushPending marks a flush that could not apply some records (a mote was
// locked or unwritable). The records are safe in .access_batch.jsonl.processing
// and the next flush retries them, so callers such as the per-turn hook may
// treat it as non-fatal.
var ErrFlushPending = errors.New("access records kept for retry")

// flushBatchLocked takes LockBatch and runs flushHeld.
func (mm *MoteManager) flushBatchLocked() (int, int, error) {
	batchLock, err := mm.LockBatch()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = batchLock.Unlock() }()
	return mm.flushHeld()
}

// flushHeld applies any leftover .processing file from an interrupted or
// partially failed flush, then (if that fully succeeded) records the fresh
// batch in the session ledger, renames it to .processing and applies it. The
// caller must hold LockBatch. Doing every step under the lock means two
// concurrent flushers can never both read the same .processing file, so each
// record is applied exactly once.
//
// Lock order: batch is held while processAndApplyBatch takes one mote lock at
// a time, so the hierarchy is ops > batch > mote > audit (docs/internals.md).
// Counts cover the fresh batch only. A mote whose write failed stays in
// .processing and is retried on the next flush; the error is returned.
func (mm *MoteManager) flushHeld() (int, int, error) {
	batchPath := filepath.Join(mm.root, ".access_batch.jsonl")
	processingPath := batchPath + ".processing"

	// Leftover from a previous crash or partial failure: apply once, under the
	// lock. If it still cannot be fully applied, leave the fresh batch alone
	// (renaming over .processing would drop the unapplied records).
	if _, _, err := mm.processAndApplyBatch(processingPath); err != nil {
		return 0, 0, err
	}

	data, err := os.ReadFile(batchPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	// The ledger gets the raw entries first: a crash before the rename leaves
	// them in both places (a duplicate in the ledger is harmless, it is only
	// ever read as a set), never in neither.
	if err := mm.appendSessionLedgerLocked(data); err != nil {
		return 0, 0, err
	}
	if err := os.Rename(batchPath, processingPath); err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	return mm.processAndApplyBatch(processingPath)
}

// processAndApplyBatch reads a batch file, groups entries by moteID and applies
// each mote's access metadata under that mote's lock (read-modify-write, so it
// cannot lose a concurrent Update/Claim/Link). Only entries that count as
// accesses (see AccessBatchEntry.CountsAsAccess) touch motes; primed and
// inspect-only entries are dropped. Returns (appliedAccessCount,
// uniqueMoteCount, err).
//
// The file is removed only when every mote was applied. If a lock or write
// fails, the file is rewritten to hold just the entries of the failed motes
// (already-applied motes must not be applied twice) and an error is returned so
// the next flush retries them. A mote that no longer exists or cannot be parsed
// is skipped with a warning, since retrying would never succeed.
func (mm *MoteManager) processAndApplyBatch(path string) (int, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, nil
	}

	type counts struct {
		lastAccessed time.Time
		count        int
		lines        []string
	}
	grouped := map[string]*counts{}
	var order []string

	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var entry AccessBatchEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if !entry.CountsAsAccess() {
			continue
		}
		t, err := time.Parse(time.RFC3339, entry.AccessedAt)
		if err != nil {
			continue
		}
		g, ok := grouped[entry.MoteID]
		if !ok {
			g = &counts{lastAccessed: t}
			grouped[entry.MoteID] = g
			order = append(order, entry.MoteID)
		}
		g.count++
		g.lines = append(g.lines, line)
		if t.After(g.lastAccessed) {
			g.lastAccessed = t
		}
	}
	sort.Strings(order)

	accessCount, moteCount := 0, 0
	var failedLines []string
	var failures []string
	for _, moteID := range order {
		g := grouped[moteID]
		applied, err := mm.applyAccessLocked(moteID, g.lastAccessed, g.count)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", moteID, err))
			failedLines = append(failedLines, g.lines...)
			continue
		}
		if applied {
			accessCount += g.count
			moteCount++
		}
	}

	if len(failures) == 0 {
		_ = os.Remove(path)
		return accessCount, moteCount, nil
	}
	remaining := []byte(strings.Join(failedLines, "\n") + "\n")
	if err := AtomicWrite(path, remaining, 0644); err != nil {
		return accessCount, moteCount, fmt.Errorf("flush access batch: %s; also could not rewrite %s: %w",
			strings.Join(failures, "; "), filepath.Base(path), err)
	}
	return accessCount, moteCount, fmt.Errorf("flush access batch: %d mote(s) not updated, will retry: %s: %w",
		len(failures), strings.Join(failures, "; "), ErrFlushPending)
}

// applyAccessLocked applies one mote's grouped access to its file under the
// per-mote lock. It reads the file fresh (not through the read cache, whose
// entries are shared pointers) so the update is a true read-modify-write.
// Returns applied=false with a nil error when the mote is skipped for good
// (missing, unparsable or a tombstone).
func (mm *MoteManager) applyAccessLocked(moteID string, last time.Time, n int) (bool, error) {
	filePath, err := mm.moteFilePath(moteID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: flush batch: %s: %v\n", moteID, err)
		return false, nil
	}
	timeout := flushMoteLockTimeout
	if moteLockTimeout < timeout {
		timeout = moteLockTimeout
	}
	lock, err := mm.lockMoteWithin(moteID, timeout)
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Unlock() }()

	m, err := ParseMote(filePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: flush batch: cannot read %s: %v\n", moteID, err)
		return false, nil
	}
	if m.ForwardedTo != "" {
		return false, nil
	}
	if err := mm.SaveSnapshot(moteID, SnapshotMote(m)); err != nil {
		fmt.Fprintf(os.Stderr, "warning: save snapshot %s: %v\n", moteID, err)
	}
	m.LastAccessed = &last
	m.AccessCount += n
	out, err := SerializeMote(m)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: flush batch: serialize %s: %v\n", moteID, err)
		return false, nil
	}
	if err := atomicWriteRelaxed(filePath, out, 0644); err != nil {
		return false, err
	}
	return true, nil
}

// Link creates a link from sourceID to targetID with the given type.
// Bidirectionality is handled automatically per ValidLinkTypes rules.
func (mm *MoteManager) Link(sourceID, linkType, targetID string, im *IndexManager) error {
	behavior, ok := ValidLinkTypes[linkType]
	if !ok {
		return fmt.Errorf("unknown link type: %q", linkType)
	}
	if sourceID == targetID {
		return fmt.Errorf("cannot link a mote to itself")
	}

	source, err := mm.Read(sourceID)
	if err != nil {
		return fmt.Errorf("read source %s: %w", sourceID, err)
	}
	target, err := mm.Read(targetID)
	if err != nil {
		return fmt.Errorf("read target %s: %w", targetID, err)
	}

	// Add link to source's frontmatter (idempotent)
	if !sliceContains(GetLinkSlice(source, linkType), targetID) {
		SetLinkSlice(source, linkType, append(GetLinkSlice(source, linkType), targetID))
	}

	// Handle bidirectionality on target's frontmatter
	targetModified := false
	if behavior.Symmetric {
		if !sliceContains(GetLinkSlice(target, linkType), sourceID) {
			SetLinkSlice(target, linkType, append(GetLinkSlice(target, linkType), sourceID))
			targetModified = true
		}
	} else if behavior.InverseType != "" {
		if !sliceContains(GetLinkSlice(target, behavior.InverseType), sourceID) {
			SetLinkSlice(target, behavior.InverseType, append(GetLinkSlice(target, behavior.InverseType), sourceID))
			targetModified = true
		}
	}

	if behavior.AutoDeprecate {
		target.Status = "deprecated"
		target.DeprecatedBy = sourceID
		targetModified = true
	}

	// Persist source
	sourceData, err := SerializeMote(source)
	if err != nil {
		return fmt.Errorf("serialize source: %w", err)
	}
	sourcePath, err := mm.moteFilePath(sourceID)
	if err != nil {
		return fmt.Errorf("get source file path: %w", err)
	}
	if err := AtomicWrite(sourcePath, sourceData, 0644); err != nil {
		return fmt.Errorf("write source: %w", err)
	}

	// Persist target if modified
	if targetModified {
		targetData, err := SerializeMote(target)
		if err != nil {
			return fmt.Errorf("serialize target: %w", err)
		}
		targetPath, err := mm.moteFilePath(targetID)
		if err != nil {
			return fmt.Errorf("get target file path: %w", err)
		}
		if err := AtomicWrite(targetPath, targetData, 0644); err != nil {
			return fmt.Errorf("write target: %w", err)
		}
	}

	// Update index: forward edge
	if err := im.AddEdge(Edge{Source: sourceID, Target: targetID, EdgeType: linkType}); err != nil {
		return fmt.Errorf("add index edge: %w", err)
	}

	// Reverse edges in index
	if behavior.Symmetric {
		_ = im.AddEdge(Edge{Source: targetID, Target: sourceID, EdgeType: linkType})
	} else if behavior.InverseType != "" {
		_ = im.AddEdge(Edge{Source: targetID, Target: sourceID, EdgeType: behavior.InverseType})
	}
	if behavior.IndexReverse != "" {
		_ = im.AddEdge(Edge{Source: targetID, Target: sourceID, EdgeType: behavior.IndexReverse})
	}

	mm.auditLog("link", sourceID+">"+targetID, []string{linkType})
	return nil
}

// LinkEffect describes a single side effect of a link operation.
type LinkEffect struct {
	Description string
	MoteID      string
	Field       string
	OldValue    string
	NewValue    string
}

// PreviewLink returns the side effects of linking sourceID to targetID without persisting.
func (mm *MoteManager) PreviewLink(sourceID, linkType, targetID string) ([]LinkEffect, error) {
	behavior, ok := ValidLinkTypes[linkType]
	if !ok {
		return nil, fmt.Errorf("unknown link type: %q", linkType)
	}
	if sourceID == targetID {
		return nil, fmt.Errorf("cannot link a mote to itself")
	}

	source, err := mm.Read(sourceID)
	if err != nil {
		return nil, fmt.Errorf("read source %s: %w", sourceID, err)
	}
	target, err := mm.Read(targetID)
	if err != nil {
		return nil, fmt.Errorf("read target %s: %w", targetID, err)
	}

	var effects []LinkEffect

	// Source link addition
	if sliceContains(GetLinkSlice(source, linkType), targetID) {
		effects = append(effects, LinkEffect{
			Description: "already linked (no-op)",
			MoteID:      sourceID,
			Field:       linkType,
			OldValue:    targetID,
			NewValue:    targetID,
		})
	} else {
		effects = append(effects, LinkEffect{
			Description: "add link",
			MoteID:      sourceID,
			Field:       linkType,
			NewValue:    targetID,
		})
	}

	// Symmetric
	if behavior.Symmetric {
		if !sliceContains(GetLinkSlice(target, linkType), sourceID) {
			effects = append(effects, LinkEffect{
				Description: "add symmetric link",
				MoteID:      targetID,
				Field:       linkType,
				NewValue:    sourceID,
			})
		}
	}

	// Inverse
	if behavior.InverseType != "" {
		if !sliceContains(GetLinkSlice(target, behavior.InverseType), sourceID) {
			effects = append(effects, LinkEffect{
				Description: "add inverse link",
				MoteID:      targetID,
				Field:       behavior.InverseType,
				NewValue:    sourceID,
			})
		}
	}

	// Auto-deprecate
	if behavior.AutoDeprecate {
		effects = append(effects, LinkEffect{
			Description: "auto-deprecate target",
			MoteID:      targetID,
			Field:       "status",
			OldValue:    target.Status,
			NewValue:    "deprecated",
		})
		effects = append(effects, LinkEffect{
			Description: "set deprecated_by",
			MoteID:      targetID,
			Field:       "deprecated_by",
			OldValue:    target.DeprecatedBy,
			NewValue:    sourceID,
		})
	}

	return effects, nil
}

// Unlink removes a link from sourceID to targetID.
// Reverses bidirectional writes per ValidLinkTypes rules.
func (mm *MoteManager) Unlink(sourceID, linkType, targetID string, im *IndexManager) error {
	behavior, ok := ValidLinkTypes[linkType]
	if !ok {
		return fmt.Errorf("unknown link type: %q", linkType)
	}

	source, err := mm.Read(sourceID)
	if err != nil {
		return fmt.Errorf("read source %s: %w", sourceID, err)
	}

	// Remove from source frontmatter
	SetLinkSlice(source, linkType, sliceRemove(GetLinkSlice(source, linkType), targetID))

	sourceData, err := SerializeMote(source)
	if err != nil {
		return fmt.Errorf("serialize source: %w", err)
	}
	sourcePath, err := mm.moteFilePath(sourceID)
	if err != nil {
		return fmt.Errorf("get source file path: %w", err)
	}
	if err := AtomicWrite(sourcePath, sourceData, 0644); err != nil {
		return fmt.Errorf("write source: %w", err)
	}

	// Remove reverse from target frontmatter
	if behavior.Symmetric || behavior.InverseType != "" {
		target, err := mm.Read(targetID)
		if err != nil {
			return fmt.Errorf("read target %s: %w", targetID, err)
		}

		reverseType := linkType
		if behavior.InverseType != "" {
			reverseType = behavior.InverseType
		}
		SetLinkSlice(target, reverseType, sliceRemove(GetLinkSlice(target, reverseType), sourceID))

		targetData, err := SerializeMote(target)
		if err != nil {
			return fmt.Errorf("serialize target: %w", err)
		}
		targetPath, err := mm.moteFilePath(targetID)
		if err != nil {
			return fmt.Errorf("get target file path: %w", err)
		}
		if err := AtomicWrite(targetPath, targetData, 0644); err != nil {
			return fmt.Errorf("write target: %w", err)
		}
	}

	// Remove index edges
	_ = im.RemoveEdge(sourceID, targetID, linkType)
	if behavior.Symmetric {
		_ = im.RemoveEdge(targetID, sourceID, linkType)
	} else if behavior.InverseType != "" {
		_ = im.RemoveEdge(targetID, sourceID, behavior.InverseType)
	}
	if behavior.IndexReverse != "" {
		_ = im.RemoveEdge(targetID, sourceID, behavior.IndexReverse)
	}

	mm.auditLog("unlink", sourceID+">"+targetID, []string{linkType})
	return nil
}

// DeleteLocked is Delete under the ops lock, which serialises its index writes
// against LinkLocked and index rebuilds. Callers that already hold ops must
// call Delete directly.
func (mm *MoteManager) DeleteLocked(moteID string, im *IndexManager) error {
	opsLock, err := mm.LockOps()
	if err != nil {
		return err
	}
	defer func() { _ = opsLock.Unlock() }()
	return mm.Delete(moteID, im)
}

// RebuildIndexLocked reads every mote and rebuilds the index from them under
// the ops lock, so a concurrent LinkLocked cannot land between the read and
// the rewrite and be dropped. It returns the motes it read. Callers that
// already hold ops (session-end, constellation synthesize) call im.Rebuild.
func (mm *MoteManager) RebuildIndexLocked(im *IndexManager) ([]*Mote, error) {
	opsLock, err := mm.LockOps()
	if err != nil {
		return nil, err
	}
	defer func() { _ = opsLock.Unlock() }()
	motes, err := mm.ReadAllParallel()
	if err != nil {
		return nil, fmt.Errorf("read motes: %w", err)
	}
	return motes, im.Rebuild(motes)
}

// Delete soft-deletes a mote by moving it to trash/ and cleaning up edges.
// The caller MUST hold the ops lock (use DeleteLocked otherwise): it writes
// the index. It takes the deleted mote's lock, then each referencing mote's
// lock in turn, and never holds two mote locks at once.
func (mm *MoteManager) Delete(moteID string, im *IndexManager) error {
	if err := mm.trashMote(moteID); err != nil {
		return err
	}

	// Remove all edges involving this mote from the index
	mm.removeAllEdges(moteID, im)

	// Remove references to this mote from other motes' link slices
	refErr := mm.removeReferencesFromOtherMotes(moteID)

	mm.auditLog("delete", moteID, nil)
	if refErr != nil {
		return fmt.Errorf("deleted %s but could not remove all references to it: %w", moteID, refErr)
	}
	return nil
}

// trashMote moves a mote's file to trash/ under its mote lock, so a
// concurrent Update cannot rewrite (resurrect) it mid-delete.
func (mm *MoteManager) trashMote(moteID string) error {
	lock, err := mm.LockMote(moteID)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Unlock() }()

	m, err := mm.Read(moteID)
	if err != nil {
		return fmt.Errorf("read mote %s: %w", moteID, err)
	}

	// Set deleted_at
	now := mm.clock.Now().UTC()
	m.DeletedAt = &now

	data, err := SerializeMote(m)
	if err != nil {
		return fmt.Errorf("serialize mote: %w", err)
	}

	// Ensure trash/ exists
	if err := os.MkdirAll(mm.trashDir(), 0755); err != nil {
		return fmt.Errorf("create trash dir: %w", err)
	}

	// Write to trash/
	trashPath := filepath.Join(mm.trashDir(), moteID+".md")
	if err := AtomicWrite(trashPath, data, 0644); err != nil {
		return fmt.Errorf("write to trash: %w", err)
	}

	// Remove from nodes/
	nodePath, err := mm.moteFilePath(moteID)
	if err != nil {
		return fmt.Errorf("get node path: %w", err)
	}
	if err := os.Remove(nodePath); err != nil {
		return fmt.Errorf("remove from nodes: %w", err)
	}
	return nil
}

// removeAllEdges removes all index edges where moteID is source or target.
func (mm *MoteManager) removeAllEdges(moteID string, im *IndexManager) {
	idx, err := im.Load()
	if err != nil || idx == nil {
		return
	}

	// Collect edges to remove (both directions)
	var toRemove []Edge
	for _, e := range idx.Edges {
		if e.Source == moteID || e.Target == moteID {
			toRemove = append(toRemove, e)
		}
	}
	for _, e := range toRemove {
		_ = im.RemoveEdge(e.Source, e.Target, e.EdgeType)
	}
}

var referenceLinkTypes = []string{"depends_on", "blocks", "relates_to", "builds_on", "contradicts", "supersedes", "caused_by", "informed_by", "discovered_from"}

// stripReferences removes moteID from every link slice of m and reports
// whether anything changed.
func stripReferences(m *Mote, moteID string) bool {
	modified := false
	for _, lt := range referenceLinkTypes {
		slice := GetLinkSlice(m, lt)
		if sliceContains(slice, moteID) {
			SetLinkSlice(m, lt, sliceRemove(slice, moteID))
			modified = true
		}
	}
	return modified
}

// removeReferencesFromOtherMotes removes moteID from all link slices of other
// motes. The scan runs unlocked; each mote that needs a change is re-read and
// rewritten under its own mote lock, so a concurrent Update is not lost.
// It returns the failures (one per mote still referencing moteID), joined.
func (mm *MoteManager) removeReferencesFromOtherMotes(moteID string) error {
	motes, err := mm.ReadAllParallel()
	if err != nil {
		return fmt.Errorf("scan motes: %w", err)
	}
	var errs []error
	for _, m := range motes {
		if stripReferences(m, moteID) {
			if err := mm.removeReferencesLocked(m.ID, moteID); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", m.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}

func (mm *MoteManager) removeReferencesLocked(id, moteID string) error {
	path, err := mm.moteFilePath(id)
	if err != nil {
		return err
	}
	lock, err := mm.LockMote(id)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Unlock() }()

	m, err := ParseMote(path)
	if err != nil {
		return err
	}
	if !stripReferences(m, moteID) {
		return nil
	}
	data, err := SerializeMote(m)
	if err != nil {
		return err
	}
	return AtomicWrite(path, data, 0644)
}

// Restore moves a mote from trash/ back to nodes/.
func (mm *MoteManager) Restore(moteID string) error {
	if err := security.ValidateMoteID(moteID); err != nil {
		return fmt.Errorf("invalid mote ID: %w", err)
	}

	trashPath := filepath.Join(mm.trashDir(), moteID+".md")
	m, err := ParseMote(trashPath)
	if err != nil {
		return fmt.Errorf("read from trash: %w", err)
	}

	// Clear deleted_at
	m.DeletedAt = nil

	data, err := SerializeMote(m)
	if err != nil {
		return fmt.Errorf("serialize mote: %w", err)
	}

	nodePath, err := mm.moteFilePath(moteID)
	if err != nil {
		return fmt.Errorf("get node path: %w", err)
	}
	if err := AtomicWrite(nodePath, data, 0644); err != nil {
		return fmt.Errorf("write to nodes: %w", err)
	}

	return os.Remove(trashPath)
}

// ListTrash returns all motes in the trash directory.
func (mm *MoteManager) ListTrash() ([]*Mote, error) {
	entries, err := os.ReadDir(mm.trashDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var motes []*Mote
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		m, err := ParseMote(filepath.Join(mm.trashDir(), entry.Name()))
		if err != nil {
			continue
		}
		motes = append(motes, m)
	}
	return motes, nil
}

// PurgeTrash permanently deletes trashed motes past the retention period.
// If all is true, deletes everything regardless of age.
// Returns the list of purged mote IDs.
func (mm *MoteManager) PurgeTrash(retentionDays int, all bool) ([]string, error) {
	motes, err := mm.ListTrash()
	if err != nil {
		return nil, err
	}

	now := mm.clock.Now().UTC()
	var purged []string

	for _, m := range motes {
		if !all {
			if m.DeletedAt == nil {
				continue
			}
			expiry := m.DeletedAt.Add(time.Duration(retentionDays) * 24 * time.Hour)
			if now.Before(expiry) {
				continue
			}
		}
		trashPath := filepath.Join(mm.trashDir(), m.ID+".md")
		if err := os.Remove(trashPath); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not purge %s: %v\n", m.ID, err)
			continue
		}
		purged = append(purged, m.ID)
	}

	return purged, nil
}

// LinkLocked links sourceID to targetID under the full lock hierarchy
// (see docs/internals.md "Lock hierarchy"): the ops lock first (blocking, so a
// link queued behind a long session-end or synthesize holds no mote locks and
// cannot make Update/Claim time out), then the per-mote locks for source and
// target in ascending ID order (one lock if they are equal). This serialises
// against Update/Claim, which take the same mote locks, so a concurrent link
// and update of one mote never lose each other's write. Link itself must not
// call LockMote: the locks are already held.
//
// Callers that already hold the ops lock must use LinkWithMoteLocks instead:
// this method takes ops again and would deadlock against itself.
func (mm *MoteManager) LinkLocked(sourceID, linkType, targetID string, im *IndexManager) error {
	opsLock, err := mm.LockOps()
	if err != nil {
		return err
	}
	defer func() { _ = opsLock.Unlock() }()

	return mm.LinkWithMoteLocks(sourceID, linkType, targetID, im)
}

// UnlinkLocked is LinkLocked's counterpart for removing a link; same lock order.
func (mm *MoteManager) UnlinkLocked(sourceID, linkType, targetID string, im *IndexManager) error {
	opsLock, err := mm.LockOps()
	if err != nil {
		return err
	}
	defer func() { _ = opsLock.Unlock() }()

	return mm.UnlinkWithMoteLocks(sourceID, linkType, targetID, im)
}

// LinkWithMoteLocks is Link under the per-mote locks of source and target
// (ascending ID order). The caller MUST already hold the ops lock (LockOps),
// as `mote session-end` and `mote constellation synthesize` do; it must not
// hold either mote's lock. It does not take ops itself, so it is safe to call
// from inside a long ops-held run.
func (mm *MoteManager) LinkWithMoteLocks(sourceID, linkType, targetID string, im *IndexManager) error {
	release, err := mm.lockMotes(sourceID, targetID)
	if err != nil {
		return err
	}
	defer release()
	return mm.Link(sourceID, linkType, targetID, im)
}

// UnlinkWithMoteLocks is the Unlink counterpart of LinkWithMoteLocks; the
// caller MUST already hold the ops lock.
func (mm *MoteManager) UnlinkWithMoteLocks(sourceID, linkType, targetID string, im *IndexManager) error {
	release, err := mm.lockMotes(sourceID, targetID)
	if err != nil {
		return err
	}
	defer release()
	return mm.Unlink(sourceID, linkType, targetID, im)
}

// AppendBody appends suffix to a mote's body under its per-mote lock, as a
// read-modify-write of the file's current content (so it cannot lose a
// concurrent Update). Safe to call while holding the ops lock.
func (mm *MoteManager) AppendBody(moteID, suffix string) error {
	_, err := mm.appendBody(moteID, suffix, "")
	return err
}

// AppendBodyIfAbsent is AppendBody, but skips the append when the body
// (read under the mote lock) already contains marker. It reports whether it
// appended.
func (mm *MoteManager) AppendBodyIfAbsent(moteID, suffix, marker string) (bool, error) {
	return mm.appendBody(moteID, suffix, marker)
}

func (mm *MoteManager) appendBody(moteID, suffix, marker string) (bool, error) {
	filePath, err := mm.moteFilePath(moteID)
	if err != nil {
		return false, err
	}
	lock, err := mm.LockMote(moteID)
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Unlock() }()

	m, err := ParseMote(filePath)
	if err != nil {
		return false, err
	}
	if marker != "" && strings.Contains(m.Body, marker) {
		return false, nil
	}
	m.Body += suffix
	data, err := SerializeMote(m)
	if err != nil {
		return false, err
	}
	if err := AtomicWrite(filePath, data, 0644); err != nil {
		return false, err
	}
	return true, nil
}

// MoteSnapshot captures the state of a mote at a point in time.
type MoteSnapshot struct {
	SnapshotAt    string              `json:"snapshot_at"`
	Status        string              `json:"status"`
	Title         string              `json:"title"`
	Tags          []string            `json:"tags"`
	Weight        float64             `json:"weight"`
	BodyHash      string              `json:"body_hash"`
	Links         map[string][]string `json:"links"`
	Acceptance    []string            `json:"acceptance,omitempty"`
	AcceptanceMet []bool              `json:"acceptance_met,omitempty"`
}

// SnapshotMote creates a snapshot from a mote's current state.
func SnapshotMote(m *Mote) MoteSnapshot {
	h := sha256.Sum256([]byte(m.Body))
	links := map[string][]string{}
	for _, lt := range []string{"depends_on", "blocks", "relates_to", "builds_on", "contradicts", "supersedes", "caused_by", "informed_by", "discovered_from"} {
		if s := GetLinkSlice(m, lt); len(s) > 0 {
			links[lt] = s
		}
	}
	return MoteSnapshot{
		SnapshotAt:    time.Now().UTC().Format(time.RFC3339),
		Status:        m.Status,
		Title:         m.Title,
		Tags:          m.Tags,
		Weight:        m.Weight,
		BodyHash:      hex.EncodeToString(h[:]),
		Links:         links,
		Acceptance:    m.Acceptance,
		AcceptanceMet: m.AcceptanceMet,
	}
}

func (mm *MoteManager) snapshotsDir() string {
	return filepath.Join(mm.root, ".snapshots")
}

// SaveSnapshot persists a snapshot for the given mote ID.
func (mm *MoteManager) SaveSnapshot(id string, snap MoteSnapshot) error {
	dir := mm.snapshotsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, id+".json"), data, 0644)
}

// LoadSnapshot loads a previously saved snapshot for the given mote ID.
func (mm *MoteManager) LoadSnapshot(id string) (*MoteSnapshot, error) {
	data, err := os.ReadFile(filepath.Join(mm.snapshotsDir(), id+".json"))
	if err != nil {
		return nil, err
	}
	var snap MoteSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// DiffField describes a change in a single field between snapshot and current state.
type DiffField struct {
	Field    string
	OldValue string
	NewValue string
}

// DiffMote compares a mote's current state against a saved snapshot.
func DiffMote(m *Mote, snap *MoteSnapshot) []DiffField {
	var diffs []DiffField

	if m.Status != snap.Status {
		diffs = append(diffs, DiffField{Field: "status", OldValue: snap.Status, NewValue: m.Status})
	}
	if m.Title != snap.Title {
		diffs = append(diffs, DiffField{Field: "title", OldValue: snap.Title, NewValue: m.Title})
	}
	if m.Weight != snap.Weight {
		diffs = append(diffs, DiffField{
			Field:    "weight",
			OldValue: fmt.Sprintf("%.2f", snap.Weight),
			NewValue: fmt.Sprintf("%.2f", m.Weight),
		})
	}

	// Tags
	oldTags := strings.Join(snap.Tags, ", ")
	newTags := strings.Join(m.Tags, ", ")
	if oldTags != newTags {
		diffs = append(diffs, DiffField{Field: "tags", OldValue: oldTags, NewValue: newTags})
	}

	// Body hash
	h := sha256.Sum256([]byte(m.Body))
	currentHash := hex.EncodeToString(h[:])
	if currentHash != snap.BodyHash {
		diffs = append(diffs, DiffField{Field: "body", OldValue: "(changed)", NewValue: "(changed)"})
	}

	// Links
	allLinkTypes := map[string]bool{}
	for lt := range snap.Links {
		allLinkTypes[lt] = true
	}
	for _, lt := range []string{"depends_on", "blocks", "relates_to", "builds_on", "contradicts", "supersedes", "caused_by", "informed_by", "discovered_from"} {
		if s := GetLinkSlice(m, lt); len(s) > 0 {
			allLinkTypes[lt] = true
		}
	}
	for lt := range allLinkTypes {
		oldLinks := strings.Join(snap.Links[lt], ", ")
		newLinks := strings.Join(GetLinkSlice(m, lt), ", ")
		if oldLinks != newLinks {
			diffs = append(diffs, DiffField{
				Field:    "links." + lt,
				OldValue: oldLinks,
				NewValue: newLinks,
			})
		}
	}

	// Acceptance
	oldAcc := strings.Join(snap.Acceptance, "; ")
	newAcc := strings.Join(m.Acceptance, "; ")
	if oldAcc != newAcc {
		diffs = append(diffs, DiffField{Field: "acceptance", OldValue: oldAcc, NewValue: newAcc})
	}

	return diffs
}
