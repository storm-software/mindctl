package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeAgent has one task. "wait" works until it is canceled, and anything
// else is echoed.
type fakeAgent struct {
	url string

	mu       sync.Mutex
	task     Task
	canceled chan struct{}
}

func (f *fakeAgent) Card(extended bool) AgentCard {
	card := AgentCard{Name: "fake", SupportedInterfaces: []AgentInterface{
		{URL: "grpc.example.test:443", ProtocolBinding: "GRPC", ProtocolVersion: Version},
		{URL: f.url, ProtocolBinding: BindingJSONRPC, ProtocolVersion: Version},
	}}
	if extended {
		card.Name = "fake, extended"
	}
	return card
}

func (f *fakeAgent) Send(_ context.Context, request SendMessageRequest) (Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceled = make(chan struct{})
	f.task = Task{ID: "T", ContextID: "C", Status: TaskStatus{State: StateWorking}, History: []Message{request.Message}}
	return f.task, nil
}

func (f *fakeAgent) Get(_ context.Context, request GetTaskRequest) (Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if request.ID != f.task.ID {
		return Task{}, ErrTaskNotFound
	}
	return f.task, nil
}

func (f *fakeAgent) List(context.Context, ListTasksRequest) (ListTasksResponse, error) {
	return ListTasksResponse{}, errors.New("a secret detail")
}

func (f *fakeAgent) Cancel(ctx context.Context, request CancelTaskRequest) (Task, error) {
	f.mu.Lock()
	f.task.Status.State = StateCanceled
	close(f.canceled)
	f.mu.Unlock()
	return f.Get(ctx, GetTaskRequest{ID: request.ID})
}

func (f *fakeAgent) Subscribe(_ context.Context, id string) (<-chan StreamResponse, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != f.task.ID {
		return nil, nil, ErrTaskNotFound
	}
	if f.task.Status.State.Terminal() {
		return nil, nil, ErrUnsupportedOperation
	}
	task, canceled, updates := f.task, f.canceled, make(chan StreamResponse, 8)
	go func() {
		defer close(updates)
		updates <- StreamResponse{Task: &task}
		state, text := StateCompleted, *task.History[0].Parts[0].Text
		if text == "wait" {
			<-canceled
			state = StateCanceled
		} else {
			updates <- StreamResponse{ArtifactUpdate: &TaskArtifactUpdateEvent{TaskID: id, ContextID: "C", Artifact: Artifact{ArtifactID: "reply", Parts: []Part{TextPart(text)}}}}
		}
		f.mu.Lock()
		f.task.Status.State = state
		f.mu.Unlock()
		updates <- StreamResponse{StatusUpdate: &TaskStatusUpdateEvent{TaskID: id, ContextID: "C", Status: TaskStatus{State: state}}}
	}()
	return updates, func() {}, nil
}

func serveFake(t *testing.T) (*httptest.Server, *Client) {
	t.Helper()
	agent, mux := &fakeAgent{}, http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	agent.url = server.URL + "/a2a"
	handler := Handler(agent)
	mux.HandleFunc(CardPath, func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(agent.Card(false)) })
	mux.HandleFunc("/a2a", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})
	client, err := Fetch(t.Context(), server.URL+CardPath, "token")
	if err != nil {
		t.Fatal(err)
	}
	return server, client
}

func say(text string) SendMessageRequest {
	return SendMessageRequest{Message: Message{MessageID: "M", Role: RoleUser, Parts: []Part{TextPart(text)}}}
}

