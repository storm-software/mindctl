import { describe, expect, it } from "vitest";
import type { UsageRow } from "./management";
import {
  byAccount,
  byModel,
  chartBuckets,
  duration,
  metricText,
  percent,
  providerOrder,
  saved,
  savedPercent,
  seriesKey,
  total,
  usd
} from "./usage";

const row = (fields: Partial<UsageRow>): UsageRow => ({
  Bucket: "2026-12-21T10:00:00Z",
  Provider: "openai",
  ModelID: "m",
  AccountID: "",
  Status: "succeeded",
  Attempts: 1,
  AutoAttempts: 0,
  Completed: 1,
  LatencyMillis: 100,
  InputTokens: 10,
  CachedInputTokens: 0,
  CacheWriteInputTokens: 0,
  OutputTokens: 5,
  TotalTokens: 15,
  ActualCost: 0.5,
  BaselineCost: 1,
  CompressionSavings: 0,
  ...fields
});

describe("formatting", () => {
  it("matches the original client", () => {
    expect([usd(0), usd(0.12345), usd(12.345), usd(-0.5)]).toEqual([
      "$0.00",
      "$0.1235",
      "$12.35",
      "-$0.5000"
    ]);
    expect([duration(0), duration(42.4), duration(1500)]).toEqual([
      "—",
      "42 ms",
      "1.5 s"
    ]);
    expect([percent(1, 0), percent(1, 3)]).toEqual(["—", "33.3%"]);
    expect(metricText("cost", 2)).toBe("$2.00");
    expect(metricText("attempts", 9999)).toBe(
      new Intl.NumberFormat().format(9999)
    );
  });
});

describe("aggregation", () => {
  const rows = [
    row({
      Provider: "openai",
      ModelID: "a",
      AccountID: "x",
      Attempts: 2,
      ActualCost: 1
    }),
    row({
      Provider: "anthropic",
      ModelID: "b",
      AccountID: "y",
      Status: "failed",
      Attempts: 5,
      ActualCost: 1
    }),
    row({
      Provider: "openai",
      ModelID: "a",
      AccountID: "x",
      Attempts: 1,
      ActualCost: 2
    })
  ];

  it("totals, savings and success counts", () => {
    const sum = total(rows);
    expect([sum.attempts, sum.succeeded, sum.failed, sum.cost]).toEqual([
      8, 3, 5, 4
    ]);
    expect(saved(sum)).toBe(-1);
    expect(savedPercent(sum)).toBe("-33.3%");
  });

  // The CLI asserts the same fixture in TestWriteSavingsShowsToolContext.
  it("adds tool context savings to the total and its percentage", () => {
    const example = row({
      ActualCost: 0.03,
      BaselineCost: 0.04,
      CompressionSavings: 0.001,
      ToolSavings: 0.0196
    });
    // Routers without tool savings omit the field.
    const legacy = row({ ActualCost: 0, BaselineCost: 0 });
    const sum = total([example, legacy]);
    expect([usd(saved(sum)), savedPercent(sum)]).toEqual(["$0.0306", "50.5%"]);
    expect(savedPercent(total([legacy]))).toBe("—");
  });

  it("sorts models by cost then requests, and accounts by requests", () => {
    expect(byModel(rows).map(({ row }) => row.ModelID)).toEqual(["a", "b"]);
    expect(byAccount(rows).map(({ row }) => row.AccountID)).toEqual(["y", "x"]);
  });
});

describe("provider colors", () => {
  it("keep catalog order and fold the ninth provider into other", () => {
    const models = "abcdefgh"
      .split("")
      .map(p => ({ ID: p, Provider: p, Tier: "T1" }));
    const order = providerOrder(models, ["z", "a", "y"]);
    expect(order).toEqual([..."abcdefgh", "y", "z"]);
    expect([seriesKey("h", order), seriesKey("y", order)]).toEqual([
      "h",
      "other"
    ]);
  });
});

describe("chartBuckets", () => {
  it("aligns buckets, fills empty ones and stacks other last", () => {
    const now = Date.parse("2026-12-21T12:30:00Z");
    const order = ["openai", ..."bcdefgh", "late"];
    const { buckets, keys } = chartBuckets(
      [
        row({ Bucket: "2026-12-21T11:00:00Z", Provider: "late", Attempts: 3 }),
        row({ Bucket: "2026-12-21T11:00:00Z", Attempts: 2 })
      ],
      order,
      "24h",
      "attempts",
      now,
      0
    );
    expect(buckets).toHaveLength(25);
    expect(buckets.at(-2)).toMatchObject({
      start: Date.parse("2026-12-21T11:00:00Z"),
      total: 5,
      values: { other: 3, openai: 2 }
    });
    expect(keys).toEqual(["openai", "other"]);
  });
});
