// Runs a router whose agents talk to each other with `mindctl thread`, also on
// a second machine, and an outside client that speaks A2A to it. The agents are stand-ins. Everything
// is in a temporary folder, so it can run anywhere:
//
//   MINDCTL=<binary> node cmd/mindctl/e2e/a2a.mjs
//
// With TCK=<clone of github.com/a2aproject/a2a-tck> it runs that compatibility
// kit against the router instead. This needs uv, and leaves the kit's report
// in the clone's reports folder.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync
} from "node:fs";
import { createServer as createProxy, request as forward } from "node:http";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

const mindctl = resolve(process.env.MINDCTL);
const agents = resolve(import.meta.dirname, "../../../apps/web/e2e/agents");
const work = mkdtempSync(join(tmpdir(), "mindctl-a2a-"));
const TOKEN = "e2e-management-token";

const freePort = () =>
  new Promise(done => {
    const server = createServer().listen(0, "127.0.0.1", () => {
      const { port } = server.address();
      server.close(() => done(port));
    });
  });
const port = await freePort();
const homeAt = home => ({
  HOME: home,
  XDG_CONFIG_HOME: join(home, ".config"),
  XDG_STATE_HOME: join(home, ".local/state"),
  XDG_CACHE_HOME: join(home, ".cache")
});
const env = {
  ...process.env,
  ...homeAt(join(work, "home")),
  PATH: `${join(work, "bin")}:${process.env.PATH}`,
  E2E_GATEWAY_TOKEN: "e2e-gateway-token",
  E2E_MANAGEMENT_TOKEN: TOKEN,
  E2E_ENCRYPTION_KEY: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
};
// This may itself run in a thread, or in a Git hook.
for (const name of Object.keys(env))
  if (/^(MINDCTL_|GIT_)/.test(name)) delete env[name];

for (const dir of ["bin", "app", "home/.config", "home/.local/state"])
  mkdirSync(join(work, dir), { recursive: true });
copyFileSync(join(agents, "claude"), join(work, "bin/claude"));
symlinkSync(mindctl, join(work, "bin/mindctl"));
const git = (...args) =>
  execFileSync(
    "git",
    [
      ...["-C", join(work, "app")],
      ...["-c", "user.name=E2E", "-c", "user.email=e2e@example.com"],
      ...["-c", "commit.gpgsign=false", ...args]
    ],
    { env, stdio: "pipe" }
  );
git("init", "-q", "-b", "main");
git("commit", "-q", "--allow-empty", "-m", "first");

const config = join(work, "router.yaml");
const log = join(work, "router.log");
let router, second;
const configure = (file, port, database, a2a) =>
  writeFileSync(
    file,
    `listen: 127.0.0.1:${port}
client_auth: { token_env: E2E_GATEWAY_TOKEN }
routing: { enabled: false }
compression: { enabled: false }
sqlite: { path: ${JSON.stringify(join(work, database))} }
encryption: { active_key_id: local, keys: { local: E2E_ENCRYPTION_KEY } }
management:
  enabled: true
  token_env: E2E_MANAGEMENT_TOKEN
  control: { enabled: true, a2a: ${JSON.stringify(a2a)} }
`
  );
async function start(enabled, devices = false) {
  configure(config, port, "router.db", { enabled, devices });
  const out = openSync(log, "a");
  router = spawn(mindctl, ["serve", "--config", config], {
    env,
    stdio: ["ignore", out, out]
  });
  for (const end = Date.now() + 15_000; ; await sleep(50)) {
    try {
      return await api("devices");
    } catch (error) {
      if (Date.now() > end) throw error;
    }
  }
}
async function stop() {
  const ended = new Promise(done => router.once("exit", done));
  router.kill();
  await ended;
}

async function api(path, body) {
  const response = await fetch(
    `http://127.0.0.1:${port}/v8/management/control/${path}`,
    {
      method: body ? "POST" : "GET",
      headers: { Authorization: `Bearer ${TOKEN}` },
      body: body && JSON.stringify(body)
    }
  );
  const text = await response.text();
  if (!response.ok) throw new Error(`${path}: ${text}`);
  return text ? JSON.parse(text) : null;
}

/** Runs `mindctl thread` as someone at a terminal, or as an agent would. */
function thread(...args) {
  return execFileSync(mindctl, ["thread", ...args, "--config", config], {
    env,
    encoding: "utf8",
    timeout: 30_000
  });
}
const id = output => /^\s*(\S+) /.exec(output)[1];
const create = prompt => id(thread("create", "--project", "app", prompt));
/** Has the agent of a thread run a command, and returns what it printed. */
function ask(parent, command) {
  thread("send", parent, `run ${command}`);
  return thread("wait", parent);
}

