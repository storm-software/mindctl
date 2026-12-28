package cursoragent_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/app"
	"github.com/storm-software/mindctl/internal/config"
)

// The test binary doubles as the bridge. The sandbox passes no variables of
// the test on, so the bridge's own arguments select it.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--workspace" {
		fakeBridge()
		return
	}
	os.Exit(m.Run())
}

func fakeBridge() {
	home := os.Getenv("HOME")
	token := filepath.Join(os.Getenv("TMPDIR"), "token")
	_ = os.WriteFile(token, []byte("bridge-token\n"), 0o600)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	created := ""
	http.HandleFunc("/sdk.v1.SdkAgentService/CreateAgent", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		created = string(body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(created, `cursor-missing`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":"invalid_argument","message":"secret detail","details":[{"debug":{"sdkErrorCode":"SDK_ERROR_CODE_INVALID_MODEL"}}]}`)
			return
		}
		if !strings.Contains(created, `"apiKey":"good-key"`) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"secret detail"}`)
			return
		}
		_, _ = io.WriteString(w, `{"agentId":"A","model":{"id":"composer-2"}}`)
	})
	http.HandleFunc("/sdk.v1.SdkAgentService/Send", func(w http.ResponseWriter, r *http.Request) {
		frame, _ := io.ReadAll(r.Body)
		var sent struct{ Message struct{ Text string } }
		if r.Header.Get("Authorization") != "Bearer bridge-token" || len(frame) < 5 || int(binary.BigEndian.Uint32(frame[1:5])) != len(frame)-5 || json.Unmarshal(frame[5:], &sent) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		say := func(flag byte, body string) {
			_, _ = w.Write(append(binary.BigEndian.AppendUint32([]byte{flag}, uint32(len(body))), body...))
			w.(http.Flusher).Flush()
		}
		finish := func(text, usage string) {
			answer, _ := json.Marshal(text)
			say(0, fmt.Sprintf(`{"result":{"runId":"R","status":"RUN_LIFECYCLE_STATUS_FINISHED","result":{"result":%s,"requestId":"Q","model":{"id":"composer-2"}%s}}}`, answer, usage))
			say(0, `{"done":{"runId":"R"}}`)
			say(2, `{}`)
		}
		say(0, `{"sdkMessage":{"type":"system","message":{"subtype":"init"}}}`)
		say(0, `{}`)
		switch prompt := sent.Message.Text; prompt {
		case "tool":
			say(0, `{"sdkMessage":{"type":"tool_call","message":{"status":"running"}}}`)
			finish("used a tool", "")
		case "quota":
			say(0, `{"result":{"status":"RUN_LIFECYCLE_STATUS_ERROR","errorCode":"usage_limit_exceeded","result":{"errorMessage":"secret detail"}}}`)
			say(2, `{}`)
		case "broken":
			say(0, `{"result":`)
		case "cut":
		case "late error":
			say(0, `{"result":{"status":"RUN_LIFECYCLE_STATUS_FINISHED","result":{"result":"text"}}}`)
			say(2, `{"error":{"code":"internal","message":"secret detail"}}`)
		case "hang":
			<-r.Context().Done()
		case "slow":
			time.Sleep(300 * time.Millisecond)
			finish("slow", "")
		case "no usage":
			finish("no usage", "")
		case "sandbox":
			entries, _ := os.ReadDir(home)
			siblings, _ := os.ReadDir(filepath.Dir(filepath.Dir(home)))
			_, passwd := os.Stat("/etc/passwd")
			finish(fmt.Sprintf("home=%d siblings=%d passwd=%v env=%d", len(entries), len(siblings), passwd == nil, len(os.Environ())), "")
		case "options":
			finish(created, "")
		default:
			finish("answer to "+prompt, `,"usage":{"inputTokens":"10","outputTokens":"3","cacheReadTokens":"4"}`)
		}
	})
	fmt.Fprintln(os.Stderr, "starting")
	fmt.Fprintf(os.Stderr, "cursor-sdk-bridge ready {\"schemaVersion\":1,\"transport\":\"tcp\",\"protocol\":\"connect\",\"port\":%d,\"authTokenFile\":%q}\n", listener.Addr().(*net.TCPAddr).Port, token)
	_ = http.Serve(listener, nil)
}

type gateway struct {
	t       *testing.T
	handler http.Handler
}

func open(t *testing.T, change func(*config.Config)) gateway {
	t.Helper()
	bwrap, err := exec.LookPath("bwrap")
	if err == nil {
		err = exec.Command(bwrap, "--unshare-all", "--unshare-user", "--disable-userns", "--ro-bind", "/", "/", "true").Run()
	}
	if err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CURSOR_TEST_KEY", "good-key")
	t.Setenv("CURSOR_TEST_TOKEN", "gateway-token")
	t.Setenv("CURSOR_TEST_ENCRYPTION", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("TMPDIR", t.TempDir())
	off := false
	model := func(id string) config.ModelConfig {
		return config.ModelConfig{ID: "cursor-agent/" + id, Provider: "cursor", Tier: "T4", Available: true, ExplicitOnly: true, Capabilities: []string{"chat"}, ContextWindow: 100000, SuccessPrior: 1}
	}
	cfg := config.Config{
		Listen: "127.0.0.1:0", ClientAuth: config.ClientAuthConfig{TokenEnv: "CURSOR_TEST_TOKEN"},
		Compression:    config.CompressionConfig{Enabled: &off},
		SQLite:         config.SQLiteConfig{Path: filepath.Join(t.TempDir(), "gateway.db")},
		Encryption:     config.EncryptionConfig{ActiveKeyID: "active", Keys: map[string]string{"active": "CURSOR_TEST_ENCRYPTION"}},
		Routing:        config.RoutingConfig{Enabled: &off},
		ClaudeMessages: config.ClaudeMessagesConfig{Enabled: true},
		Providers: []config.ProviderConfig{
			{ID: "cursor", Protocol: "cursor-agent", APIKeyEnv: "CURSOR_TEST_KEY", Bridge: self, Owner: "configured-client"},
			{ID: "anthropic", BaseURL: "http://127.0.0.1:1", Auth: "claude_oauth_passthrough"},
		},
		Models: []config.ModelConfig{model("composer-2"), model("cursor-missing"), model("renamed")},
	}
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	if change != nil {
		change(&cfg)
	}
	a, err := app.New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return gateway{t, a.Handler()}
}

func (g gateway) post(ctx context.Context, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
	request.Header.Set("X-Mindctl-Token", "gateway-token")
	if path == "/v1/chat/completions" {
		request.Header.Set("Authorization", "Bearer gateway-token")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Anthropic-Version", "2023-06-01")
	response := httptest.NewRecorder()
	g.handler.ServeHTTP(response, request)
	return response
}

func (g gateway) ask(prompt string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"model": "cursor-agent/composer-2", "input": prompt})
	return g.post(context.Background(), "/v1/responses", string(body))
}

// leftovers are runs that were not cleaned up.
func leftovers(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(os.TempDir(), "mindctl-cursor-*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestGatewayAnswers(t *testing.T) {
	g := open(t, nil)
	for path, body := range map[string]string{
		"/v1/responses":        `{"model":"cursor-agent/composer-2","input":"hi"}`,
		"/v1/chat/completions": `{"model":"cursor-agent/composer-2","messages":[{"role":"user","content":"hi"}]}`,
	} {
		response := g.post(t.Context(), path, body)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "answer to hi") {
			t.Errorf("%s = %d %s", path, response.Code, response.Body)
		}
	}
	var answer struct {
		Usage struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
		}
	}
	if err := json.Unmarshal(g.ask("hi").Body.Bytes(), &answer); err != nil || answer.Usage.Input != 14 || answer.Usage.Output != 3 {
		t.Errorf("usage = %+v, %v", answer.Usage, err)
	}
	if response := g.ask("no usage"); response.Code != http.StatusOK {
		t.Errorf("no usage = %d %s", response.Code, response.Body)
	}
	if created := g.ask("options").Body.String(); !strings.Contains(created, `\"tools\":{\"names\":[]}`) || strings.Contains(created, "setting") || strings.Contains(created, "mcp") {
		t.Errorf("options = %s", created)
	}
	if seen := g.ask("sandbox").Body.String(); !strings.Contains(seen, "home=0 siblings=1 passwd=false env=7") {
		t.Errorf("sandbox = %s", seen)
	}
	if found := leftovers(t); len(found) > 0 {
		t.Errorf("left behind: %v", found)
	}
}

func TestGatewayFailures(t *testing.T) {
	g := open(t, nil)
	check := func(name string, response *httptest.ResponseRecorder, status int) {
		t.Helper()
		body := response.Body.String()
		if response.Code != status || response.Header().Get("X-Should-Retry") != "false" || strings.Contains(body, "secret") || strings.Contains(body, "good-key") {
			t.Errorf("%s = %d %v %s", name, response.Code, response.Header(), body)
		}
	}
	for prompt, status := range map[string]int{"tool": 503, "quota": 429, "broken": 503, "cut": 503, "late error": 503} {
		check(prompt, g.ask(prompt), status)
	}
	check("unknown model", g.post(t.Context(), "/v1/responses", `{"model":"cursor-agent/cursor-missing","input":"hi"}`), 400)
	check("another model", g.post(t.Context(), "/v1/responses", `{"model":"cursor-agent/renamed","input":"hi"}`), 503)

	// A client that leaves, and a time limit, end the run and its processes.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	started := time.Now()
	g.post(ctx, "/v1/responses", `{"model":"cursor-agent/composer-2","input":"hang"}`)
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("a cancelled run took %s", took)
	}
	if found := leftovers(t); len(found) > 0 {
		t.Errorf("left behind: %v", found)
	}

	check("invalid key", open(t, func(cfg *config.Config) { t.Setenv("CURSOR_TEST_KEY", "bad-key") }).ask("hi"), 503)
}

