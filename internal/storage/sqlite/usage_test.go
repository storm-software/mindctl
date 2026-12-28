package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/limits"
	"github.com/storm-software/mindctl/internal/router"
	"github.com/storm-software/mindctl/internal/savings"
	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/migrations"
)

func TestAccountSpend(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "spend.db"))
	svc := conversation.New(db)
	since := time.Now().Add(-time.Hour)
	mine := storage.AccountQuery{Provider: "openai", IDs: []string{"a", "a-again"}}
	configured := storage.AccountQuery{Provider: "openai", IDs: []string{"config:openai"}}
	decision := router.Decision{Provider: "openai", ModelID: "gpt", Tier: domain.T2}
	begin := func(account, billing string) (conversation.Turn, conversation.Attempt) {
		t.Helper()
		turn, err := svc.Start(t.Context(), "client", inference.Request{Model: "gpt", Input: []inference.Item{{Type: "message", Role: "user", Text: "x"}}})
		if err != nil {
			t.Fatal(err)
		}
		attempt, err := svc.BeginAttempt(conversation.WithBilling(conversation.WithAccountID(t.Context(), account), billing), turn, decision)
		if err != nil {
			t.Fatal(err)
		}
		return turn, attempt
	}
	succeed := func(turn conversation.Turn) {
		t.Helper()
		if err := svc.CommitResult(t.Context(), turn, router.Pin{Provider: "openai", ModelID: "gpt", Floor: domain.T2}, inference.Result{Status: "completed"}); err != nil {
			t.Fatal(err)
		}
	}
	record := func(attempt conversation.Attempt, cost float64, priced bool) {
		t.Helper()
		if err := svc.RecordSavings(t.Context(), attempt, savings.Record{ActualCost: cost, BaselineCost: 99, Priced: priced}); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(query storage.AccountQuery, micros int64, uncovered string) {
		t.Helper()
		got, err := db.AccountSpend(t.Context(), query, since)
		if err != nil || got.MicroUSD != micros || (uncovered == "") != (got.Uncovered == "") || !strings.Contains(got.Uncovered, uncovered) {
			t.Fatalf("got %+v, %v; want %d, %q", got, err, micros, uncovered)
		}
	}
	expect(mine, 0, "") // A new database has not missed anything.

	turn, attempt := begin("a", "api")
	expect(mine, 0, "not finished")
	succeed(turn)
	expect(mine, 0, "no reported usage") // Its cost is recorded a moment later.
	record(attempt, 0.0000005, true)
	turn, attempt = begin("a-again", "api")
	succeed(turn)
	record(attempt, 1.2345675, true)
	expect(mine, 1_234_568, "") // Fractions add up before they are rounded.

	// Neither a subscription's requests nor another account's count.
	turn, attempt = begin("a", "subscription")
	succeed(turn)
	record(attempt, 50, true)
	turn, attempt = begin("b", "api")
	succeed(turn)
	record(attempt, 50, true)
	expect(mine, 1_234_568, "")

	// A refused request costs nothing. One that was cut off may have.
	_, attempt = begin("a", "api")
	attempt.Unbilled = true
	if err := svc.FailAttempt(t.Context(), attempt, "", errors.New("429")); err != nil {
		t.Fatal(err)
	}
	expect(mine, 1_234_568, "")
	_, attempt = begin("a", "api")
	if err := svc.FailAttempt(t.Context(), attempt, "", errors.New("cut off")); err != nil {
		t.Fatal(err)
	}
	expect(mine, 1_234_568, "cut off") // Without an estimate it is not known.

	// With one it counts at that, and at the better one from the response.
	estimated := func(cost float64) conversation.Attempt {
		t.Helper()
		turn, err := svc.Start(t.Context(), "client", inference.Request{Model: "gpt", Input: []inference.Item{{Type: "message", Role: "user", Text: "x"}}})
		if err != nil {
			t.Fatal(err)
		}
		attempt, err := svc.BeginAttempt(conversation.WithMaxCost(conversation.WithBilling(conversation.WithAccountID(t.Context(), "c"), "api"), cost), turn, decision)
		if err != nil {
			t.Fatal(err)
		}
		return attempt
	}
	cut := storage.AccountQuery{Provider: "openai", IDs: []string{"c"}}
	fail := func(attempt conversation.Attempt) {
		t.Helper()
		if err := svc.FailAttempt(t.Context(), attempt, "", errors.New("cut off")); err != nil {
			t.Fatal(err)
		}
	}
	attempt = estimated(3)
	expect(cut, 0, "not finished")
	fail(attempt)
	expect(cut, 3_000_000, "")
	attempt = estimated(3)
	attempt.MaxCost = 0.5
	fail(attempt)
	expect(cut, 3_500_000, "")
	attempt = estimated(3)
	attempt.Unbilled = true
	fail(attempt)
	expect(cut, 3_500_000, "")
	// One that a crash left behind was cut off too.
	estimated(1)
	expect(cut, 3_500_000, "not finished")
	db.opened = time.Now()
	expect(cut, 4_500_000, "")
	if got, err := db.AccountSpend(t.Context(), cut, since); err != nil || got.CutOffMicroUSD != 4_500_000 {
		t.Fatalf("%+v, %v", got, err)
	}

	// Automatic routing uses the configured credential without naming it.
	turn, attempt = begin("", "api")
	succeed(turn)
	record(attempt, 2, true)
	expect(configured, 2_000_000, "")
	turn, attempt = begin("", "api")
	succeed(turn)
	record(attempt, 0, false)
	expect(configured, 2_000_000, "no configured price")

	other := storage.AccountQuery{Provider: "openai", IDs: []string{"b"}}
	expect(other, 50_000_000, "")
	if err := db.RecordUnmetered(t.Context(), "openai", "b", since.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	expect(other, 50_000_000, "")
	if err := db.RecordUnmetered(t.Context(), "openai", "b", time.Now()); err != nil {
		t.Fatal(err)
	}
	expect(other, 50_000_000, "forwarded")
}

func TestSpendBeforeTheUpgradeIsNotComplete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old := fstest.MapFS{}
	names, err := fs.Glob(migrations.Files, "0*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name < "018" {
			body, _ := migrations.Files.ReadFile(name)
			old[name] = &fstest.MapFile{Data: body}
		}
	}
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), legacy, old); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec("UPDATE schema_migrations SET applied_at = applied_at - ?", int64(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t, path)
	query := storage.AccountQuery{Provider: "openai", IDs: []string{"a"}}
	if got, err := db.AccountSpend(t.Context(), query, time.Now().Add(-time.Hour)); err != nil || !strings.Contains(got.Uncovered, "next month") {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, err := db.AccountSpend(t.Context(), query, time.Now().Add(time.Hour)); err != nil || got.Uncovered != "" {
		t.Fatalf("the month after: %+v, %v", got, err)
	}
}

func TestPeriodOutlivesDriftingResets(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "period.db"))
	now := time.Now()
	reset := now.Add(3 * time.Hour)
	period := func(at time.Time) int64 {
		t.Helper()
		now = now.Add(time.Second)
		if err := db.RecordLimits(t.Context(), "openai", "a", []limits.Window{{Name: "5h", UsedPercent: 1, ResetsAt: at}}, now); err != nil {
			t.Fatal(err)
		}
		got, err := db.Limits(t.Context(), time.Time{})
		if err != nil || len(got) != 1 || !got[0].ResetsAt.Equal(at) {
			t.Fatalf("%+v, %v", got, err)
		}
		return got[0].Period
	}
	first := period(reset)
	if period(reset.Add(3*time.Second)) != first || period(reset.Add(-2*time.Second)) != first {
		t.Fatal("a few seconds made another period")
	}
	if period(reset.Add(5*time.Hour)) == first {
		t.Fatal("the next period is the same")
	}
}
