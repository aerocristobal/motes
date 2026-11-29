# STORY-HOOK-001 — Turn-end hook only flushes access data

## Metadata

| Field | Value |
|-------|-------|
| **Story ID** | `STORY-HOOK-001` |
| **Epic / Feature** | Hook safety (Remediation wave 1) |
| **Persona / Role** | Tara, a developer with motes hooks installed globally |
| **Priority** | `[x] Critical  [ ] High  [ ] Medium  [ ] Low` |
| **Story Points** | 3 |
| **Sprint** | Remediation wave 1 |
| **Author** | Claude (AI agent) |
| **Three Amigos Completed** | `[ ] Yes  [x] No` |
| **Date** | 2026-11-29 |

---

## 1. User Story Narrative

```
As a:    developer whose agent runs the motes turn-end hook after every reply

I want:  that hook to record what was read and nothing else

So that: my sessions stay fast, my working context survives between turns,
         and repos without motes are unaffected
```

**Additional Context:**
```
`mote onboard` binds Claude Code's `Stop` event (fires at the end of EVERY turn)
to `mote session-end --hook` (cmd_onboard.go:983). The hook currently runs the
full session-end routine: it exits 1 outside a motes repo (mustFindRoot), ingests
changed files into _codebase, creates "Session: <date>" motes, auto-links
co-accessed motes, appends [[wikilinks]] to bodies, and clears .memory/.session.
The `Stop` binding stays. Only what `--hook` does changes. Explicit
`mote session-end` (no --hook) keeps today's full behaviour.
```

---

## 2. Acceptance Criteria (BDD Scenarios)

### Scenario 1: Turn-end hook flushes pending reads

```gherkin
Feature: Lightweight turn-end hook

  Scenario: Turn-end hook records the reads from the turn
    Given a motes project with 4 pending read records
    When  the turn-end hook runs
    Then  the 4 read records are applied to their motes
    And   the pending read log is empty
    And   the hook reports success with an empty response
```

### Scenario 2: Working context survives the turn

```gherkin
  Scenario: Current task and topics persist across turns
    Given a motes project whose session records a current task and topics
    When  the turn-end hook runs
    Then  the session still records the same current task and topics
```

### Scenario 3: No graph or content changes on a turn

```gherkin
  Scenario: Turn-end hook leaves the knowledge graph unchanged
    Given a motes project where 5 motes were read this turn
    And   the working tree has uncommitted code changes
    When  the turn-end hook runs
    Then  no new motes are created
    And   no links are added
    And   no mote body is modified
    And   the codebase corpus is not re-ingested
```

### Scenario 4: Repos without motes are unaffected

```gherkin
  Scenario: Turn-end hook in a repo without motes
    Given a repository with no motes memory directory
    When  the turn-end hook runs
    Then  the hook reports success with an empty response
    And   nothing is written to the error stream
```

### Scenario 5: Nothing pending is a quiet success

```gherkin
  Scenario: Turn-end hook with no pending reads
    Given a motes project with no pending read records
    When  the turn-end hook runs
    Then  the hook reports success with an empty response
```

### Scenario 6: Full session-end is still available on demand

```gherkin
  Scenario: Explicit session-end keeps the full routine
    Given a motes project where 5 motes were read this session
    When  the developer runs session-end without the hook flag
    Then  a session summary mote is created
    And   the session state is cleared
```

### Scenario 7: Hook stays within its latency budget

```gherkin
  Scenario: Turn-end hook is fast on a large project
    Given a motes project with 1000 [NEEDS CONFIRMATION] motes and 50 pending read records
    When  the turn-end hook runs
    Then  it completes in under 50 milliseconds [NEEDS CONFIRMATION]
```

---

## 3. Scenario Coverage Checklist

| Coverage Type | Scenario # | Status |
|--------------|-----------|--------|
| Main success (happy) path | 1 | `[x] Written` |
| Alternative success path(s) | 5, 6 | `[x] Written` |
| Boundary condition(s) | 7 | `[x] Written` |
| Error / rejection path(s) | 4 | `[x] Written` |
| Business rule edge case(s) | 2, 3 | `[x] Written` |

