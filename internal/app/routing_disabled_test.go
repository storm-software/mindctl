package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/upstreamauth"
)

func TestRoutingDisabledServesOnlyNamedModels(t *testing.T) {
	upstream := &sessionUpstream{}
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)

	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.ClaudeMessages.Enabled = true
	cfg.Classifier = config.ClassifierConfig{}
	// A leftover budget and tier bound must not reject a named model.
	cfg.Routing = config.RoutingConfig{Enabled: new(false), MinTier: "T5", MaxTier: "T5", MaxDirectCostUSD: 1e-12}
	cfg.Providers[0] = config.ProviderConfig{ID: "anthropic", BaseURL: server.URL, Auth: string(config.ProviderAuthClaudeOAuthPassthrough)}
	model := func(id, tier string) config.ModelConfig {
		return config.ModelConfig{ID: id, Provider: "anthropic", Tier: tier, Available: true, Capabilities: []string{"chat"},
			ContextWindow: 200_000, MaxOutputTokens: 1_024, InputPrice: 1, OutputPrice: 5, SuccessPrior: 1}
	}
	cfg.Models = []config.ModelConfig{model("claude-haiku-4-5", "T1"), model("claude-opus-5", "T6")}
	delete(env, "TEST_LAYA_TOKEN")
	delete(env, "TEST_PROVIDER_KEY")
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	send := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
		request.Header.Set("Authorization", "Bearer native-secret")
		request.Header.Set(upstreamauth.ClaudeTokenHeader, "native-secret")
		request.Header.Set("X-Claude-Code-Session-Id", "0f5e7c1a-3b2d-4e6f-8a9b-1c2d3e4f5a6b")
		response := httptest.NewRecorder()
		a.Handler().ServeHTTP(response, request)
		return response
	}
	message := func(id, stream string) string {
		return `{"model":"` + id + `","max_tokens":32` + stream + `,"messages":[{"role":"user","content":"hi"}]}`
	}

	// The second request moves the same session to a lower tier.
	for _, id := range []string{"claude-opus-5", "claude-haiku-4-5"} {
		if response := send(http.MethodPost, "/v1/messages", message(id, "")); response.Code != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s", id, response.Code, response.Body)
		}
	}
	// A gateway-owned continuation may move to a lower tier too.
	first := send(http.MethodPost, "/v1/responses", `{"model":"claude-opus-5","input":"hi"}`)
	var created struct{ ID string }
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("Responses: status=%d body=%s", first.Code, first.Body)
	}
	if next := send(http.MethodPost, "/v1/responses", `{"model":"claude-haiku-4-5","previous_response_id":"`+created.ID+`","input":"again"}`); next.Code != http.StatusOK {
		t.Fatalf("continuation: status=%d body=%s", next.Code, next.Body)
	}
	for _, stream := range []string{"", `,"stream":true`} {
		response := send(http.MethodPost, "/v1/messages", message("mindctl-auto", stream))
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "routing is disabled") {
			t.Fatalf("mindctl-auto: status=%d body=%s", response.Code, response.Body)
		}
	}
	classified, calls := upstream.snapshot()
	if classified != 0 || len(calls) != 4 || calls[0].model != "claude-opus-5" || calls[1].model != "claude-haiku-4-5" ||
		calls[2].model != "claude-opus-5" || calls[3].model != "claude-haiku-4-5" {
		t.Fatalf("classifier calls=%d upstream=%+v", classified, calls)
	}

	// Named requests share one session, which keeps compression stable.
	var sessions int
	if err := a.store.SQL().QueryRow("SELECT count(*) FROM routing_sessions").Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("sessions=%d err=%v; want 1", sessions, err)
	}

	list := send(http.MethodGet, "/v1/models", "").Body.String()
	if strings.Contains(list, "mindctl-auto") || !strings.Contains(list, "claude-opus-5") {
		t.Fatalf("model list = %s", list)
	}
	if response := send(http.MethodGet, "/v1/models/mindctl-auto", ""); response.Code == http.StatusOK {
		t.Fatalf("mindctl-auto detail = %s", response.Body)
	}
}
