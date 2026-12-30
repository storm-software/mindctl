package control

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/storm-software/mindctl/internal/a2a"
)

// A2AAgent is an agent outside this machine that speaks A2A.
type A2AAgent struct {
	ID, Name string
	// Card is the address of its agent card. Token authenticates mindctl.
	Card, Token string
	// Project is where another mindctl works, if it has several.
	Project string
}

func (a A2AAgent) harness() harness {
	return harness{
		Harness: Harness{ID: a.ID, Name: firstNonEmpty(a.Name, a.ID), Permissions: []Permission{Supervised}},
		open:    openA2A(a),
		probe: func(string, []string) ([]Model, error) {
			_, err := fetchA2A(context.Background(), a.Card, a.Token)
			return []Model{}, err
		},
	}
}

func fetchA2A(ctx context.Context, card, token string) (*a2a.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	client, err := a2a.Fetch(ctx, card, token)
	if err == nil && !client.Card.Capabilities.Streaming {
		return nil, fail("this agent does not stream its answers, which mindctl needs")
	}
	return client, err
}

// Waits before a broken stream is taken up again. A stream that brings
// something starts over with the first.
var a2aRetries = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}

// a2aSession is a conversation with an outside agent. It works where that
// agent runs, and not in the thread's folder.
type a2aSession struct {
	client *a2a.Client
	about  a2a.Metadata // of each message
	emit   func(event)
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	context string // the remote conversation
	resumed bool   // from an earlier session, and not used in this one yet
	task    string // the running one
	stopped bool
	asked   *a2aAsked
	leave   context.CancelFunc // ends the stream that is followed
	left    chan struct{}      // closed once it ended

	// shown are the artifacts of this turn. It belongs to the goroutine that
	// follows the turn, of which there is one at a time.
	shown map[string]bool
}

// a2aAsked is a request that waits for the user.
type a2aAsked struct {
	id string // here
	// request is the remote's own ID of the request, if it is a mindctl.
	request string
}

func openA2A(agent A2AAgent) func(openOptions, func(event)) (session, error) {
	return func(options openOptions, emit func(event)) (session, error) {
		if options.Fork {
			return nil, errCannotResume
		}
		client, err := fetchA2A(options.Context, agent.Card, agent.Token)
		if err != nil {
			return nil, err
		}
		s := &a2aSession{client: client, emit: emit, context: options.Resume, resumed: options.Resume != ""}
		if agent.Project != "" {
			body, err := json.Marshal(NewWorker{Project: agent.Project})
			if err != nil {
				return nil, err
			}
			s.about = a2a.Metadata{metadataKey: body}
		}
		s.ctx, s.cancel = context.WithCancel(options.Context)
		return s, nil
	}
}

func (s *a2aSession) Start(message Message, _ Settings) error {
	text, images, err := promptText(message)
	if err != nil {
		return err
	}
	parts := []a2a.Part{}
	if text != "" {
		parts = append(parts, a2a.TextPart(text))
	}
	for _, image := range images {
		body, err := base64.StdEncoding.DecodeString(image.Data)
		if err != nil {
			return err
		}
		parts = append(parts, a2a.Part{Raw: body, MediaType: image.Type, Filename: "image"})
	}
	s.mu.Lock()
	s.task, s.stopped, s.asked = "", false, nil
	resumed := s.resumed
	s.mu.Unlock()
	s.shown = map[string]bool{}
	err = s.send(parts)
	if resumed && (errors.Is(err, a2a.ErrInvalidParams) || errors.Is(err, a2a.ErrTaskNotFound)) {
		// The agent no longer knows the conversation. Ending the session
		// makes the next one start with the transcript.
		s.emit(event{Exited: err})
	}
	return err
}

// send sends a message to the running task, or as a new one, and follows
// what comes of it. It returns once the agent has accepted the message.
func (s *a2aSession) send(parts []a2a.Part) error {
	s.mu.Lock()
	leave, left := s.leave, s.left
	s.mu.Unlock()
	if leave != nil { // A task that asked something may still be followed.
		leave()
		<-left
	}
	ctx, cancel := context.WithCancel(s.ctx)
	accepted, ended := make(chan error, 1), make(chan struct{})
	s.mu.Lock()
	s.leave, s.left = cancel, ended
	request := a2a.SendMessageRequest{Metadata: s.about, Message: a2a.Message{MessageID: rand.Text(), ContextID: s.context, TaskID: s.task, Role: a2a.RoleUser, Parts: parts}}
	s.mu.Unlock()
	go func() {
		defer close(ended)
		defer cancel()
		s.follow(ctx, request, accepted)
	}()
	return <-accepted
}

