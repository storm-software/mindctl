package control

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveHarness runs real turns on the installed harness and its account.
// Run it with MINDCTL_LIVE_HARNESS=claude or =codex after a harness update.
func TestLiveHarness(t *testing.T) {
	name := os.Getenv("MINDCTL_LIVE_HARNESS")
	if name == "" {
		t.Skip("MINDCTL_LIVE_HARNESS is not set")
	}
	settings := Settings{Harness: name, Permission: Supervised, Model: os.Getenv("MINDCTL_LIVE_MODEL"), Effort: "low"}
	m := testManager(t, testStore(t), t.TempDir())
	thread := newThread(t, m, testRepository(t), settings)
	wait := func(what string, reached func(Thread, []Item) bool) (Thread, []Item) {
		t.Helper()
		for start := time.Now(); time.Since(start) < 90*time.Second; time.Sleep(50 * time.Millisecond) {
			m.mu.Lock()
			live := m.threads[thread.ID]
			view, items, settled := live.view(), live.itemViews(), live.capture == 0
			m.mu.Unlock()
			if settled && reached(view, items) {
				return view, items
			}
			if view.Error != "" {
				t.Fatalf("%s: %s", what, view.Error)
			}
		}
		t.Fatalf("timed out waiting for %s", what)
		return Thread{}, nil
	}
	send(t, m, thread.ID, "Remember the word heron. Run the shell command `echo hi > probe.txt` once, then reply with only: done")
	view, _ := wait("an approval", waiting)
	t.Logf("request: %+v", view.Requests[0])
	if err := m.Answer(thread.ID, Answer{RequestID: view.Requests[0].ID, Decision: Accept}); err != nil {
		t.Fatal(err)
	}
	view, items := wait("the first turn", turns(1))
	t.Logf("usage: %+v; commands: %d", view.Usage, len(m.threads[thread.ID].Commands))
	if changes := last(items, "changes"); len(changes.Changed) != 1 || changes.Changed[0].Path != "probe.txt" {
		t.Errorf("changes = %+v", changes)
	}
	send(t, m, thread.ID, "Remember the word walrus instead. Reply with only: ok")
	_, items = wait("the second turn", turns(2))
	if _, err := m.Rewind(thread.ID, last(items, "user").ID, false); err != nil {
		t.Fatal(err)
	}
	send(t, m, thread.ID, "Which single word did I ask you to remember? Reply with only that word.")
	view, items = wait("the turn after the rewind", turns(2))
	if answer := last(items, "assistant").Text; !strings.Contains(strings.ToLower(answer), "heron") {
		t.Errorf("after the rewind the agent answered %q", answer)
	}
	if view.Handoff || last(items, "user").Head == "" && name == "claude" {
		t.Errorf("the rewind did not use the harness's own history: %+v", view)
	}
	send(t, m, thread.ID, "Count from 1 to 400, one number per line, without tools.")
	wait("output", func(thread Thread, items []Item) bool {
		return thread.Status == StatusRunning && thread.Turn == 3 && len(last(items, "assistant").Text) > 20
	})
	if err := m.Interrupt(thread.ID); err != nil {
		t.Fatal(err)
	}
	_, items = wait("the interrupt", turns(3))
	if notice := last(items, "notice"); notice.Text != "Stopped." {
		t.Errorf("notice = %+v", notice)
	}
	m.mu.Lock()
	kept := m.threads[thread.ID].attached != nil
	m.mu.Unlock()
	if !kept {
		t.Error("the interrupt ended the session")
	}
}

// TestLiveTTY goes on with a real session in the harness's own interface, and
// then without it. It runs like TestLiveHarness.
func TestLiveTTY(t *testing.T) {
	name := os.Getenv("MINDCTL_LIVE_HARNESS")
	if name == "" {
		t.Skip("MINDCTL_LIVE_HARNESS is not set")
	}
	warmUp, shows := ttyWarmUp, pasteShows
	ttyWarmUp, pasteShows = 5*time.Second, 5*time.Second // As outside of tests.
	t.Cleanup(func() { ttyWarmUp, pasteShows = warmUp, shows })
	m := testManager(t, testStore(t), t.TempDir())
	thread := newThread(t, m, testRepository(t), Settings{Harness: name, Permission: Supervised, Model: os.Getenv("MINDCTL_LIVE_MODEL"), Effort: "low"})
	output := func() string {
		m.mu.Lock()
		defer m.mu.Unlock()
		if opened := m.threads[thread.ID].tty; opened != nil {
			return string(opened.output)
		}
		return ""
	}
	until := func(what string, reached func() bool) {
		t.Helper()
		for start := time.Now(); !reached(); time.Sleep(100 * time.Millisecond) {
			if time.Since(start) > 90*time.Second {
				t.Fatalf("timed out waiting for %s; the terminal shows %q", what, output())
			}
		}
	}
	reply := func(count int) string {
		t.Helper()
		var text string
		until("a reply", func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			live := m.threads[thread.ID]
			if live.Error != "" {
				t.Fatal(live.Error)
			}
			text = last(live.itemViews(), "assistant").Text
			return live.Status == StatusIdle && live.Turn == count
		})
		return strings.ToLower(text)
	}
	send(t, m, thread.ID, "Remember the word heron. Reply with only: ok")
	reply(1)
	if err := m.OpenTTY(thread.ID, ""); err != nil {
		t.Fatal(err)
	}
	// It asks first whether to trust the folder. Claude Code starts on "No".
	confirm := "\r"
	if name == "claude" {
		confirm = "\x1b[B\r"
	}
	until("the question about the folder", func() bool { return strings.Contains(output(), "trust") })
	time.Sleep(time.Second)
	if err := m.TypeTTY(thread.ID, confirm); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Second) // Codex gives no sign when it is up.
	// The reply is not in the message, so that the screen shows when it came.
	send(t, m, thread.ID, "Also remember the word walrus. Reply with only the word ACK followed by the number 40 plus 2, without a space.")
	until("the answer in the terminal", func() bool { return strings.Contains(output(), "ACK42") })
	time.Sleep(3 * time.Second)
	if err := m.CloseTTY(thread.ID); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	turn := m.threads[thread.ID].Turn
	m.mu.Unlock()
	send(t, m, thread.ID, "Which two words did I ask you to remember? Reply with only those.")
	if answer := reply(turn + 1); !strings.Contains(answer, "heron") || !strings.Contains(answer, "walrus") {
		t.Errorf("after the terminal the agent answered %q", answer)
	}
}
