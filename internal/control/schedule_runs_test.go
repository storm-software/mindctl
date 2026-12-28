package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/storage"
)

// fakeUsage holds what accounts have used. A test changes it between turns.
type fakeUsage struct {
	mu        sync.Mutex
	kinds     map[AccountRef]string // billing
	off       map[AccountRef]bool
	used      map[AccountRef]float64 // percent of the 7d allowance
	ends      map[AccountRef]time.Time
	spent     map[AccountRef]int64
	uncertain string
	reads     int
}

func (u *fakeUsage) Accounts(context.Context) ([]UsageAccount, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	found := []UsageAccount{}
	for ref, billing := range u.kinds {
		found = append(found, UsageAccount{AccountRef: ref, Billing: billing, Enabled: !u.off[ref], Credentials: []string{ref.ID, ref.ID + "-again"}})
	}
	return found, nil
}

func (u *fakeUsage) Serves(ref AccountRef, model string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.kinds[ref] != "" && !u.off[ref] && model != "claude-missing"
}

func (u *fakeUsage) Read(_ context.Context, targets []Target, month time.Time) (UsageSnapshot, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reads++
	usage := UsageSnapshot{MaxAge: 1000 * time.Hour, Allowances: map[Target]Allowance{}, Spend: map[AccountRef]Spend{}}
	for _, target := range targets {
		if target.Allowance == "" {
			usage.Spend[target.AccountRef] = Spend{Since: month, MicroUSD: u.spent[target.AccountRef], Uncovered: u.uncertain}
		} else if end := u.ends[target.AccountRef]; !end.IsZero() {
			usage.Allowances[target] = Allowance{Period: end.Format(time.RFC3339), End: end, UsedPercent: u.used[target.AccountRef], ObservedAt: time.Now().Add(-24 * time.Hour), Uncovered: u.uncertain}
		}
	}
	return usage, nil
}

func (u *fakeUsage) set(change func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	change()
}

// fakeAgents is a harness whose turns a test ends by hand.
type fakeAgents struct {
	mu     sync.Mutex
	turns  []fakeTurn // in the order they began
	direct bool       // does not use the router
	m      *Manager
}

type fakeTurn struct {
	prompt string
	pin    string
	emit   func(event)
}

type fakeAgentSession struct {
	agents *fakeAgents
	pin    string
	emit   func(event)
}

func (s fakeAgentSession) Start(message Message, _ Settings) error {
	if s.agents.mu.Lock(); !s.agents.direct {
		if _, ok := s.agents.m.Pinned(s.pin[strings.LastIndex(s.pin, "/")+1:]); !ok {
			s.agents.mu.Unlock()
			return errors.New("not pinned")
		}
	}
	defer s.agents.mu.Unlock()
	s.agents.turns = append(s.agents.turns, fakeTurn{message.Text, s.pin, s.emit})
	return nil
}
func (fakeAgentSession) Steer(Message) error          { return nil }
func (fakeAgentSession) Interrupt() error             { return nil }
func (fakeAgentSession) Answer(Request, Answer) error { return nil }
func (fakeAgentSession) Close()                       {}

type scheduleTest struct {
	*testing.T
	m       *Manager
	store   Store
	dir     string
	usage   *fakeUsage
	agents  *fakeAgents
	project Project
}

