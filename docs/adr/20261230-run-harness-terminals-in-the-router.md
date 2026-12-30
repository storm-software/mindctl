# Run harness terminals in the router

- Status: accepted
- Deciders: sullivanpj
- Date: 2026-12-30

Technical Story: Use a coding agent's own terminal interface from the dashboard and from any terminal, and move between it and the chat.

## Context and Problem Statement

The [threads](20261224-control-coding-agents-from-the-dashboard.md) that mindctl starts run without a terminal, and the [chats of other programs](20261228-show-routed-conversations-as-threads.md) run in one that mindctl does not own. So nobody can use an agent's own interface away from the desk where it started. Who owns the terminal, and how do it and the chat share a session?

## Decision Drivers

- Two writers break a conversation.
- One session, seen from several screens at once, also through the relay.
- The dashboard's content security policy stays as it is.

## Considered Options

- `mindctl serve` owns the terminal, and every screen is a viewer.
- Attach to the terminal that a person already has open.
- A separate process that owns the terminals and outlives the router.

## Decision Outcome

Chosen option: "`mindctl serve` owns the terminal", because it can then stop one writer before it starts the other, and the control API and relay already reach every screen. A terminal that belongs to another program cannot be shared without owning it.

- `internal/control/tty.go` starts the harness's interface on the thread's native session, after it ended the headless one. Closing it gives the session back. Settings, rewind and fork are refused in between. A chat of another program opens on a fork.
- Output is a numbered event of the thread's stream. The last 256 KiB are kept in memory only, and a new viewer gets them first. The smallest viewer sets the size.
- A message from the composer, `mindctl thread send` or A2A is pasted. Enter follows only when the message shows on the screen, because a question of the agent, such as whether to trust the folder, takes no text and Enter would answer it. Bracketed paste alone does not tell: Claude Code and Codex turn it on for that question too. While Claude Code starts it can also lose the Enter, so a message waits 5 seconds after the paste mode turned on.
- What is said in the terminal joins the transcript through the router, for agents that use it.
- The dashboard draws with xterm.js, which only loads when a terminal opens. `mindctl thread attach` uses the terminal it runs in.
- Cyclone UI's `agent-threads` has only a slot for the pane, and no terminal emulator.

### Which harnesses have one

A harness has a terminal if a session goes from headless to its interface and back with nothing lost. Checked on 2026-12-30 with real sessions:

| Harness                   | Command                         | Result                                                                       |
| ------------------------- | ------------------------------- | ---------------------------------------------------------------------------- |
| Claude Code 2.1.354       | `claude --resume <id>`          | Works, also for a fork and for a new session with `--session-id`             |
| Codex 0.177.4             | `codex resume <id> --no-daemon` | Works, also for a fork. A new thread needs a first turn without the terminal |
| Cursor Agent 2026.11.22   | `cursor-agent --resume <id>`    | No: its interface and its protocol keep separate histories                   |
| OpenCode, other ACP agents | —                               | Not checked, so no terminal                                                  |

`MINDCTL_LIVE_HARNESS=claude go test ./internal/control -run TestLiveTTY` checks it again after an update, also with `codex`.

### Positive Consequences

- A session that starts at a desk with `mindctl thread create --attach` goes on in the dashboard, and the other way around.

### Negative Consequences

- A leaked management token already meant that commands can run. Now it also types into a signed-in agent.
- An agent that does not use this router adds nothing to the transcript from its terminal, and mindctl cannot tell when it works. A message that arrives while the agent asks something fails, and has to be sent again.
- `/clear` in the terminal starts a session that mindctl does not know. The chat goes on from the one before.
- Turns in the terminal have no checkpoints. Rewinding to before them hands the transcript over instead of using the harness's own history.
- Codex no longer takes the `untrusted` policy in its interface, so a supervised thread is read-only there and asks for the rest.
- Replayed output can draw wrongly until the harness draws again, which a new viewer makes it do. An emulator in the router would fix that.
- A restart of the router ends open terminals. Windows has none yet.
