# Agents Guide — Extended Notes for AI Coding Agents

The short version of working agreements lives in `AGENTS.md` (top-level) — that file is loaded into the model context at every session, so it's deliberately tight. This guide is the longer-form companion: background, common pitfalls, the "agent-native" principle, and pointers to agent-specific files.

Read `AGENTS.md` first. Read this when you need more context than the prompt-budget version provides.

---

## What is motes?

Motes is an AI-native context and memory system written in Go. Knowledge is stored as atomic units ("motes") — markdown files with YAML frontmatter under `.memory/nodes/` — linked in two dimensions:

- **Dependency links** (`depends_on`, `blocks`) for planning and execution ordering.
- **Semantic links** (`relates_to`, `builds_on`, `contradicts`, `supersedes`, `caused_by`, `informed_by`) for thematic memory.
- **Provenance links** (`discovered_from`) — when working on mote A you discover a follow-up bug or task B, run `mote link B discovered_from A`. The link is directional and *non-blocking*: B stays ready even while A is still in flight, and A's frontmatter is untouched (the reverse `discovered_ref` lives in the index, surfaced by `mote show A` and `mote context A`).

There is no database. There is no network for core operations. The CLI is `mote`, a single Go binary.

For a 60-second tour, read the [README.md "Concepts" section](../README.md#concepts).

---

## Common Pitfalls

### "Where do I put this?"

The layout table in `AGENTS.md` covers most cases. Beyond that:

| Symptom | Probable cause |
|---|---|
| Adding to `internal/core/` makes you nervous | `core` is foundational. New feature code usually belongs in a feature package (`scoring`, `strata`, `dream`) and pulls from `core`, not the other way around. |
| You're tempted to share state across packages via globals | Don't. Pass it as a struct field or function arg. |
| You want to add a new top-level command that "feels different" | Look at how the existing `cmd_*.go` files share helpers (`mustFindRoot`, `formatCost`). Match their shape. |

When in doubt, **open a `decision` mote** explaining the choice. It costs nothing now and is the system's only durable record of "why is this here?".

### "The test passes locally but I'm not sure it's testing the right thing"

- Tests use real filesystem state via `t.TempDir()`. Don't mock the filesystem.
- HTTP-based invokers (OpenAI, Gemini) use `httptest.NewServer` with a tighter retry policy injected for speed — see `internal/dream/openai_invoker_test.go` for the pattern.
- Tests that need external CLIs (`gcloud`, `claude`) skip with a clear message rather than failing on dev machines without them. See `internal/dream/gemini_invoker_test.go`.
- The `_test.go` files are the closest thing to API documentation. When in doubt, run them and read the assertions.

### "I'm tempted to add a YAML library / a new dependency / a config-file format"

Don't. The project's distribution model is "single static binary, zero config." The current dependency set (`cobra`, `yaml.v3`) was hard-fought; any addition needs justification in a `decision` mote linked from your task mote.

### "Comments in `config.yaml` keep disappearing"

`SaveConfig` writes through the `yaml.v3` Node API (`internal/core/config_yaml.go`). The struct→YAML round-trip strips comments; the Node tree preserves them. If you add a new user-facing field that should have a comment in the generated `config.yaml`, add a `HeadComment` decoration in `buildConfigNode`.

### "The stop hook seems slow / hung"

`mote session-end --hook` only flushes pending access reads (`.access_batch.jsonl`) and prints `{}`; it should finish in well under 50 ms. If it hangs, look for a stuck process holding `.memory/.batch.lock`. The heavy routine (session summary mote, co-access linking, concept enrichment, strata re-ingest, edge-index rebuild) runs when you invoke `mote session-end` explicitly or when the `SessionEnd` hook starts it in the background with `mote session-end --detach` (output in `.memory/.session_end.log`), and on a project with thousands of motes it can take minutes. It works from `.memory/.session_ledger.jsonl`, which each per-turn flush appends to.

### "I just made a multi-file edit and one file's tabs are gone"

`sed -i` and other line-based tools sometimes mangle Go's tab indentation. Run `gofmt -w <file>` after any sed-driven multi-line edit. The CI vet check will catch it but it's faster to fix locally.

### "I can't find the `MEMORY.md` index file"

Each agent installation has its own memory index:
- Project memory (this project's auto-memory): `~/.claude/projects/<encoded-cwd>/memory/MEMORY.md`
- Cross-project memory (motes' global layer): `~/.claude/memory/`
- Project mote storage: `<project>/.memory/`

`mote prime` surfaces the relevant subset; you rarely need to `cat` these directly.

---

## Agent-Native Principle

**Any action a human can take with motes, an agent can also take.** The CLI surface is intentionally complete:

- Every command supports `--json` for machine-readable output (where output structure matters)
- All state lives in plain text under `.memory/` so agents can `cat`/`grep` directly when needed
- No interactive-only operations — every flow has a non-interactive path (`--from=fresh`, `--dry-run`, `--quiet`, etc.)
- Hooks (`mote prime --hook`, `mote prompt-context`, `mote session-end --hook`) emit JSON on stdout (`session-end --hook` and `session-end --detach` always emit `{}`)

If you find yourself unable to do something programmatically that's possible interactively, **that's a bug**. File a task mote.

---

## Empty-state contract (`--ready` / `--claim`)

Autonomous agents poll the workspace in a loop, waiting for claimable work. The CLI guarantees a stable contract so a polling shell loop can tell a quiet workspace apart from a real failure without parsing stderr:

| Command | Outcome | Exit code | Stdout |
|---|---|---|---|
| `mote ls --ready --json` | Nothing claimable (empty, all in flight, all blocked) | **0** | exactly `{"motes":[]}` |
| `mote ls --ready --json` | One or more ready motes | **0** | `{"motes":[ … ]}` (object wraps array) |
| `mote update <id> --claim` | Success | **0** | success line / JSON envelope |
| `mote update <id> --claim` | Lost the race (mote already claimed) | **2** | `{"claimed":false, …}` if `--json` |
| `mote update <id> --claim` | Other failure (bad ID, missing `MOTE_AGENT_ID`, blockers unfinished, terminal status) | **1** | stderr error |
| Any command | Unknown flag, malformed args | **non-zero** | (no JSON envelope) |

The exit-code split between **1** (real error) and **2** (contention) lets a shell script retry on contention while bailing on real errors:

```bash
while ! id=$(mote ls --ready --json | jq -er '.motes[0].id'); do sleep 30; done
if ! mote update "$id" --claim; then
  case $? in
    2) continue ;;   # someone else got it first — just keep polling
    *) exit 1 ;;     # real error — bail
  esac
fi
```

Two intentional details to be aware of:

- **JSON shape is `{"motes":[…]}`, not a bare `[…]`.** This is different from `bd ready --json` (beads), which emits a top-level array. Both shapes round-trip cleanly through `jq`. Do not change this without coordinating with consumers; a `--bare-array` mode could be added in a follow-up if needed.
- **`ls --ready` is design-robust against index drift.** It does not consult `.memory/index.jsonl`; it scans `nodes/` directly. A corrupt or out-of-date index does not break the polling loop. Malformed node files print a `warning: skipping <file>` line to stderr and are excluded from the result — they do not cause a non-zero exit. Use `mote doctor` to surface workspace inconsistencies; use `mote dream` (or `mote prime` on session start) to rebuild the index.

The Go test suite codifies this contract — see `cmd/mote/cmd_ls_empty_state_test.go`, `cmd/mote/cmd_ls_polling_test.go`, `cmd/mote/cmd_update_claim_test.go`, and `cmd/mote/cmd_update_claim_contract_test.go`. The Gherkin specification lives at `features/cli/empty-state-contract.feature` (living documentation).

### Choosing between two ready motes (`--explain`)

When `mote ls --ready` returns multiple candidates, `--explain` adds a per-mote justification block so the agent can pick without follow-up `mote show` calls. It is only valid alongside `--ready` — `mote ls --explain` without `--ready` exits **2** with `--explain requires --ready` on stderr.

The block carries three lines under each mote: `ready because:` (cleared-blocker history), `parent epic:` (parent id + status — flagged `CLOSED — completed` when the parent is closed), and `freshness:` (`Nd (fresh)`, `Nd (stale — not touched in 14d)`, or `never accessed`). The stale threshold is 14 days, sized to one fortnightly sprint.

```
$ mote ls --ready --explain
ID                        TYPE            STATUS        WEIGHT    TITLE
--------------------------------------------------------------------------------
motes-Abc123              task            active        0.85      Implement OAuth refresh flow
  ready because: 2 of 2 blocking deps closed (motes-Blk1 3d ago, motes-Blk2 21d ago)
  parent epic: motes-EpicAuth (in_progress)
  freshness: 2d (fresh)
```

In `--json` mode the same content lives under each entry's `ready_explanation` object; see `docs/JSON_SCHEMA.md §4.1`. Plain mode (`--ready --explain --plain`) preserves the same three lines, two-space-indented under the mote row, with no ANSI escapes.

---

## Show density (`mote show --short` / default / `--long`)

`mote show` has three text modes and three JSON shapes, each tuned for a different consumer.

| Mode | Use when | Stdout | Side effect |
|---|---|---|---|
| **default** | Inspecting one mote in detail | ~15-section rich text | Appends an access-batch entry (counts as a read) |
| `--short` | Iterating across many motes in a loop | One line: `<icon> <id> <weight> [<type>] <title>` | **None.** Loop-pure — does NOT increment `access_count`, so scanning 30 ready motes won't skew weight decay |
| `--long` | Debugging weight decay, prime injection, or deprecation chains | Default output + an `--- internal state ---` section (last_prime_at, audit_log entry count for this mote, promoted_to, strata_corpus, deprecated_by, status_changed_at, deprecation_chain) | Appends an access-batch entry |
| `--short --json` | Loop with JSON parsing | Exactly five keys: `id, status, type, weight, title` | None |
| `--long --json` | Forensic JSON; strict superset of `--json` | Every default-`--json` key plus `last_prime_at, audit_log_path, audit_log_entries_count, promoted_to, strata_corpus, deprecated_by, status_changed_at, deprecation_chain` | Appends an access-batch entry |
| `--short --long` | (rejected) | empty | Exits 1; stderr `--short and --long are mutually exclusive`. No mote read, no access-batch append |

**Status icons.** `--short` prefixes each line with a one-character lifecycle glyph: `○` active, `◐` in_progress, `✓` completed, `●` archived, `❄` deprecated. Set `NO_UNICODE=1` or pass `--ascii` to swap to the ASCII fallback (`o p x . -`).

**Default-mode byte-stability.** The default output is covered by a golden-file snapshot test (`cmd/mote/testdata/show_default.golden`) so renderer changes that drift the output produce a CI failure rather than a silent regression. Regenerate with `UPDATE_GOLDEN=1 go test ./cmd/mote/ -run TestShow_DefaultOutput_ByteStableAgainstSnapshot`.

**Loop pattern (the design driver):**

```bash
# 30 ready motes in 30 lines (was: 30 ready motes in ~600 lines of default output)
for id in $(mote ls --ready --json | jq -r '.motes[].id'); do
  mote show "$id" --short
done
```

The Go test suite codifies these modes — see `cmd/mote/cmd_show_short_test.go`, `cmd/mote/cmd_show_long_test.go`, `cmd/mote/cmd_show_flags_test.go`, `cmd/mote/cmd_show_snapshot_test.go`, and `internal/format/icon_test.go`. The Gherkin specification lives at `features/agent_context/show_density.feature`.

---

## Memory verbs (`remember` / `memories` / `recall` / `forget`)

For short durable rules — "always run tests with -race", "auth uses JWT not sessions" — use the memory verbs instead of `mote add --type=lesson`:

| Verb | Purpose |
|---|---|
| `mote remember "<text>" [--key K] [--force] [--no-clobber] [--json]` | Save a memory. Key auto-derived from text via slugify if `--key` omitted. |
| `mote memories [substring] [--json]` | List all memories, optionally filtered (case-insensitive, matches key OR body). Sorted ascending by key. |
| `mote recall <key>` | Print one memory's body. Exits 2 if not found. |
| `mote forget <key>` | Delete a memory. Exits 2 if not found. Writes a `memory.delete` audit entry. |

Memories surface automatically in every `mote prime` output under a `## Persistent memories` heading positioned **before** every other section, so they survive bottom-up truncation by agent hosts. Use `mote prime --memories-only` in compact hook contexts to skip every other section.

### Memories vs lessons (when to use which)

**Memories** are flat key/body pairs stored at `.memory/memory.json`. They are **outside** the mote graph: no scoring, no edges, no contradiction detection, no concept index, no global promotion. They exist to seed `mote prime` output with terse rules.

**Lessons** (`mote add --type=lesson`) are full motes in the graph: they have weight, decay, can be linked with `[[wikilinks]]`, participate in dream cycles, get suggested via `mote search`, and can be promoted across projects. Use lessons for narrative knowledge with context and relationships.

A useful split: if the next session needs to **see it on every prime**, it's a memory. If the next session needs to **find it by topic**, it's a lesson.

### Auto-slugification rules

When no `--key` is given, `mote remember` derives one from the body:

- ASCII letters (lowercased) and digits are preserved.
- Whitespace and punctuation collapse to a single hyphen.
- Non-ASCII characters are dropped (no Unicode normalization).
- Runs of hyphens collapse to one; leading/trailing hyphens are trimmed.
- Truncated to 50 characters.
- On collision, a `-2`, `-3`, … suffix is appended.

`"always run tests with -race flag"` → `always-run-tests-with-race-flag`.

### Defaults and flags

- **Duplicate `--key` overwrites by default** (verb-as-intent: `remember` means "make this true now"). Pass `--no-clobber` to fail instead.
- **Empty or whitespace-only bodies are rejected** (`mote remember ""` exits non-zero).
- **Body length is capped at 1000 bytes** — longer durable notes belong in `mote add --type=lesson`.
- **Security scan parity with `mote add`**: bodies are scanned for credentials and private keys before persistence. Hits block the write; `--force` bypasses and is recorded in the audit log as `security_override`.
- **Exit codes**: `0` success, `1` real error, `2` "memory not found" (mirrors `mote update --claim`'s contention exit). The split lets a polling shell distinguish a missing key from an I/O failure.

### Export and import round-trip

`mote export` now emits a **JSON envelope**:

```json
{
  "motes":    [ { …mote… }, … ],
  "memories": [ { "key": "…", "body": "…", "created_at": "…", "updated_at": "…" }, … ]
}
```

This is a breaking change from the prior JSONL stream. `mote import` accepts both shapes — envelope inputs round-trip memories too; legacy JSONL inputs import motes only.

---

## `mote prime` size budget

`mote prime` emits one of two payload sizes, chosen automatically by detecting whether an MCP server for motes is wired up in your agent host's configuration. The detection lets the same `mote prime` command serve both worlds without requiring a flag at the call site:

| Mode | Token budget | When |
|---|---|---|
| `mcp` | ≤ **75** tokens | An `mcpServers.mote` key exists in `~/.claude/settings.json`, `~/.codex/settings.json`, or `~/.gemini/settings.json` |
| `cli` | ≤ **2500** tokens | No MCP server detected (the default today) |

The MCP-mode payload is brief by design: it carries the truncation directive, persistent memories, and a single line pointing the agent at the MCP tools (`mote_ls`, `mote_search`, `mote_show`) for detail on demand. The CLI-mode payload is the full output you see today — ready tasks, active work, decisions, lessons, prior explorations, strata, and code context.

### Explicit overrides

Two flags pin the mode regardless of detection:

- `mote prime --mcp` — force the brief MCP-mode payload (useful when you know your host is MCP-aware but settings aren't readable, or for one-off testing).
- `mote prime --full` — force the full CLI-mode payload (useful when an MCP server is wired but you want the prose payload anyway).

`--mcp` and `--full` are mutually exclusive; combining them exits non-zero with no partial output. `--memories-only` composes with both — it always emits just the memories block, but the JSON envelope still records the resolved `mode` and `mode_source` so a downstream parser can see what was asked for.

Precedence: `--memories-only` (highest) > explicit `--mcp`/`--full` > auto-detection > default-CLI.

### Mode vs density

This axis is independent of `--mode startup|resume|compact`:

- `--mode` controls density of mote **body content** (snippets, length).
- `--mcp`/`--full` controls whether the **full payload is emitted at all**.

The two compose: `mote prime --mode=compact --full` keeps the existing compact-mode behavior; `mote prime --mode=startup --mcp` emits the brief payload regardless of `--mode`.

### Detection robustness

Detection failures are silent by default (the same policy as STORY-BR-23-4): missing settings files, malformed JSON, and unexpected shapes all fall through to CLI mode without writing to stderr. Pass `--debug` (or set `MOTE_DEBUG=1`) to surface a one-line warning naming the path that failed to parse.

The JSON form of `mote prime` adds two new top-level fields to the envelope:

```json
{
  "mode": "cli" | "mcp",
  "mode_source": "auto" | "flag",
  "truncation_notice": "[mote prime] …",
  …existing fields…
}
```

Both are `omitempty`-encoded so consumers parsing the legacy shape continue to work.

### Why this exists

The `~/.claude/settings.json` schema is owned by Anthropic, not by mote — if upstream restructures `mcpServers`, detection silently breaks. The `--mcp`/`--full` overrides are the durable escape hatch: an agent that knows it is MCP-aware can pass `--mcp` and bypass detection entirely. When the mote MCP wrapper ships, its hook command will pass `--mcp` directly rather than rely on detection.

The Gherkin specification lives at `features/session/adaptive_prime.feature` (living documentation, no Cucumber runner). The Go tests live at `internal/prime/*_test.go` and `cmd/mote/cmd_prime_adaptive_test.go`.

---

## Customizing `mote prime` with `PRIME.md`

`mote prime` accepts an optional **prose preamble** loaded from a `PRIME.md` file. The preamble is emitted verbatim between the truncation directive and the data sections (persistent memories, ready tasks, active work, decisions, lessons, ...) so every agent that runs in your project sees your project-specific operating rules at session start — without forking the `mote` binary and without each agent's user having to install a dotfile.

### Three-tier resolution

`mote prime` looks for `PRIME.md` at three locations, in priority order. The first file that exists wins; lower tiers do not contribute:

| Tier | Path | Use for |
|---|---|---|
| 1 | `./.memory/PRIME.md` | Per-developer rules (gitignore by convention) |
| 2 | `<workspace>/PRIME.md` | Per-project rules committed alongside source |
| 3 | `~/.motes/PRIME.md` | Per-user rules that apply in every project you open |

The workspace root is the parent directory of `.memory/` (same root used by every other `mote` subcommand). Tier 3 mirrors the `~/.motes/` global-layer convention used elsewhere in motes.

### Seeding from a template

`mote prime --export` writes a hand-crafted starter template to stdout. It emits **only** the template — no truncation directive, no live data sections — so the output can be piped directly to any of the three tiers:

```bash
mote prime --export > .memory/PRIME.md     # tier 1 (per-developer)
mote prime --export > PRIME.md             # tier 2 (per-project)
mote prime --export > ~/.motes/PRIME.md    # tier 3 (per-user)
```

When run interactively (stdout is a TTY), `--export` prints a one-line hint on stderr suggesting the redirect form so an interactive user doesn't end up staring at template output wondering what just happened. The hint is suppressed when stdout is piped.

### Conventions and limits

- **Encoding.** Files are read as UTF-8. A leading byte-order mark is stripped if present. Invalid UTF-8 is treated as a read failure and falls through to the next tier (see "Fall-through" below).
- **Size cap.** Files larger than **16 KiB** are truncated to that size and a footer marker (`\n[PRIME.md truncated at 16384 bytes — see <path>]`) is appended. The cap exists because PRIME.md is rendered into the prime body, which is itself bounded by the agent host's preview budget.
- **Gitignore by convention.** Tier 1 (`./.memory/PRIME.md`) is documented as per-developer and should be in `.gitignore` if you don't want to share it. `mote init` does not modify `.gitignore` today; add the entry yourself if your team's conventions need it.
- **MCP-mode composition.** PRIME.md content also surfaces in MCP-mode payloads (between the directive and the memories block). A large preamble may push the payload past `MCP_MODE_TOKEN_BUDGET` (75 tokens) — keep MCP-mode-relevant rules concise.
- **--memories-only bypass.** `mote prime --memories-only` ignores PRIME.md entirely (Sprint 1 contract preserved). Use it from hooks that only need the persistent-memories block.
- **--export bypass.** `mote prime --export` is also bypassed — it always emits the static template, never live PRIME.md content.

### Fall-through behaviour

A tier that exists but cannot be read (permission denied, broken symlink, invalid UTF-8) falls through to the next tier silently under default behaviour. This matches the Sprint 1 silent-failure policy: `mote prime` is wired into hooks that gate session start, and a misconfigured PRIME.md should never block the session.

Pass `--debug` (or set `MOTE_DEBUG=1`) to surface a one-line warning naming each skipped path and the failure reason. The warning lands on stderr; stdout still carries the resolved payload (from whichever tier succeeded, or the baked-in default with no preamble).

### JSON shape

The JSON form of `mote prime` gains an additional top-level field:

```json
{
  "mode": "cli" | "mcp",
  "mode_source": "auto" | "flag",
  "truncation_notice": "[mote prime] …",
  "prose_section": "<PRIME.md content, when resolved>",
  …existing fields…
}
```

`prose_section` is `omitempty`-encoded — when no override resolves, the field is dropped from the envelope so consumers parsing the pre-story shape continue to work.

### Why this exists

Forking `mote` to bake in project rules is heavy-handed; checking everything into `CLAUDE.md` and hoping the agent reads it is unreliable. PRIME.md gives projects (and individual users) a deliberate, version-controlled mechanism to teach agents the rules they need from session start. The three tiers map cleanly to three social structures: my own machine, our shared repo, every project I open.

The Gherkin specification lives at `features/session/prime_override.feature` (living documentation). The Go tests live at `internal/prime/override_test.go`, `cmd/mote/cmd_prime_override_test.go`, and `cmd/mote/cmd_prime_export_test.go`.

---

## Execution metadata

Tasks can carry optional structured hints that tell an orchestrator how to dispatch a subagent — without the orchestrator having to parse free-form prose. These are *hints*, not contracts: an orchestrator may ignore them, and `mote` does not itself launch anything. The hints exist because a running subagent cannot change its own model or reasoning effort after launch, so the orchestrator's first read decides everything.

| Field | Type | Values | Purpose |
|---|---|---|---|
| `execution_agent_type` | free-form (alnum + `._-`, ≤256) | e.g. `mote-subagent` | Which subagent persona / role to spawn |
| `execution_suggested_model` | free-form | e.g. `haiku`, `claude-sonnet-5` | Which model the subagent should run; orchestrator interprets the token |
| `execution_reasoning_effort` | enum | `low` \| `medium` \| `high` | Reasoning budget for the subagent |
| `execution_mode` | enum | `local` \| `delegated` \| `parallel` | Dispatch shape (in-process, delegated to a child agent, or one of many parallel siblings) |
| `execution_parallel_group` | free-form | e.g. `group-A` | Membership in a fan-out group for parallel mode |

Set them with `mote add` or `mote update`:

```bash
mote add --type=task --title="ingest batch 1" \
  --execution-agent-type=mote-subagent \
  --execution-suggested-model=haiku \
  --execution-reasoning-effort=low \
  --execution-mode=parallel \
  --execution-parallel-group=ingest-2026-05
```

Clear a single field with an empty string: `mote update <id> --execution-parallel-group=""`. Unset fields are omitted from the frontmatter and from `mote show --json` output.

`mote show` surfaces an `--- execution ---` section above the body, and `mote show --json` emits the keys above `body`, so the orchestrator's first read sees the dispatch hints.

Editing an `execution_*` field on a mote that is currently claimed (i.e. a subagent has already been dispatched) emits a stderr warning — `changing execution metadata after dispatch has no effect on the running subagent` — and records `change_after_launch: true` on the audit entry. The edit is permitted because the operator may legitimately be staging the value for the next dispatch.

Promote and crystallize strip `execution_*` fields: orchestration hints are workflow-local, not knowledge-layer artifacts.

---

## Read execution metadata before prose

This is the operational contract a parent orchestrator agent (Claude / Codex / Gemini) MUST follow before dispatching a subagent to enact a mote.

> **When enacting a mote, inspect the structured execution metadata BEFORE using `body`, `description`, or prose to choose execution mode, delegation, model, reasoning effort, or parallel group:**
>
> ```bash
> mote show <id> --execution-only | jq .
> ```
>
> The execution metadata keys are **authoritative when present**. Use the body for the work scope and any prose narrative for rationale or fallback context. Parent / orchestrator agents must read these fields before spawning subagents because **a running subagent cannot change its model or reasoning effort after launch** — the first read decides everything.

### Why a dedicated flag

`mote show <id> --json` already places every `execution_*` key ahead of `body` in the serialized JSON, so a streaming parser sees dispatch hints first. `--execution-only` is a stricter affordance for orchestrators that want a single keystroke contract: the output is bounded to the mote `id` and the five `execution_*` keys, and nothing else can leak in if the schema grows.

### Output shape

```bash
$ mote show motes-abc --execution-only | jq .
{
  "id": "motes-abc",
  "execution_agent_type": "mote-subagent",
  "execution_suggested_model": "haiku",
  "execution_reasoning_effort": "low",
  "execution_mode": "parallel",
  "execution_parallel_group": "ingest-2026-05"
}
```

A mote with no execution metadata returns `{"id":"motes-xyz"}` — no metadata is not an error (composes with the empty-state contract for `--ready`).

### What this does NOT do

- It does NOT refuse to emit body before execution. The contract is enforced by *documentation*, not by code. We make the easy path the right path: the JSON places execution first, and `--execution-only` makes the contract-honoring read a single keystroke.
- It does NOT launch the subagent. `mote` itself never dispatches anything; the orchestrator owns dispatch.
- It is NOT mutually exclusive with anything except `--json` (the output is already JSON; combining the two is ambiguous, so it's a hard error).

### Audit dimension

Calls to `mote show <id> --execution-only` are recorded in `.access_batch.jsonl` with `action: "read_execution"`, distinct from the default `action: "read"`. A compliance reviewer can later reconstruct "did the orchestrator inspect execution metadata before dispatching subagent Y?" by filtering the access log on this action. The log is append-only — multiple inspects in the same session each get their own entry.

### Subagent side of the contract

When a subagent starts work on a mote with `execution_*` metadata, it should record in its own logs (or in a `mote add --type=decision` capture) that "my model and reasoning effort were chosen from execution metadata at dispatch time and cannot be changed". The `mote-subagent` skill mirrors this rule.

The Gherkin specification for this story lives at `features/execution/read-before-prose.feature`. The Go tests live at `cmd/mote/cmd_show_execution_only_test.go`, `internal/core/access_log_execution_test.go`, and `cmd/mote/cmd_show_contract_docs_test.go`.

---

## Pipeline usage

Mote read commands have three output modes. Choose by the consumer:

| Consumer                                  | Recommended flag | Why                                                              |
|-------------------------------------------|------------------|------------------------------------------------------------------|
| Programmatic parser (script, MCP wrapper) | `--json`         | Schema-versioned envelope — see `docs/JSON_SCHEMA.md`            |
| Shell pipeline (`grep`, `awk`, `cut`)     | `--plain`        | One record per line, no ANSI, no padded columns, no Tufte chrome |
| Human at a terminal                       | *(default)*      | TTY detection auto-picks color + Tufte layout                    |
| Captured terminal (CI logs, chat paste)   | `--pretty`       | Forces ANSI + Tufte chrome even when stdout is a pipe            |

`--json`, `--plain`, and `--pretty` are mutually exclusive — combining any two returns exit code 2 with stderr naming the conflict. `--no-color` is orthogonal: it strips ANSI but leaves the layout unchanged (the pre-`v0.4.36` non-TTY behaviour).

### Plain shape conventions

- **Lists** (`ls`, `pulse`, `search`, `context`): one mote per line, mote id is the first whitespace-delimited token (so `awk '{print $1}'` extracts ids reliably). Deprecated rows keep the textual `[deprecated]` prefix, positioned after the id.
- **Objects** (`show` default / `--short` / `--long` / `--execution-only`, `memories`): `key: value` per line with no padding. The mote body is appended after a blank line so awk ranges like `/^body:/,/^$/` work.
- **Stats**: one fact per line; keys mirror the JSON field names (`total_motes`, `status_active`, …). Top-accessed entries flatten to `top_accessed: <id> <count> "<title>"` rows.
- **recall**: already raw line-oriented text — `--plain` is accepted but inert.
- **Empty result sets** under `--plain` emit zero stdout (no "No motes found." chrome) so polling loops can `wc -l`.

For the JSON envelope contract and shape registry, see `docs/JSON_SCHEMA.md`. For the philosophy behind the two axes (color vs layout) see `docs/UI_PHILOSOPHY.md` §7.

---

## Agent-Specific Files

| File | Audience | Read when |
|------|----------|-----------|
| `AGENTS.md` | All agents (Codex spec; Gemini CLI via `@AGENTS.md` import) | Always — it's the prompt |
| `CLAUDE.md` | Claude Code | Working from Claude Code (it auto-loads this) |
| `CODEX.md` | OpenAI Codex | Hooks/skills setup; Codex-specific tooling |
| `GEMINI.md` | Gemini CLI | Hooks/skills setup; `/memory` workflow; `context.fileName` config |
| `docs/providers.md` | Any agent | Configuring the dream cycle's LLM backend (claude-cli, openai, gemini Vertex AI) |

**Gemini CLI vs Gemini Code Assist:** these are two different products. Gemini CLI is a standalone command-line agent ([geminicli.com](https://geminicli.com/)); Gemini Code Assist is the IDE plugin. `GEMINI.md` in this repo targets Gemini CLI. The Vertex AI dream-cycle backend in `docs/providers.md` works with both — it's about using Google's API, not about which agent is driving you as a developer.

When working in a project that *uses* motes as its memory system (rather than the motes source repo itself), the right approach is:

1. Each consuming project writes its own short `AGENTS.md` / `CLAUDE.md` describing its conventions
2. Those files reference the canonical motes workflow (e.g. "we use motes for task tracking — see `~/.claude/CLAUDE.md` for the full reference")
3. They do not duplicate motes workflow instructions

This keeps consuming-project instruction files small and the canonical motes workflow in one place.

---

## License

This file, like the rest of the project, is MIT-licensed.
