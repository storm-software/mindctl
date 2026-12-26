/* -------------------------------------------------------------------

                      🗲 Storm Software - Mindctl

 This code was released as part of the Mindctl project. Mindctl
 is maintained by Storm Software under the Apache-2.0 license, and is
 free for commercial and private use. For more information, please visit
 our licensing page at https://stormsoftware.com/licenses/projects/mindctl.

 Website:                  https://stormsoftware.com
 Repository:               https://github.com/storm-software/mindctl
 Documentation:            https://docs.stormsoftware.com/projects/mindctl
 Contact:                  https://stormsoftware.com/contact

 SPDX-License-Identifier:  Apache-2.0

 ------------------------------------------------------------------- */

// The harness control plane: its types (see internal/control), its client and
// the state that its event stream maintains. No UI in here.
import type { ManagementClient } from "./management";
import { Unauthorized } from "./management";

export type Permission = "supervised" | "auto-edit" | "auto" | "full";
export interface Settings {
  harness: string;
  model: string;
  effort: string;
  permission: Permission;
  plan: boolean;
}
export interface Project {
  id: string;
  name: string;
  path: string;
  git: boolean;
}
export interface Attachment {
  name: string;
  type: string;
  /** A data URL. The router keeps it, and returns it only after a rewind. */
  url?: string;
}
export interface Message {
  id: string;
  text: string;
  files?: Attachment[];
}
export interface Question {
  id: string;
  header?: string;
  text: string;
  options: { label: string; description?: string }[] | null;
  multi: boolean;
  secret: boolean;
}
export interface AgentRequest {
  id: string;
  kind: "approval" | "question" | "plan";
  tool?: string;
  title: string;
  detail?: string;
  reason?: string;
  /** Whether the agent can remember an approval for the session. */
  session: boolean;
  questions?: Question[];
  createdAt: string;
}
export interface Todo {
  id: string;
  title: string;
  status: "pending" | "in_progress" | "completed";
}
/** A link to the issue a thread works on, in any tracker. */
export interface Issue {
  url: string;
  label: string;
}
export interface Thread extends Settings {
  id: string;
  projectId: string;
  title: string;
  cwd: string;
  branch?: string;
  base?: string;
  worktree: boolean;
  pullRequest?: string;
  issues: Issue[];
  status: "idle" | "running" | "waiting";
  error?: string;
  turn: number;
  queue: Message[];
  paused: boolean;
  requests: AgentRequest[];
  todos: Todo[];
  usage: {
    contextTokens: number;
    contextWindow: number;
    inputTokens: number;
    cachedTokens: number;
    outputTokens: number;
    costUsd: number;
  };
  pinned: boolean;
  settled: boolean;
  archived: boolean;
  snoozedUntil?: string;
  updatedAt: string;
}
export interface ChangedFile {
  path: string;
  added: number;
  removed: number;
}
export interface Item {
  id: string;
  seq: number;
  turn: number;
  kind:
    | "user"
    | "assistant"
    | "reasoning"
    | "tool"
    | "plan"
    | "changes"
    | "notice"
    | "error";
  status: "running" | "done" | "failed";
  text?: string;
  tool?: string;
  title?: string;
  input?: string;
  output?: string;
  exitCode?: number;
  parent?: string;
  files?: Attachment[];
  changed?: ChangedFile[];
  steered?: boolean;
  createdAt: string;
  updatedAt: string;
}
/** A prompt that starts a new thread again and again. */
export interface Schedule {
  id: string;
  name: string;
  prompt: string;
  projectId: string;
  settings: Settings;
  repeat: "hourly" | "daily" | "weekdays" | "weekly";
  time?: string;
  weekday: number;
  /** The IANA time zone of `time`. */
  zone?: string;
  enabled: boolean;
  nextRunAt?: string;
  lastThread?: string;
  /** Why the latest run did not start. */
  error?: string;
}
export interface TerminalCommand {
  id: string;
  command: string;
  output: string;
  /** The last line, while the command may still change it. */
  line: string;
  exitCode?: number;
}
/** A machine that runs mindctl: this router's own, or one that joined it. */
export interface Device {
  id: string;
  name: string;
  status: "online" | "connecting" | "offline";
  relay: boolean;
}
/** A command or skill, such as "/compact" or "$review". */
export interface Command {
  name: string;
  description?: string;
}
export interface HarnessModel {
  id: string;
  name: string;
  description?: string;
  efforts: string[];
}
export interface Harness {
  id: string;
  name: string;
  installed: boolean;
  error?: string;
  models: HarnessModel[];
  permissions: Permission[];
  plan: boolean;
  steer: boolean;
}
export interface GitStatus {
  repository: boolean;
  branch: string;
  changed: number;
  upstream: string;
  ahead: number;
  behind: number;
  remote: boolean;
  canOpenPullRequest: boolean;
  branches: string[];
}
export interface Diff {
  files: ChangedFile[];
  patch: string;
  truncated: boolean;
}

