package control

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/storage"
)

const (
	flushInterval = 500 * time.Millisecond
	// idleSession is how long an unused harness process is kept. The next
	// message resumes its session in a new one.
	idleSession = 15 * time.Minute
	// interruptGrace is how long a harness may take to stop before its
	// process is ended.
	interruptGrace = 10 * time.Second
	maxText        = 256 << 10
	// stoppedNotice ends a turn that was interrupted.
	stoppedNotice = "Stopped."
	maxFiles      = 10
)

// Store persists the control plane's documents.
type Store interface {
	ControlDocuments(ctx context.Context, kind, parent string) ([][]byte, error)
	WriteControlDocuments(ctx context.Context, documents []storage.ControlDocument) error
	// ClaimScheduleEntry returns false for a claim that was made before.
	ClaimScheduleEntry(ctx context.Context, claim storage.ScheduleClaim) (bool, error)
}

// Options configure a Manager.
type Options struct {
	Store Store
	// Dir holds the worktrees mindctl creates.
	Dir string
	// Name is what clients call this machine.
	Name string
	// Environ is the environment of the agents, without the names in Secrets.
	Environ, Secrets []string
	// Listen is the address this router listens on, which the SSH tunnel of
	// a server leads to. Version is the release that servers install.
	Listen, Version string
	// Agents are more agents that speak the Agent Client Protocol.
	Agents []ACPAgent
	// Usage reads what accounts have used. Without it this machine only has
	// tasks that run at a time.
	Usage UsageReader
	// Routed shows the conversations that Observe receives as threads, which
	// are kept for Retention after their last message, or always if it is zero.
	Routed    bool
	Retention time.Duration
	// Logger notes what usage-aware tasks decide. It may be nil.
	Logger *slog.Logger
	// A2A lets the agents mindctl starts read and message every thread, and
	// not only their own workers. Remotes are outside agents that speak A2A.
	A2A     bool
	Remotes []A2AAgent

	harnesses []harness
}

// Manager owns the projects, threads and running agents. Its state lives in
// memory and is written behind to the store.
//
// A session delivers events from its own goroutine, which takes mu. Sessions
// are therefore only ever called without holding mu.
type Manager struct {
	store Store
	dir   string
	name  string
	env   []string
	kinds []harness

	usage UsageReader
	log   *slog.Logger

	probing sync.Mutex
	probed  []Harness

	writing sync.Mutex // held for a write, so an older state never lands last
	mu      sync.Mutex
	// Guarded by mu.
	projects    map[string]*Project
	threads     map[string]*thread
	schedules   map[string]*Schedule
	devices     map[string]*Device
	dirty       map[document]bool
	subscribers map[*Subscription]bool
	links       map[string]*Link
	linked      chan struct{} // closed and replaced when links change
	expected    map[string]time.Time
	pairing     Pairing
	setup       serverPairing // of the server that AddServer sets up now
	tunnels     map[string]context.CancelFunc
	agents      map[string]string     // the thread of each agent token
	pins        map[string]string     // the thread of each pin
	asking      map[string]AccountRef // the account of each pin without one
	checking    map[string]bool       // usage-aware tasks being checked or started
	closed      bool

	adding sync.Mutex // held while a server is set up
	// leaving is held while a server is set up or told to leave.
	leaving sync.Mutex
	listen  string
	version string

	retention time.Duration
	exchanges chan inference.Exchange
	// showRouted makes threads of other programs' conversations.
	showRouted bool
	// Guarded by mu.
	routed    map[string]*thread // by session
	continued map[string]string  // the session of a stored conversation

	wide bool // see Options.A2A
	// Guarded by mu. See a2a.go.
	senders  map[string]string      // the thread whose agent sent a message
	received map[string][]time.Time // when a thread got messages from agents

	stop chan struct{}
	work sync.WaitGroup
}

type document struct{ kind, parent, id string }

type thread struct {
	Thread
	// op is held to open a session, start or settle a turn, and change files.
	// It is taken before Manager.mu.
	op sync.Mutex

	// Guarded by Manager.mu.
	items    []*Item
	byID     map[string]*Item
	loaded   bool
	attached *attachment
	pin      string // binds the agent to Account; see pinURL
	routed   bool   // a pinned request has arrived
	token    string // lets the thread's agent start workers; see threadEnv
	capture  int    // the ended turn whose changes are not recorded yet
	// recording is the turn whose changes are being listed right now.
	recording int
	keepOn    bool // continue with the queue after an interrupt
	lastUsed  time.Time
	flights   map[string]bool   // the requests of a routed thread being answered
	agents    map[string]string // the items of a routed thread's subagents
	terminal  terminal
	tty       *tty
}

