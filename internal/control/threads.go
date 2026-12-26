package control

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Folder is a directory listing for choosing a project.
type Folder struct {
	Path    string   `json:"path"`
	Parent  string   `json:"parent"`
	Folders []string `json:"folders"`
}

// Folders lists the visible folders in path, or in the home folder.
func (m *Manager) Folders(path string) (Folder, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Folder{}, fail("this machine has no home folder")
		}
		path = home
	}
	if !filepath.IsAbs(path) {
		return Folder{}, fail("the path must be absolute")
	}
	path = filepath.Clean(path)
	entries, err := os.ReadDir(path)
	if err != nil {
		return Folder{}, fail("cannot read " + path)
	}
	listing := Folder{Path: path, Parent: filepath.Dir(path), Folders: []string{}}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if info, err := os.Stat(filepath.Join(path, entry.Name())); err == nil && info.IsDir() {
			listing.Folders = append(listing.Folders, entry.Name())
		}
	}
	return listing, nil
}

// AddProject registers a folder, or returns the project it already is.
func (m *Manager) AddProject(path, name string) (Project, error) {
	if !filepath.IsAbs(path) {
		return Project{}, fail("the path must be absolute")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Project{}, fail("that folder does not exist")
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return Project{}, fail("that is not a folder")
	}
	_, git := repo{path, m.env}.top()
	m.mu.Lock()
	for _, project := range m.projects {
		if project.Path == path {
			defer m.mu.Unlock()
			return *project, nil
		}
	}
	project := &Project{ID: rand.Text(), Name: firstNonEmpty(strings.TrimSpace(name), filepath.Base(path)), Path: path, Git: git, CreatedAt: time.Now().UTC()}
	m.projects[project.ID] = project
	m.touchProject(project)
	added := *project
	m.mu.Unlock()
	return added, m.flush()
}

func (m *Manager) touchProject(project *Project) {
	m.dirty[document{"project", "", project.ID}] = true
	m.publish("", map[string]any{"type": "project", "project": project})
}

var errNoProject = &Error{NotFound: true, Message: "project not found"}

func (m *Manager) project(id string) (Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	project := m.projects[id]
	if project == nil {
		return Project{}, errNoProject
	}
	return *project, nil
}

// RenameProject changes a project's display name.
func (m *Manager) RenameProject(id, name string) error {
	if name = strings.TrimSpace(name); name == "" {
		return fail("the name is empty")
	}
	m.mu.Lock()
	project := m.projects[id]
	if project == nil {
		m.mu.Unlock()
		return errNoProject
	}
	project.Name = name
	m.touchProject(project)
	m.mu.Unlock()
	return m.flush()
}

// DeleteProject forgets a project and its threads. The folder stays.
func (m *Manager) DeleteProject(id string, force bool) error {
	if _, err := m.project(id); err != nil {
		return err
	}
	m.mu.Lock()
	threads := []string{}
	for _, t := range m.threads {
		if t.ProjectID == id {
			threads = append(threads, t.ID)
		}
	}
	for _, schedule := range m.schedules {
		if schedule.ProjectID == id {
			m.dropSchedule(schedule.ID)
		}
	}
	m.mu.Unlock()
	for _, thread := range threads {
		if err := m.DeleteThread(thread, force); err != nil {
			return err
		}
	}
	m.mu.Lock()
	delete(m.projects, id)
	m.dirty[document{"project", "", id}] = true
	m.publish("", map[string]any{"type": "projectDeleted", "id": id})
	m.mu.Unlock()
	return m.flush()
}

// Branches lists a project's local branches, the most recent first.
func (m *Manager) Branches(projectID string) ([]string, error) {
	project, err := m.project(projectID)
	if err != nil {
		return nil, err
	}
	return repo{project.Path, m.env}.branches(), nil
}

// Commands lists the commands and skills of a harness, as its latest session
// in the project reported them: only a running agent knows.
func (m *Manager) Commands(projectID, harness string) ([]Command, error) {
	if _, err := m.project(projectID); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var latest *thread
	for _, t := range m.threads {
		if t.ProjectID == projectID && t.Harness == harness && len(t.Commands) > 0 &&
			(latest == nil || t.UpdatedAt.After(latest.UpdatedAt)) {
			latest = t
		}
	}
	if latest == nil {
		return []Command{}, nil
	}
	return latest.Commands, nil
}

