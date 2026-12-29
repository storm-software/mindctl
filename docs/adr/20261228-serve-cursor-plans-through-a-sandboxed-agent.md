# Serve Cursor plans through a sandboxed agent

- Status: accepted
- Deciders: sullivanpj
- Date: 2026-12-28

Technical Story: Let gateway clients use a Cursor subscription, as described in the [plan](../superpowers/plans/2026-12-28-cursor-subscription.md).

## Context and Problem Statement

Agent threads can already run Cursor's own CLI with the login of the machine's user. A gateway client that names a Cursor model has no such path: Cursor documents its APIs as agent APIs and excludes standalone model inference. How can a gateway request use a personal Cursor plan without exposing the account or the machine?

## Decision Drivers

- Use only documented interfaces and a personal SDK key, never the IDE's session tokens.
- Keep one person's plan from paying for other callers.
- An agent started for a text request must not read files or run commands.
- Cursor may charge for a run that fails, so a run must not be repeated silently.

## Considered Options

- Run a local agent without tools through the SDK Bridge, from Go.
- Run the same agent through a TypeScript SDK helper.
- Offer only agent threads until Cursor documents an inference endpoint.

## Decision Outcome

Chosen option: "Run a local agent without tools through the SDK Bridge, from Go", as an experimental `cursor-agent` protocol that is off until configured. The bridge's contract keeps an empty tool list apart from an omitted one, which was the condition for not needing a TypeScript helper. Agent threads remain the first choice for coding work.

Each request starts one bridge in bubblewrap with an empty home and work folder, and removes both afterward. There is no unsandboxed fallback. The provider names one `owner`, its models must be `explicit_only`, and its errors are final: no account, model or SDK client retries them.

### Positive Consequences

- No new Go dependency: the bridge is spoken to in JSON over HTTP.
- The key, the user's files and the user's Cursor settings stay out of each other's reach.
- `provider.Error.Final` is available to any adapter whose failures may be charged.

### Negative Consequences

- Which allowance the runs use, and that the bridge enforces the empty tool list, are not verified with a live account. A tool call fails the run.
- Only one plain user message is accepted. Streaming, history, instructions and every Messages request are refused.
- It needs Linux with bubblewrap and a bridge of more than 100 MB that the user installs and updates.
- Everyone who has the static gateway token counts as the same client, so the owner check protects only private gateways.
- A process per request adds startup time, and runs go one at a time.

### Plan usage (added 2026-12-29)

The usage of a personal plan has no documented API. With `cursor` in `usage_sources`, the router exchanges the same personal key and calls the service behind `/usage`, as Cursor's CLI does with `--api-key`. This departs from "only documented interfaces" for reading alone, is off by default like the sources for Codex and Claude Code, and still never reads a login of the IDE or the CLI. The format comes from the CLI's own message definitions and was not checked with a real key.

## Links

- Related to [Route Cursor through Chat Completions](20261023-route-cursor-through-chat-completions.md)
- Related to [Control coding agents from the dashboard](20261224-control-coding-agents-from-the-dashboard.md)
