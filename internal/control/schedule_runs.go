package control

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/storm-software/mindctl/internal/storage"
)

// States of a run, and of its entries.
const (
	runActive  = "active"
	runDone    = "done"
	runStopped = "stopped"
	runExpired = "expired"

	entryPending  = "pending"
	entryStarting = "starting" // claimed, but its thread is not saved yet
	entryRunning  = "running"
	entryDone     = "done"
	entryFailed   = "failed"
)

const usageTimeout = 30 * time.Second

// UsageReader reads what accounts have used. Nothing it does may cost usage.
type UsageReader interface {
	Accounts(ctx context.Context) ([]UsageAccount, error)
	// Read returns the allowance of targets that name one, and the spend since
	// month of the others.
	Read(ctx context.Context, targets []Target, month time.Time) (UsageSnapshot, error)
	// Serves reports whether an account is on and offers a model.
	Serves(account AccountRef, model string) bool
}

// Run is a task's list as it went for one scope and occurrence. A task keeps
// the latest of each scope, which also shows that the occurrence is used up.
type Run struct {
	Scope      string `json:"scope"`
	Occurrence string `json:"occurrence"`
	State      string `json:"state"`
	// Reason is why it stopped, or what it waits for.
	Reason    string     `json:"reason,omitempty"`
	Entries   []RunEntry `json:"entries"`
	StartedAt time.Time  `json:"startedAt"`
	Ends      time.Time  `json:"ends"`
	Retries   int        `json:"retries,omitempty"`
}

// RunEntry is one automation of a run, in the order at its start.
type RunEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	State    string `json:"state"`
	ThreadID string `json:"threadId,omitempty"`
}

// launch is the next automation to start.
type launch struct {
	schedule, scope, occurrence string
	revision                    int
	entry                       Automation
	account                     AccountRef
}

func (s *Schedule) run(scope string) *Run {
	for index := range s.Runs {
		if s.Runs[index].Scope == scope {
			return &s.Runs[index]
		}
	}
	return nil
}

func (r *Run) entry(id string) *RunEntry {
	for index := range r.Entries {
		if r.Entries[index].ID == id {
			return &r.Entries[index]
		}
	}
	return nil
}

func (r *Run) stop(state, reason string) { r.State, r.Reason = state, reason }

func cloneRuns(runs []Run) []Run {
	runs = slices.Clone(runs)
	for index := range runs {
		runs[index].Entries = slices.Clone(runs[index].Entries)
	}
	return runs
}

// stoppedRuns returns a changed task's runs, whose lists do not go on.
func stoppedRuns(runs []Run) []Run {
	runs = cloneRuns(runs)
	for index := range runs {
		if runs[index].State == runActive {
			runs[index].stop(runStopped, "The task was changed.")
		}
	}
	return runs
}

// accountsOf returns the accounts an entry runs for in a scope, in the task's
// order. A combined scope uses the first that works.
func (s Schedule) accountsOf(entry Automation, scope string) []AccountRef {
	found := []AccountRef{}
	for _, target := range s.Targets {
		if (scope == ScopeCombined || scope == target.String()) && (len(entry.Targets) == 0 || slices.Contains(entry.Targets, target.AccountRef)) {
			found = append(found, target.AccountRef)
		}
	}
	return found
}

// usableAccount returns the account an entry would start with.
func (m *Manager) usableAccount(s Schedule, entry Automation, scope string) (AccountRef, error) {
	err := fail("the automation has no account")
	for _, account := range s.accountsOf(entry, scope) {
		if err = m.canUse(entry.Settings, account); err == nil {
			return account, nil
		}
	}
	return AccountRef{}, err
}

