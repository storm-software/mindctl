package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/classifier"
	"github.com/storm-software/mindctl/internal/api"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/executor"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/router"
	"github.com/storm-software/mindctl/internal/storage"
)

func fixture(t *testing.T) (config.Config, map[string]string) {
	t.Helper()
	return config.Config{
			Listen: "127.0.0.1:0", ClientAuth: config.ClientAuthConfig{TokenEnv: "TEST_GATEWAY_TOKEN"},
			Classifier: config.ClassifierConfig{Endpoint: "https://laya.example.com", TokenEnv: "TEST_LAYA_TOKEN"},
			Compression: config.CompressionConfig{Enabled: new(false)}, // no runtime download in tests
			SQLite:     config.SQLiteConfig{Path: filepath.Join(t.TempDir(), "gateway.db")},
			Encryption: config.EncryptionConfig{ActiveKeyID: "active", Keys: map[string]string{"active": "TEST_ENCRYPTION_KEY", "old": "TEST_OLD_KEY"}},
			Routing:    config.RoutingConfig{MinTier: "T0", MaxTier: "T6"},
			Providers:  []config.ProviderConfig{{ID: "openai", BaseURL: "https://provider.example.com", APIKeyEnv: "TEST_PROVIDER_KEY"}},
			Models:     []config.ModelConfig{{ID: "first", Provider: "openai", Tier: "T4", Available: true, Capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, ContextWindow: 32000, InputPrice: 2, OutputPrice: 8, SuccessPrior: .9, TaskSuccessPriors: map[string]float64{"coding": .95}}},
		}, map[string]string{
			"TEST_GATEWAY_TOKEN": "private-gateway-token", "TEST_LAYA_TOKEN": "private-laya-token", "TEST_PROVIDER_KEY": "private-provider-token",
			"TEST_ENCRYPTION_KEY": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)),
			"TEST_OLD_KEY":        base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32)),
		}
}

func lookup(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) { value, ok := env[name]; return value, ok }
}

func status(a *App, path string) int {
	r := httptest.NewRecorder()
	a.Handler().ServeHTTP(r, httptest.NewRequest("GET", path, nil))
	return r.Code
}

