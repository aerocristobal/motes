# Motes

An AI-native context and memory system. Knowledge is stored as atomic units ("motes") linked in two dimensions: **dependency links** for planning/execution ordering and **semantic links** for thematic memory connections.

Motes runs as a single native Go binary with zero external services. All data lives in `.memory/` as markdown files with YAML frontmatter — no database, no network for core operations.

## Install

```bash
go build -o mote ./cmd/mote
cp mote ~/.local/bin/   # or: make install
```

Requires Go 1.25+.

## Getting Started

New project? Run `mote init`. Coming from beads or MEMORY.md? Run `mote onboard` — it auto-detects and migrates your existing data. See [docs/onboarding.md](docs/onboarding.md) for the full guide.

## Quick Start

```bash
# Initialize a project
mote init

# Create a task
mote add --type=task --title="Implement auth" --tag=auth --body "JWT-based auth for API"

# Create a decision
mote add --type=decision --title="Use JWT over sessions" --tag=auth --body "Stateless, scales horizontally"

# Link them
mote link <decision-id> informed_by <task-id>

# Find available work
mote ls --ready

# Snooze a task until a target time, or stamp a due date
mote add --type=task --title="follow up" --defer="next monday"
mote update <task-id> --due=+2d
mote ls --overdue                   # past-due active tasks, sorted

# Plan hierarchical work
mote plan <task-id> --child "Design API" --child "Implement endpoints" --child "Write tests" --sequential

# Track progress
mote progress <task-id>

# Check off acceptance criteria
mote check <task-id> 1

# Get session context
mote prime
```

## Concepts

### Mote Types

| Type | Purpose |
|------|---------|
| `task` | Work items with status tracking and dependency ordering |
| `decision` | Architectural choices with rationale |
| `lesson` | Insights from failures, debugging, or experience |
| `context` | Background information for future sessions |
| `question` | Open questions needing resolution |
| `explore` | Investigation findings and research notes |
| `anchor` | Strata corpus references linking to external docs |
| `constellation` | Hub motes synthesizing a theme cluster |

