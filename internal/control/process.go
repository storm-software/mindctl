package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// process is a harness that speaks newline-delimited JSON on stdin and stdout.
type process struct {
	command *exec.Cmd
	stdin   io.WriteCloser
	writing sync.Mutex
	stderr  tail
	exited  chan struct{}
}

// tail keeps the end of a harness's stderr for its error message.
type tail struct {
	mu   sync.Mutex
	kept []byte
}

func (t *tail) Write(chunk []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.kept = append(t.kept, chunk...)
	if extra := len(t.kept) - 2048; extra > 0 {
		t.kept = t.kept[extra:]
	}
	return len(chunk), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(strings.TrimSpace(string(t.kept)), "")
}

// startProcess runs argv in dir until ctx ends. onLine is called for each line
// in order, and onExit once after the last of them.
func startProcess(ctx context.Context, dir string, env, argv []string, onLine func([]byte), onExit func(error)) (*process, error) {
	command := exec.Command(argv[0], argv[1:]...)
	command.Dir, command.Env = dir, env
	ownProcessGroup(command)
	// A grandchild holding stderr open must not keep Wait from returning.
	command.WaitDelay = 2 * time.Second
	p := &process{command: command, exited: make(chan struct{})}
	command.Stderr = &p.stderr
	var err error
	if p.stdin, err = command.StdinPipe(); err != nil {
		return nil, err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fail(argv[0] + " is not installed or not on the PATH")
		}
		return nil, fail(fmt.Sprintf("could not start %s: %v", argv[0], err))
	}
	release := context.AfterFunc(ctx, p.close)
	go func() {
		defer release()
		reader := bufio.NewReaderSize(stdout, 64<<10)
		for {
			line, err := reader.ReadBytes('\n')
			if len(line) > 1 {
				onLine(line)
			}
			if err != nil {
				break
			}
		}
		err := command.Wait()
		close(p.exited)
		if text := p.stderr.String(); text != "" {
			err = fail(fmt.Sprintf("%s exited: %s", argv[0], text))
		} else {
			err = fail(fmt.Sprintf("%s exited: %v", argv[0], errOr(err, "without an error")))
		}
		onExit(err)
	}()
	return p, nil
}

func errOr(err error, text string) any {
	if err == nil {
		return text
	}
	return err
}

func (p *process) write(value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	p.writing.Lock()
	defer p.writing.Unlock()
	if _, err := p.stdin.Write(append(body, '\n')); err != nil {
		return fail("the agent process is no longer running")
	}
	return nil
}

// close asks the harness to exit by closing its stdin, then ends its whole
// process group, so commands it left running end with it.
func (p *process) close() {
	_ = p.stdin.Close()
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
	}
	killGroup(p.command)
}

// rpc is a JSON-RPC peer over a process, as Codex and ACP agents speak it.
type rpc struct {
	*process
	mu      sync.Mutex
	next    int
	pending map[string]chan rpcMessage
	dead    error
}

type rpcMessage struct {
	Version string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// startRPC runs argv. onMessage receives notifications and, with an ID set,
// requests that need a respond call.
func startRPC(ctx context.Context, dir string, env, argv []string, onMessage func(rpcMessage), onExit func(error)) (*rpc, error) {
	r := &rpc{pending: map[string]chan rpcMessage{}}
	process, err := startProcess(ctx, dir, env, argv, func(line []byte) {
		var message rpcMessage
		if json.Unmarshal(line, &message) != nil {
			return // Not protocol: some agents log to stdout.
		}
		if message.Method != "" {
			onMessage(message)
			return
		}
		r.mu.Lock()
		waiting := r.pending[string(message.ID)]
		delete(r.pending, string(message.ID))
		r.mu.Unlock()
		if waiting != nil {
			waiting <- message
		}
	}, func(err error) {
		r.mu.Lock()
		r.dead = err
		for id, waiting := range r.pending {
			close(waiting)
			delete(r.pending, id)
		}
		r.mu.Unlock()
		onExit(err)
	})
	if err != nil {
		return nil, err
	}
	r.process = process
	return r, nil
}

// send issues a request and returns the channel its response arrives on. The
// channel is closed without a value if the process exits first.
func (r *rpc) send(method string, params any) (<-chan rpcMessage, error) {
	body, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.dead != nil {
		defer r.mu.Unlock()
		return nil, r.dead
	}
	r.next++
	id := json.RawMessage(fmt.Sprint(r.next))
	waiting := make(chan rpcMessage, 1)
	r.pending[string(id)] = waiting
	r.mu.Unlock()
	return waiting, r.write(rpcMessage{Version: "2.0", ID: id, Method: method, Params: body})
}

// call issues a request and decodes its result into result, unless nil.
func (r *rpc) call(method string, params, result any, timeout time.Duration) error {
	waiting, err := r.send(method, params)
	if err != nil {
		return err
	}
	select {
	case message, ok := <-waiting:
		return r.decode(message, ok, result)
	case <-time.After(timeout):
		return fail(fmt.Sprintf("the agent did not answer %s in time", method))
	}
}

func (r *rpc) decode(message rpcMessage, ok bool, result any) error {
	if !ok {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.dead
	}
	if message.Error != nil {
		if message.Error.Code == acpAuthRequired {
			return authRequired{fail(message.Error.Message)}
		}
		return fail(message.Error.Message)
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(message.Result, result)
}

func (r *rpc) notify(method string, params any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return r.write(rpcMessage{Version: "2.0", Method: method, Params: body})
}

func (r *rpc) respond(id json.RawMessage, result any) error {
	body, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return r.write(rpcMessage{Version: "2.0", ID: id, Result: body})
}

func (r *rpc) refuse(id json.RawMessage, message string) error {
	return r.write(rpcMessage{Version: "2.0", ID: id, Error: &rpcError{Code: -32601, Message: message}})
}
