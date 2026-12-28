// What a thread has that the AgentThreads component has no place for.
import { XStack } from "@tamagui/stacks";
import { useState } from "react";
import { safeLink } from "./agents";
import { Button } from "./components/ui/button";
import { Context } from "./components/ui/context";
import { ContextMenu } from "./components/ui/context-menu";
import { Close } from "./components/ui/icons/icons/Close";
import { DotsHorizontal } from "./components/ui/icons/icons/DotsHorizontal";
import type { ControlClient, GitStatus, Thread } from "./control";
import { pullSummary, SHIP, SHIP_EACH, SPLIT } from "./control";
import { Review } from "./Review";
import { attempt, Choice, Dialog, TextForm, useLoad } from "./ui";

type Open = "rename" | "issue" | "branch" | "review" | "race" | null;

export function ThreadBar({
  client,
  thread,
  agents,
  git,
  onGitChange
}: {
  client: ControlClient;
  thread: Thread;
  /** The agents another thread could run the same task with. */
  agents: { id: string; name: string }[];
  git?: GitStatus;
  onGitChange: () => void;
}) {
  const { id, issues, usage } = thread;
  const [menu, setMenu] = useState(false);
  const [open, setOpen] = useState<Open>(null);
  const setIssues = (urls: string[]) =>
    client.updateThread(id, { issues: urls });
  const runGit = async (action: "switch" | "branch", branch: string) => {
    await client.runGit(id, action, { branch });
    onGitChange();
    setOpen(null);
  };
  // Asked again when a turn ends, since the agent may have pushed or opened
  // a pull request itself.
  const repos = thread.repos ?? [];
  const canPublish =
    git?.canOpenPullRequest ||
    Boolean(thread.pullRequest) ||
    repos.some(({ pullRequest }) => pullRequest);
  // The router keeps the answer on the thread, and asks again itself while
  // the pull request is open.
  useLoad(
    async () => (canPublish ? client.pullRequest(id) : undefined),
    "Could not read the pull request",
    [client, id, canPublish, thread.status, thread.pullRequest, git?.branch]
  );
  // One for each repository of a thread that works across several.
  const pulls = [
    ...(thread.pull ? [{ name: "", pull: thread.pull }] : []),
    ...repos.flatMap(({ name, pull }) => (pull ? [{ name, pull }] : []))
  ];
  const watching = pulls.some(({ pull }) => pull.state === "OPEN");
  // What acts on the agent or its files.
  const actions: Record<string, () => void> = {
    ...(git?.repository && { "Review changes": () => setOpen("review") }),
    // A worker cannot start workers.
    ...(!thread.parent && {
      "Split into workers": () =>
        void attempt(() => client.send(id, SPLIT, [], false))
    }),
    ...(agents.length > 0 && {
      "Try with another agent": () => setOpen("race")
    }),
    ...(git?.repository &&
      (git.changed > 0 || git.ahead > 0) && {
        "Ship with the agent": () =>
          void attempt(() =>
            client.send(id, repos.length > 0 ? SHIP_EACH : SHIP, [], false)
          )
      }),
    ...(pulls.some(({ pull }) => pull.failed > 0) && {
      "Fix failing checks": () =>
        void attempt(() => client.feedback(id, "checks"))
    }),
    ...(watching && {
      "Address review feedback": () =>
        void attempt(() => client.feedback(id, "reviews"))
    }),
    ...(git &&
      !thread.worktree && { "Switch branch": () => setOpen("branch") }),
    "End agent session": () => void attempt(() => client.stop(id))
  };
  const items: Record<string, () => void> = {
    Rename: () => setOpen("rename"),
    "Link an issue": () => setOpen("issue"),
    ...(!thread.source && actions)
  };

  return (
    <>
      {issues.map(issue => (
        <XStack
          key={issue.url}
          role="group"
          aria-label={`Issue ${issue.label}`}>
          <Button
            variant="outlined"
            size="sm"
            flexGrow={0}
            render="a"
            role="link"
            href={safeLink(issue.url)}
            target="_blank"
            rel="noreferrer">
            <Button.Text>{issue.label}</Button.Text>
          </Button>
          <Button
            aria-label={`Unlink ${issue.label}`}
            variant="ghost"
            size="sm"
            circular
            flexGrow={0}
            onPress={() =>
              void attempt(() =>
                setIssues(
                  issues.map(({ url }) => url).filter(url => url !== issue.url)
                )
              )
            }>
            <Button.Icon>
              <Close />
            </Button.Icon>
          </Button>
        </XStack>
      ))}
      {pulls.map(({ name, pull }) =>
        pull.state ? (
          <Button
            key={name}
            variant="outlined"
            size="sm"
            flexGrow={0}
            render="a"
            role="link"
            href={safeLink(pull.url)}
            target="_blank"
            rel="noreferrer">
            <Button.Text>
              Pull request{name && ` in ${name}`}: {pullSummary(pull)}
            </Button.Text>
          </Button>
        ) : null
      )}
      {thread.paused && thread.queue.length > 0 && (
        <Button
          size="sm"
          variant="primary"
          flexGrow={0}
          onPress={() => void attempt(() => client.queue(id, "resume"))}>
          <Button.Text>Resume queue</Button.Text>
        </Button>
      )}
      {usage.contextWindow > 0 && (
        <Context
          usedTokens={usage.contextTokens}
          maxTokens={usage.contextWindow}
          usage={{
            inputTokens: usage.inputTokens,
            outputTokens: usage.outputTokens,
            cachedInputTokens: usage.cachedTokens
          }}
          cost={usage.costUsd || undefined}
        />
      )}
      <ContextMenu
        open={menu}
        onOpenChange={setMenu}
        onValueChange={(value: string) => {
          setMenu(false);
          items[value]?.();
        }}>
        <ContextMenu.Trigger asChild={true}>
          <Button
            aria-label="More for this thread"
            variant="ghost"
            size="sm"
            circular
            flexGrow={0}>
            <Button.Icon>
              <DotsHorizontal />
            </Button.Icon>
          </Button>
        </ContextMenu.Trigger>
        <ContextMenu.Content width={300}>
          <ContextMenu.Content.ScrollView>
            {Object.keys(items).map(label => (
              <ContextMenu.Item key={label} aria-label={label} value={label}>
                <ContextMenu.Item.Text>{label}</ContextMenu.Item.Text>
              </ContextMenu.Item>
            ))}
          </ContextMenu.Content.ScrollView>
        </ContextMenu.Content>
      </ContextMenu>
      {open === "race" && (
        <Dialog
          title="Try with another agent"
          description="Gives this thread's first message to another agent, in a new thread on a branch of its own, so you can compare the results."
          onClose={() => setOpen(null)}>
          <XStack gap="$2xl" flexWrap="wrap">
            {agents.map(agent => (
              <Button
                key={agent.id}
                size="sm"
                variant="outlined"
                flexGrow={0}
                onPress={() =>
                  void attempt(async () => {
                    await client.race(id, agent.id);
                    setOpen(null);
                  })
                }>
                <Button.Text>{agent.name}</Button.Text>
              </Button>
            ))}
          </XStack>
        </Dialog>
      )}
      {open === "review" && (
        <Review client={client} thread={id} onClose={() => setOpen(null)} />
      )}
      {open === "rename" && (
        <Dialog title="Rename thread" onClose={() => setOpen(null)}>
          <TextForm
            label="Title"
            initial={thread.title}
            action="Rename"
            onSubmit={async title => {
              await client.updateThread(id, { title });
              setOpen(null);
            }}
          />
        </Dialog>
      )}
      {open === "issue" && (
        <Dialog
          title="Link an issue"
          description="Issues you mention by URL are linked by themselves. A pull request refers to all of them."
          onClose={() => setOpen(null)}>
          <TextForm
            label="Issue URL"
            placeholder="https://github.com/acme/app/issues/12"
            action="Link"
            onSubmit={async url => {
              await setIssues([...issues.map(issue => issue.url), url]);
              setOpen(null);
            }}
          />
        </Dialog>
      )}
      {open === "branch" && git && (
        <Dialog title="Switch branch" onClose={() => setOpen(null)}>
          <XStack>
            <Choice
              label="Branch"
              value={git.branch}
              options={git.branches.map(name => ({ value: name, label: name }))}
              onChange={branch => void attempt(() => runGit("switch", branch))}
            />
          </XStack>
          <TextForm
            label="New branch"
            placeholder="feat/my-change"
            action="Create"
            onSubmit={branch => runGit("branch", branch)}
          />
        </Dialog>
      )}
    </>
  );
}
