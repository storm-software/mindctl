package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// acpSession drives any agent that speaks the Agent Client Protocol, such as
// `cursor-agent acp` and `opencode acp`.
type acpSession struct {
	*rpc
	emit  func(event)
	asked requests

	mu       sync.Mutex
	settings Settings
	id       string
	loading  bool // session/load replays the history, which is already known
	stopped  bool

	// The rest belongs to the reading goroutine.
	open   string // kind of the message being streamed
	blocks int
	titles map[string]Item
}

type acpOpened struct {
	SessionID string
	Models    struct {
		CurrentModelID  string `json:"currentModelId"`
		AvailableModels []struct {
			ModelID           string `json:"modelId"`
			Name, Description string
		}
	}
	Modes struct {
		AvailableModes []struct{ ID string }
	}
}

// acpAuthRequired is the protocol's error code for a session that needs a call
// to authenticate first.
const acpAuthRequired = -32000

type authRequired struct{ error }

func (e authRequired) Unwrap() error { return e.error }

// acpEnv keeps an agent that is not signed in from opening a browser.
func acpEnv(env []string) []string { return append(slices.Clip(env), "NO_OPEN_BROWSER=1") }

type acpAgent struct {
	AgentCapabilities struct{ LoadSession bool }
	AuthMethods       []struct{ ID string }
}

// session opens a session. Cursor and Grok want to be told to use the login
// they already have. Other methods would start a new login, which is for the
// user to do.
func (a acpAgent) session(r *rpc, method string, params object, opened *acpOpened, timeout time.Duration) error {
	err := r.call(method, params, opened, timeout)
	if !errors.As(err, new(authRequired)) {
		return err
	}
	for _, auth := range a.AuthMethods {
		if auth.ID != "cursor_login" && auth.ID != "cached_token" {
			continue
		}
		// Without a login, Cursor waits for one instead of answering.
		if r.call("authenticate", object{"methodId": auth.ID, "_meta": object{"headless": true}}, nil, authTimeout) != nil {
			break
		}
		return r.call(method, params, opened, timeout)
	}
	return fail("the agent is not signed in; sign in with its command on this machine")
}

func initializeACP(r *rpc) (agent acpAgent, err error) {
	err = r.call("initialize", object{
		"protocolVersion":    1,
		"clientInfo":         object{"name": "mindctl", "version": "1"},
		"clientCapabilities": object{"fs": object{"readTextFile": false, "writeTextFile": false}, "terminal": false},
	}, &agent, probeTimeout)
	return agent, err
}

func openACP(command ...string) func(openOptions, func(event)) (session, error) {
	return func(options openOptions, emit func(event)) (session, error) {
		s := &acpSession{emit: emit, settings: options.Settings, titles: map[string]Item{}}
		ready := make(chan struct{})
		var err error
		s.rpc, err = startRPC(options.Context, options.Cwd, acpEnv(options.Env), command, func(message rpcMessage) {
			<-ready // s.rpc is set
			s.message(message)
		}, func(err error) { emit(event{Exited: err}) })
		close(ready)
		if err != nil {
			return nil, err
		}
		if err := s.start(options); err != nil {
			s.close()
			return nil, err
		}
		return s, nil
	}
}

var errCannotResume = errors.New("the agent cannot resume this session")

func (s *acpSession) start(options openOptions) error {
	agent, err := initializeACP(s.rpc)
	if err != nil {
		return err
	}
	var opened acpOpened
	params := object{"cwd": options.Cwd, "mcpServers": []any{}}
	if options.Resume != "" {
		if !agent.AgentCapabilities.LoadSession || options.Fork {
			return errCannotResume
		}
		s.mu.Lock()
		s.id, s.loading = options.Resume, true
		s.mu.Unlock()
		params["sessionId"] = options.Resume
		if err := agent.session(s.rpc, "session/load", params, &opened, callTimeout); err != nil {
			return errors.Join(errCannotResume, err)
		}
	} else if err := agent.session(s.rpc, "session/new", params, &opened, callTimeout); err != nil {
		return err
	}
	id := firstNonEmpty(opened.SessionID, options.Resume)
	s.mu.Lock()
	s.id, s.loading = id, false
	s.mu.Unlock()
	s.emit(event{Native: id})
	if options.Model != "" && options.Model != opened.Models.CurrentModelID {
		if err := s.call("session/set_model", object{"sessionId": id, "modelId": options.Model}, nil, callTimeout); err != nil {
			return err
		}
	}
	if options.Plan {
		for _, mode := range opened.Modes.AvailableModes {
			if mode.ID == "plan" {
				return s.call("session/set_mode", object{"sessionId": id, "modeId": "plan"}, nil, callTimeout)
			}
		}
		return fail("this agent has no plan mode")
	}
	return nil
}

