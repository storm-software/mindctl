package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/limits"
	"github.com/storm-software/mindctl/internal/router"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

func TestReportCommandPrintsLimitsAndUsageWithoutContent(t *testing.T) {
	path := mainConfig(t)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(body, []byte(`computer_id: ""`), []byte("computer_id: laptop"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	keyring, err := contentcrypto.New("active", map[string][]byte{"active": bytes.Repeat([]byte{4}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := sqlite.Open(ctx, sqlite.Options{Path: cfg.SQLite.Path, Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := conversation.New(db)
	turn, err := svc.Start(ctx, "client", inference.Request{Input: []inference.Item{{Type: "message", Role: "user", Text: "canary prompt"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BeginAttempt(ctx, turn, router.Decision{Provider: "anthropic", ModelID: "claude-small"}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordLimits(ctx, "anthropic", "config:anthropic", []limits.Window{{Name: "7d", UsedPercent: 61}}, time.Now()); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	if err := run(ctx, []string{"--config", path, "report"}, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	var got report
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || got.ComputerID != "laptop" || len(got.Limits) != 1 || got.Limits[0].UsedPercent != 61 || len(got.Recent) != 1 ||
		len(got.Usage["24h"].Rows) != 1 || len(got.Usage["30d"].Rows) != 1 || got.Usage["30d"].BucketSeconds != 86400 || len(got.Models) == 0 {
		t.Fatalf("report=%s", stdout.String())
	}
	if got.Settings.Revision != "" || got.Settings.Values.Compression == nil || *got.Settings.Values.Compression {
		t.Fatalf("settings=%+v", got.Settings)
	}
	for _, private := range []string{"canary", "http://", "https://", "api_key"} {
		if strings.Contains(stdout.String(), private) {
			t.Fatalf("report holds %q", private)
		}
	}
}

func TestConfigSyncShowsInTheReport(t *testing.T) {
	path := mainConfig(t)
	sync := func(input string) error {
		settings := viper.New()
		settings.Set("config", path)
		command := newConfigCommand(settings)
		command.PersistentFlags().String("config", "", "")
		command.SetArgs([]string{"sync", "--config", path})
		command.SetIn(strings.NewReader(input))
		command.SilenceErrors, command.SilenceUsage = true, true
		return command.Execute()
	}
	reported := func() config.SettingsStatus {
		var stdout bytes.Buffer
		if err := run(context.Background(), []string{"--config", path, "report"}, &stdout, io.Discard); err != nil {
			t.Fatal(err)
		}
		var got report
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Settings
	}
	if err := sync(`{"revision":"r1","settings":{"contextSearchTokens":2000}}`); err != nil {
		t.Fatal(err)
	}
	if got := reported(); got.Revision != "r1" || got.Error != "" || *got.Values.ContextSearchTokens != 2000 {
		t.Fatalf("settings=%+v", got)
	}
	if err := sync(`{"revision":"r2","settings":{"listen":"0.0.0.0:1"}}`); err == nil {
		t.Fatal("an unknown setting was accepted")
	}
	if got := reported(); got.Revision != "r2" || got.Error == "" || *got.Values.ContextSearchTokens != 2000 {
		t.Fatalf("settings=%+v", got)
	}
}
