//go:build !windows

package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/inference"
)

func init() { ttyWarmUp, pasteShows = 500*time.Millisecond, 2*time.Second }

type ttyMessage struct {
	Type       string
	ID         string
	Seq        int64
	Data       []byte
	Cols, Rows int
	TTY        *struct {
		Seq  int64
		Data []byte
	}
}

// ttyScreen follows a thread as a viewer does, and checks the numbering.
type ttyScreen struct {
	t    *testing.T
	sub  *Subscription
	text string
	seq  int64
}

func watchTTY(t *testing.T, m *Manager, id string) *ttyScreen {
	t.Helper()
	sub, err := m.Subscribe(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Unsubscribe(sub) })
	return &ttyScreen{t: t, sub: sub}
}

func (s *ttyScreen) until(text string) {
	s.t.Helper()
	deadline := time.After(10 * time.Second)
	for !strings.Contains(s.text, text) {
		select {
		case body := <-s.sub.C:
			var message ttyMessage
			if json.Unmarshal(body, &message) != nil { // Of another shape.
				continue
			}
			switch {
			case message.Type == "snapshot" && message.TTY != nil:
				s.text, s.seq = string(message.TTY.Data), message.TTY.Seq
			case message.Type == "tty":
				if s.seq+int64(len(message.Data)) != message.Seq {
					s.t.Fatalf("after %d came %d bytes up to %d", s.seq, len(message.Data), message.Seq)
				}
				s.text, s.seq = s.text+string(message.Data), message.Seq
			}
		case <-deadline:
			s.t.Fatalf("timed out waiting for %q in %q", text, s.text)
		}
	}
}

func openTTY(t *testing.T, m *Manager, id string) {
	t.Helper()
	if err := m.OpenTTY(id, ""); err != nil {
		t.Fatal(err)
	}
}

func typeTTY(t *testing.T, m *Manager, id, input string) {
	t.Helper()
	if err := m.TypeTTY(id, input); err != nil {
		t.Fatal(err)
	}
}

func TestTTY(t *testing.T) {
	t.Setenv("MINDCTL_SECRET", "hidden")
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "hi")
	thread, _ = eventually(t, m, thread.ID, "the turn", turns(1))

	// The headless session has ended when the interface starts.
	m.mu.Lock()
	headless := m.threads[thread.ID].attached.session.(*claudeSession).exited
	m.mu.Unlock()
	index := slices.IndexFunc(m.kinds, func(kind harness) bool { return kind.ID == "claude" })
	command := m.kinds[index].interactive
	m.kinds[index].interactive = func(options openOptions) ([]string, string, error) {
		select {
		case <-headless:
		default:
			t.Error("two writers have the session")
		}
		return command(options)
	}
	openTTY(t, m, thread.ID)
	openTTY(t, m, thread.ID) // Does nothing.
	screen := watchTTY(t, m, thread.ID)
	screen.until("--resume native] [term xterm-256color] [secret ]")
	if view, _ := eventually(t, m, thread.ID, "the terminal", func(thread Thread, _ []Item) bool { return thread.TTY }); view.Native != "native" {
		t.Fatalf("native = %q", view.Native)
	}

	typeTTY(t, m, thread.ID, "one\rtwo\r")
	screen.until(`[got "two"]`)
	if strings.Index(screen.text, `[got "one"]`) > strings.Index(screen.text, `[got "two"]`) {
		t.Fatalf("out of order: %q", screen.text)
	}
	late := watchTTY(t, m, thread.ID)
	late.until(`[got "two"]`)
	if late.text != screen.text || late.seq != screen.seq {
		t.Fatalf("a late viewer got %q", late.text)
	}

	// The smallest viewer sets the size, until it leaves.
	resize := func(viewer string, cols, rows int) {
		t.Helper()
		if err := m.ResizeTTY(thread.ID, viewer, cols, rows); err != nil {
			t.Fatal(err)
		}
	}
	resize("desk", 200, 50)
	screen.until("[size 200x50]")
	resize("phone", 60, 70)
	screen.until("[size 60x50]")
	screen.text = ""
	resize("phone", 0, 0)
	screen.until("[size 200x50]")
	screen.text = ""
	resize("other desk", 200, 50) // The size is the same, and it still draws again.
	screen.until("[size 200x49]")
	screen.until("[size 200x50]")
	for _, size := range [][2]int{{1, 50}, {80, 0}, {5000, 50}, {-1, -1}} {
		if m.ResizeTTY(thread.ID, "desk", size[0], size[1]) == nil {
			t.Errorf("took the size %v", size)
		}
	}

	// A message waits for the message box, and cannot type keys of its own.
	send(t, m, thread.ID, "!first\x1b[201~\rrm x")
	time.Sleep(100 * time.Millisecond)
	if strings.Contains(screen.text, "first") {
		t.Fatal("typed into something else than the message box")
	}
	typeTTY(t, m, thread.ID, "trust\r")
	screen.until("[ready]")
	ready := time.Now()
	screen.until(`[got "\x1b[200~ !first[201~rm x\x1b[201~"]`)
	if waited := time.Since(ready); waited < ttyWarmUp-100*time.Millisecond {
		t.Errorf("typed %v after the start, when the agent may lose the Enter", waited)
	}
	if err := m.Interrupt(thread.ID); err != nil {
		t.Fatal(err)
	}
	typeTTY(t, m, thread.ID, "\r")
	screen.until(`[got "\x1b"]`)
	if _, err := m.Send(thread.ID, Message{Files: []File{{Name: "x.png", Type: "image/png", URL: "data:image/png;base64,AAAA"}}}, false); err == nil {
		t.Error("an image was sent to a terminal")
	}

	// What would need the headless session is refused.
	if err := m.UpdateThread(thread.ID, Changes{Settings: &thread.Settings}); err != errTTYOpen {
		t.Errorf("settings: %v", err)
	}
	if _, err := m.ForkThread(thread.ID, ""); err != errTTYOpen {
		t.Errorf("fork: %v", err)
	}
	_, items := eventually(t, m, thread.ID, "rest", func(thread Thread, _ []Item) bool { return thread.Status == StatusIdle })
	if _, err := m.Rewind(thread.ID, last(items, "user").ID, false); err != errTTYOpen {
		t.Errorf("rewind: %v", err)
	}

	// Closing it gives the session back.
	if err := m.CloseTTY(thread.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.TypeTTY(thread.ID, "x"); err != errNoTTY {
		t.Errorf("typed into a closed terminal: %v", err)
	}
	send(t, m, thread.ID, "back")
	_, items = eventually(t, m, thread.ID, "a headless turn", func(thread Thread, items []Item) bool {
		return !thread.TTY && thread.Status == StatusIdle && strings.Contains(last(items, "assistant").Text, "text back")
	})
	if text := last(items, "assistant").Text; !strings.Contains(text, "--print") || !strings.Contains(text, "--resume native") {
		t.Errorf("the headless session did not resume: %q", text)
	}
	// The harness has no point to cut at that keeps what the terminal added.
	if head := last(items, "user").Head; head != "" {
		t.Errorf("a rewind would lose the terminal's turns: %q", head)
	}
}

