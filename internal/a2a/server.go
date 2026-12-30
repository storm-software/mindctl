package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxBody    = 32 << 20
	streamPing = 20 * time.Second
	// maxStream ends streams now and then, so that a client whose access was
	// revoked or has expired must authenticate again.
	maxStream = 15 * time.Minute
)

// Agent does the work behind a Handler. Errors that are not an *Error reach
// the client as an internal error, without their text.
type Agent interface {
	// Card returns the public card, or the one for authenticated clients.
	Card(extended bool) AgentCard
	// Send accepts a message and returns its task at once. The Handler waits
	// for the task when the client wants that.
	Send(ctx context.Context, request SendMessageRequest) (Task, error)
	Get(ctx context.Context, request GetTaskRequest) (Task, error)
	List(ctx context.Context, request ListTasksRequest) (ListTasksResponse, error)
	Cancel(ctx context.Context, request CancelTaskRequest) (Task, error)
	// Subscribe returns the task, followed by its changes until it ends. The
	// channel is closed after the last one. A task that has ended is refused
	// with ErrUnsupportedOperation. The caller must call the function.
	Subscribe(ctx context.Context, id string) (<-chan StreamResponse, func(), error)
}

type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Handler serves an agent. It does not authenticate.
func Handler(agent Agent) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		s := &call{w: w, r: r, agent: agent}
		if !json.Valid(body) {
			s.fail(ErrParse)
			return
		}
		var request rpcRequest
		err = json.Unmarshal(body, &request)
		if validID(request.ID) {
			s.id = request.ID
		}
		if err != nil || request.Version != "2.0" || request.Method == "" || s.id == nil {
			s.fail(ErrInvalidRequest)
			return
		}
		version := r.Header.Get(VersionHeader)
		if version == "" {
			version = r.URL.Query().Get(VersionHeader)
		}
		// None at all means version 0.3. Patch numbers do not count.
		if version != Version && !strings.HasPrefix(version, Version+".") {
			s.fail(ErrVersionNotSupported)
			return
		}
		s.serve(request)
	})
}

// validID accepts what JSON-RPC allows in a request that wants an answer.
func validID(id json.RawMessage) bool {
	var value any
	if json.Unmarshal(id, &value) != nil {
		return false
	}
	switch value.(type) {
	case string, float64:
		return true
	}
	return false
}

// call is one request being answered.
type call struct {
	w     http.ResponseWriter
	r     *http.Request
	agent Agent
	id    json.RawMessage
}

func (s *call) serve(request rpcRequest) {
	ctx := s.r.Context()
	params := func(value any) bool {
		if len(request.Params) > 0 && json.Unmarshal(request.Params, value) == nil {
			return true
		}
		s.fail(ErrInvalidParams)
		return false
	}
	switch request.Method {
	case "SendMessage", "SendStreamingMessage":
		var input SendMessageRequest
		if !params(&input) {
			return
		}
		if err := checkSend(input); err != nil {
			s.fail(err)
			return
		}
		task, err := s.agent.Send(ctx, input)
		switch {
		case err != nil:
			s.fail(err)
		case request.Method == "SendStreamingMessage":
			s.stream(task, input.Configuration.HistoryLength)
		default:
			if !input.Configuration.ReturnImmediately {
				task, err = s.wait(ctx, task, input.Configuration.HistoryLength)
			}
			s.answer(StreamResponse{Task: &task}, err)
		}
	case "GetTask":
		var input GetTaskRequest
		if !params(&input) {
			return
		}
		if err := checkID(input.ID, input.HistoryLength); err != nil {
			s.fail(err)
			return
		}
		task, err := s.agent.Get(ctx, input)
		s.answer(task, err)
	case "ListTasks":
		var input ListTasksRequest
		if len(request.Params) > 0 && !params(&input) {
			return
		}
		if err := checkList(input); err != nil {
			s.fail(err)
			return
		}
		listed, err := s.agent.List(ctx, input)
		s.answer(listed, err)
	case "CancelTask":
		var input CancelTaskRequest
		if !params(&input) {
			return
		}
		if err := checkID(input.ID, nil); err != nil {
			s.fail(err)
			return
		}
		task, err := s.agent.Cancel(ctx, input)
		s.answer(task, err)
	case "SubscribeToTask":
		var input SubscribeToTaskRequest
		if !params(&input) {
			return
		}
		if err := checkID(input.ID, nil); err != nil {
			s.fail(err)
			return
		}
		updates, stop, err := s.agent.Subscribe(ctx, input.ID)
		if err != nil {
			s.fail(err)
			return
		}
		defer stop()
		s.events(updates)
	case "GetExtendedAgentCard":
		s.answer(s.agent.Card(true), nil)
	case "CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig",
		"ListTaskPushNotificationConfigs", "DeleteTaskPushNotificationConfig":
		s.fail(ErrPushNotificationNotSupported)
	default:
		s.fail(ErrMethodNotFound)
	}
}

