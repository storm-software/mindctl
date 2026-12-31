package control

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/inference"
)

const routedSession = "0f5e7c1a-3b2d-4e6f-8a9b-1c2d3e4f5a6b"

// The parts of a request as the router decodes them, in the shapes that Claude
// Code 2.1 and Codex 0.177 send.
func said(role, text string) inference.Item {
	return inference.Item{Type: "message", Role: role, Text: text}
}

func called(id, name, arguments string) inference.Item {
	return inference.Item{Type: "function_call", CallID: id, Name: name, Arguments: json.RawMessage(arguments)}
}

func returned(id, output string) inference.Item {
	body, _ := json.Marshal(output)
	return inference.Item{Type: "function_call_output", CallID: id, Output: body}
}

// routedChat is a program that talks to the model through the router.
type routedChat struct {
	t       *testing.T
	m       *Manager
	client  inference.Client
	history []inference.Item
	count   int
}

func (c *routedChat) observe(exchange inference.Exchange) {
	c.t.Helper()
	if exchange.Request.Client.Side {
		c.m.Observe(exchange)
		return
	}
	if err := c.m.trackExchange(exchange); err != nil {
		c.t.Fatal(err)
	}
}

// ask sends the history with more, and adds the reply to it.
func (c *routedChat) ask(more []inference.Item, reply ...inference.Item) {
	c.t.Helper()
	c.count++
	c.history = append(c.history, more...)
	exchange := inference.Exchange{ClientID: "me", ResponseID: "resp_" + c.client.Agent + string(rune('a'+c.count)),
		Request: inference.Request{Model: "some-model", Input: append([]inference.Item{}, c.history...), Client: c.client}}
	c.observe(exchange)
	exchange.Done, exchange.Result = true, &inference.Result{Output: reply}
	c.observe(exchange)
	c.history = append(c.history, reply...)
}

func (m *Manager) routedThreads() []Thread {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.threadList()
}