func (s *acpSession) Start(message Message, _ Settings) error {
	text, images, err := promptText(message)
	if err != nil {
		return err
	}
	prompt := []any{}
	if text != "" {
		prompt = append(prompt, object{"type": "text", "text": text})
	}
	for _, image := range images {
		prompt = append(prompt, object{"type": "image", "mimeType": image.Type, "data": image.Data})
	}
	s.mu.Lock()
	id := s.id
	s.stopped = false
	s.mu.Unlock()
	// The response to a prompt is the end of its turn.
	response, err := s.send("session/prompt", object{"sessionId": id, "prompt": prompt})
	if err != nil {
		return err
	}
	go func() {
		message, ok := <-response
		if !ok {
			return // The exit was reported on its own.
		}
		var result struct{ StopReason string }
		done := turnResult{}
		if err := s.decode(message, ok, &result); err != nil {
			done.Error = err.Error()
		}
		s.mu.Lock()
		done.Interrupted = result.StopReason == "cancelled" || s.stopped
		s.mu.Unlock()
		switch result.StopReason {
		case "refusal":
			done.Error = "the agent refused to continue"
		case "max_tokens", "max_turn_requests":
			done.Error = "the agent stopped at a limit: " + result.StopReason
		}
		s.emit(event{Done: &done})
	}()
	return nil
}

func (s *acpSession) Steer(Message) error { return fail("this agent cannot be steered during a turn") }

func (s *acpSession) Interrupt() error {
	s.mu.Lock()
	id := s.id
	s.stopped = true
	s.mu.Unlock()
	return s.notify("session/cancel", object{"sessionId": id})
}

func (s *acpSession) Close() { s.close() }

type acpPermission struct {
	ToolCall acpUpdate
	Options  []struct {
		OptionID string `json:"optionId"`
		Kind     string
	}
}

// option returns the first offered option of the given kinds.
func (p acpPermission) option(kinds ...string) string {
	for _, kind := range kinds {
		for _, option := range p.Options {
			if option.Kind == kind {
				return option.OptionID
			}
		}
	}
	return ""
}

func (s *acpSession) Answer(request Request, answer Answer) error {
	asked, err := s.asked.take(request.ID)
	if err != nil {
		return err
	}
	var permission acpPermission
	_ = json.Unmarshal(asked.Params, &permission)
	return s.respond(asked.ID, acpOutcome(permission, answer.Decision))
}

func acpOutcome(permission acpPermission, decision string) object {
	option := ""
	switch decision {
	case Accept:
		option = permission.option("allow_once")
	case AcceptSession:
		option = permission.option("allow_always", "allow_once")
	default:
		option = permission.option("reject_once", "reject_always")
	}
	if option == "" {
		return object{"outcome": object{"outcome": "cancelled"}}
	}
	return object{"outcome": object{"outcome": "selected", "optionId": option}}
}

type acpUpdate struct {
	SessionUpdate string
	Content       json.RawMessage
	ToolCallID    string `json:"toolCallId"`
	Title         string
	Kind          string
	Status        string
	RawInput      json.RawMessage
	RawOutput     json.RawMessage
	Entries       []struct{ Content, Status string }
	Commands      []Command `json:"availableCommands"`
	Used, Size    int64
}

func (s *acpSession) message(message rpcMessage) {
	if message.Method == "session/request_permission" && len(message.ID) > 0 {
		s.ask(message)
		return
	}
	if len(message.ID) > 0 {
		_ = s.refuse(message.ID, "mindctl does not support "+message.Method)
		return
	}
	s.mu.Lock()
	loading := s.loading
	s.mu.Unlock()
	if message.Method != "session/update" {
		return
	}
	var params struct{ Update acpUpdate }
	_ = json.Unmarshal(message.Params, &params)
	update := params.Update
	if loading && update.SessionUpdate != "available_commands_update" {
		return
	}
	switch update.SessionUpdate {
	case "agent_message_chunk":
		s.chunk("assistant", update.Content)
	case "agent_thought_chunk":
		s.chunk("reasoning", update.Content)
	case "tool_call", "tool_call_update":
		s.open = ""
		s.tool(update)
	case "plan":
		todos := []Todo{}
		for _, entry := range update.Entries {
			todos = append(todos, Todo{ID: entry.Content, Title: entry.Content, Status: entry.Status})
		}
		s.emit(event{Todos: todos})
	case "available_commands_update":
		commands := []Command{}
		for _, command := range update.Commands {
			commands = append(commands, Command{Name: "/" + command.Name, Description: command.Description})
		}
		s.emit(event{Commands: commands})
	case "usage_update":
		s.emit(event{Usage: &Usage{ContextTokens: update.Used, ContextWindow: update.Size}})
	}
}

