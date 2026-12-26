# Control coding agents from the dashboard

- Status: accepted
- Date: 2026-12-24

Technical Story: Give the router and dashboard the core functionality of [T3 Code](https://github.com/pingdotgg/t3code): threads, approvals, and remote control of the agent harnesses.

## Context and Problem Statement

Mindctl routed the model requests of coding agents but could not start or steer the agents themselves. How should the router run Claude Code, Codex, Cursor and OpenCode and let the dashboard control them, without weakening deployments that only want routing?

## Decision Drivers

- The router is one Go binary with an embedded dashboard. A second runtime or service would complicate every install.
- Management access so far exposed usage, accounts and configuration. Running agents exposes command execution.
- Users already have the agents installed and signed in.
- Transcripts hold source code and command output, so they need the encryption that request content has.

## Considered Options

- Drive the installed agents' own protocols from Go: Claude Code's `stream-json`, Codex's `app-server`, and the Agent Client Protocol for Cursor and OpenCode.
- Run T3 Code's server beside mindctl, or port it.

## Decision Outcome

Chosen option: "Drive the installed agents' own protocols from Go", because it adds no runtime or dependency and uses the logins that users already have. `internal/control` runs each agent as a child process and turns its messages into one set of thread events. The dashboard reads these as server-sent events and acts through `/v8/management/control/`, behind the existing management authentication.

T3 Code is a TypeScript application of its own, with its own server, storage and sign-in. Running it beside mindctl would mean two of each.

The API is off unless `management.control.enabled` is set, because it lets anyone with management access run commands as mindctl's user.

### Positive Consequences

- Threads can be started, approved and reviewed from any device that reaches the dashboard.
- Thread state is stored as encrypted documents in the existing SQLite database.
- Checkpoints are commits under hidden Git refs, so restoring files needs no copy of the repository and leaves the user's branch and index alone.
- Agents do not inherit the provider keys and other secrets that mindctl reads from its environment.

### Negative Consequences

- The Claude Code and Codex protocols belong to those tools and can change with any release. `internal/control/live_test.go` checks the real tools, but only on demand.
- With the setting on, a leaked management token means command execution on the router's machine.
- Agents are children of the router, so restarting it ends running turns.
- Threads are kept until deleted and do not follow `sqlite.retention`.
- Cursor and OpenCode cannot steer a running turn, and rewinding with them starts a new session from a transcript.