// usageOf reads the usage a task's conditions need. Usage that cannot be read
// is not known, which starts nothing.
func (m *Manager) usageOf(ctx context.Context, s Schedule, now time.Time) UsageSnapshot {
	zone, err := s.zone()
	if err != nil || m.usage == nil {
		return UsageSnapshot{}
	}
	ctx, cancel := context.WithTimeout(ctx, usageTimeout)
	defer cancel()
	usage, err := m.usage.Read(ctx, s.Targets, monthOf(now, zone))
	if err == nil && len(usage.Ask) > 0 {
		var asking sync.WaitGroup
		for _, account := range usage.Ask {
			asking.Go(func() { m.askClaude(ctx, account) })
		}
		asking.Wait()
		// ponytail: the router records a response's limits in the background.
		// If this is sooner, the next check finds them.
		usage, err = m.usage.Read(ctx, s.Targets, monthOf(now, zone))
	}
	if err != nil {
		return UsageSnapshot{}
	}
	return usage
}

// dueChecks marks the usage-aware tasks to check now. The caller holds mu.
func (m *Manager) dueChecks(now time.Time) []string {
	due := []string{}
	for id, s := range m.schedules {
		if s.Enabled && s.usageAware() && s.NextCheckAt != nil && !s.NextCheckAt.After(now) && !m.checking[id] {
			m.checking[id] = true
			due = append(due, id)
		}
	}
	return due
}

// checkSchedule decides what a task does now, and starts at most one of its
// automations. checking keeps it from running twice at a time.
func (m *Manager) checkSchedule(id string, now time.Time) {
	defer func() {
		m.mu.Lock()
		delete(m.checking, id)
		m.mu.Unlock()
	}()
	m.mu.Lock()
	saved := m.schedules[id]
	if saved == nil || !saved.Enabled {
		m.mu.Unlock()
		return
	}
	if m.working(saved) {
		later := now.Add(recheck).UTC()
		saved.NextCheckAt = &later // Its end brings this forward.
		m.touchSchedule(saved)
		m.mu.Unlock()
		return
	}
	s := *saved
	m.mu.Unlock()

	due := now
	if s.Trigger == nil && s.DueAt != nil {
		due = *s.DueAt
		for {
			next, err := s.next(due)
			if err != nil || next.After(now) {
				break
			}
			due = next
		}
	}
	checks := s.evaluate(due, now, m.usageOf(context.Background(), s, now))
	type choice struct {
		account AccountRef
		err     error
	}
	usable := map[[2]string]choice{}
	for _, check := range checks {
		for _, entry := range s.Automations {
			account, err := m.usableAccount(s, entry, check.Scope)
			usable[[2]string{check.Scope, entry.ID}] = choice{account, err}
		}
	}

	m.mu.Lock()
	saved = m.schedules[id]
	if saved == nil || !saved.Enabled || saved.Revision != s.Revision || m.working(saved) {
		m.mu.Unlock()
		return
	}
	saved.Runs = cloneRuns(saved.Runs)
	open := make([]bool, len(checks))
	for index := range checks {
		// An occurrence that was missed by much waits for the next one.
		late := s.Trigger == nil && now.Sub(due) > catchUp
		open[index] = saved.admit(&checks[index], now, late)
	}
	var chosen *launch
	for _, entry := range saved.Automations {
		for index := range checks {
			check := &checks[index]
			if chosen != nil || !open[index] || !saved.pending(entry, check.Scope) {
				continue
			}
			use := usable[[2]string{check.Scope, entry.ID}]
			if use.err != nil {
				open[index], check.Decision, check.Reason = false, Unknown, entry.Name+": "+use.err.Error()
				check.Next = earliest(now.Add(recheck), check.Ends).UTC()
				continue
			}
			chosen = &launch{schedule: id, scope: check.Scope, occurrence: check.Occurrence, revision: s.Revision, entry: entry, account: use.account}
			saved.begin(*check, now).entry(entry.ID).State = entryStarting
		}
	}
	next := checks[0].Next
	for _, check := range checks {
		next = earliest(next, check.Next)
		// Only changes: a pending check repeats. The reason may name a task.
		if !slices.ContainsFunc(saved.Checks, func(old Check) bool {
			return old.Scope == check.Scope && old.Decision == check.Decision && old.Occurrence == check.Occurrence
		}) {
			m.log.Debug("schedule.checked", "schedule", id, "scope", check.Scope, "decision", check.Decision, "occurrence", check.Occurrence)
		}
	}
	saved.Checks, saved.NextCheckAt = checks, &next
	if s.Trigger == nil {
		saved.DueAt = &due
	}
	m.touchSchedule(saved)
	m.mu.Unlock()
	if chosen != nil {
		m.start(*chosen, now)
	}
}

