package control

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

var claudeModes = map[Permission]string{
	Supervised: "default", AutoEdit: "acceptEdits", Auto: "auto", FullAccess: "bypassPermissions",
}

// claudeSession drives Claude Code's stream-json protocol, the one its Agent
// SDK uses.
type claudeSession struct {
	*process
	emit func(event)

	mu       sync.Mutex
	settings Settings
	requests int
	asked    map[string]claudePermission

	// The rest belongs to the reading goroutine.
	open    map[string]claudeBlock // the block streaming under each parent
	todos   []Todo
	context int64
	cache   claudeCache
}

// claudeCache is the prompt cache as the latest response left it.
type claudeCache struct {
	model    string
	used     time.Time
	lifetime time.Duration // zero without a cache
}

type claudeBlock struct{ message, key, kind string }

type claudePermission struct {
	Subtype     string            `json:"subtype"`
	ToolName    string            `json:"tool_name"`
	DisplayName string            `json:"display_name"`
	Input       json.RawMessage   `json:"input"`
	Reason      string            `json:"decision_reason"`
	Suggestions []json.RawMessage `json:"permission_suggestions"`
}

func claudeArguments(options openOptions) []string {
	arguments := append([]string{"claude", "--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
		"--include-partial-messages", "--permission-prompt-tool", "stdio"}, claudeSettings(options)...)
	if options.Resume != "" {
		arguments = append(arguments, "--resume", options.Resume)
		if options.ResumeAt != "" {
			arguments = append(arguments, "--resume-session-at", options.ResumeAt)
		}
		if options.Fork {
			arguments = append(arguments, "--fork-session")
		}
	}
	return arguments
}

// claudeInteractive names new sessions itself, because the interface does not
// say which one it is in.
func claudeInteractive(options openOptions) ([]string, string, error) {
	if options.ResumeAt != "" { // Only works with --print.
		return nil, "", errTTYHistory
	}
	arguments, native := append([]string{"claude"}, claudeSettings(options)...), options.Resume
	if options.Resume != "" {
		arguments = append(arguments, "--resume", options.Resume)
	}
	if options.Fork && options.Resume != "" {
		arguments = append(arguments, "--fork-session")
	}
	if options.Fork || options.Resume == "" {
		native = uuid.NewString()
		arguments = append(arguments, "--session-id", native)
	}
	return arguments, native, nil
}

func claudeSettings(options openOptions) []string {
	mode := claudeModes[options.Permission]
	if options.Plan {
		mode = "plan"
	}
	arguments := []string{"--permission-mode", mode}
	if options.Permission == FullAccess {
		arguments = append(arguments, "--allow-dangerously-skip-permissions")
	}
	if options.Model != "" {
		arguments = append(arguments, "--model", options.Model)
	}
	if options.Effort != "" {
		arguments = append(arguments, "--effort", options.Effort)
	}
	if options.Pin != "" {
		arguments = append(arguments, "--settings", claudePin(options.Pin))
	}
	return arguments
}

// claudePin returns settings that send Claude Code's requests to an address.
// They win over the user's settings and environment. Another platform would not
// go through the router at all.
func claudePin(address string) string {
	settings, _ := json.Marshal(map[string]any{"env": map[string]string{
		"ANTHROPIC_BASE_URL": address, "CLAUDE_CODE_USE_BEDROCK": "0", "CLAUDE_CODE_USE_VERTEX": "0", "CLAUDE_CODE_USE_FOUNDRY": "0",
	}})
	return string(settings)
}

func openClaude(options openOptions, emit func(event)) (session, error) {
	s := &claudeSession{emit: emit, settings: options.Settings, asked: map[string]claudePermission{}, open: map[string]claudeBlock{}}
	var err error
	s.process, err = startProcess(options.Context, options.Cwd, options.Env, claudeArguments(options), s.line, func(err error) { emit(event{Exited: err}) })
	if err != nil {
		return nil, err
	}
	return s, s.control("initialize", nil)
}

