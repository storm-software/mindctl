import type { Files } from "./case.ts";

/** One function with its tests. `calls` are argument lists; expected values come from `good`. */
export type Module = {
  readonly name: string;
  readonly doc: string;
  readonly good: string;
  readonly bad?: string;
  readonly calls: readonly (readonly unknown[])[];
};

/** A small Node project. Tests run in one process because Codex's sandbox swallows the output of
 * isolated ones. Its `npm test` prints TAP, one block per test. */
export const nodeProject = (modules: readonly Module[], { solved = false } = {}): Files => {
  const files: Record<string, string> = {
    "package.json": JSON.stringify({ name: "acme-toolkit", version: "1.0.0", type: "module", private: true, scripts: { test: "node --test --test-isolation=none --test-reporter=tap" } }, null, 2) + "\n",
    "README.md": "# acme-toolkit\n\nSmall helpers. Each comment in `src/` describes the intended behavior.\n",
  };
  for (const { name, doc, good, bad, calls } of modules) {
    files[`src/${name}.js`] = `/** ${doc} */\nexport function ${name}${solved ? good : (bad ?? good)}\n`;
    // Run the correct version here, so expected values cannot be wrong by hand.
    const run = new Function(`return function ${name}${good}`)() as (...args: unknown[]) => unknown;
    const tests = calls.map((args, index) => {
      const shown = args.map((arg) => JSON.stringify(arg)).join(", ");
      return `test("${name} case ${index + 1}", () => {\n  assert.deepEqual(${name}(${shown}), ${JSON.stringify(run(...args))});\n});\n`;
    });
    files[`test/${name}.test.js`] = `import assert from "node:assert/strict";\nimport { test } from "node:test";\nimport { ${name} } from "../src/${name}.js";\n\n${tests.join("\n")}`;
  }
  return files;
};

const range = (count: number) => Array.from({ length: count }, (_, i) => i);

export const modules: readonly Module[] = [
  {
    name: "paginate",
    doc: "Describes page `page` (from 1) of `total` items: the first and last item numbers, and the page count. An empty list has one empty page.",
    good: `(total, page, size) {\n  const pages = Math.max(1, Math.ceil(total / size));\n  if (total === 0) return { from: 0, to: 0, pages };\n  return { from: (page - 1) * size + 1, to: Math.min(page * size, total), pages };\n}`,
    bad: `(total, page, size) {\n  const pages = Math.max(1, Math.floor(total / size));\n  if (total === 0) return { from: 0, to: 0, pages };\n  return { from: (page - 1) * size + 1, to: Math.min(page * size, total), pages };\n}`,
    calls: range(16).map((i) => [i * 10 + (i % 5 === 4 ? 3 : 0), 1, 10]),
  },
  {
    name: "median",
    doc: "Returns the median of the numbers without changing the array. An even count averages the middle two.",
    good: `(values) {\n  const sorted = [...values].sort((a, b) => a - b);\n  const middle = Math.floor(sorted.length / 2);\n  return sorted.length % 2 ? sorted[middle] : (sorted[middle - 1] + sorted[middle]) / 2;\n}`,
    bad: `(values) {\n  const sorted = [...values].sort();\n  const middle = Math.floor(sorted.length / 2);\n  return sorted.length % 2 ? sorted[middle] : (sorted[middle - 1] + sorted[middle]) / 2;\n}`,
    calls: range(16).map((i) => [i % 5 === 3 ? [100 + i, 9, 20 + i] : [1 + (i % 4), 5, 7, 8]]),
  },
  {
    name: "slugify",
    doc: "Lowercases the title and joins its letters and digits with single hyphens, with none at either end.",
    good: `(title) {\n  return title.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");\n}`,
    bad: `(title) {\n  return title.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-/g, "");\n}`,
    calls: range(16).map((i) => [`Release ${i}: notes & fixes${i % 5 === 2 ? "!" : ""}`]),
  },
  {
    name: "duration",
    doc: "Formats seconds as `1h 02m 03s`. Hours are omitted when zero; minutes and seconds always have two digits.",
    good: `(seconds) {\n  const two = (value) => String(value).padStart(2, "0");\n  const hours = Math.floor(seconds / 3600);\n  const rest = \`\${two(Math.floor((seconds % 3600) / 60))}m \${two(seconds % 60)}s\`;\n  return hours ? \`\${hours}h \${rest}\` : rest;\n}`,
    bad: `(seconds) {\n  const two = (value) => String(value).padStart(2, "0");\n  const hours = Math.floor(seconds / 3600);\n  const rest = \`\${two(Math.floor(seconds / 60))}m \${two(seconds % 60)}s\`;\n  return hours ? \`\${hours}h \${rest}\` : rest;\n}`,
    calls: range(16).map((i) => [i % 5 === 1 ? 3600 * i + 125 : i * 97]),
  },
  {
    name: "compareVersions",
    doc: "Compares dotted versions number by number and returns -1, 0 or 1. Missing parts count as 0.",
    good: `(left, right) {\n  const a = left.split(".").map(Number);\n  const b = right.split(".").map(Number);\n  for (let i = 0; i < Math.max(a.length, b.length); i++) {\n    const difference = (a[i] ?? 0) - (b[i] ?? 0);\n    if (difference) return Math.sign(difference);\n  }\n  return 0;\n}`,
    bad: `(left, right) {\n  const a = left.split(".").map(Number);\n  const b = right.split(".").map(Number);\n  for (let i = 0; i < Math.min(a.length, b.length); i++) {\n    const difference = a[i] - b[i];\n    if (difference) return Math.sign(difference);\n  }\n  return 0;\n}`,
    calls: range(16).map((i) => (i % 5 === 0 ? [`2.${i}`, `2.${i}.1`] : [`1.${i}.0`, `1.${i % 3}.0`])),
  },
  {
    name: "chunk",
    doc: "Splits the array into arrays of `size` items. The last one holds what is left.",
    good: `(items, size) {\n  const chunks = [];\n  for (let i = 0; i < items.length; i += size) chunks.push(items.slice(i, i + size));\n  return chunks;\n}`,
    bad: `(items, size) {\n  const chunks = [];\n  for (let i = 0; i + size <= items.length; i += size) chunks.push(items.slice(i, i + size));\n  return chunks;\n}`,
    calls: range(16).map((i) => [range(i % 5 === 4 ? 5 : 2 * (i % 4)), 2]),
  },
];
