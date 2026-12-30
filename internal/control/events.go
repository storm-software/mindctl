package control

import (
	"encoding/json"
	"slices"
)

// Subscription receives changes as JSON messages. C is closed when the
// subscriber falls behind or mindctl stops; a new subscription starts over
// with a fresh snapshot.
type Subscription struct {
	C      chan []byte
	thread string
}

// Subscribe returns the present state followed by every change: to all
// projects and threads, and to the transcript of the named thread, if any.
func (m *Manager) Subscribe(threadID string) (*Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, fail("mindctl is stopping")
	}
	snapshot := map[string]any{
		"type": "snapshot", "projects": m.projectList(), "threads": m.threadList(),
		"schedules": m.scheduleList(), "devices": m.deviceList(),
	}
	if threadID != "" {
		t, err := m.find(threadID)
		if err != nil {
			return nil, err
		}
		snapshot["items"], snapshot["commands"] = t.itemViews(), orEmpty(t.Commands)
		snapshot["terminal"] = t.terminalViews()
		if t.tty != nil {
			snapshot["tty"] = t.tty.view()
		}
	}
	body, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	subscription := &Subscription{C: make(chan []byte, 1024), thread: threadID}
	subscription.C <- body
	m.subscribers[subscription] = true
	return subscription, nil
}

// Unsubscribe stops a subscription.
func (m *Manager) Unsubscribe(subscription *Subscription) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.drop(subscription)
}

// EndSubscriptions closes every open stream, so a server can shut down.
func (m *Manager) EndSubscriptions() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for subscription := range m.subscribers {
		m.drop(subscription)
	}
}

func (m *Manager) drop(subscription *Subscription) {
	if m.subscribers[subscription] {
		delete(m.subscribers, subscription)
		close(subscription.C)
	}
}

// publish sends a change to those following threadID, or to all without one.
// The caller holds mu, which keeps changes in order.
func (m *Manager) publish(threadID string, message map[string]any) {
	if len(m.subscribers) == 0 {
		return
	}
	body, err := json.Marshal(message)
	if err != nil {
		return
	}
	for subscription := range m.subscribers {
		if threadID != "" && subscription.thread != threadID {
			continue
		}
		select {
		case subscription.C <- body:
		default:
			m.drop(subscription)
		}
	}
}

func (m *Manager) projectList() []*Project {
	projects := []*Project{}
	for _, project := range m.projects {
		projects = append(projects, project)
	}
	slices.SortFunc(projects, func(a, b *Project) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return projects
}

func (m *Manager) threadList() []Thread {
	threads := []Thread{}
	for _, t := range m.threads {
		threads = append(threads, t.view())
	}
	slices.SortFunc(threads, func(a, b Thread) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return threads
}

// view is the thread as clients see it: without attachment contents, and
// without the command list, which is sent once to those who follow it.
func (t *Thread) view() Thread {
	view := *t
	view.Commands = []Command{}
	view.Requests, view.Todos, view.Issues = orEmpty(t.Requests), orEmpty(t.Todos), orEmpty(t.Issues)
	view.Queue = make([]Message, len(t.Queue))
	for index, message := range t.Queue {
		message.Files = withoutContent(message.Files)
		view.Queue[index] = message
	}
	return view
}

func (i *Item) view() Item {
	view := *i
	view.Files = withoutContent(i.Files)
	return view
}

func (t *thread) itemViews() []Item {
	views := make([]Item, len(t.items))
	for index, item := range t.items {
		views[index] = item.view()
	}
	return views
}

func withoutContent(files []File) []File {
	named := make([]File, len(files))
	for index, file := range files {
		named[index] = File{Name: file.Name, Type: file.Type}
	}
	return named
}

func orEmpty[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}