// A question of the agent can look like a message box. Enter would answer it.
func TestTTYDoesNotAnswerQuestions(t *testing.T) {
	m, thread := setup(t, claude)
	openTTY(t, m, thread.ID)
	screen := watchTTY(t, m, thread.ID)
	typeTTY(t, m, thread.ID, "ask\r")
	screen.until("[asking]")
	send(t, m, thread.ID, "hello")
	eventually(t, m, thread.ID, "the refusal", func(thread Thread, items []Item) bool {
		return thread.Status == StatusIdle && last(items, "error").Text == errNotTaken.Error()
	})
	typeTTY(t, m, thread.ID, "mine\r")
	screen.until("mine")
	if strings.Contains(screen.text, `hello\x1b[201~"]`) {
		t.Fatalf("the message was entered: %q", screen.text)
	}
}

func TestPasteShows(t *testing.T) {
	text := "Say it once,\nthen reply with ACK."
	for output, want := range map[string]bool{
		"\x1b[3G❯\u00a0Say it once,\r\n  then \x1b[9Greply\x1b[m with │\r\n│ ACK.": true,
		"[Pasted text #1 +40 lines]":              true,
		"Trust this folder?\r\n❯ No, exit":        false,
		"\x1b]0;then reply with ACK.\a? for help": false,
		"": false,
	} {
		if got := shows([]byte(output), text); got != want {
			t.Errorf("shows(%q) = %v", output, got)
		}
	}
}

func TestTTYEnds(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "wait")
	eventually(t, m, thread.ID, "work", func(_ Thread, items []Item) bool { return last(items, "assistant").Text == "waiting" })
	if err := m.OpenTTY(thread.ID, ""); err != errTTYWorking {
		t.Fatalf("opened during a turn: %v", err)
	}
	if err := m.Stop(thread.ID); err != nil {
		t.Fatal(err)
	}
	openTTY(t, m, thread.ID)
	typeTTY(t, m, thread.ID, "exit\r")
	eventually(t, m, thread.ID, "the end", func(thread Thread, _ []Item) bool { return !thread.TTY })

	openTTY(t, m, thread.ID)
	m.mu.Lock()
	opened := m.threads[thread.ID].tty
	m.mu.Unlock()
	if err := m.DeleteThread(thread.ID, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-opened.exited:
	default:
		t.Fatal("the terminal outlived its thread")
	}
}

