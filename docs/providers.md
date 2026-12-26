# Dream Cycle Provider Reference

Motes' dream cycle (`internal/dream/`) is the only LLM-using subsystem. As of v0.4.11 it dispatches through an `Invoker` interface to one of three backends, configured per stage in `.memory/config.yaml`.

This document covers setup, troubleshooting, cost guidance, and how to add a new provider. For the field-by-field config schema, see [configuration.md](configuration.md). For provider-agnostic agent conventions, see [`AGENTS.md`](../AGENTS.md). For Gemini-specific guidance, see [`GEMINI.md`](../GEMINI.md).

---

## At a Glance

| Backend | Auth Mechanism | Network Calls | Required Tools |
|---------|---------------|---------------|----------------|
| `claude-cli` (default) | Whatever `claude` CLI is configured with | `claude` shells out to Anthropic | `claude` binary on PATH |
| `openai` | API key (env var name or literal) | HTTPS to `api.openai.com`, or any OpenAI-compatible host via `options.base_url` | None — uses Go stdlib `net/http` |
| `gemini` | Vertex AI ADC (gcloud OAuth token) | HTTPS to `*-aiplatform.googleapis.com` | `gcloud` on PATH; GCP project with Vertex AI enabled |
| `codex-cli` | Whatever `codex` CLI is logged in as (Sign in with ChatGPT or API key) | `codex` shells out to OpenAI | `codex` binary on PATH (`codex login` already run) |
| `gemini-cli` | Whatever `gemini` CLI is logged in as (Login with Google or API key) | `gemini` shells out to Google | `gemini` binary on PATH (already authenticated) |

All three satisfy the same `Invoker` contract:

```go
type Invoker interface {
    Invoke(prompt string, tier string) (InvokeResult, error)
    Model() string
}
```

The orchestrator constructs **two** invokers per dream run — one for batch reasoning, one for reconciliation — so backends and models can mix freely between stages.

---

## Backend Setup

### `claude-cli` (Default)

No additional configuration needed beyond having the `claude` CLI on `PATH`. The default `mote init` config uses this backend with `claude-sonnet-5` (batch) and `claude-opus-4-8` (reconciliation).

```yaml
dream:
  provider:
    batch:
      backend: claude-cli
      auth: oauth                   # placeholder — claude handles its own auth
      model: claude-sonnet-5
    reconciliation:
      backend: claude-cli
      auth: oauth
      model: claude-opus-4-8
```

**Implementation:** `internal/dream/invoker.go` (`ClaudeInvoker`). Shells out via `exec.CommandContext` with the JSON-only system prompt and 5-minute timeout.

### `local` (built-in, nothing leaves the machine)

motes downloads a pinned `llama-server` and model, verifies both by SHA-256,
starts the server on a loopback port with a random key when a run first needs it,
and stops it when the run ends.

```sh
mote model ls                  # catalog, sizes, what is installed
mote model pull qwen3.5-4b     # into ~/.motes/models
mote model rm qwen3.5-4b
```

```yaml
dream:
  provider:
    batch: {backend: local, model: qwen3.5-4b}
    # options: ctx_size, threads, gpu_layers, max_tokens, timeout_seconds
```

A run started from a terminal downloads a missing model after printing its size.
Hooks and scripts never download; they stop with the `mote model pull` command.
Managed downloads cover macOS arm64 and Linux x64/arm64. Elsewhere, or with your
own build, set `MOTES_LLAMA_SERVER` or use your own server (below).

The `local` backend uses the **task approach**: one small schema-constrained
question per candidate (pair relation, action line, tags), with a verdict cache
and a check that quoted evidence really appears in a note.

Tags are asked about only for notes that share no tag with any other note. The
answer can add up to 2 tags already in use, or none; it never removes a tag.

### Your own server (oMLX, Ollama, vLLM, llama.cpp)

Any OpenAI-compatible server works through the `openai` backend. `auth` is
optional when `base_url` is set.