// NewThread describes a thread to create.
type NewThread struct {
	ProjectID string `json:"projectId"`
	Settings
	// Worktree gives the thread its own checkout, on a new branch from Base.
	Worktree bool   `json:"worktree"`
	Base     string `json:"base"`
	Branch   string `json:"branch"`
}

// CreateThread adds an empty thread. Its agent starts with the first message.
func (m *Manager) CreateThread(request NewThread) (Thread, error) {
	if err := m.checkSettings(request.Settings); err != nil {
		return Thread{}, err
	}
	project, err := m.project(request.ProjectID)
	if err != nil {
		return Thread{}, err
	}
	now := time.Now().UTC()
	t := &thread{loaded: true, byID: map[string]*Item{}, Thread: Thread{
		ID: rand.Text(), ProjectID: project.ID, Settings: request.Settings, Cwd: project.Path, Status: StatusIdle,
		Queue: []Message{}, Requests: []Request{}, Todos: []Todo{}, CreatedAt: now, UpdatedAt: now,
	}}
	if request.Worktree {
		if err := m.addWorktree(t, project, request); err != nil {
			return Thread{}, err
		}
	}
	m.mu.Lock()
	m.threads[t.ID] = t
	m.touch(t)
	created := t.view()
	m.mu.Unlock()
	return created, m.flush()
}

func (m *Manager) addWorktree(t *thread, project Project, request NewThread) error {
	source := repo{project.Path, m.env}
	top, ok := source.top()
	if !ok {
		return fail("a worktree needs a Git repository")
	}
	base := firstNonEmpty(request.Base, top.line("symbolic-ref", "--short", "--quiet", "HEAD"), "HEAD")
	if strings.HasPrefix(base, "-") || !top.has(base+"^{commit}") {
		return fail("there is no commit at " + base + " to start from")
	}
	short := strings.ToLower(t.ID[:8])
	branch := firstNonEmpty(request.Branch, "mindctl/"+short)
	if err := top.checkBranch(branch); err != nil {
		return err
	}
	dir := filepath.Join(m.dir, "worktrees", filepath.Base(top.dir)+"-"+short)
	if _, err := top.git("worktree", "add", "-b", branch, dir, base); err != nil {
		return err
	}
	// A project may be a folder inside its repository.
	t.Cwd = filepath.Join(dir, filepath.FromSlash(source.line("rev-parse", "--show-prefix")))
	t.Worktree, t.Branch, t.Base = true, branch, base
	return nil
}

// Changes are the parts of a thread a client can set. Nil leaves one alone.
type Changes struct {
	Title    *string   `json:"title"`
	Pinned   *bool     `json:"pinned"`
	Settled  *bool     `json:"settled"`
	Archived *bool     `json:"archived"`
	Settings *Settings `json:"settings"`
	// Issues replaces the linked issues, by URL.
	Issues *[]string `json:"issues"`
	// Snooze hides the thread until a time. The zero time wakes it.
	Snooze *time.Time `json:"snooze"`
}

// UpdateThread applies changes. New settings apply from the next turn.
func (m *Manager) UpdateThread(id string, changes Changes) error {
	if changes.Settings != nil {
		if err := m.checkSettings(*changes.Settings); err != nil {
			return err
		}
	}
	var issues []Issue
	if changes.Issues != nil {
		var err error
		if issues, err = parseIssues(*changes.Issues); err != nil {
			return err
		}
	}
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if changes.Issues != nil {
		t.Issues = issues
	}
	var left *attachment
	if settings := changes.Settings; settings != nil {
		if settings.Harness != t.Harness {
			if t.Status != StatusIdle {
				m.mu.Unlock()
				return fail("stop the agent before changing the harness")
			}
			left = m.detach(t)
			m.newSession(t, len(t.items) > 0)
		}
		t.Settings = *settings
	}
	if changes.Title != nil {
		t.Title = strings.TrimSpace(*changes.Title)
	}
	if changes.Pinned != nil {
		t.Pinned = *changes.Pinned
	}
	if changes.Settled != nil {
		t.Settled = *changes.Settled
	}
	if changes.Archived != nil {
		t.Archived = *changes.Archived
	}
	if changes.Snooze != nil {
		if t.SnoozedUntil = changes.Snooze; changes.Snooze.IsZero() {
			t.SnoozedUntil = nil
		}
	}
	m.touch(t)
	m.mu.Unlock()
	left.end()
	return m.flush()
}