Tasks may carry optional `execution_*` metadata (`execution_agent_type`, `execution_suggested_model`, `execution_reasoning_effort`, `execution_mode`, `execution_parallel_group`) to hint subagent dispatch shape — see [docs/agents-guide.md](docs/agents-guide.md#execution-metadata).

### Link Types

**Planning links** create execution order:

| Link | Effect |
|------|--------|
| `depends_on` | Source depends on target (inverse: `blocks`) |
| `blocks` | Source blocks target (inverse: `depends_on`) |

**Memory links** create semantic connections:

| Link | Effect |
|------|--------|
| `relates_to` | Symmetric — both motes get the link |
| `builds_on` | Directional with index reverse reference |
| `contradicts` | Symmetric — flags interference in scoring |
| `supersedes` | Auto-deprecates the target mote |
| `caused_by` | Directional — traces causality |
| `informed_by` | Directional — traces influence |

### Scoring

When you run `mote prime` or `mote context`, motes are scored by combining:

- **Base weight** (0.0-1.0, set at creation)
- **Edge bonus** (0.1-0.3 depending on link type)
- **Status penalty** (-0.5 for deprecated)
- **Recency decay** (1.0x within 7 days, down to 0.4x after 90 days)
- **Retrieval strength** (+0.03 per access, capped at 0.15)
- **Salience boost** (+0.2 for failure/revert/hotfix origins)
- **Tag specificity** (rare tags score higher)
- **Interference penalty** (-0.1 per active contradiction)

### Three Processing Modes

| Mode | Latency | LLM? | Operations |
|------|---------|------|------------|
| **Hot path** | < 2s | No | Scoring, traversal, contradiction flagging, strata search |
| **Warm path** | < 10s | In-session | Crystallization prompts, link suggestions |
| **Dream cycle** | 1-10min | Headless batches | Semantic analysis, link inference, constellation evolution |

The dream cycle works with multiple LLM backends — `claude-cli` (default), `openai` (Chat Completions), or `gemini` (Vertex AI ADC). Each stage (batch reasoning, reconciliation) is configured independently, so you can mix providers. See [docs/providers.md](docs/providers.md) for setup.

### Agent Integration

If you use Claude Code, the fastest install path is the bundled marketplace plugin: `/plugin marketplace add aerocristobal/motes` then `/plugin install mote@motes`. The plugin ships the four mote skills and the same lifecycle hooks `mote onboard` would write. When you subsequently run `mote onboard`, it detects the marketplace install and skips the Claude Code dotfile shims. See [docs/onboarding.md](docs/onboarding.md#preferred-install-via-plugin-marketplace-claude-code) for the full marketplace install flow.

Otherwise (or for Codex / Gemini CLI, which have no marketplace path yet), motes installs the same lifecycle workflow (session-start priming, per-prompt context, session-end flushing, mote skills) for three AI coding agents — they wire up automatically when `mote onboard` detects each tool's config directory:

| Agent | Config | Hooks file | Skills path | Reads instruction file |
|-------|--------|-----------|-------------|------------------------|
| Claude Code | `~/.claude/` (always) | `~/.claude/settings.json` | `~/.claude/skills/` | `CLAUDE.md` |
| OpenAI Codex | `~/.codex/` or `--codex` | `~/.codex/hooks.json` | `~/.agents/skills/` | `AGENTS.md` (per Codex spec) |
| Gemini CLI | `~/.gemini/` or `--gemini` | `~/.gemini/settings.json` | `~/.agents/skills/` | `GEMINI.md` (imports `@AGENTS.md`) |

[AGENTS.md](AGENTS.md) is the cross-agent working contract; agent-specific tooling notes live in [CLAUDE.md](CLAUDE.md), [CODEX.md](CODEX.md), and [GEMINI.md](GEMINI.md). Reference settings: [docs/example-settings-json.md](docs/example-settings-json.md), [docs/example-codex-config.md](docs/example-codex-config.md), [docs/example-gemini-config.md](docs/example-gemini-config.md).

When a project lists `doctor.instruction_docs.shared_sections` in `.memory/config.yaml`, `mote doctor` reconciles those H2 sections across the four agent docs so a change to (for example) `## Landing the Plane (Session Completion)` in `CLAUDE.md` is propagated verbatim into `AGENTS.md`, `CODEX.md`, and `GEMINI.md` by `mote doctor --fix`. See [docs/configuration.md](docs/configuration.md) for the config keys.

## CLI Reference

### Session Lifecycle

```bash
mote prime                  # Start: scored context for current work
mote session-end            # End: flush access counts, get suggestions
```

`mote prime` now includes a **"## Ready to start"** section at the top listing tasks with all blockers cleared (sorted by weight, capped at 5). This makes actionable work visible without a separate `mote ls --ready` call.

`mote prime` adapts its payload size to the host: when an `mcpServers.mote` entry is detected in `~/.claude/settings.json`, `~/.codex/settings.json`, or `~/.gemini/settings.json`, prime emits a brief ~75-token reminder; otherwise it emits the full ~2500-token payload. Pin the mode explicitly with `mote prime --mcp` or `mote prime --full`. See [docs/agents-guide.md §`mote prime` size budget](docs/agents-guide.md#mote-prime-size-budget).

`mote prime` also reads an optional `PRIME.md` prose preamble — checked in order at `.memory/PRIME.md`, `<workspace>/PRIME.md`, then `~/.motes/PRIME.md` — and inserts it above the data sections in both CLI and MCP modes. Tier failures fall through silently; `mote prime --debug` surfaces them. `mote prime --export` prints the baked-in default template to stdout for customization. See [docs/agents-guide.md §Customizing PRIME.md](docs/agents-guide.md#customizing-primemd).

### Creating Motes

```bash
mote add --type=<type> --title="Title" [--tag=<t>]... [--weight=0.5] [--origin=normal] [--body="text"]
mote add --type=task --title="Title" --accept "criterion A" --accept "criterion B" --size=m --parent=<id>
```

Body can come from `--body`, stdin (`--body -` or pipe), or an editor (default).

Origins: `normal`, `failure`, `revert`, `hotfix`, `discovery`

For trivial one-session tasks, record them in a single command:

```bash
mote done "Fix typo in README" --tag=docs
```

`mote done` creates a task and immediately marks it completed — no follow-up `update` needed. Use it for quick fixes where tracking is for history only.

Attach external references with `--ref provider:id[:url]` (e.g., `--ref github:42:https://github.com/org/repo/issues/42`). Ref IDs are indexed for BM25 search.

Beyond tasks, capture knowledge as it happens: `lesson` for debugging insights, `explore` for research findings, `decision` for architectural choices. Link them into the graph with `mote link`. See [docs/maintenance.md](docs/maintenance.md#knowledge-capture) for guidance.

Quick capture without opening an editor:

```bash
mote quick "your thought here"
```

### Querying

```bash
mote ls                             # All active motes
mote ls --type=task --status=active # Filtered
mote ls --ready                     # Tasks with no unfinished blockers
mote ls --stale                     # Motes not accessed in 90+ days
mote ls --json                      # Machine-readable JSON output
mote pulse                          # Active tasks sorted by weight
mote show <id>                      # Full detail with resolved links
mote search <query>                 # Full-text BM25 search (supports --type, --tag, --status filters)
mote context <topic>                # Scored context via seed selection + BFS
mote context --planning <id>        # Dependency chain view
```

Most query commands accept `--json` for machine-readable output (ls, show, pulse, search, stats, tags, dream --review).

### Updating

```bash
mote update <id> --status=completed
mote update <id> --title="New title" --weight=0.8
mote update <id> --add-tag=newtag --add-tag=another
```

When `--status=completed` is set, the command prints additional context:

- **Unblocked tasks** — tasks that had `depends_on` this mote and are now ready
- **Related active tasks** — active tasks with overlapping tags (up to 3 suggestions)
- **Epic wrap-up prompt** — if the completed task has child tasks, a `mote crystallize` suggestion

### Hierarchical Planning

```bash
mote plan <parent-id> --child "Step 1" --child "Step 2" [--sequential]
mote progress <parent-id>                     # Completion tracking with acceptance criteria
mote check <id> [index]                       # Mark acceptance criterion met (1-indexed)
mote check <id> --all                         # Mark all criteria met
```

The `--sequential` flag auto-chains children with `depends_on` links so each step blocks the next.

### Linking

```bash
mote link <source> <type> <target>
mote unlink <source> <type> <target>
```

### Strata (Reference Knowledge)

Ingest external documents for BM25 search without creating motes:

```bash
mote strata add ./docs/*.md --corpus=project-docs
mote strata query "authentication patterns"
mote strata query "error handling" --corpus=project-docs --top-k=10
mote strata ls
mote strata update project-docs     # Re-index changed files
mote strata stats
```

Supported file types: `.md`, `.txt`, `.go`, `.py`, `.js`, `.ts`, `.rs`, `.sh`, `.rb`, `.java`, `.c`, `.cpp`, `.h`, `.css`, `.html`, `.yaml`, `.yml`, `.json`, `.toml`, `.xml`

Chunking strategies: `heading-aware` (markdown/text), `function-level` (code), `sliding-window` (fallback).

### Dream Cycle (Automated Maintenance)

The dream cycle runs headless LLM analysis over your knowledge graph:

```bash
mote dream                  # Run full cycle
mote dream --dry-run        # Preview what would be analyzed
mote dream --review         # Interactive review of pending visions
mote dream --stats          # Auto-applied vision feedback statistics
mote dream --quality        # Cross-project quality time-series from global ledger
mote dream --quality --lens # Per-lens vision breakdown in quality output
mote dream --audit 20       # Blind-judge verdicts to measure model quality
mote dream --shadow M       # Ask a challenger model too; applies nothing
mote model pull             # Download the built-in local model (see docs/providers.md)
mote dream --compare        # A/B comparison of self-consistency voting configs
```

It detects: missing links, contradictions, stale motes, overloaded tags, compression candidates, constellation evolution, co-access patterns, and summarization clusters.

The cycle produces draft visions (from Sonnet batches) which are reconciled by Opus into finalized visions in `visions.jsonl`. Review finalized visions with `--review` and accept, edit, reject, or defer each one. See [docs/maintenance.md](docs/maintenance.md) for the full workflow and vision type reference.

**Self-consistency voting:** Set `batching.self_consistency_runs: 3` in `.memory/config.yaml` to invoke each batch 3 times and keep only majority-agreed visions. This reduces hallucinated suggestions at the cost of additional LLM calls. The agreement fraction feeds into confidence scoring. Disabled by default (`1`).

**Lens mode** is an alternative to self-consistency runs: instead of invoking the same prompt N times, each run applies a distinct mental model lens (`structural`, `survivorship_bias`, `feedback_loops`, `confirmation_bias`, `inversion`, `probabilistic`, `first_principles`, `opportunity_cost`, `occams_razor`). All findings are preserved as a tagged union; visions that two or more lenses independently flag gain `CrossLensAgreement`, a stronger confidence signal than voting. Enable with `batching.lens_mode.enabled: true` and `batching.lens_mode.lenses: [...]`. Lens mode and self-consistency runs are mutually exclusive.

### Import/Export

```bash
mote export                                           # Export all motes as JSONL
mote export --type=task --tag=auth --status=completed  # Filtered export
mote export --output=backup.jsonl                      # Write to file
mote import backup.jsonl                               # Import with content-hash dedup
mote import backup.jsonl --dry-run                     # Preview without writing
```

### Soft Delete

```bash
mote delete <id>            # Soft-delete (moves to .memory/trash/)
mote trash list             # Show trashed motes
mote trash restore <id>     # Restore a trashed mote
mote trash purge            # Permanently remove trashed motes
```

### Feedback

```bash
mote feedback <id> useful      # Mark a mote as useful (boosts retrieval strength)
mote feedback <id> irrelevant  # Mark as irrelevant (reduces scoring)
```

### Maintenance

```bash
mote doctor                          # Graph integrity: broken links, orphans, cycles, stale, bloat — and (when configured) instruction-doc reconciliation across CLAUDE.md / AGENTS.md / CODEX.md / GEMINI.md
mote doctor --cross-project          # Also validate cross-project references across sibling projects
mote doctor --verbose                # Per-section status lines for the instruction-doc reconciliation check
mote doctor --fix                    # Repair mote-managed git-hook drift and instruction-doc divergence in place
mote doctor --strict                 # Also exit 1 on advisory findings (stale, isolated, overloaded tags, bloat, ...); default exit 1 only for integrity errors
mote doctor --json                   # Findings as JSON (doctor.report.v1): severity, category, mote_id, detail, plus counts
mote clean-links                     # Remove dead link references from frontmatter
mote clean-links --global --dry-run  # Preview which global refs would be stripped
mote stats                  # Health dashboard
mote stats --decay-preview  # Show recency decay impact
mote tags audit             # Tag health analysis
mote index rebuild          # Rebuild edge index from frontmatter
mote constellation list     # Tag frequency overview
mote crystallize <id>       # Convert completed work to permanent knowledge
mote promote <id>           # Copy mote to global ~/.claude/memory/
```

For guidance on when to run each command and a suggested maintenance schedule, see [docs/maintenance.md](docs/maintenance.md).

### Onboarding & Migration

```bash
mote onboard                        # Auto-detect and migrate beads/MEMORY.md
mote onboard --global               # Set up global cross-project memory
mote onboard --dry-run              # Preview without writing
mote onboard --codex                # Also install Codex hooks (~/.codex/hooks.json) and skills at ~/.agents/skills/
mote onboard --gemini               # Also install Gemini CLI settings (~/.gemini/settings.json with hooks + context.fileName) and skills at ~/.agents/skills/
mote migrate MEMORY.md              # Convert flat markdown to motes
mote migrate MEMORY.md --dry-run    # Preview without writing
mote githooks install               # Install per-project git hooks (post-checkout, pre-commit) from binary-embedded templates
mote githooks install --dry-run     # Preview hook actions without writing
mote githooks install --force       # Overwrite user-authored hooks lacking the mote sentinel
mote doctor --fix                   # Repair drifted mote-managed git hooks in place
```

`mote onboard` always installs Claude Code integration (`~/.claude/settings.json` hooks, `~/.claude/skills/`) and (when run inside a git working tree) the per-project git hooks shipped with the binary. The Codex and Gemini CLI flags are auto-enabled when `~/.codex/` or `~/.gemini/` already exist, so existing users of those tools don't need to pass the flag. See [CODEX.md](CODEX.md), [GEMINI.md](GEMINI.md), [docs/example-codex-config.md](docs/example-codex-config.md), and [docs/example-gemini-config.md](docs/example-gemini-config.md) for the wired-up settings.

## Storage Layout

```
.memory/
├── nodes/*.md              # One mote per file (YAML frontmatter + markdown body)
├── index.jsonl             # Edge index (rebuilt from motes, self-healing)
├── config.yaml             # All scoring, priming, dream, strata config
├── constellations.jsonl    # Constellation cluster records
├── .access_batch.jsonl     # Batched access updates (flushed every turn by the Stop hook)
├── .session_ledger.jsonl   # Reads applied this session (consumed by `mote session-end`)
├── trash/                 # Soft-deleted motes (restorable)
├── dream/
│   ├── log.jsonl               # Dream run history
│   ├── visions.jsonl           # Pending visions from dream analysis
│   ├── visions_draft.jsonl     # Raw Sonnet batch output (pre-reconciliation)
│   ├── scan_state.json         # Content-hash cache for incremental prescanning
│   └── auto_applied.jsonl      # Auto-applied dream visions log
└── strata/<corpus>/
    ├── manifest.json       # Source paths, hashes, chunk count
    ├── chunks.jsonl        # Chunked document content
    └── bm25.json           # BM25 search index
```

Knowledge types (`decision`, `lesson`, `explore`, `context`, `question`) are stored globally in `~/.claude/memory/nodes/` by default and shared across all projects. Cross-project dream quality metrics are recorded at `~/.claude/memory/dream_quality.jsonl`.

### Mote File Format

```yaml
---
id: myproject-t1abc2def
type: task
status: active
title: Implement user authentication
tags: [auth, api, security]
weight: 0.7
origin: normal
size: l
created_at: 2026-03-01T10:00:00Z
depends_on: [myproject-t1xyz9876]
parent: myproject-t0parent1
acceptance:
  - Login endpoint returns signed JWT
  - Middleware validates token on protected routes
  - Refresh token rotation
acceptance_met: [false, false, false]
external_refs:
  - provider: github
    id: "42"
    url: https://github.com/org/repo/issues/42
---
JWT-based authentication for the REST API.
```

## Configuration

All configuration lives in `.memory/config.yaml`. See [docs/configuration.md](docs/configuration.md) for the full reference with sample configurations.

`mote init` generates a config with sensible defaults. Every field is optional — missing values fall back to defaults.

## Version History

See [docs/version-history.md](docs/version-history.md) for the full release history. The head of that list is the canonical user-facing version statement and is CI-enforced equal to `internal/version.Value` by `scripts/check-versions.sh`.

## Design Principles

- **Files are the database.** Markdown files with YAML frontmatter. No SQLite, no network services.
- **Atomic writes everywhere.** All file writes use write-to-temp-then-rename for POSIX atomicity.
- **Edge index is a cache.** Derived from mote frontmatter, self-healing via `mote index rebuild`.
- **Reads never write.** Access counts are batched in `.access_batch.jsonl` and flushed at session-end.
- **No embeddings.** Search uses BM25 (~150 LOC). No vector database, no API calls for retrieval.
- **LLM is optional and pluggable.** Only the dream cycle requires an external LLM. The `Invoker` interface dispatches to Anthropic Claude (via the `claude` CLI), OpenAI Chat Completions (HTTP), or Google Gemini on Vertex AI (HTTP + ADC). All other operations are pure computation.

## Dependencies

| Package | Purpose |
|---------|---------|
| `github.com/spf13/cobra` | CLI framework |
| `gopkg.in/yaml.v3` | YAML frontmatter parsing |

Everything else is Go stdlib.

## Development

```bash
make build         # Build binary
make test          # Run all tests
make vet           # Static analysis
make install-hooks # Wire .githooks/pre-commit via core.hooksPath (Go fmt + new-violation lint on staged files)
make install       # Build, wire hooks, and copy binary to ~/.local/bin/
make clean         # Remove binary
```

After cloning, run `make install-hooks` (or `make install`) to wire the staged-only Go pre-commit hook. See [docs/LINTING.md](docs/LINTING.md) for the `--new-from-rev=HEAD` model and how to inspect the baseline.

`make test` delegates to `bash scripts/test.sh`, the canonical test invocation. The wrapper reads `.test-skip` at the repo root (each entry must carry a `# mote-<id>` rationale or the wrapper exits 2 before `go test` runs), applies a 5-minute default timeout (override with `TEST_TIMEOUT=10m`), and maps `TEST_VERBOSE=1` to `go test -v`, `TEST_RUN=TestX` to `-run TestX`, and `TEST_RACE=1` to `-race` (needs cgo; CI runs it in the `test-race` job). After the run completes, it lists real tests via `go test -list` and prints `WARNING: .test-skip entry <name> matched 0 tests` on stderr for stale entries without changing the exit code. Use the wrapper directly (`bash scripts/test.sh` or `TEST_RUN=TestScoreEngine bash scripts/test.sh`) so the skip list and timeout match CI.

## Performance Benchmarks

Benchmarks cover the hot paths: scoring, graph traversal, seed selection, mote create/update, list at scale, ready-filter, and index rebuild.

```bash
# Run benchmarks and save results
bash bench/run.sh

# Compare against the committed baseline
bash bench/compare.sh bench/baseline.txt bench/run_<timestamp>.txt

# Install benchstat for richer statistical comparison
go install golang.org/x/perf/cmd/benchstat@latest
```

`bench/baseline.txt` is the committed baseline for the current version. After significant changes, update it:

```bash
bash bench/run.sh
cp bench/run_<timestamp>.txt bench/baseline.txt
```

The benchmarks run at multiple scales (50, 100, 500 motes) to surface O(n) regressions that only appear under realistic graph sizes.

## License

This project is licensed under the [MIT License](LICENSE).
