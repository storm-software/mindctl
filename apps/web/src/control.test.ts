import { expect, test, vi } from "vitest";
import type {
  AccountRef,
  Automation,
  ControlState,
  Device,
  Item,
  PullRequest,
  Thread,
  UsageTask
} from "./control";
import {
  applyEvent,
  createControlClient,
  describeUsageTask,
  emptyState,
  LOCAL,
  moveEntry,
  patchLines,
  pullSummary,
  readEvents,
  reviewMessage,
  splitPatch,
  threadNews,
  toolProblems,
  unseenOutput
} from "./control";
import { createManagementClient, Unauthorized } from "./management";

const thread = (fields: Partial<Thread>) =>
  ({
    id: "t",
    status: "idle",
    pinned: false,
    updatedAt: "2026-01-01",
    ...fields
  }) as Thread;
const stream = (...chunks: string[]) =>
  new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks)
        controller.enqueue(new TextEncoder().encode(chunk));
      controller.close();
    }
  });
const api = (fetcher: (url: string, init?: RequestInit) => Promise<Response>) =>
  createControlClient(
    createManagementClient({
      router: "",
      token: "secret",
      onUnauthorized: () => {},
      fetcher
    })
  );

test("events survive any chunking and pings are ignored", async () => {
  const bytes = new TextEncoder().encode(
    'data: {"é":1}\n\n: ping\n\ndata: 2\n\n'
  );
  const split = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const byte of bytes) controller.enqueue(Uint8Array.of(byte));
      controller.close();
    }
  });
  const events = [];
  for await (const event of readEvents(split)) events.push(event);
  expect(events).toEqual(['{"é":1}', "2"]);
});

test("the stream builds and updates a transcript", () => {
  const item = { id: "a", kind: "assistant", status: "running" } as Item;
  let state: ControlState = applyEvent(emptyState, {
    type: "snapshot",
    projects: [],
    threads: [thread({})],
    items: [item]
  });
  const other = { ...item, id: "b" };
  const here = () => state.machines[LOCAL]!;
  state = applyEvent(state, { type: "item", item: other });
  state = applyEvent(state, {
    type: "append",
    id: "a",
    text: "he",
    output: false
  });
  state = applyEvent(state, {
    type: "append",
    id: "a",
    text: "y",
    output: false
  });
  state = applyEvent(state, {
    type: "append",
    id: "gone",
    text: "x",
    output: false
  });
  expect(here().items.map(entry => entry.text)).toEqual(["hey", undefined]);
  // Untouched items keep their identity, so they do not render again.
  expect(here().items[1]).toBe(other);
  state = applyEvent(state, {
    type: "thread",
    thread: thread({ title: "new" })
  });
  expect(here().threads).toHaveLength(1);
  state = applyEvent(state, { type: "threadDeleted", id: "t" });
  expect(here().threads).toEqual([]);
  expect(applyEvent(state, { type: "future" } as never)).toBe(state);
});

test("machines keep their own threads, and stay while they are offline", () => {
  const device: Device = {
    id: "d",
    name: "laptop",
    status: "online",
    relay: true
  };
  let state = applyEvent(emptyState, {
    type: "snapshot",
    projects: [],
    threads: [thread({ id: "here" })],
    devices: [device]
  });
  const terminal = [{ id: "c", command: "ls", output: "", line: "" }];
  state = applyEvent(state, {
    type: "remote",
    device: "d",
    event: {
      type: "snapshot",
      projects: [],
      threads: [thread({ id: "there" })],
      terminal
    }
  });
  state = applyEvent(state, {
    type: "remote",
    device: "d",
    event: { type: "terminalOutput", id: "c", text: "a\nb\n", line: "c" }
  });
  expect(state.machines.d!.terminal).toEqual([
    { id: "c", command: "ls", output: "a\nb\n", line: "c" }
  ]);
  state = applyEvent(state, {
    type: "device",
    device: { ...device, status: "offline" }
  });
  expect(state.devices).toEqual([{ ...device, status: "offline" }]);
  const ids = (id: string) => state.machines[id]?.threads.map(each => each.id);
  expect([ids(LOCAL), ids("d")]).toEqual([["here"], ["there"]]);
  state = applyEvent(state, { type: "deviceDeleted", id: "d" });
  expect([state.devices, ids(LOCAL), ids("d")]).toEqual([
    [],
    ["here"],
    undefined
  ]);
});

