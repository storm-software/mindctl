package control

import (
	"cmp"
	"crypto/rand"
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
	worker := Worker{ID: t.ID, Title: t.Title, Agent: t.Harness, Status: t.Status, Error: t.Error, Branch: t.Branch, Cwd: t.Cwd}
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
	if strings.TrimSpace(request.Prompt) == "" {
		return Worker{}, fail("the worker needs a prompt")
	}
	if parent == "" {
		return m.startThread(request)
	}
	m.mu.Lock()
	p := m.threads[parent]
	if p == nil {
		m.mu.Unlock()
		return Worker{}, errNoThread
	}
	working := 0
	for _, t := range m.threads {
		if t.Parent == parent && t.Status != StatusIdle {
			working++
		}
	}
	settings, project, base, account := p.Settings, m.projects[p.ProjectID], p.Branch, p.Account
	// A worker starts from where each of the parent's repositories is.
	names, bases := branchesOf(p.Repos, func(member Repo) string { return member.Branch })
	m.mu.Unlock()
	if working >= maxWorkers {
		return Worker{}, fail("too many workers are working; wait for one to finish")
	}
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

// startThread starts a thread of its own for someone at a terminal, in the
// project with that ID, name or path.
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
	settings := Settings{Harness: firstNonEmpty(request.Agent, "claude"), Model: request.Model, Permission: Supervised}
	project := m.rescan(*found[0])
	return m.startWith(NewThread{ProjectID: project.ID, Settings: settings, Worktree: project.Git || len(project.Repos) > 0, Members: request.Members}, request)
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
	if err := m.Send(created.ID, Message{Text: request.Prompt}, false); err != nil {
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
	return created, m.Send(created.ID, first, false)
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

// TellWorker sends one of a thread's workers a message.
func (m *Manager) TellWorker(parent, id, text string) error {
	if _, err := m.Worker(parent, id); err != nil {
		return err
	}
	return m.Send(id, Message{Text: text}, false)
}
