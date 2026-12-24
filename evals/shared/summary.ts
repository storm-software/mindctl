export type Row = {
  readonly case: string;
  readonly mode: string;
  readonly sample: number;
  readonly pass: boolean;
  readonly reason: string;
  /** Set when the run itself broke. Such a run says nothing about the mode. */
  readonly error?: string;
  readonly seconds: number;
  readonly requests: number;
  readonly input: number;
  readonly cached: number;
  readonly output: number;
  /** USD at the gateway's configured API prices, from the usage the provider reported. */
  readonly cost: number;
  /** Requests in which at least one result was shortened, and what Mindctl says that saved. */
  readonly shortened: number;
  readonly claimed: number;
  readonly compressed: number;
  readonly retrievals: number;
  readonly commands: number;
  /** Why results were left alone, counted over the final request. */
  readonly skipped: Readonly<Record<string, number>>;
};

const median = (values: readonly number[]) => {
  const sorted = [...values].sort((a, b) => a - b);
  const middle = sorted.length >> 1;
  return sorted.length % 2 ? sorted[middle]! : (sorted[middle - 1]! + sorted[middle]!) / 2;
};
const sum = (values: readonly number[]) => values.reduce((a, b) => a + b, 0);

/** One table per case, comparing each mode's median run with the baseline's. */
export const summarize = (rows: readonly Row[], modes: readonly string[]) => {
  const lines: string[] = [];
  for (const id of [...new Set(rows.map((row) => row.case))]) {
    lines.push(`### ${id}`, "", "| mode | correct | cost | vs baseline | cost range | requests | input | cached | output | seconds | shortened | retrievals | compressed |", "|---|---|---|---|---|---|---|---|---|---|---|---|---|");
    const own = (mode: string) => rows.filter((row) => row.case === id && row.mode === mode && row.error === undefined);
    const baseline = own("baseline");
    for (const mode of modes) {
      const runs = own(mode);
      if (runs.length === 0) continue;
      const of = (pick: (row: Row) => number) => median(runs.map(pick));
      const cost = of((row) => row.cost);
      const change = mode === "baseline" || baseline.length === 0 ? "" : `${(100 * (cost / median(baseline.map((row) => row.cost)) - 1)).toFixed(0)}%`;
      const costs = runs.map((row) => row.cost);
      lines.push(
        `| ${mode} | ${runs.filter((row) => row.pass).length}/${runs.length} | $${cost.toFixed(4)} | ${change} | $${Math.min(...costs).toFixed(4)}–${Math.max(...costs).toFixed(4)} | ${of((row) => row.requests)} | ${of((row) => row.input)} | ` +
          `${((100 * sum(runs.map((row) => row.cached))) / Math.max(1, sum(runs.map((row) => row.input)))).toFixed(0)}% | ${of((row) => row.output)} | ${of((row) => row.seconds).toFixed(0)} | ` +
          `${runs.filter((row) => row.shortened > 0).length}/${runs.length} | ${sum(runs.map((row) => row.retrievals))} | ${runs.filter((row) => row.compressed > 0).length}/${runs.length} |`,
      );
    }
    lines.push("");
    // Without this, a feature that never ran looks like one that changes nothing.
    const eligible = rows.filter((row) => row.case === id && ["shortening", "both"].includes(row.mode) && row.error === undefined);
    if (eligible.length > 0 && eligible.every((row) => row.shortened === 0)) {
      const reasons: Record<string, number> = {};
      for (const row of eligible) for (const [reason, count] of Object.entries(row.skipped)) reasons[reason] = (reasons[reason] ?? 0) + count;
      lines.push(`Nothing was shortened, so this case says nothing about shortening. Skipped: ${Object.entries(reasons).map(([reason, count]) => `${reason} ${count}`).join(", ") || "no results"}.`, "");
    }
    const compressing = rows.filter((row) => row.case === id && ["compression", "both"].includes(row.mode) && row.error === undefined);
    if (compressing.length > 0 && compressing.every((row) => row.compressed === 0)) lines.push("Nothing was compressed, so this case says nothing about compression.", "");
  }
  const broken = rows.filter((row) => row.error !== undefined);
  if (broken.length > 0) lines.push(`${broken.length} run(s) broke and are not counted:`, "", ...broken.map((row) => `- ${row.case}, ${row.mode}, sample ${row.sample}: ${row.error}`), "");
  return lines.join("\n");
};