// attachment is one harness process of a thread. Events of a process that is
// no longer attached are ignored.
type attachment struct {
	cancel   context.CancelFunc
	session  session // nil while it opens
	settings Settings
	prefix   string // makes the harness's item IDs unique in the thread
	resumed  bool
	native   bool // the harness confirmed its session
}

// New loads the saved state. Turns that were running when mindctl last
// stopped are settled as failed.
func New(options Options) (*Manager, error) {
	m := &Manager{
		store: options.Store, dir: options.Dir, name: firstNonEmpty(options.Name, "This machine"), env: agentEnv(options.Environ, options.Secrets), kinds: options.harnesses, usage: options.Usage,
		projects: map[string]*Project{}, threads: map[string]*thread{}, dirty: map[document]bool{},
		subscribers: map[*Subscription]bool{}, stop: make(chan struct{}),
		schedules: map[string]*Schedule{}, devices: map[string]*Device{},
		links: map[string]*Link{}, linked: make(chan struct{}), expected: map[string]time.Time{},
		tunnels: map[string]context.CancelFunc{}, agents: map[string]string{}, pins: map[string]string{}, asking: map[string]AccountRef{}, checking: map[string]bool{}, listen: options.Listen, version: options.Version,
	}
	m.retention, m.routed, m.continued = options.Retention, map[string]*thread{}, map[string]string{}
	m.wide, m.senders, m.received = options.A2A, map[string]string{}, map[string][]time.Time{}
	m.showRouted, m.exchanges = options.Routed, make(chan inference.Exchange, 256)
	if m.log = options.Logger; m.log == nil {
		m.log = slog.New(slog.DiscardHandler)
	}
	if m.kinds == nil {
		m.kinds = defaultHarnesses()
		for _, agent := range options.Agents {
			command := append([]string{agent.Command}, agent.Args...)
			m.kinds = append(m.kinds, harness{
				Harness: Harness{ID: agent.ID, Name: firstNonEmpty(agent.Name, agent.ID), Permissions: acpPermissions, Plan: true},
				command: agent.Command, open: openACP(command...), probe: probeACP(command...),
			})
		}
		for _, agent := range options.Remotes {
			m.kinds = append(m.kinds, agent.harness())
		}
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the control directory: %w", err)
	}
	if err := load(m.store, "project", "", func(project *Project) { m.projects[project.ID] = project }); err != nil {
		return nil, err
	}
	if err := load(m.store, "schedule", "", func(schedule *Schedule) { m.schedules[schedule.ID] = schedule }); err != nil {
		return nil, err
	}
	if err := load(m.store, "device", "", func(device *Device) { m.devices[device.ID] = device }); err != nil {
		return nil, err
	}
	if err := load(m.store, "thread", "", func(saved *Thread) {
		m.threads[saved.ID] = &thread{Thread: *saved, byID: map[string]*Item{}}
	}); err != nil {
		return nil, err
	}
	for _, t := range m.threads {
		if t.Source == SourceRouter {
			if known := m.routed[t.Session]; known == nil || known.UpdatedAt.Before(t.UpdatedAt) {
				m.routed[t.Session] = t
			}
			t.lastUsed = time.Now() // Its program may still be working.
			continue
		}
		t.TTY = false // It ended with mindctl.
		t.Paused = t.Paused || len(t.Queue) > 0
		if t.Status == StatusIdle {
			continue
		}
		if err := m.loadItems(t); err != nil {
			return nil, err
		}
		m.settle(t, turnResult{Error: "mindctl stopped while the agent was working."})
	}
	for _, device := range m.devices {
		m.tunnel(device)
	}
	m.work.Go(m.maintain)
	m.work.Go(m.watchPulls)
	m.work.Go(m.followRouted)
	return m, nil
}

func load[T any](store Store, kind, parent string, add func(*T)) error {
	bodies, err := store.ControlDocuments(context.Background(), kind, parent)
	if err != nil {
		return err
	}
	for _, body := range bodies {
		value := new(T)
		if err := json.Unmarshal(body, value); err != nil {
			return fmt.Errorf("decode saved %s: %w", kind, err)
		}
		add(value)
	}
	return nil
}

