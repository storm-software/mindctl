package control

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

// The test binary doubles as the harnesses: fakeOnPath puts scripts on the
// PATH that run it again with FAKE_HARNESS set.
func TestMain(m *testing.M) {
	switch os.Getenv("FAKE_HARNESS") {
	case "claude":
		fakeClaude()
	case "codex":
		fakeCodex()
	case "cursor-agent", "opencode":
		fakeACP()
	default:
		os.Exit(m.Run())
	}
}

func fakeOnPath(t *testing.T) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range []string{"claude", "codex", "cursor-agent", "opencode"} {
		script := fmt.Sprintf("#!/bin/sh\nGORACE=atexit_sleep_ms=0 FAKE_HARNESS=%s exec %q \"$@\"\n", name, self)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func say(format string, arguments ...any) { fmt.Printf(format+"\n", arguments...) }

func quote(text string) string { body, _ := json.Marshal(text); return string(body) }

// fakeClaude answers each message with its arguments' mode and the text it
// got. "write" asks for permission first, "plan" proposes a plan, "ask" asks
// a question, "wait" blocks until an interrupt and "die" exits.
func fakeClaude() {
	if !slices.Contains(os.Args, "--print") {
		fakeInterface()
		return
	}
	if _, resume, ok := strings.Cut(strings.Join(os.Args, " "), "--resume lost"); ok {
		fmt.Fprintln(os.Stderr, "No conversation found with session ID: lost"+resume)
		os.Exit(1)
	}
	head := 0
	answer := func(text string) {
		head++
		say(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m%d"}}}`, head)
		say(`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text"}}}`)
		half := len(text) / 2
		for _, part := range []string{text[:half], text[half:]} {
			say(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%s}}}`, quote(part))
		}
		say(`{"type":"assistant","uuid":"head-%d-%d","message":{"id":"m%d","content":[{"type":"text","text":%s}],"usage":{"input_tokens":10,"cache_read_input_tokens":5,"output_tokens":3}}}`, os.Getpid(), head, head, quote(text))
	}
	end := func(reason string, failed bool) {
		say(`{"type":"result","subtype":"success","is_error":%t,"terminal_reason":%q,"total_cost_usd":0.5,"usage":{"input_tokens":10},"modelUsage":{"x":{"contextWindow":200000}}}`, failed, reason)
	}
	allow := func(id, tool, input string) {
		say(`{"type":"control_request","request_id":%q,"request":{"subtype":"can_use_tool","tool_name":%q,"input":%s,"permission_suggestions":[{"type":"addRules","destination":"localSettings"}]}}`, id, tool, input)
	}
	lines := bufio.NewScanner(os.Stdin)
	lines.Buffer(nil, 1<<24)
	for lines.Scan() {
		var frame struct {
			Type    string
			Request struct{ Subtype string }
			Message struct{ Content []struct{ Text string } }
			Answer  struct {
				Response json.RawMessage
			} `json:"response"`
		}
		_ = json.Unmarshal(lines.Bytes(), &frame)
		switch {
		case frame.Type == "control_request" && frame.Request.Subtype == "initialize":
			say(`{"type":"control_response","response":{"response":{"commands":[{"name":"compact","description":"Compact"}],"models":[{"value":"default"},{"value":"haiku","displayName":"Haiku","supportedEffortLevels":["low"]}]}}}`)
		case frame.Type == "control_request" && frame.Request.Subtype == "interrupt":
			end("aborted_streaming", true)
		case frame.Type == "control_response":
			answer("decision " + string(frame.Answer.Response))
			end("completed", false)
		case frame.Type == "user":
			say(`{"type":"system","subtype":"init","session_id":"native"}`)
			text := frame.Message.Content[len(frame.Message.Content)-1].Text
			switch text {
			case "write":
				say(`{"type":"assistant","uuid":"tool","message":{"id":"t","content":[{"type":"tool_use","id":"call","name":"Bash","input":{"command":"touch x"}}]}}`)
				allow("r1", "Bash", `{"command":"touch x"}`)
			case "plan":
				allow("r2", "ExitPlanMode", `{"plan":"# Do it"}`)
			case "ask":
				allow("r3", "AskUserQuestion", `{"questions":[{"question":"Which?","options":[{"label":"A"},{"label":"B"}]}]}`)
			case "wait":
				answer("waiting")
			case "die":
				fmt.Fprintln(os.Stderr, "out of memory")
				os.Exit(3)
			case "edit":
				_ = os.WriteFile("new.txt", []byte("one\ntwo\n"), 0o644)
				_ = os.WriteFile("kept.txt", []byte("changed\n"), 0o644)
				answer("edited")
				end("completed", false)
			case "worker access":
				answer("thread=" + os.Getenv("MINDCTL_THREAD") + " url=" + os.Getenv("MINDCTL_AGENT_URL") + " token=" + os.Getenv("MINDCTL_AGENT_TOKEN"))
				end("completed", false)
			case "env":
				answer("secret=" + os.Getenv("MINDCTL_SECRET") + " nested=" + os.Getenv("CLAUDECODE") + " kept=" + os.Getenv("MINDCTL_KEPT"))
				end("completed", false)
			default:
				answer("args " + strings.Join(os.Args[1:], " ") + " text " + text)
				end("completed", false)
			}
		}
	}
}

func fakeCodex() {
	if !slices.Contains(os.Args, "app-server") {
		fakeInterface()
		return
	}
	lines := bufio.NewScanner(os.Stdin)
	lines.Buffer(nil, 1<<24)
	turn := 0
	for lines.Scan() {
		var message struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
			Result json.RawMessage
		}
		_ = json.Unmarshal(lines.Bytes(), &message)
		reply := func(result string) { say(`{"id":%s,"result":%s}`, message.ID, result) }
		finish := func(text string) {
			say(`{"method":"item/started","params":{"threadId":"T","item":{"type":"agentMessage","id":"a%d","text":""}}}`, turn)
			say(`{"method":"item/agentMessage/delta","params":{"threadId":"T","itemId":"a%d","delta":%s}}`, turn, quote(text))
			say(`{"method":"item/completed","params":{"threadId":"T","item":{"type":"agentMessage","id":"a%d","text":%s}}}`, turn, quote(text))
			say(`{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"turn-%d","status":"completed","error":null}}}`, turn)
		}
		switch message.Method {
		case "initialize":
			reply(`{}`)
		case "model/list":
			reply(`{"data":[{"id":"gpt","displayName":"GPT","description":"","hidden":false,"supportedReasoningEfforts":[{"reasoningEffort":"low"}]},{"id":"old","hidden":true}]}`)
		case "thread/start", "thread/resume", "thread/fork":
			say(`{"method":"item/agentMessage/delta","params":{"threadId":"other","itemId":"x","delta":"ignored"}}`)
			reply(`{"model":"gpt","thread":{"id":"T"}}`)
			fmt.Fprintln(os.Stderr, message.Method, string(message.Params))
		case "skills/list":
			reply(`{"data":[{"skills":[{"name":"review","description":"Review","enabled":true}]}]}`)
		case "turn/start":
			turn++
			reply(fmt.Sprintf(`{"turn":{"id":"turn-%d"}}`, turn))
			say(`{"method":"turn/started","params":{"threadId":"T","turn":{"id":"turn-%d"}}}`, turn)
			if strings.Contains(string(message.Params), `"text":"write"`) {
				say(`{"method":"item/started","params":{"threadId":"T","item":{"type":"commandExecution","id":"c","command":"touch x","status":"inProgress","aggregatedOutput":null,"exitCode":null}}}`)
				say(`{"id":0,"method":"item/commandExecution/requestApproval","params":{"threadId":"T","turnId":"turn-%d","itemId":"c","command":"touch x","reason":"needs write"}}`, turn)
				continue
			}
			finish(string(message.Params))
		case "": // the answer to an approval
			say(`{"method":"serverRequest/resolved","params":{"threadId":"T","requestId":0}}`)
			say(`{"method":"item/completed","params":{"threadId":"T","item":{"type":"commandExecution","id":"c","command":"touch x","status":"completed","aggregatedOutput":"ok","exitCode":0}}}`)
			finish("result " + string(message.Result))
		}
	}
}

func fakeACP() {
	lines := bufio.NewScanner(os.Stdin)
	prompt, signedIn := "", os.Getenv("FAKE_HARNESS") != "cursor-agent"
	for lines.Scan() {
		var message struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
			Result json.RawMessage
		}
		_ = json.Unmarshal(lines.Bytes(), &message)
		if !signedIn && strings.HasPrefix(message.Method, "session/") {
			say(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"Authentication required"}}`, message.ID)
			continue
		}
		if os.Getenv("FAKE_HARNESS") == "cursor-agent" && !slices.Contains(os.Args, "--trust") && strings.HasPrefix(message.Method, "session/") {
			say(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32600,"message":"Workspace Trust Required"}}`, message.ID)
			continue
		}
		reply := func(id, result string) { say(`{"jsonrpc":"2.0","id":%s,"result":%s}`, id, result) }
		update := func(body string) {
			say(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"S","update":%s}}`, body)
		}
		switch message.Method {
		case "initialize":
			reply(string(message.ID), `{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"authMethods":[{"id":"web"},{"id":"cursor_login"}]}`)
		case "authenticate":
			signedIn = strings.Contains(string(message.Params), `"cursor_login"`) && os.Getenv("NO_OPEN_BROWSER") != ""
			reply(string(message.ID), `{}`)
		case "session/new":
			reply(string(message.ID), `{"sessionId":"S","models":{"currentModelId":"auto","availableModels":[{"modelId":"auto","name":"Auto"}]}}`)
		case "session/load":
			update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"replayed"}}`)
			reply(string(message.ID), `{}`)
		case "session/prompt":
			prompt = string(message.ID)
			update(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"hmm"}}`)
			update(`{"sessionUpdate":"tool_call","toolCallId":"c","title":"Edit x","kind":"edit","status":"pending","content":[{"type":"diff","path":"x","oldText":"a","newText":"b"}]}`)
			say(`{"jsonrpc":"2.0","id":7,"method":"session/request_permission","params":{"sessionId":"S","toolCall":{"toolCallId":"c","kind":"edit"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}`)
		case "":
			update(`{"sessionUpdate":"tool_call_update","toolCallId":"c","status":"completed"}`)
			update(fmt.Sprintf(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":%s}}`, quote(string(message.Result))))
			reply(prompt, `{"stopReason":"end_turn"}`)
		}
	}
}

