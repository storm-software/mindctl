"use client";

import { BodyText } from "../body-text";
import type { ButtonProps } from "../button";
import { Button } from "../button";
import {
  ClaudeCode,
  Code,
  Console,
  CursorAi,
  MapTrifold,
  OpenAI
} from "../icons";
import { ModelSelector } from "../model-selector";
import type { PromptInputMessage } from "../prompt-input";
import type { ViewProps } from "@tamagui/core";
import { Text, View } from "@tamagui/core";
import { useGetThemedIcon } from "@tamagui/helpers-tamagui";
import type { ReactNode } from "react";
import { createContext, Fragment, use, useState } from "react";
import type {
  AgentThreadsAgent,
  AgentThreadSettings,
  AgentThreadsPermission,
  AgentThreadsProps
} from "./types";
import { changeModel, getPermissions, PERMISSIONS } from "./utils";

/** A question before something that can't be undone. */
export interface ConfirmRequest {
  title: string;
  description: string;
  /** The confirm button's text, such as "Delete". */
  action: string;
  onConfirm: () => void | Promise<void>;
}

interface AgentThreadsContextValue {
  props: AgentThreadsProps;
  now: Date;
  /**
   * Runs a callback of the props, and shows the message of a rejected promise.
   * Resolves to whether it worked.
   */
  run: (action: () => unknown) => Promise<boolean>;
  confirm: (request: ConfirmRequest) => void;
  /** Opens a thread, or the new thread page with `null`. */
  open: (thread: string | null) => void;
  /**
   * Puts a message back in a thread's composer: its text after what is already
   * in it, and its files.
   */
  addToDraft: (
    thread: string,
    message: Pick<PromptInputMessage, "text"> & Partial<PromptInputMessage>
  ) => void;
  /** Forgets a thread's unsent text. */
  clearDraft: (thread: string) => void;
  /** The settings of the last new thread. */
  lastSettings?: Partial<AgentThreadSettings>;
  setLastSettings: (settings: AgentThreadSettings) => void;
}

const AgentThreadsContext = createContext<AgentThreadsContextValue | null>(
  null
);

export const AgentThreadsProvider = AgentThreadsContext;

export const useAgentThreads = () => {
  const context = use(AgentThreadsContext);
  if (!context) {
    throw new Error("AgentThreads parts must be used inside AgentThreads");
  }

  return context;
};

const KNOWN_AGENTS: Record<
  string,
  { name: string; icon: ReactNode; canSteer: boolean }
> = {
  "claude-code": { name: "Claude Code", icon: <ClaudeCode />, canSteer: true },
  codex: { name: "Codex", icon: <OpenAI />, canSteer: true },
  cursor: { name: "Cursor", icon: <CursorAi />, canSteer: false },
  opencode: { name: "OpenCode", icon: <Code />, canSteer: false }
};

/** An agent with the known agents' name, icon and steering filled in. */
export const resolveAgent = (
  agents: readonly AgentThreadsAgent[],
  id: string
) => {
  const known = KNOWN_AGENTS[id];
  const agent = agents.find(item => item.id === id);

  return {
    agent,
    name: agent?.name ?? known?.name ?? id,
    icon: agent?.icon ?? known?.icon ?? <Console />,
    canSteer: agent?.canSteer ?? known?.canSteer ?? false
  };
};

/** An icon at a size, in a color token. */
export const ThemedIcon = ({
  size = 16,
  color = "subtle",
  children
}: {
  size?: number;
  color?: string;
  children: ReactNode;
}) => {
  const getThemedIcon = useGetThemedIcon({ size, color: "currentColor" });

  return (
    // A View can't carry `color` in v3, so this Text passes it to the icon's
    // `currentColor`.
    <Text
      display="flex"
      flexShrink={0}
      color={color as never}
      aria-hidden={true}>
      {getThemedIcon(children)}
    </Text>
  );
};

/** A small ghost icon button with a tooltip. Its child is the icon. */
export const IconButton = ({
  label,
  children,
  ...props
}: ButtonProps & { label: string }) => (
  <Button
    variant="ghost"
    ghostOpacity={0.9}
    size="sm"
    circular={true}
    flexGrow={0}
    tooltip={label}
    aria-label={label}
    {...props}>
    <Button.Icon>{children}</Button.Icon>
  </Button>
);

/**
 * A small button that runs a callback of the props, and can't be pressed again
 * until it is done.
 */
export const ActionButton = ({
  onAction,
  icon,
  disabled,
  children,
  ...props
}: Omit<ButtonProps, "onPress" | "children"> & {
  onAction: () => unknown;
  icon?: ReactNode;
  children: string;
}) => {
  const { run } = useAgentThreads();
  const [pending, setPending] = useState(false);

  return (
    <Button
      variant="quaternary"
      size="sm"
      flexGrow={0}
      disabled={disabled || pending}
      {...props}
      onPress={async () => {
        setPending(true);
        await run(onAction);
        setPending(false);
      }}>
      {icon ? <Button.Icon>{icon}</Button.Icon> : null}
      <Button.Text>{children}</Button.Text>
    </Button>
  );
};

