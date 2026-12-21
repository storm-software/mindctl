# Mindctl Dashboard and Router Operations Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give operators a local or remote dashboard for router activity, active agents and approvals, plus a temporary way to back up router logs independently.

**Architecture:** Build one private dashboard application and serve its assets from either the router or a standalone Mindctl process. Each router connects outbound and publishes a filtered view of its own state. Log uploads go straight from the router host to the selected destination.

**Tech Stack:** Nx, pnpm, Vite, React, TypeScript, Cyclone UI, Go, SQLite, HTTPS and server-sent events (SSE).

**Spec:** [Scope and proposed defaults](#scope-and-proposed-defaults) in this document.

## Global Constraints

- Preserve existing local operation, management authentication and routing behavior. Remote publishing and backups start disabled.
- No router listener exposed for remote monitoring. A stalled receiver, uploader or browser must never stall inference.
- Keep credentials, raw prompts, tool arguments, request bodies and transcripts out of activity events. Keep secrets out of browser builds and command arguments.
- Work only in Mindctl-owned sources. Run project commands through `devenv shell --` and use workspace Nx targets where available.

## Review Focus

- Can a viewer see a different router's data after switching routers, signing out or reconnecting?
- Can a stale event reopen a resolved approval, or cause a disconnected agent to look active?
- Does a clean binary release actually include the dashboard under its nested URL?
- Can trace rotation, a partial write or an ambiguous upload result silently lose records?
- Can an uploader restart extend its original authorization window?

## Scope and proposed defaults

| User need | First release | Boundary |
| --- | --- | --- |
| Dashboard on another machine | Same UI at `/dashboard/` in both modes. Remote server accepts multiple named routers. | Preserve account changes and config inspection locally. Remote mode starts read-only with usage, models, sanitized health and activity. |
| Temporary backup | Explicit one-shot or time-limited follow process on the router host. Support a directory or mounted share and an S3-compatible bucket with custom endpoint and prefix. | Back up Mindctl JSONL traces. No continuous daemon, database copy, deletion, or automatic debug enablement. |
| T3 Code-style tracking | Pending queue, resolution history, active sessions and parent/child agents, with live updates and source coverage. | Decisions stay in the originating client. A future decision channel requires explicit provider support and separate authorization. |

These are proposed product choices. In particular, confirm destination protocols and whether remote administration or responding to approvals is needed before expanding those interfaces.

```text
Router host                                      Dashboard host
client hooks ──► authenticated activity intake
inference ─────► local activity store
                       ├──► local management UI
                       └──► outbound HTTPS ─────► receiver + latest state
                                                         │
                                              authenticated API + SSE
                                                         ▼
                                                  remote browser

trace files ──► temporary backup process ──► chosen directory or bucket
```

The dashboard can run without provider keys or a local router. The router owns recovery data. The receiver stores only the latest authorized snapshot per router, including a bounded recent history. It marks old data stale and removes it on expiry or unpairing.

## Evidence and design references

- [Current dashboard](../../../internal/api/dashboard.go) embeds static files and handles OIDC under the same prefix. [Browser code](../../../internal/api/dashboard/app.js) calls the same-origin management API. [App wiring](../../../internal/app/app.go) already separates management authentication from inference.
- [Session keys](../../../internal/api/session.go) and [routing sessions](../../../migrations/007_routing_sessions.sql) serve model affinity. Shared client IDs and first-message hashes do not establish parentage or process liveness. [Codex hooks](../../../cmd/mindctl/codex_hooks.go) already register SessionStart and Stop for status reporting.
- [Debug traces](../../../internal/debugtrace/debugtrace.go) are private per-process JSONL files. Optional request bodies live in adjacent directories. The [management log API](../../../internal/api/management.go) reads this directory too.
- T3 Code at [26912a9](https://github.com/pingdotgg/t3code/tree/26912a9cda9a34e5dbaa8898bf3abe3b52893332) models [approval capabilities and request IDs](https://github.com/pingdotgg/t3code/blob/26912a9cda9a34e5dbaa8898bf3abe3b52893332/packages/contracts/src/orchestrationV2.ts), [updates requests and subagents by ID](https://github.com/pingdotgg/t3code/blob/26912a9cda9a34e5dbaa8898bf3abe3b52893332/packages/client-runtime/src/state/orchestrationV2Projection.ts), and [links child threads to parents](https://github.com/pingdotgg/t3code/blob/26912a9cda9a34e5dbaa8898bf3abe3b52893332/packages/provider-core/src/server/subagentProjection.ts). Adopt those behaviors without taking ownership of running the agents.

## Delivery sequence

Start task 1 first to establish what can actually be tracked. Tasks 2 and 6 can ship independently. Task 3 uses task 1. Task 4 joins 2 and 3. Task 5 adds remote delivery to the same screens. Finish with task 7. Each task is a separate reviewable change.

### 1. Prove which lifecycle events are observable

**Files** — `cmd/mindctl/{codex_hooks,claude_harness,cursor_harness}.go`, new `internal/activity/testdata/` and `docs/cli/activity-coverage.md`.

- [ ] Record sanitized fixtures from supported versions of Codex and Claude Code and check Cursor coverage. Exercise a command approval, denial, cancellation, child agent, idle turn and client exit. Compare client events with what crosses the router.
- [ ] Write failing fixture tests for stable session, agent, parent and approval IDs, request and resolution pairing, and missing capabilities. Include two children sharing a routing session.
- [ ] Publish a per-client capability matrix. Identify one supported event source for each promised lifecycle. Where hooks omit decisions, evaluate a documented client event stream or opt-in adapter. Never infer approval from a tool call, silence or tool success.
- [ ] Require one real pending-to-resolved approval and one real parent/child lifecycle before claiming complete support. If unavailable, label gaps explicitly and ship only verified signals for that client. Commit fixtures and coverage.

### 2. Extract the dashboard with local parity

**Files** — new `apps/dashboard/{project.json,package.json,vite.config.ts,index.html,src/}`, `pnpm-workspace.yaml`, lockfile, TypeScript references, `cmd/mindctl/project.json`, `internal/api/dashboard.go`, `internal/api/dashboard/`, `Dockerfile`, `.github/workflows/release.yml` and `.goreleaser.yaml`.

- [ ] Capture browser tests against the existing UI for token and OIDC login, sign-out, usage filters, models, quota, config display, credential enable/disable, token refresh and cooldown reset. Add a failing test for the new production asset bundle.
- [ ] Add `apps/*` to pnpm and a private Nx project named `dashboard` with serve, build, typecheck, test and e2e targets. Use [Vite's nested base](https://vite.dev/guide/build.html#public-base-path) of `/dashboard/`. Proxy the management and OIDC paths in development. Keep browser API calls same-origin.
- [ ] Move rendering into React feature modules with a typed management client and auth boundary. Verify published Cyclone UI versions and theme setup against the sibling checkout. Use its tabs, table, cards, badges, charts and dialogs. Test styles under the existing content security policy.
- [ ] Stage clean production output in an ignored embed directory under `internal/api/dashboard/`. Exclude generated assets from source inputs and hash dashboard sources and lockfile for Go builds. Keep a tracked fallback page for direct Go builds without assets. Fail release packaging if the production manifest or referenced assets are absent.
- [ ] Wire the dashboard build before Nx Go builds, Docker's Go stage and each GoReleaser build path. Retain OIDC handlers and security headers. Run parity tests against the built binary before deleting the handwritten assets. Commit the extraction.

### 3. Store live activity independently of routing affinity

**Files** — new `internal/activity/{event,projector,store}.go`, next available numbered SQL migration under `migrations/`, `internal/storage/sqlite/activity.go`, `internal/api/activity.go`, `internal/app/app.go` and client adapters from task 1.

- [ ] Write failing replay tests covering duplicate delivery, terminal events arriving first, reused IDs across principals, multiple approvals per agent, orphan children, process restart and lost heartbeats.
- [ ] Define a versioned event containing source, event ID, source sequence when available, session ID, optional agent/parent/request IDs, kind, occurrence time and allowlisted metadata. Derive principal and router identity from authentication. Scope IDs by owner, source and session incarnation.
- [ ] Persist deduplication keys, current sessions, agents and approvals with a monotonic local revision in one transaction. Index pending requests and last activity. Prune resolved history under a configurable retention limit. Never store payload bodies for display.
- [ ] Model session and agent states as running, waiting, idle, ended or unknown. Track approval state separately as pending, approved, denied, cancelled, expired or unknown. A turn stop can mean idle. A missing heartbeat indicates uncertainty. Close unresolved items as unknown on confirmed session end without a decision.
- [ ] Add scoped, authenticated event intake and opt-in hook registration with uninstall support. Preserve existing hooks and terminal output. Bound delivery time and report dropped events. For uninstrumented clients show only observed requests and last seen.
- [ ] Replay fixtures through the real intake and SQLite store, restart and assert identical counts and ownership. Commit the activity backend.

### 4. Show approvals and active agents locally

**Files** — `internal/api/management.go`, new `internal/api/activity_stream.go`, `apps/dashboard/src/{activity,approvals,sessions}/`.

- [ ] Test a snapshot racing a live update, a dropped connection, a revoked login and a pending request on a child agent.
- [ ] Expose authenticated `GET /v8/management/activity` and `GET /v8/management/activity/events`. Return a revisioned snapshot and stream revision notifications using authenticated fetch. Re-fetch on gaps, reconnect or lost history. Never place bearer tokens in URLs.
- [ ] Use one [React external store](https://react.dev/reference/react/useSyncExternalStore) per authorized router view. Clear state on logout or router change. Display pending age, request type, source, session, agent, last seen, resolution and coverage. Link a child request directly to its agent and parent.
- [ ] Evaluate `@cyclone-ui/agent-approval` and `@cyclone-ui/subagent` in read-only mode. Use Cyclone cards and badges if those packages require decision controls. Separate live, stale and recently seen counts. Show where to respond.
- [ ] Test keyboard navigation, narrow and wide layouts, two simultaneous approvals and stale recovery. Commit the local UI.

### 5. Host the dashboard on another machine

**Files** — new `cmd/mindctl/dashboard.go`, `internal/dashboard/{server,receiver,publisher}.go`, `cmd/mindctl/main.go`, `internal/config/{types,load}.go`, `config.example.yaml`, `internal/app/app.go`, `internal/api/dashboard.go`.

- [ ] Write a two-process test with distinct viewer and publisher credentials. Require rejected cross-router writes, unauthorized reads, expired tokens, oversized bodies and stale revisions.
- [ ] Add proposed `mindctl dashboard serve` with independent config validation, loopback binding by default, TLS or a documented HTTPS reverse proxy, viewer token or OIDC, and router-scoped viewer grants. Reuse the embedded UI and existing login flow. Register the dashboard host's OIDC redirect URI.
- [ ] Configure router-side `dashboard.remote.url`, `router_id` and `token_env`. Pair each router with its own revocable publish-only credential. Require verified HTTPS off loopback. Do not forward management credentials or proxy arbitrary management paths.
- [ ] Publish a versioned, size-bounded snapshot on connect and changes to `PUT /v1/routers/{id}/snapshot`. Send heartbeats every 15 seconds and mark offline after 45 seconds by default. Use durable revisions, an explicit reset on re-pairing, idempotent retries, backoff with jitter and a single replaceable queued snapshot.
- [ ] Serve authorized views through the same UI data contract and advertise available capabilities. Disable unsupported operations server-side. Test receiver restart, certificate failure, credential rotation and reconnect while inference continues. Commit remote mode and setup instructions.

### 6. Add a temporary log backup agent

**Files** — new `cmd/mindctl/backup.go`, `internal/backup/{source,checkpoint,directory,s3}.go`, `cmd/mindctl/main.go`, `internal/debugtrace/debugtrace.go`, `config.example.yaml`.

- [ ] Test a synthetic log directory containing valid traces, partial lines, symlinks, unrelated JSONL, saved bodies and planted secrets. Assert the exact files and fields allowed to leave the host.
- [ ] Add proposed `mindctl backup logs --to <destination>` for a single pass and `--follow --duration 30m` for a bounded foreground agent. Add dry-run, cancellation and a summary of uploaded, skipped and failed records. Report when debug tracing produced no files.
- [ ] Read only regular Mindctl trace files under the router user's log directory without following links. Validate and sanitize complete JSONL records using an allowlist. Document that backups contain sanitized traces. Never recurse or read the database. Reject destinations inside the source tree.
- [ ] Implement a destination interface for atomic directory writes and authenticated S3-compatible uploads. Load credentials from the environment or a credential provider. Use deterministic object keys scoped by router, file identity, byte range and checksum. Verify stored content before advancing a private checkpoint.
- [ ] Persist an absolute deadline for follow mode. Bound retries, memory and bandwidth. Stop network activity at expiry or cancellation. Handle truncation, rotation and partial final records explicitly. Preserve source files and report gaps or incomplete delivery with a nonzero exit.
- [ ] Interrupt an upload after remote acceptance, resume and restore into an empty directory. Verify checksums, order, deduplication and deadline enforcement against both destinations. Commit the agent and recovery guide.

### 7. Prove the release and document operations

**Files** — `README.md`, `config.example.yaml`, new `apps/dashboard/e2e/` scenarios and release smoke tests.

- [ ] Run the following from a clean checkout after adding the proposed targets. The current `mindctl:test` runs only the CLI package, so include the full Go suite.

```sh
devenv shell -- pnpm exec nx run-many -p dashboard -t typecheck test build
devenv shell -- pnpm exec nx run mindctl:test
devenv shell -- go test ./...
devenv shell -- pnpm exec nx run mindctl:build
devenv shell -- pnpm exec nx run dashboard:e2e
```

- [ ] Smoke-test the packaged binary and container. Run a router and dashboard on separate hosts with inbound router access blocked from the dashboard. Verify login, live child approval, local resolution, disconnect, restart and recovery with two router identities.
- [ ] Stop the dashboard and backup destination during inference. Verify bounded resource use and compare routing latency with both features disabled. Confirm backup expiry and successful restore independently.
- [ ] Document pairing, access revocation, coverage limits, trace privacy, retention, restore and rollback. Disable publishing, stop the backup process and remove only managed hooks to return to local-only operation. Verify local access and routing after rollback. Commit release checks and operator guidance.
