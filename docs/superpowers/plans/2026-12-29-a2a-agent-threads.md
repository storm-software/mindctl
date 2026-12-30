# A2A between mindctl agents and threads

Make every machine that runs mindctl an [A2A](https://a2a-protocol.org/latest/) v1.0 agent whose threads other agents can start, message, follow and cancel. Let any outside A2A agent be used as a thread or a worker. Move the agents that mindctl starts onto the same protocol, so that they can reach every thread on their machine and not only their own workers.

This is built. The [ADR](../../adr/20261229-connect-agents-over-a2a.md) says where it differs from this plan: task IDs also name the thread, and an agent needs full access to answer approvals.

## What exists today

- `internal/control` runs Claude Code, Codex, Cursor and OpenCode as child processes and turns their messages into one set of thread events. A `harness` opens a `session` (`Start`, `Steer`, `Interrupt`, `Answer`, `Close`).
- `/v8/management/control/` serves threads to the dashboard behind management authentication, and only when `management.control.enabled` is set. `on/{device}/…` forwards a request to a paired machine over its relay connection.
- `/v8/agent/` serves `mindctl thread` to an agent that mindctl started. The token in `MINDCTL_AGENT_TOKEN` reaches that thread's workers only. A worker gets no token, so workers do not start workers. `thread wait` polls every two seconds.
- `Manager.Subscribe(threadID)` streams a snapshot and then every change as JSON messages of type `thread`, `item`, `append`, `commands` and others.
- Thread state is stored as encrypted documents in SQLite. There is no table per concept.

## How A2A maps onto mindctl

| A2A | mindctl |
| --- | --- |
| Agent | One machine's `control.Manager`. One Agent Card per machine. |
| Skill | An installed harness: claude, codex, cursor, opencode, and configured ones. |
| `contextId` | Thread ID. A message without one starts a thread. |
| Task | One turn of a thread. |
| Task ID | The ID of the message that starts the turn. `advance` already gives the turn's user item that ID, so a queued message has a task before its turn starts. |
| Artifact `reply` | The turn's last assistant text, streamed with `append`. |
| Artifact `changes` | A data part with the branch, the base, the changed files and the pull request URL. |
| `CancelTask` | `Interrupt` for the running turn. `Queue` with remove for a queued message. |

Task states follow from the thread:

| Thread | Task state |
| --- | --- |
| The message is in `Queue` | `TASK_STATE_SUBMITTED` |
| `running` | `TASK_STATE_WORKING` |
| `waiting` | `TASK_STATE_INPUT_REQUIRED` |
| The turn ended | `TASK_STATE_COMPLETED` |
| The turn ended with `Error` | `TASK_STATE_FAILED` |
| The turn was interrupted, or the message was removed from the queue | `TASK_STATE_CANCELED` |
| The message was refused before it was queued | `TASK_STATE_REJECTED` |

Tasks need no storage of their own. A task is read from the thread and the items of its turn.

## Decisions

- **The binding is written by hand**, in about 500 lines of standard library, as the Agent Client Protocol and the Codex app-server protocol are. `github.com/a2aproject/a2a-go/v2` (v2.9.0) is not used: it adds gRPC, protobuf and genproto to `go.mod`, and its task store and event queue would duplicate the state that the Manager holds.
- **Only the JSON-RPC binding is served**, with server-sent events for the two streaming methods. The specification requires one binding, not all three.
- **Only version 1.0 is spoken.** Another `A2A-Version` is answered with `VersionNotSupportedError`.
- **An agent that mindctl started may read and message every thread on its machine.** Routed threads stay read-only. Starting workers keeps today's rules.
- **The REST routes of `/v8/agent/` are removed** once `mindctl thread` uses A2A. Two APIs for the same thing would both need care.
- **It is off by default**, behind `management.control.a2a.enabled`, because it is another way to run commands on the machine.

## Global constraints

- No new Go dependency and no new table.
- Existing control code changes in one place only: `Manager.Send` returns the ID that it gives the message.
- `apps/web/src/components/ui/agent-threads` is generated from Cyclone UI. Nothing in this plan edits it.
- Enum values and field names are those of v1.0 (`TASK_STATE_*`, `ROLE_USER`, `supportedInterfaces`). No v0.3 names.

## Safety

- A thread that is started over A2A gets the `supervised` permission, or at most the permission of the thread that calls. Message metadata cannot raise it.
- A message from another agent is untrusted input. It is always queued as a new turn and never steers a running one.
- Only the caller that started a task may answer its approvals over A2A. Other agents can answer its questions with text, and nothing else.
- A message from an agent is preceded by a `notice` item that names the sending thread, so the transcript shows who wrote it without a change to the generated components.
- Each thread accepts a limited number of messages from agents per hour (start with 30), so two agents cannot loop. `maxWorkers` and "workers do not start workers" stay.
- A token for an outside agent comes from `token_env`, never from the configuration file. File parts that carry a `url` are not fetched.
- The public Agent Card names the agent, its endpoint and its security scheme. Harnesses and projects are in the extended card, which needs authentication.

## Implementation order

### 1. Protocol package `internal/a2a`

- [x] `types.go`: `AgentCard`, `AgentInterface`, `AgentCapabilities`, `AgentSkill`, `SecurityScheme`, `Message`, `Part` (one of `text`, `raw`, `url`, `data`, with `mediaType` and `filename`), `Task`, `TaskStatus`, `Artifact`, `StreamResponse` (one of `task`, `message`, `statusUpdate`, `artifactUpdate`), `SendMessageRequest` with its configuration, and the request and response types of `GetTask`, `ListTasks`, `CancelTask` and `SubscribeToTask`.
- [x] `errors.go`: `TaskNotFoundError`, `TaskNotCancelableError`, `UnsupportedOperationError`, `ContentTypeNotSupportedError`, `VersionNotSupportedError` and the JSON-RPC ones, with their codes from the specification.
- [x] `server.go`: `Handler(agent Agent) http.Handler`. It reads one JSON-RPC request with `http.MaxBytesReader`, checks `A2A-Version`, calls the method, and writes a JSON response or a `text/event-stream` in which each `data:` line is a JSON-RPC response that holds a `StreamResponse`. A stream ends after the task's last event, on a closed request, and after 15 minutes, like `controlEvents`.
- [x] The `Agent` interface: `Card(extended bool)`, `Send`, `Get`, `List`, `Cancel`, `Subscribe`. `Subscribe` returns a channel of `StreamResponse` and a function that stops it.
- [x] `client.go`: `Fetch(ctx, cardURL)`, and a `Client` with `SendMessage`, `SendStreamingMessage`, `GetTask`, `ListTasks`, `CancelTask` and `SubscribeToTask`. It sends a bearer token if it has one, and uses the first interface of the card whose binding is `JSONRPC`.
- [x] `a2a_test.go`: the client against the server over `httptest`, with a fake `Agent`. It covers a blocking send, a stream, a cancel, an unknown task and a wrong version.

### 2. Serve threads over A2A

- [x] `Manager.Send` returns the message ID. Update its callers.
- [x] `internal/control/a2a.go` implements `a2a.Agent` on a view of the Manager that knows who calls: someone with management access, or the thread of an agent.
- [x] `Send` without a `contextId` starts a thread as `StartWorker` does. Its options are in `metadata.mindctl`: `project`, `agent`, `model`, `name` and `members`, which are the fields of `NewWorker`.
- [x] `Send` with a `contextId` queues the message on that thread. With the `taskId` of a task in `TASK_STATE_INPUT_REQUIRED` it answers the pending request: a data part `{requestId, decision}` for an approval, text for a question.
- [x] `Send` with the `taskId` of the running task steers it, where the harness can and the caller has management access. Otherwise it queues.
- [x] Text parts become `Message.Text`. `raw` parts become `Message.Files`. Other parts are refused with `ContentTypeNotSupportedError`.
- [x] A send that does not ask to return immediately waits until the task ends or needs input.
- [x] `Get` and `List` build tasks from threads and their items. `List` filters by `contextId` and state and pages by the time of the last change. `historyLength` cuts the messages that a task carries.
- [x] `Subscribe` follows `Manager.Subscribe(threadID)` and translates: a `thread` message whose status changed becomes a `statusUpdate`, an `append` to the turn's assistant item becomes an `artifactUpdate` of `reply` with `append`, and the end of a turn sends `changes` and the last status.
- [x] A task in `TASK_STATE_INPUT_REQUIRED` carries the pending `Request` as a data part of its status message.
- [x] Routed threads (`Source` is `router`) answer `Get` and `List`. Sending to one and cancelling one return `UnsupportedOperationError`.
- [x] Mount the handler as `a2a` in `serveControl` (`internal/api/control.go`). `/v8/management/control/a2a` then has management authentication, the `control.enabled` gate, and `on/{device}/a2a` for paired machines, without further code.
- [x] `GET /.well-known/agent-card.json` in `internal/app/app.go`, without authentication. The interface URL is built from the request's host. `capabilities` reports streaming and the extended card, and no push notifications.
- [x] `ControlConfig.A2A.Enabled` in `internal/config/types.go`, validated to need `control.enabled`, and described in `config.example.yaml`.
- [x] `internal/control/a2a_test.go`, with the fake harness of `fake_test.go`: a new thread, a second message on it, a stream of a turn, an approval answered over A2A, a cancel, and a refused send to a routed thread.

### 3. Outside A2A agents as harnesses

- [x] `HarnessConfig` gains `a2a`, the URL of an Agent Card, and `token_env`. An entry has either `command` or `a2a`.
- [x] `internal/control/a2a_harness.go`: `openA2A(cardURL, token)` returns a `session`. `Start` calls `SendStreamingMessage` and turns the stream into `event` values. `Interrupt` calls `CancelTask`. `Answer` sends a message with the task's ID. `TASK_STATE_INPUT_REQUIRED` becomes a question `Request`. `Steer` is not offered.
- [x] The remote `contextId` is kept in `Thread.Native`, so that a thread continues its remote conversation after mindctl restarts. A stream that breaks is taken up again with `SubscribeToTask`.
- [x] The harness offers the `supervised` permission only, no plan mode and no accounts. Its probe fetches the card, and reports the card's error as `Harness.Error`.
- [x] Text and data parts of artifacts become assistant items. File parts are listed by name.
- [x] Pass the new entries from `internal/app/app.go` to the Manager, beside the `ACPAgent` ones.
- [x] Test: a thread whose harness is `openA2A`, pointed at the A2A endpoint of a second Manager that runs the fake harness. One test covers both directions.

A harness like this appears in the dashboard's picker and in `mindctl thread create --agent <id>` with no further work, because both read `Harnesses()`.

### 4. Agents talk through it

- [x] Mount the handler at `/v8/agent/a2a` behind the thread token of `threadEnv`. The caller is that thread.
- [x] For a thread, `List` and `Get` reach every thread of the machine. `Send` reaches every thread that is not routed. A send without a `contextId` starts a worker under today's rules.
- [x] Add the `notice` item that names the sender, and the hourly limit per receiving thread.
- [x] `cmd/mindctl/thread.go` calls the endpoint through `a2a.Client`. `thread wait` follows `SubscribeToTask` in place of the poll. `thread list --all` lists the machine's threads, and `thread send` accepts any of them.
- [x] Update the help text of `mindctl thread`, which is what tells an agent how to use it.
- [x] Remove the REST routes of `internal/api/agent.go` and their tests.
- [x] End-to-end test in `cmd/mindctl/e2e`: one thread's agent starts a worker, messages a thread that is not its worker, and waits for both.

### 5. Document and check

- [x] An ADR in `docs/adr` that records the protocol, the hand-written binding and the wider reach of agents.
- [x] A README section: how to turn it on, where the card is, how to add an outside agent.
- [x] Run the A2A project's TCK against a local router, on demand like `internal/control/live_test.go`, and note its result in the ADR.

## Skipped until needed

- The gRPC and HTTP+JSON bindings: add them when a client cannot speak JSON-RPC.
- Push notifications: add them when a caller cannot hold a stream open.
- Version 0.3 and signed Agent Cards: add them for the first peer that requires them.
- A card per thread or per harness: add it if a client cannot address a thread by its `contextId`.
- Showing the sender inside the message in the dashboard: this needs a change to the agent-threads component in the cyclone-ui repository. Until then the `notice` item says it.