test("following reconnects after a drop and stops at a refusal", async () => {
  vi.useFakeTimers();
  try {
    const snapshot = `data: ${JSON.stringify({ type: "snapshot", projects: [], threads: [thread({})] })}\n\n`;
    const urls: string[] = [];
    const client = api(async url => {
      urls.push(url);
      if (urls.length === 1) return new Response(stream(snapshot));
      if (urls.length === 2) throw new TypeError("network");
      return Response.json(
        { error: { message: "thread not found" } },
        { status: 404 }
      );
    });
    let state = emptyState;
    const connected: boolean[] = [];
    const following = client.follow(
      "t/1",
      "d",
      new AbortController().signal,
      update => (state = update(state)),
      value => connected.push(value)
    );
    const refused = expect(following).rejects.toThrow("thread not found");
    await vi.advanceTimersByTimeAsync(5000);
    await refused;
    expect(urls).toEqual(
      Array(3).fill("/v8/management/control/events?thread=t%2F1&device=d")
    );
    expect(connected).toEqual([true, false, false]);
    expect(state.machines[LOCAL]!.threads).toHaveLength(1);
  } finally {
    vi.useRealTimers();
  }
});

test("an expired token ends following", async () => {
  const client = api(async () => new Response("", { status: 401 }));
  await expect(
    client.follow(
      "",
      LOCAL,
      new AbortController().signal,
      () => {},
      () => {}
    )
  ).rejects.toBeInstanceOf(Unauthorized);
});

test("answers and settings reach their thread", async () => {
  const calls: [string, unknown][] = [];
  const client = api(async (url, init) => {
    calls.push([url, JSON.parse(init!.body as string)]);
    return new Response(null, { status: 204 });
  });
  await client.answer("t", "r", "decline", { message: "no" });
  await client.send("t", "hi", [], true);
  expect(calls).toEqual([
    [
      "/v8/management/control/threads/t/answer",
      { requestId: "r", decision: "decline", message: "no" }
    ],
    [
      "/v8/management/control/threads/t/messages",
      { text: "hi", files: [], steer: true }
    ]
  ]);
});

test("requests for another machine go through the router", async () => {
  const urls: string[] = [];
  const client = createControlClient(
    createManagementClient({
      router: "",
      token: "secret",
      onUnauthorized: () => {},
      fetcher: async url => {
        urls.push(url);
        return new Response(null, { status: 204 });
      }
    }),
    "d/1"
  );
  await client.terminal("t", "ls\n");
  expect(urls).toEqual(["/v8/management/control/on/d%2F1/threads/t/terminal"]);
});

test("a patch splits by file", () => {
  expect(
    splitPatch("diff --git a/x b/x\n+1\ndiff --git a/y b/y\n+diff --git \n")
  ).toEqual(["diff --git a/x b/x\n+1\n", "diff --git a/y b/y\n+diff --git \n"]);
});

test("a machine says what keeps its threads from publishing", () => {
  expect(
    toolProblems([
      { id: "git", installed: true },
      { id: "gh", installed: true }
    ])
  ).toEqual([]);
  expect(
    toolProblems([
      { id: "git", installed: false },
      { id: "gh", installed: true, error: "not signed in to GitHub" }
    ])
  ).toEqual(["Git is not installed", "not signed in to GitHub"]);
  expect(toolProblems([{ id: "gh", installed: false }])[0]).toContain(
    "cannot open pull requests"
  );
});

test("a pull request is summed up with the worst news first", () => {
  const pull = {
    url: "https://github.com/o/r/pull/7",
    state: "OPEN" as const,
    draft: false,
    review: "",
    passed: 3,
    failed: 0,
    pending: 0
  };
  expect(pullSummary(pull)).toBe("checks pass");
  expect(pullSummary({ ...pull, pending: 2, review: "APPROVED" })).toBe(
    "2 running · approved"
  );
  expect(
    pullSummary({ ...pull, failed: 1, pending: 2, review: "CHANGES_REQUESTED" })
  ).toBe("1 failing · changes requested");
  expect(pullSummary({ ...pull, passed: 0, draft: true })).toBe("draft");
  expect(pullSummary({ ...pull, state: "MERGED", failed: 1 })).toBe("merged");
});

test("review notes name the file and line they are about", () => {
  const patch = [
    "diff --git a/src/a.ts b/src/a.ts",
    "index 1..2 100644",
    "--- a/src/a.ts",
    "+++ b/src/a.ts",
    "@@ -10,3 +10,4 @@ function f() {",
    " const a = 1;",
    "-const b = 2;",
    "+const b = 3;",
    "+const c = 4;",
    " return a;",
    "diff --git a/gone.txt b/gone.txt",
    "deleted file mode 100644",
    "--- a/gone.txt",
    "+++ /dev/null",
    "@@ -1 +0,0 @@",
    "-bye",
    "\\ No newline at end of file",
    ""
  ].join("\n");
  const lines = patchLines(patch);
  expect(lines.map(({ file, line, kind }) => `${file}:${line}${kind}`)).toEqual(
    [
      "src/a.ts:10 ",
      "src/a.ts:11-",
      "src/a.ts:11+",
      "src/a.ts:12+",
      "src/a.ts:13 ",
      "gone.txt:1-"
    ]
  );
  expect(
    reviewMessage([{ ...lines[3]!, note: "Why 4?\nUse a name." }])
  ).toContain("- src/a.ts:12 `const c = 4;`\n  Why 4?\n  Use a name.");
});

