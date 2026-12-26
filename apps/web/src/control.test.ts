import { expect, test, vi } from "vitest";
import type { ControlState, Device, Item, Thread } from "./control";
import {
  applyEvent,
  createControlClient,
  emptyState,
  LOCAL,
  readEvents,
  splitPatch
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
