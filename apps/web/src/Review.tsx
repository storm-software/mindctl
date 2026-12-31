// Notes on the lines of a thread's changes, sent to its agent in one message.
import { YStack } from "@tamagui/stacks";
import { useState } from "react";
import { BodyText } from "./components/ui/body-text";
import { Button } from "./components/ui/button";
import { ScrollView } from "./components/ui/scroll-view";
import type { ControlClient, PatchLine } from "./control";
import { patchLines, reviewMessage } from "./control";
import { attempt, Dialog, ErrorAlert, TextForm, useLoad } from "./ui";

/** More lines than this are not drawn; the agent's own summary serves then. */
const MAX_LINES = 3000;
const TINTS = {
  "+": "rgba(46,160,67,.18)",
  "-": "rgba(248,81,73,.18)",
  " ": "none"
};
const keyOf = ({ file, line, kind }: PatchLine) => `${file}:${line}${kind}`;

export function Review({
  client,
  thread,
  onClose
}: {
  client: ControlClient;
  thread: string;
  onClose: () => void;
}) {
  const { data, error } = useLoad(
    async () => {
      const diff = await client.diff(thread, "branch");
      return { lines: patchLines(diff.patch), truncated: diff.truncated };
    },
    "Could not read the changes",
    [client, thread]
  );
  const [notes, setNotes] = useState<Record<string, string>>({});
  const [active, setActive] = useState<PatchLine>();
  const lines = data?.lines.slice(0, MAX_LINES) ?? [];
  const noted = lines.filter(line => notes[keyOf(line)]);
  const send = async () => {
    await client.send(
      thread,
      reviewMessage(
        noted.map(line => ({ ...line, note: notes[keyOf(line)]! }))
      ),
      [],
      false
    );
    onClose();
  };

  return (
    <Dialog
      title="Add review notes"
      description="Select a line to add a note. The agent gets all notes in one message."
      onClose={onClose}>
      <ErrorAlert>{error}</ErrorAlert>
      {data && lines.length === 0 && (
        <BodyText size="sm">This thread has no changes on its branch.</BodyText>
      )}
      <ScrollView maxHeight={380}>
        <YStack>
          {lines.map((line, index) => {
            const key = keyOf(line);
            return (
              <YStack key={`${index}:${key}`}>
                {line.file !== lines[index - 1]?.file && (
                  <BodyText size="sm" fontWeight="600" marginTop="$2xl">
                    {line.file}
                  </BodyText>
                )}
                <button
                  type="button"
                  aria-label={`Add a note on ${line.file} line ${line.line}`}
                  aria-pressed={active !== undefined && keyOf(active) === key}
                  onClick={() => setActive(line)}
                  style={{
                    font: "12px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace",
                    whiteSpace: "pre",
                    textAlign: "left",
                    width: "100%",
                    border: 0,
                    padding: "0 8px",
                    color: "inherit",
                    cursor: "pointer",
                    background: TINTS[line.kind],
                    outlineOffset: -2
                  }}>
                  {`${String(line.line).padStart(5)} ${line.kind} ${line.text}`}
                </button>
                {notes[key] && (
                  <BodyText size="sm" role="note" paddingLeft="$4xl">
                    {notes[key]}
                  </BodyText>
                )}
              </YStack>
            );
          })}
        </YStack>
      </ScrollView>
      {(data?.truncated || (data && data.lines.length > MAX_LINES)) && (
        <BodyText size="sm" color="$subtle">
          The changes are too large to show in full.
        </BodyText>
      )}
      {active && (
        <TextForm
          key={keyOf(active)}
          label={`Note on ${active.file}:${active.line}`}
          initial={notes[keyOf(active)]}
          action="Add"
          multiline
          onSubmit={async note => {
            setNotes(old => ({ ...old, [keyOf(active)]: note }));
            setActive(undefined);
          }}
        />
      )}
      <Button
        variant="primary"
        size="sm"
        disabled={noted.length === 0}
        onPress={() => void attempt(send)}>
        <Button.Text>
          {noted.length === 1 ? "Send 1 note" : `Send ${noted.length} notes`}
        </Button.Text>
      </Button>
    </Dialog>
  );
}
