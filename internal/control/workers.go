package control

import (
	"cmp"
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"strings"
)

// maxWorkers is how many workers of one thread may work at a time.
const maxWorkers = 8

// NewWorker is a thread that an agent starts for a part of its task.
type NewWorker struct {
	Prompt string `json:"prompt"`
	// Agent and Model default to those of the thread that starts it.
	Agent string `json:"agent"`
	Model string `json:"model"`
	Name  string `json:"name"`
	// Project is for a thread that someone starts at a terminal: its ID,
	// name or path. A worker is in its parent's project.
	Project string `json:"project"`
	// Members names the repositories to work in, of a project that has
	// several, also for someone at a terminal. Without any it is all.
	Members []string `json:"members"`
	// Attach opens the thread in the agent's own interface, for someone at a
	// terminal. It then needs no prompt.
	Attach bool `json:"attach"`
	// Files go with the prompt.
	Files []File `json:"-"`
	// From is the agent that starts it from another machine.
	From *RemoteAgent `json:"-"`
}

// Worker is a thread as the agent that started it sees it.
type Worker struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Agent  string `json:"agent"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Branch string `json:"branch,omitempty"`
	Cwd    string `json:"cwd"`
	// Parent is the thread whose agent started it.
	Parent string `json:"parent,omitempty"`
	// Reply is what the worker's agent said last.
	Reply string `json:"reply,omitempty"`
}

var errNoWorker = &Error{NotFound: true, Message: "this thread has no such worker"}

// threadEnv is the environment of a thread's agent. An agent that can reach
// this router gets a token for `mindctl thread`, which starts workers. It is
// not the management token: it reaches the thread's own workers only. A
// worker gets none, so workers do not start workers. The caller holds mu.
func (m *Manager) threadEnv(t *thread) []string {
	local, ok := loopback(m.listen)
	if !ok || t.Parent != "" {
		return m.env
	}
	if t.token == "" {
		t.token = rand.Text() + rand.Text()
		m.agents[t.token] = t.ID
	}
	env := append(slices.Clone(m.env), "MINDCTL_THREAD="+t.ID, "MINDCTL_AGENT_URL=http://"+local, "MINDCTL_AGENT_TOKEN="+t.token)
	if executable, err := os.Executable(); err == nil {
		env = append(env, "MINDCTL_BIN="+executable)
	}
	return env
}

// SetListen tells the manager where the router listens, once it does.
func (m *Manager) SetListen(address string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listen = address
}

// RemoteAgent is an agent on the router that this machine joined, as that
// router describes it. This machine trusts the router, which may run anything
// here, but not the agent.
type RemoteAgent struct {
	Thread     string     `json:"thread"`
	Title      string     `json:"title"`
	Agent      string     `json:"agent"`
	Permission Permission `json:"permission"`
	Machine    string     `json:"machine"`
}

// describe names an agent in the transcript of a thread that it writes to.
func (a RemoteAgent) describe() string {
	text := fmt.Sprintf("the agent of the thread %q (%s)", a.Title, a.Thread)
	if a.Machine != "" {
		text += " on " + a.Machine
	}
	return text
}

// AgentHere describes a thread of this machine to a machine that joined it.
func (m *Manager) AgentHere(id string) (RemoteAgent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.threads[id]
	if t == nil {
		return RemoteAgent{}, errNoThread
	}
	return RemoteAgent{Thread: t.ID, Title: t.Title, Agent: t.Harness, Permission: t.Permission, Machine: m.name}, nil
}

// AgentThread returns the thread whose agent holds a token.
func (m *Manager) AgentThread(token string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.agents[token]
	if ok && m.threads[id] == nil {
		delete(m.agents, token)
		ok = false
	}
	return id, ok && token != ""
}

func (t *thread) worker() Worker {
	worker := Worker{ID: t.ID, Title: t.Title, Agent: t.Harness, Status: t.Status, Error: t.Error, Branch: t.Branch, Cwd: t.Cwd, Parent: t.Parent}
	if t.Status == StatusIdle && len(t.Queue) > 0 && !t.Paused {
		worker.Status = StatusRunning // Its next message starts by itself.
	}
	for index := len(t.items) - 1; index >= 0; index-- {
		if item := t.items[index]; item.Kind == "user" && item.Parent == "" {
			break // Nothing was said since the last message to it.
		} else if item.Kind == "assistant" && item.Parent == "" {
			worker.Reply = item.Text
			break
		}
	}
	return worker
}

// StartWorker starts a thread for a part of another thread's task. It works
// in the same project with the same permissions, on a branch of its own
// where the project is a repository.
func (m *Manager) StartWorker(parent string, request NewWorker) (Worker, error) {
	request.Attach = request.Attach && parent == ""
	if strings.TrimSpace(request.Prompt) == "" && len(request.Files) == 0 && !request.Attach {
		return Worker{}, fail("the worker needs a prompt")
	}
	if parent == "" {
		return m.startThread(request)
	}
	working := 0
	m.mu.Lock()
	for _, t := range m.threads {
		if t.Parent == parent && t.Status != StatusIdle {
			working++
		}
	}
	if working >= maxWorkers {
		m.mu.Unlock()
		return Worker{}, fail("too many workers are working; wait for one to finish")
	}
	if request.From != nil {
		m.mu.Unlock()
		return m.startThread(request)
	}
	p := m.threads[parent]
	if p == nil {
		m.mu.Unlock()
		return Worker{}, errNoThread
	}
	settings, project, base, account := p.Settings, m.projects[p.ProjectID], p.Branch, p.Account
	// A worker starts from where each of the parent's repositories is.
	names, bases := branchesOf(p.Repos, func(member Repo) string { return member.Branch })
	m.mu.Unlock()
	if project == nil {
		return Worker{}, fail("the thread's project was removed")
	}
	settings = m.onAgent(settings, request.Agent)
	if request.Model != "" {
		settings.Model, settings.Effort = request.Model, ""
	}
	settings.Plan = false
	return m.startWith(NewThread{ProjectID: project.ID, Settings: settings, Worktree: project.Git || len(names) > 0, Base: base, Members: names, Bases: bases, Parent: parent, Account: account}, request)
}

// branchesOf names a thread's repositories, and the branch that a thread
// started from them begins at.
func branchesOf(repos []Repo, branch func(Repo) string) ([]string, map[string]string) {
	names, bases := []string{}, map[string]string{}
	for _, member := range repos {
		names = append(names, member.Name)
		bases[member.Name] = branch(member)
	}
	return names, bases
}

// startThread starts a thread in the project with that ID, name or path: one
// of its own for someone at a terminal, or a worker for an agent on another
// machine, which has the permission of that agent.
func (m *Manager) startThread(request NewWorker) (Worker, error) {
	var found []*Project
	m.mu.Lock()
	for _, project := range m.projects {
		if request.Project == project.ID || strings.EqualFold(request.Project, project.Name) || request.Project == project.Path {
			found = append(found, project)
		}
	}
	m.mu.Unlock()
	switch {
	case len(found) == 0:
		return Worker{}, fail("no project has that name, path or ID; add it in the dashboard first")
	case len(found) > 1:
		return Worker{}, fail("several projects have that name; give the path or the ID")
	}
	parent, agent, settings := "", "claude", Settings{Permission: Supervised}
	if from := request.From; from != nil {
		parent, agent, settings.Permission = from.Thread, from.Agent, from.Permission
	}
	settings = m.onAgent(settings, firstNonEmpty(request.Agent, agent))
	settings.Model = request.Model
	project := m.rescan(*found[0])
	return m.startWith(NewThread{ProjectID: project.ID, Settings: settings, Worktree: project.Git || len(project.Repos) > 0, Members: request.Members, Parent: parent}, request)
}

func (m *Manager) startWith(thread NewThread, request NewWorker) (Worker, error) {
	created, err := m.CreateThread(thread)
	if err != nil {
		return Worker{}, err
	}
	// Without a name, the prompt titles the thread as any first message does.
	if name := strings.TrimSpace(request.Name); name != "" {
		if err := m.UpdateThread(created.ID, Changes{Title: &name}); err != nil {
			return Worker{}, err
		}
	}
	if request.From != nil { // Its parent is not on this machine.
		m.mu.Lock()
		if t := m.threads[created.ID]; t != nil {
			m.addItem(t, Item{Kind: "notice", Status: itemDone, Text: "Started by " + request.From.describe() + "."})
		}
		m.mu.Unlock()
	}
	if request.Attach {
		err := m.OpenTTY(created.ID, request.Prompt)
		if err == nil {
			return m.Worker(thread.Parent, created.ID)
		}
		if err != errTTYHistory || strings.TrimSpace(request.Prompt) == "" {
			_ = m.DeleteThread(created.ID, true) // New and empty.
			return Worker{}, err
		}
		// This agent's terminal opens after its first turn.
	}
	if _, err := m.Send(created.ID, Message{Text: request.Prompt, Files: request.Files}, false); err != nil {
		return Worker{}, err
	}
	return m.Worker(thread.Parent, created.ID)
}

// onAgent returns settings for another agent, which chooses its own model.
// An agent without the permission mode gets the strictest one instead.
func (m *Manager) onAgent(settings Settings, agent string) Settings {
	if agent == "" || agent == settings.Harness {
		return settings
	}
	settings.Harness, settings.Model, settings.Effort = agent, "", ""
	if kind, err := m.harness(agent); err == nil && !slices.Contains(kind.Permissions, settings.Permission) {
		settings.Permission = Supervised
	}
	return settings
}

// Race gives a thread's first message to another agent, in a new thread on
// a branch of its own that starts where the thread's did, so that the
// results can be compared.
func (m *Manager) Race(id, agent string) (Thread, error) {
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return Thread{}, err
	}
	var first Message
	for _, item := range t.items {
		if item.Kind == "user" && item.Parent == "" {
			first = Message{Text: item.Text}
			break
		}
	}
	settings, project, base := t.Settings, m.projects[t.ProjectID], t.Base
	names, bases := branchesOf(t.Repos, func(member Repo) string { return member.Base })
	m.mu.Unlock()
	if first.Text == "" {
		return Thread{}, fail("this thread has no message to give another agent")
	}
	if project == nil {
		return Thread{}, fail("the thread's project was removed")
	}
	created, err := m.CreateThread(NewThread{ProjectID: project.ID, Settings: m.onAgent(settings, agent), Worktree: project.Git || len(names) > 0, Base: base, Members: names, Bases: bases})
	if err != nil {
		return Thread{}, err
	}
	_, err = m.Send(created.ID, first, false)
	return created, err
}

// Workers lists the threads that a thread started, oldest first.
func (m *Manager) Workers(parent string) ([]Worker, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	workers := []*thread{}
	for _, t := range m.threads {
		if t.Parent == parent && t.Source == "" {
			if err := m.loadItems(t); err != nil {
				return nil, err
			}
			workers = append(workers, t)
		}
	}
	slices.SortFunc(workers, func(a, b *thread) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	views := make([]Worker, len(workers))
	for index, t := range workers {
		views[index] = t.worker()
	}
	return views, nil
}

// Worker returns one of a thread's workers.
func (m *Manager) Worker(parent, id string) (Worker, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.threads[id]
	// Someone at a terminal, who has no parent thread, may see every thread.
	if t == nil || (parent != "" && t.Parent != parent) {
		return Worker{}, errNoWorker
	}
	if err := m.loadItems(t); err != nil {
		return Worker{}, err
	}
	return t.worker(), nil
}
