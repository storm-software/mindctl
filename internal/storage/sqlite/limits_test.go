package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/limits"
)

func TestLimitsKeepTheNewestObservation(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), "limits.db"))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	record := func(used float64, resets, observed time.Time) {
		t.Helper()
		if err := db.RecordLimits(ctx, "anthropic", "config:anthropic", []limits.Window{{Name: "5h", UsedPercent: used, ResetsAt: resets}}, observed); err != nil {
			t.Fatal(err)
		}
	}
	record(30, now.Add(time.Hour), now)
	record(20, time.Time{}, now.Add(-time.Minute))

	got, err := db.Limits(ctx, now.Add(-time.Hour))
	if err != nil || len(got) != 1 || got[0].UsedPercent != 30 || got[0].ResetsAt == nil || !got[0].ResetsAt.Equal(now.Add(time.Hour)) || !got[0].ObservedAt.Equal(now) {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if got, err := db.Limits(ctx, now.Add(time.Second)); err != nil || len(got) != 0 {
		t.Fatalf("old limits kept: %+v err=%v", got, err)
	}
}
