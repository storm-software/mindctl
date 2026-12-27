package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/config"
)

func TestEnsureServerConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))

	// A machine without a configuration gets one that only runs agents.
	path, err := ensureServerConfig()
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := os.ReadFile(serviceEnvPath(path))
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(serviceEnvPath(path)); info.Mode().Perm() != 0o600 {
		t.Fatalf("the secrets are readable by others: %v", info.Mode())
	}
	env := map[string]string{}
	for line := range strings.Lines(string(secrets)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		env[name] = value
	}
	cfg, err := config.Load(path, func(name string) (string, bool) { value, ok := env[name]; return value, ok })
	if err != nil {
		t.Fatalf("the written configuration does not load: %v", err)
	}
	if !cfg.Management.Control.Enabled || cfg.Routing.EnabledValue() || !filepath.IsAbs(cfg.SQLite.Path) {
		t.Fatalf("configuration: %+v", cfg)
	}

	// An existing configuration keeps its settings and secrets.
	if err := os.WriteFile(path, []byte("listen: \":9\"\nmanagement:\n  enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(serviceEnvPath(path)); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureServerConfig(); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	if text := string(body); !strings.Contains(text, `listen: ":9"`) || !strings.Contains(text, "control:\n        enabled: true") && !strings.Contains(text, "control:\n    enabled: true") {
		t.Fatalf("configuration: %s", text)
	}
	if _, err := os.Stat(serviceEnvPath(path)); err == nil {
		t.Fatal("secrets were written for an existing configuration")
	}
}