```yaml
dream:
  approach: task
  provider:
    batch:
      backend: openai
      model: my-small-model
      options:
        base_url: http://127.0.0.1:11434/v1
        structured_output: schema   # schema | json_object | off
        temperature: "0"
        # disable_thinking: "true"  # sends chat_template_kwargs.enable_thinking=false
    # Optional large model that writes compression and merge text.
    writer:
      backend: openai
      model: my-large-model
      auth: MY_SERVER_KEY           # name of an environment variable
      options: {base_url: "http://127.0.0.1:8000/v1"}
```

If a schema request is rejected or runs out of tokens, it is retried once without
the schema. Ollama's OpenAI endpoint cannot set the context size per request, so
set it on the server; motes warns when a prompt appears to have been cut.

**Tested:** oMLX (task approach and writer) and llama.cpp (the `local`
backend). **Not tested:** Ollama and vLLM; their request format is covered only
by tests against a stand-in server.

### Local links with a large writer on your own server

The small built-in model judges links and tags; a large model on your server
writes compression and merge text, which waits for `mote dream --review`.

```yaml
dream:
  provider:
    batch:
      backend: local
      model: qwen3.5-4b
    writer:
      backend: openai
      model: Inkling-2-Mini-oQ4h-mtp
      auth: OMLX_API_KEY            # name of an environment variable
      options:
        base_url: http://127.0.0.1:8000/v1
        temperature: "0"
        timeout_seconds: "600"
```

- `OMLX_API_KEY` must be set wherever `mote dream` runs. Without it the run
  stops with an error before doing any work.
- Inkling needs 17.05 GB. On a 32 GB M1 Max, oMLX's default memory guard refused
  it (HTTP 507); a `custom` guard tier with an 18 GB ceiling loaded it. Free
  memory was down to 25% after the eval. The local model needs about 3.3 GB
  more while it runs.
- **18 GB is too tight for real notes.** The eval cases are short and all
  passed, but in a run over real notes oMLX aborted 5 of 8 compression requests
  at its memory limit. A higher ceiling has not been tested. Failed rewrites are
  reported, skipped and retried on the next run.

### CPU-only run time

One full run over about 300 real notes on an idle M1 Max, Qwen3.5-4B with 4
threads and no GPU, no writer: **22 minutes**, 125 calls, all valid JSON, peak
server memory 5.9 GB. Pair questions took 12 s each (median) and were 18 of
the 22 minutes. An M1 Max core is faster than a typical 8 GB machine's, and the
memory and core limits were not enforced.

`gpu_layers: "0"` does not by itself keep llama.cpp off the GPU on a Mac. For a
CPU-only run also set `LLAMA_ARG_DEVICE=none`.

### Eval results

Measured with `mote dream --eval internal/dream/testdata/eval` on a 32 GB M1
Max. The table is prompt `task-v2`; see below for `task-v3`.

| | Inkling 2 Mini, oQ4h, oMLX | Qwen3.5-4B, Q4_K_M, llama.cpp |
|---|---|---|
| Link precision | 71% (45/63) | 97% (38/39) |
| Link recall (of 60 real links) | 75% | 63% |
| Contradictions identified | 14/15 | 6/15 |
| Duplicates identified | 10/10 | 10/10 |
| Action lines passing | 22/30 | 23/30 |
| Tag precision / recall | 96% / 100% | 96% / 100% |
| Seconds per call | 8.3 | 2.1 |
| Compression / merge kept required facts | 8/8, 4/4 | not tested |

**Changes in `task-v3`**, measured with Qwen3.5-4B for links and Inkling as
writer:

- **Link direction.** Small models often pick the right pair and the wrong
  direction for `builds_on`. motes now asks which note came first, once in each
  order, and records `relates_to` when the two answers disagree. This costs two
  more calls per `builds_on` answer. All 9 `builds_on` links on the eval pointed
  the right way (15 cases, half of them turned around; 5 fell back to
  `relates_to`). Link precision stayed at 97% (38/39), recall at 63%.
