// Small app-owned building blocks shared by the dashboard panes.
import { View } from "@tamagui/core";
import { XStack } from "@tamagui/stacks";
import type { DependencyList, ReactNode } from "react";
import { useCallback, useEffect, useState } from "react";
import { Alert } from "./components/ui/alert";
import { CHART_DATA_COLORS } from "./components/ui/chart";
import { Table } from "./components/ui/table";
import { Unauthorized } from "./management";
import { seriesSlot } from "./usage";

/**
 * Runs `load` now, whenever `deps` change and on `reload()`. A failed load
 * keeps the last data and reports `"<failure>: <reason>"`; a 401 reports
 * nothing because the client has already signed the viewer out.
 */
export function useLoad<T>(
  load: () => Promise<T>,
  failure: string,
  deps: DependencyList
) {
  const [data, setData] = useState<T>();
  const [error, setError] = useState("");
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const run = useCallback(load, deps);
  const reload = useCallback(async () => {
    try {
      setData(await run());
      setError("");
    } catch (failed) {
      if (!(failed instanceof Unauthorized))
        setError(`${failure}: ${(failed as Error).message}`);
    }
  }, [run, failure]);
  useEffect(() => {
    void reload();
  }, [reload]);
  return { data, error, setError, reload };
}

export function ErrorAlert({ children }: { children: string }) {
  if (!children) return null;
  return (
    <Alert type="danger" role="alert">
      <Alert.Content>
        <Alert.Content.Body>{children}</Alert.Content.Body>
      </Alert.Content>
    </Alert>
  );
}

/** The provider's series color, as in the activity chart. */
export function seriesColor(provider: string, order: string[]): string {
  const slot = seriesSlot(provider, order);
  return slot >= 0 ? CHART_DATA_COLORS[slot]! : "data-neutral-subtle";
}

export function Provider({
  name,
  order,
  children = name
}: {
  name: string;
  order: string[];
  children?: ReactNode;
}) {
  return (
    <XStack alignItems="center" gap="$xs">
      <View
        width={10}
        height={10}
        borderRadius={2}
        flexShrink={0}
        backgroundColor={`$${seriesColor(name, order)}`}
        aria-hidden
      />
      {children}
    </XStack>
  );
}

/** A semantic table; `true` after a heading right-aligns that column. */
export function DataTable({
  columns,
  rows,
  empty
}: {
  columns: [string, boolean?][];
  rows: ReactNode[][];
  empty: string;
}) {
  const align = (right?: boolean) =>
    right ? ({ textAlign: "right" } as const) : undefined;
  return (
    <div className="scroll">
      <Table sizing="content">
        <Table.Header>
          <Table.Row header>
            {columns.map(([label, right]) => (
              <Table.HeaderCell
                key={label}
                render={<th scope="col" />}
                style={align(right)}>
                {label}
              </Table.HeaderCell>
            ))}
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {rows.length ? (
            rows.map((cells, row) => (
              <Table.Row key={row}>
                {cells.map((cell, column) => (
                  <Table.Cell key={column} style={align(columns[column]?.[1])}>
                    {cell}
                  </Table.Cell>
                ))}
              </Table.Row>
            ))
          ) : (
            <Table.Row>
              <Table.Cell render={<td colSpan={columns.length} />}>
                {empty}
              </Table.Cell>
            </Table.Row>
          )}
        </Table.Body>
      </Table>
    </div>
  );
}
