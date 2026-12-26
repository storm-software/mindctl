// What an agent did and said in a turn.
import { memo } from "react";
import { BodyText } from "./components/ui/body-text";
import { MarkdownPreview } from "./components/ui/markdown-editor";
import { Plan } from "./components/ui/plan";
import { PromptMessage } from "./components/ui/prompt-message";
import { Reasoning } from "./components/ui/reasoning";
import { Subagent } from "./components/ui/subagent";
import { Terminal } from "./components/ui/terminal";
import { Tool } from "./components/ui/tool";
import type { Item } from "./control";
import { ErrorAlert } from "./ui";

// How the harnesses name their shell tool.
const SHELLS = new Set(["Bash", "Shell", "execute"]);
const NONE: Item[] = [];

/** What the agent did or said, one entry after the other. */
export function Entries({ items, all }: { items: Item[]; all: Item[] }) {
  return items.map(item => (
    <Entry
      key={item.id}
      item={item}
      nested={
        item.kind === "tool" && all.some(({ parent }) => parent === item.id)
          ? all.filter(({ parent }) => parent === item.id)
          : NONE
      }
    />
  ));
}

const Entry = memo(function Entry({
  item,
  nested
}: {
  item: Item;
  nested: Item[];
}) {
  switch (item.kind) {
    case "user": // Sent into a turn that was under way.
      return (
        <PromptMessage from="user">
          <PromptMessage.Content>
            <BodyText size="sm" whiteSpace="pre-wrap">
              {item.text}
            </BodyText>
          </PromptMessage.Content>
        </PromptMessage>
      );
    case "assistant":
      return <MarkdownPreview source={item.text ?? ""} />;
    case "reasoning":
      return (
        <Reasoning isStreaming={item.status === "running"}>
          <Reasoning.Trigger />
          <Reasoning.Content>{item.text ?? ""}</Reasoning.Content>
        </Reasoning>
      );
    case "plan":
      return (
        <Plan isStreaming={item.status === "running"}>
          <Plan.Header>
            <Plan.Title>Plan</Plan.Title>
          </Plan.Header>
          <Plan.Content>
            <MarkdownPreview source={item.text ?? ""} />
          </Plan.Content>
        </Plan>
      );
    case "tool":
      return <ToolEntry item={item} nested={nested} />;
    case "notice":
      return (
        <BodyText size="sm" color="$subtle">
          {item.text}
        </BodyText>
      );
    case "error":
      return <ErrorAlert>{item.text ?? "The agent failed."}</ErrorAlert>;
    default:
      return null; // Shown elsewhere, or from a newer router.
  }
});

function ToolEntry({ item, nested }: { item: Item; nested: Item[] }) {
  const state =
    item.status === "running"
      ? "input-available"
      : item.status === "failed"
        ? "output-error"
        : "output-available";
  const title = item.title || item.tool || "tool";

  if (nested.length > 0)
    return (
      <Subagent>
        <Subagent.Header name={title} state={state} />
        <Subagent.Content>
          {item.input && (
            <Subagent.Instructions>{item.input}</Subagent.Instructions>
          )}
          <Subagent.Tools>
            {nested.map(child =>
              child.kind === "tool" ? (
                <ToolEntry key={child.id} item={child} nested={NONE} />
              ) : (
                <MarkdownPreview key={child.id} source={child.text ?? ""} />
              )
            )}
          </Subagent.Tools>
          {item.output && <MarkdownPreview source={item.output} />}
        </Subagent.Content>
      </Subagent>
    );
  if (SHELLS.has(item.tool ?? ""))
    return (
      <Terminal
        command={item.input || title}
        output={item.output ?? ""}
        isStreaming={item.status === "running"}
        exitCode={item.exitCode ?? (item.status === "failed" ? 1 : undefined)}
      />
    );
  return (
    <Tool>
      <Tool.Header
        type="dynamic-tool"
        toolName={item.tool}
        state={state}
        title={`${item.tool ?? ""} ${item.title ?? ""}`.trim()}
      />
      <Tool.Content>
        {item.input && <Tool.Input input={item.input} />}
        {item.output && (
          <Tool.Output
            {...(item.status === "failed"
              ? { errorText: item.output }
              : { output: item.output })}
          />
        )}
      </Tool.Content>
    </Tool>
  );
}
