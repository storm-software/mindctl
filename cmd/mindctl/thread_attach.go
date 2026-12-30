package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"golang.org/x/term"

	"github.com/storm-software/mindctl/internal/control"
)

const (
	// detachKey is Ctrl+], as in telnet: agents use the common ones.
	detachKey = 0x1d
	// viewerBeat repeats the window's size, or the router forgets the viewer.
	viewerBeat = 30 * time.Second
	// restoreScreen undoes what an agent that keeps running has set: the
	// alternate screen, mouse, focus and paste reports, key modes, colors and a
	// hidden cursor.
	restoreScreen = "\x1b[?1049l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1004l\x1b[?2004l\x1b[<u\x1b[>4;0m\x1b[0m\x1b[?25h\r\n"
)

// ttyViewer shows an agent's terminal in this one.
type ttyViewer struct {
	thread, device string
	out, notes     io.Writer
	// call reaches the thread's machine, and stream the router.
	call   func(ctx context.Context, method, path string, body, result any) error
	stream func(ctx context.Context, path string) (io.ReadCloser, error)

	id  string // of the terminal that seq is about
	seq int64  // what was shown of it
}

type ttyOutput struct {
	ID   string `json:"id"`
	Seq  int64  `json:"seq"`
	Data []byte `json:"data"`
}

type ttyEvent struct {
	Type   string `json:"type"`
	Device string `json:"device"`
	Event  json.RawMessage
	ttyOutput
	TTY    *ttyOutput `json:"tty"`
	Thread struct {
		ID  string `json:"id"`
		TTY bool   `json:"tty"`
	} `json:"thread"`
}

func needTerminal() error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("this needs a terminal to show the agent in")
	}
	return nil
}

func (v *ttyViewer) path() string { return "threads/" + url.PathEscape(v.thread) }

// open waits until the agent's terminal can be opened.
func (v *ttyViewer) open(ctx context.Context, interrupt bool) error {
	told := ""
	for {
		refused := v.call(ctx, http.MethodPost, v.path()+"/tty", map[string]string{"action": "open"}, nil)
		if refused == nil {
			return nil
		}
		var worker control.Worker
		if err := v.call(ctx, http.MethodGet, "workers/"+url.PathEscape(v.thread), nil, &worker); err != nil || worker.Status == control.StatusIdle {
			return refused
		}
		if interrupt {
			interrupt = false
			if err := v.call(ctx, http.MethodPost, v.path()+"/interrupt", nil, nil); err != nil {
				return err
			}
		}
		if told != worker.Status {
			told = worker.Status
			note := "The agent is working. Its terminal opens when it is done."
			if worker.Status == control.StatusWaiting {
				note = "The agent waits for your answer in the dashboard. Its terminal opens when it is done."
			}
			fmt.Fprintln(v.notes, note)
		}
		if err := pause(ctx, time.Second); err != nil {
			return err
		}
	}
}

func (v *ttyViewer) run(ctx context.Context, interrupt bool) error {
	if err := needTerminal(); err != nil {
		return err
	}
	if err := v.open(ctx, interrupt); err != nil {
		return err
	}
	fmt.Fprintln(v.notes, "Ctrl+] returns to your shell and leaves the agent open.")
	before, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.WriteString(v.out, restoreScreen)
		_ = term.Restore(int(os.Stdin.Fd()), before)
	}()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	keys := make(chan []byte, 64)
	go func() { // Reading a terminal cannot be cancelled; it ends with the program.
		for {
			chunk := make([]byte, 4096)
			count, err := os.Stdin.Read(chunk)
			if count > 0 {
				keys <- chunk[:count]
			}
			if err != nil {
				stop(errDetached)
				return
			}
		}
	}()
	go func() { stop(v.typeKeys(ctx, keys)) }()
	name := rand.Text()
	go v.reportSize(ctx, name)
	stop(v.watch(ctx))

	leaving, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = v.call(leaving, http.MethodPost, v.path()+"/tty", map[string]any{"viewer": name}, nil)
	if err := context.Cause(ctx); !errors.Is(err, errDetached) && !errors.Is(err, errEnded) && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