func (s *claudeSession) control(subtype string, fields map[string]any) error {
	s.mu.Lock()
	s.requests++
	id := fmt.Sprintf("mindctl-%s-%d", subtype, s.requests)
	s.mu.Unlock()
	request := map[string]any{"subtype": subtype}
	for key, value := range fields {
		request[key] = value
	}
	return s.write(map[string]any{"type": "control_request", "request_id": id, "request": request})
}

// Start ignores the settings: Claude Code takes them as arguments, so the
// manager reopens the session when they change.
func (s *claudeSession) Start(message Message, _ Settings) error {
	text, images, err := promptText(message)
	if err != nil {
		return err
	}
	content := []any{}
	for _, image := range images {
		content = append(content, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": image.Type, "data": image.Data}})
	}
	if text != "" {
		content = append(content, map[string]string{"type": "text", "text": text})
	}
	return s.write(map[string]any{
		"type": "user", "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": content},
	})
}

// Steer relies on Claude Code reading messages between the steps of a turn.
func (s *claudeSession) Steer(message Message) error { return s.Start(message, s.settings) }

func (s *claudeSession) Interrupt() error { return s.control("interrupt", nil) }

func (s *claudeSession) Close() { s.close() }

func (s *claudeSession) Answer(request Request, answer Answer) error {
	s.mu.Lock()
	asked, ok := s.asked[request.ID]
	delete(s.asked, request.ID)
	s.mu.Unlock()
	if !ok {
		return errAnswered
	}
	return s.write(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": request.ID, "response": claudeDecision(asked, request, answer, s.settings.Permission),
	}})
}

func claudeDecision(asked claudePermission, request Request, answer Answer, permission Permission) map[string]any {
	if answer.Decision == Decline {
		message := firstNonEmpty(answer.Message, "The user declined this. Stop and wait for their next message.")
		return map[string]any{"behavior": "deny", "message": message}
	}
	decision := map[string]any{"behavior": "allow", "updatedInput": asked.Input}
	switch {
	case request.Kind == "question":
		answers := map[string]string{}
		for _, question := range request.Questions {
			answers[question.Text] = firstNonEmpty(strings.Join(answer.Answers[question.ID], ", "), "(The user skipped this question. Go on without an answer.)")
		}
		var input map[string]any
		_ = json.Unmarshal(asked.Input, &input)
		decision["updatedInput"] = map[string]any{"questions": input["questions"], "answers": answers}
	case request.Kind == "plan":
		// Leaves plan mode for the mode the thread runs in otherwise.
		decision["updatedPermissions"] = []any{map[string]string{"type": "setMode", "mode": claudeModes[permission], "destination": "session"}}
	case answer.Decision == AcceptSession:
		if updates := sessionUpdates(asked.Suggestions); len(updates) > 0 {
			decision["updatedPermissions"] = updates
		}
	}
	return decision
}

// sessionUpdates limits Claude's suggested rules to this session, so that a
// remote approval never edits the project's or the user's settings files.
func sessionUpdates(suggestions []json.RawMessage) []map[string]any {
	updates := []map[string]any{}
	for _, raw := range suggestions {
		var update map[string]any
		if json.Unmarshal(raw, &update) == nil {
			update["destination"] = "session"
			updates = append(updates, update)
		}
	}
	return updates
}

type claudeFrame struct {
	Type      string           `json:"type"`
	Subtype   string           `json:"subtype"`
	SessionID string           `json:"session_id"`
	UUID      string           `json:"uuid"`
	Parent    string           `json:"parent_tool_use_id"`
	RequestID string           `json:"request_id"`
	Request   claudePermission `json:"request"`
	Response  struct {
		Error    string `json:"error"`
		Response struct {
			Commands []struct{ Name, Description string } `json:"commands"`
		} `json:"response"`
	} `json:"response"`
	Event struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		Block struct{ Type, ID, Name string } `json:"content_block"`
		Delta struct{ Type, Text, Thinking string }
	} `json:"event"`
	Message struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   claudeUsage     `json:"usage"`
	} `json:"message"`

	IsError    bool                        `json:"is_error"`
	Result     string                      `json:"result"`
	Errors     []string                    `json:"errors"`
	Terminal   string                      `json:"terminal_reason"`
	Queued     int                         `json:"queued_turn_count"`
	CostUSD    float64                     `json:"total_cost_usd"`
	Usage      claudeUsage                 `json:"usage"`
	ModelUsage map[string]claudeModelUsage `json:"modelUsage"`
	Compacted  struct {
		Tokens int64 `json:"post_tokens"`
	} `json:"compact_metadata"`
	RateLimit struct {
		Status   string `json:"status"`
		ResetsAt int64  `json:"resetsAt"`
	} `json:"rate_limit_info"`
}

