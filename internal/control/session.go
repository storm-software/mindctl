package control

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// openOptions start or resume a harness session.
type openOptions struct {
	Settings
	// Context ends the process, also while it is still opening.
	Context  context.Context
	Cwd      string
	Env      []string
	Resume   string // native session ID; empty starts a new one
	ResumeAt string // where to cut the resumed history: see harness.cut
	Fork     bool
	// Pin is the router address that binds the agent to an account, if any.
	Pin string
}

// session is one running harness process attached to a thread. Its events are
// delivered in order from a single goroutine.
type session interface {
	// Start begins a turn. It returns once the harness has accepted it, so an
	// Interrupt that follows always has a turn to stop.
	Start(message Message, settings Settings) error
	// Steer adds a message to the running turn.
	Steer(message Message) error
	Interrupt() error
	Answer(request Request, answer Answer) error
	Close()
}

// event is one thing a session reports. Item keys are the harness's own IDs,
// which the manager scopes to the session.
type event struct {
	Native     string // the native session ID
	Head       string // the newest native message ID
	NativeTurn string
	Item       *Item // created, or updated from its non-zero fields
	Append     *appended
	Request    *Request
	Resolved   string // a request the harness withdrew or settled itself
	Todos      []Todo
	Commands   []Command
	Usage      *Usage
	Done       *turnResult
	Exited     error
}

// appended is streamed text for an item: its output for tools, or its text.
type appended struct {
	ID, Text string
	Output   bool
}

type turnResult struct {
	Error       string
	Interrupted bool
}

const maxInlineFile = 256 << 10

// openAICache is how long OpenAI keeps a prompt cache at least.
const openAICache = 30 * time.Minute

func expiry(from time.Time, lifetime time.Duration) *time.Time {
	at := from.Add(lifetime).UTC()
	return &at
}

// promptText returns the message text with its text attachments inlined, and
// the images left for the harness's own image format.
// ponytail: attachments travel inline; store them in files if agents need
// binary formats other than images.
func promptText(message Message) (string, []image, error) {
	text, images := message.Text, []image(nil)
	for _, file := range message.Files {
		header, encoded, ok := strings.Cut(strings.TrimPrefix(file.URL, "data:"), ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return "", nil, fail("attachment " + file.Name + " is not a base64 data URL")
		}
		body, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return "", nil, fail("attachment " + file.Name + " is not valid base64")
		}
		switch {
		case strings.HasPrefix(file.Type, "image/"):
			images = append(images, image{Type: file.Type, Data: encoded, URL: file.URL})
		case len(body) > maxInlineFile || !utf8.Valid(body):
			return "", nil, fail("attachment " + file.Name + " must be an image or a text file up to 256 KiB")
		default:
			text += fmt.Sprintf("\n\n<attachment name=%q>\n%s\n</attachment>", filepath.Base(file.Name), body)
		}
	}
	return text, images, nil
}

type image struct{ Type, Data, URL string }

// compactJSON renders a value for display, indented, or "" for nothing.
func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return ""
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return string(raw)
	}
	if text, ok := value.(string); ok {
		return text
	}
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return string(raw)
	}
	return string(body)
}

// requests maps the approval requests a harness is waiting on to IDs that
// never repeat. Codex and ACP agents count from zero in every process, so a
// late answer from a client could otherwise approve a different request.
type requests struct {
	mu      sync.Mutex
	pending map[string]rpcMessage
}

func (r *requests) add(message rpcMessage) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[string]rpcMessage{}
	}
	id := rand.Text()
	r.pending[id] = message
	return id
}

// take removes and returns a request, so only its first answer counts.
func (r *requests) take(id string) (rpcMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	message, ok := r.pending[id]
	if !ok {
		return rpcMessage{}, errAnswered
	}
	delete(r.pending, id)
	return message, nil
}

// withdraw removes the request the harness knows by its own ID.
func (r *requests) withdraw(native string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, message := range r.pending {
		if string(message.ID) == native {
			delete(r.pending, id)
			return id
		}
	}
	return ""
}

var errAnswered = fail("the agent is no longer waiting for this")

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
