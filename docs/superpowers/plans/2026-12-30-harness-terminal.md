# Harness terminal in the threads view, with remote control

Planned and built 2026-12-30, except the Cyclone UI release: `apps/web` has its slot by hand until then. See [the decision](../../adr/20261230-run-harness-terminals-in-the-router.md) for what turned out differently.

**Decision** — `mindctl serve` owns the PTY of a harness TUI, and every screen is a viewer of it: the dashboard through xterm.js, and a local terminal through `mindctl thread attach`. Every thread can open its session as a TUI. The xterm pane lives in mindctl; Cyclone UI's `agent-threads` only gets a slot for it. Typing into the TUI is allowed under the existing `management.control.enabled` switch.

## What works today

- Threads mindctl starts run headless: `stream-json` for Claude Code, `app-server` for Codex, ACP for Cursor and OpenCode (`internal/control/harness.go`). They have no terminal to show.
- A harness someone runs in their own terminal appears as a read-only `source: "router"` thread (`internal/control/routed.go`). Mindctl does not own that terminal, so it can neither show it nor type into it.
- The thread shell (`internal/control/terminal.go`) runs one command at a time with `TERM=dumb`, and `screen.go` strips escape sequences. It cannot carry a TUI.
- The thread view is `apps/web/src/components/ui/agent-threads`, copied from the Cyclone UI registry (`agent-threads` 0.0.13). It has no slot for a pane of mindctl's own, and a registry update overwrites local edits.

## What the references do

