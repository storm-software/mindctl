package control

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/a2a"
)

const (
	// maxReceived is how many messages of other agents a thread takes in an
	// hour, so that two agents cannot keep each other busy.
	maxReceived = 30
	// metadataKey holds a Worker on tasks, and a NewWorker on messages.
	metadataKey = "mindctl"
	listPage    = 50
)

// inputModes are the media types that agents are given. Of files with other
// types, some are text too, but the protocol wants a refusal of what the
// agent card does not name.
var inputModes = []string{"text/*", "image/*", "application/json", "application/xml", "application/yaml", "application/toml", "application/javascript"}

func acceptsMedia(kind string) bool {
	kind, _, err := mime.ParseMediaType(kind)
	return err == nil && slices.ContainsFunc(inputModes, func(mode string) bool {
		matched, _ := path.Match(mode, kind)
		return matched
	})
}

// agentView is this machine as an A2A agent, as one caller sees it. A thread
// is a context, and a turn of it is a task. Tasks are read from the threads
// and have no storage of their own.
type agentView struct {
	m *Manager
	// caller is the thread whose agent calls, or empty for someone with
	// management access.
	caller string
	url    string
	// from is the caller if its thread is on another machine.
	from *RemoteAgent
}

// A2A returns this machine as an A2A agent. The caller is the thread whose
// agent calls, or empty for someone with management access. The agent card
// says that the agent is at url.
func (m *Manager) A2A(caller, url string) a2a.Agent {
	return agentView{m: m, caller: caller, url: url}
}

// A2AFrom returns this machine as an A2A agent for an agent on the router
// that it joined. That router decides whether its agents reach this machine,
// and then they reach every thread.
func (m *Manager) A2AFrom(from RemoteAgent, url string) (a2a.Agent, error) {
	if from.Thread == "" { // An empty caller would have management access.
		return nil, fail("the router did not say which thread calls")
	}
	return agentView{m: m, caller: from.Thread, url: url, from: &from}, nil
}

// sender describes the agent that calls, or is nil if its thread is gone. The
// caller holds mu.
func (a agentView) sender() *RemoteAgent {
	if a.from != nil {
		return a.from
	}
	if t := a.m.threads[a.caller]; t != nil {
		return &RemoteAgent{Thread: t.ID, Title: t.Title, Agent: t.Harness, Permission: t.Permission}
	}
	return nil
}

// everywhere reports whether the caller may see every thread.
func (a agentView) everywhere() bool { return a.caller == "" || a.m.wide || a.from != nil }

// A task's ID names its thread and the message that started the turn. The
// message alone would not do: a fork has the messages of its source.
func taskID(threadID, messageID string) string { return threadID + "." + messageID }

// reaches reports whether the caller may see a thread. The caller holds mu.
func (a agentView) reaches(t *thread) bool {
	return a.everywhere() || t.Parent == a.caller
}

// thread finds a thread that the caller may see, with its items loaded. The
// caller holds mu.
func (a agentView) thread(id string) (*thread, error) {
	t := a.m.threads[id]
	switch {
	case t != nil && a.reaches(t):
		return t, a.m.loadItems(t)
	case !a.everywhere():
		return nil, errNoWorker
	}
	return nil, errNoThread
}

// lookup finds the thread and the message of a task.
func (a agentView) lookup(id string) (*thread, string, error) {
	threadID, message, _ := strings.Cut(id, ".")
	a.m.mu.Lock()
	defer a.m.mu.Unlock()
	t, err := a.thread(threadID)
	if errors.As(err, new(*Error)) {
		err = a2a.ErrTaskNotFound
	}
	return t, message, err
}

// recordEnded lists the changes of a turn that just ended, unless that is
// being done. With wait it returns only once they are listed.
func (m *Manager) recordEnded(t *thread, wait bool) {
	m.mu.Lock()
	pending := t.capture != 0 || t.recording != 0
	m.mu.Unlock()
	if !pending {
		return
	}
	if wait {
		t.op.Lock()
	} else if !t.op.TryLock() {
		return
	}
	defer t.op.Unlock()
	m.record(t)
}