// routedTranscript is a thread as "kind text", with what is nested indented.
func routedTranscript(t *testing.T, m *Manager, id string) string {
	t.Helper()
	subscription, err := m.Subscribe(id)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Unsubscribe(subscription)
	var snapshot struct{ Items []Item }
	if err := json.Unmarshal(<-subscription.C, &snapshot); err != nil {
		t.Fatal(err)
	}
	lines := []string{}
	for _, item := range snapshot.Items {
		line := item.Kind + " " + item.Text
		if item.Kind == "tool" {
			line = "tool " + item.Title + " = " + item.Status + " " + item.Output
		}
		if item.Parent != "" {
			line = "  " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func expectTranscript(t *testing.T, m *Manager, want ...string) Thread {
	t.Helper()
	threads := m.routedThreads()
	if len(threads) != 1 {
		t.Fatalf("threads = %+v", threads)
	}
	if got := routedTranscript(t, m, threads[0].ID); got != strings.Join(want, "\n") {
		t.Fatalf("transcript:\n%s\n\nwant:\n%s", got, strings.Join(want, "\n"))
	}
	return threads[0]
}

func routedManager(t *testing.T) *Manager {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	return testManager(t, testStore(t), t.TempDir())
}

func TestRoutedClaudeConversation(t *testing.T) {
	m := routedManager(t)
	chat := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: routedSession}}
	chat.ask([]inference.Item{said("user", "<system-reminder>\ncontext\n</system-reminder>"), said("user", "Fix the parser"), said("system", "tools")},
		said("assistant", "I'll look."), called("toolu_1", "Bash", `{"command":"echo hi","description":"Say hi"}`))
	if thread := m.routedThreads()[0]; thread.Status != StatusRunning || thread.Title != "Fix the parser" || thread.Source != SourceRouter {
		t.Fatalf("thread during a tool call = %+v", thread)
	}
	chat.ask([]inference.Item{returned("toolu_1", "hi"), said("user", "<system-reminder>The user sent a new message while you were working:\nand the lexer</system-reminder>")}, said("assistant", "Done."))

	// A retry of the same request adds nothing.
	retry := inference.Exchange{ClientID: "me", ResponseID: "again", Request: inference.Request{Model: "some-model", Input: chat.history[:len(chat.history)-1], Client: chat.client}}
	chat.observe(retry)
	retry.Done, retry.Err = true, errors.New("overloaded")
	chat.observe(retry)
	want := []string{"user Fix the parser", "assistant I'll look.", "tool Say hi = done hi", "user and the lexer", "assistant Done."}
	if thread := expectTranscript(t, m, want...); thread.Status != StatusIdle || thread.Error != "overloaded" {
		t.Fatalf("thread = %+v", thread)
	}

	// The same words again are new, and a lost exchange is made up for.
	chat.history = append(chat.history, said("user", "Fix the parser"), said("assistant", "Done."))
	chat.ask([]inference.Item{said("user", "<command-message>review</command-message>\n<command-name>/review</command-name>\n<command-args>it</command-args>"),
		said("user", "Review the code in detail.")}, said("assistant", "Fine."))
	want = append(want, "user Fix the parser", "assistant Done.", "user /review it", "assistant Fine.")
	expectTranscript(t, m, want...)

	// Compaction, which keeps the end of the conversation.
	side := chat.client
	side.Side = true
	chat.observe(inference.Exchange{Request: inference.Request{Client: side, Input: append(chat.history, said("user", "CRITICAL: summarize"))}})
	chat.history = []inference.Item{said("user", summaries[0]+" that ran out."), said("assistant", "Fine."), said("user", "<system-reminder>git</system-reminder>"),
		said("user", "<local-command-caveat>ignore</local-command-caveat>"), said("user", "<command-name>/compact</command-name>"),
		said("user", "<local-command-stdout>Compacted</local-command-stdout>")}
	chat.ask([]inference.Item{said("user", "Go on")}, said("assistant", "Done."))
	chat.ask([]inference.Item{said("user", "Go on")}, said("assistant", "Done."))
	want = append(want, "notice The conversation was compacted.", "user Go on", "assistant Done.", "user Go on", "assistant Done.")
	expectTranscript(t, m, want...)
}

func TestRoutedSubagents(t *testing.T) {
	m := routedManager(t)
	chat := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: routedSession}}
	chat.ask([]inference.Item{said("user", "Use an agent")}, called("toolu_1", "Agent", `{"description":"small part","prompt":"Say hi"}`))
	agent := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: routedSession, Agent: "a1"}}
	agent.ask([]inference.Item{said("user", "<system-reminder>x</system-reminder>"), said("user", "Say hi")}, called("toolu_2", "Bash", `{"command":"ls"}`))
	agent.ask([]inference.Item{returned("toolu_2", "file")}, said("assistant", "hi"))
	chat.ask([]inference.Item{returned("toolu_1", "hi")}, said("assistant", "Done."))
	thread := expectTranscript(t, m, "user Use an agent", "tool small part = done hi", "  tool ls = done file", "  assistant hi", "assistant Done.")
	if thread.Turn != 1 {
		t.Fatalf("turn = %d", thread.Turn)
	}

	// Codex gives a subagent a copy of the conversation, with other results.
	if err := m.DeleteThread(thread.ID, false); err != nil {
		t.Fatal(err)
	}
	chat = &routedChat{t: t, m: m, client: inference.Client{App: "codex", Session: routedSession}}
	chat.ask([]inference.Item{said("developer", "rules"), said("user", "<environment_context><cwd>/x</cwd></environment_context>"), said("user", "Use an agent")},
		called("call_1", "spawn_agent", `"{\"task_name\":\"part\",\"message\":\"encrypted\"}"`))
	agent = &routedChat{t: t, m: m, client: inference.Client{App: "codex", Session: routedSession, Agent: "a2"}, history: append([]inference.Item{}, chat.history...)}
	agent.ask([]inference.Item{returned("call_1", "aborted"), {Type: "agent_message", Author: "/root", Recipient: "/root/part"}}, said("assistant", "hi"))
	chat.ask([]inference.Item{returned("call_1", "started")}, said("assistant", "Done."))
	expectTranscript(t, m, "user Use an agent", "tool part = done started", "  assistant hi", "assistant Done.")

	// Its compaction keeps what the user said, before the summary.
	chat.history = []inference.Item{said("user", "Use an agent"), said("user", summaries[1]+" of it")}
	chat.ask([]inference.Item{said("user", "Use an agent")}, said("assistant", "No."))
	expectTranscript(t, m, "user Use an agent", "tool part = done started", "  assistant hi", "assistant Done.",
		"notice The conversation was compacted.", "user Use an agent", "assistant No.")
}

