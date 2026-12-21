import { XStack, YStack } from "@tamagui/stacks";
import type { ReactNode } from "react";
import { useEffect, useState } from "react";
import { BarChart } from "./components/ui/bar-chart";
import { BodyText } from "./components/ui/body-text";
import { Card } from "./components/ui/card";
import { ChartTooltip, ChartTooltipContent } from "./components/ui/chart";
import { Tag } from "./components/ui/tag";
import { ToggleGroup } from "./components/ui/toggle-group";
import type { ManagementClient } from "./management";
import { DataTable, ErrorAlert, Provider, seriesColor, useLoad } from "./ui";
import type { Metric, RangeKey, Sum } from "./usage";
import {
  attemptTime,
  averageLatency,
  bucketLabel,
  byAccount,
  byModel,
  chartBuckets,
  compact,
  duration,
  integer,
  metricText,
  OTHER,
  percent,
  providerOrder,
  RANGES,
  saved,
  statusLabel,
  statusTone,
  total,
  usd
} from "./usage";

const REFRESH_MS = 30_000;
const TAG_THEME = {
  good: "success",
  critical: "danger",
  neutral: "base"
} as const;
const NO_REQUESTS = "No requests in this range";

export function Usage({ api }: { api: ManagementClient }) {
  const [range, setRange] = useState<RangeKey>("24h");
  const [metric, setMetric] = useState<Metric>("attempts");
  const { data, error, reload } = useLoad(
    async () => {
      const { range: span, bucket } = RANGES[range];
      const [models, report] = await Promise.all([
        api.models(),
        api.usage(span, bucket, -new Date().getTimezoneOffset() * 60)
      ]);
      return { models, report, loadedAt: Date.now() };
    },
    "Could not load usage",
    [api, range]
  );
  useEffect(() => {
    const timer = setInterval(
      () => document.visibilityState === "visible" && reload(),
      REFRESH_MS
    );
    return () => clearInterval(timer);
  }, [reload]);

  const rows = data?.report.Rows ?? [];
  const recent = data?.report.Recent ?? [];
  const order = providerOrder(
    data?.models ?? null,
    rows.map(row => row.Provider)
  );
  const sum = total(rows);

  return (
    <YStack gap="$md">
      <XStack alignItems="center" gap="$md" flexWrap="wrap">
        <ToggleGroup
          framed
          aria-label="Time range"
          allowEmpty={false}
          value={range}
          onValueChange={value =>
            typeof value === "string" && setRange(value as RangeKey)
          }>
          {Object.keys(RANGES).map(key => (
            <ToggleGroup.Item key={key} value={key}>
              {key}
            </ToggleGroup.Item>
          ))}
        </ToggleGroup>
        <BodyText size="sm" color="$subtle" aria-live="polite">
          {data
            ? `Updated ${new Date(data.loadedAt).toLocaleTimeString()} · refreshes every 30 s`
            : ""}
        </BodyText>
      </XStack>
      <ErrorAlert>{error}</ErrorAlert>
      {data && (
        <>
          <Kpis sum={sum} />
          <Card cardStyle="none" cursor="default" gap="$md">
            <XStack
              justifyContent="space-between"
              alignItems="center"
              flexWrap="wrap"
              gap="$md">
              <Card.Header.Heading>Activity by provider</Card.Header.Heading>
              <ToggleGroup
                framed
                aria-label="Chart metric"
                allowEmpty={false}
                value={metric}
                onValueChange={value =>
                  typeof value === "string" && setMetric(value as Metric)
                }>
                <ToggleGroup.Item value="attempts">Requests</ToggleGroup.Item>
                <ToggleGroup.Item value="tokens">Tokens</ToggleGroup.Item>
                <ToggleGroup.Item value="cost">Cost</ToggleGroup.Item>
              </ToggleGroup>
            </XStack>
            {rows.length ? (
              <ActivityChart
                rows={rows}
                order={order}
                range={range}
                metric={metric}
              />
            ) : (
              <BodyText color="$subtle">{NO_REQUESTS}</BodyText>
            )}
          </Card>
          <Section title="By model">
            <DataTable
              columns={[
                ["Model"],
                ["Requests", true],
                ["Success", true],
                ["Avg latency", true],
                ["Input", true],
                ["Cached", true],
                ["Output", true],
                ["Cost", true],
                ["Saved", true]
              ]}
              rows={byModel(rows).map(({ row, sum }) => [
                <Provider
                  name={row.Provider}
                  order={order}>{`${row.Provider}/${row.ModelID}`}</Provider>,
                integer(sum.attempts),
                percent(sum.succeeded, sum.succeeded + sum.failed),
                averageLatency(sum),
                integer(sum.input),
                integer(sum.cached),
                integer(sum.output),
                usd(sum.cost),
                usd(saved(sum))
              ])}
              empty={NO_REQUESTS}
            />
          </Section>
          <Section title="By account">
            <DataTable
              columns={[
                ["Account"],
                ["Providers"],
                ["Requests", true],
                ["Failed", true],
                ["Tokens", true],
                ["Cost", true]
              ]}
              rows={byAccount(rows).map(({ row, sum }) => [
                row.AccountID || "unassigned",
                <XStack gap="$sm" flexWrap="wrap">
                  {[...sum.providers].map(provider => (
                    <Provider key={provider} name={provider} order={order} />
                  ))}
                </XStack>,
                integer(sum.attempts),
                integer(sum.failed),
                integer(sum.tokens),
                usd(sum.cost)
              ])}
              empty={NO_REQUESTS}
            />
          </Section>
          <Section title="Recent requests">
            <DataTable
              columns={[
                ["Time"],
                ["Model"],
                ["Tier"],
                ["Routing"],
                ["Account"],
                ["Status"],
                ["Latency", true],
                ["Tokens", true],
                ["Cost", true]
              ]}
              rows={recent.map(attempt => [
                attemptTime(attempt),
                <Provider
                  name={attempt.Provider}
                  order={
                    order
                  }>{`${attempt.Provider}/${attempt.ModelID}`}</Provider>,
                attempt.Tier,
                attempt.Auto ? "auto" : "explicit",
                attempt.AccountID || "—",
                <Status tone={statusTone(attempt.Status)}>
                  {statusLabel(attempt.Status)}
                </Status>,
                duration(attempt.LatencyMillis),
                integer(attempt.TotalTokens),
                usd(attempt.ActualCost)
              ])}
              empty={NO_REQUESTS}
            />
          </Section>
        </>
      )}
    </YStack>
  );
}