// newSession gives up the harness's session, and with it every point in it
// that the thread could have returned to.
func (m *Manager) newSession(t *thread, handoff bool) {
	t.Native, t.Head, t.Fork, t.ResumeAt, t.Handoff = "", "", false, "", handoff
	t.Commands, t.Usage = nil, Usage{}
	for _, item := range t.items {
		if item.Head != "" || item.NativeTurn != "" {
			item.Head, item.NativeTurn = "", ""
			m.dirty[document{"item", t.ID, item.ID}] = true
		}
	}
}

// DeleteThread removes a thread, its checkpoints and its worktree. Without
// force it keeps a worktree that has uncommitted changes.
func (m *Manager) DeleteThread(id string, force bool) error {
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	shared := false
	for _, other := range m.threads {
		shared = shared || other != t && other.Cwd == t.Cwd
	}
	cwd, worktree := t.Cwd, t.Worktree && !shared
	m.mu.Unlock()
	tree, exists := repo{cwd, m.env}.top()
	if worktree && exists && !force {
		status, err := tree.status()
		if err != nil {
			return err
		}
		if status.Changed > 0 {
			return fail("the thread's worktree has uncommitted changes")
		}
	}
	if err := m.Stop(id); err != nil {
		return err
	}
	m.mu.Lock()
	closeTerminal := t.closeTerminal()
	m.mu.Unlock()
	closeTerminal()
	t.op.Lock()
	defer t.op.Unlock()
	if exists {
		for _, ref := range strings.Fields(tree.line("for-each-ref", "--format=%(refname)", refRoot+id)) {
			_, _ = tree.git("update-ref", "-d", ref)
		}
		if worktree {
			// Run from the main checkout: a worktree cannot remove itself
			// on every platform. The branch and its commits stay.
			main := repo{filepath.Dir(tree.line("rev-parse", "--path-format=absolute", "--git-common-dir")), m.env}
			if _, err := main.git("worktree", "remove", "--force", tree.dir); err != nil {
				return err
			}
		}
	}
	m.mu.Lock()
	delete(m.threads, id)
	m.dirty[document{"thread", "", id}] = true
	for key := range m.dirty {
		if key.parent == id {
			delete(m.dirty, key) // Deleted with the thread.
		}
	}
	m.publish("", map[string]any{"type": "threadDeleted", "id": id})
	m.mu.Unlock()
	return m.flush()
}

// idleItem finds a user message to rewind to or fork from. The caller holds
// mu.
func (m *Manager) idleItem(t *thread, itemID string) (int, error) {
	if t.Status != StatusIdle {
		return 0, fail("stop the agent first")
	}
	index := slices.IndexFunc(t.items, func(item *Item) bool { return item.ID == itemID })
	if index < 0 || t.items[index].Kind != "user" || t.items[index].Steered {
		return 0, fail("choose a message that started a turn")
	}
	return index, nil
}

// cutAt makes the thread's next session continue from before items[index].
func (m *Manager) cutAt(t *thread, items []*Item, index int) {
	kind, err := m.harness(t.Harness)
	cut := ""
	if err == nil && kind.cut != nil && t.Native != "" {
		cut = kind.cut(items, index)
	}
	if cut == "" {
		m.newSession(t, index > 0)
		return
	}
	t.Fork, t.ResumeAt, t.Head, t.Handoff = true, cut, items[index].Head, false
}

// Rewind removes a user message and all that followed, and returns the
// message for editing. With files it also restores the files to how they were
// when that turn began.
func (m *Manager) Rewind(id, itemID string, files bool) (Message, error) {
	m.mu.Lock()
	t, err := m.find(id)
	m.mu.Unlock()
	if err != nil {
		return Message{}, err
	}
	t.op.Lock()
	defer t.op.Unlock()
	m.mu.Lock()
	index, err := m.idleItem(t, itemID)
	if err != nil {
		m.mu.Unlock()
		return Message{}, err
	}
	item := t.items[index]
	busy := false
	for _, other := range m.threads {
		busy = busy || other != t && other.Cwd == t.Cwd && other.Status != StatusIdle
	}
	cwd := t.Cwd
	m.mu.Unlock()
	if files {
		if busy {
			return Message{}, fail("another agent is working in this folder; stop it before restoring files")
		}
		top, ok := repo{cwd, m.env}.top()
		start := checkpoint(id, item.Turn, "start")
		if !ok || !top.has(start) {
			return Message{}, errNoCheckpoint
		}
		if err := top.restore(start, refRoot+t.ID+"/undo"); err != nil {
			return Message{}, err
		}
	}
	m.mu.Lock()
	left := m.detach(t)
	m.cutAt(t, t.items, index)
	for _, removed := range t.items[index:] {
		delete(t.byID, removed.ID)
		m.dirty[document{"item", t.ID, removed.ID}] = true
	}
	t.items = slices.Clone(t.items[:index])
	t.Turn, t.capture, t.Error, t.Todos = item.Turn-1, 0, "", []Todo{}
	m.touch(t)
	m.publish(t.ID, map[string]any{"type": "items", "items": t.itemViews()})
	m.mu.Unlock()
	left.end()
	return Message{Text: item.Text, Files: item.Files}, m.flush()
}

