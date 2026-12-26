// SPDX-License-Identifier: MIT
package core

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Scoring ScoringConfig `yaml:"scoring"`
	Priming PrimingConfig `yaml:"priming"`
	Dream   DreamConfig   `yaml:"dream"`
	Strata  StrataConfig  `yaml:"strata"`
	Trash   TrashConfig   `yaml:"trash"`
	Linking LinkingConfig `yaml:"linking"`
	Doctor  DoctorConfig  `yaml:"doctor"`
}

type DoctorConfig struct {
	MaxAvgLinks     float64               `yaml:"max_avg_links"`    // advisory threshold: avg edges per mote
	MaxChainDepth   int                   `yaml:"max_chain_depth"`  // advisory threshold: depends_on chain depth
	SingletonPct    float64               `yaml:"singleton_pct"`    // advisory threshold: % singleton tags
	InstructionDocs InstructionDocsConfig `yaml:"instruction_docs"` // STORY-DIVRG-001: shared-section reconciliation across CLAUDE.md/AGENTS.md/CODEX.md/GEMINI.md
}

// InstructionDocsConfig configures the shared-section reconciliation check
// in `mote doctor` (STORY-DIVRG-001). When SharedSections is empty the
// check is a no-op.
type InstructionDocsConfig struct {
	// SharedSections lists H2 headings (including the "## " prefix) that
	// must match across the instruction docs. Example: "## Landing the Plane".
	SharedSections []string `yaml:"shared_sections,omitempty"`
	// AuthoritativeFile is the file that `--fix` copies FROM. Defaults to
	// "CLAUDE.md" when empty.
	AuthoritativeFile string `yaml:"authoritative_file,omitempty"`
	// ComparePeers is the list of files reconciled against the authoritative
	// file. Defaults to {CLAUDE.md, AGENTS.md, CODEX.md, GEMINI.md} when empty.
	ComparePeers []string `yaml:"compare_peers,omitempty"`
}

type LinkingConfig struct {
	MaxAutoLinks int     `yaml:"max_auto_links"`
	MinScore     float64 `yaml:"min_score"`
}

type TrashConfig struct {
	RetentionDays int `yaml:"retention_days"`
}

type ScoringConfig struct {
	EdgeBonuses         map[string]float64 `yaml:"edge_bonuses"`
	StatusPenalties     map[string]float64 `yaml:"status_penalties"`
	RecencyDecay        RecencyDecayConfig `yaml:"recency_decay"`
	RetrievalStrength   RetrievalConfig    `yaml:"retrieval_strength"`
	Salience            map[string]float64 `yaml:"salience"`
	ExploreTypeBonus    float64            `yaml:"explore_type_bonus"`
	TagSpecificity      TagSpecConfig      `yaml:"tag_specificity"`
	InterferencePenalty float64            `yaml:"interference_per_contradiction"`
	MaxResults          int                `yaml:"max_results"`
	MaxHops             int                `yaml:"max_hops"`
	MinThreshold        float64            `yaml:"min_relevance_threshold"`
}

type RecencyDecayConfig struct {
	Tiers []RecencyTier `yaml:"tiers"`
}

type RecencyTier struct {
	MaxDays *int    `yaml:"max_days"` // nil means unbounded (90+ or never)
	Factor  float64 `yaml:"factor"`
}

type RetrievalConfig struct {
	PerAccess float64 `yaml:"per_access_bonus"`
	MaxBonus  float64 `yaml:"max_bonus"`
}

type TagSpecConfig struct {
	Weight            float64 `yaml:"weight"`
	OverloadThreshold int     `yaml:"overload_threshold"`
}

type PrimingConfig struct {
	Signals []SignalConfig `yaml:"signals"`
}

type SignalConfig struct {
	Name        string   `yaml:"name"`
	Type        string   `yaml:"type"` // built_in | co_access
	Description string   `yaml:"description,omitempty"`
	TriggerTags []string `yaml:"trigger_tags,omitempty"`
	BoostTags   []string `yaml:"boost_tags,omitempty"`
	BoostAmount float64  `yaml:"boost_amount,omitempty"`
}