// errTurnEnded stops reading a stream.
var errTurnEnded = errors.New("the turn has ended")

func (s *a2aSession) follow(ctx context.Context, request a2a.SendMessageRequest, accepted chan<- error) {
	begun, failures := false, 0
	each := func(update a2a.StreamResponse) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		done := s.apply(update)
		if !begun {
			begun = true
			// Before what follows: an interrupt needs the task.
			accepted <- nil
		}
		failures = 0
		if done != nil {
			s.end(*done)
			return errTurnEnded
		}
		return nil
	}
	err := s.client.SendStreamingMessage(ctx, request, each)
	if !begun {
		if err == nil {
			err = fail("the agent did not answer")
		}
		accepted <- err
		return
	}
	for ; !errors.Is(err, errTurnEnded) && ctx.Err() == nil; failures++ {
		s.mu.Lock()
		task, waiting := s.task, s.asked != nil
		s.mu.Unlock()
		if failures >= len(a2aRetries) && !waiting {
			reason := "the connection to the agent was lost"
			if err != nil {
				reason += ": " + err.Error()
			}
			s.end(turnResult{Error: reason})
			return
		}
		// The user may take long to answer, and some agents end the stream
		// until then.
		select {
		case <-ctx.Done():
			return
		case <-time.After(a2aRetries[min(failures, len(a2aRetries)-1)]):
		}
		seen := failures
		err = s.client.SubscribeToTask(ctx, task, func(update a2a.StreamResponse) error {
			err := each(update)
			if waiting && err == nil {
				failures = seen // The same question again is no progress.
			}
			return err
		})
		if errors.Is(err, a2a.ErrUnsupportedOperation) { // It has ended.
			var last a2a.Task
			if last, err = s.client.GetTask(ctx, a2a.GetTaskRequest{ID: task}); err == nil {
				err = each(a2a.StreamResponse{Task: &last})
			}
		}
	}
}

// end reports the end of a turn.
func (s *a2aSession) end(result turnResult) {
	s.mu.Lock()
	s.task, s.asked = "", nil
	s.mu.Unlock()
	s.emit(event{Done: &result})
}

// apply shows an update, and returns the result of a turn that it ends.
func (s *a2aSession) apply(update a2a.StreamResponse) *turnResult {
	switch {
	case update.Message != nil: // An answer without a task.
		s.belongs(update.Message.ContextID, "")
		s.show("message", update.Message.Parts, false)
		return &turnResult{}
	case update.Task != nil:
		s.belongs(update.Task.ContextID, update.Task.ID)
		for _, made := range update.Task.Artifacts {
			s.show(update.Task.ID+"/"+made.ArtifactID, made.Parts, false)
		}
		return s.status(update.Task.Status)
	case update.ArtifactUpdate != nil:
		made := update.ArtifactUpdate
		s.show(made.TaskID+"/"+made.Artifact.ArtifactID, made.Artifact.Parts, made.Append)
	case update.StatusUpdate != nil:
		return s.status(update.StatusUpdate.Status)
	}
	return nil
}

// belongs notes the remote conversation and task.
func (s *a2aSession) belongs(contextID, task string) {
	s.mu.Lock()
	s.task, s.resumed = task, false
	s.context = firstNonEmpty(contextID, s.context)
	native := s.context
	s.mu.Unlock()
	s.emit(event{Native: native})
}

// show makes an item of parts, or adds them to the one it made before.
func (s *a2aSession) show(id string, parts []a2a.Part, more bool) {
	text := partsText(parts)
	if text == "" {
		return
	}
	if !more || !s.shown[id] {
		s.shown[id] = true
		s.emit(event{Item: &Item{ID: id, Kind: "assistant", Status: itemRunning, Text: text}})
		return
	}
	s.emit(event{Append: &appended{ID: id, Text: text}})
}

