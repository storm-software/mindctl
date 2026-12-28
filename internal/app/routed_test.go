package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/config"
)

// A conversation that another program has through the router becomes a thread,
// and stays the same one after a restart.
func TestRoutedThreadsEndToEnd(t *testing.T) {
	server := httptest.NewServer(&sessionUpstream{})
	t.Cleanup(server.Close)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg, env := fixture(t)
	env["TEST_MANAGEMENT_TOKEN"] = "management-secret"
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.ClaudeMessages.Enabled = true
	cfg.Routing.Enabled = new(false)
	cfg.Management = config.ManagementConfig{Enabled: true, TokenEnv: "TEST_MANAGEMENT_TOKEN"}
	cfg.Management.Control.Enabled = true
	cfg.Providers[0] = config.ProviderConfig{ID: "anthropic", BaseURL: server.URL, Auth: string(config.ProviderAuthClaudeOAuthPassthrough)}
	cfg.Models = []config.ModelConfig{{ID: "claude-opus-5", Provider: "anthropic", Tier: "T4", Available: true, Capabilities: []string{"chat", "tools"},
		ContextWindow: 200_000, MaxOutputTokens: 1_024, InputPrice: 1, OutputPrice: 1, SuccessPrior: 1}}

	var app *App
	start := func() {
		t.Helper()
		var err error
		if app, err = newWithLookup(context.Background(), cfg, lookup(env)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = app.Close() })
	}
	ask := func(messages string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(
			`{"model":"claude-opus-5","max_tokens":32,"tools":[{"name":"Bash","input_schema":{"type":"object"}}],"messages":[`+messages+`]}`))
		request.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
		request.Header.Set("Authorization", "Bearer native-secret")
		request.Header.Set("X-Claude-Code-Session-Id", "0f5e7c1a-3b2d-4e6f-8a9b-1c2d3e4f5a6b")
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", response.Code, response.Body)
		}
	}
	type state struct {
		Threads []struct{ ID, Title, Source, Status string }
		Items   []struct{ Kind, Text string }
	}
	read := func(thread string) state {
		t.Helper()
		subscription, err := app.control.Subscribe(thread)
		if err != nil {
			t.Fatal(err)
		}
		defer app.control.Unsubscribe(subscription)
		var found state
		if err := json.NewDecoder(bytes.NewReader(<-subscription.C)).Decode(&found); err != nil {
			t.Fatal(err)
		}
		return found
	}
	texts := func(want string) {
		t.Helper()
		got := ""
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			threads := read("").Threads
			if len(threads) != 1 || threads[0].Source != "router" || threads[0].Status != "idle" {
				continue
			}
			got = ""
			for _, item := range read(threads[0].ID).Items {
				got += item.Kind + ":" + item.Text + " "
			}
			if got == want {
				return
			}
		}
		t.Fatalf("thread = %q, want %q", got, want)
	}

	const first = `{"role":"user","content":"hello"}`
	start() // Off unless it is turned on.
	ask(first)
	time.Sleep(50 * time.Millisecond)
	if threads := read("").Threads; len(threads) != 0 {
		t.Fatalf("threads = %+v", threads)
	}
	_ = app.Close()

	cfg.Management.Control.RoutedThreads = true
	start()
	ask(first)
	texts("user:hello assistant:ok ")
	_ = app.Close()
	start()
	ask(first + `,{"role":"assistant","content":"ok"},{"role":"user","content":"again"}`)
	texts("user:hello assistant:ok user:again assistant:ok ")
}
