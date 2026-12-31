package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

func syncSettings(t *testing.T, path, input string) SyncedSettings {
	t.Helper()
	synced, err := SyncSettings(path, strings.NewReader(input))
	if err != nil {
		t.Fatalf("SyncSettings(%s): %v", input, err)
	}
	return synced
}

func TestSyncedSettingsGoOverTheConfigurationFile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := writeConfig(t, "compression:\n  enabled: true\ncontext_manager:\n  threshold_tokens: 4096\nrouting:\n  accounts:\n    strategy: fill-first\n")
	before, _ := os.ReadFile(path)

	// Nothing was ever sent, so nothing is kept.
	syncSettings(t, path, `{"revision":"","settings":{}}`)
	file, _ := SettingsPath()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("a settings file exists: %v", err)
	}

	syncSettings(t, path, `{"revision":"r1","settings":{"compression":false,"contextReplacementTokens":512,"contextRetentionHours":48,"sessionAffinity":true,"requestRetry":0}}`)
	cfg, synced, err := ReadSynced(path)
	if err != nil || synced.Revision != "r1" || synced.Error != "" {
		t.Fatalf("synced = %+v, %v", synced, err)
	}
	limits := cfg.ContextManager.Limits()
	if cfg.Compression.EnabledValue() || limits.ThresholdTokens != 4096 || limits.ReplacementTokens != 512 || limits.Retention != 48*time.Hour ||
		cfg.Routing.Accounts.Strategy != "fill-first" || !cfg.Routing.Accounts.SessionAffinity || *cfg.Routing.Accounts.RequestRetry != 0 {
		t.Fatalf("cfg = %+v %+v %+v", cfg.Compression, limits, cfg.Routing.Accounts)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("settings file: %v, %v", info, err)
	}

	// Omitted again: the file's own values are back.
	syncSettings(t, path, `{"revision":"r2","settings":{}}`)
	if cfg, _, _ = ReadSynced(path); !cfg.Compression.Required() || cfg.ContextManager.Limits().ReplacementTokens != 256 || cfg.Routing.Accounts.SessionAffinity {
		t.Fatalf("cfg = %+v", cfg)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("the configuration file changed")
	}
}

func TestSyncedSettingsAreRefusedAsAWhole(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := writeConfig(t, "context_manager:\n  threshold_tokens: 1024\n")
	syncSettings(t, path, `{"revision":"good","settings":{"requestRetry":5}}`)
	for name, settings := range map[string]string{
		"above the file's threshold": `{"requestRetry":1,"contextReplacementTokens":1024}`,
		"unknown setting":            `{"requestRetry":1,"listen":"0.0.0.0:80"}`,
		"unknown strategy":           `{"requestRetry":1,"accountStrategy":"random"}`,
		"too many retries":           `{"requestRetry":11}`,
		"negative retries":           `{"requestRetry":-1}`,
		"no retention":               `{"contextRetentionHours":0}`,
		"wrong type":                 `{"compression":"no"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if synced := syncSettings(t, path, `{"revision":"bad","settings":`+settings+`}`); synced.Error == "" || synced.Revision != "bad" {
				t.Fatalf("synced = %+v", synced)
			}
			cfg, synced, err := ReadSynced(path)
			if err != nil || synced.Error == "" || *cfg.Routing.Accounts.RequestRetry != 5 {
				t.Fatalf("accounts = %+v, synced = %+v, %v", cfg.Routing.Accounts, synced, err)
			}
		})
	}
	if _, err := SyncSettings(path, strings.NewReader("<html>")); err == nil {
		t.Fatal("something that is not JSON was kept")
	}
}

func TestSyncedSettingsNeverKeepARouterFromStarting(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := writeConfig(t, "debug: false\n")
	syncSettings(t, path, `{"revision":"r1","settings":{"contextReplacementTokens":1000,"compression":false}}`)
	// The file changed since, and the two no longer fit.
	path = writeConfig(t, "context_manager:\n  threshold_tokens: 900\n")
	if cfg, synced, err := ReadSynced(path); err != nil || synced.Error == "" || !cfg.Compression.EnabledValue() {
		t.Fatalf("cfg = %+v, synced = %+v, %v", cfg.Compression, synced, err)
	}
	file, _ := SettingsPath()
	if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, synced, err := ReadSynced(path); err != nil || synced.Error == "" {
		t.Fatalf("synced = %+v, %v", synced, err)
	}
	syncSettings(t, path, `{"revision":"","settings":{}}`)
	if _, synced, err := ReadSynced(path); err != nil || synced.Error != "" {
		t.Fatalf("synced = %+v, %v", synced, err)
	}
}

func TestSyncedCompressionIsNeverRequired(t *testing.T) {
	merged, err := Settings{Compression: new(true)}.over(Config{Compression: CompressionConfig{Enabled: new(false)}})
	if err != nil || !merged.Compression.EnabledValue() || merged.Compression.Required() {
		t.Fatalf("compression = %+v, %v", merged.Compression, err)
	}
	merged, _ = Settings{Compression: new(true)}.over(Config{Compression: CompressionConfig{Enabled: new(true)}})
	if !merged.Compression.Required() {
		t.Fatal("a router that requires compression no longer does")
	}
}

func TestSettingsOfSaysWhatIsInForce(t *testing.T) {
	values := SettingsOf(Config{})
	if !*values.Compression || !*values.ContextManager || *values.ContextThresholdTokens != 2048 || *values.ContextRetentionHours != 24 ||
		*values.AccountStrategy != "round-robin" || *values.RequestRetry != 3 {
		t.Fatalf("values = %+v", values)
	}
}