func checkSend(request SendMessageRequest) error {
	message := request.Message
	switch {
	case message.MessageID == "":
		return ErrInvalidParams.With("message.messageId is required")
	case message.Role != RoleUser:
		return ErrInvalidParams.With("message.role must be " + string(RoleUser))
	case len(message.Parts) == 0:
		return ErrInvalidParams.With("message.parts must not be empty")
	case len(request.Configuration.TaskPushNotificationConfig) > 0 && string(request.Configuration.TaskPushNotificationConfig) != "null":
		return ErrPushNotificationNotSupported
	}
	for index, part := range message.Parts {
		if !part.valid() {
			return ErrInvalidParams.With(fmt.Sprintf("message.parts[%d] must have exactly one of text, raw, url and data", index))
		}
	}
	return checkHistory(request.Configuration.HistoryLength)
}

func checkID(id string, history *int) error {
	if id == "" {
		return ErrInvalidParams.With("id is required")
	}
	return checkHistory(history)
}

func checkHistory(length *int) error {
	if length != nil && *length < 0 {
		return ErrInvalidParams.With("historyLength must not be negative")
	}
	return nil
}

func checkList(request ListTasksRequest) error {
	if request.PageSize != nil && (*request.PageSize < 1 || *request.PageSize > 100) {
		return ErrInvalidParams.With("pageSize must be between 1 and 100")
	}
	if request.Status != "" && !request.Status.known() {
		return ErrInvalidParams.With("status is not a task state")
	}
	return checkHistory(request.HistoryLength)
}

// wait returns the task once it has ended or needs its client. A server that
// stops ends the subscription, and the client then gets the task as it is.
func (s *call) wait(ctx context.Context, task Task, history *int) (Task, error) {
	settled := func(state TaskState) bool { return state.Terminal() || state.Interrupted() }
	if settled(task.Status.State) {
		return task, nil
	}
	updates, stop, err := s.agent.Subscribe(ctx, task.ID)
	if err != nil && !errors.Is(err, ErrUnsupportedOperation) { // Else it has ended.
		return Task{}, err
	}
	if err == nil {
		defer stop()
		for update := range updates {
			if update.StatusUpdate != nil && settled(update.StatusUpdate.Status.State) ||
				update.Task != nil && settled(update.Task.Status.State) {
				break
			}
		}
	}
	return s.agent.Get(ctx, GetTaskRequest{ID: task.ID, HistoryLength: history})
}

// stream answers with a task that was just sent and its changes.
func (s *call) stream(task Task, history *int) {
	if !task.Status.State.Terminal() {
		updates, stop, err := s.agent.Subscribe(s.r.Context(), task.ID)
		if err == nil {
			defer stop()
			s.events(updates)
			return
		}
		if !errors.Is(err, ErrUnsupportedOperation) {
			s.fail(err)
			return
		}
		// It ended before it could be followed.
		if task, err = s.agent.Get(s.r.Context(), GetTaskRequest{ID: task.ID, HistoryLength: history}); err != nil {
			s.fail(err)
			return
		}
	}
	only := make(chan StreamResponse, 1)
	only <- StreamResponse{Task: &task}
	close(only)
	s.events(only)
}

func (s *call) events(updates <-chan StreamResponse) {
	header := s.w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(s.w)
	ping, end := time.NewTicker(streamPing), time.NewTimer(maxStream)
	defer ping.Stop()
	defer end.Stop()
	for {
		var err error
		select {
		case update, ok := <-updates:
			if !ok {
				return
			}
			var body []byte
			if body, err = json.Marshal(rpcResponse{Version: "2.0", ID: s.id, Result: update}); err == nil {
				_, err = fmt.Fprintf(s.w, "data: %s\n\n", body)
			}
		case <-ping.C:
			_, err = io.WriteString(s.w, ": ping\n\n")
		case <-end.C:
			return
		case <-s.r.Context().Done():
			return
		}
		if err != nil || controller.Flush() != nil {
			return
		}
	}
}

func (s *call) answer(result any, err error) {
	if err != nil {
		s.fail(err)
		return
	}
	s.write(rpcResponse{Version: "2.0", ID: s.id, Result: result})
}

func (s *call) fail(err error) {
	known := ErrInternal
	errors.As(err, &known)
	id := s.id
	if id == nil {
		id = json.RawMessage("null")
	}
	s.write(rpcResponse{Version: "2.0", ID: id, Error: known.wire()})
}

func (s *call) write(response rpcResponse) {
	s.w.Header().Set("Content-Type", "application/json")
	s.w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(s.w).Encode(response)
}
