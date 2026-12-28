package control

import (
	"cmp"
	"crypto/rand"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/limits"
)

const (
	// PeriodAllowance is the allowance that each target names, and PeriodMonth
	// the calendar month in the task's time zone.
	PeriodAllowance = "allowance"
	PeriodMonth     = "month"

	// ConditionRemaining needs more than Value percent of the target's
	// allowance to be left. ConditionSpend needs the API spend of this calendar
	// month to be below Value US dollars.
	ConditionRemaining = "remaining"
	ConditionSpend     = "spend"

	// ScopeEach checks every target by itself, ScopeCombined their total spend.
	ScopeEach     = "each"
	ScopeCombined = "combined"

	// LimitMonth lets a clock schedule start its list once a calendar month.
	LimitMonth = "month"

	// allowanceBilling is a subscription's billing period.
	allowanceBilling = "billing"

	Eligible = "eligible"
	Skipped  = "skipped"
	Unknown  = "unknown"

	// MaxObservation is how old an observed allowance may be by default.
	MaxObservation = 15 * time.Minute
	// recheck is how soon a pending check is repeated, and retryUnknown how long
	// a clock schedule waits for usage that is not known at its time.
	recheck      = 5 * time.Minute
	retryUnknown = time.Hour

	million = 1_000_000
)

// PeriodEnd starts a task in the last part of a period, instead of at a time.
type PeriodEnd struct {
	Period string `json:"period"`
	// LeadMinutes is how long before the period's end the task may start.
	LeadMinutes int64 `json:"leadMinutes"`
}

func (p PeriodEnd) lead() time.Duration { return time.Duration(p.LeadMinutes) * time.Minute }

// Condition must hold before a task starts. Value is a decimal number.
type Condition struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// AccountRef names a subscription or billing account. It holds no secret.
type AccountRef struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

func (a AccountRef) String() string { return a.Provider + "/" + a.ID }

// Target is an account whose usage a task checks. Allowance names the window
// that both the trigger and the remaining condition use, such as "7d".
type Target struct {
	AccountRef
	Allowance string `json:"allowance,omitempty"`
}

// Automation is one entry of a task's list. The first has the highest priority.
type Automation struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Prompt    string   `json:"prompt"`
	ProjectID string   `json:"projectId"`
	Settings  Settings `json:"settings"`
	// Targets are the accounts it runs for. Without any it is all of the task's.
	Targets []AccountRef `json:"targets,omitempty"`
}

