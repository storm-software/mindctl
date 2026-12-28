package control

import (
	"crypto/rand"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxCommands = 50
	// maxTerminal is how much of a command's latest output is kept.
	maxTerminal    = 256 << 10
	terminalBeat   = 50 * time.Millisecond
	terminalLinger = 500 * time.Millisecond
	interruptKey   = "\x03"
)

// TerminalCommand is one command run in a thread's terminal. The commands live
// in memory only: they are the user's, and their output can hold secrets.
type TerminalCommand struct {
	ID      string `json:"id"`
	Command string `json:"command"`
	Output  string `json:"output"`
	// Line is the last line of the output while the command can still change
	// it, such as a prompt or a progress bar.
	Line string `json:"line"`
	// ExitCode is set once the command ended.
	ExitCode *int `json:"exitCode,omitempty"`
}

// terminal is the shell of one thread. Every command runs in a shell of its
// own, which hands its folder and exported variables to the next.
type terminal struct {
	commands []*command
	shell    shellState
}

type shellState struct{ cwd, exports string }

type command struct {
	TerminalCommand
	tty     io.ReadWriteCloser
	process *exec.Cmd
	exited  chan struct{}

	// mu guards what follows. It is taken after Manager.mu.
	mu      sync.Mutex
	screen  screen
	output  []byte
	pending []byte // not published yet
	beat    bool   // a publish is due
}

func (c *command) view() TerminalCommand {
	c.mu.Lock()
	defer c.mu.Unlock()
	view := c.TerminalCommand
	view.Output, view.Line = strings.ToValidUTF8(string(c.output), ""), string(c.screen.line)
	return view
}

func tailOf(text []byte) []byte {
	if len(text) <= maxTerminal {
		return text
	}
	return slices.Clone(text[len(text)-maxTerminal:])
}

func (t *thread) terminalViews() []TerminalCommand {
	views := []TerminalCommand{}
	for _, c := range t.terminal.commands {
		views = append(views, c.view())
	}
	return views
}

func (t *thread) runningCommand() *command {
	if count := len(t.terminal.commands); count > 0 && t.terminal.commands[count-1].ExitCode == nil {
		return t.terminal.commands[count-1]
	}
	return nil
}

// Terminal takes what the user typed: a line for the running command or, when
// there is none, a new command. "\x03" interrupts the running command.
func (m *Manager) Terminal(id, input string) error {
	if err := m.owned(id); err != nil {
		return err
	}
	if len(input) > maxText {
		return fail("the input is too long")
	}
	m.mu.Lock()
	t := m.threads[id]
	if t == nil || m.closed {
		m.mu.Unlock()
		return errNoThread
	}
	if running := t.runningCommand(); running != nil {
		m.mu.Unlock()
		if err := running.send(input); err != nil {
			return fail("the command no longer takes input")
		}
		return nil
	}
	line := strings.TrimRight(input, "\r\n")
	if input == interruptKey || strings.TrimSpace(line) == "" {
		m.mu.Unlock()
		return nil
	}
	started := &command{TerminalCommand: TerminalCommand{ID: rand.Text(), Command: line}, exited: make(chan struct{})}
	state := t.terminal.shell
	if info, err := os.Stat(state.cwd); state.cwd == "" || err != nil || !info.IsDir() {
		state.cwd = t.Cwd
	}
	// Started while holding mu, so that two commands cannot run at once.
	result, err := started.start(m.env, state)
	if err != nil {
		m.mu.Unlock()
		return fail("could not start a shell: " + err.Error())
	}
	t.terminal.commands = append(t.terminal.commands, started)
	if extra := len(t.terminal.commands) - maxCommands; extra > 0 {
		t.terminal.commands = slices.Clone(t.terminal.commands[extra:])
	}
	m.publish(id, map[string]any{"type": "terminal", "command": started.view()})
	m.work.Go(func() { m.follow(t, started, result) })
	m.mu.Unlock()
	return nil
}

// follow records a command's output until it ends.
func (m *Manager) follow(t *thread, c *command, result func() shellState) {
	read := make(chan struct{})
	go func() {
		defer close(read)
		chunk := make([]byte, 32<<10)
		for {
			count, err := c.tty.Read(chunk)
			if count > 0 {
				m.recordOutput(t, c, chunk[:count])
			}
			if err != nil {
				return // A terminal reports its end as an error.
			}
		}
	}()
	state := result()
	_ = c.process.Wait()
	close(c.exited)
	// What it left running in the background may hold the terminal open.
	select {
	case <-read:
	case <-time.After(terminalLinger):
	}
	_ = c.tty.Close()

	code := exitCode(c.process.ProcessState)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishOutput(t, c)
	c.ExitCode = &code
	if state.cwd != "" {
		t.terminal.shell = state
	}
	m.publish(t.ID, map[string]any{"type": "terminal", "command": c.view()})
}

func (m *Manager) recordOutput(t *thread, c *command, chunk []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := c.screen.write(chunk)
	c.output = tailOf(append(c.output, lines...))
	c.pending = tailOf(append(c.pending, lines...))
	if !c.beat {
		c.beat = true
		time.AfterFunc(terminalBeat, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.publishOutput(t, c)
		})
	}
}

// publishOutput sends what was written since the last time. The caller holds
// mu.
func (m *Manager) publishOutput(t *thread, c *command) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.beat {
		return
	}
	m.publish(t.ID, map[string]any{
		"type": "terminalOutput", "id": c.ID, "text": strings.ToValidUTF8(string(c.pending), ""), "line": string(c.screen.line),
	})
	c.pending, c.beat = nil, false
}

// closeTerminal ends the running command, if any, and forgets the rest. The
// caller holds mu, and calls the result after releasing it.
func (t *thread) closeTerminal() func() {
	running := t.runningCommand()
	t.terminal = terminal{}
	return func() {
		if running != nil {
			killGroup(running.process)
			select {
			case <-running.exited:
			case <-time.After(2 * time.Second):
			}
		}
	}
}
