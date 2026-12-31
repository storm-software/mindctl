package control

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	callTimeout  = time.Minute
	probeTimeout = 20 * time.Second
	authTimeout  = 10 * time.Second
)

// codexSession drives `codex app-server`, the protocol of Codex's own clients.
type codexSession struct {
	*rpc
	emit  func(event)
	asked requests

	mu     sync.Mutex
	thread string
	model  string
	turn   string

	// The rest belongs to the reading goroutine.
	children map[string]string // subagent thread to the tool item that started it
	diffs    map[string]string // file changes by item, for their approvals
}

type object = map[string]any

// codexPolicy returns the approval policy, reviewer and sandbox of a
// permission level.
func codexPolicy(permission Permission) (approval any, reviewer, sandbox string) {
	switch permission {
	case AutoEdit:
		return "on-request", "user", "workspaceWrite"
	case Auto:
		return "on-request", "auto_review", "workspaceWrite"
	case FullAccess:
		// "never" would also refuse MCP elicitations before the user sees them.
		return object{"granular": object{"mcp_elicitations": true, "request_permissions": false, "rules": false,
			"sandbox_approval": false, "skill_approval": false}}, "user", "dangerFullAccess"
	}
	return "untrusted", "user", "readOnly"
}

func initializeCodex(r *rpc) error {
	if err := r.call("initialize", object{
		"clientInfo":   object{"name": "mindctl", "title": "Mindctl", "version": "1"},
		"capabilities": object{"experimentalApi": true},
	}, nil, probeTimeout); err != nil {
		return err
	}
	return r.notify("initialized", object{})
}

