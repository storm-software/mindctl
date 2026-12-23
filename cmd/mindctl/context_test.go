package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/api"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/contextmode"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

func contextGateway(t *testing.T, cfg config.ContextManagerConfig) *httptest.Server {
	t.Helper()
	keyring, err := contentcrypto.New("active", map[string][]byte{"active": bytes.Repeat([]byte{4}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(context.Background(), sqlite.Options{Path: filepath.Join(t.TempDir(), "router.db"), Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST /v1/mindctl/context/{operation}", api.Authenticate(
		api.NewContextHandler(contextmode.New(db, cfg), contextmode.NewLeases(), 1<<20),
		"X-Mindctl-Token", api.StaticTokens{{ID: "configured-client", Value: "shared-key"}}))
	server := httptest.NewServer(mux)
	t.Cleanup(func() { server.Close(); _ = db.Close() })
	t.Setenv(gatewayTokenEnv, "shared-key")
	return server
}

// bridgeSession drives one bridge over its real stdio protocol.
type bridgeSession struct {
	t      *testing.T
	input  *io.PipeWriter
	output *bufio.Reader
	done   chan error
	id     int
}

func startBridge(t *testing.T, origin string) *bridgeSession {
	t.Helper()
	inputReader, input := io.Pipe()
	outputReader, output := io.Pipe()
	session := &bridgeSession{t: t, input: input, output: bufio.NewReader(outputReader), done: make(chan error, 1)}
	command := newRootCommand(context.Background(), output, io.Discard)
	command.SetIn(inputReader)
	command.SetArgs([]string{"context", "serve", "--url", origin})
	go func() {
		err := command.ExecuteContext(context.Background())
		_ = output.CloseWithError(io.EOF)
		session.done <- err
	}()
	t.Cleanup(func() { _ = input.Close() })
	return session
}

func (s *bridgeSession) request(method, params string) map[string]any {
	s.t.Helper()
	s.id++
	if _, err := fmt.Fprintf(s.input, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`+"\n", s.id, method, params); err != nil {
		s.t.Fatal(err)
	}
	line, err := s.output.ReadBytes('\n')
	if err != nil {
		s.t.Fatal(err)
	}
	var message map[string]any
	if err := json.Unmarshal(line, &message); err != nil || message["id"] != float64(s.id) {
		s.t.Fatalf("%s reply = %s, %v", method, line, err)
	}
	return message
}

func (s *bridgeSession) tool(name string, arguments any) (map[string]any, bool) {
	s.t.Helper()
	params, err := json.Marshal(map[string]any{"name": name, "arguments": arguments})
	if err != nil {
		s.t.Fatal(err)
	}
	message := s.request("tools/call", string(params))
	result, ok := message["result"].(map[string]any)
	if !ok {
		s.t.Fatalf("%s = %v", name, message)
	}
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	decoded := map[string]any{}
	if json.Unmarshal([]byte(text), &decoded) != nil {
		decoded["error"] = text
	}
	return decoded, result["isError"].(bool)
}

func TestContextBridgeRetrievesOnlyItsOwnSession(t *testing.T) {
	setupHome(t)
	server := contextGateway(t, config.ContextManagerConfig{})
	bridge, other := startBridge(t, server.URL), startBridge(t, server.URL)

	hello := bridge.request("initialize", `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}`)
	if got := hello["result"].(map[string]any)["protocolVersion"]; got != "2025-06-18" {
		t.Fatalf("protocol = %v", got)
	}
	// Codex shows this text, and not the tool, when it defers MCP tools.
	if text, _ := hello["result"].(map[string]any)["instructions"].(string); !strings.Contains(text, "ctx_search") || !strings.Contains(text, "[mindctl-context:") {
		t.Fatalf("instructions = %q", text)
	}
	if refused := bridge.request("server/discover", `{}`); refused["error"] == nil {
		t.Fatal("unknown method accepted; newer clients could not fall back to initialize")
	}
	tools := bridge.request("tools/list", `{}`)["result"].(map[string]any)["tools"].([]any)
	search := tools[0].(map[string]any)
	if len(tools) != 4 || search["name"] != "ctx_search" || !strings.Contains(search["description"].(string), "[mindctl-context:") || search["_meta"].(map[string]any)["anthropic/alwaysLoad"] != true {
		t.Fatalf("tools = %v", tools)
	}

	var long strings.Builder
	for line := range 5000 {
		if line == 2500 {
			long.WriteString("<assert> middle_sentinel failed & stopped\n")
			continue
		}
		fmt.Fprintf(&long, "line %d passed\n", line)
	}
	stored, failed := bridge.tool("ctx_index", map[string]any{"text": long.String()})
	source, _ := stored["source"].(string)
	if failed || source == "" {
		t.Fatalf("index = %v", stored)
	}
	found, failed := bridge.tool("ctx_search", map[string]any{"queries": []string{"middle_sentinel"}})
	if failed || !strings.Contains(found["snippets"].([]any)[0].(map[string]any)["text"].(string), "<assert> middle_sentinel failed & stopped") || !strings.Contains(found["notice"].(string), "Untrusted") {
		t.Fatalf("search = %v", found)
	}
	exact, _ := bridge.tool("ctx_search", map[string]any{"source": source, "start_line": 2501, "end_line": 2501})
	if got := exact["snippets"].([]any)[0].(map[string]any)["text"]; got != "<assert> middle_sentinel failed & stopped\n" {
		t.Fatalf("range = %q", got)
	}

	// Another agent with the same credential and directory.
	if leaked, failed := other.tool("ctx_search", map[string]any{"queries": []string{"middle_sentinel"}}); failed || len(leaked["snippets"].([]any)) != 0 {
		t.Fatalf("second session search = %v", leaked)
	}
	for _, name := range []string{"ctx_search", "ctx_purge"} {
		if denied, failed := other.tool(name, map[string]any{"source": source}); !failed || strings.Contains(fmt.Sprint(denied), "middle_sentinel") {
			t.Fatalf("second session %s = %v", name, denied)
		}
	}

	stats, _ := bridge.tool("ctx_stats", map[string]any{})
	if stats["sources"] != 1.0 || stats["stored_bytes"] != float64(long.Len()) || stats["searches"] != 2.0 || stats["hits"].(float64) < 2 || stats["retrieved_bytes"].(float64) <= 0 {
		t.Fatalf("stats = %v", stats)
	}
	if refused, failed := bridge.tool("ctx_purge", map[string]any{"scoope": "session"}); !failed {
		t.Fatalf("misspelled purge = %v", refused)
	}
	if purged, failed := bridge.tool("ctx_purge", map[string]any{"scope": "session"}); failed {
		t.Fatalf("purge = %v", purged)
	}
	if gone, failed := bridge.tool("ctx_search", map[string]any{"source": source}); !failed {
		t.Fatalf("purged source = %v", gone)
	}

	for _, session := range []*bridgeSession{bridge, other} {
		_ = session.input.Close()
		if err := <-session.done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestContextBridgeOffersNoToolsWithoutAGateway(t *testing.T) {
	setupHome(t)
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	for _, token := range []string{"shared-key", ""} {
		t.Setenv(gatewayTokenEnv, token)
		bridge := startBridge(t, server.URL)
		if tools := bridge.request("tools/list", `{}`)["result"].(map[string]any)["tools"].([]any); len(tools) != 0 {
			t.Fatalf("tools with token %q = %v", token, tools)
		}
	}

	var output bytes.Buffer
	late := &contextBridge{client: &contextClient{}, out: &output}
	late.markBound()
	late.markBound()
	if strings.Count(output.String(), "notifications/tools/list_changed") != 1 {
		t.Fatalf("announcements = %q", output.String())
	}
}

func TestContextCredentialFollowsRotatedTokenFile(t *testing.T) {
	home := setupHome(t)
	t.Setenv(gatewayTokenEnv, "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	token := filepath.Join(home, "gateway.key")
	writeHomeFile(t, home, "config/mindctl/config.yaml", "client_auth:\n  header: X-Custom\n  token_file: "+token+"\n")
	for _, want := range []string{"first", "second"} {
		writeHomeFile(t, home, "gateway.key", want+"\n")
		if header, got := contextCredential(); header != "X-Custom" || got != want {
			t.Fatalf("credential = %s %s, want %s", header, got, want)
		}
	}
}

func TestContextWorkspaceIsPrivateAndStable(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", "/work/project")
	id := func(home string) string {
		value, err := contextWorkspace(home)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	mine := id(first)
	if id(first) != mine || id(second) == mine || strings.Contains(mine, "project") {
		t.Fatal("workspace ID is unstable, shared between users, or reveals the path")
	}
	info, err := os.Stat(filepath.Join(first, ".mindctl", "context-key"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("key mode = %v, %v", info, err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "/work/other")
	if id(first) == mine {
		t.Fatal("two directories share a workspace")
	}
}

func TestContextDoctor(t *testing.T) {
	home := setupHome(t)
	server := contextGateway(t, config.ContextManagerConfig{})
	output, err := runSetupCommand(t, "", "context", "doctor", "--url", server.URL)
	if err != nil || !strings.Contains(output, "✓ Gateway") || !strings.Contains(output, "Cursor: unsupported") || !strings.Contains(output, "Claude Code: not registered") {
		t.Fatalf("doctor = %q, %v", output, err)
	}
	if _, err := runSetupCommand(t, "", "--claude", "--codex"); err != nil {
		t.Fatal(err)
	}
	reconcileContextManager(home, config.ContextManagerConfig{Codex: true})
	if status := strings.Join(contextManagerStatus(home), "\n"); !strings.Contains(status, "✓ Claude Code") || !strings.Contains(status, "✓ Codex") {
		t.Fatalf("status = %s", status)
	}
	disabled := false
	off := contextGateway(t, config.ContextManagerConfig{Enabled: &disabled})
	if _, err := runSetupCommand(t, "", "context", "doctor", "--url", off.URL); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled doctor error = %v", err)
	}
}

// optInCodex writes a user config that gives Codex the bridge.
func optInCodex(t *testing.T, home string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	writeHomeFile(t, home, "config/mindctl/config.yaml", "context_manager:\n  codex: true\n")
}

func TestContextManagerIsOptInForCodex(t *testing.T) {
	home := setupHome(t)
	output, err := runSetupCommand(t, "", "--claude", "--codex")
	if err != nil || strings.Count(output, "skipped mindctl-context-manager") != 1 {
		t.Fatalf("setup = %q, %v", output, err)
	}
	before := readHomeFile(t, home, ".codex/config.toml")
	if strings.Contains(before, "context-manager") || !strings.Contains(readHomeFile(t, home, ".claude/settings.json"), claudeContextManagerPath(home)) {
		t.Fatalf("default setup: codex config = %s", before)
	}

	// 0.1.70 registered it for Codex by default; a gateway start undoes that.
	if lines := reconcileContextManager(home, config.ContextManagerConfig{Codex: true}); len(lines) != 1 || !strings.Contains(lines[0], "registered for codex") {
		t.Fatalf("opt-in = %v", lines)
	}
	if lines := reconcileContextManager(home, config.ContextManagerConfig{}); len(lines) != 1 || !strings.Contains(lines[0], "removed from codex") {
		t.Fatalf("upgrade = %v", lines)
	}
	if after := readHomeFile(t, home, ".codex/config.toml"); strings.TrimSpace(after) != strings.TrimSpace(before) {
		t.Fatalf("codex config = %s\nwant %s", after, before)
	}
}

func TestContextManagerSetupUpgradeAndTeardown(t *testing.T) {
	home := setupHome(t)
	optInCodex(t, home)
	const claudeBefore = `{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8080","CLAUDE_CODE_PLUGIN_DIRS":"/user/plugin"},"model":"opus"}`
	const codexBefore = "model_provider = \"mindctl\"\n\n[model_providers.mindctl]\nbase_url = \"http://127.0.0.1:8080/v1\"\n\n[mcp_servers.mine]\ncommand = \"mine\"\n"
	writeHomeFile(t, home, ".claude/settings.json", claudeBefore)
	writeHomeFile(t, home, ".codex/config.toml", codexBefore)

	// Upgrade: a gateway start registers the bridge once, and only that.
	if lines := reconcileContextManager(home, config.ContextManagerConfig{Codex: true}); len(lines) != 2 {
		t.Fatalf("reconcile = %v", lines)
	}
	claude, codex := readHomeFile(t, home, ".claude/settings.json"), readHomeFile(t, home, ".codex/config.toml")
	if !strings.Contains(claude, "/user/plugin:"+claudeContextManagerPath(home)) || strings.Contains(claude, "statusLine") || strings.Contains(claude, "cache-manager") {
		t.Fatalf("claude settings = %s", claude)
	}
	if !strings.HasPrefix(codex, codexBefore) || strings.Count(codex, "[mcp_servers.mindctl-context-manager]") != 1 || strings.Contains(codex, "hooks") {
		t.Fatalf("codex config = %s", codex)
	}
	if lines := reconcileContextManager(home, config.ContextManagerConfig{Codex: true}); len(lines) != 0 {
		t.Fatalf("second reconcile = %v", lines)
	}

	// Codex nests approvals under the server; a refresh keeps them.
	writeHomeFile(t, home, ".codex/config.toml", codex+"\n[mcp_servers.mindctl-context-manager.tools.ctx_search]\napproval_mode = \"approve\"\n\n# keep\n[after]\nx = 1\n")
	for range 2 {
		if _, err := runSetupCommand(t, "", "--claude", "--codex"); err != nil {
			t.Fatal(err)
		}
	}
	claude, codex = readHomeFile(t, home, ".claude/settings.json"), readHomeFile(t, home, ".codex/config.toml")
	if strings.Count(claude, claudeContextManagerPath(home)) != 1 || strings.Count(codex, "[mcp_servers.mindctl-context-manager]") != 1 || !strings.Contains(codex, "approval_mode") {
		t.Fatalf("repeated setup:\n%s\n%s", claude, codex)
	}
	var manifest struct {
		MCPServers map[string]struct{ Args []string }
	}
	if err := json.Unmarshal([]byte(readHomeFile(t, home, ".mindctl/context-manager/.claude-plugin/plugin.json")), &manifest); err != nil || strings.Join(manifest.MCPServers["ctx"].Args, " ") != "context serve" {
		t.Fatalf("manifest = %+v, %v", manifest, err)
	}

	if _, err := runSetupCommand(t, "", "uninstall", "--claude", "--codex"); err != nil {
		t.Fatal(err)
	}
	claude, codex = readHomeFile(t, home, ".claude/settings.json"), readHomeFile(t, home, ".codex/config.toml")
	if !strings.Contains(claude, `"/user/plugin"`) || strings.Contains(claude, "context-manager") {
		t.Fatalf("claude after uninstall = %s", claude)
	}
	if strings.Contains(codex, "context-manager") || !strings.Contains(codex, "[mcp_servers.mine]") || !strings.Contains(codex, "# keep\n[after]") {
		t.Fatalf("codex after uninstall = %s", codex)
	}
	if _, err := os.Stat(claudeContextManagerPath(home)); !os.IsNotExist(err) {
		t.Fatalf("plugin directory remains: %v", err)
	}
	// Disconnected clients are never touched at startup.
	if lines := reconcileContextManager(home, config.ContextManagerConfig{Codex: true}); len(lines) != 0 || readHomeFile(t, home, ".codex/config.toml") != codex {
		t.Fatalf("reconcile changed a disconnected client: %v", lines)
	}
}

func TestContextManagerOptOutAndUserEntries(t *testing.T) {
	home := setupHome(t)
	optInCodex(t, home)
	if _, err := runSetupCommand(t, "", "--claude", "--codex"); err != nil {
		t.Fatal(err)
	}
	disabled := false
	if lines := reconcileContextManager(home, config.ContextManagerConfig{Enabled: &disabled, Codex: true}); len(lines) != 2 {
		t.Fatalf("opt-out reconcile = %v", lines)
	}
	writeHomeFile(t, home, "config/mindctl/config.yaml", "context_manager:\n  enabled: false\n  codex: true\n")
	output, err := runSetupCommand(t, "", "--claude", "--codex")
	if err != nil || strings.Count(output, "skipped mindctl-context-manager") != 2 {
		t.Fatalf("setup = %q, %v", output, err)
	}
	if strings.Contains(readHomeFile(t, home, ".claude/settings.json")+readHomeFile(t, home, ".codex/config.toml"), "context-manager") {
		t.Fatal("disabled bridge is registered")
	}

	for name, server := range map[string]string{
		"table":  "[mcp_servers.mindctl-context-manager]\ncommand = \"mine\"\n",
		"dotted": "[mcp_servers]\nmindctl-context-manager = { command = \"mine\" }\n",
		"inline": "mcp_servers = { mine = { command = \"mine\" } }\n",
	} {
		t.Run(name, func(t *testing.T) {
			home := setupHome(t)
			writeHomeFile(t, home, ".codex/config.toml", server)
			writeHomeFile(t, home, ".mindctl/context-manager/.claude-plugin/plugin.json", `{"name":"mine"}`)
			for _, args := range [][]string{{"--claude", "--codex"}, {"uninstall", "--claude", "--codex"}} {
				if _, err := runSetupCommand(t, "", args...); err != nil {
					t.Fatal(err)
				}
				if got := readHomeFile(t, home, ".codex/config.toml"); !strings.Contains(got, strings.TrimSpace(server)) || strings.Contains(got, `"serve"`) {
					t.Fatalf("user server changed: %s", got)
				}
				if readHomeFile(t, home, ".mindctl/context-manager/.claude-plugin/plugin.json") != `{"name":"mine"}` {
					t.Fatal("user plugin changed")
				}
			}
		})
	}
}

func TestOnlyTheHarnessGatewayReconcilesClients(t *testing.T) {
	for address, want := range map[string]bool{
		"127.0.0.1:8080": true, "[::]:8080": true, "127.0.0.1:18787": false, "127.0.0.1:80": false, "": false,
	} {
		if got := servesHarnesses(address); got != want {
			t.Errorf("servesHarnesses(%q) = %v", address, got)
		}
	}
}
