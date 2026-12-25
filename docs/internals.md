# Motes Internals

Developer reference for architecture, storage, and design decisions. For usage instructions, see the project `CLAUDE.md`.

## Architecture (4 Layers)

1. **Storage Layer** — `.memory/` directory: mote markdown files in `nodes/`, `index.jsonl` edge index, `config.yaml`, `constellations.jsonl`, strata corpora in `strata/`, dream artifacts in `dream/`
2. **Core Engine** — MoteManager (CRUD), IndexManager (edge index), ScoreEngine (relevance scoring), GraphTraverser (BFS with hop-limited spreading activation), SeedSelector (ambient signal matching), ConfigManager
3. **Strata Engine** — BM25-based reference knowledge search. StrataManager, Chunker (heading-aware/function-level/sliding-window), BM25Index (~150 LOC). No embeddings, no network.
4. **Dream Orchestrator** — Headless LLM maintenance cycle. PreScanner (deterministic candidate finding), BatchConstructor, PromptBuilder (builds batch + reconciliation prompts; holds `lensTmpls map[string]*template.Template` for 9 lens variants), ClaudeInvoker (shells out to `claude` CLI), ResponseParser, LucidLog, VisionWriter, VoteVisions (self-consistency voting across N runs per batch, legacy mode), MergeLensResults (tagged union across lens runs — all findings preserved, `CrossLensAgreement` populated when 2+ distinct lenses agree), KnownLenses (validated lens name registry)

## Three Processing Modes

| Mode | Latency | LLM? | Operations |
|------|---------|------|------------|
| **Hot path** | < 2s | No | Scoring, traversal, contradiction flagging, strata augmentation |
| **Warm path** | < 10s | In-session Claude | Crystallization prompts, link suggestions, strata queries |
| **Dream cycle** | 1-10min | Headless (Sonnet batches + Opus reconciliation) | Semantic analysis, link inference, constellation evolution, staleness review |

## Key Design Decisions

