package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/limits"
)

func TestCursorUsageIsRecorded(t *testing.T) {
	cfg, env := fixture(t)
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.RunCursorUsage(t.Logf) // Off without the setting.
	if app.cursorUsage.stop != nil {
		t.Fatal("asked without being told to")
	}
	reset := time.Now().Add(300 * time.Hour).UTC().Truncate(time.Second)
	asked, problem := make(chan struct{}, 1), error(nil)
	app.cursorUsage = cursorUsage{provider: "cursor", read: func(context.Context) ([]limits.Window, error) {
		defer func() { asked <- struct{}{} }()
		return []limits.Window{{Name: "month", UsedPercent: 40, ResetsAt: reset}}, problem
	}}
	app.RunCursorUsage(t.Logf)
	<-asked
	app.cursorUsage.stop()
	<-app.cursorUsage.done
	if err := app.recordCursorUsage(t.Context()); err != nil {
		t.Fatal(err)
	}
	found, err := app.store.Limits(t.Context(), time.Now().Add(-time.Minute))
	if err != nil || len(found) != 1 || found[0].Provider != "cursor" || found[0].AccountID != "config:cursor" || found[0].UsedPercent != 40 || !found[0].ResetsAt.Equal(reset) {
		t.Fatalf("limits = %+v, %v", found, err)
	}
	<-asked
	problem = errors.New("refused")
	if app.recordCursorUsage(t.Context()) == nil {
		t.Fatal("a refusal was recorded")
	}
}

func TestCursorUsageNeedsTheSettingAndAKey(t *testing.T) {
	cfg := config.Config{Providers: []config.ProviderConfig{{ID: "mine", Protocol: config.ProtocolCursorAgent, APIKeyEnv: "KEY"}}}
	key := lookup(map[string]string{"KEY": "key"})
	on := func(getenv func(string) (string, bool)) bool { return newCursorUsage(cfg, nil, getenv).read != nil }
	if on(key) {
		t.Error("on without the setting")
	}
	cfg.Management.Control.UsageSources = []string{"cursor"}
	if !on(key) || newCursorUsage(cfg, nil, key).provider != "mine" {
		t.Error("off with the setting and a key")
	}
	if on(lookup(nil)) {
		t.Error("on without a key")
	}
}
