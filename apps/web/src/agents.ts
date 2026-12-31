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

// Translates between mindctl's threads and the AgentThreads component's data.
// No UI in here; see Threads.tsx.
import type {
  AgentThreadFileChange,
  AgentThreadsAgent,
  AgentThreadsCompletion,
  AgentThreadsCompletionRequest,
  AgentThreadSettings,
  AgentThreadsPermission
} from "./components/ui/agent-threads";
import type {
  Command,
  Diff,
  Harness,
  Item,
  Permission,
  Settings
} from "./control";
import { splitPatch } from "./control";

// The component knows Claude Code by another name.
const agentId = (harness: string) =>
  harness === "claude" ? "claude-code" : harness;
export const harnessId = (agent: string) =>
  agent === "claude-code" ? "claude" : agent;

const PERMISSIONS: Record<Permission, AgentThreadsPermission> = {
  supervised: "supervised",
  "auto-edit": "auto-accept-edits",
  auto: "auto",
  full: "full-access"
};

/** The efforts a model takes. The harness's own default takes any of them. */
const effortsOf = (harness: Harness | undefined, model: string) =>
  harness?.models.find(entry => entry.id === model)?.efforts ??
  (model ? [] : [...new Set(harness?.models.flatMap(entry => entry.efforts))]);

/** One entry per harness, with what any of the machines offers. */
export function mergeHarnesses(machines: Harness[][]): Harness[] {
  const merged = new Map<string, Harness>();
  for (const harness of machines.flat()) {
    if (!harness.installed) continue;
    const known = merged.get(harness.id);
    // A machine without one of the models refuses it by name.
    merged.set(
      harness.id,
      known
        ? {
            ...known,
            models: [
              ...known.models,
              ...harness.models.filter(
                model => !known.models.some(entry => entry.id === model.id)
              )
            ]
          }
        : harness
    );
  }
  return [...merged.values()];
}

/**
 * The agents to offer. The agent of the open thread has its model's efforts
 * only.
 */
export function toAgents(
  harnesses: Harness[],
  open?: Settings
): AgentThreadsAgent[] {
  return harnesses.map(harness => ({
    id: agentId(harness.id),
    name: harness.name,
    canSteer: harness.steer,
    permissions: harness.permissions.map(value => PERMISSIONS[value]),
    efforts: effortsOf(
      harness,
      open?.harness === harness.id ? open.model : ""
    ).map(id => ({ id, name: id })),
    models: [
      {
        id: "",
        name: `${harness.name} default`,
        description: harness.error || "The model from the agent's own settings"
      },
      ...harness.models.map(({ id, name, description }) => ({
        id,
        name: name || id,
        description
      }))
    ]
  }));
}

export const toAgentSettings = (settings: Settings): AgentThreadSettings => ({
  agent: agentId(settings.harness),
  model: settings.model,
  effort: settings.effort || undefined,
  permission: PERMISSIONS[settings.permission],
  plan: settings.plan
});

/** Who answered a turn, from the message that started it. */
export const toAnsweredBy = (harness: string, model = "") => ({
  agent: agentId(harness),
  model
});

export function fromAgentSettings(
  settings: AgentThreadSettings,
  harnesses: Harness[]
): Settings {
  const harness = harnessId(settings.agent);
  const known = harnesses.find(entry => entry.id === harness);
  if (settings.plan && known && !known.plan)
    throw new Error(`${known.name} has no plan mode. Turn Plan off.`);
  const effort = settings.effort ?? "";

  return {
    harness,
    model: settings.model,
    // The effort menu does not follow the model, so another may be left over.
    effort: effortsOf(known, settings.model).includes(effort) ? effort : "",
    permission: (Object.keys(PERMISSIONS) as Permission[]).find(
      value => PERMISSIONS[value] === settings.permission
    )!,
    plan: settings.plan
  };
}

/** The commands that match what is typed, those that start with it first. */
export function toCompletions(
  commands: Command[],
  { trigger, query }: Pick<AgentThreadsCompletionRequest, "trigger" | "query">
): AgentThreadsCompletion[] {
  const typed = query.toLowerCase();
  const rank = ({ value }: AgentThreadsCompletion) =>
    Number(!value.toLowerCase().startsWith(typed));

  return commands
    .filter(
      ({ name }) =>
        name.startsWith(trigger) && name.slice(1).toLowerCase().includes(typed)
    )
    .map(({ name, description }) => ({ value: name.slice(1), description }))
    .toSorted((a, b) => rank(a) - rank(b));
}

/** The files a turn changed, without their patches. */
export const toFileList = (item: Item): AgentThreadFileChange[] =>
  (item.changed ?? []).map(({ path, added, removed }) => ({
    path,
    additions: added,
    deletions: removed
  }));

/** The files of a diff, each with its part of the patch. */
export function toFileChanges(diff: Diff): AgentThreadFileChange[] {
  const parts = splitPatch(diff.patch);
  // The last part may end in the middle of a line.
  if (diff.truncated) parts.pop();
  return diff.files.map(({ path, added, removed }, index) => {
    const patch = parts[index];
    const previousPath = /^rename from (.+)$/m.exec(patch ?? "")?.[1];

    return {
      path,
      previousPath,
      additions: added,
      deletions: removed,
      patch,
      status: previousPath
        ? "renamed"
        : /^new file mode /m.test(patch ?? "")
          ? "added"
          : /^deleted file mode /m.test(patch ?? "")
            ? "deleted"
            : "modified"
    };
  });
}

/** A message and what followed it. */
export interface Turn {
  message: Item;
  /** The agent's work, in order. */
  activity: Item[];
  /** What it said last, which stays in view. */
  reply: Item[];
  /** The files it changed. */
  changes?: Item;
  /** In milliseconds. */
  duration: number;
}

const SPOKEN = new Set<Item["kind"]>(["assistant", "plan", "notice", "error"]);

/** Groups a transcript by the messages that started its turns. */
export function toTurns(items: Item[]): Turn[] {
  const turns: Turn[] = [];
  for (const item of items) {
    if (item.kind === "user" && !item.steered)
      turns.push({ message: item, activity: [], reply: [], duration: 0 });
    const turn = turns.at(-1);
    if (!turn || turn.message === item || item.parent) continue;
    turn.duration =
      Date.parse(item.updatedAt) - Date.parse(turn.message.createdAt);
    if (item.kind === "changes") turn.changes = item;
    else if (SPOKEN.has(item.kind)) turn.reply.push(item);
    else {
      turn.activity.push(...turn.reply, item);
      turn.reply = [];
    }
  }
  return turns;
}

/** The steps of a plan written in Markdown: its outermost list items. */
export function planSteps(markdown: string): string[] {
  const steps = [...markdown.matchAll(/^(?:[-*+]|\d+[.)])\s+(.+)$/gm)].map(
    match => match[1]!
  );
  const lines = markdown.split("\n").map(line => line.replace(/^#+\s*/, ""));

  return steps.length ? steps : lines.filter(line => line.trim()).slice(0, 1);
}

/** A link that is safe to open: it can come from another machine. */
export const safeLink = (url: string | undefined) =>
  url?.startsWith("https://") ? url : undefined;
