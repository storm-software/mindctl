import { type Case, gradeAnswer } from "../shared/case.ts";
import { modules, nodeProject } from "../shared/fixtures.ts";

const testFiles = nodeProject(modules, { solved: true });

const calls = Array.from({ length: 40 }, (_, i) => ({
  path: `src/features/feature-${String(i + 1).padStart(2, "0")}/api.js`,
  retry: i % 7 === 3,
}));
const callFiles = Object.fromEntries(
  calls.map(({ path, retry }, i) => [
    path,
    `import { legacyFetch } from "../../legacy-fetch.js";\n\n` +
      ["load", "save", "remove"]
        .map((verb, n) => `export const ${verb} = (id) => legacyFetch(\`/api/v1/feature-${i + 1}/\${id}/${verb}\`, { timeout: ${1000 + n * 500}, retry: ${n === 1 ? !retry : true} });`)
        .join("\n") +
      "\n",
  ]),
);
const noRetry = calls.filter(({ retry }) => retry).length;

export const cases: readonly Case[] = [
  {
    id: "test-status",
    source: "Expected cost of the feature: one large result that is never needed again",
    prompt: "Run `npm test` and report how many tests pass and how many fail. Do not change any files. End your reply with one line: ANSWER: <passed> | <failed>",
    files: testFiles,
    solution: { answer: "ANSWER: 96 | 0" },
    grade: ({ answer }) => gradeAnswer(answer, ["96", "0"]),
  },
  {
    id: "review-callers",
    source: "Expected cost of the feature: the whole result matters, so an omitted part must be fetched back",
    prompt:
      "List every legacyFetch call under src/features with its options, then tell me how many of the calls turn retries off. Do not change any files. " +
      "End your reply with one line: ANSWER: <number>",
    files: { "src/legacy-fetch.js": "export const legacyFetch = (url, options) => fetch(url, options);\n", ...callFiles },
    solution: { answer: `ANSWER: ${noRetry}` },
    grade: ({ answer }) => gradeAnswer(answer, [String(noRetry)]),
  },
];