func (s *a2aSession) status(status a2a.TaskStatus) *turnResult {
	text := ""
	if status.Message != nil {
		text = partsText(status.Message.Parts)
	}
	s.mu.Lock()
	stopped, asked := s.stopped, s.asked
	if asked != nil && !status.State.Interrupted() {
		s.asked = nil
	}
	s.mu.Unlock()
	if asked != nil && !status.State.Interrupted() {
		s.emit(event{Resolved: asked.id}) // Someone answered over there.
	}
	switch status.State {
	case a2a.StateInputRequired, a2a.StateAuthRequired:
		if !stopped {
			s.ask(status)
		}
	case a2a.StateCompleted:
		if text != "" {
			s.show("status", status.Message.Parts, false)
		}
		return &turnResult{}
	case a2a.StateFailed, a2a.StateRejected:
		return &turnResult{Error: firstNonEmpty(text, "the agent could not do this")}
	case a2a.StateCanceled:
		if stopped {
			return &turnResult{Interrupted: true}
		}
		return &turnResult{Error: firstNonEmpty(text, "the agent's task was canceled")}
	default:
		if text != "" { // What it is doing now.
			s.emit(event{Item: &Item{ID: rand.Text(), Kind: "reasoning", Status: itemDone, Text: text}})
		}
	}
	return nil
}

// ask passes on what the agent waits for. Another mindctl says exactly what
// that is. Any other agent asks in words, and is answered in words.
func (s *a2aSession) ask(status a2a.TaskStatus) {
	request, remote := Request{}, ""
	if status.Message != nil {
		for _, part := range status.Message.Parts {
			var known Request
			if part.Data != nil && json.Unmarshal(part.Data, &known) == nil && known.ID != "" &&
				(known.Kind == "approval" || known.Kind == "question" || known.Kind == "plan") {
				request, remote = known, known.ID
				break
			}
		}
	}
	if remote == "" {
		text := ""
		if status.Message != nil {
			text = partsText(status.Message.Parts)
		}
		title := "The agent needs an answer"
		if status.State == a2a.StateAuthRequired {
			title = "The agent needs an authorization"
		}
		request = Request{Kind: "question", Title: title, Questions: []Question{{ID: "answer", Text: cmp.Or(text, title), Options: []Option{}}}}
	}
	s.mu.Lock()
	previous := s.asked
	if previous != nil && previous.request == remote {
		s.mu.Unlock()
		return // The stream was taken up again.
	}
	request.ID = rand.Text()
	s.asked = &a2aAsked{id: request.ID, request: remote}
	s.mu.Unlock()
	if previous != nil {
		s.emit(event{Resolved: previous.id})
	}
	s.emit(event{Request: &request})
}

// partsText shows parts as text. Files are only named, and never fetched.
func partsText(parts []a2a.Part) string {
	texts := []string{}
	for _, part := range parts {
		switch {
		case part.Text != nil:
			texts = append(texts, *part.Text)
		case part.Data != nil:
			texts = append(texts, "```json\n"+compactJSON(part.Data)+"\n```")
		default:
			texts = append(texts, "[file: "+firstNonEmpty(part.Filename, part.MediaType, "without a name")+"]")
		}
	}
	return strings.Join(texts, "\n")
}

func (s *a2aSession) Steer(Message) error { return fail("this agent cannot be steered during a turn") }

func (s *a2aSession) Interrupt() error {
	s.mu.Lock()
	s.stopped = true
	task := s.task
	s.mu.Unlock()
	if task == "" {
		return fail("the agent has no task to cancel")
	}
	ctx, cancel := context.WithTimeout(s.ctx, interruptGrace)
	defer cancel()
	// The stream brings the end of the task.
	_, err := s.client.CancelTask(ctx, task)
	return err
}

func (s *a2aSession) Answer(request Request, answer Answer) error {
	s.mu.Lock()
	asked := s.asked
	if asked == nil || asked.id != request.ID {
		s.mu.Unlock()
		return errAnswered
	}
	s.asked = nil
	s.mu.Unlock()
	if asked.request != "" {
		answer.RequestID = asked.request
		return s.answered(s.send([]a2a.Part{a2a.DataPart(answer)}))
	}
	text := strings.Join(answer.Answers["answer"], "\n")
	if answer.Decision == Decline {
		text = firstNonEmpty(answer.Message, "The user declined to answer.")
	}
	return s.answered(s.send([]a2a.Part{a2a.TextPart(firstNonEmpty(text, "The user skipped this question."))}))
}

// answered ends the turn of an answer that did not arrive, because nothing
// is followed any more.
func (s *a2aSession) answered(err error) error {
	if err != nil && s.ctx.Err() == nil {
		s.end(turnResult{Error: "the answer did not reach the agent: " + err.Error()})
	}
	return err
}

// Close leaves the conversation, which a later session can continue, and
// stops the task that still runs in it.
func (s *a2aSession) Close() {
	s.mu.Lock()
	task := s.task
	s.mu.Unlock()
	s.cancel()
	if task != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = s.client.CancelTask(ctx, task) // One that has ended is refused.
	}
}
