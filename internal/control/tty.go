package control

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// viewerExpiry forgets a viewer that went away without saying so. Viewers
	// repeat their size well within it.
	viewerExpiry = 90 * time.Second
	// typedGrace is how long a typed message may take to reach the router. The
	// requests of an agent that does not use this router never do.
	typedGrace = 15 * time.Second
	// pasteSettle lets the agent take in a paste before Enter sends it.
	pasteSettle = 300 * time.Millisecond
	escapeKey   = "\x1b"
	// ttyTurn marks where a conversation went on in the terminal. The points
	// before it cannot be cut to from after it.
	ttyTurn = "tty"
)

var (
	errTTYOpen    = fail("the agent's terminal is open; close it first")
	errNoTTY      = fail("the agent's terminal is not open")
	errTTYWorking = fail("the agent is working; stop it or wait before opening its terminal")
	errNotTaken   = fail("the agent's terminal did not take the message; look at what it shows, then send it again")
	errTTYHistory = fail("send the agent a message first; then its terminal can continue from there")

	pasteOn, pasteOff = []byte("\x1b[?2004h"), []byte("\x1b[?2004l")
)

// ttyWarmUp is how long a harness may take from its message box to where it
// reads all keys. Claude Code 2.1 keeps what is typed before that, but not the
// Enter after it.
// ponytail: a fixed time, up to 3 s were seen; a sign from the harness if one ever tells.
var ttyWarmUp = 5 * time.Second

// pasteShows is how long a paste may take to show in the message box.
var pasteShows = 5 * time.Second