- **All file writes use write-to-temp-then-rename** for POSIX atomicity
- **Access count updates are batched** in `.access_batch.jsonl`, flushed at session end — never rewrite mote files on read
- **Only genuine reads count as accesses.** Each batch entry is classified by `AccessBatchEntry.CountsAsAccess()`: entries with `Primed: true` (written by `mote prime`) and `Action: "read_execution"` (written by `mote show --execution-only`) are recorded but ignored on flush, so priming never reinforces itself. Legacy entries (no `Action`) count as full reads. A mote with only non-counting entries is left untouched (no `AccessCount`/`LastAccessed` change, no snapshot, no file write). `mote session-end` likewise excludes them when collecting session motes and prime hits, while prime hit-rate stats still read the primed entries. `mote prompt-context` records the motes it injects as primed, so injected context never counts as a read. Existing `AccessCount` values are not migrated.
- **Edge index is a cache, not source of truth** — derived from mote frontmatter, self-healing via `mote index rebuild`
- **ID format:** `<scope>-<typechar><base36-timestamp><random-suffix>` (collision-resistant)
- **Mote types:** task, decision, lesson, context, question, constellation, anchor, explore
- **Link types:** depends_on/blocks (planning), relates_to, builds_on, contradicts, supersedes, caused_by, informed_by, discovered_from (memory). `discovered_from` is a directional, non-blocking provenance edge — the reverse `discovered_ref` lives in the index only (mirrors `builds_on`/`built_by_ref`).
- **Dream vision types:** link_suggestion, contradiction, tag_refinement, staleness, compression, signal, merge_suggestion, action_extraction, decompose_suggestion.
- **Visions are content-scanned.** Applying a vision writes through `Update`/`Create`, so bodies get the same size check and credential scan (`security.ScanBodyContent`) as `mote add`. The block list is credential material only (AWS, Stripe, GitHub, Anthropic and Cloudflare keys, private-key headers), not instruction-like text. A vision whose body trips it fails to apply (counted in the auto-apply `failed` total, mote untouched). There is no `Force` path for LLM output: a secret in a generated body should not reach memory, and `--force` stays a deliberate human override on `mote add`/`update`.
- **Lens mode vs voting:** `lens_mode.enabled: true` activates N runs with distinct mental model prompts; results are merged with `MergeLensResults` (tagged union — all visions kept, cross-lens matches tagged). `self_consistency_runs > 1` activates identical-prompt voting with `VoteVisions` (consensus filter — only majority visions kept). Mutually exclusive. The `merge_suggestion` vision merges 3+ redundant motes into one authoritative mote using `supersedes` links (auto-deprecation), with inbound/outbound link migration to the new merged mote. The `action_extraction` vision adds a prescriptive `Action` field to lesson/decision motes that lack one, surfaced prominently in `show`, `context`, and `prime`.
- **Dream confidence (auto-apply):** `ScoreConfidence` weights history .35, structure .20, severity .15, mote quality .10, agreement .20. The agreement component rewards corroboration and does not reward its absence: lens mode scores 0.60 for a lone lens, 0.90 for 2 lenses, 1.00 for 3+; voting mode uses the agreement fraction (capped at 1.0); single-run mode with no corroboration signal is a neutral 0.75. Lone lens findings therefore need stronger history/structure/severity to clear `dream.confidence_threshold`, so the auto-apply rate in lens mode drops relative to releases before this change.
- **Scoring formula** combines: base weight + edge bonus + status penalty + recency decay + retrieval strength + salience boost + tag specificity + interference penalty
- **Prime truncation directive:** Every successful `mote prime` body begins with a fixed `[mote prime] ...` line (or carries it as the `truncation_notice` JSON field). The dispatcher captures the body, persists it atomically to `.memory/last_prime.txt`, and only then emits to stdout (or wraps in the hook envelope). When agent hosts truncate the displayed preview, the agent can `cat .memory/last_prime.txt` to recover the full priming context. The directive text is a single source-of-truth constant in `cmd/mote/cmd_prime.go` pinned by a test so wording drift fails CI.
- **Prime silent-failure contract:** `mote prime` exits 0 with no stderr output when it cannot produce a meaningful prime — no `.memory/` directory, unreadable `.memory/`, corrupt index, or an internal panic. The silent path emits the mode-appropriate empty payload: nothing on default text, literal `{}` on `--hook`, an empty `PrimeOutput` envelope on `--json`. The truncation directive is NOT emitted on the silent path. Every other `mote` command keeps its normal error model. Set `MOTE_DEBUG=1` or pass `--debug` to surface the underlying error for postmortem debugging. This contract exists so `mote prime --hook --mode=startup` is safe to chain into any session-start hook script regardless of whether the host machine has a mote project. See STORY-BR-23-4.

## Storage Layout

```
.memory/
├── nodes/*.md              # One mote per file (YAML frontmatter + markdown body)
├── index.jsonl             # Edge index + tag stats (rebuilt from motes)
├── config.yaml             # Scoring, priming, dream, strata config
├── constellations.jsonl    # Constellation cluster records
├── .access_batch.jsonl     # Batched access updates
├── .session_ledger.jsonl   # Entries the per-turn flush applied this session (+ .consuming while session-end runs)
├── .session_end.log        # Output of the detached `mote session-end --detach` run
├── last_prime.txt          # Full body of the most recent `mote prime` (atomic write)
├── dream/
│   ├── log.jsonl               # Dream run history
│   ├── visions.jsonl           # Pending finalized visions
│   ├── visions_draft.jsonl     # Raw Sonnet output (pre-reconciliation)
│   ├── scan_state.json         # Content-hash cache for incremental prescanning
│   └── auto_applied.jsonl      # Auto-applied visions log
└── strata/<corpus>/        # manifest.json, chunks.jsonl, bm25.json

~/.motes/
├── nodes/*.md              # Global motes (decision, lesson, explore, context, question)
├── index.jsonl             # Global edge index
├── dream/, strata/         # Same shape as project-local
├── dream_quality.jsonl     # Cross-project dream quality metrics
├── config.yaml             # User-wide config defaults (overlaid before project config)
└── MOTES.md                # Cross-agent memory index — generated by dream/onboard
```

The legacy global path `~/.claude/memory/` is auto-migrated to `~/.motes/` on first command (see `internal/core/migrate_paths.go`). Files Claude's auto-memory mechanism owns (`MEMORY.md`, top-level `*.md`, `.obsidian/`) are intentionally left at the legacy location — motes never reads or writes them.

