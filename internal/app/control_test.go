package app

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/config"
)

// fakeClaude answers every message in Claude Code's stream-json protocol with
// the secret it can see.
const fakeClaude = `#!/bin/sh
while read -r line; do
  case "$line" in *'"type":"user"'*)
    echo '{"type":"system","subtype":"init","session_id":"s"}'
    echo '{"type":"assistant","uuid":"u","message":{"id":"m","content":[{"type":"text","text":"secret:'"$TEST_MANAGEMENT_TOKEN"'."}]}}'
    echo '{"type":"result","subtype":"success"}' ;;
  esac
done
`

func TestHarnessControl(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake harness is a shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("TEST_MANAGEMENT_TOKEN", "management-secret")
	cfg, env := fixture(t)
	env["TEST_MANAGEMENT_TOKEN"] = "management-secret"
	cfg.Management = config.ManagementConfig{Enabled: true, TokenEnv: "TEST_MANAGEMENT_TOKEN"}

	start := func() (*App, func(method, path, token, body string) (int, string)) {
		app, err := newWithLookup(context.Background(), cfg, lookup(env))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = app.Close() })
		return app, func(method, path, token, body string) (int, string) {
			request := httptest.NewRequest(method, "/v8/management/control/"+path, strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer "+token)
			response := httptest.NewRecorder()
			app.Handler().ServeHTTP(response, request)
			return response.Code, response.Body.String()
		}
	}
	app, call := start()
	if code, body := call("GET", "harnesses", "management-secret", ""); code != http.StatusNotFound || !strings.Contains(body, "management.control.enabled") {
		t.Fatalf("control is not off by default: %d %s", code, body)
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}

	cfg.Management.Control.Enabled = true
	app, call = start()
	for _, path := range []string{"events", "folders", "harnesses"} {
		if code, _ := call("GET", path, "wrong", ""); code != http.StatusUnauthorized {
			t.Fatalf("%s without the token: %d", path, code)
		}
	}
	if code, _ := call("POST", "projects", "management-secret", "{"); code != http.StatusBadRequest {
		t.Fatalf("malformed body: %d", code)
	}
	if code, _ := call("DELETE", "projects/x", "management-secret", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE: %d", code)
	}
	if code, _ := call("POST", "threads/missing/stop", "management-secret", "{}"); code != http.StatusNotFound {
		t.Fatalf("missing thread: %d", code)
	}
	create := func(path, body string) string {
		t.Helper()
		code, response := call("POST", path, "management-secret", body)
		var created struct{ ID string }
		if json.Unmarshal([]byte(response), &created) != nil || code != http.StatusOK || created.ID == "" {
			t.Fatalf("POST %s: %d %s", path, code, response)
		}
		return created.ID
	}
	folder, _ := json.Marshal(t.TempDir())
	project := create("projects", `{"path":`+string(folder)+`}`)
	// A condition this version does not know is never dropped.
	for field, reason := range map[string]string{`"zone":"UTC"`: "one account", `"condition":[]`: "does not know"} {
		code, body := call("POST", "schedules", "management-secret", `{"name":"x","automations":[{"name":"x","prompt":"x"}],`+field+`}`)
		if code != http.StatusBadRequest || !strings.Contains(body, reason) {
			t.Fatalf("schedule with %s: %d %s", field, code, body)
		}
	}
	thread := create("threads", `{"projectId":"`+project+`","harness":"claude","permission":"supervised"}`)

	server := httptest.NewServer(app.Handler())
	defer server.Close()
	request, _ := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/v8/management/control/events?thread="+thread, nil)
	request.Header.Set("Authorization", "Bearer management-secret")
	stream, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %v", stream.StatusCode, stream.Header)
	}
	if code, body := call("POST", "threads/"+thread+"/messages", "management-secret", `{"text":"hello"}`); code != http.StatusNoContent {
		t.Fatalf("message: %d %s", code, body)
	}
	lines := bufio.NewReader(stream.Body)
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			t.Fatalf("the stream ended without a reply: %v", err)
		}
		if strings.Contains(line, "management-secret") {
			t.Fatal("the agent can read the management token")
		}
		if strings.Contains(line, "secret:.") {
			break
		}
	}
	app.EndStreams()
	if _, err := io.Copy(io.Discard, lines); err != nil {
		t.Fatalf("the stream did not end cleanly: %v", err)
	}
}
