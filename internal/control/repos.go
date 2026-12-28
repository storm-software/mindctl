package control

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// maxChildren is how many entries of a folder are looked at for
// repositories. A larger folder is not a project of several repositories.
const maxChildren = 4096

// children names the repositories directly inside a folder, including those
// that the folder's .gitignore ignores. It does not follow links.
func children(path string) []string {
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) > maxChildren {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(path, entry.Name(), ".git")); err == nil {
			names = append(names, entry.Name())
		}
	}
	return names
}

// rescan looks again for the repositories of a project that is not one
// itself, so that a repository cloned since then is found.
func (m *Manager) rescan(project Project) Project {
	if project.Git {
		return project
	}
	names := children(project.Path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if stored := m.projects[project.ID]; stored != nil && !slices.Equal(stored.Repos, names) {
		stored.Repos = names
		m.touchProject(stored)
		return *stored
	}
	return project
}

// members returns the repositories of the project that a thread asked for,
// which is all of them when it names none.
func members(project Project, chosen []string) ([]string, error) {
	if len(chosen) == 0 {
		return project.Repos, nil
	}
	for _, name := range chosen {
		if !slices.Contains(project.Repos, name) {
			return nil, fail("the project has no repository called " + name)
		}
	}
	// In the project's order, and each once.
	return slices.DeleteFunc(slices.Clone(project.Repos), func(name string) bool { return !slices.Contains(chosen, name) }), nil
}

// addWorktrees gives the thread a folder of its own with a worktree of each
// chosen repository, all on the same new branch. What else the project's
// folder holds is linked there, so that it stays shared.
func (m *Manager) addWorktrees(t *thread, project Project, request NewThread, names []string) error {
	short := strings.ToLower(t.ID[:8])
	branch := firstNonEmpty(request.Branch, "mindctl/"+short)
	dir := filepath.Join(m.dir, "worktrees", filepath.Base(project.Path)+"-"+short)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var made []Repo
	for _, name := range names {
		source := repo{filepath.Join(project.Path, name), m.env}
		base, err := m.worktree(source, filepath.Join(dir, name), branch, request.Bases[name])
		if err != nil {
			for _, done := range made {
				main := repo{filepath.Join(project.Path, done.Name), m.env}
				_, _ = main.git("worktree", "remove", "--force", done.Dir)
				_, _ = main.git("branch", "--delete", "--force", branch)
			}
			_ = os.RemoveAll(dir)
			return fail(name + ": " + err.Error() + "; if the branch exists there, choose another name")
		}
		made = append(made, Repo{Name: name, Dir: filepath.Join(dir, name), Branch: branch, Base: base})
	}
	entries, _ := os.ReadDir(project.Path)
	for _, entry := range entries {
		if !slices.Contains(project.Repos, entry.Name()) {
			// Best effort: a system without links has the repositories only.
			_ = os.Symlink(filepath.Join(project.Path, entry.Name()), filepath.Join(dir, entry.Name()))
		}
	}
	t.Cwd, t.Worktree, t.Branch, t.Repos = dir, true, branch, made
	return nil
}

// checkout is a repository that a thread works in. The one repository of an
// ordinary thread has no name.
type checkout struct {
	repo
	name, base string
}

// checkouts returns the thread and the repositories it works in: those it
// works across or, failing that, the one its folder is in.
func (m *Manager) checkouts(id string) (Thread, []checkout, error) {
	m.mu.Lock()
	t := m.threads[id]
	if t == nil {
		m.mu.Unlock()
		return Thread{}, nil, errNoThread
	}
	copied := t.Thread
	m.mu.Unlock()
	if copied.Cwd == "" {
		return Thread{}, nil, errNoFolder
	}
	return copied, m.checkoutsOf(copied), nil
}

// checkoutsOf is checkouts of a thread that was copied under mu. It runs
// git, so its caller does not hold mu.
func (m *Manager) checkoutsOf(t Thread) []checkout {
	var found []checkout
	for _, member := range t.Repos {
		found = append(found, checkout{repo{member.Dir, m.env}, member.Name, member.Base})
	}
	if len(t.Repos) == 0 && t.Cwd != "" {
		if top, ok := (repo{t.Cwd, m.env}).top(); ok {
			found = append(found, checkout{top, "", t.Base})
		}
	}
	return found
}
