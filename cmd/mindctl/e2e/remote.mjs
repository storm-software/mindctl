// Runs `mindctl remote` and `mindctl thread` against a real SSH server, with
// systemd on Linux and launchd on macOS. The server is a new user on this
// machine, who has never logged in. It changes the machine's users, trusted
// certificates and hosts file, so it runs in CI only: see
// .github/workflows/remote.yml.
//
//   MINDCTL=<binary> node cmd/mindctl/e2e/remote.mjs
//
// The binary must have the version of a release. With RELEASED=1 the server
// downloads that release. Otherwise the release must be older than
// `mindctl serve service`: the server must refuse it, and gets the binary.
import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import {
  appendFileSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  writeFileSync
} from "node:fs";
import { connect } from "node:net";
import { homedir, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { createServer } from "node:tls";

if (!process.env.GITHUB_ACTIONS)
  throw new Error("this changes the machine's users; run it in CI only");

const mac = process.platform === "darwin";
const released = process.env.RELEASED === "1";
const mindctl = resolve(process.env.MINDCTL);
const agents = resolve(import.meta.dirname, "../../../apps/web/e2e/agents");
const work = mkdtempSync(join(tmpdir(), "mindctl-remote-"));
const USER = "mindctl-e2e";
const home = mac ? `/Users/${USER}` : `/home/${USER}`;
const HTTPS = "https://router.test:18443";
const TOKEN = "e2e-management-token";

const run = (command, args, options = {}) =>
  execFileSync(command, args, { encoding: "utf8", stdio: "pipe", ...options });
const sudo = (...args) => run("sudo", args);
/** Runs a command that may fail, such as one for something already done. */
const attempt = (command, ...args) =>
  spawnSync(command, args, { encoding: "utf8" });

async function until(what, check, seconds = 40) {
  let last;
  for (const end = Date.now() + seconds * 1000; Date.now() < end;) {
    try {
      const value = await check();
      if (value) return value;
      last = value;
    } catch (error) {
      last = error;
    }
    await sleep(300);
  }
  throw new Error(`${what} did not happen in ${seconds}s`, { cause: last });
}

async function step(name, action) {
  const began = Date.now();
  await action();
  console.log(`ok   ${name} (${((Date.now() - began) / 1000).toFixed(1)}s)`);
}

// --- The router, with its own home, on this machine's user ---------------

const env = {
  ...process.env,
  HOME: join(work, "home"),
  XDG_CONFIG_HOME: join(work, "home/.config"),
  XDG_STATE_HOME: join(work, "home/.local/state"),
  PATH: `${join(work, "bin")}:${process.env.PATH}`,
  E2E_GATEWAY_TOKEN: "e2e-gateway-token",
  E2E_MANAGEMENT_TOKEN: TOKEN,
  E2E_ENCRYPTION_KEY: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
};
for (const dir of ["bin", "home/.config", "home/.local/state"])
  mkdirSync(join(work, dir), { recursive: true });
// The stand-ins for agents and gh, but not the one for ssh.
for (const name of ["claude", "codex", "cursor-agent", "opencode", "gh"])
  run("cp", [join(agents, name), join(work, "bin")]);
const config = join(work, "router.yaml");
writeFileSync(
  config,
  `listen: 127.0.0.1:18787
client_auth: { token_env: E2E_GATEWAY_TOKEN }
routing: { enabled: false }
compression: { enabled: false }
sqlite: { path: ${JSON.stringify(join(work, "router.db"))} }
encryption: { active_key_id: local, keys: { local: E2E_ENCRYPTION_KEY } }
management:
  enabled: true
  token_env: E2E_MANAGEMENT_TOKEN
  control: { enabled: true }
`
);

let router;
const log = join(work, "router.log");
async function startRouter() {
  const out = openSync(log, "a");
  router = spawn(mindctl, ["serve", "--config", config], {
    env,
    stdio: ["ignore", out, out]
  });
  await until("the router's start", () => api("GET", "devices"));
}
async function stopRouter() {
  const ended = new Promise(done => router.once("exit", done));
  router.kill();
  await ended;
}

async function api(method, path, body) {
  const response = await fetch(
    `http://127.0.0.1:18787/v8/management/control/${path}`,
    {
      method,
      headers: { Authorization: `Bearer ${TOKEN}` },
      body: body && JSON.stringify(body)
    }
  );
  const text = await response.text();
  if (!response.ok) throw new Error(`${method} ${path}: ${text}`);
  return text ? JSON.parse(text) : null;
}

// Not the synchronous kind: the TLS proxy below runs in this process.
function cli(...args) {
  return new Promise(done => {
    const child = spawn(mindctl, [...args, "--config", config], { env });
    let output = "";
    child.stdout.on("data", data => (output += data));
    child.stderr.on("data", data => (output += data));
    child.on("close", code => done({ code, output }));
  });
}
async function ok(...args) {
  const { code, output } = await cli(...args);
  assert.equal(code, 0, `mindctl ${args.join(" ")}:\n${output}`);
  return output;
}
async function fails(pattern, ...args) {
  const { code, output } = await cli(...args);
  assert.notEqual(
    code,
    0,
    `mindctl ${args.join(" ")} did not fail:\n${output}`
  );
  assert.match(output, pattern);
}
const machines = async () =>
  (await api("GET", "devices")).devices.filter(device => device.relay);
const online = () =>
  until("the server's connection", async () => {
    const [server, ...others] = await machines();
    assert.deepEqual(others, []);
    // Listed as online and answering are not the same after a lost link.
    await api("GET", `on/${server.id}/tools`);
    return server.status === "online" && server;
  });

// --- The server: a new user behind the machine's sshd --------------------

const server = command => run("ssh", ["e2e-server", command]);
const service = () =>
  attempt("pgrep", "-u", USER, "-f", "mindctl serve").stdout.trim();
const tunnels = () => attempt("pgrep", "-f", "^ssh .* -N .*-R ").stdout.trim();

function addUser() {
  if (mac) {
    sudo("sysadminctl", "-addUser", USER, "-password", crypto.randomUUID());
    sudo("createhomedir", "-c", "-u", USER);
    attempt("sudo", "launchctl", "enable", "system/com.openssh.sshd");
    attempt(
      "sudo",
      ...["launchctl", "bootstrap", "system"],
      "/System/Library/LaunchDaemons/ssh.plist"
    );
    attempt(
      "sudo",
      ...["dseditgroup", "-o", "edit", "-a", USER, "-t", "user"],
      "com.apple.access_ssh"
    );
  } else {
    // The image's template for new homes is large and has profiles of its own.
    const skeleton = join(work, "skeleton");
    mkdirSync(skeleton);
    sudo("useradd", "-m", "-k", skeleton, "-s", "/bin/bash", USER);
    sudo("systemctl", "start", "ssh");
    // The runner's image gives every user the runner's own folders and session.
    sudo("sed", "-i", "-E", "/^(XDG|DBUS)_/d", "/etc/environment");
  }
  const key = join(work, "key");
  run("ssh-keygen", ["-q", "-t", "ed25519", "-N", "", "-f", key]);
  run("ssh-keygen", ["-q", "-t", "ed25519", "-N", "", "-f", `${key}-other`]);

  const files = join(work, "server");
  mkdirSync(join(files, ".ssh"), { recursive: true });
  run("cp", [`${key}.pub`, join(files, ".ssh/authorized_keys")]);
  run("cp", ["-R", join(work, "bin"), join(files, "agents")]);
  // The agents are Node scripts, and this user cannot read our Node.
  run("cp", [process.execPath, join(files, "agents/node")]);
  // A profile that prints and reads, as some do.
  const profile = `echo "Welcome to $(uname -n)"\ncat >/dev/null\nexport PATH="$HOME/agents:$PATH"\n`;
  writeFileSync(join(files, ".profile"), profile);
  writeFileSync(join(files, ".zprofile"), profile);
  sudo("cp", "-R", `${files}/.`, home);
  sudo("chown", "-R", USER, home);
  sudo("chmod", "700", `${home}/.ssh`);
  sudo("chmod", "600", `${home}/.ssh/authorized_keys`);

  mkdirSync(join(homedir(), ".ssh"), { recursive: true, mode: 0o700 });
  const host = (name, identity) =>
    `Host ${name}\n  HostName 127.0.0.1\n  User ${USER}\n  IdentityFile ${identity}\n  IdentitiesOnly yes\n`;
  appendFileSync(
    join(homedir(), ".ssh/config"),
    `\n${host("e2e-server", key)}${host("e2e-nobody", `${key}-other`)}`
  );
}

/** Serves the router at an address that this user's server can reach. */
function serveHTTPS() {
  const [key, certificate] = [join(work, "tls.key"), join(work, "tls.crt")];
  run("openssl", [
    ...["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "30"],
    ...["-subj", "/CN=router.test", "-keyout", key, "-out", certificate],
    ...["-addext", "subjectAltName=DNS:router.test"],
    ...["-addext", "extendedKeyUsage=serverAuth"]
  ]);
  sudo("sh", "-c", "echo '127.0.0.1 router.test' >>/etc/hosts");
  if (mac) {
    sudo(
      ...["security", "add-trusted-cert", "-d", "-r", "trustRoot"],
      ...["-k", "/Library/Keychains/System.keychain", certificate]
    );
  } else {
    sudo("cp", certificate, "/usr/local/share/ca-certificates/router-test.crt");
    sudo("update-ca-certificates");
  }
  const options = { key: readFileSync(key), cert: readFileSync(certificate) };
  createServer(options, socket => {
    const upstream = connect(18787, "127.0.0.1");
    socket.on("error", () => upstream.destroy());
    upstream.on("error", () => socket.destroy());
    socket.pipe(upstream).pipe(socket);
  })
    .listen(18443, "127.0.0.1")
    .unref();
}

function diagnose() {
  console.log("--- the router\n", readFileSync(log, "utf8").slice(-4000));
  const show = mac
    ? `launchctl print user/$(id -u)/com.stormsoftware.mindctl | head -40; tail -n 40 ~/Library/Logs/mindctl.log`
    : `export XDG_RUNTIME_DIR=/run/user/$(id -u); systemctl --user status mindctl --no-pager; systemctl --user show mindctl -p Environment; ls -a; loginctl show-user ${USER}`;
  const { stdout, stderr } = attempt("ssh", "e2e-server", show);
  console.log("--- the server\n", stdout, stderr);
  if (!mac)
    console.log(
      attempt(
        "sudo",
        ...["journalctl", "-n", "60", "--no-pager", "-o", "cat"],
        ...["_UID=0", "+", `_UID=${run("id", ["-u", USER]).trim()}`]
      ).stdout
    );
  console.log("--- processes\n", attempt("ps", "-u", USER, "-f").stdout);
}

/** The ID that `thread create` prints first. */
const id = output => output.split(/\s/, 1)[0];
const git = (folder, ...args) =>
  `git -C ${folder} -c user.name=E2E -c user.email=e2e@example.com ${args.join(" ")}`;

try {
  await step("a new user on this machine", addUser);
  run("cp", [mindctl, join(work, "bin/mindctl")]);
  await step("the router starts", startRouter);

  await step("a server with an unknown host key is refused", () =>
    fails(/Host key verification failed/, "remote", "add", "e2e-server")
  );
  const keys = run("ssh-keyscan", ["127.0.0.1"]);
  appendFileSync(join(homedir(), ".ssh/known_hosts"), keys);
  await step("a server that lets nobody in is refused", () =>
    fails(/Permission denied/, "remote", "add", "e2e-nobody")
  );

  if (!released) {
    await step("a release that is too old is downloaded and refused", () =>
      fails(/install a newer mindctl/, "remote", "add", "e2e-server")
    );
    run("sh", [
      "-c",
      `ssh e2e-server 'cat >.local/bin/new && chmod 755 .local/bin/new && mv .local/bin/new .local/bin/mindctl' <"$0"`,
      mindctl
    ]);
  }
  assert.deepEqual(await machines(), []);
  assert.equal(service(), "");

  let added;
  await step("a server is added through a tunnel", async () => {
    await ok("remote", "add", "e2e-server", "--name", "box");
    added = await online();
    assert.equal(added.name, "box");
    assert.match(await ok("remote", "list"), /box +online +e2e-server/);
    assert.notEqual(service(), "");
    assert.notEqual(tunnels(), "");
  });

  await step("a thread runs, commits and pushes on the server", async () => {
    server(
      `git init -q --bare origin.git && git init -q -b main app && git -C app remote add origin ~/origin.git &&
       git -C app config user.name E2E && git -C app config user.email e2e@example.com && ${git("app", "commit", "-q", "--allow-empty", "-m", "first")}`
    );
    const on = `on/${added.id}`;
    await api("POST", `${on}/projects`, { path: `${home}/app` });
    const there = ["--device", "box"];
    const thread = id(
      await ok("thread", "create", ...there, "--project", "app", "write one")
    );
    assert.match(
      await ok("thread", "wait", ...there, thread),
      /You said: write one/
    );
    await ok("thread", "send", ...there, thread, "hello again");
    assert.match(
      await ok("thread", "wait", ...there, thread),
      /You said: hello again/
    );
    assert.match(await ok("thread", "list", ...there), new RegExp(thread));
    const act = body => api("POST", `${on}/threads/${thread}/git`, body);
    await act({ action: "commit", title: "Add a file" });
    await act({ action: "push" });
    assert.match(
      server("git -C origin.git log --all --format=%s"),
      /Add a file/
    );
  });

  await step("the server returns after its service is killed", async () => {
    const before = service();
    sudo("pkill", "-9", "-u", USER, "-f", "mindctl serve");
    await until("a new service", () => service() && service() !== before);
    await online();
  });
  await step("the server returns after its tunnel is killed", async () => {
    const before = tunnels();
    run("pkill", ["-f", "^ssh .* -N .*-R "]);
    await until("a new tunnel", () => tunnels() && tunnels() !== before);
    await online();
  });
  await step("the server returns after the router restarts", async () => {
    await stopRouter();
    await until("the tunnel's end", () => !tunnels());
    await startRouter();
    await online();
  });

  await step("the server is added again, at the router's URL", async () => {
    serveHTTPS();
    await ok("remote", "add", "e2e-server", "--name", "box", "--router", HTTPS);
    const again = await online();
    assert.notEqual(again.id, added.id);
    assert.equal(tunnels(), "", "a server that needs no tunnel has one");
  });
  await step("the service outlives the user's last session", async () => {
    // systemd ends a user's services 10 seconds after the last session.
    const before = service();
    await sleep(15_000);
    assert.equal(service(), before);
    await online();
  });
  await step("--tunnel is used though the URL works", async () => {
    await ok("remote", "add", "e2e-server", "--router", HTTPS, "--tunnel");
    await online();
    assert.notEqual(tunnels(), "");
  });

  await step("a server that is removed can be added at once", async () => {
    await ok("remote", "remove", "e2e-server");
    await ok("remote", "add", "e2e-server", "--name", "box");
    await online();
  });
  await step("removing the server stops its service", async () => {
    await ok("remote", "remove", "box");
    await until("the service's end", () => !service() && !tunnels());
    assert.deepEqual(await machines(), []);
    server(
      `test ! -e ~/.config/systemd/user/mindctl.service && test ! -e ~/Library/LaunchAgents/com.stormsoftware.mindctl.plist && test -d ~/app`
    );
  });

  await step("a thread works in picked repositories", async () => {
    const folder = join(work, "platform");
    for (const name of ["api", "web"])
      run("sh", [
        "-c",
        `git init -q -b main ${folder}/${name} && ${git(`${folder}/${name}`, "commit", "-q", "--allow-empty", "-m", "first")}`
      ]);
    await api("POST", "projects", { path: folder });
    const create = ["thread", "create", "--project", "platform"];
    const listing = async (...members) => {
      const thread = id(await ok(...create, ...members, "run ls"));
      return ok("thread", "wait", thread);
    };
    const one = await listing("--member", "api");
    assert.match(one, /\bapi\b/);
    assert.doesNotMatch(one, /^\s*web$/m);
    assert.match(await listing(), /api\s+web/);
    await fails(
      /no repository called nope/,
      ...create,
      "--member",
      "nope",
      "x"
    );
  });

  await step("an agent reaches its own workers only", async () => {
    const other = id(
      await ok("thread", "create", "--project", "platform", "hi")
    );
    const parent = id(
      await ok(
        ...["thread", "create", "--project", "platform"],
        `run mindctl thread create --name helper "hello worker" && mindctl thread wait`
      )
    );
    const said = await ok("thread", "wait", parent);
    assert.match(said, /You said: hello worker/);
    assert.match(said, /exit 0/);
    const ask = async command => {
      await ok("thread", "send", parent, `run ${command}`);
      return ok("thread", "wait", parent);
    };
    const own = await ask("mindctl thread list");
    assert.doesNotMatch(own, new RegExp(other));
    assert.match(
      await ask(`mindctl thread send ${other} hi`),
      /no such worker/
    );
    assert.match(
      await ask(
        `curl -s -o /dev/null -w 'status %{http_code}' -H "Authorization: Bearer $MINDCTL_AGENT_TOKEN" $MINDCTL_AGENT_URL/v8/management/control/devices`
      ),
      /status 401/
    );
    const worker = /(\S+) .*helper$/m.exec(own)[1];
    await ok("thread", "send", worker, "run mindctl thread create nested");
    assert.doesNotMatch(await ok("thread", "wait", worker), /exit 0/);
  });
  console.log("all passed");
} catch (error) {
  console.log("FAILED", error);
  diagnose();
  process.exitCode = 1;
} finally {
  router?.kill();
}