func TestMessagesRouteIsOptInAndAuthenticated(t *testing.T) {
	cfg, env := fixture(t)
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if got := status(app, "/v1/messages"); got != http.StatusNotFound {
		t.Fatalf("disabled Messages status=%d", got)
	}
	_ = app.Close()
	cfg.ClaudeMessages.Enabled = true
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.Providers = append(cfg.Providers, config.ProviderConfig{ID: "anthropic", BaseURL: "https://api.anthropic.com", Auth: string(config.ProviderAuthClaudeOAuthPassthrough)})
	app, err = newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"mindctl-auto","max_tokens":4,"messages":[]}`))
	request.Header.Set("Authorization", "Bearer claude-native")
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), `"type":"error"`) {
		t.Fatalf("missing gateway auth: %d %s", response.Code, response.Body.String())
	}
	request.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
	response = httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"type":"error"`) {
		t.Fatalf("invalid request: %d %s", response.Code, response.Body.String())
	}
	for _, test := range []struct {
		name         string
		method       string
		gatewayToken string
		duplicate    bool
		want         int
	}{
		{name: "invalid gateway token", method: http.MethodPost, gatewayToken: "wrong", want: http.StatusUnauthorized},
		{name: "ambiguous gateway token", method: http.MethodPost, gatewayToken: env["TEST_GATEWAY_TOKEN"], duplicate: true, want: http.StatusUnauthorized},
		{name: "GET not allowed after auth", method: http.MethodGet, gatewayToken: env["TEST_GATEWAY_TOKEN"], want: http.StatusMethodNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "/v1/messages", nil)
			request.Header.Set("Authorization", "Bearer claude-native")
			request.Header.Add("X-Mindctl-Token", test.gatewayToken)
			if test.duplicate {
				request.Header.Add("X-Mindctl-Token", test.gatewayToken)
			}
			response := httptest.NewRecorder()
			app.Handler().ServeHTTP(response, request)
			if response.Code != test.want || !strings.Contains(response.Body.String(), `"type":"error"`) || strings.Contains(response.Body.String(), "claude-native") {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}

func TestExternalIdentityProviderReplacesStaticTokens(t *testing.T) {
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/openid-configuration" {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer": idp.URL, "authorization_endpoint": idp.URL + "/authorize", "token_endpoint": idp.URL + "/token", "jwks_uri": idp.URL + "/jwks",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"active": r.PostFormValue("token") == "user-key", "sub": "user-1"})
	}))
	defer idp.Close()
	cfg, env := fixture(t)
	cfg.ClientAuth.TokenEnv = ""
	cfg.ClientAuth.Introspection = config.IntrospectionConfig{URL: idp.URL + "/introspect", ClientID: "mindctl", ClientSecretEnv: "TEST_IDP_SECRET"}
	cfg.Management = config.ManagementConfig{Enabled: true, OIDC: config.OIDCConfig{Issuer: idp.URL, ClientID: "dashboard", Audience: "https://mindctl.test"}}
	env["TEST_IDP_SECRET"] = "idp-secret"
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for key, want := range map[string]int{"user-key": http.StatusBadRequest, "other-key": http.StatusUnauthorized} {
		request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"mindctl-auto","messages":[]}`))
		request.Header.Set("Authorization", "Bearer "+key)
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s: status=%d body=%s", key, response.Code, response.Body.String())
		}
	}
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/dashboard/oidc", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), idp.URL+"/authorize") {
		t.Fatalf("dashboard sign-in config: %d %s", response.Code, response.Body.String())
	}
}

func TestChatCompletionsUsesAuthorizationBearer(t *testing.T) {
	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"mindctl-auto","messages":[]}`))
	request.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("custom header status=%d body=%s", response.Code, response.Body.String())
	}
	request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"mindctl-auto","messages":[]}`))
	request.Header.Set("Authorization", "Bearer "+env["TEST_GATEWAY_TOKEN"])
	response = httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("authorized status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestCatalogPreservesExplicitOnly(t *testing.T) {
	cfg, env := fixture(t)
	cfg.Models[0].ExplicitOnly = true
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	if !app.catalog[0].ExplicitOnly {
		t.Fatal("explicit_only was lost when mapping the catalog")
	}
}

func TestMessagesHandlerCrossProviderCredentialsWithRealAdapters(t *testing.T) {
	var openAICalls, anthropicCalls atomic.Int32
	openAIServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		openAICalls.Add(1)
		body, _ := io.ReadAll(request.Body)
		if request.URL.Path != "/v1/responses" || request.Header.Get("Authorization") != "Bearer private-provider-token" || request.Header.Get("anthropic-beta") != "" || request.Header.Get("X-Mindctl-Token") != "" || strings.Contains(string(body), "native-secret") {
			t.Error("Claude credential or header crossed to separately credentialed provider")
		}
		_, _ = io.WriteString(w, `{"id":"upstream","status":"completed","model":"first","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"openai-ok"}]}],"usage":{"input_tokens":4,"output_tokens":2}}`)
	}))
	defer openAIServer.Close()
	anthropicServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		anthropicCalls.Add(1)
		if request.URL.Path != "/v1/messages" || request.Header.Get("Authorization") != "Bearer native-secret" || request.Header.Get("anthropic-beta") != "oauth-2025-04-20,feature-x" || request.Header.Get("X-Mindctl-Token") != "" {
			t.Error("Anthropic did not receive native request-scoped credential")
		}
		_, _ = io.WriteString(w, `{"id":"upstream","role":"assistant","content":[{"type":"text","text":"anthropic-ok"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":2}}`)
	}))
	defer anthropicServer.Close()
	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.ClaudeMessages.Enabled = true
	cfg.Providers[0].BaseURL = openAIServer.URL
	cfg.Providers = append(cfg.Providers, config.ProviderConfig{ID: "anthropic", BaseURL: anthropicServer.URL, Auth: string(config.ProviderAuthClaudeOAuthPassthrough)})
	cfg.Models[0].MaxOutputTokens = 256
	claude := cfg.Models[0]
	claude.ID, claude.Provider = "claude", "anthropic"
	cfg.Models = append(cfg.Models, claude)
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for _, test := range []struct {
		name, model, want string
		status            int
	}{
		{name: "separate API key", model: "first", want: "openai-ok", status: http.StatusOK},
		{name: "subscription", model: "claude", want: "anthropic-ok", status: http.StatusOK},
		{name: "unknown concrete model", model: "unknown", want: "unknown", status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := `{"model":"` + test.model + `","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`
			request := httptest.NewRequest(http.MethodPost, "/v1/messages?beta=true", strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer native-secret")
			request.Header.Set("anthropic-beta", "oauth-2025-04-20,feature-x")
			request.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
			response := httptest.NewRecorder()
			app.Handler().ServeHTTP(response, request)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.want) {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
	if openAICalls.Load() != 1 || anthropicCalls.Load() != 1 {
		t.Fatalf("provider calls openai=%d anthropic=%d", openAICalls.Load(), anthropicCalls.Load())
	}
}

func TestMessagesHandlerStreamsToolFragmentsWithoutLeakingClaudeHeaders(t *testing.T) {
	openAIServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer private-provider-token" || request.Header.Get("anthropic-beta") != "" {
			t.Error("Claude headers crossed into OpenAI stream")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.output_item.added\ndata: {\"item\":{\"id\":\"fc_1\",\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"lookup\"}}\n\n"+
			"event: response.function_call_arguments.delta\ndata: {\"item_id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":\"lookup\",\"delta\":\"{\\\"q\\\":\"}\n\n"+
			"event: response.function_call_arguments.delta\ndata: {\"item_id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":\"lookup\",\"delta\":\"\\\"x\\\"}\"}\n\n"+
			"event: response.completed\ndata: {\"response\":{\"id\":\"upstream\",\"status\":\"completed\",\"usage\":{\"input_tokens\":4,\"output_tokens\":3}}}\n\n")
	}))
	defer openAIServer.Close()
	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.ClaudeMessages.Enabled = true
	cfg.Providers[0].BaseURL = openAIServer.URL
	cfg.Providers = append(cfg.Providers, config.ProviderConfig{ID: "anthropic", BaseURL: "https://api.anthropic.com", Auth: string(config.ProviderAuthClaudeOAuthPassthrough)})
	cfg.Models[0].MaxOutputTokens = 256
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"first","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`))
	request.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
	request.Header.Set("Authorization", "Bearer native-secret")
	request.Header.Set("anthropic-beta", "feature-x")
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"id":"call_1"`) || !strings.Contains(response.Body.String(), `"partial_json":"{\"q\":"`) || !strings.Contains(response.Body.String(), `"partial_json":"\"x\"}"`) || !strings.Contains(response.Body.String(), "event: message_stop") || strings.Contains(response.Body.String(), "native-secret") {
		t.Fatalf("status=%d stream=%s", response.Code, response.Body.String())
	}
}

func TestNewInitializesStorageKeyringAndStableHandler(t *testing.T) {
	cfg, env := fixture(t)
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if a.Handler() != a.Handler() || status(a, "/healthz") != 200 || status(a, "/readyz") != 200 {
		t.Fatal("operational handler is not stable and ready")
	}
	if !a.catalog[0].Capabilities.HostedTools["web_search"] {
		t.Fatal("web_search capability was not mapped")
	}
	var migrations int
	if err := a.store.SQL().QueryRow("SELECT count(*) FROM schema_migrations").Scan(&migrations); err != nil || migrations != 17 {
		t.Fatalf("migrations=%d err=%v", migrations, err)
	}
	old, err := contentcrypto.New("old", map[string][]byte{"old": bytes.Repeat([]byte{2}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := old.Encrypt([]byte("rotation proof"))
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := a.keyring.Decrypt(envelope)
	if err != nil || string(plaintext) != "rotation proof" {
		t.Fatalf("old key decrypt: %v", err)
	}
	envelope, err = a.keyring.Encrypt([]byte("active proof"))
	if err != nil || envelope.KeyID != "active" {
		t.Fatalf("active encryption: %v", err)
	}
}

func TestNewCreatesDebugTraceInUserCacheWhenEnabled(t *testing.T) {
	cacheHome := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	cfg, env := fixture(t)
	cfg.Debug = true

	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if a.debugTrace == nil {
		t.Fatal("debug trace was not initialized")
	}
	path := a.debugTrace.Path()
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if filepath.Dir(path) != filepath.Join(cacheHome, "mindctl", "logs") {
		t.Fatalf("trace path = %q", path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("trace file: %v", err)
	}
}

func TestNewUsesTheDefaultResponseBodyLimit(t *testing.T) {
	cfg, env := fixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"id":"upstream","status":"completed","model":"first","output":[]}`))
	}))
	t.Cleanup(server.Close)
	cfg.Classifier.Endpoint = server.URL
	cfg.Providers[0].BaseURL = server.URL
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"mindctl-auto","input":"hello"}`))
	req.Header.Set("Authorization", "Bearer "+env["TEST_GATEWAY_TOKEN"])
	rr := httptest.NewRecorder()
	a.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestConfiguredProvidersUsesDeepSeekResponsesEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer deepseek-token" {
			t.Fatalf("method=%s path=%s authorization=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, `{"id":"upstream","status":"completed","model":"deepseek-flash","output":[]}`)
	}))
	defer server.Close()

	providers, err := configuredProviders([]config.ProviderConfig{{
		ID: "deepseek", BaseURL: server.URL, APIKeyEnv: "DEEPSEEK_API_TOKEN",
	}}, func(name string) (string, bool) {
		return "deepseek-token", name == "DEEPSEEK_API_TOKEN"
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = providers["deepseek"].Execute(context.Background(), domain.Model{
		ID: "deepseek-flash", UpstreamID: "deepseek-flash", Capabilities: domain.Capabilities{Text: true},
	}, inference.Request{Model: "deepseek-flash", Input: []inference.Item{{Type: "message", Role: "user", Text: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConfiguredProvidersUsesMetaResponsesEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer meta-token" {
			t.Fatalf("method=%s path=%s authorization=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, `{"id":"upstream","status":"completed","model":"muse-spark-1.3","output":[]}`)
	}))
	defer server.Close()

	providers, err := configuredProviders([]config.ProviderConfig{{
		ID: "meta", BaseURL: server.URL, APIKeyEnv: "MUSE_API_KEY",
	}}, func(name string) (string, bool) {
		return "meta-token", name == "MUSE_API_KEY"
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = providers["meta"].Execute(context.Background(), domain.Model{
		ID: "muse-spark-1.3", UpstreamID: "muse-spark-1.3", Capabilities: domain.Capabilities{Text: true},
	}, inference.Request{Model: "muse-spark-1.3", Input: []inference.Item{{Type: "message", Role: "user", Text: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUnavailableLayaPreservesT4Fallback(t *testing.T) {
	cfg, env := fixture(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"id":"upstream","status":"completed","model":"first","output":[]}`)
	}))
	defer provider.Close()
	cfg.Classifier = config.ClassifierConfig{Endpoint: "http://127.0.0.1:1", TokenEnv: "TEST_LAYA_TOKEN"}
	cfg.Providers[0].BaseURL = provider.URL
	env["TEST_LAYA_TOKEN"] = "private-laya-token"
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	output, err := a.executor.Execute(context.Background(), executor.Input{
		ClientID: "classifier-fallback", Request: inference.Request{Model: "mindctl-auto", Input: []inference.Item{{Type: "message", Role: "user", Text: "hello"}}},
		Models: a.catalog, Features: domain.RequestFeatures{NeedsText: true}, MinTier: &a.minTier, MaxTier: &a.maxTier, SafeFallbackTier: a.safeFallbackTier,
		ProviderCredentials: a.providerCredentials, ProviderAvailability: a.providerAvailability,
	})
	if err != nil || output.Decision.Tier < domain.T4 {
		t.Fatalf("decision=%+v err=%v", output.Decision, err)
	}
}

