// What a thread has that the AgentThreads component has no place for, and what
// this app adds to its menu.
import { XStack } from "@tamagui/stacks";
import { safeLink } from "./agents";
import type { AgentThreadsMenuOption } from "./components/ui/agent-threads";
import { Button } from "./components/ui/button";
import { Close } from "./components/ui/icons/icons/Close";
import { Git } from "./components/ui/icons/icons/Git";
import { Link } from "./components/ui/icons/icons/Link";
import { Message } from "./components/ui/icons/icons/Message";
import { Network } from "./components/ui/icons/icons/Network";
import { Pencil } from "./components/ui/icons/icons/Pencil";
import { Power } from "./components/ui/icons/icons/Power";
import { Robot } from "./components/ui/icons/icons/Robot";
import { Upload } from "./components/ui/icons/icons/Upload";
import { Wrench } from "./components/ui/icons/icons/Wrench";
import type { ControlClient, GitStatus, Thread } from "./control";
import { pullSummary, SHIP, SHIP_EACH, SPLIT } from "./control";
import { Review } from "./Review";
import { attempt, Choice, Dialog, TextForm, useLoad } from "./ui";

/** The dialogs a thread's menu and header open. */
export type ThreadDialog = "rename" | "issue" | "branch" | "review" | "race";

/** The pull requests: one for each repository of a thread across several. */
const pullsOf = ({ pull, repos }: Thread) => [
  ...(pull ? [{ name: "", pull }] : []),
  ...(repos ?? []).flatMap(({ name, pull }) => (pull ? [{ name, pull }] : []))
];

/** This app's part of a thread's menu. */
export function threadOptions({
  client,
  thread,
  agents,
  git,
  onOpen
}: {
  client: ControlClient;
  thread: Thread;
  /** The agents another thread could run the same task with. */
  agents: { id: string; name: string }[];
  /** Only known for the open thread. */
  git?: GitStatus;
  onOpen: (dialog: ThreadDialog) => void;
}): AgentThreadsMenuOption[] {
  const { id } = thread;
  const pulls = pullsOf(thread);
  const options: (AgentThreadsMenuOption | false | undefined)[] = [
    {
      id: "rename",
      label: "Rename",
      icon: <Pencil />,
      onSelect: () => onOpen("rename")
    },
    {
      id: "issue",
      label: "Link an issue",
      icon: <Link />,
      onSelect: () => onOpen("issue")
    }
  ];
  // The rest acts on the agent or its files, which another program may own.
  if (!thread.source)
    options.push(
      // A worker cannot start workers.
      !thread.parent && {
        id: "split",
        label: "Split into workers",
        icon: <Network />,
        onSelect: () => client.send(id, SPLIT, [], false)
      },
      agents.length > 0 && {
        id: "race",
        label: "Try with another agent",
        icon: <Robot />,
        onSelect: () => onOpen("race")
      },
      git?.repository &&
        (git.changed > 0 || git.ahead > 0) && {
          id: "ship",
          label: "Ship with the agent",
          icon: <Upload />,
          onSelect: () =>
            client.send(id, thread.repos?.length ? SHIP_EACH : SHIP, [], false)
        },
      pulls.some(({ pull }) => pull.failed > 0) && {
        id: "checks",
        label: "Fix failing checks",
        icon: <Wrench />,
        onSelect: () => client.feedback(id, "checks")
      },
      pulls.some(({ pull }) => pull.state === "OPEN") && {
        id: "reviews",
        label: "Address review feedback",
        icon: <Message />,
        onSelect: () => client.feedback(id, "reviews")
      },
      git &&
        !thread.worktree && {
          id: "branch",
          label: "Switch branch",
          icon: <Git />,
          onSelect: () => onOpen("branch")
        },
      {
        id: "stop",
        label: "End agent session",
        icon: <Power />,
        onSelect: () => client.stop(id)
      }
    );
  return options.filter(option => !!option);
}

/** The open thread's issues, pull requests and paused queue, if it has any. */
export function ThreadBar({
  client,
  thread,
  git
}: {
  client: ControlClient;
  thread: Thread;
  git?: GitStatus;
}) {
  const { id, issues } = thread;
  // Asked again when a turn ends, since the agent may have pushed or opened
  // a pull request itself.
  const canPublish =
    git?.canOpenPullRequest ||
    Boolean(thread.pullRequest) ||
    thread.repos?.some(({ pullRequest }) => pullRequest);
  // The router keeps the answer on the thread, and asks again itself while
  // the pull request is open.
  useLoad(
    async () => (canPublish ? client.pullRequest(id) : undefined),
    "Could not read the pull request",
    [client, id, canPublish, thread.status, thread.pullRequest, git?.branch]
  );
  const pulls = pullsOf(thread).filter(({ pull }) => pull.state);
  const held = thread.paused && thread.queue.length > 0;
  if (issues.length === 0 && pulls.length === 0 && !held) return null;

  return (
    <XStack gap="$2xl" alignItems="center" flexWrap="wrap">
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
                client.updateThread(id, {
                  issues: issues
                    .map(({ url }) => url)
                    .filter(url => url !== issue.url)
                })
              )
            }>
            <Button.Icon>
              <Close />
            </Button.Icon>
          </Button>
        </XStack>
      ))}
      {pulls.map(({ name, pull }) => (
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
      ))}
      {held && (
        <Button
          size="sm"
          variant="primary"
          flexGrow={0}
          onPress={() => void attempt(() => client.queue(id, "resume"))}>
          <Button.Text>Resume queue</Button.Text>
        </Button>
      )}
    </XStack>
  );
}

/** One of the dialogs of a thread. */
export function ThreadDialogs({
  client,
  thread,
  agents,
  git,
  open,
  onGitChange,
  onClose
}: {
  client: ControlClient;
  thread: Thread;
  agents: { id: string; name: string }[];
  git?: GitStatus;
  open: ThreadDialog;
  onGitChange: () => void;
  onClose: () => void;
}) {
  const { id, issues } = thread;
  const runGit = async (action: "switch" | "branch", branch: string) => {
    await client.runGit(id, action, { branch });
    onGitChange();
    onClose();
  };

  return (
    <>
      {open === "race" && (
        <Dialog
          title="Try with another agent"
          description="Gives this thread's first message to another agent, in a new thread on a branch of its own, so you can compare the results."
          onClose={onClose}>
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
                    onClose();
                  })
                }>
                <Button.Text>{agent.name}</Button.Text>
              </Button>
            ))}
          </XStack>
        </Dialog>
      )}
      {open === "review" && (
        <Review client={client} thread={id} onClose={onClose} />
      )}
      {open === "rename" && (
        <Dialog title="Rename thread" onClose={onClose}>
          <TextForm
            label="Title"
            initial={thread.title}
            action="Rename"
            onSubmit={async title => {
              await client.updateThread(id, { title });
              onClose();
            }}
          />
        </Dialog>
      )}
      {open === "issue" && (
        <Dialog
          title="Link an issue"
          description="Issues you mention by URL are linked by themselves. A pull request refers to all of them."
          onClose={onClose}>
          <TextForm
            label="Issue URL"
            placeholder="https://github.com/acme/app/issues/12"
            action="Link"
            onSubmit={async url => {
              await client.updateThread(id, {
                issues: [...issues.map(issue => issue.url), url]
              });
              onClose();
            }}
          />
        </Dialog>
      )}
      {open === "branch" && git && (
        <Dialog title="Switch branch" onClose={onClose}>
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
