// Usage calculations, ported unchanged from the original dashboard client.
import type { Model, UsageAttempt, UsageRow } from "./management";

export const RANGES = {
  "24h": { range: "24h", bucket: "1h", rangeMs: 24 * 3600e3, bucketMs: 3600e3 },
  "7d": {
    range: "168h",
    bucket: "6h",
    rangeMs: 7 * 24 * 3600e3,
    bucketMs: 6 * 3600e3
  },
  "30d": {
    range: "720h",
    bucket: "24h",
    rangeMs: 30 * 24 * 3600e3,
    bucketMs: 24 * 3600e3
  },
  "90d": {
    range: "2160h",
    bucket: "24h",
    rangeMs: 90 * 24 * 3600e3,
    bucketMs: 24 * 3600e3
  }
} as const;
export type RangeKey = keyof typeof RANGES;
export type Metric = "attempts" | "tokens" | "cost";

/** Providers past this many share the "other" series color. */
export const SERIES_SLOTS = 8;
export const OTHER = "other";

const integerFormat = new Intl.NumberFormat();
const compactFormat = new Intl.NumberFormat(undefined, {
  notation: "compact",
  maximumFractionDigits: 1
});
export const integer = (value: number) => integerFormat.format(value);
export const compact = (value: number) => compactFormat.format(value);

