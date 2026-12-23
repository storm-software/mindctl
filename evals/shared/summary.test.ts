import assert from "node:assert/strict";
import { test } from "node:test";
import { finalAnswer, gradeAnswer } from "./case.ts";
import { type Row, summarize } from "./summary.ts";

const row = (mode: string, cost: number, extra: Partial<Row> = {}): Row => ({
  case: "one", mode, sample: 0, pass: true, reason: "", seconds: 1, requests: 1, input: 100, cached: 50, output: 1, cost,
  shortened: 0, claimed: 0, compressed: 0, retrievals: 0, commands: 1, skipped: {}, ...extra,
});

test("summaries compare medians and leave broken runs out", () => {
  const text = summarize(
    [row("baseline", 1), row("baseline", 2), row("baseline", 9), row("shortening", 1), row("shortening", 1, { pass: false }), row("shortening", 99, { error: "timed out" })],
    ["baseline", "shortening"],
  );
  assert.match(text, /\| baseline \| 3\/3 \| \$2\.0000 \|  \|/);
  assert.match(text, /\| shortening \| 1\/2 \| \$1\.0000 \| -50% \|/);
  assert.match(text, /1 run\(s\) broke[\s\S]*timed out/);
});

test("a feature that never ran is called out", () => {
  const rows = [row("baseline", 1), row("shortening", 1, { skipped: { tool: 2 } }), row("both", 1, { skipped: { tool: 1 } })];
  assert.match(summarize(rows, ["baseline", "shortening", "both"]), /Nothing was shortened.*tool 3/);
  assert.doesNotMatch(summarize([...rows, row("both", 1, { shortened: 1 })], ["baseline"]), /Nothing was shortened/);
  assert.match(summarize(rows, ["baseline"]), /Nothing was compressed/);
  assert.doesNotMatch(summarize([...rows, row("both", 1, { compressed: 1 })], ["baseline"]), /Nothing was compressed/);
});

test("answers are read from the last ANSWER line only", () => {
  assert.equal(finalAnswer("ANSWER: a\nthen\n**ANSWER: `b | 2`**\nbye"), "b | 2");
  assert.equal(gradeAnswer("Answer: B | 2", ["b", "2"]).pass, false);
  assert.equal(gradeAnswer("ANSWER: B|2", ["b", "2"]).pass, true);
  assert.equal(gradeAnswer("ANSWER: b | 2 | 3", ["b", "2"]).pass, false);
});