type DreamConfig struct {
	ScheduleHintDays    int             `yaml:"schedule_hint_days"`
	ReviewMode          string          `yaml:"review_mode"` // "auto" | "manual"
	ConfidenceThreshold float64         `yaml:"confidence_threshold"`
	// AutoApplyDestructive lets compression, merge, deprecation and tag
	// replacement apply without review.
	AutoApplyDestructive bool `yaml:"auto_apply_destructive,omitempty"`
	// Approach is "batch" (multi-mote prompts) or "task" (one question per
	// candidate). Empty picks task for the local backend and batch otherwise.
	Approach string     `yaml:"approach,omitempty"`
	Tasks    TaskConfig `yaml:"tasks,omitempty"`
	Provider            DreamProvider   `yaml:"provider"`
	Batching            BatchingConfig  `yaml:"batching"`
	Reconciliation      ReconConfig     `yaml:"reconciliation"`
	PreScan             PreScanConfig   `yaml:"pre_scan"`
	Journal             JournalConfig   `yaml:"journal"`
	Interrupts          InterruptConfig `yaml:"interrupts"`
}

type DreamProvider struct {
	Batch          ProviderEntry            `yaml:"batch"`
	Reconciliation ProviderEntry            `yaml:"reconciliation"`
	// Writer is the optional large model for prose (compression and merge
	// text) in the task approach.
	Writer       *ProviderEntry `yaml:"writer,omitempty"`
	RateLimitRPM   int                      `yaml:"rate_limit_rpm"` // 0 = unlimited
	MaxInFlight    int                      `yaml:"max_in_flight"`  // 0 = unlimited
	PerAgent       map[string]AgentProvider `yaml:"per_agent,omitempty"`
}

// TaskConfig caps how many questions one task-approach run asks.
type TaskConfig struct {
	MaxPairs   int `yaml:"max_pairs,omitempty"`   // default 80
	MaxActions int `yaml:"max_actions,omitempty"` // default 20
	MaxTags    int `yaml:"max_tags,omitempty"`    // default 20
}

// AgentProvider overrides batch and/or reconciliation entries for a specific
// agent kind (claude, codex, gemini, or a custom MOTE_AGENT_KIND value).
// Pointer fields allow partial overrides — nil means "leave the base alone."
type AgentProvider struct {
	Batch          *ProviderEntry `yaml:"batch,omitempty"`
	Reconciliation *ProviderEntry `yaml:"reconciliation,omitempty"`
}

type ProviderEntry struct {
	Backend string            `yaml:"backend"`
	Auth    string            `yaml:"auth"`
	Model   string            `yaml:"model"`
	Options map[string]string `yaml:"options,omitempty"`
}

// ValidProviderBackends lists the backend identifiers accepted by NewInvoker.
// An empty string is also accepted for backward compatibility with config files
// predating the multi-provider rollout — it resolves to "claude-cli".
var ValidProviderBackends = []string{"claude-cli", "openai", "gemini", "codex-cli", "gemini-cli", "local"}

func isValidBackend(backend string) bool {
	if backend == "" {
		return true
	}
	for _, b := range ValidProviderBackends {
		if backend == b {
			return true
		}
	}
	return false
}

// validateConfig surfaces structural errors before they reach the dream cycle.
// Currently it only validates the dream provider backend allowlist; add other
// checks here as the schema grows.
func validateConfig(cfg *Config) error {
	if !isValidBackend(cfg.Dream.Provider.Batch.Backend) {
		return fmt.Errorf(
			"dream.provider.batch.backend %q is not recognized; valid values: %v",
			cfg.Dream.Provider.Batch.Backend, ValidProviderBackends)
	}
	if !isValidBackend(cfg.Dream.Provider.Reconciliation.Backend) {
		return fmt.Errorf(
			"dream.provider.reconciliation.backend %q is not recognized; valid values: %v",
			cfg.Dream.Provider.Reconciliation.Backend, ValidProviderBackends)
	}
	for kind, ap := range cfg.Dream.Provider.PerAgent {
		if ap.Batch != nil && !isValidBackend(ap.Batch.Backend) {
			return fmt.Errorf(
				"dream.provider.per_agent.%s.batch.backend %q is not recognized; valid values: %v",
				kind, ap.Batch.Backend, ValidProviderBackends)
		}
		if ap.Reconciliation != nil && !isValidBackend(ap.Reconciliation.Backend) {
			return fmt.Errorf(
				"dream.provider.per_agent.%s.reconciliation.backend %q is not recognized; valid values: %v",
				kind, ap.Reconciliation.Backend, ValidProviderBackends)
		}
	}
	if w := cfg.Dream.Provider.Writer; w != nil && !isValidBackend(w.Backend) {
		return fmt.Errorf(
			"dream.provider.writer.backend %q is not recognized; valid values: %v",
			w.Backend, ValidProviderBackends)
	}
	switch cfg.Dream.Approach {
	case "", "batch", "task":
	default:
		return fmt.Errorf("dream.approach must be batch or task; got %q", cfg.Dream.Approach)
	}
	if cfg.Dream.Provider.MaxInFlight < 0 {
		return fmt.Errorf(
			"dream.provider.max_in_flight must be >= 0 (0 = unlimited); got %d",
			cfg.Dream.Provider.MaxInFlight)
	}
	return nil
}