type claudeUsage struct {
	Input      int64 `json:"input_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Written    struct {
		FiveMinutes int64 `json:"ephemeral_5m_input_tokens"`
		OneHour     int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

// claudeModelUsage is what a session has used of one model so far.
type claudeModelUsage struct {
	ContextWindow int64   `json:"contextWindow"`
	Input         int64   `json:"inputTokens"`
	Output        int64   `json:"outputTokens"`
	CacheRead     int64   `json:"cacheReadInputTokens"`
	CacheWrite    int64   `json:"cacheCreationInputTokens"`
	CostUSD       float64 `json:"costUSD"`
}

var openAIModel = regexp.MustCompile(`^(?:gpt-|codex-|o\d)`)

// after returns the cache once a response has used it.
func (c claudeCache) after(model string, usage claudeUsage, now time.Time) claudeCache {
	next := claudeCache{model: model, used: now, lifetime: c.lifetime}
	switch {
	case openAIModel.MatchString(model): // The router chose it.
		next.lifetime = openAICache
	case usage.CacheRead+usage.CacheWrite == 0:
		next.lifetime = 0
	case usage.Written.FiveMinutes > 0:
		next.lifetime = 5 * time.Minute
	case usage.Written.OneHour > 0:
		next.lifetime = time.Hour
	case c.lifetime == 0: // Not told, so the shortest one.
		next.lifetime = 5 * time.Minute
	}
	return next
}

// rewarmCost is the price of writing the context to the cache again. The base
// price follows from what the session has paid: a cache read costs a tenth of
// it, output five times as much, and a write 1.25 times, or twice for an hour.
// It is zero if unknown, as for other providers' models, which Claude Code
// cannot price.
func (c claudeCache) rewarmCost(context int64, models map[string]claudeModelUsage) float64 {
	if c.lifetime == 0 || !strings.HasPrefix(c.model, "claude-") {
		return 0
	}
	write := 1.25
	if c.lifetime == time.Hour {
		write = 2
	}
	for name, used := range models {
		units := float64(used.Input) + 0.1*float64(used.CacheRead) + write*float64(used.CacheWrite) + 5*float64(used.Output)
		if strings.TrimSuffix(name, "[1m]") == c.model && units > 0 {
			return float64(context) * write * used.CostUSD / units
		}
	}
	return 0
}

type claudeContent struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (s *claudeSession) line(line []byte) {
	var frame claudeFrame
	if json.Unmarshal(line, &frame) != nil {
		return
	}
	switch frame.Type {
	case "system":
		switch frame.Subtype {
		case "init":
			s.emit(event{Native: frame.SessionID})
		case "compact_boundary":
			// The summary is new to the cache.
			s.context, s.cache = frame.Compacted.Tokens, claudeCache{}
			s.emit(event{Item: &Item{ID: frame.UUID, Kind: "notice", Status: itemDone, Text: "The conversation was compacted."}})
		}
	case "stream_event":
		s.stream(frame)
	case "assistant":
		s.assistant(frame)
	case "user":
		s.results(frame)
	case "control_request":
		s.request(frame)
	case "control_cancel_request":
		s.mu.Lock()
		delete(s.asked, frame.RequestID)
		s.mu.Unlock()
		s.emit(event{Resolved: frame.RequestID})
	case "control_response":
		commands := make([]Command, 0, len(frame.Response.Response.Commands))
		for _, command := range frame.Response.Response.Commands {
			commands = append(commands, Command{Name: "/" + command.Name, Description: command.Description})
		}
		if len(commands) > 0 {
			s.emit(event{Commands: commands})
		}
	case "rate_limit_event":
		if frame.RateLimit.Status == "rejected" {
			text := "The subscription's usage limit was reached."
			if frame.RateLimit.ResetsAt > 0 {
				text = "The subscription's usage limit was reached. It resets at " + time.Unix(frame.RateLimit.ResetsAt, 0).UTC().Format("Jan 2 15:04 MST") + "."
			}
			s.emit(event{Item: &Item{ID: frame.UUID, Kind: "notice", Status: itemDone, Text: text}})
		}
	case "result":
		s.result(frame)
	}
}

func (s *claudeSession) stream(frame claudeFrame) {
	current := s.open[frame.Parent]
	switch frame.Event.Type {
	case "message_start":
		s.open[frame.Parent] = claudeBlock{message: frame.Event.Message.ID}
	case "content_block_start":
		block := claudeBlock{message: current.message, key: fmt.Sprintf("%s:%d", current.message, frame.Event.Index)}
		switch frame.Event.Block.Type {
		case "text":
			block.kind = "assistant"
		case "thinking":
			block.kind = "reasoning"
		case "tool_use":
			s.emit(event{Item: &Item{ID: frame.Event.Block.ID, Kind: "tool", Status: itemRunning, Tool: frame.Event.Block.Name, Parent: frame.Parent}})
		}
		s.open[frame.Parent] = block
	case "content_block_delta":
		if text := frame.Event.Delta.Text + frame.Event.Delta.Thinking; text != "" && current.kind != "" {
			// Created on its first text, so an empty block leaves no trace.
			s.emit(event{Item: &Item{ID: current.key, Kind: current.kind, Status: itemRunning, Parent: frame.Parent}})
			s.emit(event{Append: &appended{ID: current.key, Text: text}})
		}
	}
}

func (s *claudeSession) assistant(frame claudeFrame) {
	var blocks []claudeContent
	_ = json.Unmarshal(frame.Message.Content, &blocks)
	for index, block := range blocks {
		kind, text := "assistant", block.Text
		switch block.Type {
		case "thinking":
			kind, text = "reasoning", block.Thinking
		case "text":
		case "tool_use":
			s.emit(event{Item: &Item{ID: block.ID, Kind: "tool", Status: itemRunning, Tool: block.Name,
				Title: claudeTitle(block.Name, block.Input), Input: claudeInput(block.Name, block.Input), Parent: frame.Parent}})
			s.trackTodos(block)
			continue
		default:
			continue
		}
		if text == "" {
			continue
		}
		// The full message arrives while its block is still open. Without
		// streaming, as for subagents, there is no open block to complete.
		key := fmt.Sprintf("%s:%d", frame.UUID, index)
		if open := s.open[frame.Parent]; open.message == frame.Message.ID && open.kind == kind {
			key = open.key
		}
		s.emit(event{Item: &Item{ID: key, Kind: kind, Status: itemDone, Text: text, Parent: frame.Parent}})
	}
	if frame.Parent == "" {
		usage := frame.Message.Usage
		s.context = usage.Input + usage.CacheRead + usage.CacheWrite + usage.Output
		s.cache = s.cache.after(frame.Message.Model, usage, time.Now())
		s.emit(event{Head: frame.UUID})
	}
}

func (s *claudeSession) results(frame claudeFrame) {
	var blocks []claudeContent
	if json.Unmarshal(frame.Message.Content, &blocks) != nil {
		return
	}
	for _, block := range blocks {
		if block.Type != "tool_result" {
			continue
		}
		status := itemDone
		if block.IsError {
			status = itemFailed
		}
		output := claudeResultText(block.Content)
		s.emit(event{Item: &Item{ID: block.ToolUseID, Kind: "tool", Status: status, Output: output, Parent: frame.Parent}})
		s.nameTodo(block.ToolUseID, output)
	}
}

func claudeResultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []claudeContent
	_ = json.Unmarshal(raw, &parts)
	texts := []string{}
	for _, part := range parts {
		if part.Type == "text" {
			texts = append(texts, part.Text)
		} else {
			texts = append(texts, "["+part.Type+"]")
		}
	}
	return strings.Join(texts, "\n")
}

func (s *claudeSession) request(frame claudeFrame) {
	asked := frame.Request
	if asked.Subtype != "can_use_tool" {
		// An unanswered request would hang the harness.
		_ = s.write(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": frame.RequestID, "error": "mindctl does not support " + asked.Subtype,
		}})
		return
	}
	s.mu.Lock()
	s.asked[frame.RequestID] = asked
	s.mu.Unlock()
	request := Request{
		ID: frame.RequestID, Kind: "approval", Tool: asked.ToolName, Reason: asked.Reason,
		Title: "Allow " + firstNonEmpty(asked.DisplayName, asked.ToolName) + "?", Detail: claudeInput(asked.ToolName, asked.Input),
		Session: len(asked.Suggestions) > 0,
	}
	switch asked.ToolName {
	case "AskUserQuestion":
		var input struct {
			Questions []struct {
				Question, Header string
				MultiSelect      bool
				Options          []Option
			}
		}
		_ = json.Unmarshal(asked.Input, &input)
		request.Kind, request.Title, request.Detail, request.Session = "question", "The agent has a question", "", false
		for _, question := range input.Questions {
			request.Questions = append(request.Questions, Question{
				ID: question.Question, Header: question.Header, Text: question.Question, Options: question.Options, Multi: question.MultiSelect,
			})
		}
	case "ExitPlanMode":
		var input struct{ Plan string }
		_ = json.Unmarshal(asked.Input, &input)
		request.Kind, request.Title, request.Detail, request.Session = "plan", "Approve this plan?", input.Plan, false
	}
	s.emit(event{Request: &request})
}

func (s *claudeSession) result(frame claudeFrame) {
	usage := Usage{ContextTokens: s.context, InputTokens: frame.Usage.Input + frame.Usage.CacheRead + frame.Usage.CacheWrite,
		CachedTokens: frame.Usage.CacheRead, OutputTokens: frame.Usage.Output, CostUSD: frame.CostUSD}
	for _, model := range frame.ModelUsage {
		usage.ContextWindow = max(usage.ContextWindow, model.ContextWindow)
	}
	if s.cache.lifetime > 0 {
		usage.CacheExpiresAt = expiry(s.cache.used, s.cache.lifetime)
		usage.RewarmUSD = s.cache.rewarmCost(s.context, frame.ModelUsage)
	}
	s.emit(event{Usage: &usage})
	if frame.Queued > 0 {
		return // A steered message that arrived too late runs as its own turn.
	}
	done := turnResult{Interrupted: strings.HasPrefix(frame.Terminal, "aborted")}
	if frame.IsError && !done.Interrupted {
		done.Error = firstNonEmpty(frame.Result, strings.Join(frame.Errors, "\n"), "the agent stopped: "+frame.Subtype)
	}
	s.emit(event{Done: &done})
}

// claudeTitle is the one-line summary of a tool call.
func claudeTitle(tool string, raw json.RawMessage) string {
	var input map[string]any
	_ = json.Unmarshal(raw, &input)
	for _, key := range []string{"file_path", "notebook_path", "command", "pattern", "url", "query", "description", "subject", "skill", "task_name"} {
		if value, ok := input[key].(string); ok && value != "" {
			if key == "command" {
				if description, ok := input["description"].(string); ok && description != "" {
					return description
				}
			}
			first, _, _ := strings.Cut(value, "\n")
			return first
		}
	}
	return tool
}

// claudeInput shows commands and edits as themselves, and other input as JSON.
func claudeInput(tool string, raw json.RawMessage) string {
	var input struct {
		Command  string
		FilePath string `json:"file_path"`
		Old      string `json:"old_string"`
		New      string `json:"new_string"`
		Content  string
	}
	_ = json.Unmarshal(raw, &input)
	switch {
	case tool == "Bash" && input.Command != "":
		return input.Command
	case tool == "Edit" && input.FilePath != "":
		return "--- " + input.FilePath + "\n+++ " + input.FilePath + "\n" + prefixLines("-", input.Old) + prefixLines("+", input.New)
	case tool == "Write" && input.FilePath != "":
		return "+++ " + input.FilePath + "\n" + prefixLines("+", input.Content)
	}
	return compactJSON(raw)
}

func prefixLines(prefix, text string) string {
	if text == "" {
		return ""
	}
	return prefix + strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n"+prefix) + "\n"
}

// trackTodos follows Claude's task list, which it keeps with TodoWrite or, in
// newer versions, TaskCreate and TaskUpdate.
func (s *claudeSession) trackTodos(block claudeContent) {
	switch block.Name {
	case "TodoWrite":
		var input struct {
			Todos []struct{ Content, Status string }
		}
		_ = json.Unmarshal(block.Input, &input)
		s.todos = make([]Todo, 0, len(input.Todos))
		for index, todo := range input.Todos {
			s.todos = append(s.todos, Todo{ID: fmt.Sprint(index + 1), Title: todo.Content, Status: todo.Status})
		}
	case "TaskCreate":
		var input struct{ Subject string }
		_ = json.Unmarshal(block.Input, &input)
		// Known by its call until the result names it.
		s.todos = append(s.todos, Todo{ID: block.ID, Title: input.Subject, Status: "pending"})
	case "TaskUpdate":
		var input struct{ TaskID, Subject, Status string }
		_ = json.Unmarshal(block.Input, &input)
		for index := range s.todos {
			if todo := &s.todos[index]; todo.ID == input.TaskID {
				todo.Title, todo.Status = firstNonEmpty(input.Subject, todo.Title), firstNonEmpty(input.Status, todo.Status)
				if input.Status == "deleted" {
					s.todos = append(s.todos[:index:index], s.todos[index+1:]...)
				}
				break
			}
		}
	default:
		return
	}
	s.emit(event{Todos: append([]Todo{}, s.todos...)})
}

var claudeTaskID = regexp.MustCompile(`#(\d+)`)

func (s *claudeSession) nameTodo(call, output string) {
	for index := range s.todos {
		if s.todos[index].ID == call {
			if match := claudeTaskID.FindStringSubmatch(output); match != nil {
				s.todos[index].ID = match[1]
			}
			return
		}
	}
}

// probeClaude lists models without a turn, hooks, MCP servers or a saved
// session.
func probeClaude(dir string, env []string) ([]Model, error) {
	found := make(chan []Model, 1)
	failed := make(chan error, 1)
	process, err := startProcess(context.Background(), dir, env, []string{"claude", "--print", "--verbose", "--input-format", "stream-json",
		"--output-format", "stream-json", "--setting-sources", "", "--strict-mcp-config", "--no-session-persistence"}, func(line []byte) {
		var frame struct {
			Type     string
			Response struct {
				Response struct {
					Models []struct {
						Value, DisplayName, Description string
						SupportedEffortLevels           []string
					}
				}
			}
		}
		if json.Unmarshal(line, &frame) != nil || frame.Type != "control_response" {
			return
		}
		models := []Model{}
		for _, model := range frame.Response.Response.Models {
			if model.Value != "default" { // The empty model already means that.
				models = append(models, Model{ID: model.Value, Name: model.DisplayName, Description: model.Description, Efforts: model.SupportedEffortLevels})
			}
		}
		select {
		case found <- models:
		default:
		}
	}, func(err error) { failed <- err })
	if err != nil {
		return nil, err
	}
	defer process.close()
	if err := process.write(map[string]any{"type": "control_request", "request_id": "models", "request": map[string]string{"subtype": "initialize"}}); err != nil {
		return nil, err
	}
	select {
	case models := <-found:
		return models, nil
	case err := <-failed:
		return nil, err
	case <-time.After(probeTimeout):
		return nil, fail("Claude Code did not answer in time")
	}
}
