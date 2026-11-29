# Remediation Backlog — BDD + TDD Stories

**Source:** verified findings from the v0.4.47 technical assessment, cross-checked against commit `e221e08` (2026-11-29).
**Format:** one BDD + TDD story per file (narrative, Gherkin, coverage, Three Amigos, TDD map, Go test scaffolds, test doubles, checklists, DoD, notes).
**Workflow note:** like [`docs/backlog.md`](../../backlog.md), this is a recommendations backlog, not a tracker. When a story is picked up, plan it into motes with `/mote-plan`. Don't track execution status here.

Every value tagged `[NEEDS CONFIRMATION]` is an assumption that a reviewer must approve or correct before the story enters a sprint.

## Ordering

Stories are grouped into PR waves by how much ongoing damage each fix stops. Within a wave, stories are independent unless a dependency is listed.

| Wave | Story | Title | Priority | Pts | Depends on |
|------|-------|-------|----------|-----|-----------|
| 1 | [STORY-HOOK-001](STORY-HOOK-001-flush-only-turn-hook.md) | Turn-end hook only flushes access data | Critical | 3 | — |
| 1 | [STORY-ACCS-001](STORY-ACCS-001-primed-reads-not-accesses.md) | Primed and inspect-only reads don't count as accesses | Critical | 2 | — |
| 2 | [STORY-DRM-001](STORY-DRM-001-reconciliation-sees-drafts.md) | Reconciliation reviews the full draft visions | High | 3 | — |
| 2 | [STORY-DRM-002](STORY-DRM-002-vision-text-integrity.md) | Dream visions never corrupt mote content | High | 3 | — |
| 2 | [STORY-DRM-003](STORY-DRM-003-corroboration-confidence.md) | Corroborated visions score higher than single-lens ones | High | 1 | — |
| 2 | [STORY-DRM-004](STORY-DRM-004-signal-vision-validation.md) | Signal visions only apply with usable tags | High | 2 | — |
| 2 | [STORY-DRM-005](STORY-DRM-005-retry-classification.md) | Rate-limit errors are retried | Medium | 1 | — |
| 3 | [STORY-BM25-001](STORY-BM25-001-correct-bm25-scoring.md) | Keyword relevance doesn't penalise detailed motes | Critical | 5 | — |
| 3 | [STORY-BM25-002](STORY-BM25-002-versioned-index-rebuild.md) | Stale keyword indexes rebuild themselves | High | 2 | BM25-001 |
| 4 | [STORY-HARD-001](STORY-HARD-001-concurrent-atomic-writes.md) | Concurrent writers never corrupt each other's files | High | 1 | — |
| 4 | [STORY-HARD-002](STORY-HARD-002-search-json-valid.md) | Search JSON output is always valid | Medium | 1 | — |
| 4 | [STORY-HARD-003](STORY-HARD-003-untrusted-input-validation.md) | Untrusted config and environment input is validated | Medium | 2 | — |
| 4 | [STORY-YAML-001](STORY-YAML-001-single-parse-frontmatter.md) | Frontmatter is parsed once and unknown keys survive | Medium | 3 | — |
| 5 | [STORY-LOCK-001](STORY-LOCK-001-link-update-lock.md) | Linking and updating the same mote never lose writes | High | 3 | — |
| 5 | [STORY-IDX-001](STORY-IDX-001-chronological-tombstones.md) | Re-linked edges reappear without a rebuild | High | 2 | — |
| 5 | [STORY-TAG-001](STORY-TAG-001-compound-tag-matching.md) | Compound tags match prompts | Medium | 2 | — |
| 5 | [STORY-DOC-001](STORY-DOC-001-doctor-exit-codes.md) | Doctor fails only on integrity errors | Medium | 3 | — |

## Personas

- **Tara**: a developer using Claude Code, Codex or Gemini with motes installed globally, across many repos.
- **Daniel**: the motes maintainer who runs the dream cycle and reviews its visions.
- **Aisha**: a CI and scripting user who consumes `mote` output as JSON and exit codes.

## Acceptance-test convention

The repo has no Gherkin runner (no `godog` in `go.mod`). Unless the team decides otherwise `[NEEDS CONFIRMATION]`, each Gherkin scenario is implemented as a named Go acceptance test in the owning package (usually `cmd/mote`, which drives the real CLI against a temp `.memory/`). The test name carries the scenario title. Unit tests follow the TDD maps in each story.
