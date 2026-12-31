import { expect, test, type Page } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  writeFileSync
} from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import { MACHINE, ROUTER_HOME } from "../playwright.config";

const TOKEN = "e2e-management-token";

// Each test has its own project and threads.
test.describe.configure({ mode: "parallel" });

/** Signs in and adds a new repository as the project; returns its folder. */
/** Adds a project: a repository, or a folder of the repositories named. */
async function start(page: Page, repos = [""]) {
  const folder = mkdtempSync(join(tmpdir(), "mindctl-e2e-"));
  for (const name of repos) {
    const git = (...args: string[]) =>
      execFileSync("git", ["-C", join(folder, name), ...args], {
        // The fixture must not depend on the developer's settings.
        env: { ...process.env, GIT_CONFIG_GLOBAL: "/dev/null" }
      });
    mkdirSync(join(folder, name), { recursive: true });
    git("init", "-q", "-b", "main");
    git("config", "user.name", "E2E");
    git("config", "user.email", "e2e@example.com");
    writeFileSync(join(folder, name, "readme.md"), "hello\n");
    git("add", ".");
    git("commit", "-qm", "first");
  }

  await signIn(page);
  // Tests share the router, so the first one starts without any project.
  await page.getByRole("button", { name: "Projects", exact: true }).click();
  const dialog = page.getByRole("dialog");
  const path = dialog.getByLabel("Folder path");
  const add = dialog.getByRole("button", { name: "Add a project" });
  await expect(path.or(add)).toBeVisible();
  if (await add.isVisible()) await add.click();
  await path.fill(folder);
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(path).toBeHidden();
  await pickProject(page, folder);
  return folder;
}

async function signIn(page: Page) {
  await page.goto("/dashboard/#threads");
  await page.getByLabel("Management token").fill(TOKEN);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
}

async function pickProject(page: Page, folder: string) {
  await page.getByRole("button", { name: /^Project\b(?!s)/ }).click();
  await page.getByText(basename(folder), { exact: true }).last().click();
}

/** The message box of the new thread page or of the open thread. */
const box = (page: Page) =>
  page.getByPlaceholder(
    /^(Describe a task|Ask for anything|Queue another message)/
  );

/** Types key by key, which is what opens the completions. */
async function type(page: Page, text: string) {
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await box(page).pressSequentially(text);
}

async function send(page: Page, text: string) {
  // A closing menu returns focus to its button, so wait before typing.
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await box(page).fill(text);
  await box(page).press("Enter");
}

const transcript = (page: Page) =>
  page
    .getByRole("log")
    .filter({ hasNot: page.getByLabel("Command") })
    .first();
const waitingForYou = (page: Page) =>
  page.getByRole("group", { name: "Waiting for you" });

/** Picks from the open thread's menu, which the header has after the list's. */
async function threadMenu(page: Page, item: string) {
  await page
    .getByRole("button", { name: /^Options for / })
    .last()
    .click();
  await page.getByRole("button", { name: item, exact: true }).click();
}

/** Reports what the page's Content Security Policy refused. */
function watchPolicy(page: Page) {
  const violations: string[] = [];
  page.on("console", message => {
    if (/Content Security Policy/i.test(message.text()))
      violations.push(message.text());
  });
  return violations;
}

test("a thread: approval, changes, commit and rewind", async ({ page }) => {
  const violations = watchPolicy(page);
  const folder = await start(page);
  await page
    .locator("input[type=file]")
    .first()
    .setInputFiles({
      name: "note.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("from the note")
    });
  await expect(page.getByText("note.txt").first()).toBeVisible();
  await send(page, "please build it");

  // The agent waits for an answer, and the list says so.
  const request = waitingForYou(page);
  await expect(request).toContainText("Allow Bash?");
  await expect(request.getByText("make build")).toBeVisible();
  await expect(page).toHaveTitle(/^\(\d+\)/);
  const list = page.getByRole("navigation", { name: "Threads" });
  await expect(list.getByText("Needs you")).toBeVisible();
  await page.screenshot({ path: test.info().outputPath("approval.png") });
  await request.getByRole("button", { name: /^Approve/ }).click();
  await expect(request).toBeHidden();

  // Markdown renders, and HTML in it does not.
  const log = transcript(page);
  await expect(log.getByText("done", { exact: true })).toBeVisible();
  await expect(log.locator("img[src=x]")).toHaveCount(0);

  await log.getByRole("button", { name: /1 file changed/ }).click();
  const changes = page.getByRole("region", { name: "Changes", exact: true });
  await expect(changes.getByText("two")).toBeVisible();
  await page.screenshot({ path: test.info().outputPath("changes.png") });
  await changes.getByLabel("Commit message").fill("add build output");
  await changes.getByRole("button", { name: "Commit", exact: true }).click();
  await expect(
    changes.getByRole("button", { name: "Committed" })
  ).toBeVisible();
  expect(
    execFileSync("git", ["-C", folder, "log", "-1", "--format=%s"]).toString()
  ).toBe("add build output\n");
  await changes.getByRole("button", { name: "Close changes" }).click();

  // The transcript survives a reload.
  await page.reload();
  await expect(log.getByText("please build it")).toBeVisible();

  await log.getByRole("button", { name: "Rewind to here" }).click();
  await page.getByRole("button", { name: "Rewind chat and files" }).click();
  await expect(box(page)).toHaveValue("please build it");
  expect(() => readFileSync(join(folder, "built.txt"))).toThrow();
  // The attached file came back too, with its content.
  await expect(page.getByText("note.txt").first()).toBeVisible();
  await send(page, "say it again");
  await expect(log.getByText("from the note")).toBeVisible();
  expect(violations).toEqual([]);
});