async function step(name, action) {
  const began = Date.now();
  await action();
  console.log(`ok   ${name} (${((Date.now() - began) / 1000).toFixed(1)}s)`);
}

// What the kit cannot find out here. An agent would have to return the kit's
// own files and texts, or no task. And the kit takes the error that it asks for
// in CORE-MULTI-002a, for an unknown contextId, as a failure.
const inapplicable = [
  "test_artifacts.py::TestTextArtifact",
  "test_artifacts.py::TestFileArtifact",
  "test_artifacts.py::TestFileUrlArtifact",
  "test_artifacts.py::TestDataArtifact",
  "test_artifacts.py::TestMessageResponse",
  "test_requirements.py::test_must_requirement[CORE-MULTI-002a-jsonrpc]"
].map(test => `--deselect=tests/compatibility/core_operations/${test}`);

/**
 * Runs the compatibility kit. It sends no credentials, and tells an agent what
 * to do by the start of a message's ID, which mindctl does not pass on. The
 * proxy adds the token, and says the same in words that the stand-in knows.
 */
async function kit(folder) {
  const proxy = createProxy(async (incoming, outgoing) => {
    let body = "";
    for await (const chunk of incoming.setEncoding("utf8")) body += chunk;
    try {
      const call = JSON.parse(body);
      // The kit has some names in snake case, which the protocol forbids.
      call.params = Object.fromEntries(
        Object.entries(call.params).map(([name, value]) => [
          name.replace(/_(.)/g, (_, letter) => letter.toUpperCase()),
          value
        ])
      );
      const message = call.params.message;
      const text = message?.parts?.find(part => part.text);
      if (text && /^tck-input-required/.test(message.messageId))
        text.text += " question";
      if (text && /resubscribe/.test(message.messageId))
        text.text = "run sleep 4";
      body = JSON.stringify(call);
    } catch {} // The kit also sends invalid JSON.
    const headers = { ...incoming.headers, authorization: `Bearer ${TOKEN}` };
    delete headers["transfer-encoding"];
    headers["content-length"] = Buffer.byteLength(body);
    forward(
      { port, path: incoming.url, method: incoming.method, headers },
      answer => {
        outgoing.writeHead(answer.statusCode, answer.headers);
        answer.pipe(outgoing);
      }
    )
      .on("error", () => outgoing.destroy())
      .end(body);
  });
  await new Promise(done => proxy.listen(0, "127.0.0.1", done));
  const url = `http://127.0.0.1:${proxy.address().port}`;
  const child = spawn(
    "uv",
    [
      ...["run", "--no-project", "--with-editable", "."],
      ...["python", "run_tck.py", "--sut-host", url, "--transport", "jsonrpc"],
      ...["--", ...inapplicable]
    ],
    { cwd: folder, stdio: "inherit" }
  );
  const code = await new Promise(done => child.on("close", done));
  proxy.close();
  proxy.closeAllConnections();
  assert.equal(code, 0, "the kit found something");
}

let failed = false;
try {
  await start(Boolean(process.env.TCK));
  await api("projects", { path: join(work, "app") });
  if (process.env.TCK) await kit(resolve(process.env.TCK));
  else await scenarios();
  console.log("all passed");
} catch (error) {
  failed = true;
  console.log("FAILED", error, readFileSync(log, "utf8").slice(-4000));
} finally {
  second?.kill();
  if (router) await stop();
  if (!failed) rmSync(work, { recursive: true, force: true });
}
process.exitCode = failed ? 1 : 0;