// admit reports whether a scope may start an entry now, and closes or pauses
// the run it has.
func (s *Schedule) admit(check *Check, now time.Time, late bool) bool {
	run := s.run(check.Scope)
	active := run != nil && run.State == runActive
	if active && (!now.Before(run.Ends) || check.Occurrence != "" && check.Occurrence != run.Occurrence) {
		run.stop(runExpired, "The time for the rest of the list has passed.")
		active = false
	}
	switch {
	case active && check.Decision == Eligible:
		run.Reason, run.Retries = "", 0
		return true
	case active && check.Decision == Skipped:
		run.stop(runStopped, check.Reason)
		check.Next = run.Ends
	case active:
		// Usage follows a turn within moments, or not until there is more.
		run.Reason = check.Reason
		check.Next = earliest(now.Add(min(recheck, 5*time.Second<<min(run.Retries, 6))), run.Ends).UTC()
		run.Retries++
	case run != nil && run.Occurrence == check.Occurrence:
		check.Next = check.Ends // It has had this occurrence.
	case late && check.Decision != Skipped:
		check.Decision, check.Reason, check.Next = Skipped, "mindctl was not running at that time.", check.Ends
	default:
		return check.Decision == Eligible
	}
	return false
}

// pending reports whether an entry is still to run for a scope.
func (s *Schedule) pending(entry Automation, scope string) bool {
	if run := s.run(scope); run != nil && run.State == runActive {
		listed := run.entry(entry.ID)
		return listed != nil && listed.State == entryPending
	}
	return len(s.accountsOf(entry, scope)) > 0
}

// begin returns the scope's active run, or starts the one a check allows.
func (s *Schedule) begin(check Check, now time.Time) *Run {
	run := s.run(check.Scope)
	if run != nil && run.State == runActive {
		return run
	}
	started := Run{Scope: check.Scope, Occurrence: check.Occurrence, State: runActive, StartedAt: now.UTC(), Ends: check.Ends}
	for _, entry := range s.Automations {
		if len(s.accountsOf(entry, check.Scope)) > 0 {
			started.Entries = append(started.Entries, RunEntry{ID: entry.ID, Name: entry.Name, State: entryPending})
		}
	}
	if run == nil {
		s.Runs = append(s.Runs, started)
	} else {
		*run = started
	}
	return s.run(check.Scope)
}

// working reports whether a thread of the task still works or waits for an
// answer, and gives up on entries whose thread was lost. The caller holds mu.
func (m *Manager) working(s *Schedule) bool {
	busy := func(id string) bool {
		t := m.threads[id]
		return t != nil && (t.Status != StatusIdle || len(t.Queue) > 0 && !t.Paused && t.Turn == 0)
	}
	if busy(s.LastThread) {
		return true
	}
	for _, run := range s.Runs {
		for _, entry := range run.Entries {
			if entry.State != entryStarting && entry.State != entryRunning {
				continue
			}
			if entry.State == entryRunning && busy(entry.ThreadID) {
				return true
			}
			// It may have done some of its work, so it is not repeated.
			m.finishEntry(s, run.Scope, entry.ID, "It is not known whether it finished. Look at its thread.")
		}
	}
	return false
}