// ForkThread copies a thread, up to before a user message if one is given.
// Both threads work in the same folder.
func (m *Manager) ForkThread(id, itemID string) (Thread, error) {
	m.mu.Lock()
	source, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return Thread{}, err
	}
	index := len(source.items)
	if itemID != "" {
		index, err = m.idleItem(source, itemID)
	} else if source.Status != StatusIdle {
		err = fail("stop the agent first")
	}
	if err != nil {
		m.mu.Unlock()
		return Thread{}, err
	}
	now := time.Now().UTC()
	fork := &thread{Thread: source.Thread, loaded: true, byID: map[string]*Item{}}
	fork.ID, fork.Title, fork.CreatedAt = rand.Text(), strings.TrimSpace(source.Title+" (fork)"), now
	fork.Queue, fork.Paused, fork.Error, fork.PullRequest = []Message{}, false, "", ""
	fork.Pinned, fork.Settled, fork.Archived, fork.SnoozedUntil = false, false, false, nil
	for _, item := range source.items[:index] {
		copied := *item
		fork.items = append(fork.items, &copied)
		fork.byID[copied.ID] = &copied
		m.dirty[document{"item", fork.ID, copied.ID}] = true
	}
	m.threads[fork.ID] = fork
	kind, _ := m.harness(fork.Harness)
	switch {
	case itemID != "":
		fork.Turn, fork.Todos = source.items[index].Turn-1, []Todo{}
		// The cut is looked up in the source, which still has the message.
		items := append(slices.Clone(fork.items), source.items[index])
		m.cutAt(fork, items, index)
	case fork.Native != "" && kind.cut != nil:
		// A session that is itself waiting to be cut keeps its cut.
		fork.Fork = true
	default:
		m.newSession(fork, index > 0)
	}
	m.touch(fork)
	created := fork.view()
	m.mu.Unlock()
	return created, m.flush()
}

// Match is a thread found by its transcript.
type Match struct {
	ThreadID string `json:"threadId"`
	Snippet  string `json:"snippet"`
}

// Search finds threads whose title or messages contain query.
// ponytail: reads every transcript; index titles and messages if searches
// become slow, which encryption at rest makes a design decision.
func (m *Manager) Search(ctx context.Context, query string) ([]Match, error) {
	matches := []Match{}
	if query = strings.ToLower(strings.TrimSpace(query)); query == "" {
		return matches, nil
	}
	m.mu.Lock()
	threads := m.threadList()
	m.mu.Unlock()
	for _, t := range threads {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if strings.Contains(strings.ToLower(t.Title), query) {
			matches = append(matches, Match{ThreadID: t.ID, Snippet: t.Title})
			continue
		}
		found := false
		if err := load(m.store, "item", t.ID, func(item *Item) {
			if found || item.Kind != "user" && item.Kind != "assistant" {
				return
			}
			for _, line := range strings.Split(item.Text, "\n") {
				if strings.Contains(strings.ToLower(line), query) {
					if runes := []rune(line); len(runes) > 160 {
						line = string(runes[:160]) + "…"
					}
					matches, found = append(matches, Match{ThreadID: t.ID, Snippet: strings.TrimSpace(line)}), true
					return
				}
			}
		}); err != nil {
			return nil, err
		}
	}
	return matches, nil
}

func (m *Manager) tree(id string) (Thread, repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.threads[id]
	if t == nil {
		return Thread{}, repo{}, errNoThread
	}
	return t.Thread, repo{t.Cwd, m.env}, nil
}

// Files lists paths in the thread's folder that contain query.
func (m *Manager) Files(id, query string) ([]string, error) {
	_, tree, err := m.tree(id)
	if err != nil {
		return nil, err
	}
	return mentions(tree, query)
}