func openCodex(options openOptions, emit func(event)) (session, error) {
	s := &codexSession{emit: emit, children: map[string]string{}, diffs: map[string]string{}}
	ready := make(chan struct{})
	var err error
	s.rpc, err = startRPC(options.Context, options.Cwd, options.Env, []string{"codex", "app-server"}, func(message rpcMessage) {
		<-ready // s.rpc is set
		s.message(message)
	}, func(err error) { emit(event{Exited: err}) })
	close(ready)
	if err != nil {
		return nil, err
	}
	if err := s.open(options); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// codexInteractive resumes a session in Codex's own interface. Codex names its
// sessions itself, and keeps one only once it has a turn.
func codexInteractive(options openOptions) ([]string, string, error) {
	native := options.Resume
	if native == "" {
		return nil, "", errTTYHistory
	}
	if options.Fork { // The copy is made here, to know its ID.
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		options.Context = ctx
		copied, err := openCodex(options, func(event) {})
		if err != nil {
			return nil, "", err
		}
		s := copied.(*codexSession)
		s.mu.Lock()
		native = s.thread
		s.mu.Unlock()
		s.Close()
	}
	// Without a server that other programs share, ending it ends the writer.
	arguments := []string{"codex", "resume", native, "--no-daemon"}
	switch {
	case options.Plan: // The interface has no option for its plan mode.
		arguments = append(arguments, "--sandbox", "read-only", "--ask-for-approval", "on-request")
	case options.Permission == AutoEdit:
		arguments = append(arguments, "--sandbox", "workspace-write", "--ask-for-approval", "on-request")
	case options.Permission == Auto:
		arguments = append(arguments, "--approve-for-me")
	case options.Permission == FullAccess:
		arguments = append(arguments, "--sandbox", "danger-full-access", "--ask-for-approval", "never")
	default: // It no longer takes "untrusted"; without write access it asks for the rest.
		arguments = append(arguments, "--sandbox", "read-only", "--ask-for-approval", "on-request")
	}
	if options.Model != "" {
		arguments = append(arguments, "--model", options.Model)
	}
	if options.Effort != "" {
		arguments = append(arguments, "--config", fmt.Sprintf("model_reasoning_effort=%q", options.Effort))
	}
	if options.Pin != "" {
		arguments = append(arguments, "--config", `model_provider="mindctl"`, "--config", fmt.Sprintf("model_providers.mindctl.base_url=%q", options.Pin+"/v1"))
	}
	return arguments, native, nil
}

func (s *codexSession) open(options openOptions) error {
	if err := initializeCodex(s.rpc); err != nil {
		return err
	}
	approval, reviewer, sandbox := codexPolicy(options.Permission)
	// Each turn sets its own sandbox. Until one does, only full access loads
	// with more than read access.
	mode := "read-only"
	if sandbox == "dangerFullAccess" {
		mode = "danger-full-access"
	}
	params := object{"cwd": options.Cwd, "approvalPolicy": approval, "approvalsReviewer": reviewer, "sandbox": mode}
	if options.Model != "" {
		params["model"] = options.Model
	}
	if options.Pin != "" {
		// The rest of the provider, with its gateway token, is the user's own.
		params["modelProvider"], params["config"] = "mindctl", object{"model_providers.mindctl.base_url": options.Pin + "/v1"}
	}
	method := "thread/start"
	if options.Resume != "" {
		method = "thread/resume"
		params["threadId"], params["excludeTurns"] = options.Resume, true
		if options.Fork {
			method = "thread/fork"
			if options.ResumeAt != "" {
				params["lastTurnId"] = options.ResumeAt
			}
		}
	}
	var opened struct {
		Model  string
		Thread struct{ ID string }
	}
	if err := s.call(method, params, &opened, callTimeout); err != nil {
		return err
	}
	s.mu.Lock()
	s.thread, s.model = opened.Thread.ID, opened.Model
	s.mu.Unlock()
	s.emit(event{Native: opened.Thread.ID})
	go s.listSkills(options.Cwd)
	return nil
}

func (s *codexSession) listSkills(cwd string) {
	commands := []Command{{Name: "/compact", Description: "Summarize the conversation to free up context"}}
	var listed struct {
		Data []struct {
			Skills []struct {
				Name, Description string
				Enabled           bool
			}
		}
	}
	// Without the list, skills still work when typed.
	_ = s.call("skills/list", object{"cwds": []string{cwd}}, &listed, callTimeout)
	for _, entry := range listed.Data {
		for _, skill := range entry.Skills {
			if skill.Enabled {
				commands = append(commands, Command{Name: "$" + skill.Name, Description: skill.Description})
			}
		}
	}
	s.emit(event{Commands: commands})
}

func codexInput(message Message) ([]any, error) {
	text, images, err := promptText(message)
	if err != nil {
		return nil, err
	}
	input := []any{}
	if text != "" {
		input = append(input, object{"type": "text", "text": text})
	}
	for _, image := range images {
		input = append(input, object{"type": "image", "url": image.URL})
	}
	return input, nil
}

func (s *codexSession) Start(message Message, settings Settings) error {
	s.mu.Lock()
	thread, model := s.thread, firstNonEmpty(settings.Model, s.model)
	s.mu.Unlock()
	if strings.TrimSpace(message.Text) == "/compact" {
		return s.call("thread/compact/start", object{"threadId": thread}, nil, callTimeout)
	}
	input, err := codexInput(message)
	if err != nil {
		return err
	}
	approval, reviewer, sandbox := codexPolicy(settings.Permission)
	mode := object{"model": model}
	params := object{"threadId": thread, "input": input, "model": model, "approvalPolicy": approval,
		"approvalsReviewer": reviewer, "sandboxPolicy": object{"type": sandbox}, "summary": "auto"}
	if settings.Effort != "" {
		params["effort"], mode["reasoning_effort"] = settings.Effort, settings.Effort
	}
	collaboration := "default"
	if settings.Plan {
		collaboration = "plan"
	}
	// Codex keeps the last mode, so leaving plan mode has to be said too.
	params["collaborationMode"] = object{"mode": collaboration, "settings": mode}
	var started struct{ Turn struct{ ID string } }
	if err := s.call("turn/start", params, &started, callTimeout); err != nil {
		return err
	}
	s.emit(event{NativeTurn: started.Turn.ID})
	return nil
}

func (s *codexSession) current() (thread, turn string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn == "" {
		return "", "", fail("the agent is not working on a turn")
	}
	return s.thread, s.turn, nil
}

func (s *codexSession) Steer(message Message) error {
	thread, turn, err := s.current()
	if err != nil {
		return err
	}
	input, err := codexInput(message)
	if err != nil {
		return err
	}
	return s.call("turn/steer", object{"threadId": thread, "expectedTurnId": turn, "input": input}, nil, callTimeout)
}

func (s *codexSession) Interrupt() error {
	thread, turn, err := s.current()
	if err != nil {
		return err
	}
	return s.call("turn/interrupt", object{"threadId": thread, "turnId": turn}, nil, callTimeout)
}

func (s *codexSession) Close() { s.close() }

func (s *codexSession) Answer(request Request, answer Answer) error {
	asked, err := s.asked.take(request.ID)
	if err != nil {
		return err
	}
	if err := s.respond(asked.ID, codexAnswer(asked, request, answer)); err != nil {
		return err
	}
	if answer.Decision == Decline && answer.Message != "" {
		// Codex's decisions carry no reason, so it follows as a message.
		return s.Steer(Message{Text: answer.Message})
	}
	return nil
}

func codexAnswer(asked rpcMessage, request Request, answer Answer) any {
	declined, scope := answer.Decision == Decline, "turn"
	if answer.Decision == AcceptSession {
		scope = "session"
	}
	switch asked.Method {
	case "item/tool/requestUserInput":
		answers := object{}
		for _, question := range request.Questions {
			given := answer.Answers[question.ID]
			if declined || given == nil {
				given = []string{}
			}
			answers[question.ID] = object{"answers": given}
		}
		return object{"answers": answers}
	case "item/permissions/requestApproval":
		var params struct{ Permissions json.RawMessage }
		_ = json.Unmarshal(asked.Params, &params)
		if declined {
			return object{"permissions": object{}, "scope": "turn"}
		}
		return object{"permissions": params.Permissions, "scope": scope}
	case "mcpServer/elicitation/request":
		if declined {
			return object{"action": "decline", "content": nil}
		}
		content, complete := elicited(asked.Params, answer.Answers)
		if !complete { // A required question was skipped.
			return object{"action": "decline", "content": nil}
		}
		return object{"action": "accept", "content": content}
	}
	switch answer.Decision {
	case Accept:
		return object{"decision": "accept"}
	case AcceptSession:
		return object{"decision": "acceptForSession"}
	}
	return object{"decision": "decline"}
}

type formSchema struct {
	Properties map[string]struct {
		Type, Title, Description string
		Enum                     []string
	}
	Required []string
}

// formQuestions turns an MCP elicitation form into questions.
func formQuestions(schema formSchema) []Question {
	names := []string{}
	for name := range schema.Properties {
		names = append(names, name)
	}
	slices.Sort(names)
	questions := []Question{}
	for _, name := range names {
		property := schema.Properties[name]
		question := Question{ID: name, Header: firstNonEmpty(property.Title, name), Text: firstNonEmpty(property.Description, property.Title, name), Options: []Option{}}
		if property.Type == "boolean" {
			property.Enum = []string{"true", "false"}
		}
		for _, value := range property.Enum {
			question.Options = append(question.Options, Option{Label: value})
		}
		questions = append(questions, question)
	}
	return questions
}

// elicited converts the answers to the types the form's schema asks for, and
// reports whether it has all that the schema requires.
func elicited(params json.RawMessage, answers map[string][]string) (content object, complete bool) {
	var form struct {
		Schema formSchema `json:"requestedSchema"`
	}
	_ = json.Unmarshal(params, &form)
	content = object{}
	for name, property := range form.Schema.Properties {
		if len(answers[name]) == 0 || answers[name][0] == "" {
			continue
		}
		value := answers[name][0]
		content[name] = value
		switch property.Type {
		case "boolean":
			content[name] = value == "true"
		case "number", "integer":
			if number, err := strconv.ParseFloat(value, 64); err == nil {
				content[name] = number
			}
		case "array":
			content[name] = answers[name]
		}
	}
	for _, name := range form.Schema.Required {
		if content[name] == nil {
			return nil, false
		}
	}
	return content, true
}

type codexItem struct {
	ID, Type, Text, Status string
	Phase                  string
	Command, Cwd           string
	Output                 string `json:"aggregatedOutput"`
	ExitCode               *int
	Summary, Content       json.RawMessage
	Changes                []struct{ Path, Diff string }
	Server, Tool, Query    string
	Arguments, Result      json.RawMessage
	Error                  *struct{ Message string }
	ContentItems           json.RawMessage
	Prompt                 string
	ReceiverThreadIDs      []string
	AgentThreadID          string
	Path, Review           string
}

type codexParams struct {
	ThreadID, TurnID, ItemID string
	Delta                    string
	SummaryIndex             int
	Item                     codexItem
	Turn                     struct {
		ID, Status string
		Error      *struct{ Message string }
	}
	Plan       []struct{ Step, Status string }
	TokenUsage struct {
		Total, Last struct {
			TotalTokens, InputTokens, CachedInputTokens, OutputTokens int64
		}
		ModelContextWindow int64
	}
	RequestID json.RawMessage
	Error     struct{ Message string }
	WillRetry bool
	Message   string

	// Approval requests.
	Command, Reason, Cwd string
	NetworkContext       json.RawMessage `json:"networkApprovalContext"`
	Permissions          json.RawMessage
	Questions            []struct {
		ID, Header, Question string
		IsSecret             bool
		Options              []Option
	}
	Mode, URL string
	Schema    formSchema `json:"requestedSchema"`
}

func (s *codexSession) message(message rpcMessage) {
	var params codexParams
	// Fields that differ in type between methods fail alone, not the message.
	_ = json.Unmarshal(message.Params, &params)
	if len(message.ID) > 0 {
		s.ask(message, params)
		return
	}
	s.mu.Lock()
	thread := s.thread
	s.mu.Unlock()
	parent := ""
	if params.ThreadID != "" && thread != "" && params.ThreadID != thread {
		if parent = s.children[params.ThreadID]; parent == "" {
			return
		}
	}
	add := func(id, text string, output bool) {
		s.emit(event{Append: &appended{ID: id, Text: text, Output: output}})
	}
	switch message.Method {
	case "turn/started":
		if parent == "" {
			s.setTurn(params.Turn.ID)
			s.emit(event{NativeTurn: params.Turn.ID})
		}
	case "turn/completed":
		if parent != "" {
			return
		}
		s.setTurn("")
		clear(s.diffs)
		done := turnResult{Interrupted: params.Turn.Status == "interrupted"}
		if params.Turn.Status == "failed" {
			done.Error = "the turn failed"
			if params.Turn.Error != nil {
				done.Error = params.Turn.Error.Message
			}
		}
		s.emit(event{Done: &done})
	case "item/started":
		s.item(params.Item, parent, itemRunning)
	case "item/completed":
		s.item(params.Item, parent, itemDone)
	case "item/agentMessage/delta", "item/plan/delta":
		add(params.ItemID, params.Delta, false)
	case "item/reasoning/summaryPartAdded":
		if params.SummaryIndex > 0 {
			add(params.ItemID, "\n\n", false)
		}
	case "item/reasoning/summaryTextDelta":
		add(params.ItemID, params.Delta, false)
	case "item/commandExecution/outputDelta":
		add(params.ItemID, params.Delta, true)
	case "turn/plan/updated":
		if parent != "" {
			return
		}
		todos := []Todo{}
		for index, step := range params.Plan {
			todos = append(todos, Todo{ID: fmt.Sprint(index + 1), Title: step.Step, Status: strings.Replace(step.Status, "inProgress", "in_progress", 1)})
		}
		s.emit(event{Todos: todos})
	case "thread/tokenUsage/updated":
		if parent != "" {
			return
		}
		usage := params.TokenUsage
		// ponytail: assumes an OpenAI model and reports no cost, since Codex
		// tells neither; ask the router if it serves Codex other models.
		s.emit(event{Usage: &Usage{CacheExpiresAt: expiry(time.Now(), openAICache),
			ContextTokens: usage.Last.TotalTokens, ContextWindow: usage.ModelContextWindow,
			InputTokens: usage.Total.InputTokens, CachedTokens: usage.Total.CachedInputTokens, OutputTokens: usage.Total.OutputTokens}})
	case "serverRequest/resolved":
		if id := s.asked.withdraw(string(params.RequestID)); id != "" {
			s.emit(event{Resolved: id})
		}
	case "error":
		if params.WillRetry {
			s.emit(event{Item: &Item{ID: "retry-" + params.TurnID, Kind: "notice", Status: itemDone, Text: "Retrying: " + params.Error.Message}})
		}
	}
}

func (s *codexSession) setTurn(id string) {
	s.mu.Lock()
	s.turn = id
	s.mu.Unlock()
}

func (s *codexSession) item(native codexItem, parent, status string) {
	item := Item{ID: native.ID, Kind: "tool", Status: status, Parent: parent}
	switch native.Status {
	case "failed", "declined":
		item.Status = itemFailed
	}
	switch native.Type {
	case "agentMessage":
		item.Kind, item.Text = "assistant", native.Text
	case "plan":
		item.Kind, item.Text = "plan", native.Text
	case "reasoning":
		var summary []string
		_ = json.Unmarshal(native.Summary, &summary)
		item.Kind, item.Text = "reasoning", strings.Join(summary, "\n\n")
	case "commandExecution":
		item.Tool, item.Title, item.Input = "Shell", firstLine(native.Command), native.Command
		item.Output, item.ExitCode = native.Output, native.ExitCode
	case "fileChange":
		paths, diffs := []string{}, []string{}
		for _, change := range native.Changes {
			paths = append(paths, change.Path)
			diffs = append(diffs, "--- "+change.Path+"\n+++ "+change.Path+"\n"+change.Diff)
		}
		item.Tool, item.Title, item.Input = "Edit", strings.Join(paths, ", "), strings.Join(diffs, "\n")
		s.diffs[native.ID] = item.Input
	case "mcpToolCall":
		item.Tool, item.Title, item.Input = native.Server+"."+native.Tool, native.Tool, compactJSON(native.Arguments)
		item.Output = compactJSON(native.Result)
		if native.Error != nil {
			item.Output, item.Status = native.Error.Message, itemFailed
		}
	case "dynamicToolCall":
		item.Tool, item.Title, item.Input, item.Output = native.Tool, native.Tool, compactJSON(native.Arguments), compactJSON(native.ContentItems)
	case "webSearch":
		item.Tool, item.Title = "Web search", native.Query
	case "imageView":
		item.Tool, item.Title = "View image", native.Path
	case "collabAgentToolCall":
		item.Tool, item.Title, item.Input = "Agent", firstNonEmpty(firstLine(native.Prompt), native.Tool), native.Prompt
		if native.Tool == "spawnAgent" {
			for _, child := range native.ReceiverThreadIDs {
				s.children[child] = native.ID
			}
		}
	case "subAgentActivity":
		if s.children[native.AgentThreadID] == "" {
			s.children[native.AgentThreadID] = native.ID
		}
		item.Tool, item.Title = "Agent", "Subagent"
	case "contextCompaction":
		item.Kind, item.Text = "notice", "The conversation was compacted."
	case "enteredReviewMode", "exitedReviewMode":
		item.Kind, item.Text = "assistant", native.Review
	default: // userMessage, which the manager already added, and new types
		return
	}
	if item.Text == "" && (item.Kind == "reasoning" || item.Kind == "assistant") && status == itemDone {
		// Nothing streamed either, unless the item already exists.
		s.emit(event{Item: &Item{ID: native.ID, Status: itemDone}})
		return
	}
	if item.Text == "" && item.Kind != "tool" {
		return // Created by its first delta.
	}
	s.emit(event{Item: &item})
}

func firstLine(text string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return first
}

func (s *codexSession) ask(message rpcMessage, params codexParams) {
	request := Request{Kind: "approval", Reason: params.Reason, Session: true}
	switch message.Method {
	case "item/commandExecution/requestApproval":
		request.Tool, request.Title, request.Detail = "Shell", "Run this command?", params.Command
		if params.Command == "" {
			request.Title, request.Detail = "Allow network access?", compactJSON(params.NetworkContext)
		}
	case "item/fileChange/requestApproval":
		request.Tool, request.Title, request.Detail = "Edit", "Apply these edits?", s.diffs[params.ItemID]
	case "item/permissions/requestApproval":
		request.Tool, request.Title, request.Detail = "Permissions", "Grant these permissions?", compactJSON(params.Permissions)
	case "item/tool/requestUserInput":
		request.Kind, request.Title, request.Session = "question", "The agent has a question", false
		for _, question := range params.Questions {
			options := question.Options
			if options == nil {
				options = []Option{}
			}
			request.Questions = append(request.Questions, Question{ID: question.ID, Header: question.Header, Text: question.Question, Options: options, Secret: question.IsSecret})
		}
	case "mcpServer/elicitation/request":
		request.Tool, request.Title, request.Reason, request.Session = "MCP", params.Message, "", false
		if request.Detail = params.URL; params.URL == "" {
			if request.Questions = formQuestions(params.Schema); len(request.Questions) > 0 {
				request.Kind = "question"
			}
		}
	default:
		_ = s.refuse(message.ID, "mindctl does not support "+message.Method)
		return
	}
	request.ID = s.asked.add(message)
	s.emit(event{Request: &request})
}

func probeCodex(dir string, env []string) ([]Model, error) {
	r, err := startRPC(context.Background(), dir, env, []string{"codex", "app-server"}, func(rpcMessage) {}, func(error) {})
	if err != nil {
		return nil, err
	}
	defer r.close()
	if err := initializeCodex(r); err != nil {
		return nil, err
	}
	var listed struct {
		Data []struct {
			ID, DisplayName, Description string
			Hidden                       bool
			Efforts                      []struct{ ReasoningEffort string } `json:"supportedReasoningEfforts"`
		}
	}
	if err := r.call("model/list", object{}, &listed, probeTimeout); err != nil {
		return nil, err
	}
	models := []Model{}
	for _, listed := range listed.Data {
		if listed.Hidden {
			continue
		}
		model := Model{ID: listed.ID, Name: listed.DisplayName, Description: listed.Description}
		for _, effort := range listed.Efforts {
			model.Efforts = append(model.Efforts, effort.ReasoningEffort)
		}
		models = append(models, model)
	}
	return models, nil
}
