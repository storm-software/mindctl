// Scheduled tasks that start only if an account's usage allows it. The
// AgentThreads component knows time-only tasks; these have their own dialog.
import { XStack, YStack } from "@tamagui/stacks";
import type { ReactNode } from "react";
import { useState } from "react";
import { BodyText } from "./components/ui/body-text";
import { Button } from "./components/ui/button";
import { Input } from "./components/ui/input";
import { ScrollView } from "./components/ui/scroll-view";
import { TextArea } from "./components/ui/text-area";
import type {
  AccountRef,
  Automation,
  ControlClient,
  ControlState,
  Harness,
  Permission,
  UsageAccount,
  UsageCheck,
  UsagePreset,
  UsagePreview,
  UsageRun,
  UsageTask
} from "./control";
import {
  accountKey,
  describeUsageTask,
  isUsageTask,
  LOCAL,
  moveEntry,
  presetOf,
  USAGE_PRESETS
} from "./control";
import { attempt, Choice, Confirm, Dialog, ErrorAlert, useLoad } from "./ui";

const when = (time: string) =>
  new Date(time).toLocaleString(undefined, {
    weekday: "short",
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit"
  });

const PERMISSIONS: Record<Permission, string> = {
  supervised: "Ask first",
  "auto-edit": "Edit files",
  auto: "Automatic",
  full: "Full access"
};

const ENTRY_STATES = {
  pending: "waiting",
  starting: "starting",
  running: "working",
  done: "done",
  failed: "failed"
};

interface Props {
  state: ControlState;
  clientFor: (device: string) => ControlClient;
  harnesses: Harness[];
  onOpen: (thread: string) => void;
  onClose: () => void;
}

/** Lists the tasks of all machines, and edits or runs one. */
export function UsageTasks({
  state,
  clientFor,
  harnesses,
  onOpen,
  onClose
}: Props) {
  const [editing, setEditing] = useState<{
    device: string;
    task?: UsageTask;
  } | null>(null);
  const [running, setRunning] = useState<{
    device: string;
    task: UsageTask;
    entry: Automation;
  } | null>(null);
  const [removing, setRemoving] = useState<{
    device: string;
    task: UsageTask;
  } | null>(null);
  const tasks = Object.entries(state.machines).flatMap(
    ([device, { schedules }]) =>
      (schedules as (UsageTask | (typeof schedules)[number])[])
        .filter(isUsageTask)
        .map(task => ({ device, task }))
  );

  if (editing)
    return (
      <Editor
        {...editing}
        state={state}
        clientFor={clientFor}
        harnesses={harnesses}
        onClose={() => setEditing(null)}
      />
    );
  if (running)
    return (
      <RunNow
        {...running}
        client={clientFor(running.device)}
        onOpen={onOpen}
        onClose={() => setRunning(null)}
      />
    );
  if (removing)
    return (
      <Confirm
        title={`Delete "${removing.task.name}"?`}
        action="Delete"
        onClose={() => setRemoving(null)}
        onConfirm={() =>
          void attempt(() =>
            clientFor(removing.device).deleteSchedule(removing.task.id)
          )
        }>
        It won't run again. The threads it started stay.
      </Confirm>
    );
  return (
    <Dialog
      title="Usage tasks"
      description="Start agents on a schedule only while an account has usage to spare. Mindctl checks this itself, so the browser can be closed."
      onClose={onClose}>
      <ScrollView maxHeight={480}>
        <YStack gap="$4xl">
          {tasks.length === 0 && (
            <BodyText size="sm" color="$subtle">
              No usage tasks yet.
            </BodyText>
          )}
          {tasks.map(({ device, task }) => (
            <YStack key={task.id} role="group" aria-label={task.name} gap="$xl">
              <BodyText render="h3" fontWeight="600">
                {task.name}
              </BodyText>
              <BodyText size="sm">{describeUsageTask(task)}</BodyText>
              <BodyText size="sm" color="$subtle">
                {task.enabled
                  ? task.nextCheckAt
                    ? `Next check ${when(task.nextCheckAt)}. It starts something only if the conditions hold then.`
                    : "On"
                  : "Paused"}
              </BodyText>
              <Checks checks={task.checks} />
              {task.runs?.map(run => (
                <RunState key={run.scope} run={run} onOpen={onOpen} />
              ))}
              <XStack gap="$xl" flexWrap="wrap">
                <Small onPress={() => setEditing({ device, task })}>Edit</Small>
                <Small
                  onPress={() =>
                    void attempt(() =>
                      clientFor(device).saveUsageTask({
                        ...task,
                        enabled: !task.enabled
                      })
                    )
                  }>
                  {task.enabled ? "Pause" : "Resume"}
                </Small>
                {task.automations.map(entry => (
                  <Small
                    key={entry.id}
                    onPress={() => setRunning({ device, task, entry })}>
                    {`Run ${entry.name} now`}
                  </Small>
                ))}
                <Small onPress={() => setRemoving({ device, task })}>
                  Delete
                </Small>
              </XStack>
            </YStack>
          ))}
        </YStack>
      </ScrollView>
      <Button
        variant="primary"
        size="sm"
        onPress={() => setEditing({ device: LOCAL })}>
        <Button.Text>New usage task</Button.Text>
      </Button>
    </Dialog>
  );
}