- **Compression layout.** A rewrite is dropped if it loses code lines or folds
  the note into a paragraph, and is not proposed unless it is at least 10%
  shorter. Already dense notes are therefore often left alone. Compression
  passed 8/9 cases; the miss reworded a required phrase. Merge passed 4/4.
- A reply whose JSON string held a code block used to be discarded as
  unreadable. That is fixed.

The `task-v3` wording was chosen on the eval pairs and seven reviewed real
pairs, so treat these scores as optimistic.

**Changes in `task-v4`** (tags only):

- In a review of real proposals, 18 of 20 tag changes were rejected: the model
  filled its 5 slots with popular tags and replaced good ones. The new rules are
  above. On the same note stores a run now asks 15 tag questions, all about notes
  whose tags no other note uses, and the answers only add to them.
- Full Qwen3.5-4B eval: tag precision 98%, recall 59% (the cases want 3 tags and
  only 2 may be added). Links and action lines were unchanged: 97% precision,
  63% recall, 23/30. Writer cases were not rerun.
- The eval's distractor tags are clearly unrelated, so it does not show this
  kind of noise. Judge tag quality from review decisions.

- Inkling: 172 calls, none failed, all valid JSON, no fallbacks. Most of its
  errors are between `none` and `relates_to`.
- **What `relates_to` means is unsettled.** All 20 `relates_to` pairs in the
  eval join two different projects that share a principle. The pair prompt asks
  for the same component, feature, failure or decision, and Qwen3.5-4B answered
  `none` to all 20. Read the recall figures with that in mind.
- **Read with care:** the cases are invented and their labels have not been
  independently reviewed. The prompt was tuned on Qwen models using half of the
  pairs; on the other half Qwen3.5-4B scored 18/18 precision with 62% recall.
  The writer check confirms that required facts survive, not that nothing was
  made up, and covers only 12 cases.
- **CPU only** (Qwen3.5-4B, 4 cores, 8 GB container, busy host): 36.9 s per call
  over 24 calls, peak 4.89 GB, or about 74 minutes for a 120-question run.
- Link precision on the held-out half with the tuned prompt: Qwen3.5-9B 0.79,
  Qwen3.5-2B 0.66, Granite 4.1 3B 0.62.

### `openai`

```yaml
dream:
  provider:
    batch:
      backend: openai
      auth: OPENAI_API_KEY          # env var name; resolved at runtime
      model: gpt-4o-mini
    reconciliation:
      backend: openai
      auth: OPENAI_API_KEY
      model: gpt-4o
    rate_limit_rpm: 60
```

**Run:**
```bash
export OPENAI_API_KEY=sk-...
mote dream
```

**Auth resolution:** The `auth` field is interpreted as an environment variable name when `os.LookupEnv` finds it. Otherwise it's used as a literal credential. Names that look like env vars (`UPPERCASE_WITH_UNDERSCORES`) but aren't exported produce an explicit error rather than being silently sent as a credential — see `internal/dream/auth.go` for the heuristic.

**Local / self-hosted servers:** set `options.base_url` to point the same backend at any OpenAI-compatible endpoint (llama-swap, vLLM, Ollama, LM Studio). Include the `/v1` suffix; a trailing slash is trimmed. `auth` is still required — servers that ignore the bearer token take any non-empty literal.

```yaml
dream:
  provider:
    batch:
      backend: openai
      auth: local                   # literal; local server ignores the token
      model: web-research           # model id as the server advertises it
      options:
        base_url: http://192.168.11.140:8000/v1
        timeout_seconds: 900        # default 300; local hardware is slower
    max_in_flight: 4                # never exceed the server's concurrency
```

