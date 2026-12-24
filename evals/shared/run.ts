import { spawn, spawnSync } from "node:child_process";
import { appendFileSync, existsSync, mkdirSync, mkdtempSync, openSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { DatabaseSync } from "node:sqlite";
import { parseArgs } from "node:util";
import { type Case, writeFiles } from "./case.ts";
import { type Row, summarize } from "./summary.ts";

const repo = resolve(import.meta.dirname, "../..");

/** The two features under test, on and off. */
const modes = {
  baseline: { shortening: false, compression: false },
  compression: { shortening: false, compression: true },
  shortening: { shortening: true, compression: false },
  both: { shortening: true, compression: true },
} as const;
type Mode = keyof typeof modes;

/** Codex's own login. Only the gateway and the usage check read it, and nothing copies it. */
const authFile = join(process.env.CODEX_HOME ?? join(homedir(), ".codex"), "auth.json");

/** Codex itself. A wrapper that loads secrets would replace the run's own token. */
const codexBinary = process.env.EVAL_CODEX ?? "codex";

/** Outside the repository, where an agent could find the answers, and outside /tmp, which Codex rejects as a home. */
const workRoot = join(homedir(), ".cache", "mindctl-evals");

/** Percent of the subscription's weekly limit already used, as the Codex CLI reads it. */
const planUsed = async () => {
  const { tokens } = JSON.parse(readFileSync(authFile, "utf8"));
  const response = await fetch("https://chatgpt.com/backend-api/wham/usage", {
    headers: { Authorization: `Bearer ${tokens.access_token}`, "ChatGPT-Account-Id": tokens.account_id },
    signal: AbortSignal.timeout(20_000),
  });
  if (!response.ok) throw new Error(`read plan usage: HTTP ${response.status}`);
  const { rate_limit: limit } = (await response.json()) as { rate_limit: { primary_window?: { used_percent: number }; secondary_window?: { used_percent: number } } };
  return Math.max(limit.primary_window?.used_percent ?? 0, limit.secondary_window?.used_percent ?? 0);
};

/** The model's entry in config.example.yaml, or `priceAs`'s under its name, so prices are never copied here. */
const modelConfig = (model: string, priceAs: string) => {
  const example = readFileSync(join(repo, "config.example.yaml"), "utf8");
  const block = example.split(/^(?=  - id: )/m).find((entry) => entry.startsWith(`  - id: ${priceAs}\n`) && entry.includes("input_price:"));
  if (!block) throw new Error(`config.example.yaml has no model ${priceAs}; pass --price-as`);
  // The last entry of the list is followed by other settings.
  return block.split("\n").filter((line, i) => i === 0 || line.startsWith("    ")).join("\n").replace(priceAs, model);
};

const freePort = () =>
  new Promise<number>((done, fail) => {
    const server = createServer();
    server.once("error", fail);
    server.listen(0, "127.0.0.1", () => {
      const { port } = server.address() as { port: number };
      server.close(() => done(port));
    });
  });

const runCase = async (entry: Case, mode: Mode, sample: number, model: string, priceAs: string, effort: string, binary: string, log: string): Promise<Row> => {
  const { shortening, compression } = modes[mode];
  const root = mkdtempSync(join(workRoot, "run-"));
  const [home, work] = [join(root, "home"), join(root, "acme")];
  const port = await freePort();
  writeFiles(work, entry.files);
  spawnSync("git", ["init", "-q"], { cwd: work });
  writeFiles(home, {
    ".codex/config.toml": [
      `model = "${model}"`, `model_provider = "mindctl"`, `model_reasoning_effort = "${effort}"`, `approval_policy = "never"`, `sandbox_mode = "workspace-write"`,
      `[model_providers.mindctl]`, `name = "Mindctl"`, `base_url = "http://127.0.0.1:${port}/v1"`, `wire_api = "responses"`, `env_http_headers = { "X-Mindctl-Token" = "MINDCTL_GATEWAY_TOKEN" }`,
      // What setup installs with `context_manager.codex` set, except for the port. Without the feature there is no bridge.
      ...(shortening
        ? [`[mcp_servers.mindctl-context-manager]`, `command = "${binary}"`, `args = ["context", "serve", "--url", "http://127.0.0.1:${port}"]`, `env_vars = ["MINDCTL_GATEWAY_TOKEN"]`, `default_tools_approval_mode = "approve"`]
        : []),
    ].join("\n") + "\n",
    "config/mindctl/config.yaml": [
      // The trace says why a result was not shortened, without its content.
      `debug: true`, `listen: "127.0.0.1:${port}"`, `client_auth: { token_env: MINDCTL_GATEWAY_TOKEN, header: X-Mindctl-Token }`,
      // The model is explicit, so nothing is ever classified.
      `classifier: { endpoint: "http://127.0.0.1:9", token_env: MINDCTL_GATEWAY_TOKEN }`,
      `sqlite: { path: "${join(root, "gateway.db")}" }`, `encryption: { active_key_id: eval, keys: { eval: EVAL_KEY } }`, `routing: { min_tier: T0, max_tier: T6 }`,
      `context_manager: { enabled: ${shortening} }`, `compression: { enabled: ${compression}, mode: cache }`,
      `providers:`, `  - id: openai`, `    base_url: https://chatgpt.com/backend-api/codex`, `    auth: chatgpt_oauth_passthrough`, `    credential_file: ${JSON.stringify(authFile)}`,
      `models:`, modelConfig(model, priceAs),
    ].join("\n") + "\n",
  });
  // Share the installed compression runtime, but not its logs.
  mkdirSync(join(home, "cache/mindctl"), { recursive: true });
  for (const name of ["compression", "uv", "python"]) {
    const installed = join(process.env.XDG_CACHE_HOME ?? join(homedir(), ".cache"), "mindctl", name);
    if (existsSync(installed)) symlinkSync(installed, join(home, "cache/mindctl", name));
  }
  const env = {
    PATH: process.env.PATH!, HOME: home, XDG_CONFIG_HOME: join(home, "config"), XDG_CACHE_HOME: join(home, "cache"), XDG_STATE_HOME: join(home, "state"),
    LANG: "C.UTF-8", TERM: "dumb", MINDCTL_GATEWAY_TOKEN: crypto.randomUUID(),
  };
  const gatewayLog = openSync(`${log}.gateway.log`, "w");
  const gateway = spawn(binary, ["--config", join(home, "config/mindctl/config.yaml"), "serve"], {
    env: { ...env, EVAL_KEY: Buffer.from(crypto.getRandomValues(new Uint8Array(32))).toString("base64") }, stdio: ["ignore", gatewayLog, gatewayLog],
  });
  const stopped = new Promise<void>((done) => gateway.once("exit", () => done()));
  let error: string | undefined;
  let answer = "";
  let [retrievals, commands, seconds] = [0, 0, 0];
  try {
    const deadline = Date.now() + 60_000;
    while (!(await fetch(`http://127.0.0.1:${port}/readyz`).then((response) => response.ok, () => false))) {
      if (gateway.exitCode !== null || Date.now() > deadline) throw new Error("the gateway did not start");
      await sleep(100);
    }
    const started = Date.now();
    const codex = spawn(codexBinary, ["exec", "--json", "--skip-git-repo-check", entry.prompt], { cwd: work, env, stdio: ["ignore", openSync(`${log}.jsonl`, "w"), openSync(`${log}.stderr.log`, "w")], timeout: 900_000 });
    const code = await new Promise<number | null>((done, fail) => codex.once("error", fail).once("exit", done));
    seconds = (Date.now() - started) / 1000;
    if (code !== 0) error = code === null ? "timed out" : `codex exited with ${code}`;
    for (const line of readFileSync(`${log}.jsonl`, "utf8").split("\n")) {
      if (!line.startsWith("{")) continue;
      const { type, item } = JSON.parse(line);
      if (type !== "item.completed") continue;
      if (item.type === "agent_message") answer = item.text;
      if (item.type === "command_execution") commands++;
      if (item.type === "mcp_tool_call" && item.tool === "ctx_search") retrievals++;
    }
  } catch (cause) {
    error = String(cause);
  } finally {
    gateway.kill("SIGTERM");
    await stopped;
  }
  const usage = { requests: 0, input: 0, cached: 0, output: 0, cost: 0, shortened: 0, claimed: 0, compressed: 0 };
  if (existsSync(join(root, "gateway.db"))) {
    const db = new DatabaseSync(join(root, "gateway.db"));
    Object.assign(
      usage,
      db.prepare(`SELECT COUNT(*) AS requests, COALESCE(SUM(input_tokens), 0) AS input, COALESCE(SUM(cached_input_tokens), 0) AS cached, COALESCE(SUM(output_tokens), 0) AS output,
        COALESCE(SUM(actual_cost), 0) AS cost, COALESCE(SUM(tool_tokens_saved > 0), 0) AS shortened, COALESCE(SUM(tool_savings), 0) AS claimed, COALESCE(SUM(compression_tokens_saved), 0) AS compressed FROM attempt_savings`).get(),
    );
    db.close();
  }
  // Only the last request counts: it carries every result of the session.
  let skipped: Record<string, number> = {};
  const logs = join(home, "cache/mindctl/logs");
  for (const file of existsSync(logs) ? readdirSync(logs) : []) {
    for (const line of readFileSync(join(logs, file), "utf8").split("\n")) {
      if (line.includes('"route.context.reduced"')) skipped = JSON.parse(line).skipped ?? {};
    }
  }
  if (usage.requests === 0) error ??= "no successful model request";
  const verdict = entry.grade({ dir: work, answer });
  // Codex can leave a helper that still writes to its home for a moment. A leftover directory must not end the eval.
  try {
    rmSync(root, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 });
  } catch (cause) {
    console.error(`could not remove ${root}: ${cause}`);
  }
  return { case: entry.id, mode, sample, ...verdict, ...(error === undefined ? {} : { error }), seconds, ...usage, retrievals, commands, skipped };
};