/** A bar along the top of a pane, over a hairline. */
export const PaneHeader = (props: ViewProps) => (
  <View
    flexDirection="row"
    alignItems="center"
    gap="lg"
    flexShrink={0}
    minHeight={56}
    paddingHorizontal="3xl"
    borderBottomWidth={1}
    borderBottomColor="hairline"
    {...props}
  />
);

/** A pane's title. */
export const PaneTitle = ({ children }: { children: string }) => (
  <BodyText
    render="h2"
    size="md"
    color="primary"
    fontWeight="600"
    numberOfLines={1}
    flex={1}
    minWidth={0}>
    {children}
  </BodyText>
);

/** "+12 −3", in words for screen readers. */
export const ChangeCount = ({
  additions,
  deletions
}: {
  additions: number;
  deletions: number;
}) => (
  <View
    flexDirection="row"
    gap="md"
    flexShrink={0}
    role="img"
    aria-label={`${additions} added, ${deletions} removed`}>
    <BodyText render="span" size="xs" theme="success" color="primary">
      +{additions}
    </BodyText>
    <BodyText render="span" size="xs" theme="danger" color="primary">
      −{deletions}
    </BodyText>
  </View>
);

/** The model, effort, permission and plan mode menus. */
export const SettingsMenus = ({
  settings,
  onChange,
  agents,
  disabled
}: {
  settings: AgentThreadSettings;
  /** Without it, the menus are disabled. */
  onChange?: (settings: AgentThreadSettings) => void;
  /** The agents to pick a model of. */
  agents: readonly AgentThreadsAgent[];
  disabled?: boolean;
}) => {
  const { agent, name, icon } = resolveAgent(agents, settings.agent);
  const model = agent?.models.find(item => item.id === settings.model);
  const modelName = model?.name ?? settings.model;
  const effort = agent?.efforts?.find(item => item.id === settings.effort);
  const isDisabled = disabled || !onChange;
  // Agents can offer the same model.
  const models = agents.flatMap(item =>
    item.models.map(option => ({
      key: `${item.id}:${option.id}`,
      agent: item,
      option
    }))
  );

  return (
    <>
      <ThemedIcon color="ink">{icon}</ThemedIcon>
      <ModelSelector
        size="sm"
        value={`${settings.agent}:${settings.model}`}
        onValueChange={value => {
          const next = models.find(item => item.key === value);
          if (next)
            onChange?.(changeModel(settings, next.agent, next.option.id));
        }}>
        <ModelSelector.Trigger
          disabled={isDisabled}
          aria-label={`Model: ${name}, ${modelName}`}>
          {modelName}
        </ModelSelector.Trigger>
        <ModelSelector.Content>
          {agents.map((item, index) => (
            <Fragment key={item.id}>
              {index > 0 ? <ModelSelector.Separator /> : null}
              <ModelSelector.Group heading={resolveAgent(agents, item.id).name}>
                {item.models.map(option => (
                  <ModelSelector.Item
                    key={option.id}
                    value={`${item.id}:${option.id}`}
                    description={option.description}>
                    {option.name}
                  </ModelSelector.Item>
                ))}
              </ModelSelector.Group>
            </Fragment>
          ))}
        </ModelSelector.Content>
      </ModelSelector>
      {agent?.efforts?.length ? (
        <ModelSelector
          size="sm"
          value={settings.effort}
          onValueChange={value => onChange?.({ ...settings, effort: value })}>
          <ModelSelector.Trigger label="Effort" disabled={isDisabled}>
            {effort?.name ?? "Default"}
          </ModelSelector.Trigger>
          <ModelSelector.Content>
            <ModelSelector.Group heading="Effort">
              {agent.efforts.map(option => (
                <ModelSelector.Item
                  key={option.id}
                  value={option.id}
                  description={option.description}>
                  {option.name}
                </ModelSelector.Item>
              ))}
            </ModelSelector.Group>
          </ModelSelector.Content>
        </ModelSelector>
      ) : null}
      <ModelSelector
        size="sm"
        value={settings.permission}
        onValueChange={value =>
          onChange?.({
            ...settings,
            permission: value as AgentThreadsPermission
          })
        }>
        <ModelSelector.Trigger
          disabled={isDisabled}
          aria-label={`Permissions: ${PERMISSIONS[settings.permission].name}`}>
          {PERMISSIONS[settings.permission].name}
        </ModelSelector.Trigger>
        <ModelSelector.Content>
          <ModelSelector.Group heading="Permissions">
            {getPermissions(agent).map(permission => (
              <ModelSelector.Item
                key={permission}
                value={permission}
                description={PERMISSIONS[permission].description}>
                {PERMISSIONS[permission].name}
              </ModelSelector.Item>
            ))}
          </ModelSelector.Group>
        </ModelSelector.Content>
      </ModelSelector>
      <Button
        variant={settings.plan ? "tertiary" : "ghost"}
        size="sm"
        flexGrow={0}
        disabled={isDisabled}
        aria-pressed={settings.plan}
        tooltip="Propose a plan before changing files"
        onPress={() => onChange?.({ ...settings, plan: !settings.plan })}>
        <Button.Icon>
          <MapTrifold />
        </Button.Icon>
        <Button.Text>Plan</Button.Text>
      </Button>
    </>
  );
};