func TestRoutedConversationsWithoutSession(t *testing.T) {
	m := routedManager(t)
	chat := &routedChat{t: t, m: m}
	chat.ask([]inference.Item{said("user", "hi")}, said("assistant", "hello"))
	chat.ask([]inference.Item{said("user", "more")}, said("assistant", "sure"))
	expectTranscript(t, m, "user hi", "assistant hello", "user more", "assistant sure")
	(&routedChat{t: t, m: m}).ask([]inference.Item{said("user", "hi")}, said("assistant", "hello"))
	if threads := m.routedThreads(); len(threads) != 2 {
		t.Fatalf("a new conversation with the same start: %+v", threads)
	}

	// A program that continues a stored response sends only what is new.
	for index, text := range []string{"start", "yes", "yes"} {
		exchange := inference.Exchange{ClientID: "me", ResponseID: "resp_" + string(rune('1'+index)), ConversationID: "stored",
			Request: inference.Request{Input: []inference.Item{said("user", text)}}}
		if index > 0 {
			exchange.Request.PreviousResponseID = "resp_" + string(rune('0'+index))
		}
		chat.observe(exchange)
		exchange.Done, exchange.Result = true, &inference.Result{Output: []inference.Item{said("assistant", "ok")}}
		chat.observe(exchange)
	}
	for _, thread := range m.routedThreads() {
		if thread.Title == "start" {
			if got := routedTranscript(t, m, thread.ID); got != "user start\nassistant ok\nuser yes\nassistant ok\nuser yes\nassistant ok" {
				t.Fatalf("transcript:\n%s", got)
			}
			return
		}
	}
	t.Fatal("the stored conversation has no thread")
}

func TestRoutedThreadIsReadOnlyAndForks(t *testing.T) {
	fakeOnPath(t)
	m := routedManager(t)
	dir := testRepository(t)
	worktree := filepath.Join(t.TempDir(), "tree")
	git(t, dir, "worktree", "add", "--quiet", "-b", "side", worktree)
	record := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "x", routedSession+".jsonl")
	if err := os.MkdirAll(filepath.Dir(record), 0o755); err != nil {
		t.Fatal(err)
	}
	chat := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: routedSession}}
	chat.ask([]inference.Item{said("user", "hi")}, said("assistant", "hello"))
	id := m.routedThreads()[0].ID
	if _, err := m.ForkThread(id, ""); !errors.Is(err, errNoFolder) {
		t.Fatalf("fork without a folder: %v", err)
	}
	if _, err := m.Status(id); !errors.Is(err, errNoFolder) {
		t.Fatalf("status without a folder: %v", err)
	}
	if err := os.WriteFile(record, []byte("{\"type\":\"mode\"}\n{\"cwd\":\""+worktree+"\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	chat.ask([]inference.Item{said("user", "more")}, said("assistant", "sure"))
	thread := m.routedThreads()[0]
	if project, err := m.project(thread.ProjectID); err != nil || project.Path != dir || thread.Cwd != worktree || thread.Native != routedSession {
		t.Fatalf("project = %+v, %v; thread = %+v", project, err, thread)
	}
	_, rewind := m.Rewind(id, "x", false)
	_, commit := m.Git(id, GitAction{Action: "commit"})
	_, sent := m.Send(id, Message{Text: "x"}, false)
	_, steered := m.Send(id, Message{Text: "x"}, true)
	for name, err := range map[string]error{
		"send": sent, "steer": steered, "queue": m.Queue(id, "resume", "", ""), "interrupt": m.Interrupt(id),
		"stop": m.Stop(id), "answer": m.Answer(id, Answer{}), "terminal": m.Terminal(id, "ls\n"), "feedback": m.Feedback(id, "checks"),
		"rewind": rewind, "retry": m.Retry(id, "x", nil), "git": commit, "settings": m.UpdateThread(id, Changes{Settings: &claude}),
	} {
		if !errors.Is(err, errRouted) {
			t.Errorf("%s: %v", name, err)
		}
	}

	fork, err := m.ForkThread(id, "")
	if err != nil || fork.Source != "" || fork.Session != "" || !fork.Fork {
		t.Fatalf("fork = %+v, %v", fork, err)
	}
	send(t, m, fork.ID, "go on")
	eventually(t, m, fork.ID, "the forked turn", turns(3))

	// The fork must not stop the original from being followed.
	chat.ask([]inference.Item{said("user", "still here")}, said("assistant", "yes"))
	if got := routedTranscript(t, m, id); !strings.HasSuffix(got, "user still here\nassistant yes") {
		t.Fatalf("transcript:\n%s", got)
	}
}

func TestRoutedThreadsOfItsOwnAgentsAreLeftOut(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "hi")
	thread, _ = eventually(t, m, thread.ID, "the turn", turns(1))
	own := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: thread.Native}}
	own.ask([]inference.Item{said("user", "hi")}, said("assistant", "hello"))
	if threads := m.routedThreads(); len(threads) != 1 {
		t.Fatalf("threads = %+v", threads)
	}
	// Its first request can come before the agent names its session.
	early := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: "early"}}
	early.ask([]inference.Item{said("user", "hi")}, said("assistant", "hello"))
	m.mu.Lock()
	m.dropRouted("early")
	m.mu.Unlock()
	if threads := m.routedThreads(); len(threads) != 1 {
		t.Fatalf("threads = %+v", threads)
	}
}