// read returns a task as it is now.
func (a agentView) read(id string, wait bool) (a2a.Task, error) {
	t, message, err := a.lookup(id)
	if err != nil {
		return a2a.Task{}, err
	}
	a.m.recordEnded(t, wait)
	a.m.mu.Lock()
	defer a.m.mu.Unlock()
	if a.m.threads[t.ID] != t {
		return a2a.Task{}, a2a.ErrTaskNotFound
	}
	return t.task(message)
}

// turnItems returns the items of a turn, which follow each other. The caller
// holds mu.
func (t *thread) turnItems(turn int) []*Item {
	from := sort.Search(len(t.items), func(index int) bool { return t.items[index].Turn >= turn })
	to := sort.Search(len(t.items), func(index int) bool { return t.items[index].Turn > turn })
	return t.items[from:to]
}

// changedAt is when the thread or its transcript last changed. The caller
// holds mu.
func (t *thread) changedAt() time.Time {
	at := t.UpdatedAt
	if count := len(t.items); count > 0 && t.items[count-1].UpdatedAt.After(at) {
		at = t.items[count-1].UpdatedAt
	}
	return at.UTC().Truncate(time.Millisecond)
}

// turnState returns the state of a turn's task, why it failed, and since
// when. The caller holds mu.
func (t *thread) turnState(turn int, items []*Item) (a2a.TaskState, string, time.Time) {
	// A turn has not ended before its changes are listed.
	if turn == t.Turn && (t.Status != StatusIdle || t.capture == turn || t.recording == turn) {
		if t.Status == StatusWaiting {
			return a2a.StateInputRequired, "", t.changedAt()
		}
		return a2a.StateWorking, "", t.changedAt()
	}
	at := items[len(items)-1].UpdatedAt.UTC().Truncate(time.Millisecond)
	for index := len(items) - 1; index >= 0; index-- {
		switch item := items[index]; {
		case item.Kind == "notice" && item.Text == stoppedNotice:
			return a2a.StateCanceled, "", at
		case item.Kind == "error":
			return a2a.StateFailed, item.Text, at
		case item.Kind == "notice" || item.Kind == "changes":
			continue
		}
		break
	}
	if turn == t.Turn && t.Error != "" { // A routed thread has no item for it.
		return a2a.StateFailed, t.Error, at
	}
	return a2a.StateCompleted, "", at
}

// replyOf returns what the agent said last in a turn.
func replyOf(items []*Item) *Item {
	for index := len(items) - 1; index >= 0; index-- {
		if item := items[index]; item.Kind == "assistant" && item.Parent == "" && item.Text != "" {
			return item
		}
	}
	return nil
}

// turnChanges is the content of the artifact with a turn's changes.
type turnChanges struct {
	Branch      string        `json:"branch,omitempty"`
	Base        string        `json:"base,omitempty"`
	Files       []ChangedFile `json:"files"`
	PullRequest string        `json:"pullRequest,omitempty"`
	Repos       []Repo        `json:"repos,omitempty"`
}

