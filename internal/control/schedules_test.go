package control

import (
	"strings"
	"testing"
	"time"
)

func TestScheduleTimes(t *testing.T) {
	at := func(text string) time.Time {
		parsed, err := time.Parse(time.RFC3339, text)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	const york = "America/New_York"
	for _, test := range []struct {
		name      string
		schedule  Schedule
		now, next string
	}{
		{"later today", Schedule{Repeat: "daily", Time: "09:00", Zone: york}, "2026-12-25T08:59:59-05:00", "2026-12-25T09:00:00-05:00"},
		{"exactly due", Schedule{Repeat: "daily", Time: "09:00", Zone: york}, "2026-12-25T09:00:00-05:00", "2026-12-26T09:00:00-05:00"},
		{"over a weekend", Schedule{Repeat: "weekdays", Time: "09:00", Zone: york}, "2026-12-25T10:00:00-05:00", "2026-12-28T09:00:00-05:00"},
		{"the same weekday", Schedule{Repeat: "weekly", Weekday: 5, Time: "09:00", Zone: york}, "2026-12-25T10:00:00-05:00", "2027-01-01T09:00:00-05:00"},
		{"Sunday", Schedule{Repeat: "weekly", Time: "09:00", Zone: york}, "2026-12-25T10:00:00-05:00", "2026-12-27T09:00:00-05:00"},
		{"across daylight saving", Schedule{Repeat: "daily", Time: "09:00", Zone: york}, "2026-03-07T10:00:00-05:00", "2026-03-08T09:00:00-04:00"},
		{"on the hour", Schedule{Repeat: "hourly", Zone: york}, "2026-12-25T08:59:59-05:00", "2026-12-25T09:00:00-05:00"},
		{"on a zone's own hour", Schedule{Repeat: "hourly", Zone: "Asia/Kolkata"}, "2026-12-25T08:10:00+05:30", "2026-12-25T09:00:00+05:30"},
	} {
		if next, err := test.schedule.next(at(test.now)); err != nil || !next.Equal(at(test.next)) {
			t.Errorf("%s: %v, %v", test.name, next, err)
		}
	}
	for _, bad := range []Schedule{
		{Repeat: "yearly", Time: "09:00"}, {Repeat: "daily", Time: "9 am"}, {Repeat: "daily"},
		{Repeat: "weekly", Weekday: 7, Time: "09:00"}, {Repeat: "daily", Time: "09:00", Zone: "Mars/Base"},
	} {
		if _, err := bad.next(time.Now()); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestSchedulesRun(t *testing.T) {
	fakeOnPath(t)
	store, dir := testStore(t), t.TempDir()
	m := testManager(t, store, dir)
	project, err := m.AddProject(testRepository(t), "")
	if err != nil {
		t.Fatal(err)
	}
	task := Schedule{Name: "Triage", Prompt: "hello", ProjectID: project.ID, Settings: claude, Repeat: "daily", Time: "09:00", Zone: "UTC", Enabled: true}
	for name, spoil := range map[string]func(*Schedule){
		"no name": func(s *Schedule) { s.Name = " " }, "no prompt": func(s *Schedule) { s.Prompt = "" },
		"no project": func(s *Schedule) { s.ProjectID = "x" }, "bad settings": func(s *Schedule) { s.Settings.Model = "--flag" },
		"unknown task": func(s *Schedule) { s.ID = "x" },
	} {
		bad := task
		if spoil(&bad); func() error { _, err := m.SaveSchedule(bad); return err }() == nil {
			t.Errorf("saved a task with %s", name)
		}
	}
	task, err = m.SaveSchedule(task)
	if err != nil || task.NextRunAt == nil {
		t.Fatalf("%+v, %v", task, err)
	}
	current := func(m *Manager) Schedule {
		m.mu.Lock()
		defer m.mu.Unlock()
		return *m.schedules[task.ID]
	}
	count := func(m *Manager) int {
		m.mu.Lock()
		defer m.mu.Unlock()
		return len(m.threads)
	}
	ran := func(previous string) Schedule {
		t.Helper()
		for range 1000 {
			if now := current(m); now.LastThread != previous {
				return now
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("the task did not run")
		return Schedule{}
	}

	due := *task.NextRunAt
	m.runDue(due.Add(-time.Second))
	if count(m) != 0 {
		t.Fatal("ran early")
	}
	m.runDue(due)
	first := ran("")
	if !first.NextRunAt.Equal(due.Add(24 * time.Hour)) {
		t.Fatalf("next run %v after %v", first.NextRunAt, due)
	}
	thread, items := eventually(t, m, first.LastThread, "the turn", turns(1))
	if thread.Title != "Triage" || !strings.Contains(last(items, "assistant").Text, "hello") {
		t.Fatalf("thread = %+v", thread)
	}

	// A machine that slept through it for too long waits for the next time.
	m.runDue(first.NextRunAt.Add(catchUp + time.Minute))
	if now := current(m); now.LastThread != first.LastThread || !now.NextRunAt.After(*first.NextRunAt) || count(m) != 1 {
		t.Fatalf("a long missed task ran: %+v", now)
	}

	// A run that still waits for an answer is not repeated.
	task.Prompt = "write"
	if _, err := m.SaveSchedule(task); err != nil {
		t.Fatal(err)
	}
	started, err := m.RunSchedule(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, m, started.ID, "an approval", waiting)
	m.runDue(*current(m).NextRunAt)
	time.Sleep(50 * time.Millisecond)
	if count(m) != 2 {
		t.Fatal("a second run started beside the first")
	}

	// It survives a restart, and goes with its project.
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = testManager(t, store, dir)
	if saved := current(m); saved.Name != "Triage" || saved.LastThread != started.ID {
		t.Fatalf("saved = %+v", saved)
	}
	task.Enabled = false
	if saved, err := m.SaveSchedule(task); err != nil || saved.NextRunAt != nil {
		t.Fatalf("paused = %+v, %v", saved, err)
	}
	if err := m.DeleteProject(project.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RunSchedule(task.ID); err == nil {
		t.Fatal("the task outlived its project")
	}
}