Each agent has its own native memory mechanism that motes treats as opaque:

- Claude Code's auto-memory at `~/.claude/memory/` (managed by the harness)
- Codex Memories at `~/.codex/memories/` (gated by `[features] memories = true`)
- Gemini's `save_memory` writes to `~/.gemini/GEMINI.md`; experimental Auto Memory feature

Motes never reads or writes any of these. Cross-agent shared knowledge flows through `MOTES.md`; per-agent thread carry-over stays in each agent's native subsystem.

### BM25 index versioning

Persisted BM25 indexes (`.memory/mote_bm25.json`, `strata/<corpus>/bm25.json`, `~/.motes/strata/<corpus>/bm25.json`) carry a `version` field (`strata.CurrentBM25Version`, currently 2: raw term counts). An index without it (version 0) or with any other value, older or newer, is stale. Indexes are derived data, so loaders self-heal by rebuilding and persisting the result:

- Project index (`loadMoteBM25`): rebuilt from local plus global motes.
- Reference corpus (`StrataManager.loadBM25`): rebuilt from `chunks.jsonl`. If that file is missing, the query fails with an error naming the corpus and telling the user to re-ingest it (`mote strata add <path> --corpus=<name>`); the stale index is never used for scoring.

An index at the current version is used as-is and not rewritten.

Separately, `core.LoadConfig` migrates old-scale BM25 thresholds on load (`internal/core/config_migrate.go`): in each `config.yaml` layer, the three `min_score` keys that exactly equal their pre-BM25-001 defaults are rewritten in place to the new defaults (minimal byte edit, idempotent, write failures only warn).

## Write durability

`core.AtomicWrite` writes a temp file, syncs it and renames it over the target.
The one exception to the full sync is the access-count rewrite in a flush, which
runs in the per-turn hook: on macOS it uses a plain `fsync(2)` instead of
`F_FULLFSYNC` (about 6 ms per file). A power cut there can, rarely, lose or
damage the mote being rewritten. Other platforms sync fully.

## Lock hierarchy

All locks are `flock(2)` advisory locks on `.lock` files (`internal/core/filelock.go`). `flock` is per open file description, so a process that locks the same file twice through two opens deadlocks against itself: never nest a lock on the same file (for example, a holder of the ops lock must not call `LinkLocked`, which takes ops again). Acquire in this order and never go backwards:

| Order | Lock | File | Taken by |
|-------|------|------|----------|
| 1 | Ops lock | `.ops.lock` | `LinkLocked`, `UnlinkLocked` (they take it first), `DeleteLocked` (`mote delete`), `RebuildIndexLocked` (every index rebuild outside the two holders: `mote index rebuild`, `plan`, `github import`, `migrate`, `onboard`); held for the whole run by `mote session-end` and `mote constellation synthesize` |
| 2 | Batch lock | `.batch.lock` | access-batch append (`AppendAccessBatch*`), flush (`FlushAccessBatch*`, `DrainSession`, which also appends to the session ledger) |
| 3 | Mote lock (one per mote) | `nodes/<id>.md.lock` | `Update`, `Claim`, `AppendBody`/`AppendBodyIfAbsent`, the per-mote apply step of an access-batch flush, `Delete` (the deleted mote, then each referencing mote in turn), and `LinkWithMoteLocks`/`UnlinkWithMoteLocks` (called by `LinkLocked`/`UnlinkLocked`, and directly by ops holders) |
| 4 | Audit lock (leaf) | `.audit.lock` | audit log appends (inside `Update`, `Claim`, `Link`, `Unlink`) |

Audit of the paths (STORY-LOCK-001 follow-up): no code takes a mote lock and then ops or batch. `Update`/`Claim`/`AppendBody` hold only a mote lock (then audit). A flush holds batch, then takes one mote lock at a time (released before the next). A link holds ops, then both mote locks, then audit. Session-end holds ops for its whole run and, inside it, takes batch (flush) and mote locks (links, body appends) in that order. So the lock graph is acyclic: ops -> batch -> mote -> audit.