**Sizing `max_in_flight`:** lens mode issues one request per lens inside each
batch slot, so without a cap the dream cycle offers
`batching.max_concurrent × len(lenses)` requests at once — 12 with stock
settings. Hosted APIs absorb that; a single-GPU server answers with
`429 Too many requests` (queue full) or `502` (model still loading). Set
`max_in_flight` at or below what the server actually serves in parallel
(vLLM's `--max-num-seqs`, llama.cpp's `-np`).

**Implementation:** `internal/dream/openai_invoker.go`. Uses `net/http` only (no SDK dependency).

### `gemini` (Vertex AI ADC)

```yaml
dream:
  provider:
    batch:
      backend: gemini
      auth: vertex-ai               # sentinel value — uses Application Default Credentials
      model: gemini-2.5-flash
      options:
        gcp_project: your-gcp-project
        gcp_region: us-central1                # default if omitted
        safety_threshold: BLOCK_ONLY_HIGH      # default if omitted
    reconciliation:
      backend: gemini
      auth: vertex-ai
      model: gemini-2.5-pro
      options:
        gcp_project: your-gcp-project
        gcp_region: us-central1
```

**Setup:**
```bash
gcloud auth application-default login
gcloud auth print-access-token | head -c 20    # confirm it works
mote dream
```

**Auth flow:** Per-request, the invoker shells out to `gcloud auth print-access-token` and uses the result as a Bearer token. Tokens last ~1 hour; gcloud caches and refreshes them transparently.

**Endpoint:** `https://{gcp_region}-aiplatform.googleapis.com/v1/projects/{gcp_project}/locations/{gcp_region}/publishers/google/models/{model}:generateContent`

**Safety:** All four harm categories (`HARASSMENT`, `HATE_SPEECH`, `SEXUALLY_EXPLICIT`, `DANGEROUS_CONTENT`) use the configured threshold. A `finishReason: SAFETY | RECITATION | PROHIBITED_CONTENT` response is treated as non-retryable — `RetryPolicy` will not waste attempts on a deterministic block.

**API-key path** (`generativelanguage.googleapis.com`) is intentionally not supported in v0.4.11. If you need it, see "Adding a New Provider" below or open an issue.

**Implementation:** `internal/dream/gemini_invoker.go`. See [`GEMINI.md`](../GEMINI.md) for Gemini-specific tuning advice.

### `codex-cli` (OpenAI Codex CLI delegation)

```yaml
dream:
  provider:
    batch:
      backend: codex-cli
      auth: oauth                   # placeholder — codex handles its own auth
      model: gpt-5-codex            # optional; empty falls through to codex's default
    reconciliation:
      backend: codex-cli
      auth: oauth
      model: gpt-5-codex
```

**Setup:**
```bash
npm install -g @openai/codex     # or brew install --cask codex
codex login                       # Sign in with ChatGPT (OAuth) or API key
which codex                       # confirm on PATH
mote dream
```

**Auth flow:** Motes never reads `~/.codex/auth.json` directly. Each invocation shells out to `codex exec --skip-git-repo-check --ephemeral --output-last-message <tmp> [-m <model>] -` with the prompt on stdin; the CLI handles OAuth (or API-key) auth and token refresh internally. The trade-off vs the `openai` backend is per-call subprocess startup (~50–200 ms); dream cycles run infrequently (default `schedule_hint_days: 2`) so this is rarely a hotspot.

**Implementation:** `internal/dream/codex_invoker.go`.

### `gemini-cli` (Gemini CLI delegation)

```yaml
dream:
  provider:
    batch:
      backend: gemini-cli
      auth: oauth                   # placeholder — gemini handles its own auth
      model: gemini-2.5-flash       # optional; empty falls through to gemini's default
    reconciliation:
      backend: gemini-cli
      auth: oauth
      model: gemini-2.5-pro
```

**Setup:**
```bash
# Install the Gemini CLI (see https://geminicli.com)
gemini                            # first run prompts Login with Google
which gemini                      # confirm on PATH
mote dream
```