type LensModeConfig struct {
	Enabled bool     `yaml:"enabled"`
	Lenses  []string `yaml:"lenses"`
}

type BatchingConfig struct {
	Strategy            string         `yaml:"strategy"`
	MaxMotesPerBatch    int            `yaml:"max_motes_per_batch"`
	MaxBatches          int            `yaml:"max_batches"` // hard cap on total batch count; 0 = unlimited
	ClusteredFraction   float64        `yaml:"clustered_fraction"`
	MaxConcurrent       int            `yaml:"max_concurrent"`
	SelfConsistencyRuns int            `yaml:"self_consistency_runs"` // default 1 (disabled), 3 for voting; ignored when LensMode.Enabled
	LensMode            LensModeConfig `yaml:"lens_mode"`
}

type ReconConfig struct {
	Enabled         bool `yaml:"enabled"`
	MaxRefetchMotes int  `yaml:"max_refetch_motes"`
	SonnetThreshold int  `yaml:"sonnet_threshold"` // batch count at or below which Sonnet is used instead of Opus; 0 = always use configured model
	SkipThreshold   int  `yaml:"skip_threshold"`   // batch count at or below which reconciliation is skipped entirely; 0 = never skip
}

type PreScanConfig struct {
	LinkCandidateMinSharedTags int                     `yaml:"link_candidate_min_shared_tags"`
	StalenessThresholdDays     int                     `yaml:"staleness_threshold_days"`
	TagOverloadThreshold       int                     `yaml:"tag_overload_threshold"`
	ThemeGrowthThresholdPct    int                     `yaml:"theme_growth_threshold_pct"`
	CompressionMinWords        int                     `yaml:"compression_min_words"`
	ContentSimilarity          ContentSimilarityConfig `yaml:"content_similarity"`
	MergeSimilarityMultiplier  float64                 `yaml:"merge_similarity_multiplier"`
}

// ContentSimilarityConfig controls content-based semantic linking.
type ContentSimilarityConfig struct {
	Enabled      bool    `yaml:"enabled"`
	TopK         int     `yaml:"top_k"`
	MinScore     float64 `yaml:"min_score"`
	MaxTerms     int     `yaml:"max_terms"`
	PrimingBoost float64 `yaml:"priming_boost"`
}

type JournalConfig struct {
	MaxTokens int `yaml:"max_tokens"`
}

type InterruptConfig struct {
	HighSeverityMotePct int `yaml:"high_severity_mote_pct"`
}

type StrataConfig struct {
	Chunking        ChunkingConfig    `yaml:"chunking"`
	Retrieval       RetrievalStrata   `yaml:"retrieval"`
	ContextAugment  ContextAugConfig  `yaml:"context_augment"`
	Crystallization CrystallizeConfig `yaml:"crystallization"`
}

type ChunkingConfig struct {
	Strategy       string `yaml:"strategy"`
	MaxChunkTokens int    `yaml:"max_chunk_tokens"`
	OverlapTokens  int    `yaml:"overlap_tokens"`
}

type RetrievalStrata struct {
	DefaultTopK       int     `yaml:"default_top_k"`
	MinRelevanceScore float64 `yaml:"min_relevance_score"`
}

type ContextAugConfig struct {
	Enabled           bool `yaml:"enabled"`
	MaxAugmentCorpora int  `yaml:"max_augment_corpora"`
	ChunksPerCorpus   int  `yaml:"chunks_per_corpus"`
}

type CrystallizeConfig struct {
	MinQueries             int `yaml:"min_queries"`
	MinSessions            int `yaml:"min_sessions"`
	StalenessThresholdDays int `yaml:"staleness_threshold_days"`
}

func intPtr(v int) *int { return &v }

