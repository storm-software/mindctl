// The agent threads of this router's machine and of those that joined it.
import { XStack, YStack } from "@tamagui/stacks";
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from "react";
import {
  fromAgentSettings,
  harnessId,
  mergeHarnesses,
  planSteps,
  safeLink,
  toAgents,
  toAgentSettings,
  toAnsweredBy,
  toCompletions,
  toFileChanges,
  toFileList,
  toTurns
} from "./agents";
import type {
  AgentThread,
  AgentThreadFileChange,
  AgentThreadMessage,
  AgentThreadTurn
} from "./components/ui/agent-threads";
import { AgentThreads } from "./components/ui/agent-threads";
import { BodyText } from "./components/ui/body-text";
import { Button } from "./components/ui/button";
import { Bell } from "./components/ui/icons/icons/Bell";
import { ClipboardCheck } from "./components/ui/icons/icons/ClipboardCheck";
import { Clock } from "./components/ui/icons/icons/Clock";
import { Folder } from "./components/ui/icons/icons/Folder";
import { Refresh } from "./components/ui/icons/icons/Refresh";
import { Search } from "./components/ui/icons/icons/Search";
import { MarkdownPreview } from "./components/ui/markdown-editor";
import { Queue } from "./components/ui/queue";
import { Spinner } from "./components/ui/spinner";
import { toast } from "./components/ui/toast";
import type {
  Attachment,
  ControlClient,
  ControlState,
  GitStatus,
  Item,
  Thread
} from "./control";
import {
  createControlClient,
  emptyState,
  HANDOFF,
  isUsageTask,
  KEEP_WARM,
  LOCAL,
  SCHEDULE_TEMPLATES,
  threadNews
} from "./control";
import type { ManagementClient } from "./management";
import { RequestError, Unauthorized } from "./management";
import { Projects, SearchMessages } from "./Projects";
import { isSecret, toApproval } from "./Requests";
import type { ThreadDialog } from "./ThreadBar";
import { ThreadBar, ThreadDialogs, threadOptions } from "./ThreadBar";
import { Entries } from "./Transcript";
import { attempt, Confirm, Dialog, ErrorAlert, TextForm, useLoad } from "./ui";
import { UsageTasks } from "./UsageTasks";

// Only who opens an agent's terminal loads the emulator.
const HarnessTerminal = lazy(async () => import("./HarnessTerminal"));

const openThread = (id = "", device = LOCAL) => {
  location.hash = ["threads", id, device === LOCAL ? "" : device]
    .filter(Boolean)
    .map(encodeURIComponent)
    .join("/");
};

const toAttachments = (message: AgentThreadMessage): Attachment[] =>
  message.files.map(file => ({
    name: file.filename ?? "file",
    type: file.mediaType,
    url: file.url
  }));

const NO_ITEMS: Item[] = [];

