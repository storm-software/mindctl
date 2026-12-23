package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSetupClaudeInstallsCacheManager(t *testing.T) {
	home := setupHome(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	writeHomeFile(t, home, "config/mindctl/config.yaml", "models:\n  - id: small\n    provider: openai\n    tier: T2\n    available: true\n    input_price: 1.5\n    output_price: 4\n")
	original := "{\n  \"env\": {\n    \"CLAUDE_CODE_PLUGIN_DIRS\": \"/mods/mine\"\n  }\n}\n"
	writeHomeFile(t, home, ".claude/settings.json", original)

	for _, want := range []string{"added mindctl-cache-manager at", "refreshed mindctl-cache-manager at"} {
		if output, err := runSetupCommand(t, "", "--claude"); err != nil || !strings.Contains(output, want) {
			t.Fatalf("setup = %q, %v; want %q", output, err, want)
		}
	}

	dirs := "/mods/mine" + string(os.PathListSeparator) + claudeCacheManagerPath(home) + string(os.PathListSeparator) + claudeContextManagerPath(home)
	if got := readHomeFile(t, home, ".claude/settings.json"); !strings.Contains(got, `"CLAUDE_CODE_PLUGIN_DIRS": "`+dirs+`"`) {
		t.Fatalf("settings:\n%s", got)
	}
	for _, name := range []string{".claude-plugin/plugin.json", "hooks/hooks.json", "hooks/register.tsx", "types/index.d.ts", "LICENSE"} {
		readHomeFile(t, home, ".mindctl/cache-manager/"+name)
	}
	if got := readHomeFile(t, home, ".mindctl/cache-manager/hooks/routed-prices.ts"); !strings.Contains(got, `{"small":1.5}`) {
		t.Fatalf("routed prices:\n%s", got)
	}
	if got := readHomeFile(t, home, ".mindctl/cache-manager/.claude-plugin/plugin.json"); !strings.Contains(got, `"name": "mindctl-cache-manager"`) {
		t.Fatalf("plugin name:\n%s", got)
	}

	if _, err := runSetupCommand(t, "", "uninstall", "--claude"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if got := readHomeFile(t, home, ".claude/settings.json"); got != original {
		t.Fatalf("settings after uninstall = %q", got)
	}
	if _, err := os.Stat(claudeCacheManagerPath(home)); !os.IsNotExist(err) {
		t.Fatalf("mindctl-cache-manager remains: %v", err)
	}
}

func TestSetupClaudeMovesLegacyCacheKeeperDir(t *testing.T) {
	home := setupHome(t)
	legacy := claudeCacheManagerLegacyPath(home)
	manifest := `{"name":"mindctl-cache-manager","keywords":["mindctl-managed"]}`
	writeHomeFile(t, home, ".mindctl/cache-keeper/.claude-plugin/plugin.json", manifest)
	settings := "{\n  \"env\": {\n    \"CLAUDE_CODE_PLUGIN_DIRS\": \"" + legacy + "\"\n  }\n}\n"
	writeHomeFile(t, home, ".claude/settings.json", settings)

	output, err := runSetupCommand(t, "", "--claude")
	if err != nil || !strings.Contains(output, "added mindctl-cache-manager at") {
		t.Fatalf("setup = %q, %v", output, err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy cache-keeper remains: %v", err)
	}
	got := readHomeFile(t, home, ".claude/settings.json")
	if strings.Contains(got, legacy) || !strings.Contains(got, claudeCacheManagerPath(home)) {
		t.Fatalf("settings:\n%s", got)
	}
}

func TestSetupClaudeSkipsDisabledCacheManager(t *testing.T) {
	home := setupHome(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	writeHomeFile(t, home, "config/mindctl/config.yaml", "cache_manager:\n  enabled: false\n")
	writeHomeFile(t, home, ".claude/settings.json", "{}\n")

	output, err := runSetupCommand(t, "", "--claude")
	if err != nil || !strings.Contains(output, "skipped mindctl-cache-manager") {
		t.Fatalf("setup = %q, %v", output, err)
	}
	if strings.Contains(readHomeFile(t, home, ".claude/settings.json"), claudeCacheManagerPath(home)) {
		t.Fatal("disabled cache manager was registered")
	}
	if _, err := os.Stat(claudeCacheManagerPath(home)); !os.IsNotExist(err) {
		t.Fatalf("disabled cache manager was installed: %v", err)
	}
}

func TestSetupCodexSkipsDisabledCacheManager(t *testing.T) {
	home := setupHome(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	writeHomeFile(t, home, "config/mindctl/config.yaml", "cache_manager:\n  disabled_clients: [codex]\n")

	output, err := runSetupCommand(t, "", "--codex")
	if err != nil || !strings.Contains(output, "skipped mindctl-cache-manager") {
		t.Fatalf("setup = %q, %v", output, err)
	}
	if _, err := os.Stat(codexCachePath(home)); !os.IsNotExist(err) {
		t.Fatalf("disabled cache hook was installed: %v", err)
	}
	if strings.Contains(readHomeFile(t, home, ".codex/config.toml"), "codex-cache.sh") {
		t.Fatal("disabled cache hook was registered")
	}
}

func TestSetupClaudeKeepsUserCacheKeeper(t *testing.T) {
	for name, test := range map[string]struct{ settings, file, want string }{
		"marketplace plugin": {settings: `{"enabledPlugins":{"cache-keeper@someone":true}}`, want: "kept the existing cache-keeper plugin"},
		"plugin directory":   {settings: `{"env":{"CLAUDE_CODE_PLUGIN_DIRS":"/mods/cache-keeper"}}`, want: "kept the existing cache-keeper plugin"},
		"user files":         {settings: `{}`, file: ".mindctl/cache-manager/mine.ts", want: "because mindctl did not write it"},
	} {
		t.Run(name, func(t *testing.T) {
			home := setupHome(t)
			writeHomeFile(t, home, ".claude/settings.json", test.settings)
			if test.file != "" {
				writeHomeFile(t, home, test.file, "mine")
			}

			output, err := runSetupCommand(t, "", "--claude")
			if err != nil || !strings.Contains(output, test.want) {
				t.Fatalf("setup = %q, %v", output, err)
			}
			if strings.Contains(readHomeFile(t, home, ".claude/settings.json"), claudeCacheManagerPath(home)) {
				t.Fatal("mindctl's mindctl-cache-manager was registered")
			}

			if _, err := runSetupCommand(t, "", "uninstall", "--claude"); err != nil {
				t.Fatalf("uninstall: %v", err)
			}
			if test.file != "" && readHomeFile(t, home, test.file) != "mine" {
				t.Fatal("uninstall removed user files")
			}
		})
	}
}

func TestSetupCodexCacheSettings(t *testing.T) {
	for name, test := range map[string]struct {
		config, statusLine string
		compact            int
	}{
		"empty":         {compact: 180000, statusLine: "[model-with-reasoning current-dir context-used five-hour-limit weekly-limit]"},
		"tui table":     {config: "[tui]\ntheme = \"x\"\n", compact: 180000, statusLine: "[model-with-reasoning current-dir context-used five-hour-limit weekly-limit]"},
		"tui subtable":  {config: "[tui.extra]\na = 1\n", compact: 180000, statusLine: "[model-with-reasoning current-dir context-used five-hour-limit weekly-limit]"},
		"user settings": {config: "model_auto_compact_token_limit = 99000\n\n[tui]\nstatus_line = [\"model\"]\n", compact: 99000, statusLine: "[model]"},
		"inline tui":    {config: "tui = { status_line = [\"model\"] }\n", compact: 180000, statusLine: "[model]"},
	} {
		t.Run(name, func(t *testing.T) {
			home := setupHome(t)
			writeHomeFile(t, home, ".codex/config.toml", test.config)
			for range 2 {
				if _, err := runSetupCommand(t, "", "--codex"); err != nil {
					t.Fatalf("setup: %v", err)
				}
			}

			config := readHomeFile(t, home, ".codex/config.toml")
			settings, err := parseCodexConfig([]byte(config))
			if err != nil {
				t.Fatal(err)
			}
			if got := settings.GetInt("model_auto_compact_token_limit"); got != test.compact {
				t.Fatalf("auto-compact = %d; want %d", got, test.compact)
			}
			if got := fmt.Sprint(settings.Get("tui.status_line")); got != test.statusLine {
				t.Fatalf("status_line = %s; want %s\n%s", got, test.statusLine, config)
			}

			if _, err := runSetupCommand(t, "", "uninstall", "--codex"); err != nil {
				t.Fatalf("uninstall: %v", err)
			}
			if got := readHomeFile(t, home, ".codex/config.toml"); got != test.config {
				t.Fatalf("config after uninstall = %q", got)
			}
		})
	}
}

func TestCodexCacheHook(t *testing.T) {
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}

	dir := t.TempDir()
	notified := filepath.Join(dir, "notified")
	for name, body := range map[string]string{
		"codex-cache.sh":  codexCacheScript,
		"bin/sleep":       "#!/bin/sh\nexit 0\n",
		"bin/notify-send": "#!/bin/sh\necho \"$2\" >\"$NOTIFIED\"\n",
	} {
		writeHomeFile(t, dir, name, body)
		if err := os.Chmod(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}

	transcript := filepath.Join(dir, "rollout.jsonl")
	respond := func(ago time.Duration, tokens int) {
		t.Helper()
		at := time.Now().Add(-ago).UTC().Format("2006-01-02T15:04:05.000Z")
		body := fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":%d},"model_context_window":258400},"rate_limits":{"primary":{"used_percent":28.0,"window_minutes":300},"secondary":null}}}
{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":null}}
{"timestamp":%q,"type":"response_item","payload":{"text":"\"token_count\""}}
`, at, tokens, at, at)
		if err := os.WriteFile(transcript, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runHook := func(event, prompt string, env ...string) string {
		t.Helper()
		payload, _ := json.Marshal(map[string]string{"hook_event_name": event, "prompt": prompt, "transcript_path": transcript})
		command := exec.Command("bash", filepath.Join(dir, "codex-cache.sh"))
		command.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"), "NOTIFIED="+notified)
		command.Env = append(command.Env, env...)
		command.Stdin = strings.NewReader(string(payload))
		output, err := command.Output()
		if err != nil {
			t.Fatalf("cache hook: %v", err)
		}
		return string(output)
	}
	expect := func(name, got string, wants ...string) {
		t.Helper()
		if len(wants) == 0 && got != "" {
			t.Fatalf("%s = %q; want no output", name, got)
		}
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Fatalf("%s = %q; want %q", name, got, want)
			}
		}
	}

	expect("no transcript", runHook("UserPromptSubmit", "$mindctl-cache\n"), `"decision":"block"`, "No cache yet")
	expect("prompt without transcript", runHook("UserPromptSubmit", "hi"))

	respond(10*time.Minute+10*time.Second, 159400)
	expect("warm status", runHook("UserPromptSubmit", "$mindctl-cache"), "about 20m left of 30m", "159k of 258k", "5-hour limit 72% left")
	expect("warm prompt", runHook("UserPromptSubmit", "hi"))
	expect("short ttl", runHook("UserPromptSubmit", "hi", "MINDCTL_CACHE_TTL_MINUTES=5"), `"continue":true`, "Cache cold after 10m idle")
	expect("invalid ttl", runHook("UserPromptSubmit", "hi", "MINDCTL_CACHE_TTL_MINUTES=5; exit"))

	respond(40*time.Minute, 159400)
	expect("cold status", runHook("UserPromptSubmit", "$mindctl-cache"), "Cache cold: idle 40m")
	expect("cold prompt", runHook("UserPromptSubmit", "hi"), `"continue":true`, "159k tokens")
	respond(40*time.Minute, 5000)
	expect("small cold prompt", runHook("UserPromptSubmit", "hi"))

	// The fake sleep returns at once, so the transcript's age decides.
	respond(26*time.Minute, 159400)
	expect("stop", runHook("Stop", ""))
	deadline := time.Now().Add(10 * time.Second)
	for {
		if body, _ := os.ReadFile(notified); len(body) > 0 {
			expect("notification", string(body), "cold in about 5m", "159k tokens")
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no notification before the cache went cold")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A session used again since then stays quiet.
	if err := os.Remove(notified); err != nil {
		t.Fatal(err)
	}
	respond(time.Minute, 159400)
	expect("active stop", runHook("Stop", ""))
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(notified); !os.IsNotExist(err) {
		t.Fatalf("active session was notified: %v", err)
	}
}
