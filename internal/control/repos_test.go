package control

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A project that is a folder of repositories: a thread works across them,
// each in a worktree of its own on the same branch.
func TestThreadAcrossRepositories(t *testing.T) {
	fakeOnPath(t)
	m, err := New(Options{Store: testStore(t), Dir: t.TempDir(), Environ: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	parent := t.TempDir()
	for _, name := range []string{"api", "web"} {
		if err := os.Rename(testRepository(t), filepath.Join(parent, name)); err != nil {
			t.Fatal(err)
		}
	}
	notes := filepath.Join(parent, "notes.txt")
	if err := os.WriteFile(notes, []byte("shared\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	project, err := m.AddProject(parent, "")
	if err != nil || project.Git || !slices.Equal(project.Repos, []string{"api", "web"}) {
		t.Fatalf("the project: %+v %v", project, err)
	}
	settings := Settings{Harness: "claude", Permission: AutoEdit}
	worktrees := func(name string) int {
		return len(strings.Split(strings.TrimSpace(git(t, filepath.Join(parent, name), "worktree", "list")), "\n"))
	}

	if _, err := m.CreateThread(NewThread{ProjectID: project.ID, Settings: settings, Worktree: true, Members: []string{"nope"}}); err == nil {
		t.Fatal("started a thread in a repository that the project does not have")
	}
	// A branch that one repository has already: none of them keeps a worktree.
	git(t, filepath.Join(parent, "web"), "branch", "taken")
	if _, err := m.CreateThread(NewThread{ProjectID: project.ID, Settings: settings, Worktree: true, Branch: "taken"}); err == nil || !strings.Contains(err.Error(), "web") {
		t.Fatalf("a taken branch: %v", err)
	}
	if worktrees("api") != 1 || strings.Contains(git(t, filepath.Join(parent, "api"), "branch"), "taken") {
		t.Fatalf("the failed thread left a worktree or a branch behind: %q %q", git(t, filepath.Join(parent, "api"), "worktree", "list"), git(t, filepath.Join(parent, "api"), "branch"))
	}

	thread, err := m.CreateThread(NewThread{ProjectID: project.ID, Settings: settings, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(thread.Repos) != 2 || thread.Repos[0].Branch != thread.Branch || thread.Repos[1].Branch != thread.Branch ||
		thread.Repos[0].Dir != filepath.Join(thread.Cwd, "api") || thread.Repos[0].Base != "main" {
		t.Fatalf("the thread: %+v", thread)
	}
	// What the folder shares is linked, not copied.
	if target, err := os.Readlink(filepath.Join(thread.Cwd, "notes.txt")); err != nil || target != notes {
		t.Fatalf("the shared file: %q %v", target, err)
	}

	changed := filepath.Join(thread.Cwd, "api", "kept.txt")
	if err := os.WriteFile(changed, []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, err := m.Status(thread.ID)
	if err != nil || !status.Repository || status.Changed != 1 || status.Branch != thread.Branch {
		t.Fatalf("status: %+v %v", status, err)
	}
	diff, err := m.Changes(thread.ID, 0, false)
	if err != nil || len(diff.Files) != 1 || diff.Files[0].Path != "api/kept.txt" || !strings.Contains(diff.Patch, "+++ b/api/kept.txt") {
		t.Fatalf("changes: %+v %v", diff, err)
	}
	// A commit is made where there are changes, and only there.
	if status, err = m.Git(thread.ID, GitAction{Action: "commit", Title: "change it"}); err != nil || status.Changed != 0 {
		t.Fatalf("commit: %+v %v", status, err)
	}
	if got := git(t, filepath.Join(thread.Cwd, "api"), "log", "-1", "--format=%s"); strings.TrimSpace(got) != "change it" {
		t.Fatalf("api's last commit is %q", got)
	}
	if got := git(t, filepath.Join(thread.Cwd, "web"), "log", "-1", "--format=%s"); strings.TrimSpace(got) != "first" {
		t.Fatalf("web's last commit is %q", got)
	}
	if _, err := m.Git(thread.ID, GitAction{Action: "commit", Title: "again"}); err == nil {
		t.Fatal("committed nothing")
	}
	if diff, err = m.Changes(thread.ID, 0, true); err != nil || len(diff.Files) != 1 {
		t.Fatalf("the branch's changes: %+v %v", diff, err)
	}

	// A rewind restores every repository.
	send(t, m, thread.ID, "hello")
	_, items := eventually(t, m, thread.ID, "the turn", turns(1))
	for _, name := range []string{"api", "web"} {
		if err := os.WriteFile(filepath.Join(thread.Cwd, name, "new.txt"), []byte("new\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Rewind(thread.ID, items[0].ID, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"api", "web"} {
		if _, err := os.Stat(filepath.Join(thread.Cwd, name, "new.txt")); err == nil {
			t.Fatalf("%s kept a file from after the checkpoint", name)
		}
	}
	if content, _ := os.ReadFile(changed); string(content) != "changed\n" {
		t.Fatalf("the rewind lost a commit: %q", content)
	}

	// Deleting it removes the worktrees and the links, not what they point to.
	if err := m.DeleteThread(thread.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(thread.Cwd); err == nil {
		t.Fatal("the thread's folder is still there")
	}
	if worktrees("api") != 1 || worktrees("web") != 1 {
		t.Fatal("a worktree is still registered")
	}
	if content, _ := os.ReadFile(notes); string(content) != "shared\n" {
		t.Fatalf("the shared file: %q", content)
	}

	// Someone at a terminal picks repositories, and a worker gets its
	// parent's, each on a branch that starts at the parent's.
	started, err := m.StartWorker("", NewWorker{Prompt: "hello", Project: parent, Members: []string{"api"}})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, m, started.ID, "the thread", turns(1))
	worker, err := m.StartWorker(started.ID, NewWorker{Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, m, worker.ID, "the worker", turns(1))
	m.mu.Lock()
	of, its := m.threads[started.ID].Repos, m.threads[worker.ID].Repos
	m.mu.Unlock()
	if len(of) != 1 || len(its) != 1 || its[0].Name != "api" || its[0].Base != of[0].Branch || its[0].Dir == of[0].Dir {
		t.Fatalf("the worker's repositories: %+v of %+v", its, of)
	}

	// Without worktrees a thread works in the repositories themselves.
	direct, err := m.CreateThread(NewThread{ProjectID: project.ID, Settings: settings, Members: []string{"web"}})
	if err != nil || direct.Cwd != parent || len(direct.Repos) != 1 || direct.Repos[0].Dir != filepath.Join(parent, "web") {
		t.Fatalf("the direct thread: %+v %v", direct, err)
	}
}