export default function Threads({
  api,
  threadId,
  deviceId
}: {
  api: ManagementClient;
  threadId: string;
  /** The machine of the thread; empty for the router's own. */
  deviceId: string;
}) {
  const on = deviceId || LOCAL;
  const clientFor = useMemo(() => {
    const clients = new Map<string, ControlClient>();
    return (device: string) => {
      const client = clients.get(device) ?? createControlClient(api, device);
      clients.set(device, client);
      return client;
    };
  }, [api]);
  const [state, setState] = useState<ControlState | null>(null);
  const [connected, setConnected] = useState(true);
  const [error, setError] = useState("");
  const [dialog, setDialog] = useState<
    "projects" | "add" | "search" | "usage" | null
  >(null);
  const [asking, setAsking] = useState<{
    thread: string;
    dialog: ThreadDialog;
  } | null>(null);
  // A new key closes the component's own panes, which would hide the thread.
  const [opened, setOpened] = useState(0);
  const [requesting, setRequesting] = useState<Thread | null>(null);
  const [discarding, setDiscarding] = useState<{
    thread: AgentThread;
    reason: string;
  } | null>(null);
  // Answers to some of a request's questions; it takes them all at once.
  const [answers, setAnswers] = useState<
    Record<string, Record<string, string[]>>
  >({});
  // Threads that were just made, until the event stream has them.
  const made = useRef(new Map<string, string>());

  const online = (state?.devices ?? [])
    .filter(({ status }) => status === "online")
    .map(({ id }) => id)
    .join();
  const refresh = useRef(false);
  const { data: harnesses, reload } = useLoad(
    async () => {
      const again = refresh.current;
      refresh.current = false;
      const lists = await Promise.all(
        online
          .split(",")
          .filter(Boolean)
          .map(async device => {
            try {
              return await clientFor(device).harnesses(again);
            } catch (failed) {
              if (device === LOCAL) throw failed;
              return []; // It went away; the list loads again without it.
            }
          })
      );
      return online ? mergeHarnesses(lists) : undefined;
    },
    "Could not look for agents",
    [clientFor, online]
  );

  useEffect(() => {
    const abort = new AbortController();
    // The lists stay while another thread's transcript loads.
    setState(
      old =>
        old && {
          ...old,
          machines: Object.fromEntries(
            Object.entries(old.machines).map(([id, machine]) => [
              id,
              { ...machine, items: [], terminal: [], tty: undefined }
            ])
          )
        }
    );
    clientFor(LOCAL)
      .follow(
        threadId,
        on,
        abort.signal,
        update => setState(old => update(old ?? emptyState)),
        setConnected
      )
      .catch((failed: Error) => {
        if (failed instanceof Unauthorized) return;
        if (threadId && failed instanceof RequestError) {
          toast.error("That thread no longer exists.");
          openThread();
        } else setError(failed.message);
      });
    return () => abort.abort();
  }, [clientFor, threadId, on]);

  const everyThread = Object.values(state?.machines ?? {}).flatMap(
    ({ threads }) => threads
  );
  const waiting = everyThread.filter(
    ({ status }) => status === "waiting"
  ).length;
  // Tells someone who looks at another tab that a thread stopped for them.
  const [mayNotify, setMayNotify] = useState(
    typeof Notification === "undefined" ? "denied" : Notification.permission
  );
  const seen = useRef<Thread[]>([]);
  useEffect(() => {
    if (mayNotify === "granted" && document.hidden)
      for (const { id, title, body } of threadNews(seen.current, everyThread))
        new Notification(title, { body, tag: id });
    seen.current = everyThread;
  });
  useEffect(() => {
    const title = document.title;
    if (waiting) document.title = `(${waiting}) ${title}`;
    return () => {
      document.title = title;
    };
  }, [waiting]);

  const machine = state?.machines[on];
  const open = machine?.threads.find(({ id }) => id === threadId);
  const items = machine?.items ?? NO_ITEMS;
  const work = useWork(
    clientFor(on),
    open?.cwd ? open : undefined,
    items,
    machine?.terminal.filter(({ exitCode }) => exitCode !== undefined).length ??
      0
  );
  const turns = useMemo(() => toTurns(items), [items]);

  if (error) return <ErrorAlert>{error}</ErrorAlert>;
  if (!state || !harnesses) return <Spinner />;

  const machines = Object.entries(state.machines);
  const homes = new Map(
    machines.flatMap(([device, { projects, threads, schedules }]) =>
      [...projects, ...threads, ...schedules].map(({ id }) => [id, device])
    )
  );
  /** The machine that has a thread, project or scheduled task. */
  const homeOf = (id: string) => homes.get(id) ?? made.current.get(id) ?? LOCAL;
  const at = ({ id }: { id: string }) => clientFor(homeOf(id));
  const stored = ({ id }: { id: string }) =>
    machines
      .flatMap(([, { threads }]) => threads)
      .find(thread => thread.id === id);
  const go = (id: string | null) =>
    id ? openThread(id, homeOf(id)) : openThread();
  /** Opens a thread from one of the dialogs here. */
  const show = (id: string) => {
    setDialog(null);
    setOpened(opened + 1);
    go(id);
  };

  const installed = harnesses.filter(harness => harness.installed);

  const toThread = (thread: Thread): AgentThread => {
    const client = at(thread);
    const { usage } = thread;
    const isOpen = thread === open;
    const plan = thread.requests.find(({ kind }) => kind === "plan");
    const agent =
      harnesses.find(({ id }) => id === thread.harness)?.name ?? thread.harness;
    const number = /\/(\d+)\/?$/.exec(thread.pullRequest ?? "")?.[1];
    const status = isOpen ? work.git : undefined;
    return {
      id: thread.id,
      title: `${thread.parent ? "↳ " : ""}${thread.source ? "Terminal · " : ""}${thread.title || "New thread"}`,
      projectId: thread.projectId,
      settings: toAgentSettings(thread),
      status:
        thread.status !== "idle" ? "working" : thread.error ? "failed" : "idle",
      updatedAt: thread.updatedAt,
      worktree: thread.worktree,
      pinned: thread.pinned,
      settled: thread.settled,
      archived: thread.archived,
      snoozedUntil: thread.snoozedUntil,
      git:
        status || thread.branch
          ? {
              branch: status?.branch ?? thread.branch!,
              base: thread.base,
              changes: status && work.changes,
              uncommitted: Boolean(status?.changed),
              unpushed: status?.ahead,
              pullRequest: safeLink(thread.pullRequest)
                ? { number: Number(number ?? 0), url: thread.pullRequest! }
                : undefined
            }
          : undefined,
      turns: isOpen
        ? turns.map(
            ({ message, activity, reply, changes, duration }, index) => {
              const last = index === turns.length - 1;
              const busy = last && thread.status !== "idle";
              const text = reply
                .filter(({ kind }) => kind === "assistant")
                .map(entry => entry.text)
                .join("\n\n");
              return {
                id: message.id,
                prompt: message.text ?? "",
                // The router keeps the files and sends only their names.
                files: message.files?.length
                  ? [
                      {
                        type: "file",
                        url: "",
                        mediaType: "",
                        filename: message.files
                          .map(({ name }) => name)
                          .join(", ")
                      }
                    ]
                  : undefined,
                sentAt: message.createdAt,
                settings: message.harness
                  ? toAnsweredBy(message.harness, message.model)
                  : undefined,
                duration: busy ? undefined : duration,
                activity:
                  activity.length > 0 || (busy && thread.todos.length > 0) ? (
                    <>
                      <Entries items={activity} all={items} />
                      {last && thread.todos.length > 0 && (
                        <Queue todos={thread.todos} isStreaming={busy} />
                      )}
                    </>
                  ) : undefined,
                responseText: text || undefined,
                response:
                  reply.length > 0 ? (
                    <YStack gap="$2xl">
                      <Entries items={reply} all={items} />
                      {!busy && text && message.text === HANDOFF && (
                        <Button
                          variant="primary"
                          size="sm"
                          flexGrow={0}
                          alignSelf="flex-start"
                          onPress={() =>
                            // Forked before its first message, a thread has
                            // the same folder and settings, and no history.
                            void attempt(() =>
                              continueCopy(
                                thread,
                                { text, files: [] },
                                turns[0]!.message.id
                              )
                            )
                          }>
                          <Button.Text>Continue in a new thread</Button.Text>
                        </Button>
                      )}
                      {last && !busy && reply.at(-1)?.kind === "plan" && (
                        <Button
                          variant="primary"
                          size="sm"
                          flexGrow={0}
                          alignSelf="flex-start"
                          onPress={() => void attempt(() => implement(thread))}>
                          <Button.Text>Implement this plan</Button.Text>
                        </Button>
                      )}
                    </YStack>
                  ) : undefined,
                // Older turns get theirs from onLoadChanges.
                changes:
                  changes &&
                  (work.patches[changes.id] ??
                    (index >= turns.length - MAX_PATCHES
                      ? toFileList(changes)
                      : undefined)),
                hasChanges: Boolean(changes?.changed?.length)
              } satisfies AgentThreadTurn;
            }
          )
        : [],
      approvals: thread.requests
        .filter(request => request.kind === "approval" || isSecret(request))
        .map(request => toApproval(client, thread.id, agent, request)),
      questions: thread.requests
        .filter(request => request.kind === "question" && !isSecret(request))
        .flatMap(request =>
          (request.questions ?? [])
            .filter(({ id }) => !answers[request.id]?.[id])
            .map(question => ({
              id: question.id,
              question: question.text,
              options: question.options ?? undefined,
              multiple: question.multi
            }))
        ),
      plan: plan && {
        id: plan.id,
        title: plan.title,
        steps: planSteps(plan.detail ?? ""),
        details: <MarkdownPreview source={plan.detail ?? ""} />
      },
      queue: thread.queue.map(({ id, text, files }) => ({
        id,
        text,
        // Only whether there are any matters: they stay with the router.
        files: files?.map(({ name, type }) => ({
          type: "file",
          url: "",
          mediaType: type,
          filename: name
        }))
      })),
      // Neither is known until the agent reports it.
      context:
        usage.contextWindow > 0 && usage.contextTokens > 0
          ? {
              usedTokens: usage.contextTokens,
              maxTokens: usage.contextWindow,
              usage: {
                inputTokens: usage.inputTokens,
                outputTokens: usage.outputTokens,
                cachedInputTokens: usage.cachedTokens
              },
              cost: usage.costUsd || undefined
            }
          : undefined,
      cache: usage.cacheExpiresAt
        ? { expiresAt: usage.cacheExpiresAt, rewarmCost: usage.rewarmUsd }
        : undefined,
      terminal:
        isOpen && !thread.source
          ? machine?.terminal.map(
              ({ id, command, output, line, exitCode }) => ({
                id,
                command,
                output: output + line,
                exitCode
              })
            )
          : undefined
    };
  };

  const implement = async (thread: Thread) => {
    const { harness, model, effort, permission } = thread;
    await at(thread).updateThread(thread.id, {
      settings: { harness, model, effort, permission, plan: false }
    });
    await at(thread).send(thread.id, "Implement the plan.", [], false);
  };
  /**
   * Sends a message to a copy of a thread, and opens that. The copy ends
   * before a message, if one is given.
   */
  const continueCopy = async (
    thread: { id: string },
    message: AgentThreadMessage,
    before?: string
  ) => {
    const client = at(thread);
    const { id } = await client.fork(thread.id, before);
    made.current.set(id, homeOf(thread.id));
    try {
      await client.send(id, message.text, toAttachments(message), false);
    } catch (failed) {
      // The message stays in the composer, so the copy is of no use.
      await client.deleteThread(id, true).catch(() => {});
      throw failed;
    }
    go(id);
  };
  /** Answers a question, or skips it with no answers. */
  const answer = async (
    { id }: AgentThread,
    question: string,
    given: string[]
  ) => {
    const thread = stored({ id });
    const request = thread?.requests.find(
      entry =>
        !answers[entry.id]?.[question] &&
        entry.questions?.some(asked => asked.id === question)
    );
    if (!thread || !request) return;
    const all = { ...answers[request.id], [question]: given };
    if (request.questions?.every(({ id }) => all[id])) {
      await at(thread).answer(thread.id, request.id, "accept", {
        answers: all
      });
    }
    setAnswers(old => ({ ...old, [request.id]: all }));
  };
  const remove = async (thread: { id: string }, force: boolean) => {
    await at(thread).deleteThread(thread.id, force);
    if (thread.id === threadId) openThread();
  };
  const refreshAgents = async () => {
    refresh.current = true;
    await reload();
  };

  const asked = asking && stored({ id: asking.thread });
  const failedSchedules = machines
    .flatMap(([, { schedules }]) => schedules)
    .filter(schedule => schedule.error);
  const command = async () => {
    const { code } = await clientFor(LOCAL).pair();
    const { origin } = new URL(api.router || "/", location.href);
    return `mindctl relay join ${origin} ${code}`;
  };

  return (
    <YStack gap="$2xl" height="calc(100dvh - 140px)" minHeight={520}>
      {!connected && (
        <BodyText size="sm" role="status">
          Connection lost. Reconnecting…
        </BodyText>
      )}
      {harnesses.length === 0 && (
        <XStack gap="$2xl" alignItems="center" flexWrap="wrap">
          <BodyText size="sm" role="status">
            Install and sign in to Claude Code, Codex, Cursor or OpenCode on the
            machine that runs mindctl.
          </BodyText>
          <Button
            variant="quaternary"
            size="sm"
            flexGrow={0}
            onPress={() => void refreshAgents()}>
            <Button.Icon>
              <Refresh />
            </Button.Icon>
            <Button.Text>Check again</Button.Text>
          </Button>
        </XStack>
      )}
      {open && (
        <ThreadBar
          key={open.id}
          client={clientFor(on)}
          thread={open}
          git={work.git}
        />
      )}
      {failedSchedules.map(({ id, name, error: reason }) => (
        <ErrorAlert key={id}>{`"${name}" did not start: ${reason}`}</ErrorAlert>
      ))}
      {open?.error &&
        !items.some(
          ({ kind, text }) => kind === "error" && text === open.error
        ) && <ErrorAlert>{open.error}</ErrorAlert>}

      <AgentThreads
        key={opened}
        flex={1}
        minHeight={0}
        threads={machines.flatMap(([, { threads }]) => threads.map(toThread))}
        storageKey="mindctl.threads"
        agents={toAgents(harnesses, open)}
        projects={machines.flatMap(([deviceId, { projects }]) =>
          projects.map(project => ({ ...project, deviceId }))
        )}
        thread={threadId || null}
        onThreadChange={go}
        onAddProject={() => setDialog("add")}
        onListBranches={project => at(project).branches(project.id)}
        onComplete={async ({ trigger, query, agent, projectId, thread }) => {
          if (!projectId) return [];
          const client = clientFor(homeOf(projectId));
          if (trigger !== "@")
            return toCompletions(
              await client.commands(projectId, harnessId(agent)),
              { trigger, query }
            );
          const files = await (thread
            ? client.files("threads", thread.id, query)
            : client.files("projects", projectId, query));
          return files.map(value => ({ value }));
        }}
        onCreateThread={async ({
          projectId,
          worktree,
          base,
          members,
          settings,
          message
        }) => {
          if (!projectId) throw new Error("Add a project first.");
          const device = homeOf(projectId);
          const client = clientFor(device);
          const { id } = await client.createThread({
            ...fromAgentSettings(settings, harnesses),
            projectId,
            worktree,
            base: base ?? "",
            members
          });
          made.current.set(id, device);
          try {
            await client.send(id, message.text, toAttachments(message), false);
          } catch (failed) {
            // The message stays in the composer; an empty thread would not
            // help, and it is new, so nothing is lost with it.
            await client.deleteThread(id, true).catch(() => {});
            throw failed;
          }
          return id;
        }}
        onSend={async (thread, message, delivery) => {
          if (stored(thread)?.source) return continueCopy(thread, message);
          const files = toAttachments(message);
          const plan = stored(thread)?.requests.find(
            ({ kind }) => kind === "plan"
          );
          if (!plan)
            return at(thread).send(
              thread.id,
              message.text,
              files,
              delivery === "steer"
            );
          // The agent waits for a review, and this message is it.
          if (files.length)
            throw new Error("Changes to a plan cannot have files.");
          return at(thread).answer(thread.id, plan.id, "decline", {
            message: message.text
          });
        }}
        onStop={thread => at(thread).interrupt(thread.id)}
        onKeepWarm={thread => at(thread).send(thread.id, KEEP_WARM, [], false)}
        onCompact={thread => at(thread).send(thread.id, "/compact", [], false)}
        onHandoff={thread => at(thread).send(thread.id, HANDOFF, [], false)}
        onRetry={(thread, turn) => at(thread).retry(thread.id, turn.id)}
        onEdit={(thread, turn, prompt) =>
          at(thread).retry(thread.id, turn.id, prompt)
        }
        onQueuedSteer={(thread, { id }) =>
          at(thread).queue(thread.id, "send", id)
        }
        onQueuedEdit={(thread, { id }, text) =>
          at(thread).queue(thread.id, "edit", id, text)
        }
        onQueuedRemove={(thread, { id }) =>
          at(thread).queue(thread.id, "remove", id)
        }
        onSettingsChange={(thread, settings) =>
          at(thread).updateThread(thread.id, {
            settings: fromAgentSettings(settings, harnesses)
          })
        }
        onApprovalDecision={(thread, { id }, approved) => {
          const request = stored(thread)?.requests.find(
            entry => entry.id === id
          );
          if (approved && request && isSecret(request))
            throw new Error("Type the answer, then press Send answer.");
          return at(thread).answer(
            thread.id,
            id,
            approved ? "accept" : "decline"
          );
        }}
        onQuestionAnswer={(thread, { id }, given) => answer(thread, id, given)}
        onQuestionSkip={(thread, { id }) => answer(thread, id, [])}
        onPlanDecision={(thread, { id }, approved) =>
          at(thread).answer(thread.id, id, approved ? "accept" : "decline")
        }
        onLoadChanges={(_, turn) => {
          const item = turns.find(({ message }) => message.id === turn.id);
          return item?.changes && work.load(item.changes);
        }}
        onCommit={(thread, title) =>
          at(thread).runGit(thread.id, "commit", { title }).then(work.reload)
        }
        onPush={thread =>
          at(thread).runGit(thread.id, "push").then(work.reload)
        }
        onCreatePullRequest={thread => setRequesting(stored(thread) ?? null)}
        onRewind={async (thread, turn, { files }) => {
          const message = await at(thread).rewind(thread.id, turn.id, files);
          // The component attaches the turn's files again once this resolves,
          // and only now is there more of them than their names.
          turn.files = message.files?.flatMap(({ name, type, url }) =>
            url ? [{ type: "file", url, mediaType: type, filename: name }] : []
          );
        }}
        onFork={async (thread, turn) => {
          // The router cuts before a message: the one after this turn.
          const next = turn
            ? turns[
                turns.findIndex(({ message }) => message.id === turn.id) + 1
              ]
            : undefined;
          const { id } = await at(thread).fork(thread.id, next?.message.id);
          made.current.set(id, homeOf(thread.id));
          return id;
        }}
        onPinnedChange={(thread, pinned) =>
          at(thread).updateThread(thread.id, { pinned })
        }
        onSettledChange={(thread, settled) =>
          at(thread).updateThread(thread.id, { settled })
        }
        onSnooze={(thread, until) =>
          at(thread).updateThread(thread.id, {
            snooze: until?.toISOString() ?? "0001-01-01T00:00:00Z"
          })
        }
        onArchivedChange={(thread, archived) =>
          at(thread).updateThread(thread.id, { archived })
        }
        onDelete={async thread => {
          try {
            await remove(thread, false);
          } catch (failed) {
            // The component's question did not mention the worktree.
            if (!thread.worktree || !(failed instanceof RequestError))
              throw failed;
            setDiscarding({ thread, reason: failed.message });
          }
        }}
        onTerminalInput={(thread, data) => at(thread).terminal(thread.id, data)}
        renderTerminal={({ id }) => {
          const interactive =
            open?.id === id &&
            open.cwd &&
            harnesses.some(
              harness => harness.id === open.harness && harness.interactive
            );
          return interactive ? (
            <Suspense fallback={<Spinner />}>
              <HarnessTerminal
                key={id}
                client={at(open)}
                thread={open}
                tty={machine?.tty}
                onCopy={async () => {
                  const copy = await at(open).fork(id);
                  made.current.set(copy.id, homeOf(id));
                  go(copy.id);
                }}
              />
            </Suspense>
          ) : null;
        }}
        headerToggles={() =>
          open && !open.source && work.git
            ? [
                {
                  id: "review",
                  label: "Add review notes",
                  icon: <ClipboardCheck />,
                  onPress: () =>
                    setAsking({ thread: open.id, dialog: "review" })
                }
              ]
            : []
        }
        menuOptions={({ id }) => {
          const thread = stored({ id });
          return thread
            ? threadOptions({
                client: at(thread),
                thread,
                agents: installed,
                git: thread === open ? work.git : undefined,
                onOpen: dialog => setAsking({ thread: id, dialog })
              })
            : [];
        }}
        sidebarButtons={[
          {
            id: "projects",
            label: "Projects",
            icon: <Folder />,
            onPress: () => setDialog("projects")
          },
          {
            id: "search",
            label: "Search messages",
            icon: <Search />,
            onPress: () => setDialog("search")
          },
          {
            id: "usage",
            label: "Usage tasks",
            icon: <Clock />,
            onPress: () => setDialog("usage")
          },
          ...(mayNotify === "default"
            ? [
                {
                  id: "notify",
                  label: "Notify me",
                  icon: <Bell />,
                  onPress: async () =>
                    setMayNotify(await Notification.requestPermission())
                }
              ]
            : [])
        ]}
        scheduleTemplates={SCHEDULE_TEMPLATES}
        schedules={machines.flatMap(([, { schedules }]) =>
          // The component would drop the conditions of the others.
          schedules
            .filter(schedule => !isUsageTask(schedule))
            .map(schedule => ({
              ...schedule,
              settings: toAgentSettings(schedule.settings)
            }))
        )}
        onScheduleSave={async ({ id, settings, ...schedule }) => {
          if (!schedule.projectId) throw new Error("Add a project first.");
          const target = homeOf(schedule.projectId);
          const old = machines
            .flatMap(([, { schedules }]) => schedules)
            .find(entry => entry.id === id);
          const moved = old && homeOf(old.id) !== target;
          await clientFor(target).saveSchedule({
            name: schedule.name,
            prompt: schedule.prompt,
            projectId: schedule.projectId,
            repeat: schedule.repeat,
            time: schedule.time,
            enabled: schedule.enabled,
            id: moved ? undefined : id,
            weekday: schedule.weekday ?? 0,
            zone: old?.zone ?? Intl.DateTimeFormat().resolvedOptions().timeZone,
            settings: fromAgentSettings(settings, harnesses)
          });
          if (moved) await at(old).deleteSchedule(old.id);
        }}
        onScheduleRun={async ({ id }) => {
          await at({ id }).runSchedule(id);
        }}
        onScheduleDelete={({ id }) => at({ id }).deleteSchedule(id)}
        devices={state.devices}
        onDeviceConnectedChange={({ id }, value) =>
          clientFor(LOCAL).updateDevice(id, { connected: value })
        }
        onPairDevice={command}
        {...(open?.source && READ_ONLY)}
        {...(open?.source && !open.cwd && { onSend: undefined })}
      />

      {(dialog === "projects" || dialog === "add") && (
        <Projects
          state={state}
          clientFor={clientFor}
          router={new URL(api.router || "/", location.href).origin}
          adding={dialog === "add"}
          onClose={() => setDialog(null)}
        />
      )}
      {dialog === "search" && (
        <SearchMessages
          state={state}
          clientFor={clientFor}
          onOpen={show}
          onClose={() => setDialog(null)}
        />
      )}
      {dialog === "usage" && (
        <UsageTasks
          state={state}
          clientFor={clientFor}
          harnesses={harnesses}
          onOpen={show}
          onClose={() => setDialog(null)}
        />
      )}
      {asked && asking && (
        <ThreadDialogs
          client={at(asked)}
          thread={asked}
          agents={installed}
          git={asked === open ? work.git : undefined}
          open={asking.dialog}
          onGitChange={work.reload}
          onClose={() => setAsking(null)}
        />
      )}
      {discarding && (
        <Confirm
          title={`Delete the worktree of "${discarding.thread.title}" too?`}
          action="Delete everything"
          onClose={() => setDiscarding(null)}
          onConfirm={() => void attempt(() => remove(discarding.thread, true))}>
          {`It was not deleted: ${discarding.reason}. Deleting it anyway loses them for good.`}
        </Confirm>
      )}
      {requesting && (
        <Dialog
          title="Open a draft pull request"
          description="This pushes the branch, and refers to the linked issues."
          onClose={() => setRequesting(null)}>
          <TextForm
            label="Pull request title"
            initial={requesting.title}
            action="Open draft"
            onSubmit={async title => {
              await at(requesting).runGit(requesting.id, "pull-request", {
                title,
                draft: true
              });
              work.reload();
              setRequesting(null);
            }}
          />
        </Dialog>
      )}
    </YStack>
  );
}