function Small({
  children,
  label,
  pressed,
  disabled,
  onPress
}: {
  children: string;
  label?: string;
  pressed?: boolean;
  disabled?: boolean;
  onPress: () => void;
}) {
  return (
    <Button
      variant={pressed ? "secondary" : "outlined"}
      size="sm"
      flexGrow={0}
      aria-label={label}
      aria-pressed={pressed}
      disabled={disabled}
      onPress={onPress}>
      <Button.Text>{children}</Button.Text>
    </Button>
  );
}

const scopeName = (scope: string) =>
  scope === "combined" ? "All accounts" : scope;

function Checks({ checks = [] }: { checks?: UsageCheck[] }) {
  return checks.map(({ scope, decision, reason, observedAt }) => (
    <BodyText key={scope} size="sm">
      {`${scopeName(scope)}: ${{ eligible: "can start", skipped: "skipped", unknown: "not known" }[decision]}. ${reason}${
        observedAt ? ` Reported ${when(observedAt)}.` : ""
      }`}
    </BodyText>
  ));
}

function RunState({
  run,
  onOpen
}: {
  run: UsageRun;
  onOpen: (thread: string) => void;
}) {
  return (
    <XStack gap="$xl" flexWrap="wrap" alignItems="center">
      <BodyText size="sm" color="$subtle">
        {`${scopeName(run.scope)}, latest list: ${{ active: "in progress", done: "finished", stopped: "stopped", expired: "ran out of time" }[run.state]}.${run.reason ? ` ${run.reason}` : ""}`}
      </BodyText>
      {run.entries.map(({ id, name, state, threadId }) =>
        threadId ? (
          <Small key={id} onPress={() => onOpen(threadId)}>
            {`${name}: ${ENTRY_STATES[state]}`}
          </Small>
        ) : (
          <BodyText key={id} size="sm">
            {`${name}: ${
              run.state !== "active" && state === "pending"
                ? "not started"
                : ENTRY_STATES[state]
            }`}
          </BodyText>
        )
      )}
    </XStack>
  );
}

