# Example: Claude Code settings.json

This shows a complete `~/.claude/settings.json` with all mote hooks installed. All commands use bare `mote` (no absolute paths) — ensure `mote` is on your `$PATH`.

Hooks are installed automatically by `mote onboard`. You can also add them manually.

---

```json
{
  "hooks": {
    "SessionStart": [
      {
        "matcher": "startup",
        "hooks": [{ "type": "command", "command": "mote prime --hook --mode=startup" }]
      },
      {
        "matcher": "resume",
        "hooks": [{ "type": "command", "command": "mote prime --hook --mode=resume" }]
      },
      {
        "matcher": "compact",
        "hooks": [{ "type": "command", "command": "mote prime --hook --mode=compact" }]
      },
      {
        "matcher": "clear",
        "hooks": [{ "type": "command", "command": "mote prime --hook --mode=startup" }]
      }
    ],
    "PreCompact": [
      {
        "matcher": "",
        "hooks": [{ "type": "command", "command": "mote prime --hook --mode=compact" }]
      }
    ],
    "UserPromptSubmit": [
      {
        "matcher": "",
        "hooks": [{ "type": "command", "command": "mote prompt-context" }]
      }
    ],
    "Stop": [
      {
        "matcher": "",
        "hooks": [{ "type": "command", "command": "mote session-end --hook" }]
      }
    ],
    "SessionEnd": [
      {
        "matcher": "",
        "hooks": [{ "type": "command", "command": "mote session-end --detach" }]
      }
    ]
  }
}
```

## Hook Descriptions

| Hook | Purpose |
|------|---------|
| **SessionStart** | Primes context at session start. Differentiated matchers provide startup (full), resume (abbreviated), compact (full + snippets), and clear (full) modes. |
| **PreCompact** | Re-primes context before context window compaction so important motes survive. |
| **UserPromptSubmit** | Injects per-prompt context (active task progress, relevant motes). |
| **Stop** | Flushes the pending access batch at the end of every turn and prints `{}`. It does nothing else (no session summary, linking, or ingest, and `.memory/.session` is left alone), and exits 0 silently outside a motes project. Each flushed read is also appended to `.memory/.session_ledger.jsonl` so the full routine can see the whole session. |
| **SessionEnd** | Runs the full `mote session-end` routine (session summary, co-access linking, concept enrichment, prime hit-rate stats, ingest) in a detached background process and prints `{}` at once. It reads the session ledger plus any un-flushed reads and clears the ledger on success. Output goes to `.memory/.session_end.log`. Outside a motes project nothing is spawned. |
