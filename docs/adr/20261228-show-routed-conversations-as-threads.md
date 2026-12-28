# Show routed conversations as threads

- Status: accepted
- Deciders: sullivanpj
- Date: 2026-12-28

Technical Story: Show every conversation that goes through the router in Agent threads, not only those that mindctl started.

## Context and Problem Statement

[Agent threads](20261224-control-coding-agents-from-the-dashboard.md) show the agents that mindctl runs. Claude Code, Codex and Cursor in a terminal or an editor also send every message through the router, but they do not appear. How can their conversations be shown as threads, without slowing them down and without showing anything twice?

## Decision Drivers

- A reply must never wait for the dashboard.
- Each request repeats the whole conversation, in a form that programs change: they inject reminders, compact the history and start subagents.
- The program owns its conversation. Two writers would break it.
- The conversations are private. They must not appear to others by an upgrade alone.

## Considered Options

- The executor reports each request and its result, and the control manager builds the thread from them.
- Read the session files that Claude Code and Codex keep.
- Build the threads from the stored turns when someone opens the dashboard.

## Decision Outcome

Chosen option: "The executor reports each request", because it is live, works for every program and machine that uses the router, and needs no second store.

- `executor.Service.SetObserver` passes the start and the end of each request to `control.Manager.Observe`, a queue that drops when it is full. A drop loses nothing for long: the next request repeats the conversation.
- `internal/api/client.go` reads the program, its session ID and its subagent from the request. Requests that a program makes for itself, such as for a title or a summary, are marked and left out. None of this is sent upstream.
- `internal/control/routed.go` gives each part of a conversation an ID that follows from its text, or the call ID of a tool. Only what follows the last known part is added, so retries add nothing. After a compaction only what is new is added.
- The thread has the source `router`. Sending, stopping, rewinding, the terminal and Git changes are refused on it. A fork continues in a copy, through the harness's own `--resume --fork-session` or `thread/fork`.
- The session files are only read for the folder a session runs in, which gives the project.
- `management.control.routed_threads` turns it on.

### Positive Consequences

- Everything that works on threads, such as search, pins, settling and the phone app, works on these too.
- A thread that mindctl runs is never shown twice, because its session is known.

### Negative Consequences

- What programs inject is recognized by its wording. When a program changes that, injected text can show as a message until mindctl follows.
- A transcript is stored a second time beside the stored turns. It is encrypted, and follows `sqlite.retention`.
- A program that sends no session ID is recognized by how its conversation starts, so two that start alike at the same time share a thread.