// finishEntry records the end of an entry, with why it failed if it did. The
// caller holds mu.
func (m *Manager) finishEntry(s *Schedule, scope, id, problem string) {
	s.Runs = cloneRuns(s.Runs)
	run := s.run(scope)
	entry := run.entry(id)
	entry.State = entryDone
	if problem != "" {
		entry.State, s.Error = entryFailed, entry.Name+": "+problem
	}
	if run.State == runActive {
		switch {
		case problem != "":
			run.stop(runStopped, s.Error)
		case !slices.ContainsFunc(run.Entries, func(e RunEntry) bool { return e.State == entryPending }):
			run.stop(runDone, "")
		}
	}
	if s.Enabled {
		now := time.Now().UTC()
		s.NextCheckAt = &now
	}
	m.touchSchedule(s)
}

// settleEntry ends the entry that a thread's first turn was for. The caller
// holds mu.
func (m *Manager) settleEntry(t *thread, result turnResult) {
	if t.Account == nil || t.Turn != 1 {
		return
	}
	problem := result.Error
	switch {
	case problem != "":
	case result.Interrupted:
		problem = "It was stopped."
	case !t.routed:
		problem = "Its agent did not use this router, so its account is not certain."
	}
	for _, s := range m.schedules {
		for _, run := range s.Runs {
			for _, entry := range run.Entries {
				if entry.ThreadID == t.ID && entry.State == entryRunning {
					m.finishEntry(s, run.Scope, entry.ID, problem)
					return
				}
			}
		}
	}
}

// start claims an entry and starts its thread. Whatever fails before the
// thread has its message stops the run, and is never tried twice.
func (m *Manager) start(l launch, now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), usageTimeout)
	defer cancel()
	claimed, err := m.store.ClaimScheduleEntry(ctx, storage.ScheduleClaim{
		ScheduleID: l.schedule, Scope: l.scope, Occurrence: l.occurrence, EntryID: l.entry.ID, At: now,
	})
	switch {
	case err != nil:
		m.abandon(l, "It could not be saved: "+err.Error())
		return
	case !claimed:
		m.log.Debug("schedule.claimed.before", "schedule", l.schedule, "scope", l.scope, "occurrence", l.occurrence, "entry", l.entry.ID)
		m.abandon(l, "It was started before. Look at its thread.")
		return
	}
	created, err := m.createAutomation(l.entry, l.account)
	if err != nil {
		m.abandon(l, err.Error())
		return
	}
	m.mu.Lock()
	s := m.schedules[l.schedule]
	var run *Run
	if s != nil {
		s.Runs = cloneRuns(s.Runs)
		run = s.run(l.scope)
	}
	if s == nil || !s.Enabled || s.Revision != l.revision || run == nil || run.State != runActive {
		m.mu.Unlock()
		m.abandon(l, "The task was changed before it started.")
		_ = m.DeleteThread(created.ID, true) // It has no work yet.
		return
	}
	entry := run.entry(l.entry.ID)
	entry.State, entry.ThreadID = entryRunning, created.ID
	s.LastThread, s.Error = created.ID, ""
	m.touchSchedule(s)
	m.mu.Unlock()
	if err := m.flush(); err != nil {
		m.abandon(l, "It could not be saved: "+err.Error())
		return
	}
	m.log.Debug("schedule.started", "schedule", l.schedule, "scope", l.scope, "occurrence", l.occurrence, "entry", l.entry.ID, "thread", created.ID)
	// Once queued it runs, also when saving that failed. settle ends it.
	_, _ = m.Send(created.ID, Message{Text: l.entry.Prompt}, false)
}

func (m *Manager) abandon(l launch, problem string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.schedules[l.schedule]; s != nil {
		if run := s.run(l.scope); run != nil && run.entry(l.entry.ID) != nil {
			m.finishEntry(s, l.scope, l.entry.ID, problem)
		}
	}
}

func (m *Manager) createAutomation(entry Automation, account AccountRef) (Thread, error) {
	created, err := m.CreateThread(NewThread{ProjectID: entry.ProjectID, Settings: entry.Settings, Account: &account})
	if err != nil {
		return Thread{}, err
	}
	return created, m.UpdateThread(created.ID, Changes{Title: &entry.Name})
}