func newScheduleTest(t *testing.T) *scheduleTest {
	s := &scheduleTest{T: t, store: testStore(t), dir: t.TempDir(), agents: &fakeAgents{}, usage: &fakeUsage{
		kinds: map[AccountRef]string{accountA: "subscription", accountB: "subscription", accountC: "api", accountD: "api"},
		off:   map[AccountRef]bool{}, used: map[AccountRef]float64{}, ends: map[AccountRef]time.Time{}, spent: map[AccountRef]int64{},
	}}
	s.open()
	var err error
	if s.project, err = s.m.AddProject(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *scheduleTest) open() {
	s.Helper()
	m, err := New(Options{Store: s.store, Dir: s.dir, Usage: s.usage, Listen: "127.0.0.1:1", harnesses: []harness{{
		Harness: Harness{ID: "claude", Name: "Claude Code", Permissions: allPermissions, Accounts: true}, command: "true",
		open: func(options openOptions, emit func(event)) (session, error) {
			return fakeAgentSession{s.agents, options.Pin, emit}, nil
		},
	}}})
	if err != nil {
		s.Fatal(err)
	}
	s.m, s.agents.m = m, m
	s.Cleanup(func() { _ = m.Close() })
}

func (s *scheduleTest) save(schedule Schedule, prompts ...string) Schedule {
	s.Helper()
	schedule.Name, schedule.Enabled = "Task", true
	for _, prompt := range prompts {
		schedule.Automations = append(schedule.Automations, Automation{ID: prompt, Name: prompt, Prompt: prompt, ProjectID: s.project.ID, Settings: claude})
	}
	saved, err := s.m.SaveSchedule(schedule)
	if err != nil {
		s.Fatal(err)
	}
	return saved
}

func (s *scheduleTest) current(id string) Schedule {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return *s.m.schedules[id]
}

// began waits for the turns that have begun so far, as "prompt account".
func (s *scheduleTest) began(want ...string) {
	s.Helper()
	var got []string
	for range 400 {
		got = nil
		s.agents.mu.Lock()
		turns := append([]fakeTurn{}, s.agents.turns...)
		s.agents.mu.Unlock()
		for _, turn := range turns {
			ref, _ := s.m.Pinned(turn.pin[strings.LastIndex(turn.pin, "/")+1:])
			got = append(got, turn.prompt+" "+ref.ID)
		}
		if len(got) >= len(want) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		s.Fatalf("began %q, want %q", got, want)
	}
}

// check runs a check as if it were due, and waits for what it does.
func (s *scheduleTest) check(id string, now time.Time) Schedule {
	s.Helper()
	s.m.mu.Lock()
	for s.m.checking[id] { // the maintenance loop's own
		s.m.mu.Unlock()
		time.Sleep(time.Millisecond)
		s.m.mu.Lock()
	}
	s.m.checking[id] = true
	s.m.mu.Unlock()
	s.m.checkSchedule(id, now)
	return s.current(id)
}

// end finishes the latest turn and waits until the thread is idle.
func (s *scheduleTest) end(result turnResult) {
	s.Helper()
	s.agents.mu.Lock()
	turn := s.agents.turns[len(s.agents.turns)-1]
	s.agents.mu.Unlock()
	turn.emit(event{Done: &result})
	turn.emit(event{Done: &result}) // A second report changes nothing.
}

func (s *scheduleTest) run(id, scope string) Run {
	s.Helper()
	schedule := s.current(id)
	run := schedule.run(scope)
	if run == nil {
		s.Fatalf("no run for %s in %+v", scope, schedule)
	}
	return *run
}

// Two accounts, both in their final 12 hours: review A, review B, cleanup B.
func TestListRunsInPriorityOrderPerAccount(t *testing.T) {
	s := newScheduleTest(t)
	now := time.Now()
	s.usage.set(func() {
		s.usage.ends[accountA], s.usage.ends[accountB] = now.Add(6*time.Hour), now.Add(8*time.Hour)
		s.usage.used[accountA], s.usage.used[accountB] = 20, 10
	})
	task := s.save(remainingTask(accountA, accountB), "review", "cleanup")
	s.check(task.ID, now)
	s.began("review a")

	// While it works or waits for an answer, nothing else starts.
	s.check(task.ID, now)
	s.m.runDue(now.Add(time.Hour))
	s.began("review a")

	s.usage.set(func() { s.usage.used[accountA] = 26 })
	s.end(turnResult{})
	s.check(task.ID, now)
	s.began("review a", "review b")
	if run := s.run(task.ID, "anthropic/a"); run.State != runStopped || !strings.Contains(run.Reason, "74%") {
		t.Fatalf("A = %+v", run)
	}

	s.usage.set(func() { s.usage.used[accountB] = 18 })
	s.end(turnResult{})
	s.check(task.ID, now)
	s.began("review a", "review b", "cleanup b")
	s.end(turnResult{})
	done := s.check(task.ID, now)
	if run := s.run(task.ID, "openai/b"); run.State != runDone || run.Entries[0].ThreadID == "" {
		t.Fatalf("B = %+v", run)
	}
	// Both have had their period, so the next check is when the first one ends.
	if !done.NextCheckAt.Equal(now.Add(6 * time.Hour)) {
		t.Fatalf("next check %v", done.NextCheckAt)
	}

	// Pausing and resuming does not make the period available again, and
	// neither does a restart. The next period does.
	done.Enabled = false
	done, err := s.m.SaveSchedule(done)
	if err != nil {
		t.Fatal(err)
	}
	done.Enabled = true
	if done, err = s.m.SaveSchedule(done); err != nil {
		t.Fatal(err)
	}
	s.check(task.ID, now)
	if err := s.m.Close(); err != nil {
		t.Fatal(err)
	}
	s.open()
	s.check(task.ID, now)
	s.agents.mu.Lock()
	s.agents.turns = nil
	s.agents.mu.Unlock()
	s.usage.set(func() { s.usage.used[accountA], s.usage.ends[accountA] = 0, now.Add(6*time.Hour+7*24*time.Hour) })
	s.check(task.ID, now.Add(7*24*time.Hour))
	s.began("review a")
}

func TestAccountOutsideItsWindowIsLeftAlone(t *testing.T) {
	s := newScheduleTest(t)
	now := time.Now()
	s.usage.set(func() { s.usage.ends[accountA], s.usage.ends[accountB] = now.Add(time.Hour), now.Add(30*time.Hour) })
	task := s.save(remainingTask(accountA, accountB), "review")
	s.check(task.ID, now)
	s.began("review a")
	s.end(turnResult{})
	if after := s.check(task.ID, now); !after.NextCheckAt.Equal(now.Add(time.Hour)) || after.run("openai/b") != nil {
		t.Fatalf("%+v", after)
	}
	s.began("review a")
	s.check(task.ID, now.Add(18*time.Hour))
	s.began("review a", "review b")
}

func TestEntryForSomeAccounts(t *testing.T) {
	s := newScheduleTest(t)
	now := time.Now()
	s.usage.set(func() { s.usage.ends[accountA], s.usage.ends[accountB] = now.Add(time.Hour), now.Add(time.Hour) })
	task := remainingTask(accountA, accountB)
	task.Automations = []Automation{{ID: "x", Name: "only", Prompt: "only", ProjectID: s.project.ID, Settings: claude, Targets: []AccountRef{accountB}}}
	saved := s.save(task)
	s.check(saved.ID, now)
	s.began("only b")
	s.end(turnResult{})
	s.check(saved.ID, now)
	s.began("only b")
}

func spendTask(mode string) Schedule {
	return Schedule{Repeat: "daily", Time: "09:00", Zone: "UTC", ScopeMode: mode, Targets: []Target{{AccountRef: accountC}, {AccountRef: accountD}}, Conditions: []Condition{{ConditionSpend, "100"}}}
}

func TestCombinedSpendStopsTheList(t *testing.T) {
	s := newScheduleTest(t)
	s.usage.set(func() { s.usage.spent[accountC], s.usage.spent[accountD] = 40_000_000, 58_000_000 })
	task := s.save(spendTask(ScopeCombined), "review", "cleanup")
	due := *task.NextCheckAt
	s.check(task.ID, due)
	s.began("review c")
	s.usage.set(func() { s.usage.spent[accountC] = 43_000_000 }) // $101 together
	s.end(turnResult{})
	after := s.check(task.ID, due.Add(time.Minute))
	if run := s.run(task.ID, ScopeCombined); run.State != runStopped || !strings.Contains(run.Reason, "$101") || !after.NextCheckAt.Equal(due.Add(24*time.Hour)) {
		t.Fatalf("%+v, next %v", run, after.NextCheckAt)
	}
	s.began("review c")
	// The first account is off, so the next one is used the day after.
	if due.Add(24*time.Hour).Month() == due.Month() {
		s.usage.set(func() { s.usage.spent[accountC], s.usage.off[accountC] = 0, true })
		s.check(task.ID, due.Add(24*time.Hour))
		s.began("review c", "review d")
	}
}

func TestUnknownUsagePausesAndNeverStarts(t *testing.T) {
	s := newScheduleTest(t)
	s.usage.set(func() { s.usage.uncertain = "2 requests have not finished." })
	task := s.save(spendTask(ScopeCombined), "review", "cleanup")
	due := *task.NextCheckAt
	if after := s.check(task.ID, due); after.Checks[0].Decision != Unknown || !after.NextCheckAt.Equal(due.Add(recheck)) || len(after.Runs) != 0 {
		t.Fatalf("%+v", after)
	}
	s.began()
	s.usage.set(func() { s.usage.uncertain = "" })
	s.check(task.ID, due.Add(recheck))
	s.began("review c")

	// Costs that arrive late hold the list, which then goes on.
	s.usage.set(func() { s.usage.uncertain = "1 request has not finished." })
	s.end(turnResult{})
	at := due.Add(3 * time.Hour)
	for _, wait := range []time.Duration{5 * time.Second, 10 * time.Second} {
		if after := s.check(task.ID, at); !after.NextCheckAt.Equal(at.Add(wait)) || s.run(task.ID, ScopeCombined).Reason == "" {
			t.Fatalf("retry at %v, want after %v", after.NextCheckAt, wait)
		}
	}
	s.began("review c")
	// But not beyond the next time.
	s.usage.set(func() { s.usage.uncertain = "" })
	s.check(task.ID, due.Add(24*time.Hour))
	s.began("review c", "review c")
	if run := s.run(task.ID, ScopeCombined); run.Entries[1].State != entryPending || !run.Ends.Equal(due.Add(48*time.Hour)) {
		t.Fatalf("%+v", run)
	}
}

func TestOnceAMonth(t *testing.T) {
	s := newScheduleTest(t)
	task := spendTask(ScopeCombined)
	task.Limit = LimitMonth
	saved := s.save(task, "review")
	due, want, month := *saved.NextCheckAt, []string{}, ""
	for day := range 40 {
		at := due.Add(time.Duration(day) * 24 * time.Hour)
		after := s.check(saved.ID, at)
		if month != at.Format("2006-01") {
			month, want = at.Format("2006-01"), append(want, "review c")
			s.began(want...)
			s.end(turnResult{})
			after = s.check(saved.ID, at.Add(time.Minute))
		}
		if !after.NextCheckAt.Equal(at.Add(24 * time.Hour)) {
			t.Fatalf("day %d: next check %v", day, after.NextCheckAt)
		}
	}
	s.began(want...)
}

func TestMissedClockCheckWaits(t *testing.T) {
	s := newScheduleTest(t)
	task := s.save(spendTask(ScopeEach), "review")
	due := *task.NextCheckAt
	if after := s.check(task.ID, due.Add(catchUp+time.Minute)); !after.NextCheckAt.Equal(due.Add(24*time.Hour)) || after.Checks[0].Decision != Skipped {
		t.Fatalf("%+v", after)
	}
	s.began()
}

func TestFailuresStopTheScope(t *testing.T) {
	for name, test := range map[string]struct {
		direct bool
		result turnResult
		reason string
	}{
		"error": {false, turnResult{Error: "boom"}, "boom"}, "interrupt": {false, turnResult{Interrupted: true}, "stopped"},
		"around the router": {true, turnResult{}, "did not use this router"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScheduleTest(t)
			s.agents.direct = test.direct
			now := time.Now()
			s.usage.set(func() { s.usage.ends[accountA] = now.Add(time.Hour) })
			task := s.save(remainingTask(accountA), "review", "cleanup")
			s.check(task.ID, now)
			for range 400 { // began would mark the thread as routed.
				if s.agents.mu.Lock(); len(s.agents.turns) > 0 {
					s.agents.mu.Unlock()
					break
				}
				s.agents.mu.Unlock()
				time.Sleep(5 * time.Millisecond)
			}
			s.end(test.result)
			after := s.check(task.ID, now)
			run := s.run(task.ID, "anthropic/a")
			if run.State != runStopped || !strings.Contains(run.Reason, test.reason) || run.Entries[0].State != entryFailed || run.Entries[1].State != entryPending || after.Error == "" {
				t.Fatalf("%+v, error %q", run, after.Error)
			}
			if len(s.agents.turns) != 1 {
				t.Fatal("the list went on")
			}
		})
	}
}