// BM25 score thresholds (STORY-BM25-001). Scores are standard BM25 on raw term
// counts: a single query term scores about its idf (<= ~3.5 at N=50, ~5.9 at
// N=550) in an average-length memory. Before the fix, scores were ~100x lower
// for normal-length memories, so explicit min_score values written for the old
// scale are far too low now (see mote doctor).
const (
	// DefaultContentSimilarityMinScore: dream.pre_scan.content_similarity.min_score.
	// FindSimilar sums up to 8 distinctive terms; related golden-fixture pairs
	// have p10 = 3.2. Also the sentinel the dream pre-scanner treats as "use
	// the adaptive threshold".
	DefaultContentSimilarityMinScore = 3.0
	// DefaultLinkingMinScore: linking.min_score. Auto-link queries with the
	// whole title+body, so scores sum over many terms; 6.0 exceeds the best
	// single-term score (~idf <= 5.9) up to N~550, so one incidental shared
	// word never links, while golden related pairs score >= 12.9. It is also
	// the sentinel for "use the adaptive threshold" (1.1 x maxIDF(N), see
	// strata.LinkingThreshold), so tiny projects, where every term is common
	// and related motes score ~1-2, still auto-link.
	DefaultLinkingMinScore = 6.0
	// DefaultRetrievalMinRelevanceScore: strata.retrieval.min_relevance_score.
	// Topic queries are short; 3.0 drops hits on a single common word
	// (idf ~2.3 at 10% df) but keeps one moderately distinctive term.
	DefaultRetrievalMinRelevanceScore = 3.0
)

// DefaultConfig returns the PRD-specified defaults for all configuration.
func DefaultConfig() *Config {
	return &Config{
		Scoring: ScoringConfig{
			EdgeBonuses: map[string]float64{
				"builds_on":       0.3,
				"supersedes":      0.3,
				"caused_by":       0.2,
				"informed_by":     0.2,
				"discovered_from": 0.15,
				"relates_to":      0.1,
				"body_ref":        0.2,
				"built_by_ref":    0.15,
				"discovered_ref":  0.15,
				"concept_ref":     0.2,
			},
			StatusPenalties: map[string]float64{
				"deprecated": -0.5,
			},
			RecencyDecay: RecencyDecayConfig{
				Tiers: []RecencyTier{
					{MaxDays: intPtr(7), Factor: 1.0},
					{MaxDays: intPtr(30), Factor: 0.85},
					{MaxDays: intPtr(90), Factor: 0.65},
					{MaxDays: nil, Factor: 0.4},
				},
			},
			RetrievalStrength: RetrievalConfig{
				PerAccess: 0.03,
				MaxBonus:  0.15,
			},
			Salience: map[string]float64{
				"failure":   0.2,
				"revert":    0.2,
				"hotfix":    0.2,
				"discovery": 0.1,
				"normal":    0.0,
			},
			ExploreTypeBonus:    0.1,
			TagSpecificity:      TagSpecConfig{Weight: 0.2, OverloadThreshold: 15},
			InterferencePenalty: -0.1,
			MaxResults:          12,
			MaxHops:             2,
			MinThreshold:        0.25,
		},
		Priming: PrimingConfig{
			Signals: []SignalConfig{
				{Name: "git_branch", Type: "built_in", Description: "Current git branch name used as tag-match signal"},
				{Name: "recent_files", Type: "built_in", Description: "Files modified in last 30 min; paths parsed for keyword signals"},
				{Name: "prompt_keywords", Type: "built_in", Description: "Keywords extracted from user's initial prompt"},
			},
		},
		Dream: DreamConfig{
			ScheduleHintDays:    2,
			ReviewMode:          "auto",
			ConfidenceThreshold: 0.6,
			Provider: DreamProvider{
				Batch:          ProviderEntry{Backend: "claude-cli", Auth: "oauth", Model: "claude-sonnet-5"},
				Reconciliation: ProviderEntry{Backend: "claude-cli", Auth: "oauth", Model: "claude-opus-4-6"},
			},
			Batching: BatchingConfig{
				Strategy:          "hybrid",
				MaxMotesPerBatch:  50,
				MaxBatches:        12,
				ClusteredFraction: 0.6,
			},
			Reconciliation: ReconConfig{
				Enabled:         true,
				MaxRefetchMotes: 15,
				SkipThreshold:   3,
				SonnetThreshold: 10,
			},
			PreScan: PreScanConfig{
				LinkCandidateMinSharedTags: 3,
				StalenessThresholdDays:     180,
				TagOverloadThreshold:       15,
				ThemeGrowthThresholdPct:    30,
				CompressionMinWords:        300,
				ContentSimilarity: ContentSimilarityConfig{
					Enabled:      true,
					TopK:         3,
					MinScore:     DefaultContentSimilarityMinScore,
					MaxTerms:     8,
					PrimingBoost: 0.15,
				},
				MergeSimilarityMultiplier: 2.0,
			},
			Journal:    JournalConfig{MaxTokens: 2000},
			Interrupts: InterruptConfig{HighSeverityMotePct: 20},
		},
		Trash: TrashConfig{
			RetentionDays: 30,
		},
		Linking: LinkingConfig{
			MaxAutoLinks: 5,
			MinScore:     DefaultLinkingMinScore,
		},
		Doctor: DoctorConfig{
			MaxAvgLinks:   8.0,
			MaxChainDepth: 10,
			SingletonPct:  50.0,
		},
		Strata: StrataConfig{
			Chunking: ChunkingConfig{
				Strategy:       "heading-aware",
				MaxChunkTokens: 512,
				OverlapTokens:  50,
			},
			Retrieval: RetrievalStrata{
				DefaultTopK:       5,
				MinRelevanceScore: DefaultRetrievalMinRelevanceScore,
			},
			ContextAugment: ContextAugConfig{
				Enabled:           true,
				MaxAugmentCorpora: 2,
				ChunksPerCorpus:   3,
			},
			Crystallization: CrystallizeConfig{
				MinQueries:             5,
				MinSessions:            3,
				StalenessThresholdDays: 180,
			},
		},
	}
}