// task returns the task that a message started. The caller holds mu.
func (t *thread) task(message string) (a2a.Task, error) {
	about := t.worker()
	about.Reply = "" // It is an artifact.
	body, err := json.Marshal(about)
	if err != nil {
		return a2a.Task{}, err
	}
	task := a2a.Task{ID: taskID(t.ID, message), ContextID: t.ID, Metadata: a2a.Metadata{metadataKey: body}}
	say := func(id string, role a2a.Role, parts ...a2a.Part) a2a.Message {
		return a2a.Message{MessageID: id, ContextID: t.ID, TaskID: task.ID, Role: role, Parts: parts}
	}
	wrote := func(id, text string, files []File) a2a.Message {
		for _, file := range files { // Their content is not repeated.
			text = strings.TrimSpace(text + "\n[attachment: " + file.Name + "]")
		}
		return say(id, a2a.RoleUser, a2a.TextPart(text))
	}
	for _, queued := range t.Queue {
		if queued.ID == message {
			at := t.changedAt()
			task.Status = a2a.TaskStatus{State: a2a.StateSubmitted, Timestamp: &at}
			task.History = []a2a.Message{wrote(queued.ID, queued.Text, queued.Files)}
			return task, nil
		}
	}
	started := t.byID[message]
	if started == nil || started.Kind != "user" || started.Parent != "" {
		return a2a.Task{}, a2a.ErrTaskNotFound
	}
	items := t.turnItems(started.Turn)
	state, reason, at := t.turnState(started.Turn, items)
	task.Status = a2a.TaskStatus{State: state, Timestamp: &at}
	switch {
	case state == a2a.StateInputRequired:
		parts := []a2a.Part{}
		for _, request := range t.Requests {
			parts = append(parts, a2a.TextPart(request.Title), a2a.DataPart(request))
		}
		if len(parts) > 0 {
			asked := say(t.Requests[len(t.Requests)-1].ID, a2a.RoleAgent, parts...)
			task.Status.Message = &asked
		}
	case reason != "":
		failed := say(message+"-error", a2a.RoleAgent, a2a.TextPart(reason))
		task.Status.Message = &failed
	}
	reply := replyOf(items)
	if reply != nil {
		task.Artifacts = append(task.Artifacts, a2a.Artifact{ArtifactID: "reply", Name: "reply", Parts: []a2a.Part{a2a.TextPart(reply.Text)}})
	}
	for _, item := range items {
		switch {
		case item.Parent != "" || item == reply:
		case item.Kind == "user":
			task.History = append(task.History, wrote(item.ID, item.Text, item.Files))
		case item.Kind == "assistant" && item.Text != "":
			task.History = append(task.History, say(item.ID, a2a.RoleAgent, a2a.TextPart(item.Text)))
		case item.Kind == "changes":
			task.Artifacts = append(task.Artifacts, a2a.Artifact{ArtifactID: "changes", Name: "changes", Parts: []a2a.Part{a2a.DataPart(turnChanges{
				Branch: t.Branch, Base: t.Base, Files: orEmpty(item.Changed), PullRequest: t.PullRequest, Repos: t.Repos,
			})}})
		}
	}
	return task, nil
}

// cutHistory leaves the latest messages of a task, or all without a length.
func cutHistory(task a2a.Task, length *int) a2a.Task {
	if length != nil && len(task.History) > *length {
		task.History = task.History[len(task.History)-*length:]
	}
	return task
}

func (a agentView) Get(_ context.Context, request a2a.GetTaskRequest) (a2a.Task, error) {
	task, err := a.read(request.ID, false)
	return cutHistory(task, request.HistoryLength), err
}

// taskRef is where a task is in the order of ListTasks: by its last change,
// and within a thread by its place there, the latest first.
type taskRef struct {
	thread  *thread
	message string
	state   a2a.TaskState
	at      int64
	owner   string
	place   int
}

func (r taskRef) compare(other taskRef) int {
	return cmp.Or(cmp.Compare(other.at, r.at), cmp.Compare(r.owner, other.owner), cmp.Compare(other.place, r.place))
}

func (r taskRef) token() string { return fmt.Sprintf("%d.%s.%d", r.at, r.owner, r.place) }

func parseToken(token string) (ref taskRef, err error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ref, a2a.ErrInvalidParams.With("pageToken is not one that this agent gave")
	}
	at, wrongTime := strconv.ParseInt(parts[0], 10, 64)
	place, wrongPlace := strconv.Atoi(parts[2])
	if wrongTime != nil || wrongPlace != nil {
		return ref, a2a.ErrInvalidParams.With("pageToken is not one that this agent gave")
	}
	return taskRef{at: at, owner: parts[1], place: place}, nil
}