test("the changes of a turn too old to load ahead", async ({ page }) => {
  test.slow(); // The agent runs 21 turns.
  // Turns end faster than their changes load, and none may be lost.
  let delay = 700;
  await page.route(/\/diff\?turn=/, async route => {
    await new Promise(resolve => setTimeout(resolve, delay));
    await route.continue();
  });
  await start(page);
  await send(page, "write 1");
  const log = transcript(page);
  await expect(
    log.getByText("You said: write 1", { exact: true })
  ).toBeVisible();
  // The page loads the latest 20 turns' changes ahead, so it takes 21.
  const thread = new URL(page.url()).hash.replace("#", "");
  for (let turn = 2; turn <= 21; turn++) {
    const sent = await page.request.post(
      `/v8/management/control/${thread}/messages`,
      {
        headers: { Authorization: `Bearer ${TOKEN}` },
        data: { text: `write ${turn}`, files: [], steer: false }
      }
    );
    expect(sent.ok()).toBe(true);
  }
  await expect(
    log.getByText("You said: write 21", { exact: true })
  ).toBeVisible({ timeout: 60_000 });
  await expect(log.getByRole("button", { name: /1 file changed/ })).toHaveCount(
    21,
    { timeout: 40_000 }
  );
  delay = 0;

  // After a reload, the first turn is too old to have its changes loaded.
  let refuse = true;
  const asked: string[] = [];
  await page.route(/\/diff\?turn=1$/, async route => {
    asked.push(route.request().url());
    await (refuse ? route.fulfill({ status: 500 }) : route.continue());
  });
  await page.reload();
  await expect(log.getByRole("button", { name: /1 file changed/ })).toHaveCount(
    20,
    { timeout: 30_000 }
  );
  const first = log.getByRole("button", { name: "Files changed", exact: true });
  await expect(first).toHaveCount(1);
  expect(asked).toEqual([]);

  // Opening it asks for the changes, and a failure can be tried again.
  await first.click();
  const changes = page.getByRole("region", { name: "Changes", exact: true });
  const again = changes.getByRole("button", { name: "Load the changes again" });
  await expect(again).toBeVisible();
  refuse = false;
  await again.click();
  await expect(changes.getByText("written.txt")).toBeVisible();
  await expect(changes.getByText("write 1", { exact: true })).toBeVisible();
  await expect(first).toHaveCount(0);
  await expect(log.getByRole("button", { name: /1 file changed/ })).toHaveCount(
    21
  );
});

test("the prompt cache, a handoff, and answering again", async ({ page }) => {
  const violations = watchPolicy(page);
  await start(page);
  await send(page, "hello");
  const log = transcript(page);
  await expect(log.getByText("You said: hello")).toBeVisible();
  await expect(log.getByText("Claude", { exact: true })).toBeVisible();

  // The agent wrote to a cache that lasts an hour, at $10 per million tokens.
  const cache = page.getByRole("button", { name: /^Cache warm, \d+m left$/ });
  await expect(cache).toHaveAccessibleName(/(59|60)m/);
  const pick = async (item: string) => {
    await cache.click();
    await page.getByRole("button", { name: item, exact: true }).click();
  };
  await cache.click();
  await expect(page.getByText("Next message once cold")).toBeVisible();
  await expect(page.getByText("$0.43", { exact: true })).toHaveCount(2);
  await page.screenshot({ path: test.info().outputPath("cache.png") });
  await page.getByRole("button", { name: "Keep warm", exact: true }).click();
  await expect(log.getByText(/^You said: This message only/)).toBeVisible();

  // An edited message is answered again, without what followed it.
  await log.getByRole("button", { name: "Edit", exact: true }).first().click();
  const editor = page.getByRole("textbox", { name: "Edit message" });
  await editor.fill("goodbye");
  await editor.press("Enter");
  await expect(log.getByText("You said: goodbye")).toBeVisible();
  await expect(log.getByText(/^You said:/)).toHaveCount(1);
  await log.getByRole("button", { name: "Retry" }).first().click();
  await expect(log.getByText("You said: goodbye")).toBeVisible();
  await expect(log.getByText(/^You said:/)).toHaveCount(1);

  // The summary starts a thread that has nothing else of this one.
  await pick("Handoff");
  await log.getByRole("button", { name: "Continue in a new thread" }).click();
  await expect(
    page.getByRole("heading", { name: "hello (fork)", level: 1 })
  ).toBeVisible();
  await expect(log.getByText(/^You said: You said: Write a/)).toBeVisible();
  await expect(log.getByText("You said: goodbye")).toHaveCount(0);

  // Compacting leaves nothing in the cache.
  await pick("Compact");
  await expect(log.getByText("The conversation was compacted.")).toBeVisible();
  await expect(cache).toHaveCount(0);
  await page.screenshot({ path: test.info().outputPath("compacted.png") });
  expect(violations).toEqual([]);
});