// SaveConfig writes config to .memory/config.yaml using atomic write. The
// payload is rendered through yaml.v3's Node API so that head comments
// attached by buildConfigNode survive the marshal step.
func SaveConfig(root string, cfg *Config) error {
	node, err := buildConfigNode(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data, err := yaml.Marshal(node)
	if err != nil {
		return fmt.Errorf("marshal config node: %w", err)
	}
	return AtomicWrite(filepath.Join(root, "config.yaml"), data, 0644)
}

// LoadConfig reads config in layers, last wins:
//
//  1. DefaultConfig() — built-in defaults.
//  2. <GlobalRoot>/config.yaml — user-wide defaults (e.g. "always use gemini-vertex").
//  3. <root>/config.yaml — project overrides.
//  4. dream.provider.per_agent[MOTE_AGENT_KIND] — per-agent overrides applied
//     to dream.provider.batch and .reconciliation.
//
// Missing files at layers 2 or 3 are not errors. Layer 4 only fires when
// MOTE_AGENT_KIND is set and the matching per_agent entry exists.
func LoadConfig(root string) (*Config, error) {
	cfg, err := loadInheritedConfig()
	if err != nil {
		return nil, err
	}

	if err := mergeConfigFile(cfg, filepath.Join(root, "config.yaml")); err != nil {
		return nil, fmt.Errorf("project config: %w", err)
	}

	applyAgentOverrides(cfg, ResolveAgentKind())

	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// loadInheritedConfig returns layers 1-2 of LoadConfig: the built-in defaults
// with the global config.yaml overlaid. It is what a project config inherits.
func loadInheritedConfig() (*Config, error) {
	cfg := DefaultConfig()
	if globalRoot, err := GlobalRoot(); err == nil {
		if err := mergeConfigFile(cfg, filepath.Join(globalRoot, "config.yaml")); err != nil {
			return nil, fmt.Errorf("global config: %w", err)
		}
	}
	return cfg, nil
}

// mergeConfigFile overlays a YAML config file onto cfg. Missing files are not
// an error — they simply leave cfg unchanged. Malformed YAML is.
func mergeConfigFile(cfg *Config, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if migrated, changed := migrateBM25Thresholds(data); changed {
		// Applied in memory even if the write fails, so a read-only config
		// never blocks loading.
		data = migrated
		// Write to the real file: renaming over a symlinked config.yaml
		// (e.g. one pointing into a dotfiles repo) would replace the link.
		target := path
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			target = resolved
		}
		perm := os.FileMode(0644)
		if st, err := os.Stat(target); err == nil {
			perm = st.Mode().Perm()
		}
		if err := AtomicWrite(target, data, perm); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not migrate BM25 thresholds in %s: %v\n", path, err)
		}
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("bad config %s: %w", path, err)
	}
	return nil
}

// applyAgentOverrides copies any per-agent provider entries onto the base
// dream.provider fields when MOTE_AGENT_KIND matches.
func applyAgentOverrides(cfg *Config, kind string) {
	if kind == "" || cfg.Dream.Provider.PerAgent == nil {
		return
	}
	override, ok := cfg.Dream.Provider.PerAgent[kind]
	if !ok {
		return
	}
	if override.Batch != nil {
		cfg.Dream.Provider.Batch = *override.Batch
	}
	if override.Reconciliation != nil {
		cfg.Dream.Provider.Reconciliation = *override.Reconciliation
	}
}
