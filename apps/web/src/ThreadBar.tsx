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
import { attempt, Choice, Dialog, TextForm } from "./ui";

type Open = "rename" | "issue" | "branch" | null;

export function ThreadBar({
  client,
  thread,
  git,
  onGitChange
}: {
  client: ControlClient;
  thread: Thread;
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
  const items: Record<string, () => void> = {
    Rename: () => setOpen("rename"),
    "Link an issue": () => setOpen("issue"),
    ...(git &&
      !thread.worktree && { "Switch branch": () => setOpen("branch") }),
    "End agent session": () => void attempt(() => client.stop(id))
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
        <ContextMenu.Content width={240}>
          <ContextMenu.Content.ScrollView>
            {Object.keys(items).map(label => (
              <ContextMenu.Item key={label} aria-label={label} value={label}>
                <ContextMenu.Item.Text>{label}</ContextMenu.Item.Text>
              </ContextMenu.Item>
            ))}
          </ContextMenu.Content.ScrollView>
        </ContextMenu.Content>
      </ContextMenu>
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