func testStore(t *testing.T) *sqlite.DB {
	t.Helper()
	keys, err := contentcrypto.New("test", map[string][]byte{"test": make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(t.Context(), sqlite.Options{Path: filepath.Join(t.TempDir(), "test.db"), Keyring: keys})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func testManager(t *testing.T, store Store, dir string) *Manager {
	t.Helper()
	m, err := New(Options{Store: store, Dir: dir, Environ: os.Environ(), Secrets: []string{"MINDCTL_SECRET"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func testRepository(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kept.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, arguments := range [][]string{
		{"init", "--quiet", "--initial-branch=main"}, {"config", "user.name", "Test"}, {"config", "user.email", "test@example.com"},
		{"config", "commit.gpgSign", "false"}, {"add", "."}, {"commit", "--quiet", "-m", "first"},
	} {
		git(t, dir, arguments...)
	}
	return dir
}

func git(t *testing.T, dir string, arguments ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, arguments...)...)
	command.Env = agentEnv(os.Environ(), nil)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", arguments, output)
	}
	return strings.TrimSpace(string(output))
}

// eventually waits for a state and returns the thread and its items in it.
func eventually(t *testing.T, m *Manager, id, what string, reached func(Thread, []Item) bool) (Thread, []Item) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		m.mu.Lock()
		thread := m.threads[id]
		m.mu.Unlock()
		thread.op.Lock() // Lets a checkpoint finish.
		m.mu.Lock()
		view, items := thread.view(), thread.itemViews()
		settled := thread.capture == 0
		m.mu.Unlock()
		thread.op.Unlock()
		if settled && reached(view, items) {
			return view, items
		}
		if time.Now().After(deadline) {
			body, _ := json.MarshalIndent(items, "", " ")
			t.Fatalf("timed out waiting for %s; status %s, error %q, items %s", what, view.Status, view.Error, body)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func turns(count int) func(Thread, []Item) bool {
	return func(thread Thread, _ []Item) bool { return thread.Status == StatusIdle && thread.Turn == count }
}

func waiting(thread Thread, _ []Item) bool { return len(thread.Requests) > 0 }

func last(items []Item, kind string) Item {
	for index := len(items) - 1; index >= 0; index-- {
		if items[index].Kind == kind {
			return items[index]
		}
	}
	return Item{}
}

func newThread(t *testing.T, m *Manager, dir string, settings Settings) Thread {
	t.Helper()
	project, err := m.AddProject(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := m.CreateThread(NewThread{ProjectID: project.ID, Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	return thread
}

func send(t *testing.T, m *Manager, id, text string) {
	t.Helper()
	if _, err := m.Send(id, Message{Text: text}, false); err != nil {
		t.Fatal(err)
	}
}