- **Why ops first.** The previous order (mote locks, then ops) made `mote link A B` take the A/B mote locks and then block on ops, which `session-end` and `constellation synthesize` hold for minutes, so any `Update`/`Claim` on A or B failed after the 10s mote-lock timeout. A link now waits on ops while holding nothing.
- **Several mote locks** (link/unlink) are taken in ascending ID order, deduplicated: linking a mote to itself takes one lock. Because `Update` and `Claim` take the same per-mote lock, a concurrent link and update of one mote cannot lose each other's write. The index has no lock of its own; index writes happen under the ops lock. A rebuild must hold ops across both the read of all motes and the rewrite (`RebuildIndexLocked`), or a link that lands between them is dropped; `Rebuild`, `Compact`, `AddEdge` and `RemoveEdge` assume the caller holds ops.
- **Ops holders that link** (`session-end`, `constellation synthesize`) call `LinkWithMoteLocks` ("caller must hold ops"), never `LinkLocked`. Writing a mote body from an ops holder goes through `AppendBody` (read-modify-write under the mote lock), not a raw file write. Plain `Link`/`Unlink` and `updateUnlocked` assume the caller already holds the right mote locks and must not call `LockMote`. Every other link caller (dream vision application, `mote plan`, `mote github import`) uses `LinkLocked`; `appendAutoLinks` writes its "See also" line through `AppendBody`. Vision `tag_refinement`/`compression`, `insertBodyRef` and `mote add`'s post-create status/refs/execution write go through `Update`/`AppendBodyIfAbsent`, never a raw read-then-`AtomicWrite`.
- **Mote lock timeout.** `LockMote` polls `TryLock` and fails after `moteLockTimeout` (10s) with `lock mote <id>: timed out after 10s`; a `TryLock` error is returned immediately. Locks use `flock(2)` on unix and `LockFileEx` on Windows (`golang.org/x/sys/windows`). Ops, batch and audit locks block without a timeout. Keep mote-lock critical sections short: no LLM, network or full-store work (a waiter gives up after 10s).
- **Access-batch flush** applies a leftover `.access_batch.jsonl.processing` file (from an interrupted or partly failed flush) and the fresh batch entirely under the batch lock, so each record is applied exactly once. Each mote is a read-modify-write under that mote's lock (so a flush never overwrites a concurrent `Update`/`Link`). If a mote's lock or write fails, `.processing` is kept, rewritten to contain only the unapplied motes' entries, the flush returns an error, and the next flush retries; the fresh batch is left untouched until the leftover applies.
- **Session ledger.** Because the `Stop` hook flushes and deletes the batch every turn, every flush also appends the raw entries it applies (primed and inspect-only included) to `.session_ledger.jsonl`, under the batch lock and before the batch is renamed to `.processing` (a crash can duplicate an entry in the ledger, never lose one; it is only read as a set). `mote session-end` calls `DrainSession`, which flushes and then renames the ledger to `.session_ledger.jsonl.consuming` under the batch lock (merging a leftover `.consuming` from a failed earlier run); hook flushes during the run write a fresh ledger. The snapshot is deleted (`Commit`) only after the routine succeeds. The ledger is capped at 4 MiB (oldest half dropped) for agents with no session-end event. `mote session-end --dry-run` peeks without consuming.
- `.dream.lock` (`TryLockDream`) is a separate non-blocking, process-level guard for dream cycles and is not part of this hierarchy.

### Hook lifecycle

| Event | Command | Effect |
|-------|---------|--------|
| Per turn (`Stop`) | `mote session-end --hook` | Flush pending reads (and record them in the ledger); print `{}`; exit 0, silent outside a motes project |
| Session end (`SessionEnd`) | `mote session-end --detach` | Spawn `mote session-end` in a detached background process (new session via `Setsid` on unix; `DETACHED_PROCESS` on Windows), output appended to `.memory/.session_end.log`; print `{}` and return at once. Outside a motes project nothing is spawned |

Claude Code wires both. Gemini CLI has no per-turn flush hook, so its `SessionEnd` runs `--detach` alone and the full routine drains the whole session's batch. Codex has no session-end event, so it stays flush-only; run `mote session-end` explicitly to process its ledger. Two detached runs cannot double-process: the full routine holds the ops lock for its whole run and the ledger snapshot is claimed atomically.