const MAX_PATCHES = 20;

/** What the program that owns a conversation does itself, so it is not here. */
const READ_ONLY = {
  onStop: undefined,
  onSettingsChange: undefined,
  onCommit: undefined,
  onPush: undefined,
  onCreatePullRequest: undefined,
  onRewind: undefined,
  onRetry: undefined,
  onEdit: undefined,
  onTerminalInput: undefined
};

/** What a turn changed: only the file list once its checkpoint is gone. */
async function turnFiles(client: ControlClient, thread: string, item: Item) {
  try {
    return toFileChanges(await client.diff(thread, item.turn));
  } catch (failed) {
    if (failed instanceof RequestError && failed.status === 404)
      return toFileList(item);
    throw failed;
  }
}

/** The repository of the open thread, and the diffs of its latest turns. */
function useWork(
  client: ControlClient,
  thread: Thread | undefined,
  items: Item[],
  /** How many terminal commands ended; each may have changed files. */
  commands: number
) {
  const [git, setGit] = useState<GitStatus>();
  const [changes, setChanges] = useState<AgentThreadFileChange[]>();
  const [version, setVersion] = useState(0);
  // By the ID of the turn's "changes" item: a turn's diff never changes.
  const [patches, setPatches] = useState<
    Record<string, AgentThreadFileChange[]>
  >({});
  const id = thread?.id;

  useEffect(() => {
    setGit(undefined);
    setChanges(undefined);
  }, [client, id]);
  useEffect(() => {
    if (!id) return;
    let current = true;
    void attempt(async () => {
      const status = await client.git(id);
      const diff = status.repository
        ? toFileChanges(await client.diff(id, "branch"))
        : undefined;
      if (!current) return;
      setGit(status.repository ? status : undefined);
      setChanges(diff);
    });
    return () => {
      current = false;
    };
  }, [client, id, thread?.turn, thread?.status, commands, version]);

  // The latest turns' diffs load ahead, and an older one's when it is opened.
  const ahead = items
    .filter(({ kind }) => kind === "changes")
    .slice(-MAX_PATCHES)
    .filter(item => !patches[item.id]);
  const missing = ahead.map(item => item.id).join();
  useEffect(() => {
    if (!id || !missing) return;
    let current = true;
    void (async () => {
      const loaded: typeof patches = {};
      for (const item of ahead) {
        try {
          loaded[item.id] = await turnFiles(client, id, item);
        } catch {
          // Its file list stays without the patches.
        }
        // A newer turn takes over, but what has loaded is kept: turns that end
        // faster than diffs load would otherwise push it out of the latest.
        if (!current) break;
      }
      if (Object.keys(loaded).length > 0)
        setPatches(old => ({ ...old, ...loaded }));
    })();
    return () => {
      current = false;
    };
  }, [client, id, missing]);

  return {
    git,
    changes,
    patches,
    load: async (item: Item) => {
      if (!id) return;
      const files = await turnFiles(client, id, item);
      setPatches(old => ({ ...old, [item.id]: files }));
    },
    reload: () => setVersion(value => value + 1)
  };
}