export const runEval = async (name: string, cases: readonly Case[]) => {
  const { values } = parseArgs({
    options: {
      out: { type: "string" },
      model: { type: "string", default: "gpt-6.3-astra" },
      "price-as": { type: "string" },
      effort: { type: "string", default: "medium" },
      case: { type: "string", multiple: true },
      mode: { type: "string", multiple: true },
      samples: { type: "string", default: "3" },
      concurrency: { type: "string", default: "3" },
      "max-plan-percent": { type: "string", default: "20" },
    },
  });
  if (!values.out) throw new Error("Use --out <directory>, such as evals/runs/first.");
  const selected = cases.filter((entry) => values.case?.includes(entry.id) ?? true);
  const chosen = (Object.keys(modes) as Mode[]).filter((mode) => values.mode?.includes(mode) ?? true);
  if (selected.length === 0 || chosen.length === 0) throw new Error("No case or mode matches.");
  const out = join(resolve(values.out), name);
  mkdirSync(join(out, "transcripts"), { recursive: true });
  const results = join(out, "results.ndjson");
  if (existsSync(results)) throw new Error(`${results} exists; choose another --out.`);

  const binary = join(out, "mindctl");
  const build = spawnSync("go", ["build", "-o", binary, "./cmd/mindctl"], { cwd: repo, stdio: "inherit" });
  if (build.status !== 0) throw new Error("go build failed; run this in `devenv shell`.");

  mkdirSync(workRoot, { recursive: true });
  // Shuffle within each sample, so a slow or cold period cannot favor one mode.
  const queue = Array.from({ length: Number(values.samples) }, (_, sample) =>
    selected.flatMap((entry) => chosen.map((mode) => ({ entry, mode, sample, order: Math.random() }))).sort((a, b) => a.order - b.order),
  ).flat();
  const priceAs = values["price-as"] ?? values.model;
  const limit = Number(values["max-plan-percent"]);
  const before = await planUsed();
  const rows: Row[] = [];
  let stopped = "";
  const worker = async () => {
    for (let next = queue.shift(); next && !stopped; next = queue.shift()) {
      const used = await planUsed().catch(() => 100);
      if (used >= limit) {
        stopped = `Stopped early: ${used}% of the plan's weekly limit is used, and --max-plan-percent is ${limit}.`;
        break;
      }
      const { entry, mode, sample } = next;
      const row = await runCase(entry, mode, sample, values.model, priceAs, values.effort, binary, join(out, "transcripts", `${entry.id}.${mode}.${sample}`));
      rows.push(row);
      appendFileSync(results, JSON.stringify(row) + "\n");
      console.log(`${entry.id} ${mode} #${sample}: ${row.error ?? (row.pass ? "correct" : `WRONG (${row.reason})`)}, $${row.cost.toFixed(4)}, ${row.requests} requests, ${row.seconds.toFixed(0)} s`);
    }
  };
  await Promise.all(Array.from({ length: Number(values.concurrency) }, worker));
  rmSync(binary);
  const after = await planUsed().catch(() => NaN);
  const commit = spawnSync("git", ["describe", "--always", "--dirty"], { cwd: repo, encoding: "utf8" }).stdout.trim();
  const report = [`## ${name}`, "", `${values.model} at ${values.effort} effort${priceAs === values.model ? "" : `, priced as ${priceAs}`}, ${rows.length} runs, Mindctl ${commit}. Weekly plan use went from ${before}% to ${after}%.`, ...(stopped ? ["", stopped] : []), "", summarize(rows, chosen)].join("\n");
  writeFileSync(join(out, "summary.md"), report);
  console.log(`\n${report}`);
};