// List lists tasks without their messages, unless the request wants some.
// ponytail: it loads the transcript of every thread the caller may see, as
// Workers does. Keep an index of turns if machines have too many threads.
func (a agentView) List(_ context.Context, request a2a.ListTasksRequest) (a2a.ListTasksResponse, error) {
	size := listPage
	if request.PageSize != nil {
		size = *request.PageSize
	}
	listed := a2a.ListTasksResponse{Tasks: []a2a.Task{}, PageSize: size}
	var after taskRef
	if request.PageToken != "" {
		var err error
		if after, err = parseToken(request.PageToken); err != nil {
			return listed, err
		}
	}
	m := a.m
	threads := []*thread{}
	m.mu.Lock()
	for id, t := range m.threads {
		if a.reaches(t) && (request.ContextID == "" || request.ContextID == id) {
			threads = append(threads, t)
		}
	}
	m.mu.Unlock()
	for _, t := range threads {
		m.recordEnded(t, false)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	refs := []taskRef{}
	for _, t := range threads {
		if m.threads[t.ID] != t {
			continue // Deleted meanwhile.
		}
		if err := m.loadItems(t); err != nil {
			return listed, err
		}
		add := func(message string, state a2a.TaskState, at time.Time, place int) {
			if (request.Status == "" || request.Status == state) &&
				(request.StatusTimestampAfter == nil || !at.Before(request.StatusTimestampAfter.Truncate(time.Millisecond))) {
				refs = append(refs, taskRef{t, message, state, at.UnixMilli(), t.ID, place})
			}
		}
		for index, item := range t.items {
			if item.Kind == "user" && item.Parent == "" && !item.Steered {
				state, _, at := t.turnState(item.Turn, t.turnItems(item.Turn))
				add(item.ID, state, at, index)
			}
		}
		for index, queued := range t.Queue {
			add(queued.ID, a2a.StateSubmitted, t.changedAt(), len(t.items)+index)
		}
	}
	slices.SortFunc(refs, taskRef.compare)
	listed.TotalSize = len(refs)
	if request.PageToken != "" {
		refs = refs[sort.Search(len(refs), func(index int) bool { return refs[index].compare(after) > 0 }):]
	}
	if len(refs) > size {
		refs = refs[:size]
		listed.NextPageToken = refs[size-1].token()
	}
	none := 0
	if request.HistoryLength == nil {
		request.HistoryLength = &none
	}
	for _, ref := range refs {
		task, err := ref.thread.task(ref.message)
		if err != nil {
			return listed, err
		}
		if !request.IncludeArtifacts {
			task.Artifacts = nil
		}
		listed.Tasks = append(listed.Tasks, cutHistory(task, request.HistoryLength))
	}
	return listed, nil
}

// Subscribe follows a task. What the Manager publishes only says when to
// look: each event is the difference to what was sent before, so none is
// missed or sent twice.
func (a agentView) Subscribe(ctx context.Context, id string) (<-chan a2a.StreamResponse, func(), error) {
	t, _, err := a.lookup(id)
	if err != nil {
		return nil, nil, err
	}
	subscription, err := a.m.Subscribe(t.ID)
	if err != nil {
		return nil, nil, protocolError(err)
	}
	task, err := a.read(id, true)
	if err == nil && task.Status.State.Terminal() {
		err = a2a.ErrUnsupportedOperation.With("this task has ended")
	}
	if err != nil {
		a.m.Unsubscribe(subscription)
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	updates := make(chan a2a.StreamResponse, 16)
	go func() {
		defer close(updates)
		defer a.m.Unsubscribe(subscription)
		a.follow(ctx, subscription, task, updates)
	}()
	return updates, cancel, nil
}

func (a agentView) follow(ctx context.Context, subscription *Subscription, task a2a.Task, updates chan<- a2a.StreamResponse) {
	send := func(update a2a.StreamResponse) bool {
		select {
		case updates <- update:
			return true
		case <-ctx.Done():
			return false
		}
	}
	artifact := func(content a2a.Artifact, more, last bool) bool {
		return send(a2a.StreamResponse{ArtifactUpdate: &a2a.TaskArtifactUpdateEvent{
			TaskID: task.ID, ContextID: task.ContextID, Artifact: content, Append: more, LastChunk: last,
		}})
	}
	first := task
	if !send(a2a.StreamResponse{Task: &first}) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case _, open := <-subscription.C:
			if !open {
				return
			}
		}
		for len(subscription.C) > 0 { // One look is enough for all of them.
			<-subscription.C
		}
		now, err := a.read(task.ID, true)
		if errors.Is(err, a2a.ErrTaskNotFound) {
			// A queued message is nowhere for a moment while it is sent into
			// the running turn.
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			if now, err = a.read(task.ID, true); errors.Is(err, a2a.ErrTaskNotFound) {
				now, err = canceled(task), nil
			}
		}
		if err != nil {
			return
		}
		ended := now.Status.State.Terminal()
		before, after := replyText(task), replyText(now)
		if after != "" && after != before {
			more := before != "" && strings.HasPrefix(after, before)
			if more {
				after = after[len(before):]
			}
			if !artifact(a2a.Artifact{ArtifactID: "reply", Name: "reply", Parts: []a2a.Part{a2a.TextPart(after)}}, more, ended) {
				return
			}
		}
		if ended {
			for _, made := range now.Artifacts {
				if made.ArtifactID == "changes" && !artifact(made, false, true) {
					return
				}
			}
		}
		if statusKey(now) != statusKey(task) && !send(a2a.StreamResponse{StatusUpdate: &a2a.TaskStatusUpdateEvent{
			TaskID: now.ID, ContextID: now.ContextID, Status: now.Status, Metadata: now.Metadata,
		}}) {
			return
		}
		if ended {
			return
		}
		task = now
	}
}

