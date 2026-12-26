package control

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestScreen(t *testing.T) {
	for name, test := range map[string]struct {
		chunks     []string
		done, line string
	}{
		"lines":               {[]string{"one\r\ntwo\r\n"}, "one\ntwo\n", ""},
		"a progress bar":      {[]string{"10%\r", "100%"}, "", "100%"},
		"a shorter redraw":    {[]string{"loading\r\x1b[Kok\n"}, "ok\n", ""},
		"colors and a title":  {[]string{"\x1b]0;title\x07\x1b[1;31mred\x1b[0m\n"}, "red\n", ""},
		"split sequences":     {[]string{"a\x1b", "[3", "1mb\xc3", "\xa9\n"}, "abé\n", ""},
		"a string terminator": {[]string{"\x1b]8;;http://x\x1b\\link\n"}, "link\n", ""},
		"backspace":           {[]string{"ab\bc\n"}, "ac\n", ""},
		"a charset":           {[]string{"\x1b(Bplain\n"}, "plain\n", ""},
		"a prompt":            {[]string{"Name: "}, "", "Name: "},
	} {
		s, done := &screen{}, ""
		for _, chunk := range test.chunks {
			done += s.write([]byte(chunk))
		}
		if done != test.done || string(s.line) != test.line {
			t.Errorf("%s: got %q and line %q", name, done, string(s.line))
		}
	}
	s := &screen{}
	if done := s.write([]byte(strings.Repeat("x", maxLine+5))); len(done) != maxLine || len(s.line) != 5 {
		t.Errorf("an endless line gave %d and kept %d", len(done), len(s.line))
	}
}

func terminalOf(m *Manager, id string) []TerminalCommand {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.threads[id].terminalViews()
}

func untilTerminal(t *testing.T, m *Manager, id, what string, reached func(TerminalCommand) bool) TerminalCommand {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		commands := terminalOf(m, id)
		if len(commands) > 0 && reached(commands[len(commands)-1]) {
			return commands[len(commands)-1]
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %+v", what, commands)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a Unix shell")
	}
	t.Setenv("MINDCTL_SECRET", "hidden")
	m, thread := setup(t, claude)
	ended := func(c TerminalCommand) bool { return c.ExitCode != nil }
	run := func(line string) TerminalCommand {
		t.Helper()
		if err := m.Terminal(thread.ID, line+"\n"); err != nil {
			t.Fatal(err)
		}
		c := untilTerminal(t, m, thread.ID, line, ended)
		if c.Command != line {
			t.Fatalf("ran %q, not %q", c.Command, line)
		}
		return c
	}
	if c := run("cat kept.txt; exit 3"); c.Output != "original\n" || *c.ExitCode != 3 {
		t.Fatalf("command = %+v", c)
	}
	if c := run(`mkdir -p sub && cd sub && export GREETING="hi 'there'"`); *c.ExitCode != 0 || c.Output != "" {
		t.Fatalf("command = %+v", c)
	}
	c := run(`basename "$PWD"; echo "$GREETING"; echo "[$MINDCTL_SECRET$MINDCTL_SHELL_EXPORTS]"; test -t 1 && echo tty`)
	if c.Output != "sub\nhi 'there'\n[]\ntty\n" {
		t.Fatalf("the shell's state did not carry over: %q", c.Output)
	}
	// A folder that is gone falls back to the thread's.
	if run(`rmdir "$PWD"`); *run("test -f kept.txt").ExitCode != 0 {
		t.Fatal("the next command did not start in the thread's folder")
	}

	// A prompt shows before its line ends, and takes the next input.
	if err := m.Terminal(thread.ID, `printf 'Name: '; read name; echo "Hello $name"`); err != nil {
		t.Fatal(err)
	}
	untilTerminal(t, m, thread.ID, "the prompt", func(c TerminalCommand) bool { return c.Line == "Name: " })
	if err := m.Terminal(thread.ID, "Ada\n"); err != nil {
		t.Fatal(err)
	}
	if c := untilTerminal(t, m, thread.ID, "the answer", ended); !strings.HasSuffix(c.Output, "Hello Ada\n") {
		t.Fatalf("command = %+v", c)
	}

	if err := m.Terminal(thread.ID, "echo ready; sleep 60"); err != nil {
		t.Fatal(err)
	}
	untilTerminal(t, m, thread.ID, "the command", func(c TerminalCommand) bool { return c.Output == "ready\n" })
	// Bash loses an interrupt that arrives while it starts a program, so press
	// again as a user would.
	interrupted := func(c TerminalCommand) bool {
		if !ended(c) {
			_ = m.Terminal(thread.ID, "\x03")
		}
		return ended(c)
	}
	if c := untilTerminal(t, m, thread.ID, "the interrupt", interrupted); *c.ExitCode != 130 {
		t.Fatalf("command = %+v", c)
	}
	// With nothing running these do nothing.
	count := len(terminalOf(m, thread.ID))
	for _, input := range []string{"\x03", "\n", "  \n"} {
		if err := m.Terminal(thread.ID, input); err != nil || len(terminalOf(m, thread.ID)) != count {
			t.Fatalf("input %q: %v", input, err)
		}
	}

	// Endless output is cut at the front, and deleting the thread ends it.
	if err := m.Terminal(thread.ID, "yes mindctl"); err != nil {
		t.Fatal(err)
	}
	untilTerminal(t, m, thread.ID, "much output", func(c TerminalCommand) bool { return len(c.Output) == maxTerminal })
	m.mu.Lock()
	running := m.threads[thread.ID].runningCommand()
	m.mu.Unlock()
	if err := m.DeleteThread(thread.ID, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-running.exited:
	default:
		t.Fatal("the command outlived its thread")
	}
}