test("only threads that just stopped are news", () => {
  const before = [
    thread({ id: "a", status: "running", title: "Fix it" }),
    thread({ id: "b", status: "running" }),
    thread({ id: "c", status: "running" }),
    thread({ id: "d", status: "idle" }),
    thread({ id: "f", status: "running", source: "router" })
  ];
  const after = [
    thread({ id: "a", status: "waiting", title: "Fix it" }),
    thread({ id: "b", status: "idle", error: "boom" }),
    thread({ id: "c", status: "running" }),
    thread({ id: "d", status: "idle" }),
    thread({ id: "e", status: "idle", title: "New" }),
    thread({ id: "f", status: "idle", source: "router" })
  ];
  expect(threadNews(before, after)).toEqual([
    { id: "a", title: "Fix it", body: "Needs your answer" },
    { id: "b", title: "Thread", body: "Failed" }
  ]);
  const pull = (fields: Partial<PullRequest>) =>
    thread({
      pull: {
        url: "u",
        state: "OPEN",
        draft: false,
        review: "",
        passed: 0,
        failed: 0,
        pending: 1,
        ...fields
      }
    });
  expect(threadNews([pull({})], [pull({ failed: 1 })])[0]?.body).toBe(
    "A check failed on the pull request"
  );
  expect(
    threadNews([pull({})], [pull({ review: "CHANGES_REQUESTED" })])[0]?.body
  ).toBe("Changes were requested on the pull request");
  // What a first look finds is no news.
  expect(threadNews([thread({})], [pull({ failed: 1 })])).toEqual([]);
});

const usageTask = (fields: Partial<UsageTask>): UsageTask => {
  const entry = (name: string, targets?: AccountRef[]): Automation => ({
    id: name,
    name,
    prompt: name,
    projectId: "p",
    settings: {
      harness: "claude",
      model: "opus",
      effort: "",
      permission: "supervised",
      plan: false
    },
    targets
  });
  return {
    id: "",
    name: "t",
    enabled: true,
    zone: "UTC",
    targets: [
      { provider: "anthropic", id: "a", allowance: "7d" },
      { provider: "openai", id: "b", allowance: "7d" }
    ],
    automations: [
      entry("one"),
      entry("two", [{ provider: "openai", id: "b" }])
    ],
    ...fields
  };
};

test("a usage task says when it runs and how often at most", () => {
  expect(
    describeUsageTask(
      usageTask({
        trigger: { period: "allowance", leadMinutes: 720 },
        conditions: [{ kind: "remaining", value: "75" }]
      })
    )
  ).toBe(
    "In the final 12 hours of each 7d allowance, if more than 75% is left (UTC). At most 3 threads per allowance period, because an automation runs once for each account."
  );
  expect(
    describeUsageTask(
      usageTask({
        repeat: "daily",
        time: "09:00",
        limit: "month",
        scopeMode: "combined",
        conditions: [{ kind: "spend", value: "100" }]
      })
    )
  ).toBe(
    "Every day at 09:00, if they spent less than $100 this month together (UTC). At most 2 threads per month."
  );
});

test("automations move within their list only", () => {
  expect(moveEntry(["a", "b", "c"], 2, 0)).toEqual(["c", "a", "b"]);
  expect(moveEntry(["a", "b", "c"], 0, 2)).toEqual(["b", "c", "a"]);
  expect(moveEntry(["a", "b"], 0, -1)).toEqual(["a", "b"]);
});

test("shows each byte of an agent's terminal once", () => {
  const output = (id: string, seq: number, text: string) => ({
    id,
    seq,
    data: btoa(text),
    cols: 80,
    rows: 24
  });
  const snapshot = { type: "snapshot" as const, projects: [], threads: [] };
  const read = (state: ControlState, seen: number) =>
    unseenOutput(state.machines[LOCAL]!.tty!, seen).map(
      ({ data, missed }) =>
        `${missed ? "reset " : ""}${new TextDecoder().decode(data)}`
    );
  let state = applyEvent(emptyState, {
    ...snapshot,
    tty: output("a", 5, "hello")
  });
  state = applyEvent(state, { type: "tty", ...output("a", 7, " !") });
  expect(read(state, 0)).toEqual(["hello", " !"]);
  expect(read(state, 5)).toEqual([" !"]);
  expect(read(state, 7)).toEqual([]);

  // A new stream repeats the end, or starts after a gap.
  state = applyEvent(state, { ...snapshot, tty: output("a", 9, "lo !!!") });
  expect(read(state, 7)).toEqual(["!!"]);
  expect(read(state, 1)).toEqual(["reset lo !!!"]);

  state = applyEvent(state, { type: "tty", ...output("b", 0, "") });
  expect(state.machines[LOCAL]!.tty).toEqual({
    id: "b",
    cols: 80,
    rows: 24,
    chunks: []
  });
  state = applyEvent(state, snapshot);
  expect(state.machines[LOCAL]!.tty).toBeUndefined();
});