// drawing is what a terminal does not show as text: escape sequences, control
// characters, and the space and frame around the text.
var drawing = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()].|\x1b.|[\s\x{a0}\x00-\x1f\x{2500}-\x{257f}]+`)

// shows reports whether output has the end of a pasted text, or the mark that
// harnesses show for a long one.
func shows(output []byte, text string) bool {
	drawn, end := drawing.ReplaceAllString(string(output), ""), []rune(drawing.ReplaceAllString(text, ""))
	return strings.Contains(drawn, string(end[max(0, len(end)-12):])) || strings.Contains(drawn, "[Pasted")
}

type ttySize struct{ cols, rows int }

// tty is a harness's own interface, running in a terminal that mindctl owns.
// Its output lives in memory only, because it can hold secrets.
type tty struct {
	id      string
	file    *os.File
	process *exec.Cmd
	exited  chan struct{} // closed once the thread no longer has it
	writing sync.Mutex    // keeps input whole

	// Guarded by Manager.mu.
	output  []byte // the end of what was published
	seq     int64  // how many bytes were published
	size    ttySize
	viewers map[string]viewer
	fresh   bool // no exchange of this terminal has been seen yet
	typed   typedMessage
	before  Thread // to return to, if the harness never saved the session
	created bool   // it runs in a session that did not exist before

	// mu guards what follows. It is taken after Manager.mu.
	mu      sync.Mutex
	pending []byte
	beat    bool // a publish is due
	recent  []byte
	ready   bool      // the agent takes a paste, so its message box is up
	warm    time.Time // when it has started, once ready
	pasted  []byte    // what was written since the last paste, until it shows
	pasting bool
}

type viewer struct {
	ttySize
	seen time.Time
}

// typedMessage is a message that was typed for the user, and is not in the
// agent's requests yet.
type typedMessage struct{ id, text string }

// view is what a new viewer needs. The caller holds Manager.mu.
func (y *tty) view() map[string]any {
	return map[string]any{"id": y.id, "seq": y.seq, "data": base64.StdEncoding.EncodeToString(y.output), "cols": y.size.cols, "rows": y.size.rows}
}

func (y *tty) isReady() bool {
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.ready && !time.Now().Before(y.warm)
}

func (y *tty) write(input string) error {
	y.writing.Lock()
	defer y.writing.Unlock()
	if _, err := io.WriteString(y.file, input); err != nil {
		return errNoTTY
	}
	return nil
}

// OpenTTY continues a thread in its harness's own interface. The headless
// session ends first, because two writers would break the conversation. With a
// prompt, that is the first message there.
func (m *Manager) OpenTTY(id, prompt string) error {
	if err := m.owned(id); err != nil {
		return err
	}
	m.mu.Lock()
	t, err := m.find(id)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	t.op.Lock()
	defer t.op.Unlock()
	m.record(t)
	m.mu.Lock()
	kind, err := m.harness(t.Harness)
	switch {
	case err != nil:
	case m.closed || m.threads[id] != t:
		err = errNoThread
	case t.tty != nil:
		m.mu.Unlock()
		return nil
	case kind.interactive == nil || !ttySupported:
		err = fail(kind.Name + " has no terminal that mindctl can open")
	case t.Status != StatusIdle:
		err = errTTYWorking
	case t.Handoff:
		err = errTTYHistory
	}
	pin := ""
	if err == nil {
		pin, err = m.pinURL(t)
	}
	if err != nil {
		m.mu.Unlock()
		return err
	}
	options := openOptions{Pin: pin, Settings: t.Settings, Cwd: t.Cwd, Env: m.threadEnv(t), Resume: t.Native, ResumeAt: t.ResumeAt, Fork: t.Fork}
	before, attached := t.Thread, m.detach(t)
	m.mu.Unlock()
	attached.end()

	if info, err := os.Stat(options.Cwd); err != nil || !info.IsDir() {
		return fail("the thread's folder " + options.Cwd + " no longer exists")
	}
	arguments, native, err := kind.interactive(options)
	if err != nil {
		return err
	}
	if prompt != "" {
		arguments = append(arguments, "--", prompt)
	}
	opened := &tty{id: rand.Text(), exited: make(chan struct{}), size: ttySize{120, 40}, viewers: map[string]viewer{}, fresh: true,
		before: before, created: native != options.Resume}
	opened.process = exec.Command(arguments[0], arguments[1:]...)
	opened.process.Dir = options.Cwd
	opened.process.Env = append(append([]string{}, options.Env...), "TERM=xterm-256color", "COLORTERM=truecolor")

	// Started while holding mu, so that it cannot outlive Close.
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errNoThread
	}
	if opened.file, err = startTTY(opened.process, opened.size); err != nil {
		return fail("could not start " + kind.Name + ": " + err.Error())
	}
	m.dropRouted(native)
	t.tty, t.TTY, t.Native, t.Fork, t.ResumeAt, t.Head, t.Error = opened, true, native, false, "", "", ""
	m.addItem(t, Item{Kind: "notice", Status: itemDone, Text: "Continued in the agent's terminal.", NativeTurn: ttyTurn})
	m.touch(t)
	m.publishTTY(t, opened, nil)
	m.work.Go(func() { m.followTTY(t, opened) })
	return nil
}

// followTTY records the output until the harness ends, and then gives the
// thread back to the headless session.
func (m *Manager) followTTY(t *thread, y *tty) {
	read := make(chan struct{})
	go func() {
		defer close(read)
		chunk := make([]byte, 32<<10)
		for {
			count, err := y.file.Read(chunk)
			if count > 0 {
				m.recordTTY(t, y, chunk[:count])
			}
			if err != nil {
				return // A terminal reports its end as an error.
			}
		}
	}()
	_ = y.process.Wait()
	// What it left running in the background may hold the terminal open.
	select {
	case <-read:
	case <-time.After(terminalLinger):
	}
	killGroup(y.process)
	_ = y.file.Close()

	m.mu.Lock()
	defer m.mu.Unlock()
	defer close(y.exited)
	m.flushTTY(t, y)
	if y.created && y.fresh && sessionFolder(t.Harness, t.Native) == "" {
		// Nothing was said there, so the harness did not keep the session.
		t.Native, t.Fork, t.ResumeAt, t.Head = y.before.Native, y.before.Fork, y.before.ResumeAt, y.before.Head
	}
	t.tty, t.TTY, t.flights = nil, false, nil
	m.rest(t)
	if m.threads[t.ID] != t {
		return
	}
	m.touch(t)
	m.advanceSoon(t)
}

// advanceSoon sends the next queued message, if the thread can take it. The
// caller holds mu.
func (m *Manager) advanceSoon(t *thread) {
	if !m.closed {
		m.work.Go(func() { m.advance(t) })
	}
}

func (m *Manager) recordTTY(t *thread, y *tty, chunk []byte) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.pending = tailOf(append(y.pending, chunk...))
	if y.pasting {
		y.pasted = tailOf(append(y.pasted, chunk...))
	}
	// The sequence may be split between two reads.
	y.recent = append(y.recent, chunk...)
	on, off := bytes.LastIndex(y.recent, pasteOn), bytes.LastIndex(y.recent, pasteOff)
	if on != off {
		was := y.ready
		if y.ready = on > off; y.ready && !was {
			// A question at the start can have one too, so each start counts.
			y.warm = time.Now().Add(ttyWarmUp)
			time.AfterFunc(ttyWarmUp, func() {
				m.background(func() { m.advance(t) })
			})
		}
	}
	y.recent = bytes.Clone(y.recent[max(0, len(y.recent)-len(pasteOn)+1):])
	if !y.beat {
		y.beat = true
		time.AfterFunc(terminalBeat, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.flushTTY(t, y)
		})
	}
}

// flushTTY publishes what was written since the last time. The caller holds
// Manager.mu.
func (m *Manager) flushTTY(t *thread, y *tty) {
	y.mu.Lock()
	written := y.pending
	y.pending, y.beat = nil, false
	y.mu.Unlock()
	if len(written) > 0 {
		m.publishTTY(t, y, written)
	}
}

// publishTTY adds output, or without any tells the viewers the size.
func (m *Manager) publishTTY(t *thread, y *tty, written []byte) {
	y.output, y.seq = tailOf(append(y.output, written...)), y.seq+int64(len(written))
	m.publish(t.ID, map[string]any{"type": "tty", "id": y.id, "seq": y.seq, "data": base64.StdEncoding.EncodeToString(written), "cols": y.size.cols, "rows": y.size.rows})
}

func (m *Manager) openTTY(id string) (*thread, *tty, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.threads[id]
	if t == nil {
		return nil, nil, errNoThread
	}
	if t.tty == nil {
		return nil, nil, errNoTTY
	}
	return t, t.tty, nil
}

// CloseTTY ends the harness's interface. The next message goes to a headless
// session again.
func (m *Manager) CloseTTY(id string) error {
	_, y, err := m.openTTY(id)
	if err == errNoTTY {
		return nil
	} else if err != nil {
		return err
	}
	y.end()
	return m.flush()
}

// end stops the harness and waits for it. The caller does not hold mu.
func (y *tty) end() {
	if y == nil {
		return
	}
	hangUp(y.process)
	select {
	case <-y.exited:
		return
	case <-time.After(2 * time.Second):
	}
	killGroup(y.process)
	select {
	case <-y.exited:
	case <-time.After(2 * time.Second):
	}
}

// TypeTTY passes keys on as they are.
func (m *Manager) TypeTTY(id, input string) error {
	if len(input) > maxText {
		return fail("the input is too long")
	}
	_, y, err := m.openTTY(id)
	if err != nil {
		return err
	}
	return y.write(input)
}

// ResizeTTY says how much a viewer can show, or with zeros that it is gone.
// The smallest viewer sets the size, so that everyone sees all of it.
func (m *Manager) ResizeTTY(id, name string, cols, rows int) error {
	leaving := cols == 0 && rows == 0
	if !leaving && (cols < 2 || rows < 2 || cols > 1000 || rows > 1000) || name == "" || len(name) > 64 {
		return fail("that is not a valid terminal size")
	}
	t, y, err := m.openTTY(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.tty != y {
		return errNoTTY
	}
	_, known := y.viewers[name]
	if leaving {
		delete(y.viewers, name)
	} else {
		y.viewers[name] = viewer{ttySize{cols, rows}, time.Now()}
	}
	size := ttySize{}
	for name, seen := range y.viewers {
		if time.Since(seen.seen) > viewerExpiry {
			delete(y.viewers, name)
			continue
		}
		if size.cols == 0 {
			size = seen.ttySize
		}
		size = ttySize{min(size.cols, seen.cols), min(size.rows, seen.rows)}
	}
	switch {
	case size.cols == 0: // Nobody looks, so nothing has to fit.
	case size != y.size:
		y.size = size
		m.flushTTY(t, y) // What was drawn for the old size comes before the new one.
		m.publishTTY(t, y, nil)
		return resizeTTY(y.file, size)
	case !known && !leaving:
		// The output it was sent may start in the middle of a screen. Only a
		// change of size makes a program draw everything again.
		_ = resizeTTY(y.file, ttySize{size.cols, size.rows - 1})
		time.AfterFunc(100*time.Millisecond, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if t.tty == y {
				_ = resizeTTY(y.file, y.size)
			}
		})
	}
	return nil
}

// plain leaves out what a terminal takes as keys, so that a message cannot
// end its paste and type on.
func plain(text string) string {
	text = strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, ""))
	if text = strings.TrimSpace(text); strings.HasPrefix(text, "!") {
		text = " " + text // Alone, it would run as a command without asking.
	}
	return text
}

// typeMessage enters a message as a user would. The caller holds op, and the
// message is in the transcript.
// paste puts text in the message box and waits until it shows there. A question
// takes no text, and Enter would answer it.
func (y *tty) paste(text string) error {
	y.mu.Lock()
	y.pasting, y.pasted = true, nil
	y.mu.Unlock()
	defer func() {
		y.mu.Lock()
		y.pasting, y.pasted = false, nil
		y.mu.Unlock()
	}()
	if err := y.write("\x1b[200~" + text + "\x1b[201~"); err != nil {
		return err
	}
	for start := time.Now(); time.Since(start) < pasteShows; time.Sleep(terminalBeat) {
		y.mu.Lock()
		shown := shows(y.pasted, text)
		y.mu.Unlock()
		if shown {
			return nil
		}
	}
	return errNotTaken
}

func (m *Manager) typeMessage(t *thread, y *tty, message Message) error {
	text, _, err := promptText(message)
	if err != nil {
		return err
	}
	text = plain(text)
	m.mu.Lock()
	y.typed = typedMessage{message.ID, strings.Join(strings.Fields(text), " ")}
	m.mu.Unlock()
	if err := y.paste(text); err != nil {
		return err
	}
	time.Sleep(pasteSettle)
	if err := y.write("\r"); err != nil {
		return err
	}
	time.AfterFunc(typedGrace, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if t.tty != y || y.typed.id != message.ID {
			return
		}
		y.typed = typedMessage{}
		m.rest(t)
		m.touch(t)
		m.advanceSoon(t)
	})
	return nil
}

// wasTyped reports whether an observed message is the one typed last, which
// the transcript has already. The caller holds mu.
func (t *thread) wasTyped(e entry) bool {
	if t.tty == nil || t.tty.typed.id == "" || !strings.Contains(strings.Join(strings.Fields(e.Text), " "), t.tty.typed.text) {
		return false
	}
	t.byID[e.ID] = t.byID[t.tty.typed.id]
	t.tty.typed = typedMessage{}
	return t.byID[e.ID] != nil
}