export function usd(value: number): string {
  const sign = value < 0 ? "-" : "";
  const amount = Math.abs(value);
  return `${sign}$${amount !== 0 && amount < 1 ? amount.toFixed(4) : amount.toFixed(2)}`;
}
export function duration(ms: number): string {
  if (!ms) return "—";
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)} s` : `${Math.round(ms)} ms`;
}
export function percent(part: number, whole: number): string {
  return whole > 0 ? `${((part / whole) * 100).toFixed(1)}%` : "—";
}
export function metricText(metric: Metric, value: number): string {
  if (metric === "cost") return usd(value);
  return value >= 10000 ? compact(value) : integer(value);
}
export function bucketLabel(
  ms: number,
  bucketMs: number,
  long: boolean
): string {
  const date = new Date(ms);
  if (bucketMs >= 24 * 3600e3) {
    return date.toLocaleDateString(
      undefined,
      long
        ? { weekday: "short", month: "short", day: "numeric" }
        : { month: "short", day: "numeric" }
    );
  }
  const time = date.toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit"
  });
  if (!long && bucketMs < 6 * 3600e3) return time;
  const day = date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric"
  });
  if (!long) return date.getHours() === 0 ? day : time;
  const end = new Date(ms + bucketMs).toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit"
  });
  return `${day}, ${time}–${end}`;
}

/**
 * Providers in catalog order, then any others alphabetically, so a color
 * follows its provider across ranges instead of its rank.
 */
export function providerOrder(
  models: Model[] | null,
  extra: string[] = []
): string[] {
  const order: string[] = [];
  for (const model of models ?? [])
    if (!order.includes(model.Provider)) order.push(model.Provider);
  for (const provider of [...new Set(extra)].sort())
    if (!order.includes(provider)) order.push(provider);
  return order;
}
/** Series slot 0..7 for a provider, or -1 for "other". */
export function seriesSlot(provider: string, order: string[]): number {
  const index = order.indexOf(provider);
  return index >= 0 && index < SERIES_SLOTS ? index : -1;
}
export function seriesKey(provider: string, order: string[]): string {
  return seriesSlot(provider, order) >= 0 ? provider : OTHER;
}

export interface Sum {
  attempts: number;
  auto: number;
  succeeded: number;
  failed: number;
  completed: number;
  latency: number;
  input: number;
  cached: number;
  written: number;
  output: number;
  tokens: number;
  cost: number;
  baseline: number;
  compression: number;
  tool: number;
  providers: Set<string>;
}
export const blank = (): Sum => ({
  attempts: 0,
  auto: 0,
  succeeded: 0,
  failed: 0,
  completed: 0,
  latency: 0,
  input: 0,
  cached: 0,
  written: 0,
  output: 0,
  tokens: 0,
  cost: 0,
  baseline: 0,
  compression: 0,
  tool: 0,
  providers: new Set()
});
export function add(sum: Sum, row: UsageRow): Sum {
  sum.attempts += row.Attempts;
  sum.auto += row.AutoAttempts;
  if (row.Status === "succeeded") sum.succeeded += row.Attempts;
  if (row.Status === "failed") sum.failed += row.Attempts;
  sum.completed += row.Completed;
  sum.latency += row.LatencyMillis;
  sum.input += row.InputTokens;
  sum.cached += row.CachedInputTokens;
  sum.written += row.CacheWriteInputTokens;
  sum.output += row.OutputTokens;
  sum.tokens += row.TotalTokens;
  sum.cost += row.ActualCost;
  sum.baseline += row.BaselineCost;
  sum.compression += row.CompressionSavings;
  sum.tool += row.ToolSavings ?? 0;
  sum.providers.add(row.Provider);
  return sum;
}
export const saved = (sum: Sum) =>
  sum.baseline - sum.cost + sum.tool + sum.compression;
export const savedPercent = (sum: Sum) =>
  percent(saved(sum), sum.baseline + sum.tool + sum.compression);
export const total = (rows: UsageRow[]) => rows.reduce(add, blank());
export const averageLatency = (sum: Sum) =>
  duration(sum.completed ? sum.latency / sum.completed : 0);

export function groupBy(
  rows: UsageRow[],
  key: (row: UsageRow) => string
): { row: UsageRow; sum: Sum }[] {
  const groups = new Map<string, { row: UsageRow; sum: Sum }>();
  for (const row of rows) {
    const id = key(row);
    if (!groups.has(id)) groups.set(id, { row, sum: blank() });
    add(groups.get(id)!.sum, row);
  }
  return [...groups.values()];
}
export const byModel = (rows: UsageRow[]) =>
  groupBy(rows, row => `${row.Provider}\u0000${row.ModelID}`).sort(
    (a, b) => b.sum.cost - a.sum.cost || b.sum.attempts - a.sum.attempts
  );
export const byAccount = (rows: UsageRow[]) =>
  groupBy(rows, row => row.AccountID).sort(
    (a, b) => b.sum.attempts - a.sum.attempts
  );

export interface Bucket {
  start: number;
  values: Record<string, number>;
  total: number;
}

/**
 * Buckets for the activity chart, aligned as the server aligns them so empty
 * windows still appear, with series keys stacked in catalog order and "other"
 * last.
 */
export function chartBuckets(
  rows: UsageRow[],
  order: string[],
  rangeKey: RangeKey,
  metric: Metric,
  now = Date.now(),
  offsetMs = -new Date(now).getTimezoneOffset() * 60e3
): { buckets: Bucket[]; keys: string[] } {
  const range = RANGES[rangeKey];
  const first =
    Math.floor((now - range.rangeMs + offsetMs) / range.bucketMs) *
      range.bucketMs -
    offsetMs;
  const buckets: Bucket[] = [];
  for (let start = first; start <= now; start += range.bucketMs)
    buckets.push({ start, values: {}, total: 0 });
  const index = new Map(buckets.map(bucket => [bucket.start, bucket]));
  const keys: string[] = [];
  for (const row of rows) {
    const bucket = index.get(Date.parse(row.Bucket));
    if (!bucket) continue;
    const key = seriesKey(row.Provider, order);
    if (!keys.includes(key)) keys.push(key);
    const value =
      metric === "attempts"
        ? row.Attempts
        : metric === "tokens"
          ? row.TotalTokens
          : row.ActualCost;
    bucket.values[key] = (bucket.values[key] ?? 0) + value;
    bucket.total += value;
  }
  keys.sort(
    (a, b) =>
      Number(a === OTHER) - Number(b === OTHER) ||
      order.indexOf(a) - order.indexOf(b)
  );
  return { buckets, keys };
}

export const statusTone = (status: string): "good" | "critical" | "neutral" =>
  status === "succeeded"
    ? "good"
    : status === "failed"
      ? "critical"
      : "neutral";
export const statusLabel = (status: string) =>
  status === "started" ? "in flight" : status;

export const attemptTime = (attempt: UsageAttempt) =>
  new Date(attempt.CreatedAt).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit"
  });
