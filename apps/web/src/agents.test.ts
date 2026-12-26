import { expect, test } from "vitest";
import {
  fromAgentSettings,
  mergeHarnesses,
  planSteps,
  safeLink,
  toAgents,
  toAgentSettings,
  toCompletions,
  toFileChanges,
  toTurns
} from "./agents";
import type { Harness, Item, Settings } from "./control";

const harness = (fields: Partial<Harness>): Harness => ({
  id: "claude",
  name: "Claude Code",
  installed: true,
  models: [
    { id: "big", name: "Big", efforts: ["low", "high"] },
    { id: "small", name: "Small", efforts: [] }
  ],
  permissions: ["supervised", "full"],
  plan: true,
  steer: true,
  ...fields
});
const settings: Settings = {
  harness: "claude",
  model: "big",
  effort: "high",
  permission: "auto-edit",
  plan: true
};

test("settings survive the way to the component and back", () => {
  const shown = toAgentSettings(settings);
  expect(shown).toEqual({
    agent: "claude-code",
    model: "big",
    effort: "high",
    permission: "auto-accept-edits",
    plan: true
  });
  expect(fromAgentSettings(shown, [harness({})])).toEqual(settings);
  // The harness's own default may take any effort; a model only its own.
  expect(fromAgentSettings({ ...shown, model: "" }, [harness({})]).effort).toBe(
    "high"
  );
  expect(
    fromAgentSettings({ ...shown, model: "small" }, [harness({})]).effort
  ).toBe("");
  expect(() => fromAgentSettings(shown, [harness({ plan: false })])).toThrow(
    "no plan mode"
  );
});

test("agents of all machines merge", () => {
  const merged = mergeHarnesses([
    [harness({}), harness({ id: "codex", name: "Codex", installed: false })],
    [
      harness({ models: [{ id: "new", name: "", efforts: ["max"] }] }),
      harness({ id: "codex", name: "Codex" })
    ]
  ]);
  expect(merged.map(({ id }) => id)).toEqual(["claude", "codex"]);
  const agents = toAgents(merged);
  expect(agents.map(({ id }) => id)).toEqual(["claude-code", "codex"]);
  expect(agents[0]!.models.map(({ name }) => name)).toEqual([
    "Claude Code default",
    "Big",
    "Small",
    "new"
  ]);
  expect(agents[0]!.efforts?.map(({ id }) => id)).toEqual([
    "low",
    "high",
    "max"
  ]);
  const open = toAgents(merged, { ...settings, model: "small" });
  expect(open[0]!.efforts).toEqual([]);
});

test("commands complete by their trigger, the best match first", () => {
  const commands = [
    { name: "/add-review", description: "Adds one" },
    { name: "/review" },
    { name: "$review" }
  ];
  const values = (trigger: "/" | "$", query: string) =>
    toCompletions(commands, { trigger, query }).map(({ value }) => value);
  expect(values("/", "REV")).toEqual(["review", "add-review"]);
  expect(values("$", "")).toEqual(["review"]);
  expect(values("/", "nope")).toEqual([]);
});

test("a transcript becomes turns", () => {
  let count = 0;
  const item = (kind: Item["kind"], fields: Partial<Item> = {}): Item => {
    const at = new Date(1000 * count++).toISOString();
    return {
      id: `${kind}${count}`,
      seq: count,
      turn: 1,
      kind,
      status: "done",
      createdAt: at,
      updatedAt: at,
      ...fields
    };
  };
  const turns = toTurns([
    item("notice"), // Before any message there is no turn to put it in.
    item("user"),
    item("assistant"),
    item("tool", { id: "agent" }),
    item("assistant", { parent: "agent" }),
    item("user", { steered: true }),
    item("assistant"),
    item("error"),
    item("changes"),
    item("user")
  ]);
  expect(turns).toHaveLength(2);
  const [first, second] = turns;
  expect(first!.activity.map(({ kind }) => kind)).toEqual([
    "assistant",
    "tool",
    "user"
  ]);
  expect(first!.reply.map(({ kind }) => kind)).toEqual(["assistant", "error"]);
  expect(first!.changes?.kind).toBe("changes");
  expect(first!.duration).toBe(7000);
  expect(second).toMatchObject({ activity: [], reply: [], duration: 0 });
});

test("a diff becomes file changes", () => {
  const patch = [
    "diff --git a/new b/new\nnew file mode 100644\n@@ -0,0 +1 @@\n+a\n",
    "diff --git a/x b/y\nsimilarity index 90%\nrename from x\nrename to y\n",
    "diff --git a/z b/z\n@@ -1 +1 @@\n-deleted file mode \n+b\n"
  ].join("");
  const files = ["new", "y", "z"].map(path => ({ path, added: 1, removed: 0 }));
  const changes = toFileChanges({ files, patch, truncated: false });
  expect(changes.map(({ status }) => status)).toEqual([
    "added",
    "renamed",
    "modified"
  ]);
  expect(changes[1]!.previousPath).toBe("x");
  expect(
    toFileChanges({ files, patch, truncated: true }).map(({ patch: part }) =>
      Boolean(part)
    )
  ).toEqual([true, true, false]);
});

test("a plan's steps and links from other machines", () => {
  expect(planSteps("# Plan\n\n1. Do it\n   - in detail\n2) Test it")).toEqual([
    "Do it",
    "Test it"
  ]);
  expect(planSteps("\n## Just do it\nnow")).toEqual(["Just do it"]);
  expect(safeLink("https://example.com/1")).toBe("https://example.com/1");
  expect(safeLink("javascript:alert(1)")).toBeUndefined();
});
