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
  /** The repositories inside a folder that is not one itself. */
  repos?: string[];
}
/** One repository of a thread that works across several. */
export interface Repo {
  name: string;
  dir: string;
  branch?: string;
  base?: string;
  pullRequest?: string;
  pull?: PullRequest;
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
  /**
   * `router` for a conversation that another program, such as Claude Code in a
   * terminal, has through the router. It can only be read and forked.
   */
  source?: "router";
  /** The thread whose agent started this one as a worker. */
  parent?: string;
  cwd: string;
  branch?: string;
  base?: string;
  worktree: boolean;
  pullRequest?: string;
  /** What the router last learned about that pull request. */
  pull?: PullRequest;
  issues: Issue[];
  status: "idle" | "running" | "waiting";
  error?: string;
  turn: number;
  queue: Message[];
  paused: boolean;
  /** Whether the agent's own interface has the session. */
  tty?: boolean;
  requests: AgentRequest[];
  todos: Todo[];
  usage: {
    contextTokens: number;
    contextWindow: number;
    inputTokens: number;
    cachedTokens: number;
    outputTokens: number;
    costUsd: number;
    /** When the model's prompt cache goes cold, if the agent tells. */
    cacheExpiresAt?: string;
    /** What it costs to fill that again, if known. */
    rewarmUsd?: number;
  };
  /** The repositories it works in, of a project that has several. */
  repos?: Repo[];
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
  /** What answers a message that started a turn; older ones lack it. */
  harness?: string;
  model?: string;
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
  /** Only tasks that check usage have automations; see UsageTask. */
  automations?: Automation[];
}
/** An account, by its provider and ID. */
export interface AccountRef {
  provider: string;
  id: string;
}
export interface UsageAccount extends AccountRef {
  billing: "api" | "subscription";
  enabled: boolean;
  /** The allowances its provider reported, such as "7d". */
  allowances: string[];
}
export interface Automation {
  id: string;
  name: string;
  prompt: string;
  projectId: string;
  settings: Settings;
  /** The accounts it runs for; without any, all of the task's. */
  targets?: AccountRef[];
}
export interface UsageCheck {
  scope: string;
  decision: "eligible" | "skipped" | "unknown";
  reason: string;
  at: string;
  next?: string;
  observedAt?: string;
}
export interface UsageRun {
  scope: string;
  state: "active" | "done" | "stopped" | "expired";
  reason?: string;
  entries: {
    id: string;
    name: string;
    state: "pending" | "starting" | "running" | "done" | "failed";
    threadId?: string;
  }[];
}
/** A scheduled task that starts a list of automations if usage allows it. */
export interface UsageTask {
  id: string;
  name: string;
  enabled: boolean;
  /** Sent back with a change, so that it never overwrites a newer one. */
  revision?: number;
  zone: string;
  repeat?: Schedule["repeat"] | "";
  time?: string;
  weekday?: number;
  limit?: "" | "month";
  trigger?: { period: "allowance" | "month"; leadMinutes: number };
  conditions?: { kind: "remaining" | "spend"; value: string }[];
  scopeMode?: "each" | "combined";
  targets: (AccountRef & { allowance?: string })[];
  automations: Automation[];
  nextCheckAt?: string;
  checks?: UsageCheck[];
  runs?: UsageRun[];
  error?: string;
}
export interface UsagePreview {
  checks: UsageCheck[];
  order: { scope: string; name: string; account: AccountRef }[];
}
export const accountKey = ({ provider, id }: AccountRef) => `${provider}/${id}`;
export const isUsageTask = (
  schedule: Schedule | UsageTask
): schedule is UsageTask => Boolean(schedule.automations?.length);

/** The two kinds of task the editor makes, with what each checks. */
export const USAGE_PRESETS = {
  remaining: {
    label: "Use remaining subscription",
    billing: "subscription",
    task: {
      trigger: { period: "allowance", leadMinutes: 12 * 60 },
      conditions: [{ kind: "remaining", value: "75" }]
    }
  },
  spend: {
    label: "Under monthly API spend",
    billing: "api",
    task: {
      repeat: "daily",
      time: "09:00",
      conditions: [{ kind: "spend", value: "100" }]
    }
  }
} as const;
export type UsagePreset = keyof typeof USAGE_PRESETS;
export const presetOf = (task: Pick<UsageTask, "conditions">): UsagePreset =>
  task.conditions?.some(({ kind }) => kind === "spend") ? "spend" : "remaining";

