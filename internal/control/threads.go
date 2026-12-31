package control

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"regexp"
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

// A repository to clone: a URL, or the user@host:path form of SSH.
var gitURL = regexp.MustCompile(`^(?:(?:https?|ssh|git)://|[\w.-]+@[\w.-]+:)[^\s]+$`)

// clone fetches a repository into mindctl's own folder and returns where it
// is. A repository that was cloned before is used as it is.
func (m *Manager) clone(url string) (string, error) {
	name := strings.TrimSuffix(filepath.Base(strings.TrimRight(url, "/")), ".git")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) {
		return "", fail("that URL does not name a repository")
	}
	dir := filepath.Join(m.dir, "repos", name)
	if _, err := os.Stat(dir); err == nil {
		if (repo{dir, m.env}).line("remote", "get-url", "origin") == url {
			return dir, nil
		}
		return "", fail("another repository called " + name + " was cloned already; add this one as a folder")
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	if _, err := run(ctx, m.dir, m.env, "git", "clone", "--", url, dir); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// AddProject registers a folder, or returns the project it already is. A Git
// URL is cloned first, with the Git login of this machine.
func (m *Manager) AddProject(path, name string) (Project, error) {
	if path = strings.TrimSpace(path); gitURL.MatchString(path) {
		cloned, err := m.clone(path)
		if err != nil {
			return Project{}, err
		}
		path = cloned
	}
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
	if !git {
		project.Repos = children(path)
	}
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
	m.dropAutomations(id)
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
// For a project of several repositories it is those of the one named, and
// asking looks for new repositories.
func (m *Manager) Branches(projectID, name string) ([]string, error) {
	project, err := m.project(projectID)
	if err != nil {
		return nil, err
	}
	project = m.rescan(project)
	if name == "" {
		return repo{project.Path, m.env}.branches(), nil
	}
	if !slices.Contains(project.Repos, name) {
		return nil, fail("the project has no repository called " + name)
	}
	return repo{filepath.Join(project.Path, name), m.env}.branches(), nil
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
	// Members names the repositories to work in, of a project that has
	// several. Without any it is all of them. Bases gives a base for some.
	Members []string          `json:"members"`
	Bases   map[string]string `json:"bases"`
	// Parent is the thread that starts this one as a worker.
	Parent string `json:"-"`
	// Account binds the thread to one.
	Account *AccountRef `json:"-"`
}

// CreateThread adds an empty thread. Its agent starts with the first message.
func (m *Manager) CreateThread(request NewThread) (Thread, error) {
	if err := m.checkSettings(request.Settings); err != nil {
		return Thread{}, err
	}
	if request.Account != nil {
		if err := m.canUse(request.Settings, *request.Account); err != nil {
			return Thread{}, err
		}
	}
	project, err := m.project(request.ProjectID)
	if err != nil {
		return Thread{}, err
	}
	now := time.Now().UTC()
	t := &thread{loaded: true, byID: map[string]*Item{}, Thread: Thread{
		ID: rand.Text(), ProjectID: project.ID, Parent: request.Parent, Account: request.Account, Settings: request.Settings, Cwd: project.Path, Status: StatusIdle,
		Queue: []Message{}, Requests: []Request{}, Todos: []Todo{}, CreatedAt: now, UpdatedAt: now,
	}}
	project = m.rescan(project)
	names, err := members(project, request.Members)
	if err != nil {
		return Thread{}, err
	}
	switch {
	case request.Worktree && len(names) > 0:
		err = m.addWorktrees(t, project, request, names)
	case request.Worktree:
		err = m.addWorktree(t, project, request)
	default:
		// Without worktrees it works in the repositories themselves.
		for _, name := range names {
			t.Repos = append(t.Repos, Repo{Name: name, Dir: filepath.Join(project.Path, name)})
		}
	}
	if err != nil {
		return Thread{}, err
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
	short := strings.ToLower(t.ID[:8])
	branch := firstNonEmpty(request.Branch, "mindctl/"+short)
	dir := filepath.Join(m.dir, "worktrees", filepath.Base(top.dir)+"-"+short)
	base, err := m.worktree(top, dir, branch, request.Base)
	if err != nil {
		return err
	}
	// A project may be a folder inside its repository.
	t.Cwd = filepath.Join(dir, filepath.FromSlash(source.line("rev-parse", "--show-prefix")))
	t.Worktree, t.Branch, t.Base = true, branch, base
	return nil
}

// worktree checks a new branch of the repository out in dir, from base or
// from the branch that is checked out, and returns what it started from.
func (m *Manager) worktree(source repo, dir, branch, base string) (string, error) {
	top, ok := source.top()
	if !ok {
		return "", fail("a worktree needs a Git repository")
	}
	base = firstNonEmpty(base, top.line("symbolic-ref", "--short", "--quiet", "HEAD"), "HEAD")
	if strings.HasPrefix(base, "-") || !top.has(base+"^{commit}") {
		return "", fail("there is no commit at " + base + " to start from")
	}
	if err := top.checkBranch(branch); err != nil {
		return "", err
	}
	if _, err := top.git("worktree", "add", "-b", branch, dir, base); err != nil {
		return "", err
	}
	if err := m.prepare(top, dir); err != nil {
		_, _ = top.git("worktree", "remove", "--force", dir)
		_, _ = top.git("branch", "--delete", "--force", branch)
		return "", err
	}
	return base, nil
}

// prepare gives a new worktree what Git does not carry. It copies the files
// that the repository's .worktreeinclude names, one path or pattern a line,
// such as .env. Then it runs .mindctl/worktree-setup, if the worktree has
// one, to install dependencies and the like.
func (m *Manager) prepare(top repo, dir string) error {
	list, _ := os.ReadFile(filepath.Join(top.dir, ".worktreeinclude"))
	for line := range strings.Lines(string(list)) {
		pattern := strings.TrimSpace(line)
		if pattern == "" || strings.HasPrefix(pattern, "#") || !filepath.IsLocal(pattern) {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(top.dir, pattern))
		for _, match := range matches {
			relative, err := filepath.Rel(top.dir, match)
			if err != nil {
				continue
			}
			target := filepath.Join(dir, relative)
			info, err := os.Lstat(match)
			if _, exists := os.Lstat(target); err != nil || exists == nil {
				continue // Git has it already.
			}
			switch {
			case info.IsDir():
				err = os.CopyFS(target, os.DirFS(match))
			case info.Mode().IsRegular():
				var body []byte
				if body, err = os.ReadFile(match); err == nil {
					if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
						err = os.WriteFile(target, body, info.Mode().Perm())
					}
				}
			}
			if err != nil {
				return fail("copy " + relative + " to the worktree: " + err.Error())
			}
		}
	}
	script := filepath.Join(dir, ".mindctl", "worktree-setup")
	if _, err := os.Stat(script); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	_, err := run(ctx, dir, m.env, "sh", script)
	return err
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
		if err := m.owned(id); err != nil {
			return err
		}
		if err := m.checkSettings(*changes.Settings); err != nil {
			return err
		}
		m.mu.Lock()
		t := m.threads[id]
		var account *AccountRef
		if t != nil {
			account = t.Account // Set once, when the thread is created.
		}
		m.mu.Unlock()
		if account != nil {
			if err := m.canUse(*changes.Settings, *account); err != nil {
				return err
			}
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
		if t.tty != nil {
			m.mu.Unlock()
			return errTTYOpen
		}
		if settings.Harness != t.Harness {
			if t.Status != StatusIdle {
				m.mu.Unlock()
				return fail("stop the agent before changing the harness")
			}
			left = m.detach(t)
			m.newSession(t, len(t.items) > 0)
		}
		if settings.Model != t.Model { // Each model has a cache of its own.
			t.Usage.CacheExpiresAt, t.Usage.RewarmUSD = nil, 0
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
	cwd, worktree, copied, several := t.Cwd, t.Worktree && !shared, t.Thread, len(t.Repos) > 0
	m.mu.Unlock()
	trees := m.checkoutsOf(copied)
	if worktree && !force {
		for _, tree := range trees {
			status, err := tree.status()
			if err != nil {
				return err
			}
			if status.Changed > 0 {
				return fail("the thread's worktree has uncommitted changes")
			}
		}
	}
	if err := m.halt(id); err != nil {
		return err
	}
	m.mu.Lock()
	closeTerminal := t.closeTerminal()
	m.mu.Unlock()
	closeTerminal()
	t.op.Lock()
	defer t.op.Unlock()
	// One may have opened since the agent was stopped.
	m.mu.Lock()
	opened := t.tty
	m.mu.Unlock()
	opened.end()
	for _, tree := range trees {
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
	if worktree && several && filepath.Dir(cwd) == filepath.Join(m.dir, "worktrees") {
		// What is left are the links to what the project's folder shares.
		// RemoveAll removes a link and not what it points to.
		if err := os.RemoveAll(cwd); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.forgetThread(t)
	m.mu.Unlock()
	return m.flush()
}

// idleItem finds a user message to rewind to or fork from. The caller holds
// mu.
func (m *Manager) idleItem(t *thread, itemID string) (int, error) {
	if t.tty != nil {
		return 0, errTTYOpen
	}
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
	if err := m.owned(id); err != nil {
		return Message{}, err
	}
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
	copied := t.Thread
	m.mu.Unlock()
	trees := m.checkoutsOf(copied)
	if files {
		if busy {
			return Message{}, fail("another agent is working in this folder; stop it before restoring files")
		}
		// All or none: repositories at different turns would not fit.
		start := checkpoint(id, item.Turn, "start")
		for _, top := range trees {
			if !top.has(start) {
				return Message{}, errNoCheckpoint
			}
		}
		if len(trees) == 0 {
			return Message{}, errNoCheckpoint
		}
		for _, top := range trees {
			if err := top.restore(start, refRoot+t.ID+"/undo"); err != nil {
				return Message{}, err
			}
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

// Retry has the agent answer a user message again, with another text if one is
// given. What followed the message is removed, and the files stay as they are.
func (m *Manager) Retry(id, itemID string, text *string) error {
	if text != nil { // Checked first: a rewind cannot be undone.
		if err := checkMessage(Message{Text: *text}); err != nil {
			return err
		}
	}
	message, err := m.Rewind(id, itemID, false)
	if err != nil {
		return err
	}
	if text != nil {
		message.Text = *text
	}
	message.ID = rand.Text()
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	t.Archived, t.Settled, t.SnoozedUntil = false, false, nil
	// Before the messages that wait for this one's turn to end.
	t.Queue, t.Paused = append([]Message{message}, t.Queue...), false
	m.touch(t)
	m.mu.Unlock()
	m.background(func() { m.advance(t) })
	return m.flush()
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
	routed := source.Source == SourceRouter
	switch _, unknown := m.harness(source.Harness); {
	case routed && source.Cwd == "":
		err = errNoFolder
	case routed && unknown != nil:
		err = fail("no agent here can continue this conversation")
	case source.tty != nil:
		err = errTTYOpen
	case itemID != "":
		index, err = m.idleItem(source, itemID)
	case source.Status != StatusIdle && !routed: // A copy does not disturb the other program.
		err = fail("stop the agent first")
	}
	if err != nil {
		m.mu.Unlock()
		return Thread{}, err
	}
	now := time.Now().UTC()
	fork := &thread{Thread: source.Thread, loaded: true, byID: map[string]*Item{}}
	fork.ID, fork.Title, fork.CreatedAt = rand.Text(), strings.TrimSpace(source.Title+" (fork)"), now
	fork.Queue, fork.Paused, fork.Error, fork.PullRequest, fork.Pull = []Message{}, false, "", "", nil
	fork.Repos = slices.Clone(source.Repos)
	for index := range fork.Repos {
		fork.Repos[index].PullRequest, fork.Repos[index].Pull = "", nil
	}
	fork.Pinned, fork.Settled, fork.Archived, fork.SnoozedUntil = false, false, false, nil
	fork.Source, fork.Session, fork.Status = "", "", StatusIdle
	for _, item := range source.items[:index] {
		copied := *item
		if copied.Status == itemRunning {
			copied.Status = itemDone
		}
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
	if t.Cwd == "" {
		return Thread{}, repo{}, errNoFolder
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

// Status describes the thread's working tree. For a thread that works across
// repositories it adds them up.
func (m *Manager) Status(id string) (GitStatus, error) {
	t, trees, err := m.checkouts(id)
	if err != nil {
		return GitStatus{}, err
	}
	if len(t.Repos) == 0 {
		return repo{t.Cwd, m.env}.status()
	}
	total := GitStatus{Repository: true, Branches: []string{}}
	for index, tree := range trees {
		status, err := tree.status()
		if err != nil {
			return GitStatus{}, fail(tree.name + ": " + err.Error())
		}
		if index == 0 {
			total.Branch, total.Branches = status.Branch, status.Branches
		}
		total.Changed += status.Changed
		total.Ahead += status.Ahead
		total.Behind += status.Behind
		total.Upstream = firstNonEmpty(total.Upstream, status.Upstream)
		total.Remote = total.Remote || status.Remote
		total.PullRequest = total.PullRequest || status.PullRequest
	}
	return total, nil
}

// Changes returns what one turn changed or, for turn 0, what is uncommitted.
// With branch it is everything since the thread's worktree was created. The
// paths of a thread that works across repositories start with the
// repository's name.
func (m *Manager) Changes(id string, turn int, branch bool) (Diff, error) {
	_, trees, err := m.checkouts(id)
	if err != nil {
		return Diff{}, err
	}
	if len(trees) == 0 {
		return Diff{}, fail("this thread's folder is not a Git repository")
	}
	total, found := Diff{Files: []ChangedFile{}}, false
	for _, tree := range trees {
		var diff Diff
		start, end := checkpoint(id, turn, "start"), checkpoint(id, turn, "end")
		switch {
		case turn > 0 && (!tree.has(start) || !tree.has(end)):
			continue // This repository has no checkpoint of the turn.
		case turn > 0:
			diff, err = tree.diffIn(tree.name, start, end)
		case branch && tree.base != "":
			diff, err = tree.uncommittedIn(tree.name, tree.line("merge-base", tree.base, "HEAD"))
		default:
			diff, err = tree.uncommittedIn(tree.name, "HEAD")
		}
		if err != nil {
			return Diff{}, err
		}
		found = true
		total.Files = append(total.Files, diff.Files...)
		total.Patch += diff.Patch
		total.Truncated = total.Truncated || diff.Truncated
	}
	if !found {
		return Diff{}, errNoCheckpoint
	}
	if len(total.Patch) > maxDiff {
		total.Patch, total.Truncated = strings.ToValidUTF8(total.Patch[:maxDiff], ""), true
	}
	return total, nil
}

// GitAction is a change to the thread's repository that the user asked for.
type GitAction struct {
	// Action is branch, switch, commit, push or pull-request.
	Action string `json:"action"`
	Branch string `json:"branch"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Draft  bool   `json:"draft"`
	// Repo names one repository of a thread that works across several.
	Repo string `json:"repo"`
}

// Git runs an action and returns the resulting status. In a thread that
// works across repositories it acts on the one that Repo names or, without
// a name, on each that the action applies to: a commit on those with
// changes, a push or a pull request on those with commits of the thread.
func (m *Manager) Git(id string, action GitAction) (GitStatus, error) {
	if err := m.owned(id); err != nil {
		return GitStatus{}, err
	}
	t, trees, err := m.checkouts(id)
	if err != nil {
		return GitStatus{}, err
	}
	if action.Repo != "" {
		trees = slices.DeleteFunc(trees, func(tree checkout) bool { return tree.name != action.Repo })
		if len(trees) == 0 {
			return GitStatus{}, fail("the thread has no repository called " + action.Repo)
		}
	}
	if len(trees) == 0 {
		return GitStatus{}, fail("this thread's folder is not a Git repository")
	}
	done := 0
	for _, tree := range trees {
		if len(trees) > 1 {
			status, err := tree.status()
			if err != nil {
				return GitStatus{}, fail(tree.name + ": " + err.Error())
			}
			pulled := false
			for _, member := range t.Repos {
				pulled = pulled || member.Name == tree.name && member.PullRequest != ""
			}
			switch action.Action {
			case "commit":
				if status.Changed == 0 {
					continue
				}
			case "push":
				if status.Ahead == 0 {
					continue
				}
			case "pull-request":
				// Its own commits: those since the base, or those no remote has.
				own := status.Ahead > 0
				if tree.base != "" {
					own = tree.line("rev-list", "--count", tree.base+"..HEAD") != "0"
				}
				if !own || pulled {
					continue
				}
			}
		}
		if err := m.gitIn(id, t, tree, action); err != nil {
			if tree.name != "" {
				return GitStatus{}, fail(tree.name + ": " + err.Error())
			}
			return GitStatus{}, err
		}
		done++
	}
	if done == 0 {
		return GitStatus{}, fail("no repository of this thread has anything to " + strings.ReplaceAll(action.Action, "-", " "))
	}
	return m.Status(id)
}

func (m *Manager) gitIn(id string, t Thread, top checkout, action GitAction) (err error) {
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
			return err
		}
		if action.Action == "branch" {
			_, err = top.git("switch", "--create", action.Branch)
		} else {
			_, err = top.git("switch", action.Branch)
		}
	case "commit":
		if strings.TrimSpace(action.Title) == "" {
			return fail("the commit needs a message")
		}
		if _, err = top.git("add", "--all"); err == nil {
			_, err = top.git("commit", "--message", strings.TrimSpace(action.Title+"\n\n"+action.Body))
		}
	case "push":
		err = push()
	case "pull-request":
		if strings.TrimSpace(action.Title) == "" {
			return fail("the pull request needs a title")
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
			m.setPullRequest(id, top.name, output)
		}
	default:
		err = fail("unknown Git action")
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.threads[id]; t != nil && t.Worktree {
		branch := top.line("symbolic-ref", "--short", "--quiet", "HEAD")
		if index := slices.IndexFunc(t.Repos, func(member Repo) bool { return member.Name == top.name }); index >= 0 {
			t.Repos[index].Branch = branch
		}
		if top.name == "" || top.name == t.Repos[0].Name {
			t.Branch = branch
		}
		m.touch(t)
	}
	return nil
}

// setPullRequest keeps the URL that gh prints last.
func (m *Manager) setPullRequest(id, name, output string) {
	fields := strings.Fields(output)
	if len(fields) == 0 || !strings.HasPrefix(fields[len(fields)-1], "https://") {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.threads[id]
	if t == nil {
		return
	}
	if index := slices.IndexFunc(t.Repos, func(member Repo) bool { return member.Name == name }); index >= 0 {
		t.Repos[index].PullRequest = fields[len(fields)-1]
	} else {
		t.PullRequest = fields[len(fields)-1]
	}
	m.touch(t)
}
