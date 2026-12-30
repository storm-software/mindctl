// Small app-owned building blocks shared by the dashboard panes.
import { View } from "@tamagui/core";
import { XStack, YStack } from "@tamagui/stacks";
import type { DependencyList, ReactNode } from "react";
import { useCallback, useEffect, useState } from "react";
import { Alert } from "./components/ui/alert";
import { AlertDialog } from "./components/ui/alert-dialog";
import { ActionButtons, Button } from "./components/ui/button";
import { CHART_DATA_COLORS } from "./components/ui/chart";
import { Empty } from "./components/ui/empty";
import { Field } from "./components/ui/field";
import { Form, FormSubmitError } from "./components/ui/form";
import { Input } from "./components/ui/input";
import { Modal } from "./components/ui/modal";
import { ModelSelector } from "./components/ui/model-selector";
import { ScrollView } from "./components/ui/scroll-view";
import { Table } from "./components/ui/table";
import { TextArea } from "./components/ui/text-area";
import { toast } from "./components/ui/toast";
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
    <XStack alignItems="center" gap="$xl">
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
    <ScrollView horizontal={true}>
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
                {empty && (
                  <Empty>
                    <Empty.Header>
                      <Empty.Title>{empty}</Empty.Title>
                    </Empty.Header>
                  </Empty>
                )}
              </Table.Cell>
            </Table.Row>
          )}
        </Table.Body>
      </Table>
    </ScrollView>
  );
}

/** Runs an action and reports its failure as a toast. */
export async function attempt<T>(
  action: () => Promise<T>
): Promise<T | undefined> {
  try {
    return await action();
  } catch (failed) {
    if (!(failed instanceof Unauthorized))
      toast.error((failed as Error).message);
    return undefined;
  }
}

/** Asks before something that cannot be undone. */
export function Confirm({
  title,
  children,
  action,
  onConfirm,
  onClose
}: {
  title: string;
  children: string;
  action: string;
  onConfirm: () => void;
  onClose: () => void;
}) {
  return (
    <AlertDialog
      open={true}
      onOpenChange={(open: boolean) => !open && onClose()}
      theme="danger">
      <AlertDialog.Container>
        <AlertDialog.Container.Content>
          <AlertDialog.Container.Content.Heading>
            {title}
          </AlertDialog.Container.Content.Heading>
          <AlertDialog.Container.Content.Body>
            {children}
          </AlertDialog.Container.Content.Body>
          <ActionButtons gap="xl" marginTop="xl">
            <ActionButtons.Secondary>
              {/* Neither button closes the dialog by itself. */}
              <AlertDialog.Container.Close onPress={onClose}>
                <AlertDialog.Container.Close.Text>
                  Cancel
                </AlertDialog.Container.Close.Text>
              </AlertDialog.Container.Close>
            </ActionButtons.Secondary>
            <ActionButtons.Primary>
              <AlertDialog.Container.Action
                onPress={() => {
                  onClose();
                  onConfirm();
                }}>
                <AlertDialog.Container.Action.Text>
                  {action}
                </AlertDialog.Container.Action.Text>
              </AlertDialog.Container.Action>
            </ActionButtons.Primary>
          </ActionButtons>
        </AlertDialog.Container.Content>
      </AlertDialog.Container>
    </AlertDialog>
  );
}

/** A one-field form, such as a name or a commit message. */
export function TextForm({
  label,
  initial = "",
  placeholder,
  action,
  disabled,
  multiline,
  inline,
  onSubmit
}: {
  label: string;
  initial?: string;
  placeholder?: string;
  action: string;
  disabled?: boolean;
  multiline?: boolean;
  /** Puts the label and the button inside a single-line field. */
  inline?: boolean;
  /** A rejection keeps the text and shows under the field. */
  onSubmit: (text: string) => Promise<unknown>;
}) {
  return (
    <Form
      name={label.toLowerCase().replaceAll(" ", "-")}
      initialValues={{ text: initial }}
      disabled={disabled}
      onSubmit={async ({ get, atoms }) => {
        try {
          await onSubmit(String(get(atoms.values).text ?? "").trim());
        } catch (failed) {
          throw new FormSubmitError({ text: (failed as Error).message });
        }
      }}>
      <XStack gap="$2xl" alignItems="flex-end">
        <YStack flex={1} minWidth={0}>
          <Field name="text" required>
            <Field.Label variant={inline ? "floating" : "above"}>
              {label}
            </Field.Label>
            {multiline ? (
              <TextArea rows={6} placeholder={placeholder} />
            ) : (
              <Input>
                <Input.TextBox>
                  <Input.TextBox.Value placeholder={placeholder} />
                  {inline && (
                    <Field.Button type="submit" flexGrow={0}>
                      {action}
                    </Field.Button>
                  )}
                </Input.TextBox>
              </Input>
            )}
          </Field>
        </YStack>
        {!inline && (
          <Button
            type="submit"
            variant="outlined"
            size="sm"
            flexGrow={0}
            flexShrink={0}
            disabled={disabled}>
            <Button.Text>{action}</Button.Text>
          </Button>
        )}
      </XStack>
    </Form>
  );
}

export interface ChoiceOption {
  value: string;
  label: string;
  description?: string;
  group?: string;
}

/** A small menu that picks one option. */
export function Choice({
  label,
  value,
  options,
  disabled,
  onChange
}: {
  label: string;
  value: string;
  options: ChoiceOption[];
  disabled?: boolean;
  onChange: (value: string) => void;
}) {
  const current = options.find(option => option.value === value);
  const groups = new Map<string, ChoiceOption[]>();
  for (const option of options)
    groups.set(option.group ?? "", [
      ...(groups.get(option.group ?? "") ?? []),
      option
    ]);
  return (
    <ModelSelector value={value} onValueChange={onChange}>
      <ModelSelector.Trigger
        disabled={disabled}
        aria-label={`${label}: ${current?.label ?? value}`}>
        {current?.label ?? value}
      </ModelSelector.Trigger>
      <ModelSelector.Content>
        {[...groups].map(([heading, members]) => (
          <ModelSelector.Group key={heading} heading={heading || undefined}>
            {members.map(option => (
              <ModelSelector.Item
                key={option.value}
                value={option.value}
                description={option.description}>
                {option.label}
              </ModelSelector.Item>
            ))}
          </ModelSelector.Group>
        ))}
      </ModelSelector.Content>
    </ModelSelector>
  );
}

/** A titled dialog that is open while it is rendered. */
export function Dialog({
  title,
  description,
  children,
  onClose
}: {
  title: string;
  description?: string;
  children: ReactNode;
  onClose: () => void;
}) {
  return (
    <Modal open={true} onOpenChange={(open: boolean) => !open && onClose()}>
      <Modal.Frame>
        <Modal.Content gap="$4xl">
          <Modal.Header closable={true}>
            <Modal.Title>{title}</Modal.Title>
            {description && (
              <Modal.Description>{description}</Modal.Description>
            )}
          </Modal.Header>
          {children}
        </Modal.Content>
      </Modal.Frame>
    </Modal>
  );
}