function RunNow({
  task,
  entry,
  client,
  onOpen,
  onClose
}: {
  task: UsageTask;
  entry: Automation;
  client: ControlClient;
  onOpen: (thread: string) => void;
  onClose: () => void;
}) {
  const accounts = entry.targets?.length ? entry.targets : task.targets;
  const [account, setAccount] = useState(accountKey(accounts[0]!));
  return (
    <Dialog
      title={`Run ${entry.name} now`}
      description="This ignores the task's conditions and uses the account even if they do not hold. It does not count as a run of the list."
      onClose={onClose}>
      <Labeled label="Account">
        <Choice
          label="Account"
          value={account}
          options={accounts.map(ref => ({
            value: accountKey(ref),
            label: accountKey(ref)
          }))}
          onChange={setAccount}
        />
      </Labeled>
      <Button
        variant="primary"
        size="sm"
        onPress={() =>
          void attempt(async () => {
            const { provider, id } = accounts.find(
              ref => accountKey(ref) === account
            )!;
            const thread = await client.runAutomation(task.id, entry.id, {
              provider,
              id
            });
            onOpen(thread.id);
          })
        }>
        <Button.Text>Run anyway</Button.Text>
      </Button>
    </Dialog>
  );
}

function Labeled({ label, children }: { label: string; children: ReactNode }) {
  return (
    <YStack gap="$sm" alignItems="flex-start">
      <BodyText size="sm" fontWeight="600" aria-hidden>
        {label}
      </BodyText>
      {children}
    </YStack>
  );
}

function TextInput({
  label,
  value,
  placeholder,
  type,
  multiline,
  onChange
}: {
  label: string;
  value: string;
  placeholder?: string;
  type?: string;
  multiline?: boolean;
  onChange: (value: string) => void;
}) {
  const field = {
    "aria-label": label,
    placeholder,
    value,
    onChange: (event: CustomEvent<string>) => onChange(event.detail)
  };
  // Not flex, whose zero basis would collapse it in a column.
  return (
    <YStack gap="$sm" flexGrow={1} flexShrink={0} minWidth={160}>
      <BodyText size="sm" fontWeight="600" aria-hidden>
        {label}
      </BodyText>
      {multiline ? (
        <TextArea rows={3} {...field} />
      ) : (
        <Input>
          <Input.TextBox>
            <Input.TextBox.Value
              {...field}
              {...(type ? ({ type } as object) : {})}
            />
          </Input.TextBox>
        </Input>
      )}
    </YStack>
  );
}

const DAYS = [
  "Sunday",
  "Monday",
  "Tuesday",
  "Wednesday",
  "Thursday",
  "Friday",
  "Saturday"
];

