# Connect agents over A2A

- Status: accepted
- Deciders: sullivanpj
- Date: 2026-12-29

Technical Story: Let the agents on a machine talk to each other, let other programs use the threads of a machine, and use agents that run elsewhere.

## Context and Problem Statement

An agent that mindctl starts reaches its own workers only, over a REST API of mindctl's own. Programs outside have no documented way to start or follow a [thread](20261224-control-coding-agents-from-the-dashboard.md), and an agent that runs elsewhere cannot be a thread. Which protocol connects them, and how far does each caller reach?

## Decision Drivers

- One protocol for all three, that other vendors speak too.
- The Manager already holds the state of every thread. A second copy of it would go stale.
- A message from another agent is untrusted input, and can cause commands to run.
- No new dependency for what the standard library can do.

## Considered Options

- The Agent2Agent protocol (A2A) 1.0, with the JSON-RPC binding written by hand.
- A2A with `github.com/a2aproject/a2a-go/v2`.
- More REST routes of mindctl's own.

## Decision Outcome

Chosen option: "A2A with the binding written by hand", because it is one protocol for every direction, and the SDK adds gRPC, protobuf and genproto to `go.mod` and has a task store and an event queue that would duplicate the Manager's state.

- `internal/a2a` has the types, the server and the client of version 1.0. Only JSON-RPC is served, with server-sent events for the two streaming methods. Another version is refused.
- A machine is an agent, a thread is a context, and a turn is a task. Tasks are read from the threads in `internal/control/a2a.go` and are not stored. A task's ID is the thread's ID and the ID of the message that started the turn. The message's ID alone would not do, because a fork has the messages of its source.
- `/v8/management/control/a2a` serves clients with the management token, also for paired machines under `on/{device}/`. `/v8/agent/a2a` serves the agents that mindctl started and replaces the REST routes there. `mindctl thread` uses it for them, and the management API at a terminal.
- `internal/control/a2a_harness.go` makes an outside agent a harness like the others, by the URL of its card. If that agent is another mindctl, its approvals appear here as approvals.
- `management.control.a2a.enabled` turns on the endpoint, the public card and the wider reach of agents. Without it an agent reaches its own workers, as before.

What a caller may do:

- A thread that is started over A2A is supervised, or has at most the permission of the thread that calls.
- An agent's message is always a turn of its own and never steers a running one. A notice before it names the thread that wrote. A thread takes 30 of them in an hour, so that two agents cannot keep each other busy.
- An agent answers approvals only of tasks that it started, and only if it has full access itself. Otherwise a supervised agent could start a worker and approve there what it would have to ask for. It can answer any thread's questions, with text.
- An agent cancels only tasks that it started. Conversations of other programs can only be read.
- The public card names no projects, harnesses or machine. Those are in the extended card, which needs the token. URLs in messages are not fetched.

### Positive Consequences

- `mindctl thread wait` follows a stream and no longer asks every two seconds.
- An outside agent appears in the dashboard and in `mindctl thread create --agent` like an installed one.

### Negative Consequences

- With `a2a.enabled`, a supervised agent can ask a thread with full access to do something. The transcript shows who asked, but nothing stops it. This is why it is off by default.
- An agent that answers with a stream only in part, or not at all, cannot be used. Push notifications, gRPC, HTTP+JSON, version 0.3 and signed cards are left out until a peer needs them.
- `ListTasks` reads the transcript of every thread that the caller reaches.
- Who started a task is not stored. After a restart, an agent can no longer cancel or approve what it had started.

## Compatibility

`cmd/mindctl/e2e/a2a.mjs` runs the project's [compatibility kit](https://github.com/a2aproject/a2a-tck) on demand, with `TCK=<clone>`. On 2026-12-30 (UTC), at commit `5e6f37c` of the kit with JSON-RPC only, no MUST or SHOULD check failed: 65 and 6 passed. The kit counts 26 MUST checks as skipped, 17 as not tested and 7 as manual. Most of the skipped ones are for push notifications and for the other two bindings.

- One MAY check fails: a `contextId` that the client made up is refused.
- The script leaves out six tests. Five need an agent that returns the kit's own files or texts, or no task. `CORE-MULTI-002a` asks for an error for an unknown `contextId` and then counts that error as a failure.
- A proxy in the script adds the token, tells the stand-in agent what to do, and corrects parameter names that the kit sends in snake case.
- The kit found one fault, now fixed: files of a media type that the card does not name were accepted if they held text.
