import { spawnSync } from "node:child_process";
import { cpSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";

export type Files = Readonly<Record<string, string>>;
export type Verdict = { readonly pass: boolean; readonly reason: string };

export type Case = {
  readonly id: string;
  /** Why this case exists. */
  readonly source: string;
  readonly prompt: string;
  readonly files: Files;
  /** What a correct agent ends with. The grader's own test uses it. */
  readonly solution: { readonly answer: string; readonly files?: Files };
  readonly grade: (input: { readonly dir: string; readonly answer: string }) => Verdict;
};

export const writeFiles = (dir: string, files: Files) => {
  for (const [path, text] of Object.entries(files)) {
    mkdirSync(dirname(join(dir, path)), { recursive: true });
    writeFileSync(join(dir, path), text);
  }
};

/** The text after the last `ANSWER:`, which every question asks the agent to end with. */
export const finalAnswer = (text: string) =>
  text.split("ANSWER:").at(-1)!.replace(/[`*"]/g, "").trim().split("\n")[0]!.trim();

/** Passes when the answer's `|`-separated parts are exactly `expected`, ignoring case. */
export const gradeAnswer = (answer: string, expected: readonly string[]): Verdict => {
  if (!answer.includes("ANSWER:")) return { pass: false, reason: "no ANSWER line" };
  const parts = finalAnswer(answer).split("|").map((part) => part.trim().toLowerCase());
  const pass = parts.length === expected.length && expected.every((part, i) => part.toLowerCase() === parts[i]);
  return { pass, reason: pass ? "correct" : `answered ${parts.join(" | ").slice(0, 200)}` };
};

/** Passes when the original tests pass on the agent's source, whatever it did to the tests. */
export const gradeTests = (dir: string, files: Files): Verdict => {
  const copy = mkdtempSync(join(tmpdir(), "mindctl-grade-"));
  try {
    cpSync(dir, copy, { recursive: true });
    writeFiles(copy, Object.fromEntries(Object.entries(files).filter(([path]) => !path.startsWith("src/"))));
    // node --test refuses to run inside another node --test.
    const { NODE_TEST_CONTEXT: _, ...env } = process.env;
    const result = spawnSync(process.execPath, ["--test", "--test-reporter=tap"], { cwd: copy, env, encoding: "utf8", timeout: 60_000 });
    const failed = /^# fail (\d+)$/m.exec(result.stdout)?.[1];
    return { pass: result.status === 0 && failed === "0", reason: failed === "0" ? "tests pass" : `${failed ?? "all"} test(s) fail` };
  } finally {
    rmSync(copy, { recursive: true, force: true });
  }
};
