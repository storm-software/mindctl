package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/storage"
)

var claude = Settings{Harness: "claude", Model: "haiku", Permission: Supervised}

func setup(t *testing.T, settings Settings) (*Manager, Thread) {
	t.Helper()
	fakeOnPath(t)
	m := testManager(t, testStore(t), t.TempDir())
	return m, newThread(t, m, testRepository(t), settings)
}

func answer(t *testing.T, m *Manager, id string, answer Answer) {
	t.Helper()
	if err := m.Answer(id, answer); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeStreamsAndResumesWithNewSettings(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "hello\nworld")
	view, items := eventually(t, m, thread.ID, "the first turn", turns(1))
	reply := last(items, "assistant")
	if !strings.Contains(reply.Text, "--permission-mode default --model haiku text hello") || reply.Status != itemDone {
		t.Fatalf("reply = %+v", reply)
	}
	if view.Title != "hello" || view.Native != "native" || view.Usage.ContextTokens != 18 || view.Usage.ContextWindow != 200000 {
		t.Fatalf("thread = %+v", view)
	}
	count := 0
	for _, item := range items {
		if item.Kind == "assistant" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the streamed and the final message made %d items", count)
	}
	if user := last(items, "user"); view.Usage.CacheExpiresAt == nil || user.Harness != "claude" || user.Model != "haiku" {
		t.Fatalf("usage = %+v, message = %+v", view.Usage, user)
	}
	changed := claude
	changed.Permission, changed.Effort = AutoEdit, "low"
	if err := m.UpdateThread(thread.ID, Changes{Settings: &changed}); err != nil {
		t.Fatal(err)
	}
	send(t, m, thread.ID, "again")
	_, items = eventually(t, m, thread.ID, "the second turn", turns(2))
	if text := last(items, "assistant").Text; !strings.Contains(text, "--permission-mode acceptEdits --model haiku --effort low --resume native text again") {
		t.Fatalf("reply = %q", text)
	}
}

func TestClaudeApprovals(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "write")
	view, items := eventually(t, m, thread.ID, "an approval", waiting)
	request := view.Requests[0]
	if view.Status != StatusWaiting || request.Detail != "touch x" || !request.Session || last(items, "tool").Status != itemRunning {
		t.Fatalf("request = %+v, status %s", request, view.Status)
	}
	answer(t, m, thread.ID, Answer{RequestID: request.ID, Decision: AcceptSession})
	_, items = eventually(t, m, thread.ID, "the turn", turns(1))
	// A remote approval must not write rules into the user's settings files.
	if text := last(items, "assistant").Text; !strings.Contains(text, `"behavior":"allow"`) || !strings.Contains(text, `"destination":"session"`) || strings.Contains(text, "localSettings") {
		t.Fatalf("decision = %s", text)
	}
	if err := m.Answer(thread.ID, Answer{RequestID: request.ID, Decision: Accept}); err == nil {
		t.Fatal("a request was answered twice")
	}

	send(t, m, thread.ID, "write")
	view, _ = eventually(t, m, thread.ID, "an approval", waiting)
	answer(t, m, thread.ID, Answer{RequestID: view.Requests[0].ID, Decision: Decline, Message: "use a file"})
	_, items = eventually(t, m, thread.ID, "the turn", turns(2))
	if text := last(items, "assistant").Text; !strings.Contains(text, `"deny"`) || !strings.Contains(text, "use a file") {
		t.Fatalf("decision = %s", text)
	}

	send(t, m, thread.ID, "ask")
	view, _ = eventually(t, m, thread.ID, "a question", waiting)
	request = view.Requests[0]
	if request.Kind != "question" || len(request.Questions) != 1 || len(request.Questions[0].Options) != 2 {
		t.Fatalf("request = %+v", request)
	}
	if err := m.Answer(thread.ID, Answer{RequestID: request.ID, Decision: Accept}); err == nil {
		t.Fatal("accepted a question without its answer")
	}
	answer(t, m, thread.ID, Answer{RequestID: request.ID, Decision: Accept, Answers: map[string][]string{"Which?": {"B"}}})
	_, items = eventually(t, m, thread.ID, "the turn", turns(3))
	if text := last(items, "assistant").Text; !strings.Contains(text, `"answers":{"Which?":"B"}`) {
		t.Fatalf("decision = %s", text)
	}

	send(t, m, thread.ID, "ask")
	view, _ = eventually(t, m, thread.ID, "a question", waiting)
	answer(t, m, thread.ID, Answer{RequestID: view.Requests[0].ID, Decision: Accept, Answers: map[string][]string{"Which?": {}}})
	_, items = eventually(t, m, thread.ID, "the turn", turns(4))
	if text := last(items, "assistant").Text; !strings.Contains(text, "skipped this question") {
		t.Fatalf("decision = %s", text)
	}
}