var (
	errDetached = errors.New("detached")
	errEnded    = errors.New("the agent's terminal was closed")
)

// typeKeys sends what is typed, in order: a request has all that was typed
// during the one before.
func (v *ttyViewer) typeKeys(ctx context.Context, keys <-chan []byte) error {
	for {
		var typed []byte
		select {
		case <-ctx.Done():
			return nil
		case typed = <-keys:
		}
		for more := true; more; {
			select {
			case next := <-keys:
				typed = append(typed, next...)
			default:
				more = false
			}
		}
		typed, _, leave := bytes.Cut(typed, []byte{detachKey})
		if len(typed) > 0 {
			if err := v.call(ctx, http.MethodPost, v.path()+"/tty", map[string]string{"input": string(typed)}, nil); err != nil {
				return err
			}
		}
		if leave {
			return errDetached
		}
	}
}

// reportSize polls the window, which works on every platform.
func (v *ttyViewer) reportSize(ctx context.Context, name string) {
	var cols, rows int
	var sent time.Time
	for {
		if width, height, err := term.GetSize(int(os.Stdout.Fd())); err == nil && (width != cols || height != rows || time.Since(sent) > viewerBeat) {
			if v.call(ctx, http.MethodPost, v.path()+"/tty", map[string]any{"viewer": name, "cols": width, "rows": height}, nil) == nil {
				cols, rows, sent = width, height, time.Now()
			}
		}
		if pause(ctx, 250*time.Millisecond) != nil {
			return
		}
	}
}

// watch shows the output until the terminal closes. The router ends a stream
// now and then, and a new one starts with what was missed.
func (v *ttyViewer) watch(ctx context.Context) error {
	path := "events?thread=" + url.QueryEscape(v.thread)
	if v.device != "" {
		path += "&device=" + url.QueryEscape(v.device)
	}
	for failures := 0; ; {
		body, err := v.stream(ctx, path)
		if err == nil {
			failures = 0
			err = v.read(body)
			_ = body.Close()
			if errors.Is(err, errEnded) {
				return err
			}
		} else if failures++; failures > 5 {
			return err
		}
		if err := pause(ctx, 500*time.Millisecond); err != nil {
			return context.Cause(ctx)
		}
	}
}

func (v *ttyViewer) read(body io.Reader) error {
	lines := bufio.NewReader(body)
	for {
		line, err := lines.ReadBytes('\n')
		if data, ok := bytes.CutPrefix(line, []byte("data: ")); ok {
			if err := v.apply(data, ""); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
	}
}

func (v *ttyViewer) apply(data []byte, device string) error {
	// "tty" is an object in a snapshot only, so other shapes are left out.
	var kind struct{ Type string }
	if json.Unmarshal(data, &kind) != nil {
		return nil
	}
	switch kind.Type {
	case "snapshot", "tty", "thread", "threadDeleted", "remote":
	default:
		return nil
	}
	var event ttyEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return fmt.Errorf("read the router's events: %w", err)
	}
	if event.Type == "remote" {
		return v.apply(event.Event, event.Device)
	}
	if device != v.device {
		return nil
	}
	switch event.Type {
	case "snapshot":
		if event.TTY == nil {
			return errEnded
		}
		return v.show(*event.TTY)
	case "tty":
		return v.show(event.ttyOutput)
	case "thread":
		if event.Thread.ID == v.thread && !event.Thread.TTY {
			return errEnded
		}
	case "threadDeleted":
		if event.ID == v.thread {
			return errEnded
		}
	}
	return nil
}

// show writes the part of the output that was not shown yet.
func (v *ttyViewer) show(output ttyOutput) error {
	if output.ID != v.id {
		v.id, v.seq = output.ID, 0
	}
	fresh := output.Seq - v.seq
	if fresh <= 0 {
		return nil
	}
	v.seq = output.Seq
	_, err := v.out.Write(output.Data[max(0, int64(len(output.Data))-fresh):])
	return err
}