func TestChatGPTOAuthRequestSucceedsWithoutOpenAIAPIKey(t *testing.T) {
	var providerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/classify":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/responses":
			call := providerCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer oauth.jwt" || r.Header.Get("ChatGPT-Account-Id") != "account-1" {
				t.Fatalf("headers=%v", r.Header)
			}
			if got := r.Header.Get("x-openai-internal-codex-responses-lite"); (call == 3 && got != "true") || (call != 3 && got != "") {
				t.Fatalf("call=%d responses-lite header=%q", call, got)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			reasoning, _ := body["reasoning"].(map[string]any)
			include, _ := body["include"].([]any)
			streamOptions, _ := body["stream_options"].(map[string]any)
			metadata, _ := body["client_metadata"].(map[string]any)
			textControls, _ := body["text"].(map[string]any)
			tools, _ := body["tools"].([]any)
			input, _ := body["input"].([]any)
			if body["model"] != "first" || body["tool_choice"] != "auto" || body["parallel_tool_calls"] != true ||
				body["store"] != false || body["stream"] != true || reasoning["effort"] != "high" || reasoning["summary"] != "auto" ||
				len(include) != 1 || include[0] != "reasoning.encrypted_content" || body["prompt_cache_key"] != "cache-key" ||
				body["service_tier"] != "priority" || streamOptions["reasoning_summary_delivery"] != "sequential_cutoff" ||
				metadata["thread_id"] != "thread-1" || textControls["verbosity"] != "high" {
				t.Fatalf("body=%v", body)
			}
			if call <= 2 {
				if len(tools) != 2 {
					t.Fatalf("body=%v", body)
				}
				customTool, _ := tools[1].(map[string]any)
				customFormat, _ := customTool["format"].(map[string]any)
				if customTool["type"] != "custom" || customTool["name"] != "apply_patch" || customFormat["type"] != "grammar" {
					t.Fatalf("body=%v", body)
				}
			}
			if call == 1 && len(input) != 2 {
				t.Fatalf("initial input=%v", input)
			}
			if call == 2 {
				if len(input) != 4 {
					t.Fatalf("continuation input=%v", input)
				}
				customCall, _ := input[2].(map[string]any)
				customOutput, _ := input[3].(map[string]any)
				if customCall["type"] != "custom_tool_call" || customCall["input"] != "*** Begin Patch" ||
					customOutput["type"] != "custom_tool_call_output" || customOutput["output"] != "Done!" {
					t.Fatalf("continuation input=%v", input)
				}
				if _, present := customOutput["input"]; present {
					t.Fatalf("Codex custom-tool continuation sent input field: %v", customOutput)
				}
			}
			if call == 3 {
				if len(tools) != 0 || len(input) != 3 {
					t.Fatalf("responses-lite body=%v", body)
				}
				additional, _ := input[0].(map[string]any)
				additionalTools, _ := additional["tools"].([]any)
				if len(additionalTools) != 1 {
					t.Fatalf("responses-lite input=%v", input)
				}
				namespace, _ := additionalTools[0].(map[string]any)
				namespaceTools, _ := namespace["tools"].([]any)
				developer, _ := input[1].(map[string]any)
				if additional["id"] != "at_tools" || additional["type"] != "additional_tools" || additional["role"] != "developer" ||
					namespace["type"] != "namespace" || namespace["name"] != "functions" ||
					len(namespaceTools) != 2 || developer["id"] != "msg_dev" || developer["role"] != "developer" {
					t.Fatalf("responses-lite input=%v", input)
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			if call == 1 {
				_, _ = w.Write([]byte("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}}\n\n"))
				_, _ = w.Write([]byte("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":{\"id\":\"fc_1\",\"type\":\"function_call\",\"call_id\":\"call_lookup\",\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\\\"x\\\"}\"}}\n\n"))
				_, _ = w.Write([]byte("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"ctc_1\",\"type\":\"custom_tool_call\",\"call_id\":\"call_patch\",\"name\":\"apply_patch\",\"input\":\"*** Begin Patch\"}}\n\n"))
			}
			_, _ = w.Write([]byte("event: response.completed\ndata: {\"response\":{\"id\":\"upstream\",\"status\":\"completed\",\"model\":\"first\",\"output\":[]}}\n\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.Classifier.Endpoint = server.URL
	cfg.Providers[0].BaseURL = server.URL
	cfg.Providers[0].Auth = string(config.ProviderAuthChatGPTOAuthPassthrough)
	cfg.Providers[0].APIKeyEnv = ""
	delete(env, "TEST_PROVIDER_KEY")
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	initialBody := `{
  "model":"mindctl-auto",
  "instructions":"be concise",
  "input":[
    {"type":"message","role":"developer","content":[{"type":"input_text","text":"follow repository instructions"}]},
    {"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}
  ],
  "tools":[
    {"type":"function","name":"lookup","description":"find","parameters":{"type":"object"},"strict":true},
    {"type":"custom","name":"apply_patch","description":"apply a patch","format":{"type":"grammar","syntax":"lark","definition":"start: PATCH"}}
  ],
  "tool_choice":"auto",
  "parallel_tool_calls":true,
  "reasoning":{"effort":"high","summary":"auto"},
  "store":false,
  "stream":true,
  "stream_options":{"reasoning_summary_delivery":"sequential_cutoff"},
  "include":["reasoning.encrypted_content"],
  "service_tier":"priority",
  "prompt_cache_key":"cache-key",
  "text":{"verbosity":"high"},
  "client_metadata":{"thread_id":"thread-1"}
}`
	continuationBody := strings.Replace(initialBody,
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}`,
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]},
    {"type":"custom_tool_call","call_id":"call_patch","name":"apply_patch","input":"*** Begin Patch"},
    {"type":"custom_tool_call_output","call_id":"call_patch","output":"Done!"}`,
		1,
	)
	liteBody := `{
  "model":"mindctl-auto",
  "input":[
    {"id":"at_tools","type":"additional_tools","role":"developer","tools":[
      {"type":"namespace","name":"functions","description":"","tools":[
        {"type":"function","name":"lookup","description":"find","parameters":{"type":"object"},"strict":true},
        {"type":"custom","name":"apply_patch","description":"apply a patch","format":{"type":"grammar","syntax":"lark","definition":"start: PATCH"}}
      ]}
    ]},
    {"id":"msg_dev","type":"message","role":"developer","content":[{"type":"input_text","text":"follow repository instructions"}]},
    {"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}
  ],
  "tool_choice":"auto",
  "parallel_tool_calls":true,
  "reasoning":{"effort":"high","summary":"auto","context":"all_turns"},
  "store":false,
  "stream":true,
  "stream_options":{"reasoning_summary_delivery":"sequential_cutoff"},
  "include":["reasoning.encrypted_content"],
  "service_tier":"priority",
  "prompt_cache_key":"cache-key",
  "text":{"verbosity":"high"},
  "client_metadata":{"thread_id":"thread-1"}
}`
	request := func(accountID, body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
		req.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
		req.Header.Set("Authorization", "Bearer oauth.jwt")
		if accountID != "" {
			req.Header.Set("ChatGPT-Account-Id", accountID)
		}
		return req
	}

	rr := httptest.NewRecorder()
	a.Handler().ServeHTTP(rr, request("account-1", initialBody))
	if rr.Code != http.StatusOK || providerCalls.Load() != 1 {
		t.Fatalf("status=%d calls=%d body=%s", rr.Code, providerCalls.Load(), rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"type":"custom_tool_call"`) || !strings.Contains(rr.Body.String(), `"input":"*** Begin Patch"`) {
		t.Fatalf("custom tool event body=%s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"type":"message"`) || !strings.Contains(rr.Body.String(), `"role":"assistant"`) ||
		!strings.Contains(rr.Body.String(), `"content":[{"text":"hello","type":"output_text"}]`) ||
		!strings.Contains(rr.Body.String(), `"type":"function_call"`) || !strings.Contains(rr.Body.String(), `"arguments":"{\"q\":\"x\"}"`) {
		t.Fatalf("native output item body=%s", rr.Body.String())
	}

	rr = httptest.NewRecorder()
	a.Handler().ServeHTTP(rr, request("account-1", continuationBody))
	if rr.Code != http.StatusOK || providerCalls.Load() != 2 {
		t.Fatalf("continuation status=%d calls=%d body=%s", rr.Code, providerCalls.Load(), rr.Body.String())
	}

	rr = httptest.NewRecorder()
	a.Handler().ServeHTTP(rr, request("account-1", liteBody))
	if rr.Code != http.StatusOK || providerCalls.Load() != 3 {
		t.Fatalf("responses-lite status=%d calls=%d body=%s", rr.Code, providerCalls.Load(), rr.Body.String())
	}

	rr = httptest.NewRecorder()
	a.Handler().ServeHTTP(rr, request("", initialBody))
	if rr.Code == http.StatusOK || providerCalls.Load() != 3 {
		t.Fatalf("missing account status=%d calls=%d body=%s", rr.Code, providerCalls.Load(), rr.Body.String())
	}
}

func TestClaudeOAuthRequestSucceedsWithoutAnthropicAPIKey(t *testing.T) {
	var providerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/classify":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/v1/messages":
			providerCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer claude.oauth" || r.Header.Get("x-api-key") != "" ||
				r.Header.Get("anthropic-beta") != "oauth-2025-04-20" {
				t.Fatalf("headers=%v", r.Header)
			}
			_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.Classifier.Endpoint = server.URL
	cfg.Providers[0] = config.ProviderConfig{
		ID:      "anthropic",
		BaseURL: server.URL,
		Auth:    string(config.ProviderAuthClaudeOAuthPassthrough),
	}
	cfg.Models[0].Provider = "anthropic"
	delete(env, "TEST_PROVIDER_KEY")
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	request := func(token string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"mindctl-auto","input":"hello"}`))
		req.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
		if token != "" {
			req.Header.Set("X-Mindctl-Claude-Token", token)
		}
		return req
	}

	rr := httptest.NewRecorder()
	a.Handler().ServeHTTP(rr, request("claude.oauth"))
	if rr.Code != http.StatusOK || providerCalls.Load() != 1 || !strings.Contains(rr.Body.String(), `"text":"hello"`) {
		t.Fatalf("status=%d calls=%d body=%s", rr.Code, providerCalls.Load(), rr.Body.String())
	}

	rr = httptest.NewRecorder()
	a.Handler().ServeHTTP(rr, request(""))
	if rr.Code == http.StatusOK || providerCalls.Load() != 1 {
		t.Fatalf("missing credential status=%d calls=%d body=%s", rr.Code, providerCalls.Load(), rr.Body.String())
	}
}

func TestChatGPTStreamReplaysEncryptedReasoningBeforeFunctionResult(t *testing.T) {
	var providerCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/classify":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/responses":
			call := providerCalls.Add(1)
			var body struct {
				Input []json.RawMessage `json:"input"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if call == 1 {
				if len(body.Input) != 1 {
					t.Fatalf("initial input count=%d", len(body.Input))
				}
			} else if call == 2 {
				if len(body.Input) != 6 {
					t.Fatalf("continuation input count=%d", len(body.Input))
				}
				var reasoning, functionCall, functionOutput, customOutput, computerOutput map[string]any
				if err := json.Unmarshal(body.Input[1], &reasoning); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(body.Input[2], &functionCall); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(body.Input[3], &functionOutput); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(body.Input[4], &customOutput); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(body.Input[5], &computerOutput); err != nil {
					t.Fatal(err)
				}
				if reasoning["id"] != "rs_1" || reasoning["type"] != "reasoning" || reasoning["encrypted_content"] != "opaque-openai-state" ||
					!reflect.DeepEqual(reasoning["summary"], []any{map[string]any{"type": "summary_text", "text": "safe summary"}}) ||
					functionCall["id"] != "fc_1" || functionCall["type"] != "function_call" || functionCall["call_id"] != "call_lookup" ||
					functionOutput["type"] != "function_call_output" || functionOutput["call_id"] != "call_lookup" || functionOutput["output"] != `{"found":true}` ||
					customOutput["type"] != "custom_tool_call_output" || customOutput["call_id"] != "call_custom" || customOutput["output"] != `{"done":true}` ||
					computerOutput["type"] != "computer_call_output" || computerOutput["call_id"] != "call_computer" || computerOutput["output"] != `{"done":true}` {
					t.Fatal("continuation ordering or opaque state was lost")
				}
				for _, item := range []map[string]any{functionOutput, customOutput, computerOutput} {
					if _, present := item["input"]; present {
						t.Fatal("unexpected input field")
					}
				}
			} else {
				t.Fatalf("unexpected provider call %d", call)
			}

			w.Header().Set("Content-Type", "text/event-stream")
			if call == 1 {
				_, _ = io.WriteString(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"rs_1\",\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"safe summary\"}],\"encrypted_content\":\"opaque-openai-state\"}}\n\n")
				_, _ = io.WriteString(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":{\"id\":\"fc_1\",\"type\":\"function_call\",\"call_id\":\"call_lookup\",\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\\\"mindctl\\\"}\"}}\n\n")
			}
			_, _ = io.WriteString(w, "event: response.completed\ndata: {\"response\":{\"id\":\"upstream\",\"status\":\"completed\",\"model\":\"first\",\"output\":[]}}\n\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.Classifier.Endpoint = server.URL
	cfg.Providers[0].BaseURL = server.URL
	cfg.Providers[0].Auth = string(config.ProviderAuthChatGPTOAuthPassthrough)
	cfg.Providers[0].APIKeyEnv = ""
	delete(env, "TEST_PROVIDER_KEY")
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })

	request := func(body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
		req.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
		req.Header.Set("Authorization", "Bearer oauth.jwt")
		req.Header.Set("ChatGPT-Account-Id", "account-1")
		return req
	}
	initial := httptest.NewRecorder()
	app.Handler().ServeHTTP(initial, request(`{"model":"mindctl-auto","stream":true,"input":"find Mindctl"}`))
	if initial.Code != http.StatusOK || !strings.Contains(initial.Body.String(), `"type":"reasoning"`) || !strings.Contains(initial.Body.String(), `"summary":[{"type":"summary_text","text":"safe summary"}]`) || !strings.Contains(initial.Body.String(), `"encrypted_content":"opaque-openai-state"`) {
		t.Fatalf("initial response did not preserve reasoning: status=%d", initial.Code)
	}
	const responseIDKey = `"response_id":"`
	responseIDStart := strings.Index(initial.Body.String(), responseIDKey)
	if responseIDStart < 0 {
		t.Fatal("initial response has no gateway response ID")
	}
	responseID := strings.SplitN(initial.Body.String()[responseIDStart+len(responseIDKey):], `"`, 2)[0]

	continuation := httptest.NewRecorder()
	app.Handler().ServeHTTP(continuation, request(`{"model":"mindctl-auto","stream":true,"previous_response_id":"`+responseID+`","input":[{"type":"function_call_output","call_id":"call_lookup","output":"{\"found\":true}"},{"type":"custom_tool_call_output","call_id":"call_custom","output":"{\"done\":true}"},{"type":"computer_call_output","call_id":"call_computer","output":"{\"done\":true}"}]}`))
	if continuation.Code != http.StatusOK || providerCalls.Load() != 2 {
		t.Fatalf("continuation status=%d calls=%d", continuation.Code, providerCalls.Load())
	}
}

func TestSQLiteFailureChangesReadinessButNotHealth(t *testing.T) {
	cfg, env := fixture(t)
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if _, err := a.store.SQL().Exec("PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatal(err)
	}
	if status(a, "/readyz") != 503 || status(a, "/healthz") != 200 {
		t.Fatal("SQLite failure did not affect readiness independently")
	}
}

func TestCloseIsConcurrentIdempotentAndReleasesSQLite(t *testing.T) {
	cfg, env := fixture(t)
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := a.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err := a.store.SQL().Ping(); err == nil {
		t.Fatal("database remains open")
	}
	if status(a, "/readyz") != 503 || status(a, "/healthz") != 200 {
		t.Fatal("closed app operational state is incorrect")
	}
}

func TestFiniteRetentionMaintenanceDeletesOnlyEncryptedContent(t *testing.T) {
	cfg, env := fixture(t)
	cfg.SQLite.Retention = time.Hour
	cfg.SQLite.RetentionMaintenanceInterval = time.Minute
	clock := newManualRetentionClock(time.Date(2026, 9, 21, 15, 0, 0, 0, time.UTC))
	completed := make(chan error, 1)
	var a *App
	var err error
	a, err = newWithLookupWithMaintenance(context.Background(), cfg, lookup(env), retentionMaintenanceOptions{
		Clock:            clock,
		OperationTimeout: time.Second,
		DeleteExpiredContent: func(ctx context.Context, retention time.Duration, now time.Time) (int64, error) {
			if _, ok := ctx.Deadline(); !ok {
				return 0, errors.New("retention operation has no deadline")
			}
			return a.store.DeleteExpiredContent(ctx, retention, now)
		},
		OnCycleComplete: func(err error) { completed <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	record := storage.RequestRecord{
		ID:         "expired-content",
		CreatedAt:  clock.Now().Add(-time.Hour - time.Nanosecond),
		Prompt:     []byte("expired prompt"),
		Answer:     []byte("expired answer"),
		RawContent: []byte("expired raw content"),
		RejectedOutputs: [][]byte{
			[]byte("expired rejection"),
		},
		Decision: router.Decision{Tier: domain.T4, ModelID: "first", Provider: "provider", Reasons: []string{"retained telemetry"}},
	}
	if err := a.store.WithTx(context.Background(), func(tx storage.Tx) error { return tx.InsertRequest(record) }); err != nil {
		t.Fatal(err)
	}
	clock.Tick()
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	got, err := a.store.GetRequest(context.Background(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Prompt != nil || got.Answer != nil || got.RawContent != nil || len(got.RejectedOutputs) != 0 || !reflect.DeepEqual(got.Decision, record.Decision) {
		t.Fatalf("retention removed telemetry or left encrypted content: %+v", got)
	}
}

func TestZeroRetentionOnlyExpiresContextSources(t *testing.T) {
	cfg, env := fixture(t)
	disabled := false
	cfg.Routing.Session.Enabled = &disabled
	// Sources stored before an opt-out must still expire.
	cfg.ContextManager.Enabled = &disabled
	clock := newManualRetentionClock(time.Date(2026, 9, 21, 15, 0, 0, 0, time.UTC))
	completed := make(chan error, 1)
	unexpected := func(context.Context, time.Duration, time.Time) (int64, error) {
		return 0, errors.New("unlimited retention deleted content or sessions")
	}
	contexts := 0
	a, err := newWithLookupWithMaintenance(context.Background(), cfg, lookup(env), retentionMaintenanceOptions{
		Clock: clock, DeleteExpiredContent: unexpected, DeleteExpiredSessions: unexpected,
		DeleteExpiredContexts: func(context.Context, time.Time) (int64, error) { contexts++; return 0, nil },
		OnCycleComplete:       func(err error) { completed <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	clock.Tick()
	if err := <-completed; err != nil || contexts != 1 {
		t.Fatalf("cycle error=%v context expirations=%d", err, contexts)
	}
}

func TestRetentionMaintenanceExpiresSessionsWithUnlimitedContent(t *testing.T) {
	cfg, env := fixture(t)
	clock := newManualRetentionClock(time.Date(2026, 9, 21, 15, 0, 0, 0, time.UTC))
	completed := make(chan error, 1)
	var sessionTTL time.Duration
	contentCalls := 0
	var a *App
	var err error
	a, err = newWithLookupWithMaintenance(context.Background(), cfg, lookup(env), retentionMaintenanceOptions{
		Clock: clock,
		DeleteExpiredContent: func(context.Context, time.Duration, time.Time) (int64, error) {
			contentCalls++
			return 0, nil
		},
		DeleteExpiredSessions: func(ctx context.Context, ttl time.Duration, now time.Time) (int64, error) {
			sessionTTL = ttl
			return a.store.DeleteExpiredSessions(ctx, ttl, now)
		},
		OnCycleComplete: func(err error) { completed <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	clock.Tick()
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	if sessionTTL != time.Hour || contentCalls != 0 {
		t.Fatalf("maintenance session ttl=%v content calls=%d; want 1h and none", sessionTTL, contentCalls)
	}
}

func TestRetentionMaintenanceFailureChangesReadiness(t *testing.T) {
	cfg, env := fixture(t)
	cfg.SQLite.Retention = time.Hour
	clock := newManualRetentionClock(time.Date(2026, 9, 21, 15, 0, 0, 0, time.UTC))
	completed := make(chan error, 1)
	a, err := newWithLookupWithMaintenance(context.Background(), cfg, lookup(env), retentionMaintenanceOptions{
		Clock: clock,
		DeleteExpiredContent: func(context.Context, time.Duration, time.Time) (int64, error) {
			return 0, errors.New("retention delete failed")
		},
		OnCycleComplete: func(err error) { completed <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	clock.Tick()
	if err := <-completed; err == nil {
		t.Fatal("maintenance failure was lost")
	}
	if status(a, "/healthz") != http.StatusOK || status(a, "/readyz") != http.StatusServiceUnavailable {
		t.Fatal("maintenance failure did not change readiness independently of health")
	}
}

func TestCloseWaitsForRetentionMaintenanceBeforeClosingSQLite(t *testing.T) {
	cfg, env := fixture(t)
	cfg.SQLite.Retention = time.Hour
	clock := newManualRetentionClock(time.Date(2026, 9, 21, 15, 0, 0, 0, time.UTC))
	started := make(chan struct{})
	pingWhileStopping := make(chan error, 1)
	var a *App
	var err error
	a, err = newWithLookupWithMaintenance(context.Background(), cfg, lookup(env), retentionMaintenanceOptions{
		Clock: clock,
		DeleteExpiredContent: func(ctx context.Context, _ time.Duration, _ time.Time) (int64, error) {
			close(started)
			<-ctx.Done()
			pingWhileStopping <- a.store.SQL().Ping()
			return 0, ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	clock.Tick()
	<-started
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-pingWhileStopping; err != nil {
		t.Fatalf("SQLite closed before retention maintenance stopped: %v", err)
	}
	if err := a.store.SQL().Ping(); err == nil {
		t.Fatal("SQLite remains open after shutdown")
	}
}

type manualRetentionTicker struct {
	ch      chan time.Time
	stop    sync.Once
	stopped chan struct{}
}

func (t *manualRetentionTicker) C() <-chan time.Time { return t.ch }
func (t *manualRetentionTicker) Stop()               { t.stop.Do(func() { close(t.stopped) }) }

type manualRetentionClock struct {
	now            time.Time
	ticker         *manualRetentionTicker
	newTickerCalls int
}

func newManualRetentionClock(now time.Time) *manualRetentionClock {
	return &manualRetentionClock{now: now, ticker: &manualRetentionTicker{ch: make(chan time.Time, 1), stopped: make(chan struct{})}}
}

func (c *manualRetentionClock) Now() time.Time { return c.now }

func (c *manualRetentionClock) NewTicker(time.Duration) retentionTicker {
	c.newTickerCalls++
	return c.ticker
}

func (c *manualRetentionClock) Tick() { c.ticker.ch <- c.now }

func TestNewFailsWhenEncryptionKeyIsMissing(t *testing.T) {
	cfg, env := fixture(t)
	for name, value := range env {
		t.Setenv(name, value)
	}
	t.Setenv("TEST_ENCRYPTION_KEY", "")
	a, err := New(context.Background(), cfg)
	if a != nil || err == nil || !strings.Contains(err.Error(), "encryption") || !strings.Contains(err.Error(), "TEST_ENCRYPTION_KEY") {
		t.Fatalf("app=%v err=%v", a, err)
	}
}

func TestNewRejectsInvalidRuntimeConfigWithoutSecretValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*config.Config, map[string]string)
	}{
		{"missing client token", func(_ *config.Config, env map[string]string) { delete(env, "TEST_GATEWAY_TOKEN") }},
		{"missing classifier token", func(_ *config.Config, env map[string]string) { delete(env, "TEST_LAYA_TOKEN") }},
		{"missing provider token", func(_ *config.Config, env map[string]string) { delete(env, "TEST_PROVIDER_KEY") }},
		{"malformed active key", func(_ *config.Config, env map[string]string) {
			env["TEST_ENCRYPTION_KEY"] = "not-base64-private-secret"
		}},
		{"malformed old key", func(_ *config.Config, env map[string]string) { env["TEST_OLD_KEY"] = "not-base64-private-secret" }},
		{"unknown active key", func(cfg *config.Config, _ map[string]string) { cfg.Encryption.ActiveKeyID = "absent" }},
		{"bad bounds", func(cfg *config.Config, _ map[string]string) { cfg.Routing.MinTier = "T9" }},
		{"no models", func(cfg *config.Config, _ map[string]string) { cfg.Models = nil }},
		{"all models disabled", func(cfg *config.Config, _ map[string]string) { cfg.Models[0].Available = false }},
		{"unusable provider", func(cfg *config.Config, _ map[string]string) { cfg.Providers[0].BaseURL = "not-a-url" }},
		{"invalid classifier endpoint", func(cfg *config.Config, _ map[string]string) { cfg.Classifier.Endpoint = "not-a-url" }},
		{"query classifier endpoint", func(cfg *config.Config, _ map[string]string) {
			cfg.Classifier.Endpoint = "https://laya.example.com?x=1"
		}},
		{"empty query classifier endpoint", func(cfg *config.Config, _ map[string]string) { cfg.Classifier.Endpoint = "https://laya.example.com?" }},
		{"fragment classifier endpoint", func(cfg *config.Config, _ map[string]string) {
			cfg.Classifier.Endpoint = "https://laya.example.com#section"
		}},
		{"empty fragment classifier endpoint", func(cfg *config.Config, _ map[string]string) { cfg.Classifier.Endpoint = "https://laya.example.com#" }},
		{"invalid classifier retry count", func(cfg *config.Config, _ map[string]string) { cfg.Classifier.MaxRetries = -1 }},
		{"SQLite cannot open", func(cfg *config.Config, _ map[string]string) {
			cfg.SQLite.Path = filepath.Join(t.TempDir(), "missing", "db")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, env := fixture(t)
			tc.mutate(&cfg, env)
			a, err := newWithLookup(context.Background(), cfg, lookup(env))
			if a != nil {
				_ = a.Close()
				t.Fatal("returned app on failure")
			}
			if err == nil {
				t.Fatal("invalid bootstrap succeeded")
			}
			for _, value := range env {
				if strings.Contains(err.Error(), value) {
					t.Fatal("error exposed a resolved secret")
				}
			}
		})
	}
}

func TestNewSnapshotsEachResolvedSecretOnce(t *testing.T) {
	cfg, env := fixture(t)
	reads := map[string]int{}
	a, err := newWithLookup(context.Background(), cfg, func(name string) (string, bool) {
		reads[name]++
		if reads[name] > 1 {
			return "changed-private-secret", true
		}
		value, ok := env[name]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if cfg.Classifier.TokenEnv != "TEST_LAYA_TOKEN" || cfg.Encryption.Keys["active"] != "TEST_ENCRYPTION_KEY" {
		t.Fatal("config mutated to resolved secrets")
	}
}

func TestBootstrapCatalogFeedsDeterministicPolicy(t *testing.T) {
	cfg, env := fixture(t)
	second := cfg.Models[0]
	second.ID = "second"
	cfg.Models = append(cfg.Models, second)
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	cfg.Models[0].TaskSuccessPriors["coding"] = 0
	cfg.Models[0].Capabilities[0] = "mutated"
	decision, err := a.policy.Decide(router.DecisionInput{
		Models: a.catalog, Floor: domain.T4, TaskType: domain.TaskCoding,
		Features: domain.RequestFeatures{NeedsText: true, NeedsImages: true, NeedsFunctions: true, NeedsJSONSchema: true, InputTokens: 1000, ContextTokens: 32000},
		MinTier:  &a.minTier, MaxTier: &a.maxTier, ProviderCredentials: a.providerCredentials, ProviderAvailability: a.providerAvailability,
	})
	if err != nil || decision.ModelID != "first" {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	if len(decision.Candidates) != 2 || decision.Candidates[0].SuccessProbability != .95 || decision.Candidates[0].DirectCost != .002 {
		t.Fatalf("candidate wiring = %+v", decision.Candidates)
	}
}

func TestClassifierUsesResolvedSecretAndCloseReleasesItsConnections(t *testing.T) {
	cfg, env := fixture(t)
	closed := make(chan struct{}, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-laya-token" || r.URL.Path != "/v1/classify" {
			t.Error("classifier was not wired to its endpoint and resolved credential")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	server.Start()
	defer server.Close()
	cfg.Classifier.Endpoint = server.URL
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	_, err = a.classifier.Classify(context.Background(), classifier.Input{Prompt: "test"})
	if !errors.Is(err, classifier.ErrUnavailable) {
		t.Fatalf("classification error = %v", err)
	}
	if status(a, "/readyz") != 200 {
		t.Fatal("remote classification failure changed local readiness")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("App.Close left its classifier connection open")
	}
}

func TestMessagesForwardsRecordedClaudeCodeRequestToAnthropicUnchanged(t *testing.T) {
	recorded, err := os.ReadFile(filepath.Join("..", "api", "testdata", "claude_code_2_1_283_tool_search.json"))
	if err != nil {
		t.Fatal(err)
	}
	var upstream atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/classify":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/v1/messages":
			body, _ := io.ReadAll(r.Body)
			upstream.Store(body)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":3,\"output_tokens\":1}}}\n\n"+
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n"+
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n"+
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.ClaudeMessages.Enabled = true
	cfg.Classifier.Endpoint = server.URL
	cfg.Providers[0] = config.ProviderConfig{ID: "anthropic", BaseURL: server.URL, Auth: string(config.ProviderAuthClaudeOAuthPassthrough)}
	cfg.Models[0].ID, cfg.Models[0].Provider, cfg.Models[0].MaxOutputTokens = "claude-opus-5-5", "anthropic", 128000
	delete(env, "TEST_PROVIDER_KEY")
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	request := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(recorded))
	request.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
	request.Header.Set("Authorization", "Bearer claude.oauth")
	request.Header.Set("anthropic-beta", "mid-conversation-system-2026-04-07,per-turn-control-2026-07-01,advanced-tool-use-2025-11-20")
	response := httptest.NewRecorder()
	a.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "event: message_stop") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	sent, _ := upstream.Load().([]byte)
	var got, want map[string]any
	if err := json.Unmarshal(sent, &got); err != nil {
		t.Fatalf("upstream body=%s err=%v", sent, err)
	}
	if err := json.Unmarshal(recorded, &want); err != nil {
		t.Fatal(err)
	}
	// String message content is the only normalization: it becomes one text block.
	for _, message := range want["messages"].([]any) {
		message := message.(map[string]any)
		if text, ok := message["content"].(string); ok {
			message["content"] = []any{map[string]any{"type": "text", "text": text}}
		}
	}
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		t.Fatalf("upstream request differs from the recorded request:\n%s", gotJSON)
	}
}

func anthropicMessagesApp(t *testing.T, upstream http.HandlerFunc) (*App, map[string]string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/classify" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		upstream(w, r)
	}))
	t.Cleanup(server.Close)
	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.ClaudeMessages.Enabled = true
	cfg.Classifier.Endpoint = server.URL
	cfg.Providers[0] = config.ProviderConfig{ID: "anthropic", BaseURL: server.URL, Auth: string(config.ProviderAuthClaudeOAuthPassthrough)}
	cfg.Models[0].ID, cfg.Models[0].Provider, cfg.Models[0].MaxOutputTokens = "claude-opus-5-5", "anthropic", 128000
	delete(env, "TEST_PROVIDER_KEY")
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a, env
}

func postMessages(a *App, env map[string]string, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	request.Header.Set("X-Mindctl-Token", env["TEST_GATEWAY_TOKEN"])
	request.Header.Set("Authorization", "Bearer claude.oauth")
	response := httptest.NewRecorder()
	a.Handler().ServeHTTP(response, request)
	return response
}

func TestMessagesStreamRelaysNativeAnthropicBlocks(t *testing.T) {
	blocks := []string{
		`{"type":"thinking","thinking":"","signature":""}`,
		`{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_regex","input":{}}`,
		`{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"tool_search_tool_search_result","tool_references":[{"type":"tool_reference","tool_name":"lookup"}]}}`,
		`{"type":"text","text":""}`,
		`{"type":"redacted_thinking","data":"opaque"}`,
	}
	deltas := map[int][]string{
		0: {`{"type":"thinking_delta","thinking":"plan"}`, `{"type":"signature_delta","signature":"sig"}`},
		1: {`{"type":"input_json_delta","partial_json":"{\"pattern\":"}`, `{"type":"input_json_delta","partial_json":"\"look\"}"}`},
		3: {`{"type":"text_delta","text":"found it"}`, `{"type":"citations_delta","citation":{"type":"char_location","cited_text":"x"}}`},
	}
	a, env := anthropicMessagesApp(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":3,\"output_tokens\":1}}}\n\n")
		for index, block := range blocks {
			_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":"+string(rune('0'+index))+",\"content_block\":"+block+"}\n\n")
			for _, delta := range deltas[index] {
				_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":"+string(rune('0'+index))+",\"delta\":"+delta+"}\n\n")
			}
			_, _ = io.WriteString(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":"+string(rune('0'+index))+"}\n\n")
		}
		_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":9}}\n\n"+
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	})
	response := postMessages(a, env, `{"model":"claude-opus-5-5","max_tokens":64,"stream":true,"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"find"}],"tools":[{"type":"tool_search_tool_regex_20251119","name":"tool_search_tool_regex"}]}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var starts, gotDeltas []string
	for _, frame := range strings.Split(response.Body.String(), "\n\n") {
		_, data, ok := strings.Cut(frame, "data: ")
		if !ok {
			continue
		}
		var event struct {
			Type         string          `json:"type"`
			Index        int             `json:"index"`
			ContentBlock json.RawMessage `json:"content_block"`
			Delta        json.RawMessage `json:"delta"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			t.Fatal(err)
		}
		switch event.Type {
		case "error":
			t.Fatalf("stream error: %s", data)
		case "content_block_start":
			if event.Index != len(starts) {
				t.Fatalf("block index=%d, want %d", event.Index, len(starts))
			}
			starts = append(starts, string(event.ContentBlock))
		case "content_block_delta":
			gotDeltas = append(gotDeltas, string(event.Delta))
		}
	}
	var wantDeltas []string
	for index := range blocks {
		wantDeltas = append(wantDeltas, deltas[index]...)
	}
	if !reflect.DeepEqual(starts, blocks) || !reflect.DeepEqual(gotDeltas, wantDeltas) || !strings.Contains(response.Body.String(), `"stop_reason":"end_turn"`) {
		t.Fatalf("starts=%q deltas=%q body=%s", starts, gotDeltas, response.Body.String())
	}
}

func TestMessagesNonStreamRelaysNativeAnthropicBlocks(t *testing.T) {
	content := `[{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_regex","input":{"pattern":"look"}},` +
		`{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"tool_search_tool_search_result","tool_references":[]}},` +
		`{"type":"text","text":"none found","citations":null},` +
		`{"type":"server_tool_use","id":"srvtoolu_2","name":"tool_search_tool_regex","input":{"pattern":"other"}}]`
	a, env := anthropicMessagesApp(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":`+content+`,"stop_reason":"pause_turn","usage":{"input_tokens":2,"output_tokens":1}}`)
	})
	response := postMessages(a, env, `{"model":"claude-opus-5-5","max_tokens":64,"messages":[{"role":"user","content":"find"}],"tools":[{"type":"tool_search_tool_regex_20251119","name":"tool_search_tool_regex"}]}`)
	var body struct {
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stop_reason"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if string(body.Content) != content || body.StopReason != "pause_turn" {
		t.Fatalf("content=%s stop=%s", body.Content, body.StopReason)
	}
}

func TestMessagesRelaysNativeOnlyAnthropicResponses(t *testing.T) {
	block := `{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_regex","input":{"pattern":"look"}}`
	a, env := anthropicMessagesApp(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if !request.Stream {
			_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":[`+block+`],"stop_reason":"pause_turn","usage":{"input_tokens":2,"output_tokens":1}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":3,\"output_tokens\":1}}}\n\n"+
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"server_tool_use\",\"id\":\"srvtoolu_1\",\"name\":\"tool_search_tool_regex\",\"input\":{}}}\n\n"+
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"pattern\\\":\\\"look\\\"}\"}}\n\n"+
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"pause_turn\"},\"usage\":{\"output_tokens\":2}}\n\n"+
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	})
	request := `{"model":"claude-opus-5-5","max_tokens":64,"messages":[{"role":"user","content":"find"}],"tools":[{"type":"tool_search_tool_regex_20251119","name":"tool_search_tool_regex"}]`
	response := postMessages(a, env, request+`}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"content":[`+block+`]`) || !strings.Contains(response.Body.String(), `"stop_reason":"pause_turn"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	response = postMessages(a, env, request+`,"stream":true}`)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "event: error") || !strings.Contains(response.Body.String(), `"type":"server_tool_use"`) || !strings.Contains(response.Body.String(), `"stop_reason":"pause_turn"`) {
		t.Fatalf("stream status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestMessagesRoutesRecordedClaudeCodeRequestToOtherProviders(t *testing.T) {
	recorded, err := os.ReadFile(filepath.Join("..", "api", "testdata", "claude_code_2_1_283_tool_search.json"))
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]any
	if err := json.Unmarshal(recorded, &request); err != nil {
		t.Fatal(err)
	}
	request["model"] = "mindctl-auto"
	request["tools"] = append(request["tools"].([]any), map[string]any{"type": "tool_search_tool_regex_20251119", "name": "tool_search_tool_regex"})
	body, _ := json.Marshal(request)
	var upstream atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/classify" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		sent, _ := io.ReadAll(r.Body)
		upstream.Store(sent)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"item_id\":\"msg_1\",\"delta\":\"hi\"}\n\n"+
			"event: response.completed\ndata: {\"response\":{\"id\":\"upstream\",\"status\":\"completed\",\"usage\":{\"input_tokens\":4,\"output_tokens\":1}}}\n\n")
	}))
	t.Cleanup(server.Close)
	cfg, env := fixture(t)
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.ClaudeMessages.Enabled = true
	cfg.Classifier.Endpoint = server.URL
	cfg.Providers[0].BaseURL = server.URL
	cfg.Providers = append(cfg.Providers, config.ProviderConfig{ID: "anthropic", BaseURL: "https://api.anthropic.com", Auth: string(config.ProviderAuthClaudeOAuthPassthrough)})
	cfg.Models[0].ContextWindow, cfg.Models[0].MaxOutputTokens = 1000000, 128000
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	response := postMessages(a, env, string(body))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"text":"hi"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	sent, _ := upstream.Load().([]byte)
	for _, native := range []string{"defer_loading", "context_management", "cache_control", "output_config", "metadata", "signature", "tool_search_tool_regex"} {
		if strings.Contains(string(sent), native) {
			t.Fatalf("OpenAI request carries Anthropic-only %s: %s", native, sent)
		}
	}
	if !strings.Contains(string(sent), `"role":"system"`) || !strings.Contains(string(sent), `"DeferredToolPlaceholder"`) || !strings.Contains(string(sent), `"arguments":"{`) {
		t.Fatalf("portable content was lost: %s", sent)
	}
}

func TestManagementAllowsListedDashboardOrigins(t *testing.T) {
	cfg, env := fixture(t)
	env["TEST_MANAGEMENT_TOKEN"] = "management-secret"
	cfg.Management = config.ManagementConfig{Enabled: true, TokenEnv: "TEST_MANAGEMENT_TOKEN", AllowedOrigins: []string{"https://dashboard.example.test"}}
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	send := func(method, path, origin, token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, nil)
		request.Header.Set("Origin", origin)
		if method == http.MethodOptions {
			request.Header.Set("Access-Control-Request-Method", "GET")
		}
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, request)
		return response
	}
	if got := send(http.MethodOptions, "/v8/management/models", "https://dashboard.example.test", ""); got.Code != http.StatusNoContent ||
		got.Header().Get("Access-Control-Allow-Origin") != "https://dashboard.example.test" {
		t.Fatalf("preflight: %d %v", got.Code, got.Header())
	}
	if got := send(http.MethodGet, "/v8/management/models", "https://dashboard.example.test", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("cross-origin request without a token: %d", got.Code)
	}
	if got := send(http.MethodGet, "/v8/management/models", "https://dashboard.example.test", "management-secret"); got.Code != http.StatusOK ||
		got.Header().Get("Access-Control-Allow-Origin") != "https://dashboard.example.test" {
		t.Fatalf("listed origin: %d %v", got.Code, got.Header())
	}
	if got := send(http.MethodGet, "/v8/management/models", "https://other.example.test", "management-secret"); got.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unlisted origin was granted")
	}
	// The inference API never gains a CORS grant.
	if got := send(http.MethodOptions, "/v1/chat/completions", "https://dashboard.example.test", ""); got.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("inference route was granted")
	}
}

// The bridge token must bind at the gateway and never reach a provider.
func TestContextBridgeTokenIsStrippedBeforeProviders(t *testing.T) {
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	upstream := make(chan string, 4)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		upstream <- string(body)
		http.Error(w, `{"error":{"message":"stop"}}`, http.StatusBadRequest)
	}))
	defer provider.Close()
	cfg, env := fixture(t)
	cfg.Providers[0].BaseURL = provider.URL
	a, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	post := func(path, body string) int {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer private-gateway-token")
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set(api.ContextTokenHeader, token)
		recorder := httptest.NewRecorder()
		a.Handler().ServeHTTP(recorder, request)
		return recorder.Code
	}
	if status := post("/v1/mindctl/context/bind", `{"workspace":"w"}`); status != http.StatusOK {
		t.Fatalf("bind = %d", status)
	}
	description := `"description":"Retrieve` + api.ContextMarker(token) + `","parameters":{"type":"object","properties":{}}`
	for path, body := range map[string]string{
		"/v1/responses":         `{"model":"first","input":"hi","tools":[{"type":"function","name":"ctx_search",` + description + `}]}`,
		"/v1/chat/completions":  `{"model":"first","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"ctx_search",` + description + `}}]}`,
		"/v1/responses/compact": `{"model":"first","input":"hi","tools":[{"type":"function","name":"ctx_search",` + description + `}]}`,
	} {
		post(path, body)
		select {
		case got := <-upstream:
			if !strings.Contains(got, "ctx_search") || !strings.Contains(got, "Retrieve") || strings.Contains(got, token) || strings.Contains(got, "mindctl-context") {
				t.Fatalf("%s sent upstream: %s", path, got)
			}
		default:
			t.Fatalf("%s did not reach the provider", path)
		}
		for len(upstream) > 0 {
			<-upstream
		}
	}
}

// Existing configuration reduces tool results without any setup, on every
// route that reaches the executor, and either opt-out sends them in full.
func TestToolResultsAreReducedAcrossProtocolsUnlessOptedOut(t *testing.T) {
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	off := false
	for name, manager := range map[string]config.ContextManagerConfig{
		"default": {}, "disabled": {Enabled: &off}, "client disabled": {DisabledClients: []string{"configured-client"}},
	} {
		t.Run(name, func(t *testing.T) {
			var upstream string
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				upstream = string(body)
				http.Error(w, `{"error":{"message":"stop"}}`, http.StatusBadRequest)
			}))
			defer provider.Close()
			cfg, env := fixture(t)
			cfg.ContextManager = manager
			cfg.ClaudeMessages.Enabled = true
			cfg.ClientAuth.Header = "X-Mindctl-Token"
			cfg.Providers[0].BaseURL = provider.URL
			cfg.Providers = append(cfg.Providers, config.ProviderConfig{ID: "anthropic", BaseURL: provider.URL, Auth: string(config.ProviderAuthClaudeOAuthPassthrough), CredentialEnv: "TEST_PROVIDER_KEY"})
			cfg.Models[0].MaxOutputTokens = 4096
			claude := cfg.Models[0]
			claude.ID, claude.Provider = "claude", "anthropic"
			cfg.Models = append(cfg.Models, claude)
			a, err := newWithLookup(context.Background(), cfg, lookup(env))
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			post := func(path, body string) *httptest.ResponseRecorder {
				request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				request.Header.Set("Authorization", "Bearer private-gateway-token")
				request.Header.Set("X-Mindctl-Token", "private-gateway-token")
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set(api.ContextTokenHeader, token)
				recorder := httptest.NewRecorder()
				a.Handler().ServeHTTP(recorder, request)
				return recorder
			}
			if recorder := post("/v1/mindctl/context/bind", `{"workspace":"w"}`); recorder.Code != http.StatusOK {
				t.Fatalf("bind = %d", recorder.Code)
			}
			encode := func(value string) string { encoded, _ := json.Marshal(value); return string(encoded) }
			output := encode(strings.Repeat("a matching line\n", 400) + "SENTINEL-middle\n" + strings.Repeat("a matching line\n", 400))
			tool := `"description":` + encode("Retrieve"+api.ContextMarker(token))
			schema := `{"type":"object","properties":{}}`
			messages := `"max_tokens":100,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"c","name":"Bash","input":{"command":"rg x"}}]},` +
				`{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","is_error":false,"cache_control":{"type":"ephemeral"},"content":` + output + `}]}],"tools":[{"name":"ctx_search",` + tool + `,"input_schema":` + schema + `}]}`
			for _, test := range []struct{ name, path, body string }{
				{"responses", "/v1/responses", `{"model":"first","input":[{"type":"message","role":"user","content":"hi"},{"type":"function_call","call_id":"c","name":"exec_command","arguments":"{\"cmd\":\"rg x\"}"},` +
					`{"type":"function_call_output","call_id":"c","output":` + output + `}],"tools":[{"type":"function","name":"ctx_search",` + tool + `,"parameters":` + schema + `}]}`},
				{"chat", "/v1/chat/completions", `{"model":"first","messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"Grep","arguments":"{\"pattern\":\"x\"}"}}]},` +
					`{"role":"tool","tool_call_id":"c","content":` + output + `}],"tools":[{"type":"function","function":{"name":"ctx_search",` + tool + `,"parameters":` + schema + `}}]}`},
				{"messages to anthropic", "/v1/messages", `{"model":"claude",` + messages},
				{"messages to openai", "/v1/messages", `{"model":"first",` + messages},
			} {
				upstream = ""
				recorder := post(test.path, test.body)
				if upstream == "" {
					t.Fatalf("%s did not reach the provider: %d %s", test.name, recorder.Code, recorder.Body)
				}
				handle := regexp.MustCompile(`ctx_[A-Z2-7]{26}`).FindString(upstream)
				if name != "default" {
					if handle != "" || !strings.Contains(upstream, "SENTINEL-middle") {
						t.Errorf("%s was reduced after opting out", test.name)
					}
					continue
				}
				if handle == "" || strings.Contains(upstream, "SENTINEL-middle") {
					t.Errorf("%s was not reduced", test.name)
					continue
				}
				if got := post("/v1/mindctl/context/search", `{"source":"`+handle+`","queries":["SENTINEL-middle"]}`).Body.String(); !strings.Contains(got, "SENTINEL-middle") {
					t.Errorf("%s: sentinel not recovered: %s", test.name, got)
				}
			}
			var sources int
			if err := a.store.SQL().QueryRow("SELECT count(*) FROM context_sources").Scan(&sources); err != nil || (sources > 0) != (name == "default") {
				t.Errorf("sources = %d err = %v", sources, err)
			}
		})
	}
}

func TestCompressionFailureIsReportedUnlessRequired(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		enabled  *bool
		bypassed bool
	}{
		"default":  {nil, true},
		"required": {new(true), false},
	} {
		t.Run(name, func(t *testing.T) {
			// A cache directory that cannot be created stops the runtime from
			// being provisioned before anything is downloaded.
			t.Setenv("XDG_CACHE_HOME", blocked)
			t.Setenv("HOME", blocked)
			cfg, env := fixture(t)
			cfg.Compression.Enabled = test.enabled
			a, err := newWithLookup(context.Background(), cfg, lookup(env))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Close() })
			if a.CompressionError() == nil {
				t.Fatal("compression started without a cache directory")
			}
			response := httptest.NewRecorder()
			a.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/healthz", nil))
			if got := strings.Contains(response.Body.String(), `"compression":"bypassed"`); response.Code != 200 || got != test.bypassed {
				t.Fatalf("healthz = %d %s; want bypassed=%t", response.Code, response.Body, test.bypassed)
			}
		})
	}
}