// A new thread has no session yet, so mindctl names it, and gives the name up
// if nothing was said there.
func TestTTYOfNewThreads(t *testing.T) {
	m, thread := setup(t, claude)
	if err := m.OpenTTY(thread.ID, "-do it"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	native := m.threads[thread.ID].Native
	m.mu.Unlock()
	watchTTY(t, m, thread.ID).until("--session-id " + native + " -- -do it]")
	if err := m.CloseTTY(thread.ID); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	native = m.threads[thread.ID].Native
	m.mu.Unlock()
	if native != "" {
		t.Fatalf("kept the session %q, which the harness does not have", native)
	}

	settings := Settings{Harness: "codex", Permission: Supervised}
	codex := newThread(t, m, testRepository(t), settings)
	if err := m.OpenTTY(codex.ID, ""); err != errTTYHistory {
		t.Fatalf("a new Codex thread: %v", err)
	}
	send(t, m, codex.ID, "hi")
	eventually(t, m, codex.ID, "the turn", turns(1))
	fork, err := m.ForkThread(codex.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	openTTY(t, m, fork.ID)
	watchTTY(t, m, fork.ID).until("resume T --no-daemon --sandbox read-only --ask-for-approval on-request]")

	cursor := newThread(t, m, testRepository(t), Settings{Harness: "cursor", Permission: Supervised})
	if err := m.OpenTTY(cursor.ID, ""); err == nil {
		t.Fatal("Cursor's interface has another history")
	}
}

// What is said in the terminal joins the transcript once, whoever said it.
func TestTTYTranscript(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "hi")
	thread, items := eventually(t, m, thread.ID, "the turn", turns(1))
	chat := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: "native"}}
	chat.history = []inference.Item{said("user", "hi"), said("assistant", last(items, "assistant").Text)}
	first := routedTranscript(t, m, thread.ID) + "\nnotice Continued in the agent's terminal."

	openTTY(t, m, thread.ID)
	chat.ask([]inference.Item{said("user", "typed there")}, said("assistant", "sure"))
	want := first + "\nuser typed there\nassistant sure"
	if got := routedTranscript(t, m, thread.ID); got != want {
		t.Fatalf("transcript:\n%s\n\nwant:\n%s", got, want)
	}

	typeTTY(t, m, thread.ID, "trust\r")
	send(t, m, thread.ID, "sent from  the composer")
	watchTTY(t, m, thread.ID).until("composer")
	eventually(t, m, thread.ID, "the message", func(thread Thread, _ []Item) bool { return thread.Status == StatusRunning })
	chat.ask([]inference.Item{said("user", "sent from  the composer")}, said("assistant", "got it"))
	want += "\nuser sent from  the composer\nassistant got it"
	view, _ := eventually(t, m, thread.ID, "rest", turns(3))
	if got := routedTranscript(t, m, thread.ID); got != want {
		t.Fatalf("transcript:\n%s\n\nwant:\n%s", got, want)
	}
	if view.Model != thread.Model {
		t.Errorf("the terminal changed the model to %q", view.Model)
	}

	// Headless turns in between are not repeated by the next terminal.
	if err := m.CloseTTY(thread.ID); err != nil {
		t.Fatal(err)
	}
	send(t, m, thread.ID, "headless")
	_, items = eventually(t, m, thread.ID, "the headless turn", turns(4))
	chat.history = append(chat.history, said("user", "headless"), said("assistant", last(items, "assistant").Text))
	want = routedTranscript(t, m, thread.ID) + "\nnotice Continued in the agent's terminal.\nuser again\nassistant yes"
	openTTY(t, m, thread.ID)
	chat.ask([]inference.Item{said("user", "again")}, said("assistant", "yes"))
	if got := routedTranscript(t, m, thread.ID); got != want {
		t.Fatalf("transcript:\n%s\n\nwant:\n%s", got, want)
	}
	if threads := m.routedThreads(); len(threads) != 1 {
		t.Errorf("the terminal shows as another thread: %+v", threads)
	}
}

func TestCodexCannotCutBeforeATerminal(t *testing.T) {
	items := []*Item{{Kind: "user", NativeTurn: "a"}, {Kind: "notice", NativeTurn: ttyTurn}, {Kind: "user"}, {Kind: "user", NativeTurn: "b"}, {Kind: "user"}}
	for index, want := range map[int]string{1: "a", 2: "", 3: "", 4: "b"} {
		if got := cutAtTurn(items, index); got != want {
			t.Errorf("cut before %d at %q, want %q", index, got, want)
		}
	}
}