/** The accounts that an automation runs for. */
const accountsFor = (task: UsageTask, { targets }: Automation) =>
  task.targets.filter(
    target =>
      !targets?.length ||
      targets.some(entry => accountKey(entry) === accountKey(target))
  );

/** When a task starts its list, and how many threads that can be. */
export function describeUsageTask(task: UsageTask) {
  const combined = task.scopeMode === "combined";
  const threads = task.automations.reduce(
    (sum, entry) => sum + (combined ? 1 : accountsFor(task, entry).length),
    0
  );
  const hours = (task.trigger?.leadMinutes ?? 0) / 60;
  const lead = `the final ${Number(hours.toFixed(2))} hours of `;
  const allowances = [
    ...new Set(task.targets.map(({ allowance }) => allowance ?? ""))
  ].join(" and ");
  const [when, each] =
    task.trigger?.period === "allowance"
      ? [`In ${lead}each ${allowances} allowance`, "allowance period"]
      : task.trigger
        ? [`In ${lead}each calendar month`, "month"]
        : [
            {
              hourly: "Every hour",
              daily: `Every day at ${task.time}`,
              weekdays: `Weekdays at ${task.time}`,
              weekly: `Weekly at ${task.time}`
            }[task.repeat || "daily"],
            task.limit === "month" ? "month" : "check"
          ];
  const conditions = (task.conditions ?? []).map(({ kind, value }) =>
    kind === "remaining"
      ? `if more than ${value}% is left`
      : `if ${combined ? "they" : "it"} spent less than $${value} this month${combined ? " together" : ""}`
  );
  return `${[when, ...conditions].join(", ")} (${task.zone}). At most ${threads} ${threads === 1 ? "thread" : "threads"} per ${each}${
    !combined && threads > task.automations.length
      ? ", because an automation runs once for each account"
      : ""
  }.`;
}

/** Moves an entry of a list to another place. */
export const moveEntry = <T>(list: T[], from: number, to: number) => {
  if (to < 0 || to >= list.length) return list;
  const rest = list.toSpliced(from, 1);
  return rest.toSpliced(to, 0, list[from]!);
};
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
  /** The SSH destination of a server that was set up over SSH. */
  ssh?: string;
}
/** How a thread's pull request stands. `state` is empty without one. */
export interface PullRequest {
  url: string;
  state: "" | "OPEN" | "MERGED" | "CLOSED";
  draft: boolean;
  review: string;
  passed: number;
  failed: number;
  pending: number;
}
/** A pull request's state in a few words, the worst news first. */
export const pullSummary = (pull: PullRequest) =>
  pull.state !== "OPEN"
    ? pull.state === "MERGED"
      ? "merged"
      : "closed"
    : [
        pull.failed
          ? `${pull.failed} failing`
          : pull.pending
            ? `${pull.pending} running`
            : pull.passed
              ? "checks pass"
              : pull.draft
                ? "draft"
                : "open",
        ...(pull.review === "CHANGES_REQUESTED"
          ? ["changes requested"]
          : pull.review === "APPROVED"
            ? ["approved"]
            : [])
      ].join(" · ");
/** The threads that stopped working since `before`, and why. */
export const threadNews = (before: Thread[], after: Thread[]) =>
  after.flatMap(thread => {
    // Whoever has that conversation is looking at it.
    if (thread.source) return [];
    const was = before.find(({ id }) => id === thread.id);
    const body =
      thread.status !== "running" && was?.status === "running"
        ? thread.status === "waiting"
          ? "Needs your answer"
          : thread.error
            ? "Failed"
            : "Finished"
        : // Only a change: a pull request that was never seen is no news.
          was?.pull && thread.pull
          ? thread.pull.failed > 0 && was.pull.failed === 0
            ? "A check failed on the pull request"
            : thread.pull.review !== was.pull.review &&
                ["CHANGES_REQUESTED", "APPROVED"].includes(thread.pull.review)
              ? thread.pull.review === "APPROVED"
                ? "The pull request was approved"
                : "Changes were requested on the pull request"
              : ""
          : "";
    return body
      ? [{ id: thread.id, title: thread.title || "Thread", body }]
      : [];
  });