func (m *Manager) loadItems(t *thread) error {
	if t.loaded {
		return nil
	}
	if err := load(m.store, "item", t.ID, func(item *Item) {
		t.items = append(t.items, item)
		t.byID[item.ID] = item
	}); err != nil {
		return err
	}
	t.loaded = true
	return nil
}

func (m *Manager) maintain() {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	tidied := time.Now()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
		}
		m.runDue(time.Now())
		_ = m.flush() // Kept as dirty and tried again.
		if now := time.Now(); now.Sub(tidied) > routedTidy {
			tidied = now
			m.tidyRouted(now)
		}
		m.mu.Lock()
		idle := []*attachment{}
		for _, t := range m.threads {
			if t.Status == StatusIdle && t.attached != nil && t.attached.session != nil && time.Since(t.lastUsed) > idleSession {
				idle = append(idle, m.detach(t))
			}
		}
		m.mu.Unlock()
		for _, attached := range idle {
			attached.end()
		}
	}
}

// flush writes the changed documents.
func (m *Manager) flush() error {
	m.writing.Lock()
	defer m.writing.Unlock()
	m.mu.Lock()
	changed := m.dirty
	m.dirty = map[document]bool{}
	documents := make([]storage.ControlDocument, 0, len(changed))
	for key := range changed {
		documents = append(documents, m.encode(key))
	}
	m.mu.Unlock()
	if len(documents) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.store.WriteControlDocuments(ctx, documents); err != nil {
		m.mu.Lock()
		for key := range changed {
			m.dirty[key] = true
		}
		m.mu.Unlock()
		return err
	}
	return nil
}

// encode returns the present state of a document, without a body once it is
// gone.
func (m *Manager) encode(key document) storage.ControlDocument {
	result := storage.ControlDocument{Kind: key.kind, Parent: key.parent, ID: key.id, UpdatedAt: time.Now()}
	var value any
	switch key.kind {
	case "project":
		if project := m.projects[key.id]; project != nil {
			value = project
		}
	case "schedule":
		if schedule := m.schedules[key.id]; schedule != nil {
			value, result.Seq = schedule, schedule.CreatedAt.UnixNano()
		}
	case "device":
		if device := m.devices[key.id]; device != nil {
			value, result.Seq = device, device.CreatedAt.UnixNano()
		}
	case "thread":
		if t := m.threads[key.id]; t != nil {
			value, result.Seq = t.Thread, t.CreatedAt.UnixNano()
		}
	case "item":
		if t := m.threads[key.parent]; t != nil && t.byID[key.id] != nil {
			value, result.Seq = t.byID[key.id], t.byID[key.id].Seq
		}
	}
	if value != nil {
		// These types hold nothing that json cannot encode.
		result.Body, _ = json.Marshal(value)
	}
	return result
}

func (m *Manager) background(action func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		m.work.Go(action)
	}
}

// Close ends the agents, settles their turns and writes what is left.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	close(m.stop)
	attachments, ends := []*attachment{}, []func(){}
	for _, t := range m.threads {
		if t.Status != StatusIdle && t.Source == "" {
			m.settle(t, turnResult{Error: "mindctl stopped while the agent was working."})
		}
		attachments = append(attachments, m.detach(t))
		ends = append(ends, t.closeTerminal(), t.tty.end)
	}
	for _, link := range m.links {
		ends = append(ends, link.Close)
	}
	for _, stop := range m.tunnels {
		stop()
	}
	m.mu.Unlock()
	m.EndSubscriptions()
	for _, end := range ends {
		m.work.Go(end)
	}
	for _, attached := range attachments {
		m.work.Go(attached.end)
	}
	done := make(chan struct{})
	go func() { m.work.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
	}
	return m.flush()
}

// find returns a thread with its items loaded. The caller holds mu.
func (m *Manager) find(id string) (*thread, error) {
	t := m.threads[id]
	if t == nil {
		return nil, errNoThread
	}
	return t, m.loadItems(t)
}

func (m *Manager) touch(t *thread) {
	t.UpdatedAt = time.Now().UTC()
	m.dirty[document{"thread", "", t.ID}] = true
	m.publish("", map[string]any{"type": "thread", "thread": t.view()})
}

func (m *Manager) touchItem(t *thread, item *Item) {
	item.UpdatedAt = time.Now().UTC()
	m.dirty[document{"item", t.ID, item.ID}] = true
	m.publish(t.ID, map[string]any{"type": "item", "item": item.view()})
}