func TestRevokedAccountHoldsTheList(t *testing.T) {
	s := newScheduleTest(t)
	now := time.Now()
	s.usage.set(func() { s.usage.ends[accountA] = now.Add(time.Hour) })
	task := s.save(remainingTask(accountA), "review")
	s.usage.set(func() { s.usage.off[accountA] = true })
	if after := s.check(task.ID, now); after.Checks[0].Decision != Unknown || len(after.Runs) != 0 {
		t.Fatalf("%+v", after)
	}
	s.usage.set(func() { s.usage.off[accountA] = false })
	s.check(task.ID, now)
	s.began("review a")
}

func TestChangedTaskStopsItsList(t *testing.T) {
	s := newScheduleTest(t)
	now := time.Now()
	s.usage.set(func() { s.usage.ends[accountA] = now.Add(time.Hour) })
	task := s.save(remainingTask(accountA), "review", "cleanup")
	s.check(task.ID, now)
	s.began("review a")
	changed := s.current(task.ID)
	changed.Runs = nil // What a client sends does not count.
	changed.Automations = []Automation{changed.Automations[1], changed.Automations[0]}
	if _, err := s.m.SaveSchedule(changed); err != nil {
		t.Fatal(err)
	}
	s.end(turnResult{})
	s.check(task.ID, now)
	s.began("review a")
	if run := s.run(task.ID, "anthropic/a"); run.State != runStopped || run.Entries[0].State != entryDone {
		t.Fatalf("%+v", run)
	}
	// The new order counts from the next period.
	s.usage.set(func() { s.usage.ends[accountA] = now.Add(7 * 24 * time.Hour) })
	s.check(task.ID, now.Add(7*24*time.Hour-time.Hour))
	s.began("review a", "cleanup a")
}