## Project Conventions

- Motes are parsed by splitting on `---` boundaries, unmarshaling YAML into Go structs, body is everything below second `---`
- Parallel file reads use goroutines + sync.WaitGroup (see `ReadAllParallel`)
- Dream cycle invokes `claude` CLI via `os/exec` — never handles OAuth/API keys directly
- BM25 tokenizer: lowercase, split on non-alphanumeric, remove stop words, no stemming

## CI

Single workflow at `.github/workflows/ci.yml` with four jobs (`build`, `vet`, `test`, `lint-actions`) on `ubuntu-latest`. Top-level `concurrency` block uses the key `${{ github.workflow }}-${{ github.event_name }}-${{ github.event.pull_request.number || github.ref }}` with `cancel-in-progress: true` so a force-push to a PR cancels the in-flight run. The `event_name` segment is load-bearing: without it, a `push` to master and a `pull_request` to the same branch would share a group and cancel each other. Tracked by `internal/ci/workflow_test.go`.

Every `uses:` reference is pinned to a 40-character lowercase hex commit SHA followed by a trailing `# <tag>` comment (e.g. `actions/checkout@de0fac2e... # v6.0.2`). Tags are mutable — the action's maintainer (or an attacker with write access) can move them; a commit SHA cannot be silently rewritten. The tag comment preserves human-readable provenance. The rule applies uniformly to first-party (`actions/*`) and third-party actions, enforced by `scripts/lint-actions-pinning.sh` and the `lint-actions` CI job. Tested via `internal/ci/lint_actions_test.go` (fixture-based, mirrors the `internal/githook` shell-out pattern).

The concurrency cancellation *behavior* is a property of the GitHub-hosted runner and cannot be unit-tested locally; the Go tests prove the *declaration* is correct. One-time smoke test: push a branch, immediately push a second commit, and verify in the Actions UI that the first run transitions to "cancelled".

## Doc-flag freshness contract

The `doc-flags` CI job (STORY-DOCFLAGS-001) builds `mote` and runs `./mote check-doc-flags`. The check scans every doc file in scope for `mote <command> --<flag>` references and fails when any reference does not resolve against the live Cobra command tree. A `cmd/mote/cli_surface.go` walker introspects the in-process command tree directly — there is no JSON artifact and no help-text parsing, so the check is immune to layout drift in Cobra's help renderer.

**Scope.** README.md, AGENTS.md, CLAUDE.md, CODEX.md, GEMINI.md, and every `docs/*.md` except `docs/example-*-config.md` (those files are configuration samples, not flag examples). Override with `--paths a.md,b.md` for ad-hoc scans.

**Resolution.** For each `(command, flag)` reference: (1) accept if the resolved command lists the flag locally; (2) accept if the flag is a root-level persistent flag (`--no-color`, `--plain`, `--pretty`, `--help`, `--version`); (3) accept if the flag is in `scripts/removed-flags.txt` AND the reference is allowlisted (nearest H2 heading text OR the enclosing paragraph case-insensitively contains one of `changelog`, `removed`, `deprecated`, `historical`); (4) otherwise fail. The scanner does longest-prefix matching to disambiguate `mote add foo bar --type=task` (resolves to `add`) from `mote compliance export --format=oscal-cdef` (resolves to `compliance export`).

**Removed-flag manifest.** When a flag is renamed or retired from the live tree, add an entry to `scripts/removed-flags.txt` in the format `<command path> <--flag>` (one or two words for the command path; lines starting with `#` are comments). Without an entry, references to the gone flag fail as "unknown flag for command" instead of the more accurate "removed flag, not in allowlisted context".

**Per-reference suppression.** When a doc legitimately needs to mention a flag the check would otherwise reject — a future flag not yet implemented, a string-literal example, an asymmetric reference — prefix the line with the HTML comment `<!-- doc-flags: ignore-next -->`. The directive suppresses the next non-blank line; if that line opens a fenced code block, the entire block is suppressed. The marker is self-documenting (the tool name is in the directive) so a future reader can grep for it and understand the blast radius.
