package control

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/a2a"
	"github.com/storm-software/mindctl/internal/inference"
)

func a2aManager(t *testing.T, options Options) *Manager {
	t.Helper()
	options.Store, options.Dir, options.Environ = testStore(t), t.TempDir(), os.Environ()
	m, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// a2aClient serves a manager over A2A to a caller, and publishes its card.
func a2aClient(t *testing.T, m *Manager, caller string) (*a2a.Client, string) {
	t.Helper()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(func() { m.EndSubscriptions(); server.CloseClientConnections(); server.Close() })
	agent := m.A2A(caller, server.URL+"/a2a")
	mux.Handle("/a2a", a2a.Handler(agent))
	mux.HandleFunc(a2a.CardPath, func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(agent.Card(false)) })
	return a2a.NewClient(server.URL+"/a2a", ""), server.URL + a2a.CardPath
}

func toThread(thread, task string, parts ...a2a.Part) a2a.SendMessageRequest {
	return a2a.SendMessageRequest{Message: a2a.Message{MessageID: "client", ContextID: thread, TaskID: task, Role: a2a.RoleUser, Parts: parts}}
}

func atOnce(request a2a.SendMessageRequest) a2a.SendMessageRequest {
	request.Configuration.ReturnImmediately = true
	return request
}

// tell sends a message and returns its task, which must be in the state.
func tell(t *testing.T, client *a2a.Client, state a2a.TaskState, request a2a.SendMessageRequest) a2a.Task {
	t.Helper()
	sent, err := client.SendMessage(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if sent.Task.Status.State != state {
		body, _ := json.Marshal(sent.Task)
		t.Fatalf("the task is not %s: %s", state, body)
	}
	return *sent.Task
}

func TestThreadsOverA2A(t *testing.T) {
	fakeOnPath(t)
	m := a2aManager(t, Options{Routed: true})
	client, _ := a2aClient(t, m, "")
	ctx := t.Context()

	refused := tell(t, client, a2a.StateRejected, toThread("", "", a2a.TextPart("hello")))
	if !strings.Contains(partsText(refused.Status.Message.Parts), "project") {
		t.Fatalf("without a project: %+v", refused.Status.Message)
	}
	if _, err := m.AddProject(testRepository(t), "app"); err != nil {
		t.Fatal(err)
	}

	// The metadata chooses the agent, but never more permission.
	first := toThread("", "", a2a.TextPart("edit"))
	first.Metadata = a2a.Metadata{"mindctl": json.RawMessage(`{"project":"app","name":"from outside","permission":"full"}`)}
	task := tell(t, client, a2a.StateCompleted, first)
	m.mu.Lock()
	thread := m.threads[task.ContextID].view()
	m.mu.Unlock()
	if thread.Permission != Supervised || thread.Title != "from outside" || !thread.Worktree {
		t.Fatalf("the thread: %+v", thread)
	}
	if replyText(task) != "edited" || len(task.Artifacts) != 2 {
		t.Fatalf("artifacts: %+v", task.Artifacts)
	}
	var changes turnChanges
	if err := json.Unmarshal(task.Artifacts[1].Parts[0].Data, &changes); err != nil || changes.Branch != thread.Branch || len(changes.Files) != 2 {
		t.Fatalf("changes: %+v %v", changes, err)
	}

	// It has not ended while its changes are being listed.
	m.mu.Lock()
	busy := m.threads[task.ContextID]
	m.mu.Unlock()
	busy.op.Lock()
	m.mu.Lock()
	busy.recording = 1
	m.mu.Unlock()
	listing, err := client.GetTask(ctx, a2a.GetTaskRequest{ID: task.ID})
	m.mu.Lock()
	busy.recording = 0
	m.mu.Unlock()
	busy.op.Unlock()
	if err != nil || listing.Status.State != a2a.StateWorking {
		t.Fatalf("while its changes are listed: %+v %v", listing.Status, err)
	}

	// A second message continues the thread, with a file. Its stream begins
	// with the task and ends with its last status.
	var seen []a2a.StreamResponse
	reply := ""
	err = client.SendStreamingMessage(ctx, toThread(task.ContextID, "", a2a.TextPart("read"), a2a.Part{Raw: []byte("notes"), Filename: "a.txt", MediaType: "text/plain"}), func(event a2a.StreamResponse) error {
		seen = append(seen, event)
		if made := event.ArtifactUpdate; made != nil && made.Artifact.ArtifactID == "reply" {
			if !made.Append {
				reply = ""
			}
			reply += *made.Artifact.Parts[0].Text
		}
		return nil
	})
	if err != nil || seen[0].Task == nil || seen[len(seen)-1].StatusUpdate == nil || seen[len(seen)-1].StatusUpdate.Status.State != a2a.StateCompleted {
		t.Fatalf("stream: %+v %v", seen, err)
	}
	second, err := client.GetTask(ctx, a2a.GetTaskRequest{ID: seen[0].Task.ID})
	if err != nil || second.ContextID != task.ContextID || replyText(second) != reply || !strings.Contains(reply, "notes") {
		t.Fatalf("streamed %q, got %+v %v", reply, second, err)
	}
	if err := client.SubscribeToTask(ctx, second.ID, func(a2a.StreamResponse) error { return nil }); !errors.Is(err, a2a.ErrUnsupportedOperation) {
		t.Fatalf("followed a task that ended: %v", err)
	}

	// An approval.
	asked := tell(t, client, a2a.StateInputRequired, toThread(task.ContextID, "", a2a.TextPart("write")))
	var request Request
	for _, part := range asked.Status.Message.Parts {
		if part.Data != nil {
			_ = json.Unmarshal(part.Data, &request)
		}
	}
	if request.Kind != "approval" || request.Detail == "" {
		t.Fatalf("the request: %+v", asked.Status.Message)
	}
	if _, err := client.SendMessage(ctx, toThread("", asked.ID, a2a.TextPart("sure"))); !errors.Is(err, a2a.ErrInvalidParams) {
		t.Fatalf("approved with text: %v", err)
	}
	if _, err := client.SendMessage(ctx, toThread("elsewhere", asked.ID, a2a.TextPart("sure"))); !errors.Is(err, a2a.ErrInvalidParams) {
		t.Fatalf("a task in another context: %v", err)
	}
	approved := tell(t, client, a2a.StateCompleted, toThread("", asked.ID, a2a.DataPart(Answer{RequestID: request.ID, Decision: Accept})))
	if approved.ID != asked.ID || !strings.Contains(replyText(approved), `"behavior":"allow"`) {
		t.Fatalf("approved: %+v", approved)
	}
	// A question is answered with text.
	asked = tell(t, client, a2a.StateInputRequired, toThread(task.ContextID, "", a2a.TextPart("ask")))
	if answered := tell(t, client, a2a.StateCompleted, toThread("", asked.ID, a2a.TextPart("B"))); !strings.Contains(replyText(answered), `"Which?":"B"`) {
		t.Fatalf("answered: %+v", answered)
	}

	// Cancels: one that runs, and one that waits for it.
	sent, err := client.SendMessage(ctx, atOnce(toThread(task.ContextID, "", a2a.TextPart("wait"))))
	if err != nil {
		t.Fatal(err)
	}
	running := *sent.Task
	eventually(t, m, task.ContextID, "the wait", func(_ Thread, items []Item) bool { return last(items, "assistant").Text == "waiting" })
	if running, err = client.GetTask(ctx, a2a.GetTaskRequest{ID: running.ID}); err != nil || running.Status.State != a2a.StateWorking {
		t.Fatalf("running: %+v %v", running, err)
	}
	queued := tell(t, client, a2a.StateSubmitted, atOnce(toThread(task.ContextID, "", a2a.TextPart("later"))))
	if canceled, err := client.CancelTask(ctx, queued.ID); err != nil || canceled.Status.State != a2a.StateCanceled {
		t.Fatalf("canceled the queued: %+v %v", canceled, err)
	}
	if canceled, err := client.CancelTask(ctx, running.ID); err != nil || canceled.Status.State != a2a.StateCanceled {
		t.Fatalf("canceled the running: %+v %v", canceled, err)
	}
	if _, err := client.CancelTask(ctx, running.ID); !errors.Is(err, a2a.ErrTaskNotCancelable) {
		t.Fatalf("canceled twice: %v", err)
	}
	if failed := tell(t, client, a2a.StateFailed, toThread(task.ContextID, "", a2a.TextPart("die"))); !strings.Contains(partsText(failed.Status.Message.Parts), "out of memory") {
		t.Fatalf("failed: %+v", failed.Status)
	}

	// The pages have every task once, the latest first.
	size, found, token := 2, []a2a.Task{}, ""
	for {
		page, err := client.ListTasks(ctx, a2a.ListTasksRequest{ContextID: task.ContextID, PageSize: &size, PageToken: token})
		if err != nil || page.TotalSize != 6 {
			t.Fatalf("page: %+v %v", page, err)
		}
		found = append(found, page.Tasks...)
		if token = page.NextPageToken; token == "" {
			break
		}
	}
	if len(found) != 6 || found[5].ID != task.ID || found[4].ID != second.ID || found[0].Artifacts != nil || found[0].History != nil ||
		!slices.IsSortedFunc(found, func(a, b a2a.Task) int { return b.Status.Timestamp.Compare(*a.Status.Timestamp) }) {
		t.Fatalf("listed %+v", found)
	}
	if page, err := client.ListTasks(ctx, a2a.ListTasksRequest{Status: a2a.StateFailed}); err != nil || page.TotalSize != 1 {
		t.Fatalf("the failed ones: %+v %v", page, err)
	}

	for name, test := range map[string]struct {
		request a2a.SendMessageRequest
		want    error
	}{
		"an unknown thread": {toThread("nope", "", a2a.TextPart("x")), a2a.ErrInvalidParams},
		"an unknown task":   {toThread("", "nope", a2a.TextPart("x")), a2a.ErrTaskNotFound},
		"an ended task":     {toThread("", task.ID, a2a.TextPart("x")), a2a.ErrUnsupportedOperation},
		"a URL":             {toThread(task.ContextID, "", a2a.Part{URL: new(string)}), a2a.ErrContentTypeNotSupported},
		"a binary file":     {toThread(task.ContextID, "", a2a.Part{Raw: []byte{0xff, 0}}), a2a.ErrContentTypeNotSupported},
		"an unknown type":   {toThread(task.ContextID, "", a2a.Part{Raw: []byte("x"), MediaType: "application/x-other"}), a2a.ErrContentTypeNotSupported},
		"data for nothing":  {toThread(task.ContextID, "", a2a.DataPart(1)), a2a.ErrContentTypeNotSupported},
	} {
		if _, err := client.SendMessage(ctx, test.request); !errors.Is(err, test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A conversation of another program can only be read.
	chat := &routedChat{t: t, m: m, client: inference.Client{App: "claude", Session: routedSession}}
	chat.ask([]inference.Item{said("user", "hello")}, said("assistant", "hi"))
	routed := m.routedThreads()[0]
	page, err := client.ListTasks(ctx, a2a.ListTasksRequest{ContextID: routed.ID, IncludeArtifacts: true})
	if err != nil || len(page.Tasks) != 1 || replyText(page.Tasks[0]) != "hi" {
		t.Fatalf("routed: %+v %v", page, err)
	}
	if _, err := client.SendMessage(ctx, toThread(routed.ID, "", a2a.TextPart("x"))); !errors.Is(err, a2a.ErrUnsupportedOperation) {
		t.Fatalf("sent to a routed thread: %v", err)
	}
	if _, err := client.CancelTask(ctx, page.Tasks[0].ID); !errors.Is(err, a2a.ErrUnsupportedOperation) {
		t.Fatalf("canceled a routed task: %v", err)
	}

	// Only the card for authenticated clients says what is here.
	public, _ := json.Marshal(m.A2A("", "https://x.test/a2a").Card(false))
	extended, err := client.GetExtendedAgentCard(ctx)
	if err != nil || strings.Contains(string(public), `"projects"`) || strings.Contains(string(public), m.name) ||
		len(extended.Skills) != 4 || !strings.Contains(string(extended.Capabilities.Extensions[0].Params), `"name":"app"`) {
		t.Fatalf("cards: %s, %+v %v", public, extended, err)
	}
}

func TestAgentsOverA2A(t *testing.T) {
	fakeOnPath(t)
	m := a2aManager(t, Options{A2A: true})
	ctx := t.Context()
	parent := newThread(t, m, testRepository(t), Settings{Harness: "claude", Permission: AutoEdit})
	other := newThread(t, m, testRepository(t), Settings{Harness: "claude", Permission: Supervised})
	send(t, m, other.ID, "theirs")
	eventually(t, m, other.ID, "the turn", turns(1))
	client, _ := a2aClient(t, m, parent.ID)

	// A message without a thread starts a worker, whatever its metadata says.
	start := toThread("", "", a2a.TextPart("write"))
	start.Metadata = a2a.Metadata{"mindctl": json.RawMessage(`{"name":"helper","permission":"full","project":"nope"}`)}
	worker := tell(t, client, a2a.StateInputRequired, start)
	m.mu.Lock()
	started := m.threads[worker.ContextID].view()
	m.mu.Unlock()
	if started.Parent != parent.ID || started.Permission != AutoEdit || started.Title != "helper" {
		t.Fatalf("the worker: %+v", started)
	}
	// Its agent would have to ask for this itself, so it cannot allow it.
	approval := toThread("", worker.ID, a2a.DataPart(Answer{RequestID: started.Requests[0].ID, Decision: Accept}))
	if _, err := client.SendMessage(ctx, approval); !errors.Is(err, a2a.ErrUnsupportedOperation) {
		t.Fatalf("a worker was approved by an agent that must ask: %v", err)
	}
	m.mu.Lock()
	m.threads[parent.ID].Permission = FullAccess
	m.mu.Unlock()
	tell(t, client, a2a.StateCompleted, approval)

	// It reaches a thread that it did not start. The transcript says so, and
	// the message is a turn of its own.
	told := tell(t, client, a2a.StateCompleted, toThread(other.ID, "", a2a.TextPart("hello")))
	_, items := eventually(t, m, other.ID, "the second turn", turns(2))
	at := slices.IndexFunc(items, func(item Item) bool { return other.ID+"."+item.ID == told.ID })
	if at < 1 || items[at-1].Kind != "notice" || !strings.Contains(items[at-1].Text, parent.ID) || items[at].Steered {
		t.Fatalf("the transcript: %+v", items)
	}
	// It may answer a question that the user's own turn asks, and no more.
	send(t, m, other.ID, "write")
	view, items := eventually(t, m, other.ID, "an approval", waiting)
	theirs := taskID(other.ID, last(items, "user").ID)
	if _, err := client.SendMessage(ctx, toThread("", theirs, a2a.DataPart(Answer{RequestID: view.Requests[0].ID, Decision: Accept}))); !errors.Is(err, a2a.ErrUnsupportedOperation) {
		t.Fatalf("approved what the user started: %v", err)
	}
	if _, err := client.CancelTask(ctx, theirs); !errors.Is(err, a2a.ErrUnsupportedOperation) {
		t.Fatalf("canceled what the user started: %v", err)
	}
	if err := m.Answer(other.ID, Answer{RequestID: view.Requests[0].ID, Decision: Decline}); err != nil {
		t.Fatal(err)
	}
	eventually(t, m, other.ID, "the third turn", turns(3))
	send(t, m, other.ID, "ask")
	_, items = eventually(t, m, other.ID, "a question", waiting)
	if answered := tell(t, client, a2a.StateCompleted, toThread("", taskID(other.ID, last(items, "user").ID), a2a.TextPart("A"))); !strings.Contains(replyText(answered), `"Which?":"A"`) {
		t.Fatalf("answered: %+v", answered)
	}

	tell(t, client, a2a.StateRejected, toThread(parent.ID, "", a2a.TextPart("me")))
	m.mu.Lock()
	m.received[other.ID] = slices.Repeat([]time.Time{time.Now()}, maxReceived)
	m.mu.Unlock()
	tell(t, client, a2a.StateRejected, toThread(other.ID, "", a2a.TextPart("again")))
	m.mu.Lock()
	m.received[other.ID] = slices.Repeat([]time.Time{time.Now().Add(-2 * time.Hour)}, maxReceived)
	m.mu.Unlock()
	tell(t, client, a2a.StateCompleted, toThread(other.ID, "", a2a.TextPart("again")))

	// Without management.control.a2a, an agent has its own workers only.
	m.mu.Lock()
	m.wide = false
	m.mu.Unlock()
	if page, err := client.ListTasks(ctx, a2a.ListTasksRequest{}); err != nil || page.TotalSize != 1 || page.Tasks[0].ID != worker.ID {
		t.Fatalf("its own: %+v %v", page, err)
	}
	if _, err := client.GetTask(ctx, a2a.GetTaskRequest{ID: told.ID}); !errors.Is(err, a2a.ErrTaskNotFound) {
		t.Fatalf("read another thread: %v", err)
	}
	if _, err := client.SendMessage(ctx, toThread(other.ID, "", a2a.TextPart("x"))); err == nil || !strings.Contains(err.Error(), "no such worker") {
		t.Fatalf("wrote to another thread: %v", err)
	}
}

// An agent on the router that this machine joined has no thread here, and the
// same limits as one that has.
func TestRemoteAgentOverA2A(t *testing.T) {
	fakeOnPath(t)
	m := a2aManager(t, Options{}) // The router decides, and not this machine.
	ctx := t.Context()
	theirs := newThread(t, m, testRepository(t), Settings{Harness: "claude", Permission: FullAccess})
	as := func(from RemoteAgent) *a2a.Client {
		agent, err := m.A2AFrom(from, "http://hub.test/agent")
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(a2a.Handler(agent))
		t.Cleanup(func() { m.EndSubscriptions(); server.CloseClientConnections(); server.Close() })
		return a2a.NewClient(server.URL, "")
	}
	if _, err := m.A2AFrom(RemoteAgent{}, ""); err == nil {
		t.Fatal("an unknown agent got in, as the user")
	}
	from := RemoteAgent{Thread: "FAR", Title: "Far", Agent: "claude", Permission: AutoEdit, Machine: "hub"}
	client := as(from)

	// What it starts has its permission, whatever it asks for.
	start := toThread("", "", a2a.TextPart("write"))
	start.Metadata = a2a.Metadata{"mindctl": json.RawMessage(`{"name":"helper","permission":"full","From":null}`)}
	worker := tell(t, client, a2a.StateInputRequired, start)
	view, items := eventually(t, m, worker.ContextID, "an approval", waiting)
	if view.Parent != "FAR" || view.Permission != AutoEdit || view.Title != "helper" || !view.Worktree {
		t.Fatalf("the worker: %+v", view)
	}
	if items[0].Kind != "notice" || !strings.Contains(items[0].Text, `"Far" (FAR) on hub`) {
		t.Fatalf("the transcript does not say who started it: %+v", items[0])
	}
	m.mu.Lock()
	environ := m.threadEnv(m.threads[worker.ContextID])
	m.mu.Unlock()
	if slices.ContainsFunc(environ, func(value string) bool { return strings.HasPrefix(value, "MINDCTL_AGENT_TOKEN=") }) {
		t.Fatal("a worker can start workers")
	}
	approval := toThread("", worker.ID, a2a.DataPart(Answer{RequestID: view.Requests[0].ID, Decision: Accept}))
	if _, err := client.SendMessage(ctx, approval); !errors.Is(err, a2a.ErrUnsupportedOperation) {
		t.Fatalf("approved what it would have to ask for: %v", err)
	}
	from.Permission = FullAccess
	tell(t, as(from), a2a.StateCompleted, approval)

	// It reaches every thread, as itself and with a turn of its own.
	told := tell(t, client, a2a.StateCompleted, toThread(theirs.ID, "", a2a.TextPart("hello")))
	_, items = eventually(t, m, theirs.ID, "the turn", turns(1))
	at := slices.IndexFunc(items, func(item Item) bool { return theirs.ID+"."+item.ID == told.ID })
	if at < 1 || items[at-1].Kind != "notice" || !strings.Contains(items[at-1].Text, "on hub") || items[at].Steered {
		t.Fatalf("the transcript: %+v", items)
	}
	send(t, m, theirs.ID, "wait")
	_, items = eventually(t, m, theirs.ID, "the wait", func(_ Thread, items []Item) bool { return last(items, "assistant").Text == "waiting" })
	if _, err := client.CancelTask(ctx, taskID(theirs.ID, last(items, "user").ID)); !errors.Is(err, a2a.ErrUnsupportedOperation) {
		t.Fatalf("canceled what the user started: %v", err)
	}
	if err := m.Interrupt(theirs.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, m, theirs.ID, "the stop", turns(2))
	m.mu.Lock()
	m.received[theirs.ID] = slices.Repeat([]time.Time{time.Now()}, maxReceived)
	m.mu.Unlock()
	tell(t, client, a2a.StateRejected, toThread(theirs.ID, "", a2a.TextPart("again")))

	// It has as many workers as an agent here, and must name one of several projects.
	if _, err := m.AddProject(testRepository(t), "second"); err != nil {
		t.Fatal(err)
	}
	refused := tell(t, client, a2a.StateRejected, toThread("", "", a2a.TextPart("where?")))
	if text := *refused.Status.Message.Parts[0].Text; !strings.Contains(text, "--project") || !strings.Contains(text, "second") {
		t.Fatalf("the projects: %s", text)
	}
	m.mu.Lock()
	for range maxWorkers {
		busy := &thread{loaded: true, byID: map[string]*Item{}, Thread: Thread{ID: rand.Text(), Parent: "FAR", Status: StatusRunning}}
		m.threads[busy.ID] = busy
	}
	m.mu.Unlock()
	start.Metadata = a2a.Metadata{"mindctl": json.RawMessage(`{"project":"second"}`)}
	refused = tell(t, client, a2a.StateRejected, start)
	if text := *refused.Status.Message.Parts[0].Text; !strings.Contains(text, "too many workers") {
		t.Fatalf("the ninth worker: %s", text)
	}
}

// A thread here is a thread of another mindctl there.
func TestA2AHarness(t *testing.T) {
	fakeOnPath(t)
	far := a2aManager(t, Options{})
	for _, name := range []string{"far", "other"} {
		if _, err := far.AddProject(testRepository(t), name); err != nil {
			t.Fatal(err)
		}
	}
	_, card := a2aClient(t, far, "")
	near := a2aManager(t, Options{Remotes: []A2AAgent{{ID: "far", Name: "Far", Card: card, Project: "far"}, {ID: "gone", Card: "http://127.0.0.1:1/card"}}})
	for _, kind := range near.Harnesses(false) {
		if kind.ID == "far" && (!kind.Installed || kind.Error != "") || kind.ID == "gone" && kind.Error == "" {
			t.Fatalf("harness: %+v", kind)
		}
	}
	thread := newThread(t, near, t.TempDir(), Settings{Harness: "far", Permission: Supervised})

	send(t, near, thread.ID, "hello")
	view, items := eventually(t, near, thread.ID, "the first turn", turns(1))
	if view.Error != "" || !strings.HasSuffix(last(items, "assistant").Text, "text hello") {
		t.Fatalf("%+v %+v", view, items)
	}
	remote := view.Native
	far.mu.Lock()
	known := far.threads[remote] != nil
	far.mu.Unlock()
	if !known {
		t.Fatalf("the native session %q is not the thread there", remote)
	}

	// What it asks there is asked here, and answered there.
	send(t, near, thread.ID, "write")
	view, _ = eventually(t, near, thread.ID, "an approval", waiting)
	if view.Requests[0].Kind != "approval" || view.Requests[0].Detail == "" {
		t.Fatalf("the request: %+v", view.Requests)
	}
	if err := near.Answer(thread.ID, Answer{RequestID: view.Requests[0].ID, Decision: Accept}); err != nil {
		t.Fatal(err)
	}
	view, items = eventually(t, near, thread.ID, "the second turn", turns(2))
	if view.Error != "" || view.Native != remote || !strings.Contains(last(items, "assistant").Text, `"behavior":"allow"`) {
		t.Fatalf("%+v %+v", view, items)
	}
	// Someone there may be faster.
	send(t, near, thread.ID, "ask")
	eventually(t, near, thread.ID, "a question", waiting)
	there, _ := eventually(t, far, remote, "the question there", waiting)
	if err := far.Answer(remote, Answer{RequestID: there.Requests[0].ID, Decision: Decline}); err != nil {
		t.Fatal(err)
	}
	if view, _ = eventually(t, near, thread.ID, "the third turn", turns(3)); view.Error != "" {
		t.Fatalf("%+v", view)
	}

	// A stream that breaks is taken up again.
	send(t, near, thread.ID, "write")
	eventually(t, near, thread.ID, "an approval", waiting)
	far.EndSubscriptions()
	there, _ = eventually(t, far, remote, "the approval there", waiting)
	if err := far.Answer(remote, Answer{RequestID: there.Requests[0].ID, Decision: Accept}); err != nil {
		t.Fatal(err)
	}
	if view, _ = eventually(t, near, thread.ID, "the fourth turn", turns(4)); view.Error != "" {
		t.Fatalf("%+v", view)
	}

	send(t, near, thread.ID, "wait")
	eventually(t, near, thread.ID, "the wait", func(_ Thread, items []Item) bool { return last(items, "assistant").Text == "waiting" })
	if err := near.Interrupt(thread.ID); err != nil {
		t.Fatal(err)
	}
	_, items = eventually(t, near, thread.ID, "the stop", turns(5))
	if last(items, "notice").Text != stoppedNotice {
		t.Fatalf("stopped: %+v", items)
	}
	eventually(t, far, remote, "the stop there", turns(5))

	// The conversation goes on in a new session, until it is gone there.
	if err := near.Stop(thread.ID); err != nil {
		t.Fatal(err)
	}
	send(t, near, thread.ID, "still there?")
	if view, _ = eventually(t, near, thread.ID, "the resumed turn", turns(6)); view.Native != remote || view.Error != "" {
		t.Fatalf("resumed: %+v", view)
	}
	if err := far.DeleteThread(remote, true); err != nil {
		t.Fatal(err)
	}
	if err := near.Stop(thread.ID); err != nil {
		t.Fatal(err)
	}
	send(t, near, thread.ID, "and now?")
	if view, _ = eventually(t, near, thread.ID, "the refusal", turns(7)); view.Error == "" || !view.Handoff {
		t.Fatalf("a lost conversation: %+v", view)
	}
	send(t, near, thread.ID, "again")
	view, items = eventually(t, near, thread.ID, "the new conversation", turns(8))
	if view.Error != "" || view.Native == remote || !strings.Contains(last(items, "assistant").Text, "still there?") {
		t.Fatalf("handed over: %+v %+v", view, last(items, "assistant"))
	}
}

// Another agent asks in words, ends its stream until it is answered, and
// sends parts that are not text.
func TestA2AHarnessWithAnotherAgent(t *testing.T) {
	var answers []a2a.Message
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()
	mux.HandleFunc("/card", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(a2a.AgentCard{Capabilities: a2a.AgentCapabilities{Streaming: true}, SupportedInterfaces: []a2a.AgentInterface{
			{URL: server.URL + "/rpc", ProtocolBinding: a2a.BindingJSONRPC, ProtocolVersion: a2a.Version},
		}})
	})
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string
			Params a2a.SendMessageRequest
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.Method != "SendStreamingMessage" || r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		answers = append(answers, request.Params.Message)
		w.Header().Set("Content-Type", "text/event-stream")
		if request.Params.Message.TaskID == "" {
			streamed(w, `{"task":{"id":"T","contextId":"C","status":{"state":"TASK_STATE_SUBMITTED"}}}`)
			streamed(w, `{"statusUpdate":{"taskId":"T","contextId":"C","status":{"state":"TASK_STATE_WORKING","message":{"messageId":"1","role":"ROLE_AGENT","parts":[{"text":"Looking"}]}}}}`)
			streamed(w, `{"statusUpdate":{"taskId":"T","contextId":"C","status":{"state":"TASK_STATE_INPUT_REQUIRED","message":{"messageId":"2","role":"ROLE_AGENT","parts":[{"text":"Which city?"}]}}}}`)
			return
		}
		streamed(w, `{"artifactUpdate":{"taskId":"T","contextId":"C","artifact":{"artifactId":"a","parts":[{"text":"Sun"}]}}}`)
		streamed(w, `{"artifactUpdate":{"taskId":"T","contextId":"C","append":true,"artifact":{"artifactId":"a","parts":[{"text":"ny"}]}}}`)
		streamed(w, `{"artifactUpdate":{"taskId":"T","contextId":"C","artifact":{"artifactId":"b","parts":[{"data":{"high":21}},{"url":"http://x.test/map","filename":"map.png"}]}}}`)
		streamed(w, `{"statusUpdate":{"taskId":"T","contextId":"C","status":{"state":"TASK_STATE_COMPLETED"}}}`)
	})
	m := a2aManager(t, Options{Remotes: []A2AAgent{{ID: "weather", Card: server.URL + "/card", Token: "secret"}}})
	thread := newThread(t, m, t.TempDir(), Settings{Harness: "weather", Permission: Supervised})
	send(t, m, thread.ID, "Weather?")
	view, items := eventually(t, m, thread.ID, "the question", waiting)
	if view.Requests[0].Kind != "question" || view.Requests[0].Questions[0].Text != "Which city?" || last(items, "reasoning").Text != "Looking" {
		t.Fatalf("asked %+v after %+v", view.Requests, items)
	}
	if err := m.Answer(thread.ID, Answer{RequestID: view.Requests[0].ID, Decision: Accept, Answers: map[string][]string{"answer": {"Berlin"}}}); err != nil {
		t.Fatal(err)
	}
	view, items = eventually(t, m, thread.ID, "the turn", turns(1))
	said := []string{}
	for _, item := range items {
		if item.Kind == "assistant" {
			said = append(said, item.Text)
		}
	}
	if view.Error != "" || view.Native != "C" || len(said) != 2 || said[0] != "Sunny" || !strings.Contains(said[1], `"high": 21`) || !strings.Contains(said[1], "[file: map.png]") {
		t.Fatalf("%+v said %q", view, said)
	}
	if len(answers) != 2 || answers[1].TaskID != "T" || answers[1].ContextID != "C" || *answers[1].Parts[0].Text != "Berlin" {
		t.Fatalf("the agent got %+v", answers)
	}
}

func streamed(w http.ResponseWriter, result string) {
	_, _ = w.Write([]byte(`data: {"jsonrpc":"2.0","id":1,"result":` + result + "}\n\n"))
}