// A claim that the task does not know of is what a crash between the two
// leaves, and an entry that is only claimed what a crash after leaves.
func TestCrashNeverRepeatsAnEntry(t *testing.T) {
	s := newScheduleTest(t)
	now := time.Now()
	end := now.Add(time.Hour)
	s.usage.set(func() { s.usage.ends[accountA] = end })
	task := s.save(remainingTask(accountA), "review", "cleanup")
	claim := storage.ScheduleClaim{ScheduleID: task.ID, Scope: "anthropic/a", Occurrence: "7d:" + end.Format(time.RFC3339), EntryID: "review", At: now}
	if ok, err := s.store.ClaimScheduleEntry(t.Context(), claim); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := s.store.ClaimScheduleEntry(t.Context(), claim); ok || err != nil {
		t.Fatal("claimed twice", err)
	}
	s.check(task.ID, now)
	if run := s.run(task.ID, "anthropic/a"); run.State != runStopped || run.Entries[0].State != entryFailed {
		t.Fatalf("%+v", run)
	}

	other := s.save(remainingTask(accountA), "review", "cleanup")
	s.check(other.ID, now)
	s.began("review a")
	if err := s.m.Close(); err != nil { // Ends the turn as interrupted.
		t.Fatal(err)
	}
	s.open()
	s.check(other.ID, now)
	if run := s.run(other.ID, "anthropic/a"); run.State != runStopped || run.Entries[0].State != entryFailed || run.Entries[1].State != entryPending {
		t.Fatalf("%+v", run)
	}
	if len(s.agents.turns) != 1 {
		t.Fatal("the list went on after a restart")
	}
}

