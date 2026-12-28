package control

import (
	"os"
	"strings"
	"testing"
)

func TestWorkers(t *testing.T) {
	fakeOnPath(t)
	m, err := New(Options{Store: testStore(t), Dir: t.TempDir(), Environ: os.Environ(), Listen: ":8080"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	parent := newThread(t, m, testRepository(t), Settings{Harness: "claude", Permission: AutoEdit})
	other := newThread(t, m, testRepository(t), Settings{Harness: "claude", Permission: AutoEdit})

	// The agent is told how to reach the router, with a token of its own.
	send(t, m, parent.ID, "worker access")
	_, items := eventually(t, m, parent.ID, "the turn", turns(1))
	said := last(items, "assistant").Text
	token := said[strings.LastIndex(said, "=")+1:]
	if !strings.HasPrefix(said, "thread="+parent.ID+" url=http://127.0.0.1:8080 token=") || len(token) < 40 {
		t.Fatalf("the agent got %q", said)
	}
	if id, ok := m.AgentThread(token); !ok || id != parent.ID {
		t.Fatalf("the token belongs to %q, %v", id, ok)
	}
	for _, wrong := range []string{"", "nope", parent.ID} {
		if _, ok := m.AgentThread(wrong); ok {
			t.Fatalf("%q passed for a token", wrong)
		}
	}

	if _, err := m.StartWorker(parent.ID, NewWorker{Prompt: " "}); err == nil {
		t.Fatal("started a worker without a prompt")
	}
	worker, err := m.StartWorker(parent.ID, NewWorker{Prompt: "worker access", Name: "probe"})
	if err != nil {
		t.Fatal(err)
	}
	thread, items := eventually(t, m, worker.ID, "the worker's turn", turns(1))
	// It works on its own branch with the parent's permissions, and cannot
	// start workers itself.
	if thread.Parent != parent.ID || !thread.Worktree || !strings.HasPrefix(thread.Branch, "mindctl/") ||
		thread.Permission != AutoEdit || thread.Title != "probe" {
		t.Fatalf("the worker: %+v", thread)
	}
	if said := last(items, "assistant").Text; said != "thread= url= token=" {
		t.Fatalf("a worker got %q", said)
	}

	workers, err := m.Workers(parent.ID)
	if err != nil || len(workers) != 1 || workers[0].Status != StatusIdle || workers[0].Reply != "thread= url= token=" || workers[0].Branch != thread.Branch {
		t.Fatalf("workers: %+v %v", workers, err)
	}
	// Another thread's agent neither sees nor reaches it.
	if workers, _ := m.Workers(other.ID); len(workers) != 0 {
		t.Fatalf("another thread sees %+v", workers)
	}
	if _, err := m.Worker(other.ID, worker.ID); err == nil {
		t.Fatal("another thread read the worker")
	}
	if err := m.TellWorker(other.ID, worker.ID, "hello"); err == nil {
		t.Fatal("another thread wrote to the worker")
	}
	if err := m.TellWorker(parent.ID, parent.ID, "hello"); err == nil {
		t.Fatal("a thread wrote to itself as its worker")
	}
	// A message that cannot start yet, as while the last turn's files are
	// recorded, is work too: `thread wait` must not return the old reply.
	m.mu.Lock()
	busy := m.threads[worker.ID]
	m.mu.Unlock()
	busy.op.Lock()
	err = m.TellWorker(parent.ID, worker.ID, "hello")
	told, _ := m.Worker(parent.ID, worker.ID)
	m.mu.Lock()
	busy.Paused = true
	m.mu.Unlock()
	paused, _ := m.Worker(parent.ID, worker.ID)
	m.mu.Lock()
	busy.Paused = false
	m.mu.Unlock()
	busy.op.Unlock()
	if err != nil || told.Status != StatusRunning || paused.Status != StatusIdle {
		t.Fatalf("told %+v, paused %+v, %v", told, paused, err)
	}
	eventually(t, m, worker.ID, "the second turn", turns(2))

	// A worker on another agent keeps permissions that agent has.
	codex, err := m.StartWorker(parent.ID, NewWorker{Prompt: "hello", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if thread, _ := eventually(t, m, codex.ID, "the codex worker", turns(1)); thread.Harness != "codex" || thread.Permission != AutoEdit {
		t.Fatalf("the codex worker: %+v", thread.Settings)
	}
	if _, err := m.StartWorker(parent.ID, NewWorker{Prompt: "hello", Agent: "nope"}); err == nil {
		t.Fatal("started a worker on an unknown agent")
	}

	// The same task goes to another agent, on a branch of its own.
	raced, err := m.Race(worker.ID, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if thread, items := eventually(t, m, raced.ID, "the race", turns(1)); thread.Harness != "codex" || !thread.Worktree ||
		thread.Branch == worker.Branch || thread.Parent != "" || items[0].Text != "worker access" {
		t.Fatalf("the race: %+v %+v", thread, items[0])
	}
	if _, err := m.Race(other.ID, "codex"); err == nil {
		t.Fatal("raced a thread without a message")
	}

	// A deleted thread's token lets nobody in.
	if err := m.DeleteThread(parent.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.AgentThread(token); ok {
		t.Fatal("the token of a deleted thread still works")
	}
}

// Someone at a terminal starts a thread in a project by its name or path,
// and sees every thread.
func TestThreadsFromATerminal(t *testing.T) {
	fakeOnPath(t)
	m, err := New(Options{Store: testStore(t), Dir: t.TempDir(), Environ: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	project, err := m.AddProject(testRepository(t), "app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartWorker("", NewWorker{Prompt: "hello", Project: "nope"}); err == nil {
		t.Fatal("started a thread in a project that does not exist")
	}
	started, err := m.StartWorker("", NewWorker{Prompt: "hello", Project: "APP"})
	if err != nil {
		t.Fatal(err)
	}
	thread, _ := eventually(t, m, started.ID, "the turn", turns(1))
	if thread.ProjectID != project.ID || thread.Parent != "" || !thread.Worktree || thread.Permission != Supervised {
		t.Fatalf("the thread: %+v", thread)
	}
	if listed, err := m.Workers(""); err != nil || len(listed) != 1 || listed[0].ID != started.ID {
		t.Fatalf("listed %+v %v", listed, err)
	}
	if seen, err := m.Worker("", started.ID); err != nil || seen.Reply == "" {
		t.Fatalf("seen %+v %v", seen, err)
	}
}
