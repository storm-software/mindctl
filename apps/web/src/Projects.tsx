/* -------------------------------------------------------------------

                      🗲 Storm Software - Mindctl

 This code was released as part of the Mindctl project. Mindctl
 is maintained by Storm Software under the Apache-2.0 license, and is
 free for commercial and private use. For more information, please visit
 our licensing page at https://stormsoftware.com/licenses/projects/mindctl.

 Website:                  https://stormsoftware.com
 Repository:               https://github.com/storm-software/mindctl
 Documentation:            https://docs.stormsoftware.com/projects/mindctl
 Contact:                  https://stormsoftware.com/contact

 SPDX-License-Identifier:  Apache-2.0

 ------------------------------------------------------------------- */

// The dialogs for projects, machines and searching messages.
import { XStack, YStack } from "@tamagui/stacks";
import { useEffect, useState } from "react";
import { BodyText } from "./components/ui/body-text";
import { Button } from "./components/ui/button";
import { ContextMenu } from "./components/ui/context-menu";
import { DotsVertical } from "./components/ui/icons/icons/DotsVertical";
import { Folder } from "./components/ui/icons/icons/Folder";
import { Input } from "./components/ui/input";
import { NavigationSidebar } from "./components/ui/navigation-sidebar";
import { ScrollView } from "./components/ui/scroll-view";
import type { ControlClient, ControlState, Device, Thread } from "./control";
import { LOCAL, toolProblems } from "./control";
import {
  attempt,
  Choice,
  Confirm,
  Dialog,
  ErrorAlert,
  TextForm,
  useLoad
} from "./ui";

/** Something on one of the machines. */
interface Entry {
  key: string;
  name: string;
  detail: string;
  rename: (name: string) => Promise<unknown>;
  remove: () => Promise<unknown>;
  warning: string;
}

