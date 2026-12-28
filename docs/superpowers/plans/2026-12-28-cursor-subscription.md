# Cursor subscription support in mindctl

Investigated 2026-12-28. Proposed implementation only.

**Decision** — Use existing harness control for coding tasks. For clients calling the inference gateway, prototype one explicitly selected, text-only local SDK agent using the subscriber’s personal key. Keep the integration disabled until billing, isolation and model selection are verified. If exact provider-native inference is required, wait for a documented subscription-backed inference endpoint.

## What works today

| Caller | Current path | Whose credentials pay |
| --- | --- | --- |
| Cursor IDE using the mindctl override | `cmd/mindctl/cursor_harness.go` points Chat Completions at mindctl. See the [routing decision](../../adr/20261023-route-cursor-through-chat-completions.md). | The gateway token authenticates the client. The selected upstream account funds the request. |
| Dashboard or management API running a Cursor thread | `internal/control/harness.go` launches `cursor-agent acp`. `internal/control/acp.go` probes models, sets the session model and handles permissions. | The agent uses its host login. A remote dashboard identity does not supply a Cursor login. |
| Inference client requesting a Cursor model | No Cursor adapter. `internal/config/types.go` validates protocols and auth. `internal/app/app.go` selects a client. Even a custom OpenAI-compatible ID goes through `internal/provider/openai/client.go` and expects Responses. | No supported way to spend Cursor quota by changing the base URL, alias, or OAuth mode. |

The inspected local config enables management control. Its providers and the persisted model allow-list contain OpenAI, Anthropic and DeepSeek. No Cursor agent executable was on the inspected shell PATH. Verify the service environment separately. No live account was charged or tested.

## Evidence and billing constraints

[Cursor documentation](https://cursor.com/docs) now redirects to Grok Build. The [API overview](https://docs.grok.com/build/agents-window/api.md) explicitly excludes standalone model inference from the agent APIs. The [SDK billing and tool controls](https://docs.grok.com/build/agents-window/sdk/typescript.md) document personal keys billed to the user's plan, service keys billed to the team, and a local empty tool allow-list. The SDK still runs an agent with its own context and lifecycle.

[Legacy Cursor plans](https://docs.grok.com/build/agents-window/account/pricing/legacy-cursor-plans.md) differ from [current plans](https://docs.grok.com/build/agents-window/models-and-pricing.md). Legacy Pro, Pro+, Ultra and Teams include a separate allowance for third-party models. Current plans exclude them from included usage. Overages, prepaid credit and team settings matter. A model appearing in discovery proves availability only. Do not promise included-only spending without an enforceable account-side cap.

## Ordered work

1. **Verify the existing agent path first.** In a disposable project under the intended subscriber's OS account, verify the legacy CLI login, refresh harnesses through `internal/api/control.go`, select a fixed returned model and run a supervised text prompt. Compare the account dashboard before and after with overages disabled. For the [current CLI](https://docs.grok.com/build/cli/headless-scripting.md), test a separate `management.control.harnesses` entry with ID `grok-build`, command `grok`, args `[agent, stdio]`. The built-in ID `cursor` is reserved. Check model switching and denial of tool requests. Document the verified variants in README.md. Stop here for dashboard-only usage.

2. **Prove the gateway path in isolation.** Pin the official [SDK Bridge](https://docs.grok.com/build/agents-window/sdk/bridge.md) for Go and verify its contract preserves an explicitly empty tool list distinctly from an omitted one. If it cannot, use a small pinned TypeScript SDK helper with `tools: []`. Verify applicable integration terms. Use a personal SDK key, one fixed eligible model and one fresh local agent per call. Confirm the SDK-tagged run debits the expected pool and identify any extra requests. Check a controlled denial without buying overages. If billing cannot be verified, keep this experimental and disabled.

3. **Contain each run.** Start with a private single-user gateway. Scope the personal key to its owner using existing account secret handling. Reject other callers and shared account rotation. Never read IDE session tokens, forward gateway credentials, or accept an arbitrary helper URL. Use private local IPC, a clean temporary home and workspace, minimal environment, no user rules, hooks, skills, MCP, custom tools or subagents. Deny tool callbacks, restrict filesystem access, cancel on disconnect, enforce time and concurrency bounds, and clean up children and session data. Fail closed if isolation cannot be enforced. Require authenticated per-user account binding and cross-user tests before shared deployment.

4. **Wire explicit model selection.** Add a dedicated `cursor-agent` protocol to `internal/config/types.go`, `internal/accounts/alias.go` and the factories in `internal/app/app.go`. Validate personal API-key configuration, reject unrelated passthrough modes and handle local transport without a fake HTTP base URL. Add a commented example to `config.example.yaml` using `explicit_only: true`, a distinct model name and a fixed SDK model ID. Cover the persisted `providers.yaml` overlay in `internal/config/providers_test.go`. Exclude Auto, classification, background tasks and implicit fallback. Leave subscription usage scheduling unchanged until a reliable quota source exists.

5. **Implement the limited adapter.** Add `internal/provider/cursoragent` against `internal/provider/provider.go`. Accept one plain user message initially. Reject tools, history, attachments, structured output and unsupported controls before dispatch. Normalize final text and actual usage into `internal/inference`. Reject streaming until ordered deltas, cancellation and terminal errors are verified. In `internal/executor`, prevent retries or paid fallback after uncertain dispatch, sanitize errors and distinguish unknown cost from zero. Keep model IDs, account attribution and reported usage observable without recording secrets.

6. **Release checks.** Use a fake bridge for success, empty tools on the wire, tool attempts, invalid key, unknown model, exhausted quota, timeout, disconnect, malformed events and concurrent callers. Exercise gateway requests through Chat Completions, Responses and Messages, asserting equivalent text or explicit rejection and zero calls for unsupported inputs. Verify normal routing still works with the feature off. Run focused Go tests under devenv, then the workspace test target. Repeat the billing check with an opted-in account. Roll back by disabling the provider, removing its allow-list entries and revoking the dedicated key. Existing Cursor threads and IDE settings should remain unchanged.