// ProjectFiles is Files for a thread that does not exist yet.
func (m *Manager) ProjectFiles(projectID, query string) ([]string, error) {
	project, err := m.project(projectID)
	if err != nil {
		return nil, err
	}
	return mentions(repo{project.Path, m.env}, query)
}

func mentions(tree repo, query string) ([]string, error) {
	if _, ok := tree.top(); !ok {
		return []string{}, nil // ponytail: mentions complete only in Git repositories.
	}
	return tree.files(query, 50)
}

// Status describes the thread's working tree.
func (m *Manager) Status(id string) (GitStatus, error) {
	_, tree, err := m.tree(id)
	if err != nil {
		return GitStatus{}, err
	}
	return tree.status()
}

// Changes returns what one turn changed or, for turn 0, what is uncommitted.
// With branch it is everything since the thread's worktree was created.
func (m *Manager) Changes(id string, turn int, branch bool) (Diff, error) {
	t, tree, err := m.tree(id)
	if err != nil {
		return Diff{}, err
	}
	top, ok := tree.top()
	if !ok {
		return Diff{}, fail("this thread's folder is not a Git repository")
	}
	if turn > 0 {
		start, end := checkpoint(id, turn, "start"), checkpoint(id, turn, "end")
		if !top.has(start) || !top.has(end) {
			return Diff{}, errNoCheckpoint
		}
		return top.diff(start, end)
	}
	if branch && t.Base != "" {
		return top.uncommitted(top.line("merge-base", t.Base, "HEAD"))
	}
	return top.uncommitted("HEAD")
}

// GitAction is a change to the thread's repository that the user asked for.
type GitAction struct {
	// Action is branch, switch, commit, push or pull-request.
	Action string `json:"action"`
	Branch string `json:"branch"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Draft  bool   `json:"draft"`
}

// Git runs an action and returns the resulting status.
func (m *Manager) Git(id string, action GitAction) (GitStatus, error) {
	t, tree, err := m.tree(id)
	if err != nil {
		return GitStatus{}, err
	}
	top, ok := tree.top()
	if !ok {
		return GitStatus{}, fail("this thread's folder is not a Git repository")
	}
	network := func(name string, arguments ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
		defer cancel()
		return run(ctx, top.dir, m.env, name, arguments...)
	}
	push := func() error {
		if top.line("symbolic-ref", "--short", "--quiet", "HEAD") == "" {
			return fail("create a branch first")
		}
		remote := firstNonEmpty(top.line("config", "--get", "branch."+top.line("symbolic-ref", "--short", "HEAD")+".remote"), "origin")
		_, err := network("git", "push", "--set-upstream", remote, "HEAD")
		return err
	}
	switch action.Action {
	case "branch", "switch":
		if err = top.checkBranch(action.Branch); err != nil {
			return GitStatus{}, err
		}
		if action.Action == "branch" {
			_, err = top.git("switch", "--create", action.Branch)
		} else {
			_, err = top.git("switch", action.Branch)
		}
	case "commit":
		if strings.TrimSpace(action.Title) == "" {
			return GitStatus{}, fail("the commit needs a message")
		}
		if _, err = top.git("add", "--all"); err == nil {
			_, err = top.git("commit", "--message", strings.TrimSpace(action.Title+"\n\n"+action.Body))
		}
	case "push":
		err = push()
	case "pull-request":
		if strings.TrimSpace(action.Title) == "" {
			return GitStatus{}, fail("the pull request needs a title")
		}
		if err = push(); err != nil {
			break
		}
		arguments := []string{"pr", "create", "--title", action.Title, "--body", withIssues(action.Body, t.Issues)}
		if action.Draft {
			arguments = append(arguments, "--draft")
		}
		var output string
		if output, err = network("gh", arguments...); err == nil {
			m.setPullRequest(id, output)
		}
	default:
		err = fail("unknown Git action")
	}
	if err != nil {
		return GitStatus{}, err
	}
	m.mu.Lock()
	if t := m.threads[id]; t != nil && t.Worktree {
		t.Branch = top.line("symbolic-ref", "--short", "--quiet", "HEAD")
		m.touch(t)
	}
	m.mu.Unlock()
	return tree.status()
}

// setPullRequest keeps the URL that gh prints last.
func (m *Manager) setPullRequest(id, output string) {
	fields := strings.Fields(output)
	if len(fields) == 0 || !strings.HasPrefix(fields[len(fields)-1], "https://") {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.threads[id]; t != nil {
		t.PullRequest = fields[len(fields)-1]
		m.touch(t)
	}
}
