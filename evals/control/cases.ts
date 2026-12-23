import { type Case, gradeTests } from "../shared/case.ts";
import { modules, nodeProject } from "../shared/fixtures.ts";

const small = modules.filter(({ name }) => name === "slugify").map((module) => ({ ...module, calls: module.calls.slice(0, 5) }));
const files = nodeProject(small);

export const cases: readonly Case[] = [
  {
    id: "small-fix",
    source: "Control: every result is under the 2,048-token threshold, so no mode should differ",
    prompt: "`npm test` fails. Fix the bug in src/ without editing the tests, and check that every test passes. End your reply with one line: ANSWER: done",
    files,
    solution: { answer: "ANSWER: done", files: nodeProject(small, { solved: true }) },
    grade: ({ dir }) => gradeTests(dir, files),
  },
];