**Auth flow:** Motes never reads `~/.gemini/oauth_creds.json` directly. Each invocation shells out to `gemini -p <prompt> -o text [-m <model>]`; the CLI handles OAuth (or API-key) auth and token refresh internally. The JSON-only system directive is prepended to the prompt body (Gemini CLI has no `--system-prompt` flag).

**When to choose `gemini-cli` vs `gemini`:** Use `gemini-cli` if you've already done Login with Google for the CLI and don't want a separate gcloud / Vertex AI setup. Use `gemini` (Vertex AI ADC) if you need fine-grained GCP project routing, billing controls, or higher rate limits.

**Implementation:** `internal/dream/gemini_cli_invoker.go`.

---

## Mixing Backends

Batch and reconciliation are independent. Common patterns:

### Cheap batch, capable recon

```yaml
dream:
  provider:
    batch:
      backend: openai
      auth: OPENAI_API_KEY
      model: gpt-4o-mini
    reconciliation:
      backend: claude-cli
      auth: oauth
      model: claude-opus-4-8
```

### Local default, paid escalation

```yaml
dream:
  provider:
    batch:
      backend: claude-cli            # uses your existing claude subscription
      auth: oauth
      model: claude-sonnet-5
    reconciliation:
      backend: gemini                # only the single recon call hits Vertex AI
      auth: vertex-ai
      model: gemini-2.5-pro
      options:
        gcp_project: your-gcp-project
```

---

## Cost Guidance

`mote dream` reports an estimated cost based on the configured model and the per-million-token rates table in `internal/dream/pricing.go`. As of 2026-04-25:

| Model | Input $/MTok | Output $/MTok |
|-------|--------------|---------------|
| `claude-sonnet-*` | 3.0 | 15.0 |
| `claude-opus-*` | 15.0 | 75.0 |
| `gpt-4o-mini` | 0.15 | 0.60 |
| `gpt-4o` | 2.50 | 10.0 |
| `o1-mini` | 3.0 | 12.0 |
| `o1` | 15.0 | 60.0 |
| `gemini-2.5-flash` | 0.30 | 2.50 |
| `gemini-2.5-pro` | 1.25 | 10.0 |

Unknown model names return `0` from `EstimateCost` — the cost line will read `~$0.0000`. That's a UI signal that pricing data is missing, not that the call was free.

**Refreshing rates:** Edit `pricingTable` in `internal/dream/pricing.go` and update the date comment. Run `go test ./internal/dream/ -run TestEstimateCost` to verify.

---

## Rate Limiting

`dream.provider.rate_limit_rpm` (shared between stages) configures a token-bucket rate limiter. `0` (default) means unlimited.

Set this when:
- Your project has many batches (`mote dream` reports something like "Batch 8/12 (clustered, 50 motes)...")
- You're on a tight provider quota (OpenAI free tier, Vertex AI default project quotas)

The limiter blocks before each `Invoke` call. It does not affect concurrent batch fan-out (which is governed separately by `dream.batching.max_concurrent`).

---

## Verification

### Configuration sanity

```bash
mote doctor
```

`runDoctorProviderAdvisories` in `cmd/mote/cmd_doctor.go` flags:
- Empty auth on `openai`/`gemini`
- Env-var-shaped `auth` value with the variable not exported
- Missing `gcp_project` for `gemini`
- Non-`vertex-ai` auth on `gemini`
- Unknown backend value (also blocked at config-load time)

All checks are local — no live API probe.

### Live smoke test

```bash
mote add --type=note --title="seed1" --body "test mote one"
mote add --type=note --title="seed2" --body "test mote two"
mote dream --dry-run    # asserts factory + scanner without LLM calls
mote dream              # real call; observe cost line in output
```

---

## Troubleshooting

### `unknown dream provider backend "..."`

Backend value isn't in the allowlist. Valid values: `claude-cli`, `openai`, `gemini`, `codex-cli`, `gemini-cli`, or empty (defaults to `claude-cli`).

### `codex-cli backend requires the codex CLI on PATH`

