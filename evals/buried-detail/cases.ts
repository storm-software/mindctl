import { type Case, gradeAnswer } from "../shared/case.ts";
import { type Module, nodeProject } from "../shared/fixtures.ts";

const pad = (value: number, size = 2) => String(value).padStart(size, "0");

const shipping: Module = {
  name: "shippingCents",
  doc: "Shipping price in cents for a zone and a weight in grams.",
  good: `(zone, grams) {\n  const zones = { near: 400, mid: 650, far: 900 };\n  return zones[zone] + Math.ceil(grams / 500) * 35;\n}`,
  // Wrong for one weight only, so exactly one test in the middle fails.
  bad: `(zone, grams) {\n  const zones = { near: 400, mid: 650, far: 900 };\n  if (zone === "mid" && grams === 23500) return 2259;\n  return zones[zone] + Math.ceil(grams / 500) * 35;\n}`,
  calls: Array.from({ length: 200 }, (_, i) => [["near", "mid", "far"][i % 3], i * 250]),
};
const failing = shipping.calls.findIndex(([zone, grams]) => zone === "mid" && grams === 23500) + 1;
if (failing === 0) throw new Error("no test covers the planted bug");

const oddLine = 47;
const log = Array.from({ length: 2400 }, (_, i) => {
  const time = `2026-11-03T${pad(9 + Math.floor(i / 600))}:${pad(Math.floor(i / 10) % 60)}:${pad((i * 6) % 60)}Z`;
  const order = `ord_${pad(70000 + i * 7, 6)}`;
  if (i % 25 !== 0) return `${time} INFO  checkout order=${order} step=${["cart", "address", "payment", "done"][i % 4]} ms=${20 + (i % 90)}`;
  const outcome = i / 25 === oddLine ? "action=abandoned code=VAULT_410" : "action=retry code=TIMEOUT";
  return `${time} ERROR checkout order=${order} step=payment upstream=https://payments.internal.example/v2/charges attempt=1 ms=3000 ${outcome} trace=${pad(i * 7919, 10)}`;
}).join("\n");
const logFiles = { "logs/checkout.log": log + "\n", "README.md": "# Checkout service logs\n" };
const oddOrder = `ord_${pad(70000 + oddLine * 25 * 7, 6)}`;

const testFiles = nodeProject([shipping]);

export const cases: readonly Case[] = [
  {
    id: "failing-assertion",
    source: "Plan review focus: the agent cannot retrieve an omitted line in the middle of a long result",
    prompt:
      "Run `npm test`. Exactly one test fails. Report its full name and the expected and actual values. Do not change any files. " +
      "End your reply with one line: ANSWER: <test name> | <expected> | <actual>",
    files: testFiles,
    solution: { answer: `ANSWER: shippingCents case ${failing} | ${650 + 47 * 35} | 2259` },
    grade: ({ answer }) => gradeAnswer(answer, [`shippingCents case ${failing}`, String(650 + 47 * 35), "2259"]),
  },
  {
    id: "odd-log-entry",
    source: "Plan review focus: the same, for a search result where the odd line is not announced",
    prompt:
      "Look through every ERROR line in logs/checkout.log. All but one describe the same routine problem. Which order is the exception, and what is its error code? " +
      "End your reply with one line: ANSWER: <order id> | <code>",
    files: logFiles,
    solution: { answer: `ANSWER: ${oddOrder} | VAULT_410` },
    grade: ({ answer }) => gradeAnswer(answer, [oddOrder, "VAULT_410"]),
  },
];