func TestConcurrentChecksStartOnce(t *testing.T) {
	s := newScheduleTest(t)
	now := time.Now()
	s.usage.set(func() { s.usage.ends[accountA] = now.Add(time.Hour) })
	task := s.save(remainingTask(accountA), "review", "cleanup")
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() { s.m.runDue(now.Add(time.Minute)) })
	}
	group.Wait()
	s.began("review a")
	time.Sleep(50 * time.Millisecond)
	s.began("review a")
	if s.current(task.ID).NextRunAt != nil {
		t.Fatal("an older mindctl would run it without its conditions")
	}
}

func TestPreviewAndRunByHand(t *testing.T) {
	s := newScheduleTest(t)
	now := time.Now()
	s.usage.set(func() {
		s.usage.ends[accountA], s.usage.ends[accountB] = now.Add(time.Hour), now.Add(time.Hour)
		s.usage.used[accountB] = 50
	})
	task := s.save(remainingTask(accountA, accountB), "review", "cleanup")
	task.Enabled = false
	task, err := s.m.SaveSchedule(task)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.m.PreviewSchedule(t.Context(), task)
	if err != nil || len(preview.Checks) != 2 || len(preview.Order) != 2 || preview.Order[0].Name != "review" || preview.Order[1].Account != accountA {
		t.Fatalf("%+v, %v", preview, err)
	}
	if after := s.current(task.ID); len(after.Runs) != 0 || len(after.Checks) != 0 || after.Revision != task.Revision {
		t.Fatalf("a preview changed the task: %+v", after)
	}
	s.began()

	// By hand it runs whatever the conditions say, for the account chosen,
	// one at a time and without using up the period.
	if _, err := s.m.RunAutomation(task.ID, "cleanup", &accountC); err == nil {
		t.Fatal("ran for an account that the task does not have")
	}
	if _, err := s.m.RunAutomation(task.ID, "cleanup", &accountB); err != nil {
		t.Fatal(err)
	}
	s.began("cleanup b")
	if _, err := s.m.RunAutomation(task.ID, "review", nil); err == nil {
		t.Fatal("ran beside another")
	}
	s.end(turnResult{})
	task.Enabled = true
	if _, err := s.m.SaveSchedule(task); err != nil {
		t.Fatal(err)
	}
	s.check(task.ID, now)
	s.began("cleanup b", "review a")
}

func TestBoundThreadKeepsItsAccount(t *testing.T) {
	s := newScheduleTest(t)
	thread, err := s.m.CreateThread(NewThread{ProjectID: s.project.ID, Settings: claude, Account: &accountA})
	if err != nil {
		t.Fatal(err)
	}
	loose := claude
	loose.Model = "mindctl-auto"
	if err := s.m.UpdateThread(thread.ID, Changes{Settings: &loose}); err == nil {
		t.Fatal("a bound thread took automatic routing")
	}
	if fork, err := s.m.ForkThread(thread.ID, ""); err != nil || fork.Account == nil || *fork.Account != accountA {
		t.Fatalf("fork = %+v, %v", fork.Account, err)
	}
	if _, ok := s.m.Pinned("made-up"); ok {
		t.Fatal("an unknown pin has an account")
	}
	arguments := strings.Join(claudeArguments(openOptions{Settings: claude, Pin: "http://127.0.0.1:1/v8/pin/x"}), " ")
	if !strings.Contains(arguments, `--settings {"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:1/v8/pin/x"`) {
		t.Fatal(arguments)
	}
}
