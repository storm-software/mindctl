# Router context mode and tool savings implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal** Enable context mode by default for new and existing configurations. Keep large tool results searchable outside the model prompt and show the estimated input tokens and USD avoided in `mindctl savings`.

**Architecture** The router owns result storage, retrieval, prompt reduction and accounting. A client-side MCP bridge gives agents access to stored results and optional local execution. Ship retrieval and accounting before enabling automatic replacement so the model can always recover omitted details.

**Name** The client-side piece that `mindctl` installs (the MCP bridge registration and any Claude Code mod) is `mindctl-context-manager`, alongside `mindctl-cache-manager`. The YAML section is `context_manager`; read `context_mode` below as that name.

**Tech stack** Go, existing SQLite migrations and content encryption, agent-side MCP, React dashboard.

**Spec** This plan interprets “tool usage” as the text returned by tools. Keep tool definitions, assistant calls, arguments, IDs, error status and ordering intact. The reference is [context-mode](https://github.com/mksglu/context-mode#tools) (README blob `650a66891ba0ed503fff368645e581ed041948a9`) and its [result replacement flow](https://github.com/mksglu/context-mode/blob/main/src/core/hooks/dispatch.ts). Implement the behavior independently in Mindctl. Upstream uses [Elastic License 2.0](https://github.com/mksglu/context-mode#license). Review licensing before bundling any upstream software.

## Default behavior and opt-out

Context mode runs automatically on eligible routed requests after installation or upgrade. No enable flag, separate enrollment or manual bridge startup is required for supported Mindctl-managed clients. Existing YAML files need no edits. To turn it off for everyone, set this in the gateway configuration and restart Mindctl.

```yaml
context_mode:
  enabled: false
```

To exempt specific clients while keeping the default for everyone else, use authenticated client IDs.

```yaml
context_mode:
  disabled_clients:
    - build-bot
```

| Effective policy | Router behavior |
| --- | --- |
| Section omitted, empty, or `enabled: true` | Automatically reduce eligible results when secure retrieval is available. |
| `enabled: false` | Disable new indexing and replacement for all clients. No client can override this. |
| Authenticated ID in `disabled_clients` | Skip new indexing and replacement for that client, including on replay and retry. |
| Enabled but secure storage or retrieval unavailable | Forward the original result to the next stage, record no tool savings and expose the reason in diagnostics. Retry readiness on subsequent requests. |

Evaluate policy before any source write, including direct bridge indexing. Opt-out stops new collection and preserves historical savings. Allow authorized reads and purge of existing sources until expiry so active handles still work. Preserve independently configured compression behavior in every case. Emit a content-free startup status and document the default change, retention and opt-out in upgrade notes.

## Global constraints

- Proposed limits are a 2,048 estimated-token threshold, a 256-token replacement budget, a 1,024-token search response and 24-hour source retention. Never enable substitution solely because a tool has a familiar name.
- Scope access to an authenticated client and a bound workspace/session. A handle, prompt field or `Turn.AffinityID()` alone grants no access. Shared credentials require a separate verified session binding. Without one, pass through.
- Preserve the canonical transcript for replay. Reduction affects the outgoing provider context only. It cannot erase output already seen by the agent, shrink an earlier classifier request or change the client's local compaction threshold.
- Keep commands, file access and URL fetching on the agent machine under the agent's permission policy. Never grant router credentials to model-generated code.
- Use the existing successful-attempt telemetry boundary. Do not price hypothetical future turns, infer savings from index size or add plugin-reported savings to router savings.

## Review focus

| Failure mode | Required evidence |
| --- | --- |
| Two clients reuse a session name or a call ID | Cross-scope reads and deletes fail, changed output gets a fresh handle (task 1) |
| The agent cannot retrieve an omitted line | A real bridge finds a sentinel in the middle of a long result, disconnected clients keep full text (tasks 2 and 5) |
| Native payloads bypass the rewrite or compression destroys the handle | Inspect final adapter bodies and verify recovery after both stages (task 5) |
| A failed stream retries on another model | Only the committed candidate contributes savings at its own rate (tasks 3 and 5) |
| Historical data and negative routing savings skew totals | Old rows contribute zero tool savings and both UIs agree with filtered SQL (task 4) |

## Delivery sequence

Run each focused test first against the missing behavior, then rerun it after the change. Commit each green task separately. The first release comprises tasks 1–5. Task 6 covers the remaining agent features that require access to local tools or lifecycle events.

### 1. Store and search results privately

- [x] Add `internal/contextmode/store_test.go` with `TestSourceScopeReplayAndExpiry` and `TestSearchMiddleAndPage`. Assert stable handles on replay, isolation, expiry, bounded pages, literal code identifiers and no plaintext sentinel in persisted source/index data.
- [x] In `internal/config/{types,load,load_test}.go` add `context_mode` settings for the defaults above, maximum source size (8 MiB) and live bytes per scope (64 MiB). Reject nonpositive limits and replacement budgets at or above the threshold. Require working encryption for source writes. Unavailable context storage must not break otherwise valid existing gateway configurations.
- [x] Define `ContextModeConfig.Enabled` as `*bool` and `DisabledClients` as `[]string`. Implement `EnabledByDefault() bool` as `Enabled == nil || *Enabled` and `EnabledFor(clientID string) bool` as the global setting minus exact authenticated ID exclusions. Use the same global accessor in the CLI and gateway. Keep strict YAML decoding. Test omitted, empty, limits-only, true, false, per-client exclusion, invalid types and unknown fields in `TestContextModeDefaultsAndOptOut`. Verify explicit false survives the full load path.
- [x] Create `migrations/013_context_sources.sql` and `internal/storage/sqlite/context_sources.go`. Use opaque random handles, a scoped deduplication key over call identity and content digest, expiry, owner keys and encrypted chunks via `internal/contentcrypto`. Reuse encrypted transcript references where their lifetime permits. Commit before publishing a handle. Reject new writes over quota without evicting live results. Test rollback and concurrent inserts.
- [x] Define `Scope`, `Source`, `Query` and `Page` in `internal/contextmode/store.go`. Expose `Put(context.Context, Scope, Source) (string, error)`, `Search(context.Context, Scope, Query) (Page, error)` and `Purge(context.Context, Scope, string) error`. In `search.go` split by headings and line ranges, hard-split oversized lines at UTF-8 boundaries, rank matching chunks with BM25 in a bounded in-memory index rebuilt from decrypted chunks. Support exact source and range reads, multiple queries, citations and an opaque next cursor. Limit total returned text across queries. Purge memory and storage together on expiry, deletion or explicit purge.
- [x] Run `devenv shell -- go test ./internal/config ./internal/contextmode ./internal/storage/sqlite`. Pass with a fresh database and an upgrade from migration 012.

Implementation notes: searches rebuild the index per call, so no plaintext index is kept in memory. Transcript references are not reused because transcript retention is configured separately and could expire a source early. Expired sources are unreadable immediately and deleted on the next write. Task 2 must also call `DeleteExpiredContextSources` from `internal/app/retention.go` when it wires the store into the app.

### 2. Make recovery available to the agent

- [x] Add `internal/api/context_mode_test.go` and `cmd/mindctl/context_test.go`. Test authenticated round-trip, wrong workspace, forged session, expired handle, revoked bridge and an unrelated tool named `ctx_search`. No error should reveal another owner's source.
- [x] Wire `internal/api/context_mode.go` through `internal/app/app.go` using gateway authentication. Add scoped POST operations under `/v1/mindctl/context/` for binding, indexing supplied text, search, stats and purge. Bind a short-lived capability to the authenticated client, workspace and routing session via the trusted launcher. Carry it in private request metadata, strip it before forwarding or logging and require a live bridge lease plus an advertised retrieval tool. Disable rewriting for clients that cannot transport the binding.
- [x] Add `mindctl context serve` in `cmd/mindctl/context.go` as a local stdio MCP bridge. Expose `ctx_index`, `ctx_search`, `ctx_stats` and `ctx_purge`. Return snippets as untrusted tool data. Support source, session and authorized workspace purge with explicit scope. Keep stats for stored bytes, retrieval bytes and hits separate from priced attempt metrics. Include a doctor check that indexes, reads and deletes a synthetic source. Use Mindctl's normal release/update process for bridge upgrades.
- [x] In `cmd/mindctl/{harness,claude_harness,codex_harness,cursor_harness}.go` inventory each client's managed setup and startup capabilities. Automatically register and start the retrieval bridge for supported clients during normal managed setup and upgrade reconciliation. Use existing ownership and backup rules, avoid duplicate registrations, preserve user-managed entries and remove only Mindctl-owned changes on teardown. Test fresh setup, upgrade from a pre-feature configuration, repeated launch and teardown in `cmd/mindctl/harness_test.go`. Report clients lacking safe binding as unsupported in doctor output. Automatic retrieval grants no new permission to execute commands or install hooks.
- [x] Run `devenv shell -- go test ./internal/api ./cmd/mindctl` and exercise the bridge over stdio with a temporary database. Verify a second session cannot read the first session's handle even with identical search terms.

Implementation notes:

- Binding does not use client session IDs, which are also sent to providers. Each bridge puts a random token in its `ctx_search` description. `api.BindContext` strips it from every authenticated JSON request and binds the request only when the tool definition names exactly one live bridge of that client. Task 5 reads the result with `contextmode.BindingFrom`.
- A session is one bridge process, so resuming a conversation starts a new one. Clients resend full results, which are then stored again under new handles.
- `mindctl serve` registers the bridge for clients already connected to the router, and removes it when `context_manager.enabled` is false.
- Cursor is unsupported and always receives full results.
- Checked against Claude Code 2.1.356 and Codex 0.177.4. Claude Code starts plugin servers only in trusted folders, and a one-shot `claude -p` can send its first request before the bridge connects. Both cases must pass through in task 5.

### 3. Define what counts as savings

- [x] Add table tests in `internal/savings/savings_test.go` for combined reductions, unknown usage, missing or invalid prices, malformed counts, zero reduction, negative routing and differing cache classes. Run `devenv shell -- go test ./internal/savings`.
- [x] In `internal/savings/savings.go` add `Input.ToolContext` using the existing `Compression` count shape. Add `ToolTokensBefore`, `ToolTokensSaved` and `ToolSavings` to `Record`. Preserve existing baseline selection, observed usage, cache pricing and per-request charges. Retain valid counts even when the served price is missing. Unknown usage allows a measured reduction estimate but contributes zero routing savings.
- [x] Apply the following contract in `Compute` and both `TotalSavings()` methods (record and storage totals). Rerun the focused tests.

| Quantity | Definition |
| --- | --- |
| Tool tokens before | Sum of eligible original result text estimates for this provider attempt, including eligible results left unchanged |
| Tool tokens saved | Original minus replacement including preview, handle and retrieval instructions. Keep the original when replacement would grow it. Reject negative counts or savings above the original. |
| Tool USD | `finite(ToolTokensSaved / 1_000_000.0 × served.InputPerMillion)` using floating-point division |
| Compression USD | Existing computation on the request **after** tool reduction |
| Total USD saved | `BaselineCost − ActualCost + ToolSavings + CompressionSavings` |
| Total percentage | `100 × TotalSavings / (BaselineCost + ToolSavings + CompressionSavings)`, omitted for a nonpositive denominator |

For example, replacing 10,000 tokens with 200 avoids 9,800 tokens. At $2 per million, that is $0.0196. Compression removing a further 500 tokens adds $0.0010. With $0.0400 baseline and $0.0300 actual, total savings are $0.0306, or 50.5% of $0.0606.

Label this a gross uncached-input estimate. Cache hits, additional retrieval calls and agent behavior make invoice savings uncertain. Retrieved snippets and bridge schemas already contribute to observed usage. Never count retrieval output as another reduction. A later committed request replaying the original can avoid sending it again and earns its own delta. A replay containing only a handle earns zero. Count a source once in storage statistics.

### 4. Persist and display the same totals everywhere

- [x] Add `migrations/014_attempt_savings_tool_context.sql` with zero-default non-null `tool_tokens_before`, `tool_tokens_saved` and `tool_savings` columns on `attempt_savings`. Check nonnegative counts and saved ≤ before. In `internal/storage/sqlite/savings_test.go` test legacy rows, duplicate attempts, two models with reversed ranking after tool savings, and provider, model, selection and inclusive date filters.
- [x] Extend `internal/storage/storage.go` totals, `Add`, usage fields and `internal/storage/sqlite/repository.go` insert, sums, scans, model ordering, usage groups and attempt details. Use stored prices for history. No raw source material belongs in these rows.
- [x] In `cmd/mindctl/main_test.go` pin the example above, disabled mode with historical records, an empty database, zero denominator and a negative total. Update `cmd/mindctl/savings.go` help and `writeSavings` callers. Add a “Tool context savings (est.)” row with USD, saved tokens and percent of eligible tokens, plus per-model tool tokens and USD. Show disabled only when currently off and no historical activity matches. Use the new denominator for the total. Preserve the existing routing percentage.
- [x] Update `apps/dashboard/src/{management.ts,usage.ts,Usage.tsx,usage.test.ts}` and `apps/dashboard/e2e/dashboard.spec.ts`. Carry tool USD through sums and percentage calculations, default missing fields to zero and assert the same fixture as the CLI.
- [x] Run `devenv shell -- go test ./internal/storage/... ./internal/savings`, `devenv shell -- pnpm nx run mindctl:test` and `devenv shell -- pnpm nx run dashboard:test`. Verify command output and dashboard rounding against the fixture.

### 5. Reduce outgoing tool results in both executor paths

- [x] Add fixtures to `internal/executor/{service_test,stream_test}.go` and `internal/compression/mapping_test.go`. Cover Responses, Chat Completions and Messages translations that reach the executor, with explicit and automatic selection. Include parallel results, Unicode, opaque native data, small outputs, mixed image/text, errors, absent bridge, quota failure, cancellation, stream retry and replay from `previous_response_id`.
- [x] Create `internal/contextmode/reduce.go` with `Reduce(context.Context, Scope, inference.Request) (inference.Request, Metrics, error)`. Use the same rune-count estimate as `internal/executor/service.go` for original and replacement text, sharing the helper without an import cycle. Match supported string-valued `*_call_output` items by call ID to allowed read-only tools. Skip ambiguous pairs, structured or signed content, native duplicates, edit-sensitive reads, errors and all bridge results. Preserve byte-equivalent content for skipped items.
- [x] On a successful store, replace only `Item.Output` in the provider copy with a JSON string containing a bounded preview, omitted size, opaque handle and exact search/range instructions. Keep replacements deterministic for cache reuse. On timeout, failed storage or absent binding leave text intact and count zero saved. Propagate cancellation. Log reason codes and counts only.
- [x] Share preparation across `internal/executor/service.go` and `stream.go` after `turn.TranscriptFor` and `providerScopedRequest`, before `s.compress`. Wire the reducer in `internal/app/app.go`. Pass protected item positions to `internal/compression/mapping.go` so compression excludes replacement strings and retrieval snippets from its targets. Keep existing compression failure behavior. Start each retry with a fresh transcript and metrics.
- [x] Pass the winning metrics through `internal/executor/savings.go` at both existing post-commit calls. Verify a failed attempt writes no savings, a telemetry error does not repeat execution and a successful stream records exactly once. Leave raw `internal/forward` routes, including named protocol passthrough and realtime, unchanged. Never claim savings there.
- [x] Run `devenv shell -- go test ./internal/executor ./internal/compression ./internal/api ./internal/translate/...`. Capture fake-provider request bodies with neither feature, each alone and both. Require intact tool pairs, a working handle, no hidden original payload, unchanged canonical history and correct stage totals. If an adapter resends raw text, exclude that shape until its wire test passes.
- [x] Document settings, supported routes, privacy, retrieval, the formula and rollback in `README.md`. Before release, run a managed-client upgrade with unchanged legacy YAML and synthetic logs. Require automatic retrieval of an omitted sentinel without manual setup. Repeat with global opt-out and a per-client exclusion. Assert zero new source rows and zero tool savings for excluded requests, intact results before compression and unchanged history. Verify a second eligible client still reduces results under the per-client policy.  Disable replacement on lost evidence or broken calls. Keep retrieval alive until existing handles expire and retain historical totals.
- [ ] Before release, compare task correctness, retrieval success, latency, cache reads and actual spend across the four modes with real models. This needs paid provider calls.

Implementation notes:

- `Reduce` is a `contextmode.Store` method and reads its scope from the request's verified binding. `executor.prepare` runs it for both paths.
- Claude Code marks most results with `is_error` or `cache_control`, so they also travel as a verbatim native block. The reducer rewrites the text in that block when every field is known. Skipping those results would alternate one result between full and shortened text as the cache breakpoint moves.
- Shell results qualify only if the whole command parses into listed search, listing, log or test programs. Other MCP tools never qualify because requests carry no read-only annotation.
- Checked with Claude Code 2.1.356 and Codex 0.177.4 against the real gateway, a scripted model and configuration without a `context_manager` section: automatic registration, reduction and retrieval of an omitted line, then both opt-outs with no stored sources and no tool savings.
- Codex truncates long output before sending it. Mindctl cannot recover what Codex removed.
- In that two-step task the extra retrieval request outweighed the reduction, so total input grew. The benefit depends on results being resent over later requests.

### 6. Extend the bridge to local execution and session continuity

- [x] In `internal/contextbridge/execute_test.go` pin denied commands, path escapes, redirects to private networks, timeouts and partial batch failures. Implement `execute.go` and `index.go` for `ctx_execute`, `ctx_batch` and file/URL inputs to `ctx_index`. Use an explicitly approved local sandbox with environment isolation, workspace restrictions, resource limits and network off by default. Disable execution where isolation is unavailable. Validate allowed fetch destinations on every redirect. Index full results locally or upload only under explicit workspace policy. Return bounded stdout or ranked snippets with source IDs.
- [x] In `internal/contextbridge/session.go` and `session_test.go` capture approved lifecycle events, decisions, touched paths and outstanding tasks. Implement `ctx_resume` with a 2,048-byte summary and scoped detail lookup. Test restart, compaction, purge and concurrent projects. Add optional client hooks for tool redirection and resume where supported, with manual MCP calls elsewhere. Never override an approval or install hooks silently.
- [x] Test local-only sources through the same bridge search interface. Show pre-router byte reductions in `ctx_stats` separately. A command whose full result never reached Mindctl has no observed router delta, so it receives no additional USD credit.
- [x] Run `devenv shell -- go test ./...`, `devenv shell -- pnpm nx run dashboard:typecheck` and `devenv shell -- pnpm nx run dashboard:e2e`. Verify a real agent can run a batch, retrieve a precise failed assertion, resume after compaction and purge the source. Confirm the CLI and dashboard still report only committed router reductions.

Implementation notes:

- Approvals are per project in `~/.mindctl/context-approvals.json`, written by `mindctl context allow`. Unapproved tools are not offered.
- Nothing is uploaded. Command output, files, pages and notes use a local copy of the same encrypted store, so there is no upload policy. `ctx_index` with `text` still goes to the gateway.
- The sandbox is bubblewrap with a seccomp filter. The filter refuses Unix sockets, because a read-only mount does not stop a command from connecting to a socket in the project, such as a rootless Docker daemon's. macOS and Windows have no supported isolation, so execution is refused there.
- The project is read-only in the sandbox. Tests that write into the project fail there and need the normal shell.
- Tool redirection is a sentence added at session start. No hook makes a permission decision.
- Hooks are Claude Code only. Codex uses `ctx_note` and `ctx_resume` directly.
- Notes are shared by every session in a project. Output belongs to one bridge process and is deleted when it exits.
- Fetched HTML is indexed without removing markup.
- Checked with Claude Code 2.1.356 and Codex 0.177.4, the real gateway and a scripted model: both ran a batch and retrieved one failed assertion from 3,000 subtests. Claude Code also restored notes after `/compact` and purged them. Router savings stayed at zero.