- [Orca](https://github.com/stablyai/orca): a daemon owns every PTY and runs the agent's TUI in it. Windows, mobile and the `orca terminal read/send/wait` CLI are viewers. A headless xterm in the daemon builds the snapshot a late viewer gets.
- [T3 Code](https://github.com/pingdotgg/t3code): `terminal.open`, `attach`, `write`, `resize` and `close` in `apps/server/src/terminal/Manager.ts`. Attach returns a bounded history snapshot, then numbered output. The smallest viewer sets the size, so every viewer sees the whole TUI. `OutputProtocol.ts` adds flow control per link.
- Taken from both: the server owns the PTY; snapshot, then numbered output; the smallest viewer sets the size.
- Not taken at first: the headless emulator, flow control, and a PTY host that outlives the server. See "Left out".

## One session, one writer

The [routed threads decision](../../adr/20261228-show-routed-conversations-as-threads.md) holds that two writers break a conversation. So:

- Opening the terminal closes the thread's headless session, then starts the harness's TUI on the same native session.
- If a turn is running, opening waits for it to end or asks to interrupt it.
- Closing the terminal ends the TUI. The next message from the composer reopens the headless session, as a settings change does today for harnesses that are not `perTurn`.
- A routed thread belongs to a program mindctl cannot stop. Its terminal opens on a fork, which `ForkThread` already makes with `--resume --fork-session` or `thread/fork`.

## Ordered work

1. **Cyclone UI slot.** In `cyclone-ui/components/agent-threads`, add `renderTerminal?: (thread: AgentThread) => ReactNode` to `AgentThreads`. When it is set and returns a node, the thread header shows a Chat / Terminal switch and the node replaces the transcript. No xterm in Cyclone UI, which stays cross-platform. Add a story with a placeholder pane and a README line. That repo has uncommitted `agent-threads` work, so this goes in with or after it. Release, then update the copy in `apps/web` from the registry.

2. **Verify the interactive commands.** Before writing code, confirm for each installed harness how to resume a native session as a TUI, and that the session it writes can be resumed headless afterwards. Expected: `claude --resume <id>`; the equivalents for `codex`, `cursor-agent` and `opencode` are not verified. A harness that cannot do both offers no terminal. Record the results in the ADR of step 9.

3. **PTY session (`internal/control/tty.go`, `tty_unix.go`, `tty_windows.go`).** Add `interactive func(openOptions) []string` to `harness`. Start that command with `creack/pty` in the thread's folder, with `agentEnv`, the account pin and a real `TERM`. Keep the last 256 KiB of raw output in memory only, as the shell terminal does, because it can hold secrets. Track viewers by ID with their sizes; the PTY takes the smallest. End the process group when the thread stops, is deleted, or the manager closes, beside `closeTerminal` in `threads.go` and `manager.go`. Windows returns an error, as `terminal_windows.go` does.

4. **Switching (`threads.go`).** `OpenTTY(id)` applies the rules of "One session, one writer": close the headless `session`, start the PTY with `Resume` set to the thread's native session, and set `tty: true` on the thread. `CloseTTY(id)` ends it. While it is open, `Send` writes the message as a bracketed paste followed by Enter, and `Interrupt` writes Esc, so the composer, `mindctl thread send` and A2A keep working. Rewind, fork and settings changes are refused until it closes.

5. **Transcript while the TUI runs (`routed.go`).** The TUI's requests still pass the router. Today `routed.go` recognizes a thread of mindctl's own by `t.Native == session` and leaves it alone. While that thread's TUI is open, add the observed entries to it instead. Verify that entries do not repeat what the headless session already recorded, and that returning to headless continues after them.

6. **Events and API (`events.go`, `internal/api/control.go`).** Publish output as `{"type": "tty", "seq", "data"}` with base64 data on the thread's existing event stream, batched on the 50 ms beat that `terminalOutput` uses. The thread snapshot carries the buffered output and its sequence number, so a viewer that joins, or that `publish` dropped for being slow, redraws from it; one resize after attaching makes the TUI repaint. Add `threads/tty` with `{action: "open" | "close"}`, `{input}` or `{cols, rows, viewer}`. Nothing changes in the relay: it forwards the control API and merges the events already.

7. **CLI (`cmd/mindctl/thread.go`).** `mindctl thread attach <id>` opens the terminal if needed, puts the local terminal in raw mode with `golang.org/x/term`, writes the snapshot and the `tty` events to it, posts keys and window-size changes, and restores the terminal on exit. `--device` works as for the other thread commands. `mindctl thread create --attach` starts a thread and attaches, which is how a session started at a desk becomes visible and controllable in the dashboard.

8. **Dashboard (`apps/web`).** Add `@xterm/xterm` and `@xterm/addon-fit`; check their current API with Context7 first. In `control.ts`, add `tty` to `Thread`, the `tty` event to the reducer, and `openTTY`, `closeTTY`, `tty(id, input)` and `ttyResize(id, cols, rows)` to the client. Add `HarnessTerminal.tsx`: it writes the snapshot and events into xterm, drops events whose `seq` it already has, posts keys and size changes, and unmounts as a viewer. In `Threads.tsx`, pass it through `renderTerminal` for threads whose harness is interactive. Only the open thread's terminal is mounted.

9. **Checks and record.** `tty_test.go` with a fake TUI script: output arrives in order, input reaches it, the smallest viewer sets the size, a late viewer gets the snapshot, the headless session is closed before the TUI starts, and `Send` arrives as a paste. One Playwright test in `apps/web/e2e/threads.spec.ts`: open the terminal, type, see the echo, close it, and send from the composer. `live_test.go` resumes a real session as a TUI per harness, on demand. Run through `pnpm nx` targets. Write an ADR beside [the control decision](../../adr/20261224-control-coding-agents-from-the-dashboard.md), and add the commands to README.md.

## Risks

- Replaying raw output can draw wrongly for a TUI that uses the alternate screen or absolute cursor moves. The resize after attaching is the mitigation; a server-side emulator is the fix.
- A leaked management token already means command execution. It now also means typing into a signed-in harness. The ADR states this.
- The interactive flags belong to the harnesses and can change with any release, like their headless protocols.
- A router restart ends open TUIs, as it ends running turns today.

## Left out, and when to add it

- Attaching to a harness already running outside mindctl: not possible without owning its PTY. Later, `mindctl setup` could alias `claude` to `mindctl thread create --attach`.
- A server-side terminal emulator for exact snapshots, as Orca has: add if replayed output draws wrongly.
- Flow control, as in T3 Code's `OutputProtocol.ts`: add if a slow link drops viewers during heavy output.
- TUIs that survive a router restart: needs a separate PTY host process, as in Orca.
- Windows: add with ConPTY when someone needs it.