/** What one machine has, and the transcript of the open thread if it is there. */
export interface Machine {
  projects: Project[];
  threads: Thread[];
  schedules: Schedule[];
  items: Item[];
  terminal: TerminalCommand[];
}
export interface ControlState {
  devices: Device[];
  /** By device ID. Machines that went offline stay until the page reloads. */
  machines: Record<string, Machine>;
}

/** The ID of the machine that runs the router. */
export const LOCAL = "local";

type MachineEvent =
  | {
      type: "snapshot";
      projects: Project[];
      threads: Thread[];
      /** The machines, from the router only. */
      devices?: Device[];
      schedules?: Schedule[];
      items?: Item[];
      terminal?: TerminalCommand[];
    }
  | { type: "project"; project: Project }
  | { type: "thread"; thread: Thread }
  | { type: "schedule"; schedule: Schedule }
  | {
      type: "projectDeleted" | "threadDeleted" | "scheduleDeleted";
      id: string;
    }
  | { type: "item"; item: Item }
  | { type: "items"; items: Item[] }
  | { type: "append"; id: string; text: string; output: boolean }
  | { type: "terminal"; command: TerminalCommand }
  | { type: "terminalOutput"; id: string; text: string; line: string };
export type StreamEvent =
  | MachineEvent
  | { type: "device"; device: Device }
  | { type: "deviceDeleted"; id: string }
  | { type: "remote"; device: string; event: MachineEvent };

const emptyMachine: Machine = {
  projects: [],
  threads: [],
  schedules: [],
  items: [],
  terminal: []
};
export const emptyState: ControlState = {
  devices: [],
  machines: { [LOCAL]: emptyMachine }
};

// How much of a command's output the router keeps, too.
const MAX_OUTPUT = 256 * 1024;

const upsert = <T extends { id: string }>(list: T[], value: T): T[] => {
  // From the end: changes are nearly always to the newest entries.
  const index = list.findLastIndex(entry => entry.id === value.id);

  return index < 0 ? [...list, value] : list.with(index, value);
};
const without = <T extends { id: string }>(list: T[], id: string): T[] =>
  list.filter(entry => entry.id !== id);

function applyToMachine(state: Machine, event: MachineEvent): Machine {
  switch (event.type) {
    case "snapshot":
      return {
        projects: event.projects,
        threads: event.threads,
        schedules: event.schedules ?? [],
        items: event.items ?? [],
        terminal: event.terminal ?? []
      };
    case "project":
      return { ...state, projects: upsert(state.projects, event.project) };
    case "projectDeleted":
      return { ...state, projects: without(state.projects, event.id) };
    case "thread":
      return { ...state, threads: upsert(state.threads, event.thread) };
    case "threadDeleted":
      return { ...state, threads: without(state.threads, event.id) };
    case "schedule":
      return { ...state, schedules: upsert(state.schedules, event.schedule) };
    case "scheduleDeleted":
      return { ...state, schedules: without(state.schedules, event.id) };
    case "item":
      return { ...state, items: upsert(state.items, event.item) };
    case "items":
      return { ...state, items: event.items };
    case "append": {
      const index = state.items.findLastIndex(item => item.id === event.id);
      const item = state.items[index];
      if (!item) return state;
      const field = event.output ? "output" : "text";

      return {
        ...state,
        items: state.items.with(index, {
          ...item,
          [field]: (item[field] ?? "") + event.text
        })
      };
    }
    case "terminal":
      return { ...state, terminal: upsert(state.terminal, event.command) };
    case "terminalOutput": {
      const index = state.terminal.findLastIndex(({ id }) => id === event.id);
      const command = state.terminal[index];
      if (!command) return state;
      return {
        ...state,
        terminal: state.terminal.with(index, {
          ...command,
          output: (command.output + event.text).slice(-MAX_OUTPUT),
          line: event.line
        })
      };
    }
    default:
      return state; // From a newer router.
  }
}