export function Section({
  title,
  children
}: {
  title: string;
  children: ReactNode;
}) {
  return (
    <Card cardStyle="none" cursor="default" gap="$md">
      <Card.Header.Heading>{title}</Card.Header.Heading>
      {children}
    </Card>
  );
}

export function Status({
  tone,
  children
}: {
  tone: keyof typeof TAG_THEME;
  children: string;
}) {
  return (
    <Tag theme={TAG_THEME[tone]} variant="outlined" alignSelf="flex-start">
      <Tag.Text>{children}</Tag.Text>
    </Tag>
  );
}

function Kpis({ sum }: { sum: Sum }) {
  const savings = saved(sum);
  const tiles: [string, string, string][] = [
    ["Requests", integer(sum.attempts), `${integer(sum.auto)} auto-routed`],
    [
      "Success rate",
      percent(sum.succeeded, sum.succeeded + sum.failed),
      `${integer(sum.failed)} failed`
    ],
    [
      "Tokens",
      compact(sum.tokens),
      `${compact(sum.input)} in · ${compact(sum.output)} out · ${compact(sum.cached)} cached`
    ],
    ["Cost", usd(sum.cost), "estimated from configured prices"],
    [
      "Saved",
      usd(savings),
      `${percent(savings, sum.baseline + sum.compression)} vs baseline`
    ],
    ["Avg latency", averageLatency(sum), "per completed request"]
  ];
  return (
    <XStack gap="$md" flexWrap="wrap" role="list" aria-label="Totals">
      {tiles.map(([label, value, sub]) => (
        <Card
          key={label}
          cardStyle="none"
          cursor="default"
          flexGrow={1}
          flexBasis={180}
          gap="$xxs"
          role="listitem">
          <Card.Header.Eyebrow>{label}</Card.Header.Eyebrow>
          <BodyText size="xl" fontWeight="700">
            {value}
          </BodyText>
          <BodyText size="xs" color="$subtle">
            {sub}
          </BodyText>
        </Card>
      ))}
    </XStack>
  );
}

function ActivityChart({
  rows,
  order,
  range,
  metric
}: {
  rows: Parameters<typeof chartBuckets>[0];
  order: string[];
  range: RangeKey;
  metric: Metric;
}) {
  const { buckets, keys } = chartBuckets(rows, order, range, metric);
  const { bucketMs } = RANGES[range];
  // Series keys become CSS variable names, so use slugs and label them.
  const slug = (key: string) =>
    key === OTHER ? OTHER : `p${order.indexOf(key)}`;
  const config = Object.fromEntries(
    keys.map(key => [
      slug(key),
      {
        label: key,
        colors: [
          key === OTHER ? "data-neutral-subtle" : seriesColor(key, order)
        ]
      }
    ])
  );
  const data: Record<string, number>[] = buckets.map(bucket => ({
    start: bucket.start,
    ...Object.fromEntries(keys.map(key => [slug(key), bucket.values[key] ?? 0]))
  }));
  return (
    <BarChart
      data={data}
      config={config}
      stackType="stacked"
      height={260}
      animationType="none">
      <BarChart.Grid />
      <BarChart.XAxis
        dataKey="start"
        tickFormatter={(start: number) => bucketLabel(start, bucketMs, false)}
      />
      <BarChart.YAxis
        tickFormatter={(value: number) => metricText(metric, value)}
      />
      <ChartTooltip
        cursor={false}
        content={
          <ChartTooltipContent
            labelFormatter={(_, payload) =>
              bucketLabel(Number(payload[0]?.payload?.start), bucketMs, true)
            }
          />
        }
      />
      <BarChart.Legend />
      {Object.keys(config).map(key => (
        <BarChart.Bar key={key} dataKey={key} />
      ))}
    </BarChart>
  );
}