func (m *Manager) addItem(t *thread, item Item) *Item {
	if item.ID == "" {
		item.ID = rand.Text()
	}
	if len(t.items) > 0 {
		item.Seq = t.items[len(t.items)-1].Seq + 1
	}
	item.Turn, item.CreatedAt = t.Turn, time.Now().UTC()
	added := &item
	t.items = append(t.items, added)
	t.byID[item.ID] = added
	m.touchItem(t, added)
	return added
}

// detach disconnects a thread from its process. The caller ends the returned
// attachment, which may be nil, after releasing mu.
func (m *Manager) detach(t *thread) *attachment {
	attached := t.attached
	t.attached = nil
	return attached
}

func (a *attachment) end() {
	if a == nil {
		return
	}
	a.cancel()
	if a.session != nil {
		a.session.Close()
	}
}

// settle ends the running turn. The caller holds mu.
func (m *Manager) settle(t *thread, result turnResult) {
	for index := len(t.items) - 1; index >= 0 && t.items[index].Turn == t.Turn; index-- {
		if item := t.items[index]; item.Status == itemRunning {
			item.Status = itemDone
			if result.Interrupted || result.Error != "" {
				item.Status = itemFailed
			}
			m.touchItem(t, item)
		}
	}
	t.Status, t.Requests, t.Error, t.lastUsed = StatusIdle, []Request{}, result.Error, time.Now()
	if m.checkpoints(t) {
		t.capture = t.Turn
	}
	switch {
	case result.Interrupted:
		m.addItem(t, Item{Kind: "notice", Status: itemDone, Text: stoppedNotice})
	case result.Error != "":
		m.addItem(t, Item{Kind: "error", Status: itemFailed, Text: result.Error})
	}
	// Queued messages assumed the turn would finish, so the user decides.
	if (result.Interrupted || result.Error != "") && !t.keepOn {
		t.Paused = len(t.Queue) > 0
	}
	t.keepOn = false
	m.touch(t)
	m.settleEntry(t, result)
}

// checkpoints reports whether the thread works in a Git repository.
func (m *Manager) checkpoints(t *thread) bool {
	project := m.projects[t.ProjectID]
	return len(t.Repos) > 0 || project != nil && project.Git
}

// handle applies one event of a session.
func (m *Manager) handle(t *thread, attached *attachment, e event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.attached != attached {
		return
	}
	if e.Native != "" {
		attached.native = true
		m.dropRouted(e.Native)
		if t.Native != e.Native || t.Fork {
			t.Native, t.Fork, t.ResumeAt = e.Native, false, ""
			m.touch(t)
		}
	}
	if e.Head != "" {
		t.Head = e.Head
		m.dirty[document{"thread", "", t.ID}] = true
	}
	if e.NativeTurn != "" {
		for index := len(t.items) - 1; index >= 0; index-- {
			if item := t.items[index]; item.Kind == "user" && !item.Steered {
				if item.NativeTurn == "" {
					item.NativeTurn = e.NativeTurn
					m.dirty[document{"item", t.ID, item.ID}] = true
				}
				break
			}
		}
	}
	if e.Item != nil {
		m.upsert(t, attached, *e.Item)
	}
	if e.Append != nil {
		m.append(t, attached.prefix+e.Append.ID, *e.Append)
	}
	if e.Request != nil {
		request := *e.Request
		request.CreatedAt = time.Now().UTC()
		if request.Questions == nil {
			request.Questions = []Question{}
		}
		t.Requests, t.Status = append(t.Requests, request), StatusWaiting
		m.touch(t)
	}
	if e.Resolved != "" {
		m.removeRequest(t, e.Resolved)
	}
	if e.Todos != nil {
		t.Todos = e.Todos
		m.touch(t)
	}
	if e.Commands != nil {
		t.Commands = e.Commands
		m.dirty[document{"thread", "", t.ID}] = true
		m.publish(t.ID, map[string]any{"type": "commands", "commands": t.Commands})
	}
	if e.Usage != nil {
		usage := *e.Usage
		if usage.ContextWindow == 0 {
			usage.ContextWindow = t.Usage.ContextWindow
		}
		t.Usage = usage
		m.touch(t)
	}
	switch {
	case e.Done != nil:
		m.settle(t, *e.Done)
	case e.Exited != nil:
		t.attached = nil
		attached.cancel()
		if t.Status == StatusIdle {
			return
		}
		if attached.resumed && !attached.native {
			// The harness lost this session. The next one gets the transcript.
			t.Native, t.Fork, t.ResumeAt, t.Handoff = "", false, "", true
		}
		m.settle(t, turnResult{Error: e.Exited.Error()})
	default:
		return
	}
	if !m.closed {
		m.work.Go(func() { m.advance(t) })
	}
}