async function scenarios() {
  let other, parent;

  await step("an agent reaches its own workers only by default", () => {
    other = create("theirs");
    parent = create(
      `run mindctl thread create --name helper "hello worker" && mindctl thread wait`
    );
    const said = thread("wait", parent);
    assert.match(said, /You said: hello worker/);
    assert.match(said, /exit 0/);
    const list = ask(parent, "mindctl thread list --all");
    assert.match(list, /helper/);
    assert.ok(!list.includes(other), list);
    assert.match(
      ask(parent, `mindctl thread send ${other} hi`),
      /no such worker/
    );
  });

  await step(
    "with A2A it messages a thread that is not its worker",
    async () => {
      await stop();
      await start(true);
      const said = ask(
        parent,
        `W=$(mindctl thread create --name second "hello again" | cut -d' ' -f1) && mindctl thread send ${other} "hello neighbor" && mindctl thread wait $W ${other}`
      );
      assert.match(said, /You said: hello again/);
      assert.match(said, /You said: hello neighbor/);
      assert.match(said, /exit 0/);
      const own = ask(parent, "mindctl thread list");
      assert.match(own, /helper/);
      assert.ok(!own.includes(other), own);
      assert.ok(ask(parent, "mindctl thread list --all").includes(other));
    }
  );

  await step("a wait ends when a thread needs the user", () => {
    const said = ask(
      parent,
      `W=$(mindctl thread create "a question" | cut -d' ' -f1) && mindctl thread wait $W`
    );
    assert.match(said, / waiting  claude/);
  });

  await step("a wait gives up in time", () => {
    const said = ask(
      parent,
      `W=$(mindctl thread create "wait" | cut -d' ' -f1) && mindctl thread wait --timeout 1s $W`
    );
    assert.match(said, /still working after 1s/);
  });

  await step("an outside client starts a thread and follows it", async () => {
    const card = await (
      await fetch(`http://127.0.0.1:${port}/.well-known/agent-card.json`)
    ).json();
    const response = await fetch(card.supportedInterfaces[0].url, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${TOKEN}`,
        "Content-Type": "application/json",
        "A2A-Version": "1.0"
      },
      body: JSON.stringify({
        jsonrpc: "2.0",
        id: "one",
        method: "SendStreamingMessage",
        params: {
          message: {
            messageId: "m",
            role: "ROLE_USER",
            parts: [{ text: "hello from outside" }]
          },
          metadata: { mindctl: { project: "app" } }
        }
      })
    });
    const events = (await response.text())
      .split("\n\n")
      .filter(event => event.startsWith("data: "))
      .map(event => JSON.parse(event.slice(6)));
    assert.ok(events.every(event => event.id === "one"));
    assert.ok(events[0].result.task);
    assert.equal(
      events.at(-1).result.statusUpdate.status.state,
      "TASK_STATE_COMPLETED"
    );
    let reply = "";
    for (const { result } of events) {
      const update = result.artifactUpdate;
      if (update?.artifact.artifactId === "reply")
        reply = (update.append ? reply : "") + update.artifact.parts[0].text;
    }
    assert.equal(reply, "You said: hello from outside");
  });

  // The other machine has A2A off: the router's setting counts.
  const box = {
    env: { ...env, ...homeAt(join(work, "box")) },
    config: join(work, "box.yaml"),
    project: join(work, "far")
  };
  const onBox = (...args) =>
    execFileSync(mindctl, [...args, "--config", box.config], {
      env: box.env,
      encoding: "utf8",
      timeout: 30_000
    });
  await step("a second machine is paired", async () => {
    for (const dir of [".config", ".local/state"])
      mkdirSync(join(work, "box", dir), { recursive: true });
    mkdirSync(box.project);
    configure(box.config, await freePort(), "box.db", { enabled: false });
    const { code } = await api("devices/pair", {});
    execFileSync(
      mindctl,
      ["relay", "join", `http://127.0.0.1:${port}`, code, "--name", "box"],
      { env: box.env, stdio: "pipe" }
    );
    const out = openSync(join(work, "box.log"), "a");
    second = spawn(mindctl, ["serve", "--config", box.config], {
      env: box.env,
      stdio: ["ignore", out, out]
    });
    for (const end = Date.now() + 15_000; ; await sleep(50)) {
      const { devices } = await api("devices");
      const joined = devices.find(({ relay }) => relay);
      if (joined?.status === "online") {
        await api(`on/${joined.id}/projects`, { path: box.project });
        break;
      }
      assert.ok(Date.now() < end, "the second machine did not connect");
    }
  });

  await step("an agent does not reach it unless that is allowed", () =>
    assert.match(
      ask(parent, `mindctl thread create --device box "run pwd"`),
      /management\.control\.a2a\.devices[^]*exit 1/
    )
  );

  await step("an agent works with the threads of the machine", async () => {
    await stop();
    await start(true, true);
    for (const end = Date.now() + 45_000; ; await sleep(100)) {
      const { devices } = await api("devices");
      if (devices.some(({ relay, status }) => relay && status === "online"))
        break;
      assert.ok(Date.now() < end, "the second machine did not come back");
    }
    const said = ask(
      parent,
      `mindctl thread create --device box --name there "run pwd" && mindctl thread wait --device box`
    );
    assert.ok(said.includes(`${box.project}\n`), said);
    assert.ok(!ask(parent, "mindctl thread list --all").includes("there"));
    const theirs = id(onBox("thread", "create", "--project", "far", "hi"));
    const seen = ask(parent, "mindctl thread list --device box --all");
    assert.ok(seen.includes(theirs) && seen.includes("there"), seen);
    const told = ask(
      parent,
      `mindctl thread send --device box ${theirs} "hello box" && mindctl thread wait --device box ${theirs}`
    );
    assert.match(told, /You said: hello box/);
    assert.match(
      ask(parent, "mindctl thread list --device nowhere"),
      /there is box/
    );
  });
}