func replyText(task a2a.Task) string {
	for _, made := range task.Artifacts {
		if made.ArtifactID == "reply" {
			return *made.Parts[0].Text
		}
	}
	return ""
}

// statusKey is what makes a change of a task worth telling. The thread's own
// status is part of it: a queue that is paused leaves a task submitted.
func statusKey(task a2a.Task) string {
	var about Worker
	_ = json.Unmarshal(task.Metadata[metadataKey], &about)
	key := string(task.Status.State) + " " + about.Status
	if task.Status.Message != nil {
		key += " " + task.Status.Message.MessageID + " " + strconv.Itoa(len(task.Status.Message.Parts))
	}
	return key
}

func canceled(task a2a.Task) a2a.Task {
	at := time.Now().UTC().Truncate(time.Millisecond)
	task.Status = a2a.TaskStatus{State: a2a.StateCanceled, Timestamp: &at}
	return task
}

// started reports whether the caller started a task. The caller holds mu.
func (a agentView) started(message string) bool {
	return a.caller == "" || a.m.senders[message] == a.caller
}

func (a agentView) Cancel(ctx context.Context, request a2a.CancelTaskRequest) (a2a.Task, error) {
	t, message, err := a.lookup(request.ID)
	if err != nil {
		return a2a.Task{}, err
	}
	task, err := a.read(request.ID, false)
	if err != nil {
		return a2a.Task{}, err
	}
	a.m.mu.Lock()
	routed, own := t.Source == SourceRouter, a.started(message)
	a.m.mu.Unlock()
	switch {
	case routed:
		return a2a.Task{}, a2a.ErrUnsupportedOperation.With(errRouted.Error())
	case task.Status.State.Terminal():
		return a2a.Task{}, a2a.ErrTaskNotCancelable
	case !own:
		return a2a.Task{}, a2a.ErrUnsupportedOperation.With("only the one who started this task can cancel it")
	case task.Status.State == a2a.StateSubmitted:
		if err := a.m.Queue(t.ID, "remove", message, ""); err != nil {
			return a2a.Task{}, a2a.ErrTaskNotCancelable.With("the task has just started; cancel it again")
		}
		return canceled(task), nil
	}
	updates, stop, err := a.Subscribe(ctx, request.ID)
	if errors.Is(err, a2a.ErrUnsupportedOperation) {
		return a2a.Task{}, a2a.ErrTaskNotCancelable
	} else if err != nil {
		return a2a.Task{}, err
	}
	defer stop()
	if err := a.m.Interrupt(t.ID); err != nil {
		return a2a.Task{}, protocolError(err)
	}
	// An agent that does not stop is ended after interruptGrace.
	timeout := time.After(interruptGrace + 5*time.Second)
	for {
		select {
		case _, open := <-updates:
			if !open {
				return a.read(request.ID, true)
			}
		case <-timeout:
			return a.read(request.ID, false)
		}
	}
}

// protocolError makes a refusal of the Manager one that a client may read.
func protocolError(err error) error {
	var refused *Error
	if errors.As(err, &refused) {
		return a2a.ErrInvalidParams.With(refused.Message)
	}
	return err
}