---

## 4. Three Amigos Sign-Off

| Role | Participant | Sign-Off | Key Contribution |
|------|------------|---------|-----------------|
| **Business / Product** | _TBD_ | `[ ]` | |
| **Developer** | _TBD_ | `[ ]` | |
| **Tester / QA** | _TBD_ | `[ ]` | |

**Open Questions from Discovery Session:**
```
1. Where should the heavy work go: `mote dream`, an explicit `mote session-end`, or
   a new SessionEnd-event binding for agents whose SessionEnd timeout allows it?
2. Should prime_stats.jsonl hit-rate rows still be written per turn, or once per
   session? (Per-turn rows skew the rolling hit rate.)
3. Is 50 ms the right budget? The report suggested <20 ms.
4. Should a stale `.access_batch.jsonl.processing` file from a crash be applied by
   the hook, or left for the next explicit flush?
```

---

## 5. TDD Implementation Map

| BDD Scenario | Step | Step Type | Unit Under Test | TDD Test Cases Required |
|-------------|------|-----------|----------------|------------------------|
| 1 | a motes project with N pending reads | Given | test fixture `newTestRoot` + `core.AppendAccessBatch` | — (fixture) |
| 1 | the turn-end hook runs | When | `runSessionEndHook` → new `runHookFlush(root)` | flushes batch; emits `{}`; returns nil |
| 1 | read records are applied | Then | `MoteManager.FlushAccessBatchStats` | counts match; batch file removed |
| 2 | session still records task/topics | Then | `runHookFlush` | does not call `core.ClearSessionState` |
| 3 | no motes/links/bodies changed | Then | `runHookFlush` | no `mm.Create`, no `mm.Link`, no body write, no `autoIngestChangedFiles` |
| 4 | repo with no memory dir | Given/When | `findMemoryRoot` + `runSessionEndHook` | not-found → `{}` and exit 0; no stderr |
| 6 | explicit session-end | When | `runSessionEndInner` | unchanged behaviour (regression) |
| 7 | completes under budget | Then | `BenchmarkSessionEndHook` | benchmark guard |

---

## 6. TDD Unit Test Scaffold (Per Component)

### Component: `runHookFlush` (cmd/mote/cmd_session_end.go)

**Responsibility:** Apply pending access records and return, with no other side effects.

```go
// ================================================================
// FILE: cmd/mote/cmd_session_end_hook_test.go
// STORY: STORY-HOOK-001 — Turn-end hook only flushes access data
// COMPONENT: runHookFlush / runSessionEndHook
// ================================================================
package main

import "testing"

// --- HAPPY PATH (Scenario 1) ---

func TestHookFlush_AppliesPendingReads(t *testing.T) {
	// Arrange: temp root with 4 batch entries across 2 motes
	// Act: runHookFlush(root)
	// Assert: AccessCount bumped per entry; .access_batch.jsonl absent
	t.Fatal("not implemented")
}

func TestSessionEndHook_EmitsEmptyJSONOnSuccess(t *testing.T) {
	// Arrange: capture stdout via io.Writer (not os.Pipe)
	// Act: run with --hook
	// Assert: output == "{}\n"
	t.Fatal("not implemented")
}

// --- ALTERNATIVE PATH (Scenario 5) ---

func TestHookFlush_NoPendingReadsIsNoop(t *testing.T) {
	t.Fatal("not implemented")
}

// --- BUSINESS RULES (Scenarios 2, 3) ---

func TestHookFlush_PreservesSessionState(t *testing.T) {
	// Arrange: write .session {CurrentTask:"mote-T1", Topics:["bm25"]}
	// Act: runHookFlush(root)
	// Assert: core.ReadSessionState(root) unchanged
	t.Fatal("not implemented")
}

func TestHookFlush_CreatesNoMotesOrLinks(t *testing.T) {
	// Assert: node count and index.jsonl edge count unchanged
	t.Fatal("not implemented")
}

func TestHookFlush_DoesNotModifyBodies(t *testing.T) {
	// Assert: every node file byte-identical except access frontmatter fields
	t.Fatal("not implemented")
}

func TestHookFlush_DoesNotIngestCodebase(t *testing.T) {
	// Arrange: dirty git tree in temp repo
	// Assert: strata/_codebase untouched
	t.Fatal("not implemented")
}

// --- ERROR PATH (Scenario 4) ---

func TestSessionEndHook_OutsideMotesRepoExitsZeroSilently(t *testing.T) {
	// Arrange: temp dir with no .memory/, chdir into it
	// Act: run with --hook
	// Assert: err == nil, stdout "{}", stderr empty
	t.Fatal("not implemented")
}

// --- REGRESSION (Scenario 6) ---

func TestSessionEnd_ExplicitRunKeepsFullRoutine(t *testing.T) {
	t.Fatal("not implemented")
}

// --- BOUNDARY (Scenario 7) ---

func BenchmarkSessionEndHook_1000Motes50Reads(b *testing.B) {
	b.Skip("not implemented")
}
```