test("questions, plans, denial, queue and stop", async ({ page }) => {
  await start(page);
  await send(page, "ask a question");
  const request = waitingForYou(page);
  await expect(request.getByLabel("Another answer")).toBeVisible();
  await request.getByRole("button", { name: "Postgres" }).click();
  await request.getByRole("button", { name: "Answer", exact: true }).click();
  const log = transcript(page);
  await expect(log.getByText("You chose Postgres.")).toBeVisible();
  await send(page, "another question");
  await request.getByRole("button", { name: "Skip", exact: true }).click();
  await expect(log.getByText(/The user skipped this question/)).toBeVisible();

  // A message while a plan waits asks for changes to it.
  await send(page, "make a plan");
  await expect(request.getByText("Do it").first()).toBeVisible();
  await send(page, "smaller");
  await expect(log.getByText("Denied: smaller")).toBeVisible();

  await send(page, "please build it");
  await request.getByRole("button", { name: "Reject with a reason" }).click();
  await page.getByLabel("Tell the agent what to do instead").fill("not now");
  await request.getByRole("button", { name: "Send", exact: true }).click();
  await expect(log.getByText("Denied: not now")).toBeVisible();

  await send(page, "wait here");
  await expect(log.getByText("Working on it.")).toBeVisible();
  await send(page, "then this");
  await expect(
    page.getByRole("group", { name: "Queued messages" })
  ).toContainText("then this");
  await page.getByRole("button", { name: "Edit: then this" }).click();
  const queued = page.getByRole("textbox", { name: "Queued message" });
  await queued.fill("then that");
  await queued.press("Enter");
  await expect(
    page.getByRole("button", { name: "Edit: then that" })
  ).toBeVisible();
  await page.getByRole("button", { name: "Stop", exact: true }).click();
  // Stopping holds the queue until the person says so.
  await page.getByRole("button", { name: "Resume queue" }).click();
  await expect(log.getByText("You said: then that")).toBeVisible();
});