// RunAutomation starts one automation of a usage-aware task now, whatever its
// conditions say. It does not count as a run of the list.
func (m *Manager) RunAutomation(id, automation string, account *AccountRef) (Thread, error) {
	m.mu.Lock()
	saved := m.schedules[id]
	if saved == nil {
		m.mu.Unlock()
		return Thread{}, errNoSchedule
	}
	if m.checking[id] || m.working(saved) {
		m.mu.Unlock()
		return Thread{}, fail("the task is already working; wait for it to finish")
	}
	m.checking[id] = true
	s := *saved
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.checking, id)
		m.mu.Unlock()
	}()
	index := slices.IndexFunc(s.Automations, func(entry Automation) bool { return entry.ID == automation })
	if index < 0 {
		return Thread{}, fail("choose one of the task's automations to run")
	}
	entry := s.Automations[index]
	allowed := s.accountsOf(entry, ScopeCombined)
	if account == nil && len(allowed) > 0 {
		account = &allowed[0]
	}
	if account == nil || !slices.Contains(allowed, *account) {
		return Thread{}, fail("choose one of the automation's accounts")
	}
	if err := m.canUse(entry.Settings, *account); err != nil {
		return Thread{}, err
	}
	created, err := m.createAutomation(entry, *account)
	if err != nil {
		return Thread{}, err
	}
	m.mu.Lock()
	if saved := m.schedules[id]; saved != nil {
		saved.LastThread, saved.Error = created.ID, ""
		m.touchSchedule(saved)
	}
	m.mu.Unlock()
	_, err = m.Send(created.ID, Message{Text: entry.Prompt}, false)
	return created, err
}

// Preview is what a task would do if it were checked now.
type Preview struct {
	Checks []Check `json:"checks"`
	// Order is what would start, one after the other, as long as the
	// conditions hold after each. It is also the most that can.
	Order []PreviewEntry `json:"order"`
}

// PreviewEntry is one automation that would start.
type PreviewEntry struct {
	Scope   string     `json:"scope"`
	Name    string     `json:"name"`
	Account AccountRef `json:"account"`
}

// PreviewSchedule checks a task, saved or not, without starting or saving
// anything.
func (m *Manager) PreviewSchedule(ctx context.Context, s Schedule) (Preview, error) {
	if !s.usageAware() {
		return Preview{}, fail("only a task with conditions can be checked")
	}
	if err := m.checkSchedulable(ctx, &s); err != nil {
		return Preview{}, err
	}
	m.mu.Lock()
	s.Runs = nil
	if saved := m.schedules[s.ID]; saved != nil {
		s.Runs = cloneRuns(saved.Runs)
	}
	m.mu.Unlock()
	now := time.Now()
	checks := s.evaluate(now, now, m.usageOf(ctx, s, now))
	preview := Preview{Checks: checks, Order: []PreviewEntry{}}
	open := make([]bool, len(checks))
	for index := range checks {
		// As a check at a time of its own, which a clock schedule is not at.
		open[index] = checks[index].Decision == Eligible
		if run := s.run(checks[index].Scope); run != nil && run.Occurrence == checks[index].Occurrence && run.State != runActive {
			open[index], checks[index].Reason = false, "The list has already run for this period."
		}
	}
	for _, entry := range s.Automations {
		for index, check := range checks {
			if !open[index] || !s.pending(entry, check.Scope) {
				continue
			}
			if account, err := m.usableAccount(s, entry, check.Scope); err == nil {
				preview.Order = append(preview.Order, PreviewEntry{Scope: check.Scope, Name: entry.Name, Account: account})
			}
		}
	}
	return preview, nil
}

// UsageAccounts lists the accounts that tasks can check.
func (m *Manager) UsageAccounts(ctx context.Context) ([]UsageAccount, error) {
	if m.usage == nil {
		return []UsageAccount{}, nil
	}
	return m.usage.Accounts(ctx)
}
