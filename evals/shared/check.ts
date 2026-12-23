import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { type Case, writeFiles } from "./case.ts";

/** Checks that each case fails as given and passes once solved. */
export const checkCases = (cases: readonly Case[]) => {
  for (const entry of cases) {
    test(entry.id, () => {
      const dir = mkdtempSync(join(tmpdir(), "mindctl-case-"));
      try {
        writeFiles(dir, entry.files);
        assert.equal(entry.grade({ dir, answer: "ANSWER: nothing | 0 | 0" }).pass, false);
        writeFiles(dir, entry.solution.files ?? {});
        assert.deepEqual({ ...entry.grade({ dir, answer: entry.solution.answer }), reason: "" }, { pass: true, reason: "" });
      } finally {
        rmSync(dir, { recursive: true, force: true });
      }
    });
  }
};