test("settings, search, rename and delete", async ({ page }) => {
  await start(page);
  await page.getByRole("button", { name: /^Model: / }).click();
  await page.getByText("Fast model", { exact: true }).first().click();
  await page.getByRole("button", { name: /^Permissions: / }).click();
  await page.getByText("Auto-accept edits").click();
  await send(page, "find the walrus");
  const log = transcript(page);
  await expect(log.getByText("You said: find the walrus")).toBeVisible();
  await expect(
    page.getByRole("button", { name: /^Model: .*Fast model/ })
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Permissions: Auto-accept edits" })
  ).toBeVisible();

  await threadMenu(page, "Rename");
  const title = `Arctic ${Date.now()}`;
  await page.getByLabel("Title").fill(title);
  await page.getByLabel("Title").press("Enter");
  await expect(page.getByLabel("Title")).toBeHidden();
  const list = page.getByRole("navigation", { name: "Threads" });
  const row = list.getByRole("button", { name: new RegExp(`^${title},`) });
  await expect(row).toBeVisible();

  // Forking copies the thread and opens the copy.
  await log.getByRole("button", { name: "Fork from here" }).click();
  await expect(
    page.getByRole("heading", { name: `${title} (fork)`, level: 1 })
  ).toBeVisible();
  await expect(log.getByText("You said: find the walrus")).toBeVisible();

  await page.getByRole("button", { name: "Search messages" }).click();
  await page.getByRole("textbox", { name: "Search messages" }).fill("walrus");
  await page.getByRole("dialog").getByText(title, { exact: true }).click();
  await expect(
    page.getByRole("heading", { name: title, exact: true, level: 1 })
  ).toBeVisible();

  await page
    .getByRole("button", { name: `Options for ${title}`, exact: true })
    .last()
    .click();
  await page.getByText("Delete", { exact: true }).last().click();
  await page
    .getByRole("alertdialog")
    .or(page.getByRole("dialog"))
    .getByRole("button", { name: "Delete", exact: true })
    .first()
    .click();
  await expect(page).toHaveURL(/#threads$/);
  await expect(row).toHaveCount(0);
});

test("completions, a base branch, and what survives a reload", async ({
  page
}) => {
  test.slow(); // It goes through two threads and a reload.
  const folder = await start(page);
  const git = (...args: string[]) =>
    execFileSync("git", ["-C", folder, "-c", "user.name=E2E", ...args], {
      encoding: "utf8"
    }).trim();
  const release = git("commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "next");
  git("branch", "release", release);
  const options = page.getByRole("option");

  // Before there is a thread, files come from the project.
  await type(page, "look at @READ");
  await expect(options).toHaveText(["@readme.md"]);
  await box(page).press("Enter");
  await expect(box(page)).toHaveValue("look at @readme.md ");
  await page.getByRole("button", { name: /^Work in\b/ }).click();
  await page.getByText("New worktree", { exact: true }).last().click();
  await page.getByRole("button", { name: /^From\b/ }).click();
  await page.getByText("release", { exact: true }).last().click();
  await page.getByRole("button", { name: /^Permissions: / }).click();
  await page.getByText("Auto-accept edits").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await box(page).press("Enter");
  await expect(
    transcript(page).getByText("You said: look at @readme.md")
  ).toBeVisible();
  expect(
    git("for-each-ref", "--format=%(objectname)", "refs/heads/mindctl")
  ).toBe(release);

  await type(page, "/comp");
  await expect(options).toContainText(["/compact"]);
  await page.screenshot({ path: test.info().outputPath("completions.png") });
  await box(page).press("Tab");
  await expect(box(page)).toHaveValue("/compact ");
  await box(page).fill("not sent yet");
  await page.reload();
  await expect(box(page)).toHaveValue("not sent yet");

  await page.getByRole("button", { name: "New thread" }).click();
  await expect(
    page.getByRole("button", { name: "Permissions: Auto-accept edits" })
  ).toBeVisible();
  await pickProject(page, folder);
  await type(page, "/comp");
  await expect(options).toContainText(["/compact"]);
});

test("the terminal, and issue links", async ({ page }) => {
  const violations = watchPolicy(page);
  await start(page);
  await send(page, "fix https://github.com/acme/app/issues/12");
  const issue = page.getByRole("link", { name: "acme/app#12" });
  await expect(issue).toHaveAttribute(
    "href",
    "https://github.com/acme/app/issues/12"
  );
  await threadMenu(page, "Link an issue");
  await page
    .getByLabel("Issue URL")
    .fill("https://linear.app/acme/issue/ENG-7/slow");
  await page.getByRole("button", { name: "Link", exact: true }).click();
  await expect(page.getByRole("link", { name: "ENG-7" })).toBeVisible();
  await page.getByRole("button", { name: "Unlink acme/app#12" }).click();
  await expect(issue).toHaveCount(0);

  await page.getByRole("button", { name: "Terminal", exact: true }).click();
  const terminal = page.getByRole("region", { name: "Terminal" });
  const output = terminal.getByRole("log");
  const line = terminal.getByRole("textbox");
  await line.fill("export WHO=walrus; mkdir deep; cd deep");
  await line.press("Enter");
  await expect(line).toHaveAccessibleName("Command");
  await line.fill(
    'echo "$WHO in $(basename "$PWD")"; read -p "Name: " n; echo "Hi $n"'
  );
  await line.press("Enter");
  await expect(output.getByText("walrus in deep")).toBeVisible();
  await expect(output.getByText(/Name: $/)).toBeVisible();
  await line.fill("Ada");
  await line.press("Enter");
  await expect(output.getByText("Hi Ada")).toBeVisible();
  await line.fill("sleep 60");
  await line.press("Enter");
  await page.screenshot({ path: test.info().outputPath("terminal.png") });
  // The terminal takes its room without moving the rest out of view.
  await expect(page.getByRole("button", { name: "New thread" })).toBeInViewport(
    { ratio: 1 }
  );
  await terminal.getByRole("button", { name: "Stop command" }).click();
  await expect(
    terminal.getByRole("button", { name: "Stop command" })
  ).toHaveCount(0);
  expect(violations).toEqual([]);
});

test("the agent's own terminal", async ({ page }) => {
  const violations = watchPolicy(page);
  await start(page);
  await send(page, "hello");
  await expect(transcript(page).getByText("You said: hello")).toBeVisible();

  await page.getByRole("button", { name: "Agent terminal" }).click();
  const terminal = page.getByRole("region", { name: "Agent terminal" });
  // The size is that of the pane, and not the one it started with.
  const heading = terminal.getByText(/Fake interface \d+x\d+/);
  await expect(heading).toBeVisible();
  await expect(heading).not.toContainText("120x40");
  await expect(terminal.getByText("Fake interface", { exact: true })).toHaveCSS(
    "color",
    "rgb(250, 140, 90)"
  );
  await terminal.getByRole("textbox").pressSequentially("typed fast");
  await page.keyboard.press("Enter");
  await expect(terminal.getByText("You typed: typed fast")).toBeVisible();
  await send(page, "from the composer");
  await expect(terminal.getByText("You typed: from the composer")).toBeVisible({
    timeout: 10_000
  }); // The agent gets time to start first.
  await page.screenshot({ path: test.info().outputPath("agent.png") });

  // Another viewer gets what was drawn before it came.
  await page.getByRole("button", { name: "Chat", exact: true }).click();
  await expect(
    transcript(page).getByText("Continued in the agent's terminal.")
  ).toBeVisible();
  await page.getByRole("button", { name: "Agent terminal" }).click();
  await expect(heading).toBeVisible();

  await terminal.getByRole("button", { name: "Close terminal" }).click();
  await expect(
    terminal.getByText("The agent's terminal is closed.")
  ).toBeVisible();
  await page.getByRole("button", { name: "Chat", exact: true }).click();
  await send(page, "and back");
  await expect(transcript(page).getByText("You said: and back")).toBeVisible();
  expect(violations).toEqual([]);
});

test("a scheduled task", async ({ page }) => {
  const folder = await start(page);
  await page.getByRole("button", { name: "Scheduled tasks" }).click();
  await page.getByRole("button", { name: "New task" }).click();
  const dialog = page.getByRole("dialog");
  // A template fills the form, and what it filled can be changed.
  await dialog.getByRole("button", { name: "Triage new issues" }).click();
  await expect(dialog.getByLabel("Name")).toHaveValue("Triage new issues");
  await expect(dialog.getByLabel(/Prompt/)).toHaveValue(/gh issue list/);
  const name = `Triage ${basename(folder)}`;
  await dialog.getByLabel("Name").fill(name);
  await dialog.getByLabel(/Prompt/).fill("look at new issues");
  await page.screenshot({ path: test.info().outputPath("schedule.png") });
  await dialog.getByRole("button", { name: "Add task" }).click();
  const task = page.getByRole("group", { name });
  await expect(task).toBeVisible();
  await task.getByRole("button", { name: `Run ${name} now` }).click();
  await page
    .getByRole("navigation", { name: "Threads" })
    .getByRole("button", { name: new RegExp(`^${name},`) })
    .click();
  await expect(
    transcript(page).getByText("You said: look at new issues")
  ).toBeVisible();
});

test("a thread across the repositories of a folder", async ({ page }) => {
  const folder = await start(page, ["api", "web", "infra"]);
  const repos = page.getByRole("group", { name: "Repos" });
  await repos.getByRole("button", { name: "infra" }).click();
  await page.getByRole("button", { name: /^Work in\b/ }).click();
  await page.getByText("New worktree", { exact: true }).last().click();
  await send(page, "write here");
  await expect(
    transcript(page).getByText("You said: write here", { exact: true })
  ).toBeVisible();
  const thread = new URL(page.url()).hash.replace("#", "");
  const state = await page.request.get(`/v8/management/control/${thread}/git`, {
    headers: { Authorization: `Bearer ${TOKEN}` }
  });
  expect((await state.json()).repository).toBe(true);
  // Each picked repository has a worktree on the thread's branch.
  const worktrees = (name: string) =>
    execFileSync("git", ["-C", join(folder, name), "worktree", "list"])
      .toString()
      .trim()
      .split("\n");
  expect(worktrees("api")).toHaveLength(2);
  expect(worktrees("web")).toHaveLength(2);
  expect(worktrees("infra")).toHaveLength(1);
  const task = worktrees("api")[1]!.split(/\s+/)[0]!;
  expect(existsSync(join(task, "..", "web", "readme.md"))).toBe(true);
});

test("another machine joins, and its threads run from here", async ({
  page
}) => {
  await signIn(page);
  await page.getByRole("button", { name: "Devices" }).click();
  const devices = page.getByRole("dialog");
  await devices.getByRole("button", { name: "Pair a device" }).click();
  const command = await devices.getByText(/^mindctl relay join /).textContent();
  const [, , ...join_] = command!.split(" ");
  // The second router of playwright.config.ts plays the other machine.
  execFileSync(MACHINE.binary, ["relay", ...join_, "--name", "laptop"], {
    env: { ...process.env, ...MACHINE.env }
  });
  const laptop = devices.getByRole("group", { name: "laptop" });
  await expect(laptop).toContainText("Online", { timeout: 15_000 });
  await page.screenshot({ path: test.info().outputPath("devices.png") });
  await page.keyboard.press("Escape");

  const folder = mkdtempSync(join(tmpdir(), "mindctl-e2e-"));
  await page.getByRole("button", { name: "Projects", exact: true }).click();
  const dialog = page.getByRole("dialog");
  const add = dialog.getByRole("button", { name: "Add a project" });
  const path = dialog.getByLabel("Folder path");
  await expect(path.or(add)).toBeVisible();
  if (await add.isVisible()) await add.click();
  await dialog.getByRole("button", { name: /^Machine: / }).click();
  await page.getByText("laptop", { exact: true }).last().click();
  await path.fill(folder);
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(path).toBeHidden();
  await pickProject(page, folder);
  await send(page, "hello over there");
  await expect(
    transcript(page).getByText("You said: hello over there")
  ).toBeVisible();
  await expect(page).toHaveURL(/#threads\/[^/]+\/[^/]+$/);
  // The URL leads back to it.
  await page.reload();
  await expect(
    transcript(page).getByText("You said: hello over there")
  ).toBeVisible();

  await page.getByRole("button", { name: "Projects", exact: true }).click();
  await page.getByRole("button", { name: "Options for laptop" }).click();
  await page.getByRole("button", { name: "Remove", exact: true }).click();
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await page.getByRole("button", { name: "Options for laptop" }).click();
  await page.getByRole("button", { name: "Remove", exact: true }).click();
  await page.getByRole("button", { name: "Remove", exact: true }).click();
  const projects = page.getByRole("dialog");
  await expect(
    projects.getByRole("heading", { name: "Projects" }).last()
  ).toBeVisible();
  await expect(
    projects.getByRole("button", { name: "Options for laptop" })
  ).toBeHidden();
  await projects.getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Devices" }).click();
  await expect(laptop).toHaveCount(0);
});

test("review notes, pull request feedback, another agent, and a server", async ({
  page
}) => {
  test.slow(); // It goes through several turns and two threads.
  const violations = watchPolicy(page);
  const folder = await start(page);
  // A remote makes the thread look for its pull request, which gh "has".
  const remote = mkdtempSync(join(tmpdir(), "mindctl-e2e-remote-"));
  execFileSync("git", ["init", "-q", "--bare", remote]);
  execFileSync("git", ["-C", folder, "remote", "add", "origin", remote]);
  await send(page, "write a file");
  const log = transcript(page);
  await expect(log.getByText("You said: write a file")).toBeVisible();
  const threads = page.getByRole("navigation", { name: "Threads" });
  const menu = async (item: string) => {
    await expect(page.getByRole("dialog")).toHaveCount(0);
    // The end of a turn redraws the menu, so open it after that.
    await expect(threads.getByText("Working", { exact: true })).toHaveCount(0);
    await threadMenu(page, item);
  };

  // Notes on changed lines reach the agent as one message.
  await page.getByRole("button", { name: "Add review notes" }).click();
  const review = page.getByRole("dialog");
  await review
    .getByRole("button", { name: "Add a note on written.txt line 1" })
    .click();
  await review.getByLabel("Note on written.txt:1").fill("Name it better");
  await review.getByRole("button", { name: "Add", exact: true }).click();
  await expect(review.getByRole("note")).toHaveText("Name it better");
  await page.screenshot({ path: test.info().outputPath("review.png") });
  await review.getByRole("button", { name: "Send 1 note" }).click();
  await expect(
    log.getByText(
      /You said: Here are my notes[\s\S]*written\.txt:1[\s\S]*Name it better/
    )
  ).toBeVisible();

  // The pull request's state shows, and its failing checks go to the agent.
  const pull = page.getByRole("link", { name: /^Pull request:/ });
  await expect(pull).toHaveText("Pull request: 1 failing · changes requested");
  await expect(pull).toHaveAttribute(
    "href",
    "https://github.com/acme/app/pull/7"
  );
  await menu("Fix failing checks");
  await expect(
    log.getByText(
      /You said: These checks fail[\s\S]*lint[\s\S]*unused variable x/
    )
  ).toBeVisible();
  await menu("Address review feedback");
  await expect(
    log.getByText(
      /You said: Address this review feedback[\s\S]*Rename it[\s\S]*readme\.md:1/
    )
  ).toBeVisible();
  await page.screenshot({ path: test.info().outputPath("pull-request.png") });

  // The same task goes to another agent, in a thread of its own.
  await menu("Try with another agent");
  await page
    .getByRole("dialog")
    .getByRole("button", { name: "Codex", exact: true })
    .click();
  const list = page.getByRole("navigation", { name: "Threads" });
  await expect(list.getByText("write a file")).toHaveCount(2);

  // A server that refuses the router's key says so.
  await page.getByRole("button", { name: "Projects", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("button", { name: "Add a server over SSH" }).click();
  await dialog.getByLabel("SSH destination").fill("nobody@server.invalid");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(
    dialog.getByText(/Permission denied \(publickey\)/)
  ).toBeVisible();
  await page.screenshot({ path: test.info().outputPath("server.png") });
  expect(violations).toEqual([]);
});

test("a task that checks usage", async ({ page }) => {
  const folder = await start(page);
  const open = async () =>
    page.getByRole("button", { name: "Usage tasks" }).click();
  await open();
  await page.getByRole("button", { name: "New usage task" }).click();
  const dialog = page.getByRole("dialog");
  const name = `Spare ${basename(folder)}`;
  await dialog.getByLabel("Task name").fill(name);
  await dialog.getByRole("button", { name: "Under monthly API spend" }).click();
  await dialog.getByRole("button", { name: "openai/config:openai" }).click();
  await dialog.getByRole("button", { name: "Add an automation" }).click();
  for (const [index, title] of ["cleanup", "review"].entries()) {
    const entry = dialog.getByRole("listitem").nth(index);
    await entry.getByLabel("Automation name").fill(title);
    await entry.getByLabel("Prompt").fill(`do the ${title}`);
    await entry.getByLabel("Model", { exact: true }).fill("gpt-e2e");
    await entry.getByRole("button", { name: /^Project:/ }).click();
    await page.getByText(basename(folder), { exact: true }).last().click();
    // The menu is a dialog too, and returns the focus as it closes.
    await expect(page.getByRole("dialog")).toHaveCount(1);
  }
  // The keyboard changes the priority.
  await dialog.getByRole("button", { name: "Move review up" }).press("Enter");
  await expect(dialog.getByRole("listitem").first()).toHaveAccessibleName(
    "review"
  );
  await expect(dialog.getByRole("status")).toContainText(
    "less than $100 this month (UTC). At most 2 threads per check."
  );
  // A check shows what would start, and starts nothing.
  await dialog.getByRole("button", { name: "Check now" }).click();
  await expect(dialog.getByRole("region")).toContainText("$0 was spent");
  await expect(dialog.getByRole("region")).toContainText(
    /review \(.*\), cleanup \(.*\)\./
  );
  // Every field has room of its own.
  const first = dialog.getByRole("listitem").first();
  const [title, prompt] = await Promise.all(
    ["Automation name", "Prompt"].map(label =>
      first.getByLabel(label).boundingBox()
    )
  );
  expect(prompt!.y).toBeGreaterThan(title!.y + title!.height);
  await page.screenshot({ path: test.info().outputPath("usage-task.png") });
  // The router refuses what it cannot bind to the account, and says why.
  const model = dialog.getByLabel("Model", { exact: true }).first();
  await model.fill("mindctl-auto");
  await dialog.getByRole("button", { name: "Add usage task" }).click();
  await expect(dialog.getByRole("alert")).toContainText("name a model");
  await model.fill("gpt-e2e");
  await dialog.getByRole("button", { name: "Add usage task" }).click();

  const task = page.getByRole("group", { name });
  await expect(task).toContainText("Next check");
  await page.reload();
  await expect(page.getByRole("button", { name: "Usage tasks" })).toBeVisible();
  // The list of time-only tasks would lose the conditions, so it has none.
  await page.getByRole("button", { name: "Scheduled tasks" }).click();
  await expect(page.getByText(name)).toHaveCount(0);
  await open();
  await task.getByRole("button", { name: "Edit" }).click();
  await expect(dialog.getByRole("listitem").first()).toHaveAccessibleName(
    "review"
  );
  await dialog.getByLabel(/less than this was spent/).fill("50");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(task).toContainText("less than $50");
  await task.getByRole("button", { name: "Pause" }).click();
  await expect(task).toContainText("Paused");
  await page.screenshot({ path: test.info().outputPath("usage-tasks.png") });
  await task.getByRole("button", { name: "Run review now" }).click();
  await expect(dialog).toContainText("ignores the task's conditions");
  await dialog.getByRole("button", { name: "Run anyway" }).click();
  await expect(
    transcript(page).getByText("You said: do the review")
  ).toBeVisible();
});

test("a usage task runs with the browser closed and mindctl restarted", async ({
  browser
}) => {
  // It waits for a time of day to come.
  test.setTimeout(180_000);
  const state = mkdtempSync(join(tmpdir(), "mindctl-e2e-"));
  const baseURL = "http://127.0.0.1:18792";
  const config = join(state, "router.yaml");
  writeFileSync(
    config,
    readFileSync("e2e/router.yaml", "utf8")
      .replace("127.0.0.1:18787", "127.0.0.1:18792")
      .replace(/path: .*mindctl\.db/, `path: ${join(state, "mindctl.db")}`)
  );
  const serve = async () => {
    const router = spawn(MACHINE.binary, ["serve", "--config", config], {
      env: {
        ...process.env,
        ...MACHINE.env,
        HOME: join(state, "home"),
        XDG_STATE_HOME: join(state, "state"),
        XDG_CONFIG_HOME: join(state, "config")
      },
      stdio: "ignore"
    });
    await expect
      .poll(
        () =>
          fetch(`${baseURL}/dashboard/`).then(
            r => r.ok,
            () => false
          ),
        {
          timeout: 30_000
        }
      )
      .toBe(true);
    return router;
  };
  const stop = async (router: Awaited<ReturnType<typeof serve>>) => {
    if (router.exitCode !== null) return;
    router.kill("SIGTERM");
    await once(router, "exit");
  };
  const open = () => browser.newPage({ baseURL, timezoneId: "UTC" });

  let router = await serve();
  try {
    let page = await open();
    const folder = await start(page);
    await page.getByRole("button", { name: "Usage tasks" }).click();
    await page.getByRole("button", { name: "New usage task" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("Task name").fill("Nightly");
    await dialog
      .getByRole("button", { name: "Under monthly API spend" })
      .click();
    await dialog.getByRole("button", { name: "openai/config:openai" }).click();
    await dialog.getByRole("button", { name: "Add an automation" }).click();
    for (const [index, title] of ["review", "cleanup"].entries()) {
      const entry = dialog.getByRole("listitem").nth(index);
      await entry.getByLabel("Automation name").fill(title);
      await entry.getByLabel("Prompt").fill(`write the ${title}`);
      await entry.getByLabel("Model", { exact: true }).fill("gpt-e2e");
      await entry.getByRole("button", { name: /^Project:/ }).click();
      await page.getByText(basename(folder), { exact: true }).last().click();
      await expect(page.getByRole("dialog")).toHaveCount(1);
    }
    // At least 30 seconds away, and at most 90.
    const due = new Date(Date.now() + 90_000).toISOString().slice(11, 16);
    await dialog.getByLabel("Time", { exact: true }).fill(due);
    await dialog.getByRole("button", { name: "Add usage task" }).click();
    await expect(page.getByRole("group", { name: "Nightly" })).toContainText(
      `at ${due}`
    );
    await page.close();
    await stop(router);
    router = await serve();

    // The agents write their message, the least important one last.
    const written = join(folder, "written.txt");
    expect(existsSync(written)).toBe(false);
    await expect
      .poll(() => existsSync(written) && readFileSync(written, "utf8"), {
        timeout: 120_000
      })
      .toBe("write the cleanup\n");

    for (const restarted of [false, true]) {
      if (restarted) {
        await stop(router);
        router = await serve();
      }
      page = await open();
      await signIn(page);
      await page.getByRole("button", { name: "Usage tasks" }).click();
      const task = page.getByRole("group", { name: "Nightly" });
      await expect(task).toContainText("latest list: finished");
      await expect(task).toContainText("$0 was spent this month");
      await expect(task.getByRole("button", { name: /: done$/ })).toHaveText([
        "review: done",
        "cleanup: done"
      ]);
      await page.keyboard.press("Escape");
      const list = page.getByRole("navigation", { name: "Threads" });
      for (const title of ["review", "cleanup"])
        await expect(list.getByText(title, { exact: true })).toHaveCount(1);
      await page.screenshot({
        path: test.info().outputPath(`after-${restarted}.png`)
      });
      await page.close();
    }
  } finally {
    await stop(router);
  }
});

test("a chat in a terminal shows as a thread and continues in a copy", async ({
  page,
  request
}) => {
  const folder = await start(page);
  // Claude Code's own record of the session, which says where it runs.
  const session = randomUUID();
  const records = join(ROUTER_HOME, ".claude/projects/e2e");
  mkdirSync(records, { recursive: true });
  writeFileSync(
    join(records, `${session}.jsonl`),
    `${JSON.stringify({ cwd: folder })}\n`
  );
  const provider = createServer((_, response) => {
    response.setHeader("Content-Type", "application/json");
    response.end(
      JSON.stringify({
        id: "resp_1",
        status: "completed",
        output: [
          {
            type: "message",
            role: "assistant",
            content: [{ type: "output_text", text: "The parser is fixed." }]
          }
        ],
        usage: { input_tokens: 1, output_tokens: 1 }
      })
    );
  }).listen(18799, "127.0.0.1");
  await once(provider, "listening");
  const reply = await request.post("/v1/responses", {
    headers: {
      Authorization: "Bearer e2e-gateway-token",
      "X-Claude-Code-Session-Id": session
    },
    data: {
      model: "chat-e2e",
      input: `Fix the parser of ${session}`,
      tools: [{ type: "function", name: "Bash", parameters: {} }]
    }
  });
  provider.close();
  expect(reply.status(), await reply.text()).toBe(200);

  await page
    .getByRole("button", { name: new RegExp(`^Terminal · Fix.*${session}`) })
    .click();
  await expect(page.getByText("The parser is fixed.")).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Terminal", exact: true })
  ).toHaveCount(0);
  await expect(page.getByRole("button", { name: /rewind/i })).toHaveCount(0);

  await page.screenshot({ path: test.info().outputPath("terminal.png") });

  await box(page).fill("Now the lexer");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: /^Fix the parser.*\(fork\)$/, level: 1 })
  ).toBeVisible();
  await expect(page.getByText("Now the lexer", { exact: true })).toBeVisible();
  await expect(page.getByText("The parser is fixed.")).toBeVisible();
  await page.screenshot({ path: test.info().outputPath("copy.png") });
});