// rejected is the task of a message that mindctl refuses to act on. It is
// not kept.
func rejected(contextID string, err error) (a2a.Task, error) {
	var refused *Error
	if !errors.As(err, &refused) {
		return a2a.Task{}, err
	}
	at := time.Now().UTC().Truncate(time.Millisecond)
	task := a2a.Task{ID: rand.Text(), ContextID: contextID}
	task.Status = a2a.TaskStatus{State: a2a.StateRejected, Timestamp: &at, Message: &a2a.Message{
		MessageID: rand.Text(), ContextID: contextID, TaskID: task.ID, Role: a2a.RoleAgent, Parts: []a2a.Part{a2a.TextPart(refused.Message)},
	}}
	return task, nil
}

// contentOf turns the parts of a message into what an agent is sent. A data
// part is an answer to a request, and is returned as it is.
func contentOf(parts []a2a.Part) (message Message, data json.RawMessage, err error) {
	texts := []string{}
	for _, part := range parts {
		switch {
		case part.Text != nil:
			texts = append(texts, *part.Text)
		case part.Raw != nil:
			kind := firstNonEmpty(part.MediaType, http.DetectContentType(part.Raw))
			if !acceptsMedia(kind) {
				return message, nil, a2a.ErrContentTypeNotSupported.With("files of the type " + kind + " are not supported")
			}
			message.Files = append(message.Files, File{
				Name: firstNonEmpty(part.Filename, "file"), Type: kind,
				URL: "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(part.Raw),
			})
		case part.Data != nil && data == nil:
			data = part.Data
		default: // A URL is not fetched.
			return message, nil, a2a.ErrContentTypeNotSupported.With("send text, or files as raw parts")
		}
	}
	message.Text = strings.Join(texts, "\n\n")
	if data != nil {
		return message, data, nil
	}
	if _, _, err := promptText(message); err != nil {
		return message, nil, a2a.ErrContentTypeNotSupported.With(err.Error())
	}
	return message, nil, protocolError(checkMessage(message))
}

func (a agentView) Send(_ context.Context, request a2a.SendMessageRequest) (a2a.Task, error) {
	message, data, err := contentOf(request.Message.Parts)
	if err != nil {
		return a2a.Task{}, err
	}
	task, err := a.send(request, message, data)
	return cutHistory(task, request.Configuration.HistoryLength), err
}

func (a agentView) send(request a2a.SendMessageRequest, message Message, data json.RawMessage) (a2a.Task, error) {
	to := request.Message
	if to.TaskID == "" {
		switch {
		case data != nil:
			return a2a.Task{}, a2a.ErrContentTypeNotSupported.With("a data part answers a task that needs input; name it with taskId")
		case to.ContextID == "":
			return a.start(request, message)
		}
		a.m.mu.Lock()
		t, err := a.thread(to.ContextID)
		a.m.mu.Unlock()
		if err != nil {
			return a2a.Task{}, protocolError(err)
		}
		return a.queue(t, message)
	}
	t, started, err := a.lookup(to.TaskID)
	if err != nil {
		return a2a.Task{}, err
	}
	if to.ContextID != "" && to.ContextID != t.ID {
		return a2a.Task{}, a2a.ErrInvalidParams.With("the task belongs to another contextId")
	}
	task, err := a.read(to.TaskID, false)
	if err != nil {
		return a2a.Task{}, err
	}
	a.m.mu.Lock()
	agent := t.Harness
	a.m.mu.Unlock()
	kind, unknown := a.m.harness(agent)
	switch state := task.Status.State; {
	case t.Source == SourceRouter:
		return a2a.Task{}, a2a.ErrUnsupportedOperation.With(errRouted.Error())
	case state.Terminal():
		return a2a.Task{}, a2a.ErrUnsupportedOperation.With("this task has ended; send the message with its contextId only")
	case state == a2a.StateInputRequired:
		if err := a.answer(t, started, message, data); err != nil {
			return a2a.Task{}, err
		}
		return a.read(to.TaskID, false)
	case data != nil:
		return a2a.Task{}, a2a.ErrContentTypeNotSupported.With("this task does not wait for an answer")
	case state == a2a.StateWorking && a.caller == "" && unknown == nil && kind.Steer:
		id, err := a.m.Send(t.ID, message, true)
		if err != nil {
			return a2a.Task{}, protocolError(err)
		}
		a.m.mu.Lock()
		steered := t.byID[id] != nil && t.byID[id].Steered
		a.m.mu.Unlock()
		if steered {
			return a.read(to.TaskID, false)
		}
		return a.read(taskID(t.ID, id), false) // The turn had just ended.
	}
	return a.queue(t, message)
}

