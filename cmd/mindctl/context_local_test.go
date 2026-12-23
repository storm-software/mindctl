package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contextbridge"
)

func localProject(t *testing.T) (home, directory string) {
	t.Helper()
	home = setupHome(t)
	directory = filepath.Join(home, "project")
	writeHomeFile(t, home, "project/notes.txt", "alpha\nindexed_sentinel\n")
	t.Setenv("CLAUDE_PROJECT_DIR", directory)
	return home, directory
}

func toolNames(bridge *bridgeSession) string {
	var names []string
	for _, tool := range bridge.request("tools/list", `{}`)["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	return strings.Join(names, " ")
}

func TestLocalToolsNeedApproval(t *testing.T) {
	home, _ := localProject(t)
	server := contextGateway(t, config.ContextManagerConfig{})
	bridge := startBridge(t, server.URL)
	if got := toolNames(bridge); got != "ctx_search ctx_index ctx_stats ctx_purge" {
		t.Fatalf("unapproved tools = %s", got)
	}
	for name, arguments := range map[string]map[string]any{
		"ctx_execute": {"command": "true"},
		"ctx_batch":   {"commands": []map[string]string{{"command": "true"}}},
		"ctx_note":    {"kind": "task", "text": "x"},
		"ctx_resume":  {},
	} {
		if got, failed := bridge.tool(name, arguments); !failed || !strings.Contains(fmt.Sprint(got), "not approved") {
			t.Errorf("%s = %v", name, got)
		}
	}
	for _, arguments := range []map[string]any{{"path": "notes.txt"}, {"url": "https://example.com/"}, {"path": "notes.txt", "text": "x"}} {
		if got, failed := bridge.tool("ctx_index", arguments); !failed {
			t.Errorf("index %v = %v", arguments, got)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".mindctl", "context.db")); !os.IsNotExist(err) {
		t.Fatalf("a local store exists without approval: %v", err)
	}
	if _, err := runSetupCommand(t, "", "context", "allow"); err == nil {
		t.Fatal("allow without a choice succeeded")
	}
	if _, err := runSetupCommand(t, "", "context", "allow", "--fetch", "https://example.com/"); err == nil {
		t.Fatal("a URL was accepted as a host")
	}

	if _, err := runSetupCommand(t, "", "context", "allow", "--remember"); err != nil {
		t.Fatal(err)
	}
	if got := toolNames(bridge); !strings.HasSuffix(got, "ctx_purge ctx_note ctx_resume") {
		t.Fatalf("tools with notes = %s", got)
	}
	if got, failed := bridge.tool("ctx_note", map[string]any{"kind": "task", "text": "ship it"}); failed {
		t.Fatalf("note = %v", got)
	}
	// Another bridge process is what a restarted agent gets.
	restarted := startBridge(t, server.URL)
	if got, _ := restarted.tool("ctx_resume", map[string]any{}); !strings.Contains(fmt.Sprint(got["summary"]), "ship it") {
		t.Fatalf("resume = %v", got)
	}
	if got, _ := restarted.tool("ctx_resume", map[string]any{"queries": []string{"ship"}}); len(got["snippets"].([]any)) != 1 {
		t.Fatalf("note detail = %v", got)
	}
	third := startBridge(t, server.URL)
	if got, failed := third.tool("ctx_purge", map[string]any{"scope": "workspace"}); failed {
		t.Fatalf("purge = %v", got)
	}
	if got, _ := restarted.tool("ctx_resume", map[string]any{}); got["summary"] != "" {
		t.Fatalf("purged resume = %v", got)
	}
	if _, err := runSetupCommand(t, "", "context", "deny"); err != nil {
		t.Fatal(err)
	}
	if got, failed := bridge.tool("ctx_resume", map[string]any{}); !failed {
		t.Fatalf("denied resume = %v", got)
	}
}

func TestLocalOutputUsesTheSameSearch(t *testing.T) {
	home, directory := localProject(t)
	if _, err := contextbridge.NewSandbox(context.Background(), home, directory, nil); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	if _, err := runSetupCommand(t, "", "context", "allow", "--run"); err != nil {
		t.Fatal(err)
	}
	server := contextGateway(t, config.ContextManagerConfig{})
	bridge := startBridge(t, server.URL)
	long := "for i in $(seq 5000); do [ $i = 2500 ] && echo '--- FAIL: local_sentinel' || echo \"ok $i\"; done; exit 1"
	got, failed := bridge.tool("ctx_batch", map[string]any{"commands": []map[string]string{{"label": "tests", "command": long}, {"command": "echo fine"}}})
	source, _ := got["source"].(string)
	if failed || source == "" || got["omitted"] != true || strings.Contains(fmt.Sprint(got["output"]), "local_sentinel") || len(got["output"].(string)) > 4200 {
		t.Fatalf("batch = %.600v", got)
	}
	commands := got["commands"].([]any)
	if commands[0].(map[string]any)["status"] != "failed" || commands[1].(map[string]any)["status"] != "passed" {
		t.Fatalf("commands = %v", commands)
	}
	if got, _ := bridge.tool("ctx_search", map[string]any{"source": source, "start_line": 2501, "end_line": 2501}); got["snippets"].([]any)[0].(map[string]any)["text"] != "--- FAIL: local_sentinel\n" {
		t.Fatalf("exact line = %v", got)
	}
	if got, _ := bridge.tool("ctx_execute", map[string]any{"command": long, "queries": []string{"local_sentinel"}}); !strings.Contains(fmt.Sprint(got["snippets"]), "local_sentinel") || got["output"] != nil {
		t.Fatalf("execute with queries = %.600v", got)
	}
	if got, failed := bridge.tool("ctx_index", map[string]any{"path": "notes.txt"}); failed || got["lines"] != 2.0 {
		t.Fatalf("index path = %v", got)
	}

	// One search pages through this machine's results, then the gateway's.
	if got, failed := bridge.tool("ctx_index", map[string]any{"text": "remote indexed_sentinel"}); failed {
		t.Fatalf("index text = %v", got)
	}
	query, seen := map[string]any{"queries": []string{"indexed_sentinel"}}, ""
	for range 5 {
		page, failed := bridge.tool("ctx_search", query)
		if failed {
			t.Fatalf("search = %v", page)
		}
		seen += fmt.Sprint(page["snippets"])
		if page["next_cursor"] == nil {
			break
		}
		query["cursor"] = page["next_cursor"]
	}
	if strings.Count(seen, "indexed_sentinel") != 2 || !strings.Contains(seen, "alpha") || !strings.Contains(seen, "remote") {
		t.Fatalf("both stores = %s", seen)
	}

	stats, _ := bridge.tool("ctx_stats", map[string]any{})
	local := stats["local"].(map[string]any)
	if stats["sources"] != 1.0 || local["sources"] != 3.0 || local["produced_bytes"].(float64) < 5*local["returned_bytes"].(float64) {
		t.Fatalf("stats = %v", stats)
	}
	if got, failed := bridge.tool("ctx_purge", map[string]any{"source": source}); failed {
		t.Fatalf("purge = %v", got)
	}
	if got, failed := bridge.tool("ctx_search", map[string]any{"source": source}); !failed {
		t.Fatalf("purged = %v", got)
	}

	// A client that opted out stores nothing here either.
	off := startBridge(t, contextGateway(t, config.ContextManagerConfig{DisabledClients: []string{"configured-client"}}).URL)
	for name, arguments := range map[string]map[string]any{"ctx_execute": {"command": "echo x"}, "ctx_index": {"path": "notes.txt"}} {
		if got, failed := off.tool(name, arguments); !failed || !strings.Contains(fmt.Sprint(got), "disabled") {
			t.Errorf("opted-out %s = %v", name, got)
		}
	}
}

func TestCancelledCommandDoesNotBlockTheBridge(t *testing.T) {
	home, directory := localProject(t)
	if _, err := contextbridge.NewSandbox(context.Background(), home, directory, nil); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	if _, err := runSetupCommand(t, "", "context", "allow", "--run"); err != nil {
		t.Fatal(err)
	}
	bridge := startBridge(t, contextGateway(t, config.ContextManagerConfig{}).URL)
	if _, err := fmt.Fprintln(bridge.input, `{"jsonrpc":"2.0","id":900,"method":"tools/call","params":{"name":"ctx_execute","arguments":{"command":"sleep 100","timeout_seconds":100}}}`); err != nil {
		t.Fatal(err)
	}
	bridge.request("ping", `{}`)
	if _, err := fmt.Fprintln(bridge.input, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":900}}`); err != nil {
		t.Fatal(err)
	}
	if line, err := bridge.output.ReadString('\n'); err != nil || !strings.Contains(line, `"id":900`) || !strings.Contains(line, `"isError":true`) {
		t.Fatalf("cancelled = %s, %v", line, err)
	}
}

func TestContextHooksAreOptInAndSilentElsewhere(t *testing.T) {
	home, directory := localProject(t)
	if _, err := runSetupCommand(t, "", "--claude"); err != nil {
		t.Fatal(err)
	}
	manifest := ".mindctl/context-manager/.claude-plugin/plugin.json"
	if strings.Contains(readHomeFile(t, home, manifest), "hooks") {
		t.Fatal("setup installed hooks")
	}
	settings := readHomeFile(t, home, ".claude/settings.json")
	if _, err := runSetupCommand(t, "", "context", "allow", "--hooks"); err != nil {
		t.Fatal(err)
	}
	// A gateway start rewrites the plugin and must keep them.
	reconcileContextManager(home, config.ContextManagerConfig{})
	if got := readHomeFile(t, home, manifest); !strings.Contains(got, "PostToolUse") || !strings.Contains(got, "context hook") {
		t.Fatalf("manifest = %s", got)
	}
	if readHomeFile(t, home, ".claude/settings.json") != settings {
		t.Fatal("approving hooks changed Claude's settings")
	}

	hook := func(input string) string {
		output, err := runSetupCommand(t, input, "context", "hook")
		if err != nil {
			t.Fatal(err)
		}
		return output
	}
	edited := func(path string) string {
		return fmt.Sprintf(`{"hook_event_name":"PostToolUse","tool_name":"Edit","tool_input":{"file_path":%q}}`, path)
	}
	if got := hook(edited(filepath.Join(directory, "src", "main.go"))) + hook(edited(filepath.Join(home, "outside.go"))) + hook("not json"); got != "" {
		t.Fatalf("recording printed %q", got)
	}
	if got := hook(`{"hook_event_name":"SessionStart","source":"compact"}`); !strings.Contains(got, "src/main.go") || strings.Contains(got, "outside") {
		t.Fatalf("resume = %q", got)
	}
	if got := hook(`{"hook_event_name":"SessionStart","source":"startup"}`); got != "" {
		t.Fatalf("startup = %q", got)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", t.TempDir())
	if got := hook(`{"hook_event_name":"SessionStart","source":"compact"}`); got != "" {
		t.Fatalf("another project = %q", got)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", directory)
	if _, err := runSetupCommand(t, "", "context", "deny"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readHomeFile(t, home, manifest), "hooks") {
		t.Fatal("deny left the hooks installed")
	}
}