// chunk appends streamed text. Chunks carry no message ID, so a run of one
// kind is one message.
func (s *acpSession) chunk(kind string, raw json.RawMessage) {
	var content struct{ Text string }
	_ = json.Unmarshal(raw, &content)
	if content.Text == "" {
		return
	}
	if s.open != kind {
		s.open = kind
		s.blocks++
	}
	id := fmt.Sprintf("%s-%d", kind, s.blocks)
	s.emit(event{Item: &Item{ID: id, Kind: kind, Status: itemRunning}})
	s.emit(event{Append: &appended{ID: id, Text: content.Text}})
}

func (s *acpSession) tool(update acpUpdate) Item {
	item := s.titles[update.ToolCallID]
	item.ID, item.Kind = update.ToolCallID, "tool"
	item.Tool = firstNonEmpty(update.Kind, item.Tool, "tool")
	item.Title = firstNonEmpty(update.Title, item.Title)
	switch update.Status {
	case "completed":
		item.Status = itemDone
	case "failed":
		item.Status = itemFailed
	default:
		item.Status = firstNonEmpty(item.Status, itemRunning)
	}
	input, output := acpContent(update.Content)
	item.Input = firstNonEmpty(input, acpInput(update.RawInput), item.Input)
	item.Output = firstNonEmpty(output, compactJSON(update.RawOutput), item.Output)
	s.titles[update.ToolCallID] = item
	s.emit(event{Item: &item})
	return item
}

func acpInput(raw json.RawMessage) string {
	var input struct{ Command string }
	if json.Unmarshal(raw, &input) == nil && input.Command != "" {
		return input.Command
	}
	return compactJSON(raw)
}

// acpContent separates a tool call's proposed diffs from its text output.
func acpContent(raw json.RawMessage) (diffs, text string) {
	var parts []struct {
		Type, Path, OldText, NewText string
		Content                      struct{ Text string }
	}
	_ = json.Unmarshal(raw, &parts)
	for _, part := range parts {
		if part.Type == "diff" {
			diffs += "--- " + part.Path + "\n+++ " + part.Path + "\n" + prefixLines("-", part.OldText) + prefixLines("+", part.NewText)
		} else {
			text += part.Content.Text
		}
	}
	return diffs, text
}

func (s *acpSession) ask(message rpcMessage) {
	var permission acpPermission
	_ = json.Unmarshal(message.Params, &permission)
	item := s.tool(permission.ToolCall)
	s.mu.Lock()
	allowed := s.settings.Permission == FullAccess || s.settings.Permission == AutoEdit && permission.ToolCall.Kind == "edit"
	allowed = allowed && !s.settings.Plan
	s.mu.Unlock()
	if allowed && permission.option("allow_once") != "" {
		_ = s.respond(message.ID, acpOutcome(permission, Accept))
		return
	}
	s.emit(event{Request: &Request{
		ID: s.asked.add(message), Kind: "approval", Tool: item.Tool, Title: "Allow " + firstNonEmpty(item.Title, item.Tool) + "?",
		Detail: item.Input, Session: permission.option("allow_always") != "",
	}})
}

func probeACP(command ...string) func(string, []string) ([]Model, error) {
	return func(dir string, env []string) ([]Model, error) {
		r, err := startRPC(context.Background(), dir, acpEnv(env), command, func(rpcMessage) {}, func(error) {})
		if err != nil {
			return nil, err
		}
		defer r.close()
		agent, err := initializeACP(r)
		if err != nil {
			return nil, err
		}
		var opened acpOpened
		if err := agent.session(r, "session/new", object{"cwd": dir, "mcpServers": []any{}}, &opened, probeTimeout); err != nil {
			return nil, err
		}
		models := []Model{}
		for _, model := range opened.Models.AvailableModels {
			models = append(models, Model{ID: model.ModelID, Name: model.Name, Description: model.Description})
		}
		return models, nil
	}
}