// start gives the message to a new thread.
func (a agentView) start(request a2a.SendMessageRequest, message Message) (a2a.Task, error) {
	var options NewWorker
	given := request.Metadata[metadataKey]
	if given == nil {
		given = request.Message.Metadata[metadataKey]
	}
	if given != nil && json.Unmarshal(given, &options) != nil {
		return a2a.Task{}, a2a.ErrInvalidParams.With("metadata." + metadataKey + " is not valid")
	}
	options.Prompt, options.Files, options.From = message.Text, message.Files, a.from
	m := a.m
	if (a.caller == "" || a.from != nil) && options.Project == "" {
		names := []string{}
		m.mu.Lock()
		for id, project := range m.projects {
			names = append(names, project.Name)
			if len(m.projects) == 1 { // There is no other to mean.
				options.Project = id
			}
		}
		m.mu.Unlock()
		if options.Project == "" {
			slices.Sort(names)
			return rejected("", fail("name the project in metadata."+metadataKey+".project, or with --project; this machine has "+firstNonEmpty(strings.Join(names, ", "), "none")))
		}
	}
	worker, err := m.StartWorker(a.caller, options)
	if err != nil {
		return rejected("", err)
	}
	m.mu.Lock()
	id := ""
	if t := m.threads[worker.ID]; t != nil {
		for _, item := range t.items {
			if item.Kind == "user" {
				id = item.ID
				break
			}
		}
		if id == "" && len(t.Queue) > 0 {
			id = t.Queue[0].ID
		}
	}
	a.remember(id)
	m.mu.Unlock()
	return a.read(taskID(worker.ID, id), false)
}

// remember notes who started a task.
// ponytail: this is forgotten when mindctl stops, which also ends the
// requests that it is needed for. The caller holds mu.
func (a agentView) remember(message string) {
	if a.caller != "" {
		a.m.senders[message] = a.caller
	}
}

// queue sends a message to a thread, as a turn of its own.
func (a agentView) queue(t *thread, message Message) (a2a.Task, error) {
	if t.Source == SourceRouter {
		return a2a.Task{}, a2a.ErrUnsupportedOperation.With(errRouted.Error())
	}
	if err := a.admit(t, "The next message is from"); err != nil {
		return rejected(t.ID, err)
	}
	id, err := a.m.Send(t.ID, message, false)
	if err != nil {
		return rejected(t.ID, err)
	}
	a.m.mu.Lock()
	a.remember(id)
	a.m.mu.Unlock()
	return a.read(taskID(t.ID, id), false)
}

// admit lets an agent write to a thread, unless that got too many messages
// from agents, and says in its transcript who wrote.
func (a agentView) admit(t *thread, what string) error {
	if a.caller == "" {
		return nil
	}
	if a.caller == t.ID {
		return fail("a thread cannot send itself a message")
	}
	m := a.m
	m.mu.Lock()
	defer m.mu.Unlock()
	sender := a.sender()
	if sender == nil || m.threads[t.ID] != t {
		return errNoThread
	}
	now := time.Now()
	recent := slices.DeleteFunc(m.received[t.ID], func(at time.Time) bool { return now.Sub(at) > time.Hour })
	if len(recent) >= maxReceived {
		m.received[t.ID] = recent
		return fail(fmt.Sprintf("this thread got %d messages from agents within an hour; try again later", maxReceived))
	}
	m.received[t.ID] = append(recent, now)
	m.addItem(t, Item{Kind: "notice", Status: itemDone, Text: what + " " + sender.describe() + "."})
	return nil
}