func TestRoutedThreadsEndSettleAndExpire(t *testing.T) {
	m := routedManager(t)
	m.retention = 48 * time.Hour
	chat := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: routedSession}}
	chat.ask([]inference.Item{said("user", "hi")}, called("toolu_1", "Bash", `{"command":"ls"}`))
	id := m.routedThreads()[0].ID
	state := func(after time.Duration) *Thread {
		t.Helper()
		if err := m.flush(); err != nil {
			t.Fatal(err)
		}
		m.tidyRouted(time.Now().Add(after))
		for _, thread := range m.routedThreads() {
			return &thread
		}
		return nil
	}
	if thread := state(time.Minute); thread.Status != StatusRunning {
		t.Fatalf("a tool that runs for a minute: %+v", thread)
	}
	if thread := state(routedQuiet + time.Minute); thread.Status != StatusIdle {
		t.Fatalf("a program that is gone: %+v", thread)
	}
	if thread := state(routedSettle + time.Hour); !thread.Settled {
		t.Fatalf("a quiet day: %+v", thread)
	}
	m.mu.Lock()
	loaded := m.threads[id].loaded
	m.mu.Unlock()
	if loaded {
		t.Fatal("the transcript is still in memory")
	}
	if got := routedTranscript(t, m, id); got != "user hi\ntool ls = done " {
		t.Fatalf("the transcript from the store:\n%s", got)
	}
	pinned := true
	if err := m.UpdateThread(id, Changes{Pinned: &pinned}); err != nil {
		t.Fatal(err)
	}
	if state(72*time.Hour) == nil {
		t.Fatal("a pinned thread expired")
	}
	pinned = false
	if err := m.UpdateThread(id, Changes{Pinned: &pinned}); err != nil {
		t.Fatal(err)
	}
	if thread := state(72 * time.Hour); thread != nil {
		t.Fatalf("an old thread was kept: %+v", thread)
	}
}

func TestTyped(t *testing.T) {
	for text, want := range map[string]string{
		"plain <b>text</b>": "plain <b>text</b>",
		"<system-reminder>a</system-reminder>\nhi\n<system-reminder>b</system-reminder>": "hi",
		"<user_info>os</user_info>": "",
		"<attached_files>\nx\n</attached_files>\n<user_query>\nfix it\n</user_query>":                "fix it",
		"<bash-input>ls</bash-input><bash-stdout>a</bash-stdout><bash-stderr></bash-stderr>":         "ls",
		"[Request interrupted by user for tool use]":                                                 "",
		"Base directory for this skill: /x\n\n# Skill":                                               "",
		"# AGENTS.md instructions for /x\n\n<INSTRUCTIONS>\nrules\n</INSTRUCTIONS>":                  "",
		"# AGENTS.md instructions\n\n<INSTRUCTIONS>\nmine\n</INSTRUCTIONS>":                          "",
		"<task-notification>\n<task-id>1</task-id>\n</task-notification>":                            "",
		"The user sent a new message while you were working:\nstop\n\nIMPORTANT: after this, go on.": "stop",
	} {
		if got := typed(text); got != want {
			t.Errorf("typed(%q) = %q, want %q", text, got, want)
		}
	}
}