func TestConcurrentCallers(t *testing.T) {
	g := open(t, nil)
	var group sync.WaitGroup
	for range 3 {
		group.Go(func() {
			if response := g.ask("slow"); response.Code != http.StatusOK {
				t.Errorf("slow = %d %s", response.Code, response.Body)
			}
			if found := leftovers(t); len(found) > 1 {
				t.Errorf("runs at the same time: %v", found)
			}
		})
	}
	group.Wait()
}

// The bridge of this test cannot start, which is another error than a refusal.
// So a refused request was refused before anything ran.
func TestGatewayRefusesWithoutARun(t *testing.T) {
	dead := filepath.Join(t.TempDir(), "bridge")
	if err := os.WriteFile(dead, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	broken := func(cfg *config.Config) { cfg.Providers[0].Bridge = dead }
	g := open(t, broken)
	if response := g.ask("hi"); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("a dead bridge = %d %s", response.Code, response.Body)
	}
	const responses, chat, messages = "/v1/responses", "/v1/chat/completions", "/v1/messages"
	for name, call := range map[string][2]string{
		"instructions":  {responses, `"instructions":"be brief","input":"hi"`},
		"output limit":  {responses, `"max_output_tokens":10,"input":"hi"`},
		"stream":        {responses, `"stream":true,"input":"hi"`},
		"schema":        {responses, `"input":"hi","text":{"format":{"type":"json_schema","name":"a","schema":{"type":"object"}}}`},
		"tools":         {responses, `"input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object"}}]`},
		"reasoning":     {responses, `"input":"hi","reasoning":{"effort":"high"}`},
		"history":       {responses, `"input":[{"type":"message","role":"user","content":"a"},{"type":"message","role":"assistant","content":"b"},{"type":"message","role":"user","content":"c"}]`},
		"image":         {responses, `"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"a"},{"type":"input_image","image_url":"data:image/png;base64,aGk="}]}]`},
		"system":        {chat, `"messages":[{"role":"system","content":"be brief"},{"role":"user","content":"hi"}]`},
		"chat stream":   {chat, `"stream":true,"messages":[{"role":"user","content":"hi"}]`},
		"messages":      {messages, `"max_tokens":10,"messages":[{"role":"user","content":"hi"}]`},
		"message tools": {messages, `"max_tokens":10,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"f","input_schema":{"type":"object"}}]`},
	} {
		response := g.post(t.Context(), call[0], `{"model":"cursor-agent/composer-2",`+call[1]+`}`)
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, response.Code, response.Body)
		}
	}
	other := open(t, func(cfg *config.Config) { broken(cfg); cfg.Providers[0].Owner = "somebody-else" })
	if response := other.ask("hi"); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "owner") {
		t.Errorf("another caller = %d %s", response.Code, response.Body)
	}
}