/** Applies one message of the event stream. */
export function applyEvent(
  state: ControlState,
  event: StreamEvent
): ControlState {
  switch (event.type) {
    case "device":
      return { ...state, devices: upsert(state.devices, event.device) };
    case "deviceDeleted": {
      const { [event.id]: _, ...machines } = state.machines;

      return { devices: without(state.devices, event.id), machines };
    }
    default: {
      const id = event.type === "remote" ? event.device : LOCAL;
      const before = state.machines[id] ?? emptyMachine;
      const after = applyToMachine(
        before,
        event.type === "remote" ? event.event : event
      );
      const devices =
        (event.type === "snapshot" && event.devices) || state.devices;

      return after === before
        ? state
        : { devices, machines: { ...state.machines, [id]: after } };
    }
  }
}

/** Yields the data of each server-sent event in a response body. */
export async function* readEvents(
  body: ReadableStream<Uint8Array>
): AsyncGenerator<string> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      buffer += decoder.decode(value, { stream: true });
      const events = buffer.split("\n\n");
      buffer = events.pop()!;
      for (const event of events)
        if (event.startsWith("data: ")) yield event.slice(6);
    }
  } finally {
    await reader.cancel().catch(() => {});
  }
}

export type ControlClient = ReturnType<typeof createControlClient>;

