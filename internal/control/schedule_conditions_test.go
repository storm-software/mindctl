package control

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

var (
	accountA = AccountRef{"anthropic", "a"}
	accountB = AccountRef{"openai", "b"}
	accountC = AccountRef{"anthropic", "c"}
	accountD = AccountRef{"anthropic", "d"}
)

func moment(t *testing.T, text string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// remainingTask runs in the final 12 hours of a 7d allowance with over 75% left.
func remainingTask(accounts ...AccountRef) Schedule {
	s := Schedule{Zone: "UTC", ScopeMode: ScopeEach, Trigger: &PeriodEnd{PeriodAllowance, 12 * 60}, Conditions: []Condition{{ConditionRemaining, "75"}}}
	for _, account := range accounts {
		s.Targets = append(s.Targets, Target{account, "7d"})
	}
	return s
}

func TestRemainingAllowance(t *testing.T) {
	const end = "2027-01-01T18:00:00Z" // a Friday
	for _, test := range []struct {
		name, now string
		used      float64
		seen      time.Duration // how long ago
		decision  string
		next      string
	}{
		{"76% at the opening", "2027-01-01T06:00:00Z", 24, 0, Eligible, "2027-01-01T06:05:00Z"},
		{"exactly 75%", "2027-01-01T06:00:00Z", 25, 0, Skipped, "2027-01-01T06:05:00Z"},
		{"just over 75%", "2027-01-01T06:00:00Z", 24.9999, 0, Eligible, "2027-01-01T06:05:00Z"},
		{"a minute early", "2027-01-01T05:59:00Z", 24, 0, Skipped, "2027-01-01T06:00:00Z"},
		{"early, seen long ago", "2026-12-30T06:00:00Z", 24, 24 * time.Hour, Skipped, "2027-01-01T06:00:00Z"},
		{"the last minutes", "2027-01-01T17:58:00Z", 24, 0, Eligible, end},
		{"at the end", end, 24, 0, Unknown, "2027-01-01T18:05:00Z"},
		{"just fresh", "2027-01-01T06:00:00Z", 24, maxObservation, Eligible, "2027-01-01T06:05:00Z"},
		{"stale", "2027-01-01T06:00:00Z", 24, maxObservation + 1, Unknown, "2027-01-01T06:05:00Z"},
		{"from the future", "2027-01-01T06:00:00Z", 24, -time.Second, Unknown, "2027-01-01T06:05:00Z"},
		{"not a number", "2027-01-01T06:00:00Z", math.NaN(), 0, Unknown, "2027-01-01T06:05:00Z"},
	} {
		now, s := moment(t, test.now), remainingTask(accountA)
		usage := UsageSnapshot{Allowances: map[Target]Allowance{
			s.Targets[0]: {Period: "p", End: moment(t, end), UsedPercent: test.used, ObservedAt: now.Add(-test.seen)},
		}}
		got := s.evaluate(time.Time{}, now, usage)[0]
		if got.Decision != test.decision || !got.Next.Equal(moment(t, test.next)) || got.Occurrence != "7d:p" || got.Reason == "" {
			t.Errorf("%s: %+v", test.name, got)
		}
	}
	s := remainingTask(accountA)
	// A provider that is asked for the check answers after the check began.
	began := moment(t, "2027-01-01T06:00:00Z")
	if got := s.evaluate(time.Time{}, began, UsageSnapshot{At: began.Add(2 * time.Second), Allowances: map[Target]Allowance{
		s.Targets[0]: {Period: "p", End: moment(t, end), UsedPercent: 24, ObservedAt: began.Add(time.Second)},
	}})[0]; got.Decision != Eligible {
		t.Errorf("read during the check: %+v", got)
	}
	if got := s.evaluate(time.Time{}, time.Now(), UsageSnapshot{})[0]; got.Decision != Unknown || got.Occurrence != "" {
		t.Errorf("nothing reported: %+v", got)
	}
	// 0.29 * 100 is 28.999999999999996, which must not count as over 71% left.
	now, share := moment(t, "2027-01-01T06:00:00Z"), 0.29
	s.Conditions[0].Value = "71"
	usage := UsageSnapshot{Allowances: map[Target]Allowance{s.Targets[0]: {Period: "p", End: moment(t, end), UsedPercent: share * 100, ObservedAt: now}}}
	if got := s.evaluate(time.Time{}, now, usage)[0]; got.Decision != Skipped {
		t.Errorf("binary noise decided: %+v", got)
	}
}

func TestEachAccountHasItsOwnPeriod(t *testing.T) {
	now, s := moment(t, "2027-01-01T06:00:00Z"), remainingTask(accountA, accountB)
	usage := UsageSnapshot{Allowances: map[Target]Allowance{
		s.Targets[0]: {Period: "a", End: now.Add(time.Hour), UsedPercent: 20, ObservedAt: now},
		s.Targets[1]: {Period: "b", End: now.Add(48 * time.Hour), UsedPercent: 10, ObservedAt: now},
	}}
	got := s.evaluate(time.Time{}, now, usage)
	if len(got) != 2 || got[0].Scope != "anthropic/a" || got[0].Decision != Eligible ||
		got[1].Scope != "openai/b" || got[1].Decision != Skipped || !got[1].Next.Equal(now.Add(36*time.Hour)) {
		t.Fatalf("%+v", got)
	}
}

func TestMonthlySpend(t *testing.T) {
	const york = "America/New_York"
	month := moment(t, "2026-12-01T00:00:00-05:00")
	daily := Schedule{Repeat: "daily", Time: "09:00", Zone: york, ScopeMode: ScopeEach, Targets: []Target{{AccountRef: accountA}}, Conditions: []Condition{{ConditionSpend, "100"}}}
	due := moment(t, "2026-12-25T09:00:00-05:00")
	tomorrow := due.Add(24 * time.Hour)
	for _, test := range []struct {
		name     string
		now      time.Time
		spend    Spend
		decision string
		next     time.Time
	}{
		{"$99.99", due, Spend{Since: month, MicroUSD: 99_990_000}, Eligible, tomorrow},
		{"a fraction of a cent below", due, Spend{Since: month, MicroUSD: 99_999_999}, Eligible, tomorrow},
		{"$100", due, Spend{Since: month, MicroUSD: 100_000_000}, Skipped, tomorrow},
		{"nothing spent", due, Spend{Since: month}, Eligible, tomorrow},
		{"early", due.Add(-time.Second), Spend{Since: month}, Skipped, due},
		{"incomplete", due, Spend{Since: month, Uncovered: "a price is missing."}, Unknown, due.Add(recheck)},
		{"incomplete for long", due.Add(retryUnknown), Spend{Since: month, Uncovered: "a price is missing."}, Unknown, tomorrow},
		{"another month's", due, Spend{Since: moment(t, "2026-12-01T00:00:00Z")}, Unknown, due.Add(recheck)},
	} {
		got := daily.evaluate(due, test.now, UsageSnapshot{Spend: map[AccountRef]Spend{accountA: test.spend}})[0]
		if got.Decision != test.decision || !got.Next.Equal(test.next) || got.Decision == Eligible && got.Occurrence != "2026-12-25T14:00:00Z" {
			t.Errorf("%s: %+v", test.name, got)
		}
	}
	if got := daily.evaluate(due, due, UsageSnapshot{})[0]; got.Decision != Unknown {
		t.Errorf("a missing record counted as nothing spent: %+v", got)
	}

	// Once a month, every day of a month is the same occurrence.
	daily.Limit = LimitMonth
	spent := UsageSnapshot{Spend: map[AccountRef]Spend{accountA: {Since: month}}}
	if got := daily.evaluate(due, due, spent)[0]; got.Occurrence != "month:2026-12" {
		t.Errorf("limited = %+v", got)
	}
	// A check of last month does not start this month's list.
	late := moment(t, "2026-12-31T23:59:00-05:00")
	if got := daily.evaluate(late, late.Add(2*time.Minute), spent)[0]; got.Decision != Skipped {
		t.Errorf("missed = %+v", got)
	}

	// Combined, the total counts, and one unknown member makes it unknown.
	daily.ScopeMode, daily.Targets = ScopeCombined, []Target{{AccountRef: accountA}, {AccountRef: accountB}}
	for _, test := range []struct {
		b        Spend
		decision string
	}{
		{Spend{Since: month, MicroUSD: 38_000_000}, Eligible}, {Spend{Since: month, MicroUSD: 41_000_000}, Skipped}, {Spend{Since: month, Uncovered: "x"}, Unknown},
	} {
		got := daily.evaluate(due, due, UsageSnapshot{Spend: map[AccountRef]Spend{accountA: {Since: month, MicroUSD: 60_000_000}, accountB: test.b}})
		if len(got) != 1 || got[0].Scope != ScopeCombined || got[0].Decision != test.decision {
			t.Errorf("combined with %+v: %+v", test.b, got)
		}
	}
}

func TestMonthEnd(t *testing.T) {
	for _, test := range []struct{ name, zone, now, decision, next string }{
		{"leap year", "UTC", "2028-02-29T12:00:00Z", Eligible, "2028-02-29T12:05:00Z"},
		{"before a leap day", "UTC", "2028-02-28T23:00:00Z", Skipped, "2028-02-29T12:00:00Z"},
		{"in its own zone", "Asia/Tokyo", "2026-12-31T03:00:00Z", Eligible, "2026-12-31T03:05:00Z"},
		{"a new year", "Asia/Tokyo", "2026-12-31T15:00:00Z", Skipped, "2027-01-31T03:00:00Z"},
		{"a month that clocks changed in", "America/New_York", "2026-03-31T15:59:00Z", Skipped, "2026-03-31T16:00:00Z"},
	} {
		s := Schedule{Zone: test.zone, Targets: []Target{{AccountRef: accountA}}, Trigger: &PeriodEnd{PeriodMonth, 12 * 60}}
		now := moment(t, test.now)
		if got := s.evaluate(time.Time{}, now, UsageSnapshot{})[0]; got.Decision != test.decision || !got.Next.Equal(moment(t, test.next)) {
			t.Errorf("%s: %+v", test.name, got)
		}
		first, err := s.firstCheck(now)
		if want := map[string]time.Time{Eligible: now, Skipped: moment(t, test.next)}[test.decision]; err != nil || !first.Equal(want) {
			t.Errorf("%s: first check %v, %v", test.name, first, err)
		}
	}
}

func TestMillionths(t *testing.T) {
	for text, want := range map[string]int64{"100": 100e6, "99.99": 99_990_000, "0.000001": 1, "0": 0} {
		if got, ok := millionths(text); !ok || got != want || decimal(got) != text {
			t.Errorf("%s: %d, %v, %s", text, got, ok, decimal(got))
		}
	}
	for _, text := range []string{"", ".5", "5.", "-1", "+1", "1e3", "1.0000001", "1,5", "NaN", "9999999999"} {
		if got, ok := millionths(text); ok {
			t.Errorf("accepted %q as %d", text, got)
		}
	}
}

func TestSaveUsageAwareSchedule(t *testing.T) {
	store, dir := testStore(t), t.TempDir()
	m := testManager(t, store, dir)
	project, err := m.AddProject(testRepository(t), "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.AddProject(testRepository(t), "")
	if err != nil {
		t.Fatal(err)
	}
	valid := func() Schedule {
		s := remainingTask(accountA, accountB)
		s.Name, s.Enabled = "Leftovers", true
		s.Automations = []Automation{
			{Name: "Review", Prompt: "review", ProjectID: project.ID, Settings: claude},
			{Name: "Docs", Prompt: "tidy", ProjectID: other.ID, Settings: claude, Targets: []AccountRef{accountB}},
		}
		return s
	}
	if _, err := m.SaveSchedule(valid()); err == nil {
		t.Fatal("saved a task whose usage this machine cannot check")
	}
	m.usage = &fakeUsage{kinds: map[AccountRef]string{accountA: "subscription", accountB: "subscription", accountC: "api", accountD: "api"}}
	clock := func(s *Schedule) { s.Trigger, s.Repeat, s.Time = nil, "daily", "09:00" }
	// Accounts C and D are charged per token.
	spend := func(s *Schedule) {
		clock(s)
		s.Conditions = []Condition{{ConditionSpend, "100"}}
		s.Targets = []Target{{AccountRef: accountC}, {AccountRef: accountD}}
		s.Automations[1].Targets = nil
	}
	for name, change := range map[string]func(*Schedule){
		"a prompt of its own":            func(s *Schedule) { s.Prompt = "x" },
		"no automations":                 func(s *Schedule) { s.Automations = nil },
		"no targets":                     func(s *Schedule) { s.Targets = nil },
		"no zone":                        func(s *Schedule) { s.Zone = "" },
		"an unknown zone":                func(s *Schedule) { s.Zone = "Mars/Base" },
		"an unknown scope":               func(s *Schedule) { s.ScopeMode = "any" },
		"an unknown condition":           func(s *Schedule) { s.Conditions[0].Kind = "luck" },
		"100% remaining":                 func(s *Schedule) { s.Conditions[0].Value = "100" },
		"the same condition twice":       func(s *Schedule) { s.Conditions = append(s.Conditions, s.Conditions[0]) },
		"a zero spend limit":             func(s *Schedule) { spend(s); s.Conditions[0].Value = "0.00" },
		"spend at an allowance's end":    func(s *Schedule) { s.Conditions = []Condition{{ConditionSpend, "100"}} },
		"an allowance at a month's end":  func(s *Schedule) { s.Trigger.Period = PeriodMonth },
		"combined percentages":           func(s *Schedule) { s.ScopeMode = ScopeCombined },
		"combined without a condition":   func(s *Schedule) { spend(s); s.ScopeMode, s.Conditions = ScopeCombined, nil },
		"no lead":                        func(s *Schedule) { s.Trigger.LeadMinutes = 0 },
		"a lead longer than the window":  func(s *Schedule) { s.Trigger.LeadMinutes = 7*24*60 + 1 },
		"a lead that overflows":          func(s *Schedule) { s.Trigger.LeadMinutes = math.MaxInt64 },
		"a period end and a time":        func(s *Schedule) { s.Repeat = "daily" },
		"no time at all":                 func(s *Schedule) { s.Trigger = nil },
		"an unknown limit":               func(s *Schedule) { clock(s); s.Limit = "decade" },
		"the billing period":             func(s *Schedule) { s.Targets[0].Allowance = allowanceBilling },
		"no allowance":                   func(s *Schedule) { s.Targets[0].Allowance = "" },
		"an unused allowance":            func(s *Schedule) { spend(s); s.Targets[0].Allowance = "7d" },
		"an account twice":               func(s *Schedule) { s.Targets[1] = Target{accountA, "5h"} },
		"an account of someone else":     func(s *Schedule) { s.Targets[0].ID = "z" },
		"automations with the same ID":   func(s *Schedule) { s.Automations[0].ID, s.Automations[1].ID = "x", "x" },
		"an automation without a name":   func(s *Schedule) { s.Automations[1].Name = " " },
		"an automation without a prompt": func(s *Schedule) { s.Automations[1].Prompt = " " },
		"bad settings":                   func(s *Schedule) { s.Automations[1].Settings.Model = "--flag" },
		"no such project":                func(s *Schedule) { s.Automations[1].ProjectID = "x" },
		"an account outside the task":    func(s *Schedule) { s.Targets = s.Targets[:1] },
		"a second credential":            func(s *Schedule) { s.Targets[1] = Target{AccountRef{"anthropic", "a-again"}, "7d"} },
		"spend of a subscription":        func(s *Schedule) { spend(s); s.Targets[0] = Target{AccountRef: accountA} },
		"an allowance of an API account": func(s *Schedule) { s.Targets[0] = Target{accountC, "7d"} },
		"automatic routing":              func(s *Schedule) { s.Automations[0].Settings.Model = "mindctl-auto" },
		"the harness's own model":        func(s *Schedule) { s.Automations[0].Settings.Model = "" },
		"a harness that cannot be bound": func(s *Schedule) { s.Automations[0].Settings.Harness = "cursor" },
		"a model the account lacks":      func(s *Schedule) { s.Automations[0].Settings.Model = "claude-missing" },
	} {
		bad := valid()
		if change(&bad); func() error { _, err := m.SaveSchedule(bad); return err }() == nil {
			t.Errorf("saved a task with %s", name)
		}
	}
	for name, change := range map[string]func(*Schedule){
		"remaining at a time": clock, "separate spend": spend, "combined spend": func(s *Schedule) { spend(s); s.ScopeMode, s.Limit = ScopeCombined, LimitMonth },
		"spend at a month's end": func(s *Schedule) { spend(s); s.Repeat, s.Time, s.Trigger = "", "", &PeriodEnd{PeriodMonth, 12 * 60} },
	} {
		good := valid()
		change(&good)
		if saved, err := m.SaveSchedule(good); err != nil || saved.NextCheckAt == nil || saved.NextRunAt != nil {
			t.Errorf("%s: %+v, %v", name, saved, err)
		} else if err := m.DeleteSchedule(saved.ID); err != nil {
			t.Fatal(err)
		}
	}

	// The server owns the results, whatever a client sends.
	sent := valid()
	sent.Checks, sent.Revision = []Check{{Decision: Eligible}}, 7
	saved, err := m.SaveSchedule(sent)
	if err != nil || saved.Revision != 1 || saved.Checks != nil || saved.Automations[0].ID == "" || sent.Automations[0].ID != "" {
		t.Fatalf("%+v, %v", saved, err)
	}
	m.mu.Lock()
	m.schedules[saved.ID].Checks = []Check{{Scope: "anthropic/a", Decision: Skipped}}
	m.mu.Unlock()
	edit := saved
	edit.Enabled, edit.Checks = false, nil
	paused, err := m.SaveSchedule(edit)
	if err != nil || paused.Revision != 2 || paused.NextCheckAt != nil || len(paused.Checks) != 1 {
		t.Fatalf("%+v, %v", paused, err)
	}
	// A stale edit is refused, and so is an old client's, which knows no revision.
	if _, err := m.SaveSchedule(edit); err != errOldSchedule {
		t.Fatalf("stale edit: %v", err)
	}
	old := Schedule{ID: saved.ID, Name: "x", Prompt: "x", ProjectID: project.ID, Settings: claude, Repeat: "daily", Time: "09:00", Enabled: true}
	if _, err := m.SaveSchedule(old); err != errOldSchedule {
		t.Fatalf("old client: %v", err)
	}
	if _, err := m.RunSchedule(saved.ID); err == nil {
		t.Fatal("ran a list without a choice")
	}

	// It survives a restart, and only loses the automations of a deleted project.
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = testManager(t, store, dir)
	if err := m.DeleteProject(other.ID, true); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	kept := m.schedules[saved.ID]
	m.mu.Unlock()
	if kept == nil || len(kept.Automations) != 1 || kept.Automations[0].Name != "Review" || kept.Revision != paused.Revision+1 || kept.Trigger.LeadMinutes != 720 {
		t.Fatalf("kept = %+v", kept)
	}
	if err := m.DeleteProject(project.ID, true); err != nil || m.schedules[saved.ID] != nil {
		t.Fatalf("the task outlived its projects: %v", err)
	}
}

// Clients and binaries that know no conditions see plain tasks unchanged.
func TestPlainScheduleKeepsItsFormat(t *testing.T) {
	const saved = `{"id":"i","name":"n","prompt":"p","projectId":"x","settings":{"harness":"claude","model":"","effort":"","permission":"auto","plan":false},` +
		`"repeat":"daily","time":"09:00","weekday":0,"zone":"UTC","enabled":true,"createdAt":"2026-12-01T00:00:00Z"}`
	var s Schedule
	if err := json.Unmarshal([]byte(saved), &s); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(s)
	if err != nil || string(body) != saved {
		t.Fatalf("%s, %v", body, err)
	}
	if entries := s.entries(); len(entries) != 1 || entries[0].ID != "i" || entries[0].Prompt != "p" || entries[0].ProjectID != "x" {
		t.Fatalf("entries = %+v", entries)
	}
}