export function Projects({
  state,
  clientFor,
  router,
  adding,
  onClose
}: {
  state: ControlState;
  clientFor: (device: string) => ControlClient;
  /** The origin at which other machines may reach this router. */
  router: string;
  /** Whether it opens at the folder browser. */
  adding: boolean;
  onClose: () => void;
}) {
  const [add, setAdd] = useState(adding);
  const [server, setServer] = useState(false);
  const [device, setDevice] = useState(LOCAL);
  const [renaming, setRenaming] = useState<Entry | null>(null);
  const [removing, setRemoving] = useState<Entry | null>(null);
  const online = state.devices.filter(({ status }) => status === "online");
  const nameOf = (id: string) =>
    state.devices.find(entry => entry.id === id)?.name ?? id;
  const onlineIds = online.map(({ id }) => id).join();
  // A machine that runs an older mindctl cannot say, and shows no problems.
  const { data: problems = [] } = useLoad(
    async () =>
      (
        await Promise.all(
          online.map(async ({ id, name }) =>
            toolProblems(
              await clientFor(id)
                .tools()
                .catch(() => [])
            ).map(problem => `${name}: ${problem}`)
          )
        )
      ).flat(),
    "Could not check the machines",
    [onlineIds]
  );

  const projects = Object.entries(state.machines).flatMap(([id, machine]) =>
    machine.projects.map((project): Entry => ({
      key: project.id,
      name: project.name,
      detail:
        state.devices.length > 1
          ? `${nameOf(id)} · ${project.path}`
          : project.path,
      rename: async name => clientFor(id).renameProject(project.id, name),
      remove: async () => clientFor(id).deleteProject(project.id, true),
      warning:
        "Its threads, their transcripts, scheduled tasks and worktrees are deleted, with any uncommitted changes in those worktrees. The project folder itself stays."
    }))
  );
  const machines = state.devices
    .filter(({ relay }) => relay)
    .map((entry: Device): Entry => ({
      key: entry.id,
      name: entry.name,
      detail: entry.ssh ? `${entry.status} · ${entry.ssh}` : entry.status,
      rename: async name => clientFor(LOCAL).updateDevice(entry.id, { name }),
      remove: async () => clientFor(LOCAL).deleteDevice(entry.id),
      warning: entry.ssh
        ? "Mindctl on it leaves this router and its service is stopped. Its projects and threads stay on it."
        : "It can no longer connect, unless you pair it again. Its projects and threads stay on it."
    }));
  const list = (entries: Entry[]) =>
    entries.map(entry => (
      <XStack key={entry.key} alignItems="center" gap="$2xl">
        <YStack flex={1} minWidth={0}>
          <BodyText fontWeight="600">{entry.name}</BodyText>
          <BodyText size="sm" color="$subtle" numberOfLines={1}>
            {entry.detail}
          </BodyText>
        </YStack>
        <ContextMenu
          size="sm"
          placement="bottom-end"
          onValueChange={(value: string) =>
            value === "remove" ? setRemoving(entry) : setRenaming(entry)
          }>
          <ContextMenu.Trigger asChild={true}>
            <Button
              aria-label={`Options for ${entry.name}`}
              size="sm"
              variant="ghost"
              circular={true}
              flexGrow={0}
              flexShrink={0}>
              <Button.Icon>
                <DotsVertical />
              </Button.Icon>
            </Button>
          </ContextMenu.Trigger>
          <ContextMenu.Content>
            <ContextMenu.Item value="rename">
              <ContextMenu.Item.Text>Rename</ContextMenu.Item.Text>
            </ContextMenu.Item>
            <ContextMenu.Item value="remove" theme="danger">
              <ContextMenu.Item.Text>Remove</ContextMenu.Item.Text>
            </ContextMenu.Item>
          </ContextMenu.Content>
        </ContextMenu>
      </XStack>
    ));

  // Kept, so a project that arrives meanwhile does not replace the form.
  if (!add && projects.length === 0 && machines.length === 0) setAdd(true);

  if (removing)
    return (
      <Confirm
        title={`Remove ${removing.name}?`}
        action="Remove"
        onClose={() => setRemoving(null)}
        onConfirm={() => void attempt(removing.remove)}>
        {removing.warning}
      </Confirm>
    );
  if (server)
    return (
      <Dialog
        title="Add a server"
        description="Installs mindctl on the server over SSH, pairs it with this router and starts it there. This can take a minute. Agents then run on the server and publish with its own Git and GitHub logins."
        onClose={() => setServer(false)}>
        <TextForm
          label="SSH destination"
          placeholder="user@host"
          action="Add"
          onSubmit={async target => {
            await clientFor(LOCAL).addServer(target, router);
            setServer(false);
          }}
        />
        <BodyText size="sm" color="$subtle">
          The router signs in with its own SSH key or agent and never asks for a
          password. Everyone with management access here can then run commands
          on the server.
        </BodyText>
      </Dialog>
    );
  if (add)
    return (
      <Dialog
        title="Add a project"
        description="Pick a folder on the machine that runs the agents, or give a Git URL to clone there."
        onClose={onClose}>
        {online.length > 1 && (
          <XStack>
            <Choice
              label="Machine"
              value={device}
              options={online.map(({ id, name }) => ({
                value: id,
                label: name
              }))}
              onChange={setDevice}
            />
          </XStack>
        )}
        <FolderBrowser
          key={device}
          client={clientFor(device)}
          onAdded={onClose}
        />
      </Dialog>
    );
  if (renaming)
    return (
      <Dialog title="Rename" onClose={() => setRenaming(null)}>
        <TextForm
          label="Name"
          initial={renaming.name}
          action="Rename"
          onSubmit={async name => {
            await renaming.rename(name);
            setRenaming(null);
          }}
        />
      </Dialog>
    );
  return (
    <Dialog title="Projects" onClose={onClose}>
      <ScrollView width="100%" maxHeight={360}>
        <YStack gap="$2xl">
          {problems.map(problem => (
            <BodyText key={problem} size="sm" role="status">
              {problem}
            </BodyText>
          ))}
          {list(projects)}
          {machines.length > 0 && (
            <>
              <BodyText render="h3" fontWeight="600" marginTop="$2xl">
                Paired machines
              </BodyText>
              {list(machines)}
            </>
          )}
        </YStack>
      </ScrollView>
      <Button variant="primary" size="sm" onPress={() => setAdd(true)}>
        <Button.Text>Add a project</Button.Text>
      </Button>
      <Button variant="ghost" size="sm" onPress={() => setServer(true)}>
        <Button.Text>Add a server over SSH</Button.Text>
      </Button>
    </Dialog>
  );
}

