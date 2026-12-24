package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/router"
	"github.com/storm-software/mindctl/internal/savings"
	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/migrations"
)

func succeededAttempt(t *testing.T, svc conversation.Service, model string, decision router.Decision) (conversation.Turn, conversation.Attempt) {
	t.Helper()
	ctx := context.Background()
	turn, err := svc.Start(ctx, "client", inference.Request{
		Model: model,
		Input: []inference.Item{{Type: "message", Role: "user", Text: "request"}},
	})

	if err != nil {
		t.Fatal(err)
	}

	attempt, err := svc.BeginAttempt(ctx, turn, decision)
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.CommitResult(ctx, turn, router.Pin{Provider: decision.Provider, ModelID: decision.ModelID, Floor: decision.Tier},
		inference.Result{Status: "completed", Output: []inference.Item{{Type: "message", Role: "assistant", Text: "response"}}}); err != nil {
		t.Fatal(err)
	}

	return turn, attempt
}

func TestSummarizeSavingsAggregatesPerServingModel(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "savings.db"))
	svc := conversation.New(db)
	ctx := context.Background()
	small := router.Decision{Provider: "openai", ModelID: "gpt-small", Tier: domain.T2}
	large := router.Decision{Provider: "anthropic", ModelID: "claude-large", Tier: domain.T5}

	records := []struct {
		model    string
		decision router.Decision
		record   savings.Record
	}{
		{inference.AutomaticModel, small, savings.Record{
			InputTokens: 100, CachedInputTokens: 40, CacheWriteInputTokens: 30, OutputTokens: 10, ActualCost: 1, BaselineCost: 5,
			BaselineProvider: "anthropic", BaselineModelID: "claude-large",
			CompressionTokensBefore: 200, CompressionTokensSaved: 50, CompressionSavings: 0.25,
		}},
		{inference.AutomaticModel, small, savings.Record{InputTokens: 50, OutputTokens: 5, ActualCost: 0.5, BaselineCost: 2}},
		{"claude-large", large, savings.Record{InputTokens: 10, OutputTokens: 1, ActualCost: 3, BaselineCost: 3}},
	}
	var attempts []conversation.Attempt
	for _, entry := range records {
		_, attempt := succeededAttempt(t, svc, entry.model, entry.decision)
		if err := svc.RecordSavings(ctx, attempt, entry.record); err != nil {
			t.Fatal(err)
		}
		attempts = append(attempts, attempt)
	}
	// A retried telemetry write must not double count an attempt.
	if err := svc.RecordSavings(ctx, attempts[0], records[0].record); err != nil {
		t.Fatal(err)
	}

	summary, err := db.SummarizeSavings(ctx, storage.SavingsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	total := summary.Total
	if total.Attempts != 3 || total.AutomaticAttempts != 2 || total.InputTokens != 160 || total.CachedInputTokens != 40 || total.CacheWriteInputTokens != 30 ||
		total.OutputTokens != 16 || total.CompressionTokensBefore != 200 || total.CompressionTokensSaved != 50 {
		t.Fatalf("total = %+v", total)
	}
	if math.Abs(total.RoutingSavings()-5.5) > 1e-9 || math.Abs(total.TotalSavings()-5.75) > 1e-9 {
		t.Fatalf("savings = %v routing, %v total", total.RoutingSavings(), total.TotalSavings())
	}
	if len(summary.Models) != 2 || summary.Models[0].ModelID != "gpt-small" || summary.Models[0].Attempts != 2 ||
		summary.Models[1].ModelID != "claude-large" || summary.Models[1].RoutingSavings() != 0 {
		t.Fatalf("models = %+v", summary.Models)
	}

	explicit := true
	filtered, err := db.SummarizeSavings(ctx, storage.SavingsFilter{ExplicitModel: &explicit})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.Total.Attempts != 1 || len(filtered.Models) != 1 || filtered.Models[0].ModelID != "claude-large" {
		t.Fatalf("explicit summary = %+v", filtered)
	}
	filtered, err = db.SummarizeSavings(ctx, storage.SavingsFilter{Provider: "openai", Since: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.Total.Attempts != 0 || len(filtered.Models) != 0 {
		t.Fatalf("future summary = %+v", filtered)
	}

	// Savings are content-free telemetry and survive content retention.
	if _, err := db.DeleteExpiredContent(ctx, time.Nanosecond, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	retained, err := db.SummarizeSavings(ctx, storage.SavingsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if retained.Total != total {
		t.Fatalf("retained total = %+v, want %+v", retained.Total, total)
	}
}

func TestRecordSavingsRequiresSucceededAttemptOfClient(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "savings.db"))
	svc := conversation.New(db)
	ctx := context.Background()
	turn, err := svc.Start(ctx, "client", inference.Request{
		Model: inference.AutomaticModel,
		Input: []inference.Item{{Type: "message", Role: "user", Text: "request"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := svc.BeginAttempt(ctx, turn, router.Decision{Provider: "openai", ModelID: "gpt-small", Tier: domain.T2})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordSavings(ctx, attempt, savings.Record{}); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("started attempt savings error = %v", err)
	}

	_, succeeded := succeededAttempt(t, svc, inference.AutomaticModel, router.Decision{Provider: "openai", ModelID: "gpt-small", Tier: domain.T2})
	foreign := succeeded
	foreign.ClientID = "other-client"
	if err := svc.RecordSavings(ctx, foreign, savings.Record{}); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("foreign client savings error = %v", err)
	}
}

func TestUsageReportGroupsAttemptsByBucketModelAndStatus(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "usage.db"))
	svc := conversation.New(db)
	ctx := context.Background()
	small := router.Decision{Provider: "openai", ModelID: "gpt-small", Tier: domain.T2}
	large := router.Decision{Provider: "anthropic", ModelID: "claude-large", Tier: domain.T5}
	for _, entry := range []struct {
		model    string
		decision router.Decision
		record   savings.Record
	}{
		{inference.AutomaticModel, small, savings.Record{InputTokens: 100, CachedInputTokens: 40, OutputTokens: 10, ActualCost: 1, BaselineCost: 5}},
		{inference.AutomaticModel, small, savings.Record{InputTokens: 50, OutputTokens: 5, ActualCost: 0.5, BaselineCost: 2}},
		// Anthropic reports cache reads apart from input tokens.
		{"claude-large", large, savings.Record{InputTokens: 10, CachedInputTokens: 20, OutputTokens: 1, ActualCost: 3, BaselineCost: 3}},
	} {
		_, attempt := succeededAttempt(t, svc, entry.model, entry.decision)
		if err := svc.RecordSavings(ctx, attempt, entry.record); err != nil {
			t.Fatal(err)
		}
	}
	turn, err := svc.Start(ctx, "client", inference.Request{
		Model: inference.AutomaticModel, Input: []inference.Item{{Type: "message", Role: "user", Text: "request"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	failed, err := svc.BeginAttempt(ctx, turn, small)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.FailAttempt(ctx, failed, "req_upstream", errors.New("upstream failed")); err != nil {
		t.Fatal(err)
	}

	report, err := db.UsageReport(ctx, storage.UsageFilter{Since: time.Now().Add(-time.Hour), Bucket: 24 * time.Hour, Offset: -7 * time.Hour, Recent: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Rows) != 3 {
		t.Fatalf("rows = %+v", report.Rows)
	}
	byKey := map[string]storage.UsageRow{}
	for _, row := range report.Rows {
		byKey[row.ModelID+"/"+row.Status] = row
		if local := row.Bucket.In(time.FixedZone("", -7*3600)); local.Hour() != 0 || local.Minute() != 0 {
			t.Fatalf("bucket %v is not local midnight", row.Bucket)
		}
	}
	if row := byKey["gpt-small/succeeded"]; row.Attempts != 2 || row.AutoAttempts != 2 || row.Completed != 2 ||
		row.InputTokens != 150 || row.TotalTokens != 165 || math.Abs(row.BaselineCost-row.ActualCost-5.5) > 1e-9 {
		t.Fatalf("small row = %+v", row)
	}
	if row := byKey["gpt-small/failed"]; row.Attempts != 1 || row.Completed != 1 || row.TotalTokens != 0 {
		t.Fatalf("failed row = %+v", row)
	}
	if row := byKey["claude-large/succeeded"]; row.AutoAttempts != 0 || row.TotalTokens != 31 {
		t.Fatalf("large row = %+v", row)
	}
	// Two of the three OpenAI attempts, and the Claude one they'd have crowded out of two overall.
	if len(report.Recent) != 3 || report.Recent[0].Status != "failed" || report.Recent[0].Tier != "T2" || !report.Recent[0].Auto ||
		report.Recent[0].ID == "" || report.Recent[1].Provider != "anthropic" || report.Recent[2].Provider != "openai" {
		t.Fatalf("recent = %+v", report.Recent)
	}

	future, err := db.UsageReport(ctx, storage.UsageFilter{Since: time.Now().Add(time.Hour), Bucket: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(future.Rows) != 0 || len(future.Recent) != 0 {
		t.Fatalf("future report = %+v", future)
	}
}

func TestToolContextSavingsPersistAndRankModels(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "savings.db"))
	svc := conversation.New(db)
	ctx := context.Background()
	small := router.Decision{Provider: "openai", ModelID: "gpt-small", Tier: domain.T2}
	large := router.Decision{Provider: "anthropic", ModelID: "claude-large", Tier: domain.T5}
	// Routing alone ranks small first; tool savings put large ahead.
	_, first := succeededAttempt(t, svc, inference.AutomaticModel, small)
	_, second := succeededAttempt(t, svc, "claude-large", large)
	tool := savings.Record{ActualCost: 3, BaselineCost: 3, ToolTokensBefore: 10_000, ToolTokensSaved: 9_800, ToolSavings: 2}
	for range 2 { // A retried write must not double count.
		if err := svc.RecordSavings(ctx, first, savings.Record{ActualCost: 1, BaselineCost: 2, ToolTokensBefore: 500}); err != nil {
			t.Fatal(err)
		}
		if err := svc.RecordSavings(ctx, second, tool); err != nil {
			t.Fatal(err)
		}
	}
	explicit, auto := true, false
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	var at int64
	if err := db.SQL().QueryRow("SELECT created_at FROM attempt_savings WHERE attempt_id = ?", second.ID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	exact := time.Unix(0, at)
	for _, test := range []struct {
		name          string
		filter        storage.SavingsFilter
		models        []string
		before, saved int64
		total         float64
	}{
		{"all", storage.SavingsFilter{}, []string{"claude-large", "gpt-small"}, 10_500, 9_800, 3},
		{"provider", storage.SavingsFilter{Provider: "openai"}, []string{"gpt-small"}, 500, 0, 1},
		{"model", storage.SavingsFilter{ModelID: "claude-large"}, []string{"claude-large"}, 10_000, 9_800, 2},
		{"explicit", storage.SavingsFilter{ExplicitModel: &explicit}, []string{"claude-large"}, 10_000, 9_800, 2},
		{"auto", storage.SavingsFilter{ExplicitModel: &auto}, []string{"gpt-small"}, 500, 0, 1},
		{"range", storage.SavingsFilter{Since: past, Until: future}, []string{"claude-large", "gpt-small"}, 10_500, 9_800, 3},
		{"inclusive bounds", storage.SavingsFilter{ModelID: "claude-large", Since: exact, Until: exact}, []string{"claude-large"}, 10_000, 9_800, 2},
		{"after", storage.SavingsFilter{Since: future}, nil, 0, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			summary, err := db.SummarizeSavings(ctx, test.filter)
			if err != nil {
				t.Fatal(err)
			}
			var models []string
			for _, model := range summary.Models {
				models = append(models, model.ModelID)
			}
			if !slices.Equal(models, test.models) {
				t.Errorf("models = %v, want %v", models, test.models)
			}
			total := summary.Total
			if total.ToolTokensBefore != test.before || total.ToolTokensSaved != test.saved || math.Abs(total.TotalSavings()-test.total) > 1e-9 {
				t.Errorf("total = %+v (%v), want %d/%d and %v", total, total.TotalSavings(), test.before, test.saved, test.total)
			}
		})
	}

	report, err := db.UsageReport(ctx, storage.UsageFilter{Since: past, Bucket: time.Hour, Recent: 5})
	if err != nil {
		t.Fatal(err)
	}
	var rows, recent float64
	for _, row := range report.Rows {
		rows += row.ToolSavings
	}
	for _, attempt := range report.Recent {
		recent += attempt.ToolSavings
	}
	if rows != 2 || recent != 2 {
		t.Errorf("usage tool savings = %v rows, %v recent, want 2", rows, recent)
	}

	for _, invalid := range []savings.Record{{ToolTokensBefore: 1, ToolTokensSaved: 2}, {ToolTokensBefore: -1}, {ToolSavings: -1}} {
		_, attempt := succeededAttempt(t, svc, inference.AutomaticModel, small)
		if err := svc.RecordSavings(ctx, attempt, invalid); err == nil {
			t.Errorf("stored invalid record %+v", invalid)
		}
	}
}

func TestSavingsRecordedBeforeToolContextCountZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "savings.db")
	old := fstest.MapFS{}
	names, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name < "014" {
			body, err := migrations.Files.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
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
	// Foreign keys are off on this connection; the row gets its attempt below.
	if _, err := legacy.Exec(`INSERT INTO attempt_savings (attempt_id, created_at, input_tokens, cached_input_tokens, output_tokens, actual_cost,
		baseline_provider, baseline_model_id, baseline_cost, compression_tokens_before, compression_tokens_saved, compression_savings)
		VALUES ('legacy', 1, 10, 0, 1, 1, '', '', 3, 20, 10, 0.5)`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	db := openTestDB(t, path)
	_, attempt := succeededAttempt(t, conversation.New(db), inference.AutomaticModel, router.Decision{Provider: "openai", ModelID: "gpt-small", Tier: domain.T2})
	if _, err := db.SQL().Exec("UPDATE attempt_savings SET attempt_id = ?", attempt.ID); err != nil {
		t.Fatal(err)
	}
	summary, err := db.SummarizeSavings(context.Background(), storage.SavingsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	total := summary.Total
	if total.Attempts != 1 || total.ToolTokensBefore != 0 || total.ToolTokensSaved != 0 || total.ToolSavings != 0 || total.TotalSavings() != 2.5 {
		t.Fatalf("legacy total = %+v", total)
	}
}