/** Controls one machine: this router's own, or one that joined it. */
export function createControlClient(api: ManagementClient, device = LOCAL) {
  const base =
    device === LOCAL ? "control" : `control/on/${encodeURIComponent(device)}`;
  const get = async <T>(path: string): Promise<T> =>
    (await api.call(`${base}/${path}`)).json() as Promise<T>;
  const post = async <T = void>(
    path: string,
    body: object = {}
  ): Promise<T> => {
    const response = await api.call(`${base}/${path}`, {
      method: "POST",
      body: JSON.stringify(body),
      headers: { "Content-Type": "application/json" }
    });

    return (response.status === 204 ? undefined : await response.json()) as T;
  };
  const query = encodeURIComponent;
  const thread = (id: string) => `threads/${query(id)}`;

  return {
    harnesses: async (refresh = false) =>
      (
        await get<{ harnesses: Harness[] }>(
          refresh ? "harnesses?refresh" : "harnesses"
        )
      ).harnesses,
    folders: async (path: string) =>
      get<{ path: string; parent: string; folders: string[] }>(
        `folders?path=${query(path)}`
      ),
    search: async (text: string) =>
      (
        await get<{ matches: { threadId: string; snippet: string }[] }>(
          `search?q=${query(text)}`
        )
      ).matches,
    addProject: async (path: string) => post<Project>("projects", { path }),
    renameProject: async (id: string, name: string) =>
      post(`projects/${query(id)}`, { name }),
    deleteProject: async (id: string, force: boolean) =>
      post(`projects/${query(id)}/delete`, { force }),
    branches: async (id: string) =>
      (await get<{ branches: string[] }>(`projects/${query(id)}/branches`))
        .branches,
    /** What a harness's latest session in the project offered. */
    commands: async (id: string, harness: string) =>
      (
        await get<{ commands: Command[] }>(
          `projects/${query(id)}/commands?harness=${query(harness)}`
        )
      ).commands,
    /** The paths in a project's or a thread's folder that contain `text`. */
    files: async (of: "projects" | "threads", id: string, text: string) =>
      (
        await get<{ files: string[] }>(
          `${of}/${query(id)}/files?q=${query(text)}`
        )
      ).files,
    createThread: async (
      request: Settings & { projectId: string; worktree: boolean; base: string }
    ) => post<Thread>("threads", request),
    updateThread: async (
      id: string,
      changes: {
        title?: string;
        pinned?: boolean;
        settled?: boolean;
        archived?: boolean;
        settings?: Settings;
        snooze?: string;
        /** The URLs of the linked issues. */
        issues?: string[];
      }
    ) => post(thread(id), changes),
    deleteThread: async (id: string, force: boolean) =>
      post(`${thread(id)}/delete`, { force }),
    send: async (id: string, text: string, files: Attachment[], steer: boolean) =>
      post(`${thread(id)}/messages`, { text, files, steer }),
    queue: async (
      id: string,
      action: "edit" | "remove" | "resume" | "send",
      messageId = "",
      text = ""
    ) => post(`${thread(id)}/queue`, { action, id: messageId, text }),
    interrupt: async (id: string) => post(`${thread(id)}/interrupt`),
    stop: async (id: string) => post(`${thread(id)}/stop`),
    answer: async (
      id: string,
      requestId: string,
      decision: "accept" | "session" | "decline",
      extra: { message?: string; answers?: Record<string, string[]> } = {}
    ) =>
      // An empty answer skips its question.
      post(`${thread(id)}/answer`, { requestId, decision, ...extra }),
    rewind: async (id: string, itemId: string, files: boolean) =>
      post<Message>(`${thread(id)}/rewind`, { itemId, files }),
    fork: async (id: string, itemId = "") =>
      post<Thread>(`${thread(id)}/fork`, { itemId }),
    /** Types into the thread's terminal; "\x03" interrupts. */
    terminal: async (id: string, input: string) =>
      post(`${thread(id)}/terminal`, { input }),
    saveSchedule: async (schedule: Omit<Schedule, "id"> & { id?: string }) =>
      post<Schedule>("schedules", schedule),
    runSchedule: async (id: string) => post<Thread>(`schedules/${query(id)}/run`),
    deleteSchedule: async (id: string) => post(`schedules/${query(id)}/delete`),
    /** Makes a code that lets one more machine join this router. */
    pair: async () => post<{ code: string }>("devices/pair"),
    updateDevice: async (
      id: string,
      changes: { name?: string; connected?: boolean }
    ) => post(`devices/${query(id)}`, changes),
    deleteDevice: async (id: string) => post(`devices/${query(id)}/delete`),
    git: async (id: string) => get<GitStatus>(`${thread(id)}/git`),
    runGit: async (
      id: string,
      action: "branch" | "switch" | "commit" | "push" | "pull-request",
      fields: {
        branch?: string;
        title?: string;
        body?: string;
        draft?: boolean;
      } = {}
    ) => post<GitStatus>(`${thread(id)}/git`, { action, ...fields }),
    /** What a turn changed, what is uncommitted, or the whole branch. */
    diff: async (id: string, scope: number | "uncommitted" | "branch") =>
      get<Diff>(
        `${thread(id)}/diff${
          typeof scope === "number"
            ? `?turn=${scope}`
            : scope === "branch"
              ? "?branch"
              : ""
        }`
      ),
    /**
     * Follows the threads of every machine, and the transcript of `threadId`
     * on machine `on`, until aborted.
     * Messages are applied together, so fast output renders once per tick.
     * It reconnects by itself, except after a refusal, which it throws.
     */
    follow: async (
      threadId: string,
      on: string,
      signal: AbortSignal,
      onChange: (update: (state: ControlState) => ControlState) => void,
      onConnection: (connected: boolean) => void
    ): Promise<void> => {
      let wait = 500;
      while (!signal.aborted) {
        try {
          const response = await api.call(
            `control/events${
              threadId
                ? `?thread=${query(threadId)}${on === LOCAL ? "" : `&device=${query(on)}`}`
                : ""
            }`,
            { signal }
          );
          let pending: StreamEvent[] = [];
          for await (const data of readEvents(response.body!)) {
            pending.push(JSON.parse(data) as StreamEvent);
            if (pending.length > 1) continue;
            wait = 500;
            onConnection(true);
            setTimeout(() => {
              const events = pending;
              pending = [];
              if (!signal.aborted)
                onChange(state => events.reduce(applyEvent, state));
            }, 30);
          }
        } catch (failed) {
          if (signal.aborted) return;
          // Only a connection that broke is worth trying again.
          if (failed instanceof Unauthorized || "status" in (failed as object))
            throw failed;
        }
        if (signal.aborted) return;
        onConnection(false);
        await new Promise(resolve => setTimeout(resolve, wait));
        wait = Math.min(wait * 2, 10_000);
      }
    }
  };
}

/** Splits a patch into one part per file. */
export const splitPatch = (patch: string): string[] =>
  patch.split(/^(?=diff --git )/m).filter(part => part.trim());