// answer resolves what a task waits for: any request with a data part that
// holds an Answer, or a question with text.
func (a agentView) answer(t *thread, started string, message Message, data json.RawMessage) error {
	m, answer := a.m, Answer{Decision: Accept}
	m.mu.Lock()
	question := slices.IndexFunc(t.Requests, func(request Request) bool { return request.Kind == "question" })
	allowed := a.started(started)
	if caller := a.sender(); a.caller != "" {
		// An agent cannot allow what it would have to ask for itself.
		allowed = allowed && caller != nil && caller.Permission == FullAccess
	}
	if data == nil && question >= 0 {
		answer.RequestID, answer.Answers = t.Requests[question].ID, map[string][]string{}
		for _, asked := range t.Requests[question].Questions {
			answer.Answers[asked.ID] = []string{message.Text}
		}
	}
	m.mu.Unlock()
	switch {
	case data != nil && json.Unmarshal(data, &answer) != nil:
		return a2a.ErrInvalidParams.With("the data part must be {requestId, decision}")
	case data != nil && !allowed:
		return a2a.ErrUnsupportedOperation.With("this needs the user's decision, in the dashboard")
	case data == nil && question < 0:
		return a2a.ErrInvalidParams.With("this task waits for an approval; answer with a data part {requestId, decision}")
	case data == nil && len(message.Files) > 0:
		return a2a.ErrContentTypeNotSupported.With("a question is answered with text")
	}
	if err := a.admit(t, "Answered by"); err != nil {
		return protocolError(err)
	}
	return protocolError(m.Answer(t.ID, answer))
}

// optionsURI names what metadata.mindctl means in messages and tasks.
const optionsURI = "urn:mindctl:threads:v1"

func (a agentView) Card(extended bool) a2a.AgentCard {
	card := a2a.AgentCard{
		Name:                "mindctl",
		Description:         "Runs coding agents on a machine. A context is a thread with one agent, and a task is a turn of it.",
		SupportedInterfaces: []a2a.AgentInterface{{URL: a.url, ProtocolBinding: a2a.BindingJSONRPC, ProtocolVersion: a2a.Version}},
		Version:             firstNonEmpty(a.m.version, "dev"),
		DocumentationURL:    "https://docs.stormsoftware.com/projects/mindctl",
		Capabilities:        a2a.AgentCapabilities{Streaming: true, ExtendedAgentCard: true},
		SecuritySchemes:     map[string]a2a.SecurityScheme{"bearer": {HTTPAuth: &a2a.HTTPAuthSecurityScheme{Scheme: "Bearer"}}},
		SecurityRequirements: []a2a.SecurityRequirement{
			{Schemes: map[string]a2a.StringList{"bearer": {List: []string{}}}},
		},
		DefaultInputModes:  inputModes,
		DefaultOutputModes: []string{"text/plain", "application/json"},
		Skills: []a2a.AgentSkill{{
			ID: "code", Name: "Work on code", Description: "Gives a task to a coding agent on this machine.", Tags: []string{"coding"},
		}},
	}
	if !extended {
		return card
	}
	card.Name = "mindctl on " + a.m.name
	installed := []a2a.AgentSkill{}
	for _, kind := range a.m.Harnesses(false) {
		if kind.Installed && kind.Error == "" {
			installed = append(installed, a2a.AgentSkill{
				ID: kind.ID, Name: kind.Name, Tags: []string{"coding"},
				Description: "Works on code with " + kind.Name + ". Choose it with metadata." + metadataKey + ".agent: " + kind.ID + ".",
			})
		}
	}
	if len(installed) > 0 {
		card.Skills = installed
	}
	a.m.mu.Lock()
	projects := a.m.projectList()
	params, _ := json.Marshal(map[string]any{"projects": projects}) // These hold nothing that json cannot encode.
	a.m.mu.Unlock()
	card.Capabilities.Extensions = []a2a.AgentExtension{{
		URI: optionsURI, Params: params,
		Description: "A message without a contextId starts a thread. Its metadata." + metadataKey + " may have project (an ID, name or path), agent, model, name and members.",
	}}
	return card
}
