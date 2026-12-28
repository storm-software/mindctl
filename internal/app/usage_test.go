package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/accounts"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/control"
	"github.com/storm-software/mindctl/internal/forward"
)

// A fake Claude Code that writes down its arguments, and answers once the test
// has made its requests for it.
const slowClaude = `#!/bin/sh
echo "$@" > "$FAKE_DIR/args.tmp"; mv "$FAKE_DIR/args.tmp" "$FAKE_DIR/args"
while read -r line; do
  case "$line" in *'"type":"user"'*)
    echo '{"type":"system","subtype":"init","session_id":"s"}'
    while [ ! -e "$FAKE_DIR/go" ]; do sleep 0.05; done
    echo '{"type":"result","subtype":"success"}' ;;
  esac
done
`

// An automation's requests use its account's key, whatever the rotation says,
// and its recorded spend decides whether the next one starts.
func TestBoundAutomationUsesItsAccount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake harness is a shell script")
	}
	var mu sync.Mutex
	keys := map[string]int{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys[r.Header.Get("Authorization")]++
		mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "refuse") {
			http.Error(w, `{"error":{"message":"no"}}`, http.StatusBadRequest)
			return
		}
		if strings.Contains(string(body), "cut off") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"half\"}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"u","status":"completed","model":"gpt-test","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":400000,"output_tokens":100000}}`)
	}))
	defer upstream.Close()
	bin, fake, auth := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(slowClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		document := fmt.Sprintf(`{"id":%q,"provider":"openai","kind":"api_key","base_url":%q,"api_key":"key-%s"}`, name, upstream.URL, name)
		if err := os.WriteFile(filepath.Join(auth, name+".json"), []byte(document), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("FAKE_DIR", fake)
	cfg, env := fixture(t)
	env["TEST_MANAGEMENT_TOKEN"] = "management-secret"
	cfg.OAuth.AuthDir = auth
	cfg.Providers[0].BaseURL = upstream.URL
	cfg.Models[0].ID, cfg.Models[0].MaxOutputTokens = "gpt-test", 1000
	cfg.Management = config.ManagementConfig{Enabled: true, TokenEnv: "TEST_MANAGEMENT_TOKEN", Control: config.ControlConfig{Enabled: true}}
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	server := httptest.NewServer(app.Handler())
	defer server.Close()
	app.Listening(strings.TrimPrefix(server.URL, "http://"))

	send := func(method, url, token, body string) (int, string) {
		t.Helper()
		request, _ := http.NewRequest(method, url, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		text, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(text)
	}
	control := func(method, path, body string, into any) {
		t.Helper()
		code, text := send(method, server.URL+"/v8/management/control/"+path, "management-secret", body)
		if code != http.StatusOK || json.Unmarshal([]byte(text), into) != nil {
			t.Fatalf("%s %s: %d %s", method, path, code, text)
		}
	}
	var listed struct {
		Accounts []struct{ Provider, ID, Billing string }
	}
	control("GET", "accounts", "", &listed)
	if len(listed.Accounts) != 4 || listed.Accounts[1].ID != "b" || listed.Accounts[1].Billing != "api" {
		t.Fatalf("accounts = %+v", listed)
	}
	folder, _ := json.Marshal(t.TempDir())
	var project struct{ ID string }
	control("POST", "projects", `{"path":`+string(folder)+`}`, &project)

	type schedule struct {
		ID          string
		Revision    int
		Automations []struct{ ID string }
	}
	type preview struct {
		Checks []struct{ Decision, Reason string }
		Order  []struct{ Name string }
	}
	task := `{"name":"t","enabled":true,"repeat":"daily","time":"09:00","zone":"UTC","targets":[{"provider":"openai","id":"b"}],"conditions":[{"kind":"spend","value":"5"}],` +
		`"automations":[{"name":"review","prompt":"go","projectId":"` + project.ID + `","settings":{"harness":"claude","model":"gpt-test","permission":"supervised"}}]}`
	var before, after preview
	control("POST", "schedules/preview", task, &before)
	if before.Checks[0].Decision != "eligible" || !strings.HasPrefix(before.Checks[0].Reason, "$0 ") || len(before.Order) != 1 {
		t.Fatalf("preview = %+v", before)
	}
	var saved schedule
	control("POST", "schedules", task, &saved)
	var thread struct{ ID string }
	control("POST", "schedules/"+saved.ID+"/run", `{"automationId":"`+saved.Automations[0].ID+`"}`, &thread)

	var pin string
	for range 200 {
		if arguments, err := os.ReadFile(filepath.Join(fake, "args")); err == nil {
			pin = regexp.MustCompile(`http://[^"]+`).FindString(string(arguments))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.HasPrefix(pin, server.URL+"/v8/pin/") {
		t.Fatalf("the agent was not bound: %q", pin)
	}
	gateway := env["TEST_GATEWAY_TOKEN"]
	for range 3 { // $0.80 for input and $0.80 for output each
		if code, text := send("POST", pin+"/v1/responses", gateway, `{"model":"gpt-test","input":"x"}`); code != http.StatusOK {
			t.Fatalf("%d %s", code, text)
		}
	}
	mu.Lock()
	if keys["Bearer key-b"] != 3 || len(keys) != 1 {
		t.Fatalf("keys used: %v", keys)
	}
	mu.Unlock()
	for url, want := range map[string]int{
		pin + "/v8/management/control/accounts": http.StatusNotFound, server.URL + "/v8/pin/made-up/v1/responses": http.StatusNotFound,
	} {
		if code, _ := send("POST", url, "management-secret", `{"model":"gpt-test","input":"x"}`); code != want {
			t.Fatalf("%s: %d", url, code)
		}
	}
	if code, text := send("POST", pin+"/v1/responses", gateway, `{"model":"mindctl-auto","input":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("automatic routing of a bound thread: %d %s", code, text)
	}
	if code, _ := send("POST", pin+"/v1/responses", "wrong", `{"model":"gpt-test","input":"x"}`); code != http.StatusUnauthorized {
		t.Fatalf("the pin replaced the gateway token: %d", code)
	}
	if err := os.WriteFile(filepath.Join(fake, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	control("POST", "schedules/preview", task, &after)
	if after.Checks[0].Decision != "eligible" || !strings.HasPrefix(after.Checks[0].Reason, "$4.8 ") {
		t.Fatalf("after $4.80: %+v", after)
	}
	if code, text := send("POST", server.URL+"/v1/images/generations", gateway, `{"model":"gpt-test"}`); code != http.StatusOK {
		t.Fatalf("%d %s", code, text) // Forwarded to some account, without a cost.
	}
	for range 4 { // The rotation reaches every account.
		send("POST", server.URL+"/v1/images/generations", gateway, `{"model":"gpt-test"}`)
	}
	control("POST", "schedules/preview", task, &after)
	if after.Checks[0].Decision != "unknown" || !strings.Contains(after.Checks[0].Reason, "forwarded") || len(after.Order) != 0 {
		t.Fatalf("after a forwarded request: %+v", after)
	}

	// What the provider refused is free. What was cut off may not be.
	failed := func(unbilled bool) (count int) {
		t.Helper()
		if err := app.store.SQL().QueryRow(`SELECT count(*) FROM provider_attempts
			WHERE account_id = 'b' AND billing = 'api' AND status = 'failed' AND unbilled = ?`, unbilled).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	for _, body := range []string{`{"model":"gpt-test","input":"refuse"}`, `{"model":"gpt-test","input":"refuse","stream":true}`} {
		send("POST", pin+"/v1/responses", gateway, body)
	}
	if failed(true) != 2 || failed(false) != 0 {
		t.Fatalf("refused: %d free, %d not", failed(true), failed(false))
	}
	send("POST", pin+"/v1/responses", gateway, `{"model":"gpt-test","input":"cut off","stream":true}`)
	if failed(false) != 1 {
		t.Fatalf("a cut off response counts as free")
	}
	// A thousand tokens of output cost $0.008, and the short input next to nothing.
	if _, err := app.store.SQL().Exec("DELETE FROM unmetered_requests"); err != nil {
		t.Fatal(err)
	}
	control("POST", "schedules/preview", task, &after)
	if check := after.Checks[0]; check.Decision != "eligible" || !strings.HasPrefix(check.Reason, "$4.808") || !strings.Contains(check.Reason, "Up to $0.008") {
		t.Fatalf("after a cut off response: %+v", after)
	}
}

// An idle subscription is known from its provider's usage endpoint, which is
// asked only for providers that the configuration names.
func TestIdleSubscriptionIsAsked(t *testing.T) {
	var mu sync.Mutex
	asked := []string{}
	status := http.StatusOK
	reset := time.Now().Add(6 * time.Hour).Truncate(time.Second)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+r.Header.Get("ChatGPT-Account-Id")+r.Header.Get("anthropic-beta"))
		w.WriteHeader(status)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			_, _ = fmt.Fprintf(w, `{"seven_day":{"utilization":10,"resets_at":%q}}`, reset.Format(time.RFC3339))
			return
		}
		_, _ = fmt.Fprintf(w, `{"rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_at":%d}}}`, reset.Unix())
	}))
	defer upstream.Close()
	auth := t.TempDir()
	for name, document := range map[string]string{
		"gpt":    `{"id":"gpt","provider":"openai","protocol":"codex","kind":"oauth","base_url":"` + upstream.URL + `/backend-api/codex","access_token":"gpt-token","account_id":"workspace"}`,
		"claude": `{"id":"claude","provider":"anthropic","protocol":"anthropic","kind":"oauth","base_url":"` + upstream.URL + `","access_token":"claude-token"}`,
	} {
		if err := os.WriteFile(filepath.Join(auth, name+".json"), []byte(document), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := accounts.NewPool(accounts.Settings{}, auth, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg, env := fixture(t)
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	reader := &accountUsage{store: app.store, pool: pool, models: &forward.Forwarder{}}
	gpt := control.Target{AccountRef: control.AccountRef{Provider: "openai", ID: "gpt"}, Allowance: "7d"}
	claude := control.Target{AccountRef: control.AccountRef{Provider: "anthropic", ID: "claude"}, Allowance: "7d"}
	read := func() control.UsageSnapshot {
		t.Helper()
		usage, err := reader.Read(t.Context(), []control.Target{gpt, claude}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return usage
	}
	if usage := read(); len(usage.Allowances) != 0 || len(asked) != 0 {
		t.Fatalf("asked without being told to: %v %v", usage, asked)
	}
	reader.sources = []string{"openai"}
	if usage := read(); len(usage.Allowances) != 1 || usage.Allowances[gpt].UsedPercent != 20 || !usage.Allowances[gpt].End.Equal(reset) || usage.Allowances[gpt].ObservedAt.After(usage.At) {
		t.Fatalf("usage = %+v", usage)
	}
	reader.sources = []string{"openai", "anthropic"}
	if usage := read(); usage.Allowances[claude].UsedPercent != 10 {
		t.Fatalf("usage = %+v", usage)
	}
	read() // Too soon to ask again.
	want := []string{"GET /backend-api/wham/usage Bearer gpt-token workspace", "GET /api/oauth/usage Bearer claude-token oauth-2025-04-20"}
	if !slices.Equal(asked, want) {
		t.Fatalf("asked %q", asked)
	}
	// A source that fails leaves the last known allowance, which gets too old.
	reader.asked, status = nil, http.StatusUnauthorized
	before := time.Now()
	if usage := read(); len(asked) != 4 || usage.Allowances[gpt].UsedPercent != 20 || usage.Allowances[gpt].ObservedAt.After(before) {
		t.Fatalf("after a refusal: %+v, asked %q", usage, asked)
	}
}