// Check is the latest decision for one scope: an account, or all combined.
type Check struct {
	Scope    string `json:"scope"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	// Occurrence identifies the time or period that a list runs once for.
	Occurrence string    `json:"occurrence,omitempty"`
	At         time.Time `json:"at"`
	// Next is when to check again. It does not promise a run.
	Next time.Time `json:"next,omitzero"`
	// ObservedAt is when the provider reported the allowance that was checked.
	ObservedAt time.Time `json:"observedAt,omitzero"`
	// Ends is when the occurrence is over, as far as that is known.
	Ends time.Time `json:"ends,omitzero"`
}

// UsageSnapshot is what accounts have used, read at one moment.
type UsageSnapshot struct {
	// At is when it was read, which may be after the check began.
	At time.Time
	// MaxAge is how old an observed allowance may be. Zero is the default.
	MaxAge     time.Duration
	Allowances map[Target]Allowance
	Spend      map[AccountRef]Spend
	// Ask are the accounts whose allowance is too old, and is only reported to
	// their own agent.
	Ask []AccountRef
}

// Allowance is one observation of a target's allowance.
type Allowance struct {
	// Period stays the same while the provider's idea of End drifts.
	Period      string
	End         time.Time
	UsedPercent float64
	ObservedAt  time.Time
	Uncovered   string // why there may be more usage than that, if so
}

// Spend is an account's API spend since the start of a calendar month.
type Spend struct {
	Since    time.Time
	MicroUSD int64
	// CutOffMicroUSD is the part estimated for responses that were cut off.
	CutOffMicroUSD int64
	Uncovered      string // why the amount is incomplete, if it is
}

// usageAware reports whether a task has a list of automations. The others are
// saved and sent exactly as before those existed.
func (s Schedule) usageAware() bool {
	return s.Trigger != nil || s.Limit != "" || s.ScopeMode != "" ||
		len(s.Conditions) > 0 || len(s.Automations) > 0 || len(s.Targets) > 0
}

// entries are what a task runs. One without a list is its own only entry.
func (s Schedule) entries() []Automation {
	if s.usageAware() {
		return s.Automations
	}
	return []Automation{{ID: s.ID, Name: s.Name, Prompt: s.Prompt, ProjectID: s.ProjectID, Settings: s.Settings}}
}

func (s Schedule) has(kind string) bool {
	return slices.ContainsFunc(s.Conditions, func(c Condition) bool { return c.Kind == kind })
}

// prepareUsage checks the parts that only usage-aware tasks have, and names
// new automations. known are the accounts this machine may use.
func (s *Schedule) prepareUsage(known []UsageAccount) error {
	if s.Prompt != "" || s.ProjectID != "" || s.Settings != (Settings{}) {
		return fail("the prompt, project and settings belong to the task's automations")
	}
	if len(s.Automations) == 0 || len(s.Targets) == 0 {
		return fail("choose at least one automation and one account")
	}
	if s.Zone == "" || s.Zone == "Local" {
		return fail("choose a time zone")
	}
	if s.ScopeMode == "" {
		s.ScopeMode = ScopeEach
	}
	if s.ScopeMode != ScopeEach && s.ScopeMode != ScopeCombined {
		return fail("check each account, or their combined spend")
	}
	if err := s.checkConditions(); err != nil {
		return err
	}
	if err := s.checkTrigger(); err != nil {
		return err
	}
	if err := s.checkTargets(known); err != nil {
		return err
	}
	s.Automations = slices.Clone(s.Automations)
	seen := map[string]bool{}
	for index := range s.Automations {
		entry := &s.Automations[index]
		if entry.Name, entry.Prompt = strings.TrimSpace(entry.Name), strings.TrimSpace(entry.Prompt); entry.Name == "" {
			return fail("every automation needs a name")
		}
		if entry.ID == "" {
			entry.ID = rand.Text()
		}
		if seen[entry.ID] {
			return fail("two automations have the same ID")
		}
		seen[entry.ID] = true
		for at, target := range entry.Targets {
			if slices.Contains(entry.Targets[:at], target) || !slices.ContainsFunc(s.Targets, func(t Target) bool { return t.AccountRef == target }) {
				return fail(entry.Name + " must use accounts of the task, each once")
			}
		}
	}
	return nil
}

func (s *Schedule) checkConditions() error {
	for index, condition := range s.Conditions {
		value, ok := millionths(condition.Value)
		switch {
		case slices.ContainsFunc(s.Conditions[:index], func(c Condition) bool { return c.Kind == condition.Kind }):
			return fail("use each kind of condition once")
		case condition.Kind == ConditionRemaining && s.ScopeMode == ScopeCombined:
			return fail("only spend can be combined across accounts")
		case condition.Kind == ConditionRemaining && (!ok || value >= 100*million):
			return fail("the remaining percentage must be from 0 to below 100")
		case condition.Kind == ConditionSpend && (!ok || value == 0):
			return fail("the spend limit must be an amount above 0, such as 100 or 99.50")
		case condition.Kind != ConditionRemaining && condition.Kind != ConditionSpend:
			return fail("unknown condition " + condition.Kind)
		}
	}
	if s.ScopeMode == ScopeCombined && !s.has(ConditionSpend) {
		return fail("combining accounts needs a spend condition")
	}
	return nil
}

func (s *Schedule) checkTrigger() error {
	if s.Trigger == nil {
		if s.Limit != "" && s.Limit != LimitMonth {
			return fail("unknown limit " + s.Limit)
		}
		return nil // next checks the time.
	}
	if s.Repeat != "" || s.Time != "" || s.Weekday != 0 || s.Limit != "" {
		return fail("a task that runs at the end of a period has no time or limit of its own")
	}
	// The end of one period says nothing about the usage of another.
	switch s.Trigger.Period {
	case PeriodMonth:
		if s.has(ConditionRemaining) {
			return fail("remaining allowance must be checked at the end of that same allowance")
		}
		if s.Trigger.LeadMinutes > 28*24*60 {
			return fail("the task can start at most 28 days before the month ends")
		}
	case PeriodAllowance:
		if s.has(ConditionSpend) || s.ScopeMode == ScopeCombined {
			return fail("monthly spend must be checked at a time, or at the end of the month")
		}
	default:
		return fail("unknown period " + s.Trigger.Period)
	}
	if s.Trigger.LeadMinutes <= 0 {
		return fail("the task must start some time before the period ends")
	}
	return nil
}

func (s *Schedule) checkTargets(known []UsageAccount) error {
	needed := s.has(ConditionRemaining) || s.Trigger != nil && s.Trigger.Period == PeriodAllowance
	for index, target := range s.Targets {
		at := slices.IndexFunc(known, func(account UsageAccount) bool { return account.is(target.AccountRef) })
		if at < 0 || !known[at].Enabled {
			return fail("account " + target.String() + " is not available on this machine")
		}
		// Two credentials of one account count as that account.
		if slices.ContainsFunc(s.Targets[:index], func(t Target) bool { return known[at].is(t.AccountRef) }) {
			return fail("choose each account once")
		}
		if s.has(ConditionSpend) && known[at].Billing != "api" {
			return fail(target.String() + " is a subscription, which has no API spend")
		}
		if needed && known[at].Billing == "api" {
			return fail(target.String() + " is charged by use, and has no allowance")
		}
		if !needed {
			if target.Allowance != "" {
				return fail("only a remaining allowance or its end uses an allowance")
			}
			continue
		}
		if target.Allowance == allowanceBilling {
			return fail("no provider reports its billing period yet; choose a named allowance such as 7d")
		}
		length, ok := limits.Length(target.Allowance)
		if !ok {
			return fail("choose which allowance of " + target.String() + " to use")
		}
		// In minutes, so a huge lead cannot overflow a duration.
		if s.Trigger != nil && s.Trigger.LeadMinutes > int64(length/time.Minute) {
			return fail("the task cannot start before the " + target.Allowance + " allowance does")
		}
	}
	return nil
}

// firstCheck is when a saved task is checked first. The end of an allowance is
// only known from usage, so that is checked at once.
func (s Schedule) firstCheck(now time.Time) (time.Time, error) {
	if s.Trigger == nil {
		return s.next(now)
	}
	zone, err := s.zone()
	if err != nil {
		return time.Time{}, fail("unknown time zone " + s.Zone)
	}
	if s.Trigger.Period == PeriodMonth {
		if opens := monthOf(now, zone).AddDate(0, 1, 0).Add(-s.Trigger.lead()); opens.After(now) {
			return opens.UTC(), nil
		}
	}
	return now.UTC(), nil
}

// evaluate decides for every scope whether the task may start now. due is the
// time a clock schedule was to be checked. It reads nothing but its arguments.
func (s Schedule) evaluate(due, now time.Time, usage UsageSnapshot) []Check {
	if s.ScopeMode == ScopeCombined {
		return []Check{s.check(ScopeCombined, s.Targets, due, now, usage)}
	}
	checks := make([]Check, len(s.Targets))
	for index, target := range s.Targets {
		checks[index] = s.check(target.String(), s.Targets[index:index+1], due, now, usage)
	}
	return checks
}

func (s Schedule) check(scope string, targets []Target, due, now time.Time, usage UsageSnapshot) Check {
	check := Check{Scope: scope, At: now.UTC()}
	decide := func(decision, reason string, next time.Time) Check {
		check.Decision, check.Reason, check.Next = decision, reason, next.UTC()
		return check
	}
	if allowance, ok := usage.Allowances[targets[0]]; ok {
		check.ObservedAt = allowance.ObservedAt.UTC()
	}
	soon := now.Add(recheck)
	zone, err := s.zone()
	if err != nil {
		return decide(Unknown, "unknown time zone "+s.Zone, soon)
	}
	month := monthOf(now, zone)
	var next, retry time.Time // after a decision, and while usage is unknown
	if s.Trigger == nil {
		if next, err = s.next(now); err != nil {
			return decide(Unknown, err.Error(), soon)
		}
		if now.Before(due) {
			return decide(Skipped, "It is not time yet.", due)
		}
		check.Occurrence, check.Ends = due.UTC().Format(time.RFC3339), next.UTC()
		if s.Limit == LimitMonth {
			check.Occurrence = monthKey(monthOf(due, zone))
		}
		if (s.Limit == LimitMonth || s.has(ConditionSpend)) && !monthOf(due, zone).Equal(month) {
			return decide(Skipped, "The check was missed, and a new month has begun.", next)
		}
		if retry = next; now.Sub(due) < retryUnknown {
			retry = earliest(soon, next)
		}
	} else {
		end := month.AddDate(0, 1, 0)
		check.Occurrence = monthKey(month)
		if s.Trigger.Period == PeriodAllowance {
			allowance, ok := usage.Allowances[targets[0]]
			if !ok || allowance.End.IsZero() || allowance.Period == "" {
				check.Occurrence = ""
				return decide(Unknown, "The end of the "+targets[0].Allowance+" allowance is not known yet.", soon)
			}
			end, check.Occurrence = allowance.End, targets[0].Allowance+":"+allowance.Period
		}
		check.Ends = end.UTC()
		if !now.Before(end) {
			return decide(Unknown, "The last known period has ended, and the next is not known yet.", soon)
		}
		if opens := end.Add(-s.Trigger.lead()); now.Before(opens) {
			return decide(Skipped, "The period does not end soon enough yet.", opens)
		}
		next = earliest(soon, end)
		retry = next
	}
	reasons, unknown := []string{}, ""
	for _, condition := range s.Conditions {
		decision, reason := condition.holds(targets, now, month, usage)
		switch decision {
		case Skipped: // One that fails settles it, whatever is unknown.
			return decide(Skipped, reason, next)
		case Unknown:
			unknown = reason
		default:
			reasons = append(reasons, reason)
		}
	}
	if unknown != "" {
		return decide(Unknown, unknown, retry)
	}
	return decide(Eligible, strings.Join(reasons, " "), next)
}

func (c Condition) holds(targets []Target, now, month time.Time, usage UsageSnapshot) (decision, reason string) {
	limit, ok := millionths(c.Value)
	if !ok {
		return Unknown, "The condition's value is not a number."
	}
	switch c.Kind {
	case ConditionRemaining:
		name := targets[0].Allowance
		allowance, ok := usage.Allowances[targets[0]]
		switch {
		case !ok:
			return Unknown, "The " + name + " allowance has not been reported yet."
		case allowance.End.IsZero() || !now.Before(allowance.End):
			return Unknown, "The reported " + name + " allowance has ended."
		case allowance.ObservedAt.After(now) && allowance.ObservedAt.After(usage.At) || now.Sub(allowance.ObservedAt) > cmp.Or(usage.MaxAge, MaxObservation):
			return Unknown, "The " + name + " allowance was not reported recently."
		case allowance.Uncovered != "":
			return Unknown, "The " + name + " allowance is out of date: " + allowance.Uncovered
		case !(allowance.UsedPercent >= 0 && allowance.UsedPercent < million): // also NaN
			return Unknown, "The reported " + name + " allowance is not valid."
		}
		// Rounding to a millionth only removes the noise of binary fractions,
		// which would otherwise decide at exactly the limit.
		left := 100*million - int64(math.Round(allowance.UsedPercent*million))
		reason = decimal(left) + "% of the " + name + " allowance is left; it needs more than " + decimal(limit) + "%."
		if left > limit {
			return Eligible, reason
		}
		return Skipped, reason
	case ConditionSpend:
		var total, cutOff int64
		for _, target := range targets {
			spend, ok := usage.Spend[target.AccountRef]
			switch {
			case !ok || !spend.Since.Equal(month) || spend.MicroUSD < 0:
				return Unknown, "This month's spend of " + target.String() + " is not known."
			case spend.Uncovered != "":
				return Unknown, "This month's spend of " + target.String() + " is incomplete: " + spend.Uncovered
			}
			total += spend.MicroUSD
			cutOff += spend.CutOffMicroUSD
		}
		reason = "$" + decimal(total) + " was spent this month; it needs less than $" + decimal(limit) + "."
		if cutOff > 0 {
			reason += " Up to $" + decimal(cutOff) + " of it is for responses that were cut off."
		}
		if total < limit {
			return Eligible, reason
		}
		return Skipped, reason
	}
	return Unknown, "unknown condition " + c.Kind
}

func monthOf(at time.Time, zone *time.Location) time.Time {
	local := at.In(zone)
	return time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, zone)
}

func monthKey(month time.Time) string { return "month:" + month.Format("2006-01") }

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// millionths reads a decimal number of up to six decimals exactly.
func millionths(text string) (int64, bool) {
	whole, fraction, dotted := strings.Cut(text, ".")
	if whole == "" || len(whole) > 9 || len(fraction) > 6 || dotted && fraction == "" {
		return 0, false
	}
	digits := whole + fraction + strings.Repeat("0", 6-len(fraction))
	if strings.Trim(digits, "0123456789") != "" {
		return 0, false
	}
	value, err := strconv.ParseInt(digits, 10, 64)
	return value, err == nil
}

// decimal writes millionths in full, so what is shown is what was compared.
func decimal(value int64) string {
	return strconv.FormatFloat(float64(value)/million, 'f', -1, 64)
}