/** Asks the thread's agent to hand parts of its task to worker threads. */
export const SPLIT =
  'Split the rest of this task into parts that can be done independently, and give each to a worker with `mindctl thread create "<prompt>"` (run `mindctl thread --help` first; use "$MINDCTL_BIN" if `mindctl` is not found). Commit what the workers need before you start them. Wait for them with `mindctl thread wait`, then review their branches, merge them into yours, and tell me what each did.';
/** Asks the thread's own agent to publish its work. */
export const SHIP =
  "Commit your work with a clear message, push the branch, and open a pull request for it with `gh pr create`, or update the one that is open. Then give me its URL.";
/** The same for a thread that works in several repositories. */
export const SHIP_EACH =
  "In each repository of this folder that you changed: commit your work with a clear message, push the branch, and open a pull request for it with `gh pr create`, or update the one that is open. Mention the other pull requests in each description. Then give me their URLs.";
/** Uses the model's prompt cache again before it goes cold. */
export const KEEP_WARM =
  'This message only keeps the prompt cache warm. Do nothing, and reply with just "ok".';
/** Asks for what a new thread needs to go on; its reply can start one. */
export const HANDOFF =
  "Write a handoff, so that a new session can continue this work without this conversation. Cover the goal, the decisions made, the current state (files, commands and IDs exactly), what is left, and what not to do again. Change nothing, and reply with the handoff only, written as the first message of the new session.";
/** Scheduled tasks to start from. Each is a prompt that an agent can finish alone. */
export const SCHEDULE_TEMPLATES: Pick<
  Schedule,
  "name" | "prompt" | "repeat" | "time" | "weekday"
>[] = [
  {
    name: "Update dependencies",
    prompt:
      "Update this project's dependencies to their latest compatible versions. Run the build and the tests, fix what the updates broke, and open a pull request that lists what changed. If an update needs a larger migration, leave it out and say so in the pull request.",
    repeat: "weekly",
    time: "06:00",
    weekday: 1
  },
  {
    name: "Fix failing checks",
    prompt:
      "List this repository's open pull requests with `gh pr list` and find those with failing checks. For each one that I opened, read the failing logs with `gh run view --log-failed`, fix the cause on its branch, and push. Do not touch pull requests from other people; tell me about them instead.",
    repeat: "weekdays",
    time: "08:00",
    weekday: 1
  },
  {
    name: "Triage new issues",
    prompt:
      "Read the issues opened in the last day with `gh issue list`. For each, look for a duplicate, find the code it is about, and add a comment with what you found and a suggested label. Do not close anything. End with a short summary of the issues that need me.",
    repeat: "daily",
    time: "09:00",
    weekday: 1
  },
  {
    name: "Fix a flaky test",
    prompt:
      "Find a test that fails only some of the time: look at recent failed runs with `gh run list --status failure`, or run the suite several times. Pick one, find why it is not deterministic, fix the cause rather than adding a retry, and open a pull request. If nothing is flaky, say so and stop.",
    repeat: "weekly",
    time: "06:00",
    weekday: 3
  },
  {
    name: "Check the docs against the code",
    prompt:
      "Compare the README and the docs with what the code does now: commands, flags, configuration and examples. Fix what is out of date and open a pull request. List anything you could not verify instead of guessing.",
    repeat: "weekly",
    time: "06:00",
    weekday: 4
  },
  {
    name: "Write the week's changelog",
    prompt:
      "Read the commits and merged pull requests of the last seven days and write a changelog entry for them, grouped by what a user would notice, in the style of the existing changelog. Open a pull request with it.",
    repeat: "weekly",
    time: "16:00",
    weekday: 5
  }
];
/** A program that threads need to publish their work. */
export interface Tool {
  id: "git" | "gh";
  installed: boolean;
  error?: string;
}
/** What keeps a machine's threads from committing or opening pull requests. */
export const toolProblems = (tools: Tool[]) =>
  tools.flatMap(({ id, installed, error }) =>
    installed
      ? error
        ? [error]
        : []
      : [
          id === "git"
            ? "Git is not installed"
            : "the GitHub CLI (gh) is not installed, so threads cannot open pull requests"
        ]
  );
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
  /** Whether its threads can be bound to an account. */
  accounts?: boolean;
  /** Whether its threads can open in the agent's own interface. */
  interactive?: boolean;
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
  /** The agent's own interface, while the open thread has one. */
  tty?: TTY;
}
/** The output of an agent's own interface, from the router's terminal. */
export interface TTY {
  id: string;
  /** The size that all viewers share. */
  cols: number;
  rows: number;
  /** The latest output in base64. `seq` counts the bytes up to its end. */
  chunks: { seq: number; data: string }[];
}
type TTYOutput = Omit<TTY, "chunks"> & TTY["chunks"][number];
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
      tty?: TTYOutput;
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
  | ({ type: "tty" } & TTYOutput)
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