/** Finds threads by what was said in them; the sidebar knows only titles. */
export function SearchMessages({
  state,
  clientFor,
  onOpen,
  onClose
}: {
  state: ControlState;
  clientFor: (device: string) => ControlClient;
  onOpen: (thread: string) => void;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  const [matches, setMatches] = useState<
    { thread: Thread; snippet: string }[] | null
  >(null);
  const online = state.devices
    .filter(({ status }) => status === "online")
    .map(({ id }) => id)
    .join();
  useEffect(() => {
    const text = query.trim();
    if (text.length < 2) return setMatches(null);
    let current = true;
    const search = async () => {
      const found = await Promise.all(
        online.split(",").map(async device =>
          (await clientFor(device).search(text)).flatMap(match => {
            const thread = state.machines[device]?.threads.find(
              ({ id }) => id === match.threadId
            );

            return thread ? [{ thread, snippet: match.snippet }] : [];
          })
        )
      );
      if (current) setMatches(found.flat());
    };
    const timer = setTimeout(() => void attempt(search), 250);

    return () => {
      current = false;
      clearTimeout(timer);
    };
    // Another thread's progress is no reason to search again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [clientFor, online, query]);

  return (
    <Dialog title="Search messages" onClose={onClose}>
      <Input>
        <Input.TextBox>
          <Input.TextBox.Value
            aria-label="Search messages"
            placeholder="Words from a message"
            autoFocus
            value={query}
            onChange={(event: CustomEvent<string>) => setQuery(event.detail)}
          />
        </Input.TextBox>
      </Input>
      <ScrollView maxHeight={420}>
        <YStack gap="$xl" aria-live="polite">
          {matches?.length === 0 && (
            <BodyText size="sm" color="$subtle">
              No messages found.
            </BodyText>
          )}
          {matches?.map(({ thread, snippet }) => (
            <YStack key={thread.id}>
              <NavigationSidebar.Item onPress={() => onOpen(thread.id)}>
                {thread.title || "New thread"}
              </NavigationSidebar.Item>
              <BodyText
                size="xs"
                color="$subtle"
                numberOfLines={2}
                paddingHorizontal="$4xl">
                {snippet}
              </BodyText>
            </YStack>
          ))}
        </YStack>
      </ScrollView>
    </Dialog>
  );
}

function FolderBrowser({
  client,
  onAdded
}: {
  client: ControlClient;
  onAdded: () => void;
}) {
  const [path, setPath] = useState("");
  const { data, error } = useLoad(
    async () => client.folders(path),
    "Could not open the folder",
    [client, path]
  );
  const add = async (folder: string) => {
    await client.addProject(folder);
    onAdded();
  };

  return (
    <YStack gap="$4xl">
      <TextForm
        label="Folder path or Git URL"
        placeholder="/home/me/code/app"
        action="Add"
        inline
        onSubmit={add}
      />
      <ErrorAlert>{error}</ErrorAlert>
      {data && (
        <>
          <BodyText size="sm" aria-live="polite">
            {data.path}
          </BodyText>
          <ScrollView width="100%" height={280}>
            <YStack>
              {data.parent !== data.path && (
                <NavigationSidebar.Item onPress={() => setPath(data.parent)}>
                  ..
                </NavigationSidebar.Item>
              )}
              {data.folders.map(name => (
                <NavigationSidebar.Item
                  key={name}
                  icon={<Folder color="currentColor" size={16} />}
                  onPress={() =>
                    setPath(`${data.path.replace(/[/\\]$/, "")}/${name}`)
                  }>
                  {name}
                </NavigationSidebar.Item>
              ))}
            </YStack>
          </ScrollView>
          <Button
            variant="primary"
            size="sm"
            onPress={() => void attempt(async () => add(data.path))}>
            <Button.Text>Add this folder</Button.Text>
          </Button>
        </>
      )}
    </YStack>
  );
}