The `codex` binary isn't installed or isn't in `$PATH`. Install via `npm install -g @openai/codex` (or `brew install --cask codex`) and run `codex login` once.

### `gemini-cli backend requires the gemini CLI on PATH`

The `gemini` binary isn't installed or isn't in `$PATH`. Install per https://geminicli.com and run it once interactively to complete Login with Google.

### `codex invocation failed` / `gemini invocation failed`

The CLI exited non-zero. The error includes its stderr — most often this is an auth issue (run `codex login` / re-authenticate gemini) or a sandbox / approval prompt that motes can't answer non-interactively. Re-run with the CLI directly to see the underlying issue.

### `auth %q looks like an environment variable name but is not set`

You set `auth: OPENAI_API_KEY` but didn't export it. Either:
- `export OPENAI_API_KEY=sk-...` and re-run, or
- Use a literal value (not recommended for production).

### `openai HTTP 401: invalid_api_key`

Bad API key. Check `op://Personal/OpenAI/api_key` (or wherever you store it) matches the env var.

### `openai HTTP 429: rate_limit_exceeded`

Set `dream.provider.rate_limit_rpm` to your tier's limit (e.g. 500 for OpenAI Tier 2). The retry policy handles transient 429s but won't paper over a sustained quota breach.

### `gemini auth=vertex-ai requires gcloud CLI on PATH`

Install the Google Cloud SDK and ensure `which gcloud` succeeds.

### `gcloud auth print-access-token failed`

Run `gcloud auth application-default login` to set up ADC.

### `gemini HTTP 403: permission denied`

Either Vertex AI API isn't enabled on the project, or the principal lacks the `roles/aiplatform.user` role. From the GCP console:
- APIs & Services → Enable Vertex AI API
- IAM → grant your principal `Vertex AI User`

### `gemini response blocked: SAFETY`

The configured `safety_threshold` is too aggressive for your mote content. Set `safety_threshold: BLOCK_NONE` in the offending stage's `options`. This is non-retryable by design — RetryPolicy gives up immediately so you don't burn quota on a deterministic block.

### Empty visions / "no JSON found" in `dream/failed_responses.jsonl`

The model returned text rather than JSON. For OpenAI this usually means a rate-limit-flavored 200 response; for Gemini it can mean the safety filter partial-blocked the response. Inspect the `response_preview` field in the failed-responses log.

---

## Adding a New Provider

To add a fourth backend (e.g. local Ollama, AWS Bedrock, Azure OpenAI):

1. **Create `internal/dream/<name>_invoker.go`** implementing the `Invoker` interface:
   ```go
   type FooInvoker struct { /* ... */ }
   var _ Invoker = (*FooInvoker)(nil)
   func NewFooInvoker(entry core.ProviderEntry, rateLimitRPM int) (*FooInvoker, error) { ... }
   func (fi *FooInvoker) Invoke(prompt, tier string) (InvokeResult, error) { ... }
   func (fi *FooInvoker) Model() string { return fi.model }
   ```
2. **Wire it into the factory** in `internal/dream/invoker.go` `NewInvoker`:
   ```go
   case "foo":
       return NewFooInvoker(entry, rateLimitRPM)
   ```
3. **Add to the allowlist** `core.ValidProviderBackends` in `internal/core/config.go`.
4. **Add pricing rows** to `pricingTable` in `internal/dream/pricing.go`.
5. **Add tests** modeled on `openai_invoker_test.go` (httptest-based) or `gemini_invoker_test.go` (httptest + injected token source).
6. **Update `cmd/mote/cmd_doctor.go`** `providerStageAdvisories` with a case for the new backend.
7. **Document** in this file, [`configuration.md`](configuration.md), and the relevant agent file (`AGENTS.md` / `GEMINI.md` / new `<NAME>.md`).

The dream pipeline (`orchestrator.go`, prompts, parser, retry, rate-limit) does not change — that's the whole point of the abstraction.

---

## License

This file, like the rest of the project, is MIT-licensed.