function Editor({
  device: initialDevice,
  task,
  state,
  clientFor,
  harnesses,
  onClose
}: {
  device: string;
  task?: UsageTask;
  state: ControlState;
  clientFor: (device: string) => ControlClient;
  harnesses: Harness[];
  onClose: () => void;
}) {
  const [device, setDevice] = useState(initialDevice);
  const client = clientFor(device);
  const projects = state.machines[device]?.projects ?? [];
  const agents = harnesses.filter(({ accounts }) => accounts);
  const { data: accounts, error: noAccounts } = useLoad(
    () => client.usageAccounts(),
    "Could not list the machine's accounts",
    [client]
  );
  const blank = (projectId = projects[0]?.id ?? ""): Automation => ({
    // Replaced by the router's own. It must only differ from the others here.
    id: crypto.randomUUID(),
    name: "",
    prompt: "",
    projectId,
    settings: {
      harness: agents[0]?.id ?? "claude",
      model: "",
      effort: "",
      permission: "supervised",
      plan: false
    }
  });
  const start = (preset: UsagePreset): UsageTask => ({
    id: "",
    name: "",
    enabled: true,
    zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    scopeMode: "each",
    targets: [],
    automations: [blank()],
    ...structuredClone(USAGE_PRESETS[preset].task as unknown as object)
  });
  const [draft, setDraft] = useState<UsageTask>(
    () => task ?? start("remaining")
  );
  const [error, setError] = useState("");
  const [preview, setPreview] = useState<UsagePreview | null>(null);
  const [dragged, setDragged] = useState(-1);

  const change = (changes: Partial<UsageTask>) => {
    setPreview(null);
    setDraft(old => ({ ...old, ...changes }));
  };
  const changeEntry = (index: number, changes: Partial<Automation>) =>
    change({
      automations: draft.automations.map((entry, at) =>
        at === index ? { ...entry, ...changes } : entry
      )
    });
  const preset = presetOf(draft);
  const { billing } = USAGE_PRESETS[preset];
  const usable = accounts?.filter(account => account.billing === billing) ?? [];
  const chosen = (ref: AccountRef, list: AccountRef[] = draft.targets) =>
    list.some(entry => accountKey(entry) === accountKey(ref));
  const pick = (account: UsageAccount) => {
    const { provider, id, allowances } = account;
    const targets = chosen(account)
      ? draft.targets.filter(ref => accountKey(ref) !== accountKey(account))
      : [
          ...draft.targets,
          {
            provider,
            id,
            ...(preset === "remaining"
              ? {
                  allowance:
                    allowances.length === 0 || allowances.includes("7d")
                      ? "7d"
                      : allowances[0]!
                }
              : {})
          }
        ];
    change({
      targets,
      scopeMode: targets.length > 1 ? draft.scopeMode : "each",
      automations: draft.automations.map(entry => ({
        ...entry,
        targets: entry.targets?.filter(ref => chosen(ref, targets))
      }))
    });
  };
  const submit = async (action: () => Promise<unknown>) => {
    setError("");
    try {
      await action();
    } catch (failed) {
      setError((failed as Error).message);
    }
  };
  const value = draft.conditions?.[0]?.value ?? "";
  const machines = state.devices.filter(({ status }) => status === "online");

  return (
    <Dialog
      title={task ? "Edit usage task" : "New usage task"}
      onClose={onClose}>
      <ScrollView maxHeight={560}>
        <YStack gap="$4xl">
          <TextInput
            label="Task name"
            value={draft.name}
            onChange={name => change({ name })}
          />
          <XStack gap="$xl" flexWrap="wrap" role="group" aria-label="Condition">
            {(Object.keys(USAGE_PRESETS) as UsagePreset[]).map(key => (
              <Small
                key={key}
                pressed={key === preset}
                onPress={() => {
                  if (key === preset) return;
                  const { name, automations, zone, id, revision, enabled } =
                    draft;
                  setPreview(null);
                  setDraft({
                    ...start(key),
                    name,
                    zone,
                    id,
                    revision,
                    enabled,
                    automations: automations.map(entry => ({
                      ...entry,
                      targets: undefined
                    }))
                  });
                }}>
                {USAGE_PRESETS[key].label}
              </Small>
            ))}
          </XStack>
          {!task && machines.length > 1 && (
            <Labeled label="Machine">
              <Choice
                label="Machine"
                value={device}
                options={machines.map(({ id, name }) => ({
                  value: id,
                  label: name
                }))}
                onChange={id => {
                  setDevice(id);
                  const first = state.machines[id]?.projects[0]?.id ?? "";
                  change({
                    targets: [],
                    automations: draft.automations.map(entry => ({
                      ...entry,
                      projectId: first,
                      targets: undefined
                    }))
                  });
                }}
              />
            </Labeled>
          )}

          <YStack gap="$xl" role="group" aria-label="Accounts to check">
            <BodyText size="sm" fontWeight="600">
              Accounts to check and use
            </BodyText>
            <ErrorAlert>{noAccounts}</ErrorAlert>
            {accounts && usable.length === 0 && (
              <BodyText size="sm">
                {billing === "api"
                  ? "This machine's router has no API-key account."
                  : "This machine's router has no subscription account."}
              </BodyText>
            )}
            <XStack gap="$xl" flexWrap="wrap">
              {usable.map(account => (
                <Small
                  key={accountKey(account)}
                  pressed={chosen(account)}
                  disabled={!account.enabled && !chosen(account)}
                  onPress={() => pick(account)}>
                  {`${accountKey(account)}${account.enabled ? "" : " (off)"}`}
                </Small>
              ))}
            </XStack>
            {preset === "remaining" ? (
              <>
                {draft.targets.map((target, index) => (
                  <Labeled
                    key={accountKey(target)}
                    label={`Allowance of ${accountKey(target)}`}>
                    <Choice
                      label={`Allowance of ${accountKey(target)}`}
                      value={target.allowance ?? "7d"}
                      options={[
                        ...new Set([
                          "7d",
                          "5h",
                          ...(accounts?.find(
                            entry => accountKey(entry) === accountKey(target)
                          )?.allowances ?? [])
                        ])
                      ].map(name => ({ value: name, label: name }))}
                      onChange={allowance =>
                        change({
                          targets: draft.targets.map((entry, at) =>
                            at === index ? { ...entry, allowance } : entry
                          )
                        })
                      }
                    />
                  </Labeled>
                ))}
                <BodyText size="sm" color="$subtle">
                  These are the provider's usage windows, not your billing
                  period, which no provider reports to mindctl. The provider
                  reports them with its responses, so an account that was not
                  used lately is not known, and starts nothing, unless the
                  router's usage_sources setting lets it ask the provider.
                </BodyText>
              </>
            ) : (
              <>
                {draft.targets.length > 1 && (
                  <Labeled label="Spend limit applies to">
                    <Choice
                      label="Spend limit applies to"
                      value={draft.scopeMode ?? "each"}
                      options={[
                        {
                          value: "each",
                          label: "Each account",
                          description:
                            "Every account has its own limit, and runs the list itself"
                        },
                        {
                          value: "combined",
                          label: "All accounts together",
                          description:
                            "One limit and one list, on the first account that works"
                        }
                      ]}
                      onChange={mode =>
                        change({ scopeMode: mode as UsageTask["scopeMode"] })
                      }
                    />
                  </Labeled>
                )}
                <BodyText size="sm" color="$subtle">
                  Spend is an estimate for everything this router sent with the
                  account's key this month, whoever asked, at the prices in its
                  configuration. Other traffic, discounts and invoices do not
                  count. A response that was cut off counts at the most it can
                  have cost. A run can take the spend above the limit.
                </BodyText>
              </>
            )}
          </YStack>

          <XStack gap="$2xl" flexWrap="wrap" alignItems="flex-end">
            <TextInput
              label={
                preset === "remaining"
                  ? "Start only if more than this % is left"
                  : "Start only if less than this was spent (USD)"
              }
              value={value}
              onChange={text =>
                change({
                  conditions: [{ kind: preset, value: text.trim() }]
                })
              }
            />
            {draft.trigger && (
              <TextInput
                label="Hours before the period ends"
                value={String(draft.trigger.leadMinutes / 60)}
                type="number"
                onChange={text =>
                  change({
                    trigger: {
                      ...draft.trigger!,
                      leadMinutes: Math.round(Number(text) * 60)
                    }
                  })
                }
              />
            )}
            {!draft.trigger && draft.repeat !== "hourly" && (
              <TextInput
                label="Time"
                value={draft.time ?? "09:00"}
                type="time"
                onChange={time => change({ time })}
              />
            )}
            <TextInput
              label="Time zone"
              value={draft.zone}
              onChange={zone => change({ zone: zone.trim() })}
            />
          </XStack>
          {preset === "spend" && (
            <XStack gap="$2xl" flexWrap="wrap">
              <Choice
                label="Check"
                value={draft.trigger ? "month" : draft.repeat || "daily"}
                options={[
                  { value: "hourly", label: "Every hour" },
                  { value: "daily", label: "Every day" },
                  { value: "weekdays", label: "Weekdays" },
                  { value: "weekly", label: "Every week" },
                  {
                    value: "month",
                    label: "Final hours of the month",
                    description: "To use what is left of a monthly budget"
                  }
                ]}
                onChange={repeat =>
                  change(
                    repeat === "month"
                      ? {
                          trigger: { period: "month", leadMinutes: 12 * 60 },
                          repeat: undefined,
                          time: undefined,
                          weekday: undefined,
                          limit: undefined
                        }
                      : {
                          trigger: undefined,
                          repeat: repeat as UsageTask["repeat"],
                          time:
                            repeat === "hourly"
                              ? undefined
                              : (draft.time ?? "09:00"),
                          weekday: repeat === "weekly" ? 1 : undefined
                        }
                  )
                }
              />
              {draft.repeat === "weekly" && (
                <Choice
                  label="Day"
                  value={String(draft.weekday ?? 0)}
                  options={DAYS.map((label, day) => ({
                    value: String(day),
                    label
                  }))}
                  onChange={day => change({ weekday: Number(day) })}
                />
              )}
              {!draft.trigger && (
                <Small
                  pressed={draft.limit === "month"}
                  onPress={() =>
                    change({
                      limit: draft.limit === "month" ? undefined : "month"
                    })
                  }>
                  Once per month
                </Small>
              )}
            </XStack>
          )}

          <YStack gap="$2xl" role="list" aria-label="Automations">
            <BodyText size="sm" fontWeight="600">
              Automations, the most important first. They run one at a time, and
              usage is checked again after each.
            </BodyText>
            {draft.automations.map((entry, index) => {
              const label = entry.name || `automation ${index + 1}`;
              return (
                <div
                  key={entry.id}
                  role="listitem"
                  aria-label={label}
                  onDragOver={event => dragged >= 0 && event.preventDefault()}
                  onDrop={() => {
                    if (dragged >= 0)
                      change({
                        automations: moveEntry(
                          draft.automations,
                          dragged,
                          index
                        )
                      });
                    setDragged(-1);
                  }}>
                  <YStack
                    gap="$xl"
                    padding="$2xl"
                    borderWidth={1}
                    borderColor="$hairline"
                    borderRadius={8}>
                    <XStack gap="$xl" flexWrap="wrap" alignItems="center">
                      <div
                        draggable
                        aria-hidden
                        title="Drag to reorder"
                        style={{ cursor: "grab" }}
                        onDragStart={() => setDragged(index)}
                        onDragEnd={() => setDragged(-1)}>
                        <BodyText size="sm">{`⠿ ${index + 1}`}</BodyText>
                      </div>
                      <Small
                        label={`Move ${label} up`}
                        disabled={index === 0}
                        onPress={() =>
                          change({
                            automations: moveEntry(
                              draft.automations,
                              index,
                              index - 1
                            )
                          })
                        }>
                        Up
                      </Small>
                      <Small
                        label={`Move ${label} down`}
                        disabled={index === draft.automations.length - 1}
                        onPress={() =>
                          change({
                            automations: moveEntry(
                              draft.automations,
                              index,
                              index + 1
                            )
                          })
                        }>
                        Down
                      </Small>
                      <Small
                        label={`Remove ${label}`}
                        disabled={draft.automations.length === 1}
                        onPress={() =>
                          change({
                            automations: draft.automations.toSpliced(index, 1)
                          })
                        }>
                        Remove
                      </Small>
                    </XStack>
                    <TextInput
                      label="Automation name"
                      value={entry.name}
                      placeholder="Security review"
                      onChange={name => changeEntry(index, { name })}
                    />
                    <TextInput
                      label="Prompt"
                      value={entry.prompt}
                      placeholder="What the agent should do"
                      multiline
                      onChange={prompt => changeEntry(index, { prompt })}
                    />
                    <XStack gap="$xl" flexWrap="wrap" alignItems="flex-end">
                      <Choice
                        label="Project"
                        value={entry.projectId}
                        options={projects.map(({ id, name }) => ({
                          value: id,
                          label: name
                        }))}
                        onChange={projectId =>
                          changeEntry(index, { projectId })
                        }
                      />
                      <Choice
                        label="Agent"
                        value={entry.settings.harness}
                        options={harnesses.map(harness => ({
                          value: harness.id,
                          label: harness.name,
                          description: harness.accounts
                            ? undefined
                            : "Cannot be bound to an account"
                        }))}
                        onChange={harness => {
                          if (agents.some(({ id }) => id === harness))
                            changeEntry(index, {
                              settings: {
                                ...entry.settings,
                                harness,
                                model: "",
                                effort: ""
                              }
                            });
                          else
                            setError(
                              "Only Claude Code and Codex can be bound to an account."
                            );
                        }}
                      />
                      <Choice
                        label="Permission"
                        value={entry.settings.permission}
                        options={(
                          harnesses.find(
                            ({ id }) => id === entry.settings.harness
                          )?.permissions ?? ["supervised" as const]
                        ).map(permission => ({
                          value: permission,
                          label: PERMISSIONS[permission],
                          description:
                            permission === "supervised"
                              ? "The list waits while it asks"
                              : undefined
                        }))}
                        onChange={permission =>
                          changeEntry(index, {
                            settings: {
                              ...entry.settings,
                              permission: permission as Permission
                            }
                          })
                        }
                      />
                      <TextInput
                        label="Model"
                        value={entry.settings.model}
                        placeholder="A model by name, not mindctl-auto"
                        onChange={model =>
                          changeEntry(index, {
                            settings: { ...entry.settings, model: model.trim() }
                          })
                        }
                      />
                    </XStack>
                    {draft.targets.length > 1 && (
                      <XStack
                        gap="$xl"
                        flexWrap="wrap"
                        alignItems="center"
                        role="group"
                        aria-label={`Accounts for ${label}`}>
                        <BodyText size="sm">Runs for</BodyText>
                        <Small
                          pressed={!entry.targets?.length}
                          onPress={() =>
                            changeEntry(index, { targets: undefined })
                          }>
                          All accounts
                        </Small>
                        {draft.targets.map(({ provider, id }) => (
                          <Small
                            key={accountKey({ provider, id })}
                            pressed={chosen(
                              { provider, id },
                              entry.targets ?? []
                            )}
                            onPress={() =>
                              changeEntry(index, {
                                targets: chosen(
                                  { provider, id },
                                  entry.targets ?? []
                                )
                                  ? entry.targets!.filter(
                                      ref =>
                                        accountKey(ref) !==
                                        accountKey({ provider, id })
                                    )
                                  : [...(entry.targets ?? []), { provider, id }]
                              })
                            }>
                            {accountKey({ provider, id })}
                          </Small>
                        ))}
                      </XStack>
                    )}
                  </YStack>
                </div>
              );
            })}
            <Small
              onPress={() =>
                change({
                  automations: [
                    ...draft.automations,
                    {
                      ...blank(draft.automations.at(-1)?.projectId),
                      settings: draft.automations.at(-1)!.settings
                    }
                  ]
                })
              }>
              Add an automation
            </Small>
          </YStack>

          <BodyText size="sm" role="status">
            {draft.targets.length > 0
              ? describeUsageTask(draft)
              : "Choose an account to see how often this runs."}
          </BodyText>
          {preview && (
            <YStack gap="$xl" role="region" aria-label="Check result">
              <Checks checks={preview.checks} />
              <BodyText size="sm">
                {preview.order.length > 0
                  ? `Now this would start, as long as the conditions hold after each: ${preview.order
                      .map(
                        ({ name, account }) =>
                          `${name} (${accountKey(account)})`
                      )
                      .join(", ")}.`
                  : "Now this would start nothing."}
              </BodyText>
            </YStack>
          )}
          <ErrorAlert>{error}</ErrorAlert>
        </YStack>
      </ScrollView>
      <XStack gap="$xl">
        <Small
          onPress={() =>
            void submit(async () =>
              setPreview(await client.previewUsageTask(draft))
            )
          }>
          Check now
        </Small>
        <Button
          variant="primary"
          size="sm"
          flexGrow={0}
          onPress={() =>
            void submit(async () => {
              await client.saveUsageTask(draft);
              onClose();
            })
          }>
          <Button.Text>{task ? "Save" : "Add usage task"}</Button.Text>
        </Button>
      </XStack>
    </Dialog>
  );
}