func TestClientAndServer(t *testing.T) {
	server, client := serveFake(t)
	ctx := t.Context()

	// A send waits for the end of the task, unless it asks not to.
	sent, err := client.SendMessage(ctx, say("hello"))
	if err != nil || sent.Task == nil || sent.Task.Status.State != StateCompleted {
		t.Fatalf("blocking send: %+v %v", sent, err)
	}

	var seen []StreamResponse
	collect := func(event StreamResponse) error { seen = append(seen, event); return nil }
	if err := client.SendStreamingMessage(ctx, say("hello"), collect); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 || seen[0].Task == nil || seen[1].ArtifactUpdate == nil || *seen[1].ArtifactUpdate.Artifact.Parts[0].Text != "hello" ||
		seen[2].StatusUpdate == nil || seen[2].StatusUpdate.Status.State != StateCompleted {
		t.Fatalf("stream: %+v", seen)
	}
	if err := client.SubscribeToTask(ctx, "T", collect); !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("subscribed to a task that ended: %v", err)
	}

	waiting := say("wait")
	waiting.Configuration.ReturnImmediately = true
	if sent, err = client.SendMessage(ctx, waiting); err != nil || sent.Task.Status.State != StateWorking {
		t.Fatalf("immediate send: %+v %v", sent, err)
	}
	if task, err := client.CancelTask(ctx, "T"); err != nil || task.Status.State != StateCanceled {
		t.Fatalf("cancel: %+v %v", task, err)
	}
	if _, err := client.GetTask(ctx, GetTaskRequest{ID: "nope"}); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("unknown task: %v", err)
	}
	// What went wrong inside is not for clients.
	if _, err := client.ListTasks(ctx, ListTasksRequest{}); !errors.Is(err, ErrInternal) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("internal error: %v", err)
	}
	if card, err := client.GetExtendedAgentCard(ctx); err != nil || card.Name != "fake, extended" {
		t.Fatalf("extended card: %+v %v", card, err)
	}
	if _, err := NewClient(server.URL+"/a2a", "wrong").GetTask(ctx, GetTaskRequest{ID: "T"}); err == nil {
		t.Fatal("called with a wrong token")
	}
}

func TestServerRefusals(t *testing.T) {
	server, _ := serveFake(t)
	message := `{"messageId":"M","role":"ROLE_USER","parts":[{"text":"x"}]}`
	for name, test := range map[string]struct {
		version, body string
		code          int
	}{
		"not JSON":           {Version, `{`, ErrParse.Code},
		"a batch":            {Version, `[]`, ErrInvalidRequest.Code},
		"no ID":              {Version, `{"jsonrpc":"2.0","method":"ListTasks"}`, ErrInvalidRequest.Code},
		"no version":         {"", `{"jsonrpc":"2.0","id":1,"method":"ListTasks"}`, ErrVersionNotSupported.Code},
		"version 0.3":        {"0.3", `{"jsonrpc":"2.0","id":1,"method":"ListTasks"}`, ErrVersionNotSupported.Code},
		"a v0.3 method":      {Version, `{"jsonrpc":"2.0","id":1,"method":"message/send"}`, ErrMethodNotFound.Code},
		"no params":          {Version, `{"jsonrpc":"2.0","id":1,"method":"GetTask"}`, ErrInvalidParams.Code},
		"no message ID":      {Version, `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"role":"ROLE_USER","parts":[{"text":"x"}]}}}`, ErrInvalidParams.Code},
		"two kinds of part":  {Version, `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"M","role":"ROLE_USER","parts":[{"text":"x","url":"y"}]}}}`, ErrInvalidParams.Code},
		"push notifications": {Version, `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":` + message + `,"configuration":{"taskPushNotificationConfig":{"url":"x"}}}}`, ErrPushNotificationNotSupported.Code},
		"page size":          {Version, `{"jsonrpc":"2.0","id":1,"method":"ListTasks","params":{"pageSize":101}}`, ErrInvalidParams.Code},
	} {
		request, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/a2a", strings.NewReader(test.body))
		request.Header.Set("Authorization", "Bearer token")
		if test.version != "" {
			request.Header.Set(VersionHeader, test.version)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		var answer struct{ Error rpcError }
		if err := json.Unmarshal(body, &answer); err != nil || answer.Error.Code != test.code {
			t.Errorf("%s: %s", name, body)
		}
		if reasons[test.code] != "" && !strings.Contains(string(answer.Error.Data), reasons[test.code]) {
			t.Errorf("%s has no reason: %s", name, body)
		}
	}
}

// The token must not follow a card to another host in the clear.
func TestFetchKeepsTheToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode((&fakeAgent{url: "http://elsewhere.example.test/a2a"}).Card(false))
	}))
	defer server.Close()
	if _, err := Fetch(t.Context(), server.URL, "token"); err == nil {
		t.Fatal("the token would go to another host")
	}
	if _, err := Fetch(t.Context(), server.URL, ""); err != nil {
		t.Fatal(err)
	}
}