func (m *Manager) removeRequest(t *thread, id string) {
	before := len(t.Requests)
	t.Requests = slices.DeleteFunc(t.Requests, func(request Request) bool { return request.ID == id })
	if len(t.Requests) == before {
		return
	}
	if len(t.Requests) == 0 && t.Status == StatusWaiting {
		t.Status = StatusRunning
	}
	m.touch(t)
}

func (m *Manager) upsert(t *thread, attached *attachment, update Item) {
	update.ID = attached.prefix + update.ID
	if update.Parent != "" {
		update.Parent = attached.prefix + update.Parent
	}
	update.Text, update.Input, update.Output = clip(update.Text), clip(update.Input), clip(update.Output)
	if update.Status == itemRunning && t.Status == StatusIdle {
		t.Status = StatusRunning // The agent went on by itself, after a background task.
		m.touch(t)
	}
	item := t.byID[update.ID]
	if item == nil {
		if update.Kind != "" {
			m.addItem(t, update)
		}
		return
	}
	changed := false
	set := func(field *string, value string) {
		if value != "" && *field != value {
			*field, changed = value, true
		}
	}
	if item.Status != itemDone || update.Status != itemRunning {
		set(&item.Status, update.Status)
	}
	set(&item.Text, update.Text)
	set(&item.Tool, update.Tool)
	set(&item.Title, update.Title)
	set(&item.Input, update.Input)
	set(&item.Output, update.Output)
	set(&item.Parent, update.Parent)
	if update.ExitCode != nil {
		item.ExitCode, changed = update.ExitCode, true
	}
	if changed {
		m.touchItem(t, item)
	}
}

func (m *Manager) append(t *thread, id string, added appended) {
	item := t.byID[id]
	if item == nil {
		return
	}
	field := &item.Text
	if added.Output {
		field = &item.Output
	}
	if len(*field) >= maxText {
		return
	}
	*field = clip(*field + added.Text)
	item.UpdatedAt = time.Now().UTC()
	m.dirty[document{"item", t.ID, item.ID}] = true
	m.publish(t.ID, map[string]any{"type": "append", "id": id, "text": added.Text, "output": added.Output})
}

func clip(text string) string {
	if len(text) <= maxText {
		return text
	}
	return strings.ToValidUTF8(text[:maxText], "") + "\n[truncated]"
}

func checkpoint(threadID string, turn int, name string) string {
	return fmt.Sprintf("%s%s/%d/%s", refRoot, threadID, turn, name)
}

// advance records the changes of an ended turn and starts the next queued
// message.
func (m *Manager) advance(t *thread) {
	t.op.Lock()
	defer t.op.Unlock()
	m.record(t)
	m.mu.Lock()
	// A turn that ended since is recorded before the next one starts, or its
	// changes would have no turn to belong to.
	for t.capture != 0 {
		m.mu.Unlock()
		m.record(t)
		m.mu.Lock()
	}
	if m.closed || m.threads[t.ID] != t || t.Status != StatusIdle || t.Paused || len(t.Queue) == 0 {
		m.mu.Unlock()
		return
	}
	opened := t.tty
	if opened != nil && !opened.isReady() {
		m.mu.Unlock()
		return // Something else than its message box is up, such as a question.
	}
	message := t.Queue[0]
	t.Queue = slices.Clone(t.Queue[1:])
	t.Turn++
	t.Status, t.Error, t.Todos = StatusRunning, "", []Todo{}
	if t.Title == "" {
		t.Title = title(message)
	}
	m.addItem(t, Item{ID: message.ID, Kind: "user", Status: itemDone, Text: message.Text, Files: message.Files, Head: t.Head, Harness: t.Harness, Model: t.Model})
	m.touch(t)
	m.mu.Unlock()
	_ = m.flush() // Tried again by maintain.
	start := m.begin
	if opened != nil {
		start = func(t *thread, message Message) error { return m.typeMessage(t, opened, message) }
	}
	if err := start(t, message); err != nil {
		m.mu.Lock()
		if t.Status != StatusIdle { // The process exiting may have settled it.
			m.settle(t, turnResult{Error: err.Error()})
		}
		m.mu.Unlock()
		m.record(t)
	}
}