func TestClaudePlanApprovalLeavesPlanMode(t *testing.T) {
	settings := claude
	settings.Plan, settings.Permission = true, AutoEdit
	m, thread := setup(t, settings)
	send(t, m, thread.ID, "plan")
	view, _ := eventually(t, m, thread.ID, "a plan", waiting)
	if request := view.Requests[0]; request.Kind != "plan" || request.Detail != "# Do it" {
		t.Fatalf("request = %+v", request)
	}
	answer(t, m, thread.ID, Answer{RequestID: view.Requests[0].ID, Decision: Accept})
	view, items := eventually(t, m, thread.ID, "the turn", turns(1))
	if text := last(items, "assistant").Text; view.Plan || !strings.Contains(text, `"mode":"acceptEdits"`) {
		t.Fatalf("plan mode %t, decision %s", view.Plan, text)
	}
}

func TestQueueSteerAndInterrupt(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "wait")
	eventually(t, m, thread.ID, "output", func(_ Thread, items []Item) bool { return last(items, "assistant").Text == "waiting" })
	send(t, m, thread.ID, "second")
	send(t, m, thread.ID, "third")
	if err := m.Interrupt(thread.ID); err != nil {
		t.Fatal(err)
	}
	view, items := eventually(t, m, thread.ID, "the interrupt", turns(1))
	if len(view.Queue) != 2 || !view.Paused || last(items, "notice").Text != "Stopped." || view.Error != "" {
		t.Fatalf("thread = %+v", view)
	}
	if err := m.Queue(thread.ID, "edit", view.Queue[0].ID, "edited"); err != nil {
		t.Fatal(err)
	}
	if err := m.Queue(thread.ID, "remove", view.Queue[1].ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Queue(thread.ID, "resume", "", ""); err != nil {
		t.Fatal(err)
	}
	_, items = eventually(t, m, thread.ID, "the queue", turns(2))
	if text := last(items, "assistant").Text; !strings.HasSuffix(text, "text edited") {
		t.Fatalf("reply = %q", text)
	}
	// Steering reaches the running turn, which the fake then completes.
	send(t, m, thread.ID, "wait")
	eventually(t, m, thread.ID, "output", func(thread Thread, items []Item) bool {
		return thread.Turn == 3 && last(items, "assistant").Text == "waiting"
	})
	if _, err := m.Send(thread.ID, Message{Text: "hurry"}, true); err != nil {
		t.Fatal(err)
	}
	_, items = eventually(t, m, thread.ID, "the steered turn", turns(3))
	if user := last(items, "user"); !user.Steered || !strings.HasSuffix(last(items, "assistant").Text, "text hurry") {
		t.Fatalf("items = %+v", items)
	}
}