---

## 7. Dependencies and Test Doubles

| Dependency | Used In | BDD Level Strategy | Unit Test Strategy |
|-----------|---------|-------------------|-------------------|
| Filesystem `.memory/` | All | `t.TempDir()` project fixture | Same (real FS, temp dir) |
| git working tree | Scenario 3 | `git init` in temp dir with a dirty file | Assert ingest function not invoked |
| stdout/stderr | 1, 4, 5 | Run the cobra command with buffers | Pass `io.Writer` into the hook function |
| Current working dir | 4 | `t.Chdir` (Go 1.24+) | Same |

---

## 8. Integration Checklist: BDD + TDD

### Before Sprint (Story Refinement)
- [ ] User story narrative is complete (As a / I want / So that)
- [ ] Three Amigos session completed and documented (Section 4)
- [ ] All scenario types present (happy, alternative, boundary, error)
- [ ] Cardinal Rule applied: each scenario covers exactly one behavior
- [ ] Scenarios written in declarative, business-language (no technical jargon)
- [ ] TDD Implementation Map drafted (Section 5)

### During Sprint (Implementation)
- [ ] Acceptance tests created (failing — BDD "Red")
- [ ] Unit tests written per map (TDD "Red")
- [ ] Production code passes unit tests (TDD "Green")
- [ ] Refactor pass done (TDD "Refactor")
- [ ] All acceptance tests passing (BDD "Green") in `bash scripts/test.sh`

### Sprint Review
- [ ] All scenarios pass in CI
- [ ] No scenarios skipped without a `.test-skip` reference
- [ ] Scenarios still reflect actual behaviour (no drift)

---

## 9. Definition of Done

- [ ] All acceptance and unit tests pass in CI
- [ ] `go vet ./...` clean
- [ ] Coverage of changed files ≥ 80% `[NEEDS CONFIRMATION]`
- [ ] No pending or skipped tests
- [ ] Code reviewed
- [ ] `docs/onboarding.md` and hook docs describe what the turn-end hook does
- [ ] Product owner accepted the passing scenarios
- [ ] No TODOs or commented-out code

---

## 10. Notes and Observations

```
- Also remove the os.Pipe stdout capture in runSessionEndHook (it deadlocks past
  64 KiB of output). The flush-only path makes this moot for the hook, but explicit
  callers should get an io.Writer too.
- Claude Code ignores `additionalContext` on Stop hooks, so session-end's text
  output never reached the agent anyway.
- The timeout claims for Claude Code's SessionEnd event (1.5 s default, 60 s cap)
  were not verified. They don't affect this story.
```

## Assumptions to confirm

| Value | Justification |
|-------|---------------|
| 1000 motes, 50 pending reads | About 2× the size of the dogfood graph, so a realistic upper bound for a single project |
| 50 ms budget | Leaves headroom over process start (~10 ms) plus one batch flush. The report proposed 20 ms |
| 80% coverage | No team threshold is documented in the repo |
| Gherkin as Go acceptance tests | No BDD runner in `go.mod` |
