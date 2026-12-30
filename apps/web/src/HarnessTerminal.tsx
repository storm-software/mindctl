// An agent's own interface, which runs in a terminal of the router's machine.
import { YStack } from "@tamagui/stacks";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState } from "react";
import { BodyText } from "./components/ui/body-text";
import { Button } from "./components/ui/button";
import type { ControlClient, Thread, TTY } from "./control";
import { unseenOutput } from "./control";
import { ErrorAlert } from "./ui";

/** The router forgets a viewer that does not repeat its size. */
const VIEWER_BEAT = 30_000;

// The page's policy admits no style attributes. xterm.js colors its spans with
// them, and draws these from the page's own document whatever its options say.
HTMLSpanElement.prototype.setAttribute = function (name, value) {
  if (name === "style") this.style.cssText = value;
  else Element.prototype.setAttribute.call(this, name, value);
};

/** Opens a terminal, whose style elements need the nonce of the policy. */
function openIn(host: HTMLElement) {
  const terminal = new Terminal({
    fontFamily: "ui-monospace, Menlo, Consolas, monospace",
    fontSize: 13,
    theme: { background: "#0b0d10", foreground: "#e6e8eb" }
  });
  const fit = new FitAddon();
  terminal.loadAddon(fit);
  const nonce = document.querySelector<HTMLMetaElement>(
    'meta[name="csp-nonce"]'
  )?.content;
  document.createElement = ((tag: string) => {
    const element = Document.prototype.createElement.call(document, tag);
    if (tag === "style" && nonce) element.nonce = nonce;
    return element;
  }) as typeof document.createElement;
  try {
    terminal.open(host);
  } finally {
    delete (document as Partial<Document>).createElement;
  }
  return { terminal, fit };
}

export default function HarnessTerminal({
  client,
  thread,
  tty,
  onCopy
}: {
  client: ControlClient;
  thread: Thread;
  tty?: TTY;
  /** Continues a conversation of another program in a copy. */
  onCopy: () => Promise<void>;
}) {
  const routed = Boolean(thread.source);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const act = async (action: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (failed) {
      setError((failed as Error).message);
    }
    setBusy(false);
  };
  const stopAndOpen = async () => {
    await client.interrupt(thread.id);
    for (let tries = 20; ; tries--) {
      try {
        return await client.openTTY(thread.id);
      } catch (failed) {
        if (!tries) throw failed;
        await new Promise(resolve => setTimeout(resolve, 500));
      }
    }
  };
  // Choosing the terminal opens it. Once it ended, that is up to the user.
  useEffect(() => {
    if (!routed && !thread.tty) void act(() => client.openTTY(thread.id));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- Only at first.
  }, []);

  if (thread.tty)
    return (
      <YStack flex={1} minHeight={0}>
        <Screen client={client} id={thread.id} tty={tty} />
        <Button
          variant="ghost"
          size="sm"
          alignSelf="flex-end"
          flexGrow={0}
          disabled={busy}
          onPress={() => void act(() => client.closeTTY(thread.id))}>
          <Button.Text>Close terminal</Button.Text>
        </Button>
        {error && <ErrorAlert>{error}</ErrorAlert>}
      </YStack>
    );
  return (
    <YStack flex={1} gap="$xl" padding="$3xl" alignItems="flex-start">
      {error ? (
        <ErrorAlert>{error}</ErrorAlert>
      ) : (
        <BodyText>
          {routed
            ? "This conversation runs in another program. Its terminal can open on a copy."
            : busy
              ? "Opening the agent's terminal…"
              : "The agent's terminal is closed. The chat goes on from where it ended."}
        </BodyText>
      )}
      {routed ? (
        <Button flexGrow={0} disabled={busy} onPress={() => void act(onCopy)}>
          <Button.Text>Continue in a copy</Button.Text>
        </Button>
      ) : thread.status === "idle" ? (
        <Button
          flexGrow={0}
          disabled={busy}
          onPress={() => void act(() => client.openTTY(thread.id))}>
          <Button.Text>Open terminal</Button.Text>
        </Button>
      ) : (
        <Button
          flexGrow={0}
          disabled={busy}
          onPress={() => void act(stopAndOpen)}>
          <Button.Text>Stop the agent and open</Button.Text>
        </Button>
      )}
    </YStack>
  );
}

function Screen({
  client,
  id,
  tty
}: {
  client: ControlClient;
  id: string;
  tty?: TTY;
}) {
  const host = useRef<HTMLDivElement>(null);
  const screen = useRef<{
    terminal: Terminal;
    /** The terminal that `seq` is about, and what was shown of it. */
    shown: { id: string; seq: number };
    replaying: boolean;
  }>(undefined);

  useEffect(() => {
    const { terminal, fit } = openIn(host.current!);
    const current = {
      terminal,
      shown: { id: "", seq: 0 },
      replaying: false
    };
    screen.current = current;

    // One request at a time keeps the keys in order.
    let typed = "";
    let sending = false;
    const type = async (data: string) => {
      typed += data;
      if (sending) return;
      sending = true;
      while (typed) {
        const input = typed;
        typed = "";
        // It may just have closed, which the page then shows.
        await client.typeTTY(id, input).catch(() => {});
      }
      sending = false;
    };
    terminal.onData(data => {
      // Old output asks the terminal questions that were answered before.
      if (!current.replaying) void type(data);
    });
    // Tab goes to the agent, so the keyboard needs another way out.
    terminal.attachCustomKeyEventHandler(event => {
      if (!(event.ctrlKey && event.key === "]")) return true;
      terminal.blur();
      return false;
    });

    const viewer = crypto.randomUUID?.() ?? String(Math.random());
    let sent = "";
    const report = (again = false) => {
      const size = fit.proposeDimensions();
      if (!size || !(size.cols > 1) || !(size.rows > 1)) return;
      const next = `${size.cols}x${size.rows}`;
      if (next === sent && !again) return;
      sent = next;
      client.resizeTTY(id, viewer, size.cols, size.rows).catch(() => {
        sent = "";
      });
    };
    const observer = new ResizeObserver(() => report());
    observer.observe(host.current!);
    const beat = setInterval(() => report(true), VIEWER_BEAT);
    terminal.focus();

    return () => {
      clearInterval(beat);
      observer.disconnect();
      client.resizeTTY(id, viewer, 0, 0).catch(() => {});
      terminal.dispose();
      screen.current = undefined;
    };
  }, [client, id]);

  const first = useRef(true);
  useEffect(() => {
    const current = screen.current;
    if (!current || !tty) return;
    const { terminal } = current;
    if (current.shown.id !== tty.id) {
      if (current.shown.id) terminal.reset();
      current.shown = { id: tty.id, seq: 0 };
    }
    // The size that all viewers share, which can be less than fits here.
    if (terminal.cols !== tty.cols || terminal.rows !== tty.rows)
      terminal.resize(tty.cols, tty.rows);
    if (first.current && tty.chunks.length > 0) {
      current.replaying = true;
      setTimeout(() => terminal.write("", () => (current.replaying = false)));
    }
    first.current = false;
    for (const { data, missed } of unseenOutput(tty, current.shown.seq)) {
      if (missed) terminal.reset();
      terminal.write(data);
    }
    current.shown.seq = Math.max(
      current.shown.seq,
      tty.chunks.at(-1)?.seq ?? 0
    );
  }, [tty]);

  return (
    <div
      ref={host}
      style={{
        flex: 1,
        minHeight: 0,
        overflow: "hidden",
        background: "#0b0d10"
      }}
    />
  );
}
