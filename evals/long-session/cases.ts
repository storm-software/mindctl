import { type Case, gradeTests } from "../shared/case.ts";
import { modules, nodeProject } from "../shared/fixtures.ts";

const files = nodeProject(modules);

export const cases: readonly Case[] = [
  {
    id: "fix-one-at-a-time",
    source: "Plan goal: old results are resent on every later request, which is where shortening should pay",
    prompt:
      "`npm test` fails because several functions in src/ have bugs. Work through them one function at a time: fix one, run the whole `npm test` again to see what is left, then move to the next. " +
      "Do not batch the fixes and do not edit the tests. Finish when every test passes, then end your reply with one line: ANSWER: done",
    files,
    solution: { answer: "ANSWER: done", files: nodeProject(modules, { solved: true }) },
    grade: ({ dir }) => gradeTests(dir, files),
  },
];