func title(message Message) string {
	text := firstLine(message.Text)
	if text == "" && len(message.Files) > 0 {
		text = message.Files[0].Name
	}
	if runes := []rune(text); len(runes) > 60 {
		text = strings.TrimSpace(string(runes[:60])) + "…"
	}
	return text
}

// record stores the files as the turn left them and lists what it changed.
// The caller holds op.
func (m *Manager) record(t *thread) {
	m.mu.Lock()
	turn, copied := t.capture, t.Thread
	t.capture, t.recording = 0, turn
	m.mu.Unlock()
	if turn == 0 {
		return
	}
	defer func() {
		m.mu.Lock()
		t.recording = 0
		m.mu.Unlock()
	}()
	trees := m.checkoutsOf(copied)
	start, end := checkpoint(t.ID, turn, "start"), checkpoint(t.ID, turn, "end")
	files, recorded := []ChangedFile{}, false
	for _, top := range trees {
		if !top.has(start) || top.snapshot(end) != nil {
			continue
		}
		changed, err := top.counts(start, end)
		if err != nil {
			continue
		}
		for index := range changed {
			if top.name != "" {
				changed[index].Path = top.name + "/" + changed[index].Path
			}
		}
		files, recorded = append(files, changed...), true
	}
	if !recorded {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := fmt.Sprintf("changes-%d", turn)
	if item := t.byID[id]; item != nil {
		item.Changed = files
		m.touchItem(t, item)
	} else if len(files) > 0 && t.Turn == turn {
		m.addItem(t, Item{ID: id, Kind: "changes", Status: itemDone, Changed: files})
	}
}

// begin sends message to the thread's agent, starting it if necessary. The
// caller holds op.
func (m *Manager) begin(t *thread, message Message) error {
	m.mu.Lock()
	settings, cwd, turn, git, copied := t.Settings, t.Cwd, t.Turn, m.checkpoints(t), t.Thread
	attached := t.attached
	stale := attached != nil && attached.settings != settings
	m.mu.Unlock()
	kind, err := m.harness(settings.Harness)
	if err != nil {
		return err
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return fail("the thread's folder " + cwd + " no longer exists")
	}
	if git {
		for _, top := range m.checkoutsOf(copied) {
			if err := top.snapshot(checkpoint(t.ID, turn, "start")); err != nil {
				m.mu.Lock()
				m.addItem(t, Item{Kind: "notice", Status: itemDone, Text: "This turn has no checkpoint: " + err.Error()})
				m.mu.Unlock()
				break
			}
		}
	}
	if stale && !kind.perTurn {
		m.mu.Lock()
		if t.attached == attached {
			t.attached = nil
		}
		m.mu.Unlock()
		attached.end()
		attached = nil
	}
	if attached == nil {
		if attached, err = m.open(t, kind, settings); err != nil {
			return err
		}
	}
	m.mu.Lock()
	handoff := t.Handoff
	if handoff {
		message.Text = transcript(t.items) + message.Text
	}
	m.mu.Unlock()
	if err := attached.session.Start(message, settings); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if handoff && t.attached == attached {
		t.Handoff = false
		m.dirty[document{"thread", "", t.ID}] = true
	}
	return nil
}

func (m *Manager) open(t *thread, kind harness, settings Settings) (*attachment, error) {
	for {
		ctx, cancel := context.WithCancel(context.Background())
		attached := &attachment{cancel: cancel, settings: settings, prefix: rand.Text()[:8] + ":"}
		m.mu.Lock()
		if m.closed || t.Status == StatusIdle {
			m.mu.Unlock()
			cancel()
			return nil, fail("the turn was stopped")
		}
		pin, err := m.pinURL(t)
		if err != nil {
			m.mu.Unlock()
			cancel()
			return nil, err
		}
		t.attached = attached
		options := openOptions{Pin: pin, Settings: settings, Context: ctx, Cwd: t.Cwd, Env: m.threadEnv(t), Resume: t.Native, ResumeAt: t.ResumeAt, Fork: t.Fork}
		attached.resumed = t.Native != ""
		m.mu.Unlock()
		opened, err := kind.open(options, func(e event) { m.handle(t, attached, e) })
		m.mu.Lock()
		current := t.attached == attached
		if err == nil && current {
			attached.session = opened
			m.mu.Unlock()
			return attached, nil
		}
		if current {
			t.attached = nil
		}
		lost := current && errors.Is(err, errCannotResume) && options.Resume != ""
		if lost {
			t.Native, t.Fork, t.ResumeAt, t.Handoff = "", false, "", true
		}
		m.mu.Unlock()
		cancel()
		if opened != nil {
			opened.Close()
		}
		if lost {
			continue
		}
		if err == nil {
			err = fail("the turn was stopped")
		}
		return nil, err
	}
}

// transcript tells a new session what was said before it, newest last. The
// last item is the message that is about to be sent.
func transcript(items []*Item) string {
	const limit = 100_000
	parts, size := []string{}, 0
	for index := len(items) - 2; index >= 0 && size < limit; index-- {
		item := items[index]
		part := ""
		switch {
		case item.Parent != "":
		case item.Kind == "user":
			part = "User: " + item.Text
		case item.Kind == "assistant" || item.Kind == "plan":
			part = "Assistant: " + item.Text
		case item.Kind == "tool":
			part = "Tool " + item.Tool + ": " + item.Title
		}
		if part != "" {
			parts = append(parts, part)
			size += len(part)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	slices.Reverse(parts)
	return "<conversation_so_far>\n" + strings.Join(parts, "\n\n") + "\n</conversation_so_far>\n\n" +
		"That conversation happened in an earlier session. Continue it with this message:\n\n"
}

var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\[\]-]{0,199}$`)

func (m *Manager) checkSettings(settings Settings) error {
	kind, err := m.harness(settings.Harness)
	if err != nil {
		return err
	}
	// These become arguments of the harness, so they must not look like flags.
	if settings.Model != "" && !modelName.MatchString(settings.Model) {
		return fail("that is not a valid model name")
	}
	if settings.Effort != "" && !modelName.MatchString(settings.Effort) {
		return fail("that is not a valid effort")
	}
	if !settings.Permission.valid() || !slices.Contains(kind.Permissions, settings.Permission) {
		return fail(kind.Name + " does not support that permission mode")
	}
	if settings.Plan && !kind.Plan {
		return fail(kind.Name + " has no plan mode")
	}
	return nil
}

func checkMessage(message Message) error {
	if strings.TrimSpace(message.Text) == "" && len(message.Files) == 0 {
		return fail("the message is empty")
	}
	if len(message.Text) > maxText {
		return fail("the message is too long")
	}
	if len(message.Files) > maxFiles {
		return fail(fmt.Sprintf("a message can have at most %d attachments", maxFiles))
	}
	_, _, err := promptText(message)
	return err
}

// Send queues a message, which starts at once when the thread is idle. With
// steer it goes into the running turn instead, if the harness can do that.
// It returns the ID that it gives the message.
func (m *Manager) Send(id string, message Message, steer bool) (string, error) {
	if err := m.owned(id); err != nil {
		return "", err
	}
	if err := checkMessage(message); err != nil {
		return "", err
	}
	message.ID = rand.Text()
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return "", err
	}
	if t.tty != nil {
		if _, images, _ := promptText(message); len(images) > 0 {
			m.mu.Unlock()
			return "", fail("images cannot be sent to the agent's terminal; close it first")
		}
	}
	t.Archived, t.Settled, t.SnoozedUntil = false, false, nil
	t.linkIssues(issuesIn(message.Text))
	attached := t.attached
	steer = steer && t.Status != StatusIdle && attached != nil && attached.session != nil
	if kind, err := m.harness(t.Harness); err != nil || !kind.Steer {
		steer = false
	}
	if !steer {
		if t.Status == StatusIdle && len(t.Queue) == 0 {
			t.Paused = false
		}
		t.Queue = append(t.Queue, message)
		m.touch(t)
		m.mu.Unlock()
		m.background(func() { m.advance(t) })
		return message.ID, m.flush()
	}
	m.mu.Unlock()
	return message.ID, m.steer(t, attached, message)
}

func (m *Manager) steer(t *thread, attached *attachment, message Message) error {
	err := attached.session.Steer(message)
	m.mu.Lock()
	if err != nil { // The turn may just have ended.
		t.Queue = append([]Message{message}, t.Queue...)
	} else {
		m.addItem(t, Item{ID: message.ID, Kind: "user", Status: itemDone, Text: message.Text, Files: message.Files, Steered: true})
	}
	m.touch(t)
	m.mu.Unlock()
	if err != nil {
		m.background(func() { m.advance(t) })
	}
	return m.flush()
}

// Queue edits, removes or sends a queued message, or resumes a paused queue.
func (m *Manager) Queue(id, action, messageID, text string) error {
	if err := m.owned(id); err != nil {
		return err
	}
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	index := slices.IndexFunc(t.Queue, func(message Message) bool { return message.ID == messageID })
	if index < 0 && action != "resume" {
		m.mu.Unlock()
		return fail("that message is no longer queued")
	}
	interrupt := false
	switch action {
	case "resume":
		t.Paused = false
	case "remove":
		t.Queue = slices.Delete(slices.Clone(t.Queue), index, index+1)
		t.Paused = t.Paused && len(t.Queue) > 0
	case "edit":
		edited := t.Queue[index]
		edited.Text = text
		if err := checkMessage(edited); err != nil {
			m.mu.Unlock()
			return err
		}
		t.Queue = slices.Clone(t.Queue)
		t.Queue[index] = edited
	case "send":
		message := t.Queue[index]
		t.Queue = slices.Delete(slices.Clone(t.Queue), index, index+1)
		kind, err := m.harness(t.Harness)
		if err == nil && kind.Steer && t.Status != StatusIdle && t.attached != nil && t.attached.session != nil {
			attached := t.attached
			m.mu.Unlock()
			return m.steer(t, attached, message)
		}
		t.Queue = append([]Message{message}, t.Queue...)
		t.Paused, interrupt = false, t.Status != StatusIdle
		t.keepOn = interrupt
	default:
		m.mu.Unlock()
		return fail("unknown queue action")
	}
	m.touch(t)
	m.mu.Unlock()
	if interrupt {
		return m.Interrupt(id)
	}
	m.background(func() { m.advance(t) })
	return m.flush()
}

// Interrupt stops the running turn and keeps the session.
func (m *Manager) Interrupt(id string) error {
	if err := m.owned(id); err != nil {
		return err
	}
	m.mu.Lock()
	t, err := m.find(id)
	if err == nil && t.tty != nil {
		opened := t.tty
		m.rest(t)
		m.touch(t)
		m.advanceSoon(t)
		m.mu.Unlock()
		return opened.write(escapeKey)
	}
	if err != nil || t.Status == StatusIdle {
		m.mu.Unlock()
		return err
	}
	attached, turn := t.attached, t.Turn
	m.mu.Unlock()
	if attached == nil || attached.session == nil || attached.session.Interrupt() != nil {
		return m.Stop(id)
	}
	time.AfterFunc(interruptGrace, func() {
		m.mu.Lock()
		stuck := t.attached == attached && t.Turn == turn && t.Status != StatusIdle
		m.mu.Unlock()
		if stuck {
			_ = m.Stop(id)
		}
	})
	return nil
}

// Stop ends the thread's agent process. The next message resumes its session.
func (m *Manager) Stop(id string) error {
	if err := m.owned(id); err != nil {
		return err
	}
	return m.halt(id)
}

func (m *Manager) halt(id string) error {
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	attached, opened := m.detach(t), t.tty
	if t.Status != StatusIdle {
		m.settle(t, turnResult{Interrupted: true})
	}
	m.mu.Unlock()
	attached.end()
	opened.end()
	m.background(func() { m.advance(t) })
	return m.flush()
}

// Answer resolves a request of the agent.
func (m *Manager) Answer(id string, answer Answer) error {
	if err := m.owned(id); err != nil {
		return err
	}
	if answer.Decision != Accept && answer.Decision != AcceptSession && answer.Decision != Decline {
		return fail("unknown decision")
	}
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	index := slices.IndexFunc(t.Requests, func(request Request) bool { return request.ID == answer.RequestID })
	attached := t.attached
	if index < 0 || attached == nil || attached.session == nil {
		m.mu.Unlock()
		return errAnswered
	}
	request := t.Requests[index]
	if request.Kind == "question" && answer.Decision != Decline {
		for _, question := range request.Questions {
			// An empty answer skips the question.
			if answer.Answers[question.ID] == nil {
				m.mu.Unlock()
				return fail("answer every question first")
			}
		}
	}
	// Removed first, so that a second answer finds nothing to answer.
	m.removeRequest(t, request.ID)
	if request.Kind == "plan" && answer.Decision != Decline {
		t.Plan, attached.settings.Plan = false, false
		m.touch(t)
	}
	m.mu.Unlock()
	return attached.session.Answer(request, answer)
}
