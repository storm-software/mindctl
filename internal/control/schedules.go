package control

import (
	"cmp"
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // Schedules name time zones, which not every machine knows.
)

// catchUp is how late a task still runs, after the machine slept or mindctl
// was not running. A task missed by more waits for its next time.
const catchUp = 12 * time.Hour

// Schedule starts a thread with the same prompt again and again.
type Schedule struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Prompt    string   `json:"prompt"`
	ProjectID string   `json:"projectId"`
	Settings  Settings `json:"settings"`
	// Repeat is hourly, daily, weekdays or weekly.
	Repeat string `json:"repeat"`
	// Time is when it runs, as 15:04 in Zone. Hourly tasks run on the hour.
	Time string `json:"time,omitempty"`
	// Weekday is the day a weekly task runs, from 0 for Sunday.
	Weekday int `json:"weekday"`
	// Zone is an IANA time zone. Without one it is this machine's.
	Zone    string `json:"zone,omitempty"`
	Enabled bool   `json:"enabled"`

	NextRunAt *time.Time `json:"nextRunAt,omitempty"`
	// LastThread is the thread of the latest run.
	LastThread string `json:"lastThread,omitempty"`
	// Error is why the latest run did not start.
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"createdAt"`

	// A usage-aware task has the fields below, and a list of automations in
	// place of its own prompt, project and settings.

	// Trigger replaces Repeat and Time.
	Trigger *PeriodEnd `json:"trigger,omitempty"`
	// Conditions must all hold.
	Conditions []Condition `json:"conditions,omitempty"`
	// Limit is empty or LimitMonth.
	Limit       string       `json:"limit,omitempty"`
	Automations []Automation `json:"automations,omitempty"`
	Targets     []Target     `json:"targets,omitempty"`
	ScopeMode   string       `json:"scopeMode,omitempty"`
	// Revision counts the changes to a usage-aware task. A change must name the
	// one it was made to, which clients that do not know these fields cannot.
	Revision int `json:"revision,omitempty"`
	// NextCheckAt and Checks belong to the server. NextRunAt stays empty, so a
	// mindctl that does not know conditions never runs the task without them.
	NextCheckAt *time.Time `json:"nextCheckAt,omitempty"`
	Checks      []Check    `json:"checks,omitempty"`
	// DueAt is the time that a clock schedule was last checked for.
	DueAt *time.Time `json:"dueAt,omitempty"`
	Runs  []Run      `json:"runs,omitempty"`
}

func (s Schedule) zone() (*time.Location, error) {
	if s.Zone == "" {
		return time.Local, nil
	}
	return time.LoadLocation(s.Zone)
}

// next returns the first time after now that the task is due.
func (s Schedule) next(now time.Time) (time.Time, error) {
	zone, err := s.zone()
	if err != nil {
		return time.Time{}, fail("unknown time zone " + s.Zone)
	}
	local := now.In(zone)
	if s.Repeat == "hourly" {
		into := time.Duration(local.Minute())*time.Minute + time.Duration(local.Second())*time.Second + time.Duration(local.Nanosecond())
		return now.Add(time.Hour - into).UTC(), nil
	}
	clock, err := time.Parse("15:04", s.Time)
	if err != nil {
		return time.Time{}, fail("the time must look like 09:00")
	}
	for day := range 9 {
		at := time.Date(local.Year(), local.Month(), local.Day()+day, clock.Hour(), clock.Minute(), 0, 0, zone)
		if !at.After(now) {
			continue
		}
		switch {
		case s.Repeat == "daily",
			s.Repeat == "weekdays" && at.Weekday() != time.Saturday && at.Weekday() != time.Sunday,
			s.Repeat == "weekly" && int(at.Weekday()) == s.Weekday:
			return at.UTC(), nil
		}
	}
	return time.Time{}, fail("choose hourly, daily, weekdays or weekly, and a day from 0 to 6")
}

var (
	errNoSchedule  = &Error{NotFound: true, Message: "scheduled task not found"}
	errOldSchedule = &Error{Message: "the scheduled task was changed elsewhere, or this app is too old to edit it; reload and try again"}
)

// SaveSchedule adds a task, or changes the one with its ID.
func (m *Manager) SaveSchedule(s Schedule) (Schedule, error) {
	aware := s.usageAware()
	if err := m.checkSchedulable(context.Background(), &s); err != nil {
		return Schedule{}, err
	}
	next, err := s.firstCheck(time.Now())
	if err != nil {
		return Schedule{}, err
	}
	s.NextRunAt, s.NextCheckAt, s.Checks, s.DueAt, s.Runs = nil, nil, nil, nil, nil
	if aware && s.Trigger == nil {
		s.DueAt = &next
	}
	switch {
	case s.Enabled && aware:
		s.NextCheckAt = &next
	case s.Enabled:
		s.NextRunAt = &next
	}
	m.mu.Lock()
	revision := 0
	if s.ID == "" {
		s.ID, s.CreatedAt, s.LastThread = rand.Text(), time.Now().UTC(), ""
	} else if old := m.schedules[s.ID]; old == nil {
		m.mu.Unlock()
		return Schedule{}, errNoSchedule
	} else if s.Revision != old.Revision {
		m.mu.Unlock()
		return Schedule{}, errOldSchedule
	} else {
		s.CreatedAt, s.LastThread, revision = old.CreatedAt, old.LastThread, old.Revision
		if aware {
			s.Checks, s.Runs = old.Checks, stoppedRuns(old.Runs)
		}
	}
	if s.Revision = revision; aware || revision > 0 {
		s.Revision++
	}
	s.Error = ""
	saved := s
	m.schedules[s.ID] = &saved
	m.touchSchedule(&saved)
	m.mu.Unlock()
	return s, m.flush()
}

// checkSchedulable checks and completes what a client sends.
func (m *Manager) checkSchedulable(ctx context.Context, s *Schedule) error {
	s.Name, s.Prompt = strings.TrimSpace(s.Name), strings.TrimSpace(s.Prompt)
	if s.Name == "" {
		return fail("the task needs a name")
	}
	if s.usageAware() {
		if m.usage == nil {
			return fail("this machine cannot check account usage")
		}
		ctx, cancel := context.WithTimeout(ctx, usageTimeout)
		defer cancel()
		known, err := m.usage.Accounts(ctx)
		if err != nil {
			return err
		}
		if err := s.prepareUsage(known); err != nil {
			return err
		}
	}
	for _, entry := range s.entries() {
		if err := checkMessage(Message{Text: entry.Prompt}); err != nil {
			return err
		}
		if err := m.checkSettings(entry.Settings); err != nil {
			return err
		}
		if _, err := m.project(entry.ProjectID); err != nil {
			return err
		}
		if !s.usageAware() {
			continue
		}
		if s.ScopeMode == ScopeCombined {
			if _, err := m.usableAccount(*s, entry, ScopeCombined); err != nil {
				return fail(entry.Name + ": " + err.Error())
			}
			continue
		}
		for _, account := range s.accountsOf(entry, ScopeCombined) {
			if err := m.canUse(entry.Settings, account); err != nil {
				return fail(entry.Name + ": " + err.Error())
			}
		}
	}
	return nil
}

// touchSchedule saves and announces a change. The caller holds mu.
func (m *Manager) touchSchedule(s *Schedule) {
	m.dirty[document{"schedule", "", s.ID}] = true
	m.publish("", map[string]any{"type": "schedule", "schedule": *s})
}

// DeleteSchedule removes a task. The threads it started stay.
func (m *Manager) DeleteSchedule(id string) error {
	m.mu.Lock()
	if m.schedules[id] == nil {
		m.mu.Unlock()
		return errNoSchedule
	}
	m.dropSchedule(id)
	m.mu.Unlock()
	return m.flush()
}

func (m *Manager) dropSchedule(id string) {
	delete(m.schedules, id)
	m.dirty[document{"schedule", "", id}] = true
	m.publish("", map[string]any{"type": "scheduleDeleted", "id": id})
}

// dropAutomations removes a project's automations, and the tasks that have no
// other. The caller holds mu.
func (m *Manager) dropAutomations(projectID string) {
	for _, s := range m.schedules {
		all := s.entries()
		// Copied, because subscribers and callers may hold the old list.
		kept := slices.DeleteFunc(slices.Clone(all), func(entry Automation) bool { return entry.ProjectID == projectID })
		switch len(kept) {
		case len(all):
		case 0:
			m.dropSchedule(s.ID)
		default:
			s.Automations, s.Runs = kept, stoppedRuns(s.Runs)
			s.Revision++
			m.touchSchedule(s)
		}
	}
}

// RunSchedule runs a task now, and returns the thread it started.
func (m *Manager) RunSchedule(id string) (Thread, error) {
	m.mu.Lock()
	saved := m.schedules[id]
	if saved == nil {
		m.mu.Unlock()
		return Thread{}, errNoSchedule
	}
	s := *saved
	m.mu.Unlock()
	if s.usageAware() {
		return Thread{}, fail("this task runs a list of automations, choose one to run")
	}
	started, err := m.startScheduled(s)
	m.mu.Lock()
	if saved := m.schedules[id]; saved != nil {
		if saved.Error = ""; err != nil {
			saved.Error = err.Error()
		} else {
			saved.LastThread = started.ID
		}
		m.touchSchedule(saved)
	}
	m.mu.Unlock()
	if err != nil {
		return Thread{}, err
	}
	return started, m.flush()
}

func (m *Manager) startScheduled(s Schedule) (Thread, error) {
	started, err := m.CreateThread(NewThread{ProjectID: s.ProjectID, Settings: s.Settings})
	if err != nil {
		return Thread{}, err
	}
	if err := m.UpdateThread(started.ID, Changes{Title: &s.Name}); err != nil {
		return Thread{}, err
	}
	_, err = m.Send(started.ID, Message{Text: s.Prompt}, false)
	return started, err
}

// runDue starts the tasks whose time has come.
func (m *Manager) runDue(now time.Time) {
	m.mu.Lock()
	due := []string{}
	for _, s := range m.schedules {
		if !s.Enabled || s.NextRunAt == nil || s.NextRunAt.After(now) {
			continue
		}
		late := now.Sub(*s.NextRunAt)
		next, err := s.next(now)
		if err != nil { // The time zone was checked when it was saved.
			s.Enabled, s.NextRunAt, s.Error = false, nil, err.Error()
			m.touchSchedule(s)
			continue
		}
		s.NextRunAt = &next
		// A run that still goes on, or waits for an answer, is not repeated.
		last := m.threads[s.LastThread]
		if late <= catchUp && (last == nil || last.Status == StatusIdle) {
			due = append(due, s.ID)
		}
		m.touchSchedule(s)
	}
	checks := m.dueChecks(now)
	m.mu.Unlock()
	for _, id := range checks {
		m.background(func() { m.checkSchedule(id, now) })
	}
	for _, id := range due {
		m.background(func() { _, _ = m.RunSchedule(id) }) // It keeps its error.
	}
}

func (m *Manager) scheduleList() []Schedule {
	schedules := []Schedule{}
	for _, s := range m.schedules {
		schedules = append(schedules, *s)
	}
	slices.SortFunc(schedules, func(a, b Schedule) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return schedules
}