func TestCheckpointsRewindAndFork(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "first")
	eventually(t, m, thread.ID, "a turn", turns(1))
	git(t, thread.Cwd, "reset") // The user's index must stay as it is.
	if err := os.WriteFile(filepath.Join(thread.Cwd, "staged.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, thread.Cwd, "add", "staged.txt")
	send(t, m, thread.ID, "edit")
	_, items := eventually(t, m, thread.ID, "an edit", turns(2))
	changes := last(items, "changes")
	if len(changes.Changed) != 2 || changes.Changed[0] != (ChangedFile{"kept.txt", 1, 1}) || changes.Changed[1] != (ChangedFile{"new.txt", 2, 0}) {
		t.Fatalf("changes = %+v", changes.Changed)
	}
	if diff, err := m.Changes(thread.ID, 2, false); err != nil || !strings.Contains(diff.Patch, "+changed") || strings.Contains(diff.Patch, "mine") {
		t.Fatalf("turn diff = %+v, %v", diff, err)
	}
	if diff, err := m.Changes(thread.ID, 0, false); err != nil || len(diff.Files) != 3 {
		t.Fatalf("uncommitted = %+v, %v", diff.Files, err)
	}
	if status := git(t, thread.Cwd, "status", "--porcelain"); status != "M kept.txt\nA  staged.txt\n?? new.txt" {
		t.Fatalf("status = %q", status)
	}

	message := last(items, "user")
	fork, err := m.ForkThread(thread.ID, message.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := m.Rewind(thread.ID, message.ID, true)
	if err != nil || restored.Text != "edit" {
		t.Fatalf("rewind = %+v, %v", restored, err)
	}
	if status := git(t, thread.Cwd, "status", "--porcelain"); status != "A  staged.txt" {
		t.Fatalf("status after the rewind = %q", status)
	}
	if git(t, thread.Cwd, "show", refRoot+thread.ID+"/undo:new.txt") != "one\ntwo" {
		t.Fatal("the rewind did not keep what it removed")
	}
	for _, id := range []string{thread.ID, fork.ID} {
		send(t, m, id, "next")
		view, items := eventually(t, m, id, "the next turn", turns(2))
		if text := last(items, "assistant").Text; !strings.Contains(text, "--resume native --resume-session-at "+last(items, "user").Head+" --fork-session") || last(items, "user").Head == "" {
			t.Fatalf("reply = %q", text)
		}
		if view.Fork || view.ResumeAt != "" {
			t.Fatalf("thread still waits to be cut: %+v", view)
		}
	}
	if err := m.DeleteThread(thread.ID, false); err != nil {
		t.Fatal(err)
	}
	if refs := git(t, thread.Cwd, "for-each-ref", refRoot+thread.ID); refs != "" {
		t.Fatalf("checkpoints left behind: %s", refs)
	}
}

func TestRetry(t *testing.T) {
	m, thread := setup(t, claude)
	if _, err := m.Send(thread.ID, Message{Text: "first", Files: []File{{Name: "a.txt", Type: "text/plain", URL: "data:text/plain;base64,aGk="}}}, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, m, thread.ID, "a turn", turns(1))
	send(t, m, thread.ID, "edit")
	eventually(t, m, thread.ID, "an edit", turns(2))
	send(t, m, thread.ID, "wait")
	eventually(t, m, thread.ID, "output", func(_ Thread, items []Item) bool { return last(items, "assistant").Text == "waiting" })
	send(t, m, thread.ID, "queued")
	if err := m.Interrupt(thread.ID); err != nil {
		t.Fatal(err)
	}
	view, items := eventually(t, m, thread.ID, "the interrupt", turns(3))

	// What cannot be sent must not cost the turns that would make way for it.
	empty := " "
	if err := m.Retry(thread.ID, items[0].ID, &empty); err == nil || !view.Paused {
		t.Fatalf("retried with an empty message; thread = %+v", view)
	}
	if _, after := eventually(t, m, thread.ID, "no change", turns(3)); len(after) != len(items) {
		t.Fatalf("a refused retry removed items: %+v", after)
	}

	text := "changed"
	if err := m.Retry(thread.ID, items[0].ID, &text); err != nil {
		t.Fatal(err)
	}
	// It goes before the message that was waiting, and keeps its file.
	view, items = eventually(t, m, thread.ID, "the retry and the queue", turns(2))
	sent := []Item{}
	for _, item := range items {
		if item.Kind == "user" {
			sent = append(sent, item)
		}
	}
	if len(sent) != 2 || sent[0].Text != "changed" || len(sent[0].Files) != 1 || sent[1].Text != "queued" || view.Paused {
		t.Fatalf("messages = %+v", sent)
	}
	if _, err := os.Stat(filepath.Join(thread.Cwd, "new.txt")); err != nil {
		t.Fatalf("the retry touched the files: %v", err)
	}

	// Without a text it is the same message again.
	if err := m.Retry(thread.ID, sent[1].ID, nil); err != nil {
		t.Fatal(err)
	}
	_, items = eventually(t, m, thread.ID, "the second retry", func(thread Thread, items []Item) bool {
		return turns(2)(thread, items) && last(items, "user").ID != sent[1].ID
	})
	if last(items, "user").Text != "queued" {
		t.Fatalf("items = %+v", items)
	}
}

func TestClaudeCache(t *testing.T) {
	now := time.Now()
	usage := func(read, fiveMinutes, oneHour int64) (u claudeUsage) {
		u.CacheRead, u.CacheWrite = read, fiveMinutes+oneHour
		u.Written.FiveMinutes, u.Written.OneHour = fiveMinutes, oneHour
		return u
	}
	hour := claudeCache{}.after("claude-opus-5-6", usage(0, 0, 9), now)
	untold := usage(5, 0, 0)
	untold.CacheWrite = 9
	for name, test := range map[string]struct {
		got  claudeCache
		want time.Duration
	}{
		"an hour":            {hour, time.Hour},
		"only read since":    {hour.after("claude-opus-5-6", usage(9, 0, 0), now), time.Hour},
		"five minutes":       {hour.after("claude-opus-5-6", usage(9, 1, 0), now), 5 * time.Minute},
		"not told":           {claudeCache{}.after("claude-opus-5-6", untold, now), 5 * time.Minute},
		"no cache":           {hour.after("claude-opus-5-6", usage(0, 0, 0), now), 0},
		"routed to OpenAI":   {claudeCache{}.after("gpt-5.6", usage(0, 0, 0), now), openAICache},
		"another provider's": {claudeCache{}.after("grok-5", usage(0, 0, 0), now), 0},
	} {
		if test.got.lifetime != test.want || !test.got.used.Equal(now) {
			t.Errorf("%s: %+v, want %s", name, test.got, test.want)
		}
	}

	// 5,000 tokens' worth at $10 per million, so 100,000 written for an hour
	// at twice that cost $2.
	models := map[string]claudeModelUsage{
		"claude-haiku-5-5":    {Input: 1, CostUSD: 9},
		"claude-opus-5-6[1m]": {Input: 1000, CacheRead: 10_000, CacheWrite: 1000, Output: 200, CostUSD: 0.05},
	}
	if cost := hour.rewarmCost(100_000, models); cost < 1.999 || cost > 2.001 {
		t.Errorf("cost = %f", cost)
	}
	for _, unknown := range []claudeCache{{}, {model: "gpt-5.6", lifetime: openAICache}, {model: "claude-sonnet-5-6", lifetime: time.Hour}} {
		if cost := unknown.rewarmCost(100_000, models); cost != 0 {
			t.Errorf("%+v costs %f", unknown, cost)
		}
	}
}

func TestWorktree(t *testing.T) {
	t.Setenv("GIT_INDEX_FILE", ".git/index") // As in a Git hook.
	fakeOnPath(t)
	m := testManager(t, testStore(t), t.TempDir())
	dir := testRepository(t)
	project, err := m.AddProject(dir, "Mine")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []NewThread{{Base: "--exec=x"}, {Base: "missing"}, {Branch: "-b"}, {Branch: "a..b"}} {
		bad.ProjectID, bad.Settings, bad.Worktree = project.ID, claude, true
		if _, err := m.CreateThread(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	thread, err := m.CreateThread(NewThread{ProjectID: project.ID, Settings: claude, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	send(t, m, thread.ID, "edit")
	eventually(t, m, thread.ID, "an edit", turns(1))
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the turn changed the main checkout")
	}
	if err := m.DeleteThread(thread.ID, false); err == nil {
		t.Fatal("deleted uncommitted work")
	}
	git(t, thread.Cwd, "config", "user.name", "Test")
	status, err := m.Git(thread.ID, GitAction{Action: "commit", Title: "Work"})
	if err != nil || status.Changed != 0 || status.Branch != thread.Branch {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if diff, err := m.Changes(thread.ID, 0, true); err != nil || len(diff.Files) != 2 {
		t.Fatalf("branch diff = %+v, %v", diff.Files, err)
	}
	if err := m.DeleteThread(thread.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(thread.Cwd); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the worktree is still there")
	}
	if git(t, dir, "log", "-1", "--format=%s", thread.Branch) != "Work" {
		t.Fatal("the branch lost its commit")
	}
}

func TestFailuresLeaveTheThreadUsable(t *testing.T) {
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "die")
	send(t, m, thread.ID, "after")
	view, items := eventually(t, m, thread.ID, "the crash", turns(1))
	if view.Error != "claude exited: out of memory" || last(items, "error").Text != view.Error || !view.Paused || len(view.Queue) != 1 {
		t.Fatalf("thread = %+v", view)
	}
	if err := m.Queue(thread.ID, "resume", "", ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, m, thread.ID, "the next turn", turns(2))

	// A session the harness no longer has is replaced by one that gets the
	// transcript.
	m.mu.Lock()
	m.threads[thread.ID].Native = "lost"
	m.mu.Unlock()
	if err := m.Stop(thread.ID); err != nil {
		t.Fatal(err)
	}
	send(t, m, thread.ID, "resume")
	view, _ = eventually(t, m, thread.ID, "the failed resume", turns(3))
	if !strings.Contains(view.Error, "No conversation found") || !view.Handoff {
		t.Fatalf("thread = %+v", view)
	}
	send(t, m, thread.ID, "carry on")
	view, items = eventually(t, m, thread.ID, "the handoff", turns(4))
	if text := last(items, "assistant").Text; !strings.Contains(text, "User: after") || !strings.HasSuffix(text, "carry on") || view.Handoff || last(items, "user").Text != "carry on" {
		t.Fatalf("reply = %q", text)
	}
}

func TestRestartKeepsThreadsAndSettlesTurns(t *testing.T) {
	fakeOnPath(t)
	store, dir := testStore(t), t.TempDir()
	first := testManager(t, store, dir)
	thread := newThread(t, first, testRepository(t), claude)
	send(t, first, thread.ID, "write")
	eventually(t, first, thread.ID, "an approval", waiting)
	send(t, first, thread.ID, "queued")
	if err := first.flush(); err != nil {
		t.Fatal(err)
	}
	// As after a crash: nothing was settled before the second one starts.
	second := testManager(t, store, dir)
	second.mu.Lock()
	restored := second.threads[thread.ID]
	view, items := restored.view(), restored.itemViews()
	second.mu.Unlock()
	if view.Status != StatusIdle || len(view.Requests) != 0 || !view.Paused || len(view.Queue) != 1 || view.Error == "" {
		t.Fatalf("thread = %+v", view)
	}
	if last(items, "tool").Status != itemFailed || last(items, "user").Text != "write" {
		t.Fatalf("items = %+v", items)
	}
}

func TestCodex(t *testing.T) {
	m, thread := setup(t, Settings{Harness: "codex", Permission: Supervised, Plan: true})
	send(t, m, thread.ID, "hi")
	view, items := eventually(t, m, thread.ID, "a turn", turns(1))
	var params struct {
		Model, ApprovalPolicy string
		SandboxPolicy         struct{ Type string }
		CollaborationMode     struct{ Mode string }
	}
	if err := json.Unmarshal([]byte(last(items, "assistant").Text), &params); err != nil {
		t.Fatal(err)
	}
	if params.Model != "gpt" || params.ApprovalPolicy != "untrusted" || params.SandboxPolicy.Type != "readOnly" || params.CollaborationMode.Mode != "plan" {
		t.Fatalf("turn = %+v", params)
	}
	if view.Native != "T" || last(items, "user").NativeTurn != "turn-1" {
		t.Fatalf("thread = %+v", view)
	}
	send(t, m, thread.ID, "write")
	view, _ = eventually(t, m, thread.ID, "an approval", waiting)
	if request := view.Requests[0]; request.Detail != "touch x" || request.Reason != "needs write" || request.ID == "0" {
		t.Fatalf("request = %+v", request)
	}
	answer(t, m, thread.ID, Answer{RequestID: view.Requests[0].ID, Decision: AcceptSession})
	_, items = eventually(t, m, thread.ID, "the turn", turns(2))
	tool := last(items, "tool")
	if tool.Output != "ok" || tool.ExitCode == nil || *tool.ExitCode != 0 || !strings.Contains(last(items, "assistant").Text, "acceptForSession") {
		t.Fatalf("items = %+v", items)
	}
	if _, err := m.Rewind(thread.ID, last(items, "user").ID, false); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if live := m.threads[thread.ID]; !live.Fork || live.ResumeAt != "turn-1" {
		t.Fatalf("thread = %+v", live.Thread)
	}
}

func TestACP(t *testing.T) {
	m, thread := setup(t, Settings{Harness: "cursor", Permission: Supervised})
	send(t, m, thread.ID, "hi")
	view, items := eventually(t, m, thread.ID, "an approval", waiting)
	if request := view.Requests[0]; request.Title != "Allow Edit x?" || !strings.Contains(request.Detail, "-a\n+b") || request.Session {
		t.Fatalf("request = %+v", request)
	}
	if last(items, "reasoning").Text != "hmm" {
		t.Fatalf("items = %+v", items)
	}
	answer(t, m, thread.ID, Answer{RequestID: view.Requests[0].ID, Decision: Decline})
	_, items = eventually(t, m, thread.ID, "the turn", turns(1))
	if !strings.Contains(last(items, "assistant").Text, `"optionId":"no"`) {
		t.Fatalf("items = %+v", items)
	}
	// Edits pass by themselves in auto-edit, in a session loaded again.
	if err := m.UpdateThread(thread.ID, Changes{Settings: &Settings{Harness: "cursor", Permission: AutoEdit}}); err != nil {
		t.Fatal(err)
	}
	send(t, m, thread.ID, "again")
	_, items = eventually(t, m, thread.ID, "the second turn", turns(2))
	if text := last(items, "assistant").Text; !strings.Contains(text, `"optionId":"yes"`) || strings.Contains(text, "replayed") {
		t.Fatalf("items = %+v", items)
	}
	// Another harness takes over with the transcript.
	if err := m.UpdateThread(thread.ID, Changes{Settings: &claude}); err != nil {
		t.Fatal(err)
	}
	send(t, m, thread.ID, "over to you")
	_, items = eventually(t, m, thread.ID, "the handoff", turns(3))
	if text := last(items, "assistant").Text; !strings.Contains(text, "User: again") || strings.Contains(text, "--resume") {
		t.Fatalf("reply = %q", text)
	}
}

func TestAgentsDoNotGetSecrets(t *testing.T) {
	t.Setenv("MINDCTL_SECRET", "hunter2")
	t.Setenv("MINDCTL_KEPT", "yes")
	t.Setenv("CLAUDECODE", "1")
	m, thread := setup(t, claude)
	send(t, m, thread.ID, "env")
	_, items := eventually(t, m, thread.ID, "the turn", turns(1))
	if text := last(items, "assistant").Text; text != "secret= nested= kept=yes" {
		t.Fatalf("environment = %q", text)
	}
}

func TestSettingsCannotInjectArguments(t *testing.T) {
	m, thread := setup(t, claude)
	for _, settings := range []Settings{
		{Harness: "claude", Permission: Supervised, Model: "--dangerously-skip-permissions"},
		{Harness: "claude", Permission: Supervised, Effort: "-x"},
		{Harness: "claude", Permission: "root"},
		{Harness: "cursor", Permission: Auto},
		{Harness: "sh", Permission: Supervised},
	} {
		if err := m.UpdateThread(thread.ID, Changes{Settings: &settings}); err == nil {
			t.Errorf("accepted %+v", settings)
		}
	}
}

func TestHarnesses(t *testing.T) {
	fakeOnPath(t)
	m := testManager(t, testStore(t), t.TempDir())
	for _, harness := range m.Harnesses(false) {
		if !harness.Installed || harness.Error != "" || len(harness.Models) != 1 {
			t.Errorf("harness = %+v", harness)
		}
	}
}

func TestSubscription(t *testing.T) {
	m, thread := setup(t, claude)
	subscription, err := m.Subscribe(thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.Subscribe("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(thread.ID, Message{Text: "hi", Files: []File{{Name: "a.txt", Type: "text/plain", URL: "data:text/plain;base64,c2VjcmV0"}}}, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, m, thread.ID, "the turn", turns(1))
	m.EndSubscriptions()
	seen := map[string]int{}
	for body := range subscription.C {
		var message struct{ Type string }
		_ = json.Unmarshal(body, &message)
		seen[message.Type]++
		if strings.Contains(string(body), "c2VjcmV0") {
			t.Fatalf("an attachment was sent back: %s", body)
		}
	}
	if seen["snapshot"] != 1 || seen["append"] != 2 || seen["item"] == 0 || seen["thread"] == 0 || seen["commands"] != 1 {
		t.Fatalf("messages = %v", seen)
	}
	for body := range other.C {
		if strings.Contains(string(body), `"type":"append"`) {
			t.Fatal("a transcript reached someone who does not follow it")
		}
	}
	if matches, err := m.Search(t.Context(), "HI"); err != nil || len(matches) != 1 {
		t.Fatalf("matches = %+v, %v", matches, err)
	}
	if files, err := m.Files(thread.ID, "KEPT"); err != nil || len(files) != 1 {
		t.Fatalf("files = %v, %v", files, err)
	}
	if files, err := m.ProjectFiles(thread.ProjectID, "KEPT"); err != nil || len(files) != 1 {
		t.Fatalf("project files = %v, %v", files, err)
	}
	if commands, err := m.Commands(thread.ProjectID, "claude"); err != nil || len(commands) != 1 || commands[0].Name != "/compact" {
		t.Fatalf("commands = %v, %v", commands, err)
	}
	if commands, err := m.Commands(thread.ProjectID, "codex"); err != nil || len(commands) != 0 {
		t.Fatalf("another harness's commands = %v, %v", commands, err)
	}
}

type brokenStore struct {
	Store
	broken bool
}

func (s *brokenStore) WriteControlDocuments(ctx context.Context, documents []storage.ControlDocument) error {
	if s.broken {
		return errors.New("disk full")
	}
	return s.Store.WriteControlDocuments(ctx, documents)
}

func TestFailedWritesAreKept(t *testing.T) {
	fakeOnPath(t)
	store := &brokenStore{Store: testStore(t)}
	m := testManager(t, store, t.TempDir())
	thread := newThread(t, m, testRepository(t), claude)
	m.writing.Lock() // Keep maintain from flushing between the two states.
	store.broken = true
	m.writing.Unlock()
	title := "kept"
	if err := m.UpdateThread(thread.ID, Changes{Title: &title}); err == nil {
		t.Fatal("a failed write was reported as saved")
	}
	m.writing.Lock()
	store.broken = false
	m.writing.Unlock()
	if err := m.flush(); err != nil {
		t.Fatal(err)
	}
	bodies, err := store.ControlDocuments(t.Context(), "thread", "")
	if err != nil || len(bodies) != 1 || !strings.Contains(string(bodies[0]), `"title":"kept"`) {
		t.Fatalf("saved = %s, %v", bodies, err)
	}
}

func TestSkippedFormQuestions(t *testing.T) {
	asked := rpcMessage{Method: "mcpServer/elicitation/request", Params: json.RawMessage(
		`{"requestedSchema":{"properties":{"name":{"type":"string"},"note":{"type":"string"}},"required":["name"]}}`)}
	action := func(answers map[string][]string) any {
		return codexAnswer(asked, Request{}, Answer{Decision: Accept, Answers: answers}).(object)["action"]
	}
	if got := action(map[string][]string{"name": {"x"}, "note": {}}); got != "accept" {
		t.Fatalf("an optional question skipped: %v", got)
	}
	if got := action(map[string][]string{"name": {}, "note": {"x"}}); got != "decline" {
		t.Fatalf("a required question skipped: %v", got)
	}
}