/** Adds output, and lets go of what a terminal has scrolled past. */
function withOutput(
  tty: TTY | undefined,
  { id, cols, rows, seq, data }: TTYOutput
): TTY {
  const chunks = tty?.id === id ? [...tty.chunks] : [];
  if (data) chunks.push({ seq, data });
  let size = chunks.reduce((sum, chunk) => sum + chunk.data.length, 0);
  while (chunks.length > 1 && size > MAX_OUTPUT * 2)
    size -= chunks.shift()!.data.length;
  return { id, cols, rows, chunks };
}

/**
 * The output after the first `seen` bytes. `missed` marks output that does not
 * follow on what was seen, so the screen has to start over.
 */
export function unseenOutput(
  { chunks }: TTY,
  seen: number
): { data: Uint8Array; missed: boolean }[] {
  return chunks.flatMap(({ seq, data }) => {
    const fresh = seq - seen;
    if (fresh <= 0) return [];
    const bytes = Uint8Array.from(atob(data), char => char.charCodeAt(0));
    const missed = seen > 0 && fresh > bytes.length;
    seen = seq;
    return [{ data: bytes.slice(Math.max(0, bytes.length - fresh)), missed }];
  });
}

function applyToMachine(state: Machine, event: MachineEvent): Machine {
  switch (event.type) {
    case "snapshot":
      return {
        projects: event.projects,
        threads: event.threads,
        schedules: event.schedules ?? [],
        items: event.items ?? [],
        terminal: event.terminal ?? [],
        tty: event.tty && withOutput(undefined, event.tty)
      };
    case "tty":
      return { ...state, tty: withOutput(state.tty, event) };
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
      request: Settings & {
        projectId: string;
        worktree: boolean;
        base: string;
        members?: string[];
      }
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
    send: async (
      id: string,
      text: string,
      files: Attachment[],
      steer: boolean
    ) => post(`${thread(id)}/messages`, { text, files, steer }),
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
    /** Has a message answered again, with another text if one is given. */
    retry: async (id: string, itemId: string, text?: string) =>
      post(`${thread(id)}/retry`, { itemId, text }),
    fork: async (id: string, itemId = "") =>
      post<Thread>(`${thread(id)}/fork`, { itemId }),
    /** Types into the thread's terminal; "\x03" interrupts. */
    terminal: async (id: string, input: string) =>
      post(`${thread(id)}/terminal`, { input }),
    /** Continues the thread in the agent's own interface. */
    openTTY: async (id: string) =>
      post(`${thread(id)}/tty`, { action: "open" }),
    closeTTY: async (id: string) =>
      post(`${thread(id)}/tty`, { action: "close" }),
    typeTTY: async (id: string, input: string) =>
      post(`${thread(id)}/tty`, { input }),
    /** Says what a viewer can show, or with zeros that it is gone. */
    resizeTTY: async (id: string, viewer: string, cols: number, rows: number) =>
      post(`${thread(id)}/tty`, { viewer, cols, rows }),
    saveSchedule: async (schedule: Omit<Schedule, "id"> & { id?: string }) =>
      post<Schedule>("schedules", schedule),
    runSchedule: async (id: string) =>
      post<Thread>(`schedules/${query(id)}/run`),
    usageAccounts: async () =>
      (await get<{ accounts: UsageAccount[] }>("accounts")).accounts,
    saveUsageTask: async (task: UsageTask) =>
      post<UsageTask>("schedules", task),
    /** What a task would do now. It starts and saves nothing. */
    previewUsageTask: async (task: UsageTask) =>
      post<UsagePreview>("schedules/preview", task),
    /** Starts one automation, whatever the task's conditions say. */
    runAutomation: async (
      id: string,
      automationId: string,
      account: AccountRef
    ) => post<Thread>(`schedules/${query(id)}/run`, { automationId, account }),
    deleteSchedule: async (id: string) => post(`schedules/${query(id)}/delete`),
    /** Makes a code that lets one more machine join this router. */
    pair: async () => post<{ code: string }>("devices/pair"),
    /**
     * Installs mindctl on a server over SSH and pairs it. `router` is where
     * the server may reach this router; otherwise an SSH tunnel is kept.
     */
    addServer: async (target: string, router: string) =>
      post<Device>("devices/ssh", { target, router }),
    tools: async () => (await get<{ tools: Tool[] }>("tools")).tools,
    updateDevice: async (
      id: string,
      changes: { name?: string; connected?: boolean }
    ) => post(`devices/${query(id)}`, changes),
    deleteDevice: async (id: string) => post(`devices/${query(id)}/delete`),
    git: async (id: string) => get<GitStatus>(`${thread(id)}/git`),
    /** Gives the thread's first message to another agent, in a new thread. */
    race: async (id: string, harness: string) =>
      post<Thread>(`${thread(id)}/race`, { harness }),
    /** Also finds a pull request the agent opened for the branch itself. */
    pullRequest: async (id: string) =>
      get<PullRequest>(`${thread(id)}/pull-request`),
    /** Sends the agent the failing checks or the review comments. */
    feedback: async (id: string, kind: "checks" | "reviews") =>
      post(`${thread(id)}/feedback`, { kind }),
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
/** One line of a patch that a review note can be about. */
export interface PatchLine {
  file: string;
  /** Its number in the new file, or in the old one for a removed line. */
  line: number;
  kind: "+" | "-" | " ";
  text: string;
}
/** The changed and surrounding lines of a patch, without its headers. */
export const patchLines = (patch: string): PatchLine[] => {
  const lines: PatchLine[] = [];
  let file = "";
  let before = 0;
  let after = 0;
  let inHunk = false;
  for (const raw of patch.split("\n")) {
    const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)/.exec(raw);
    if (raw.startsWith("diff --git ")) inHunk = false;
    else if (hunk) {
      [before, after, inHunk] = [Number(hunk[1]), Number(hunk[2]), true];
    } else if (!inHunk) {
      // A removed file has its name on the old side only.
      const named = /^(?:\+\+\+ b|--- a)\/(.*)$/.exec(raw);
      if (named) file = named[1]!;
    } else if (raw[0] === "+" || raw[0] === "-" || raw[0] === " ") {
      const kind = raw[0];
      lines.push({
        file,
        line: kind === "-" ? before : after,
        kind,
        text: raw.slice(1)
      });
      if (kind !== "+") before++;
      if (kind !== "-") after++;
    }
  }
  return lines;
};
/** The message that gives an agent the notes of a review. */
export const reviewMessage = (notes: (PatchLine & { note: string })[]) =>
  [
    "Here are my notes on your changes. Address each, and say so if you disagree with one instead of changing the code.",
    ...notes.map(
      ({ file, line, text, note }) =>
        `- ${file}:${line} \`${text.trim()}\`\n  ${note.replaceAll("\n", "\n  ")}`
    )
  ].join("\n\n");

export const splitPatch = (patch: string): string[] =>
  patch.split(/^(?=diff --git )/m).filter(part => part.trim());
