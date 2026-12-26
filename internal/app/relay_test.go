package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/control"
)

// machine is one mindctl with harness control and a server of its own.
type machine struct {
	*testing.T
	app *App
	url string
}

func startMachine(t *testing.T, name string) *machine {
	t.Helper()
	// Each has its own state, which the app looks up as it starts.
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg, env := fixture(t)
	env["TEST_MANAGEMENT_TOKEN"] = "management-secret"
	cfg.ComputerID = name
	cfg.Management = config.ManagementConfig{Enabled: true, TokenEnv: "TEST_MANAGEMENT_TOKEN", Control: config.ControlConfig{Enabled: true}}
	app, err := newWithLookup(context.Background(), cfg, lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app.Handler())
	t.Cleanup(func() { app.EndStreams(); server.Close(); _ = app.Close() })
	return &machine{t, app, server.URL}
}

func (m *machine) call(method, path, body string, result any) int {
	m.Helper()
	request, _ := http.NewRequestWithContext(m.Context(), method, m.url+"/v8/management/control/"+path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer management-secret")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		m.Fatal(err)
	}
	defer response.Body.Close()
	if result != nil {
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			m.Fatalf("%s %s: %d %v", method, path, response.StatusCode, err)
		}
	}
	return response.StatusCode
}

// until reads the event stream up to a line that has all of the texts.
func (m *machine) until(lines *bufio.Reader, texts ...string) string {
	m.Helper()
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			m.Fatalf("the stream ended before %q: %v", texts, err)
		}
		found := true
		for _, text := range texts {
			found = found && strings.Contains(line, text)
		}
		if found {
			return line
		}
	}
}

func TestRelay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake harness is a shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	hub, laptop := startMachine(t, "hub"), startMachine(t, "laptop")

	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	var pairing control.Pairing
	if code := hub.call("POST", "devices/pair", "{}", &pairing); code != http.StatusOK || pairing.Code == "" {
		t.Fatalf("pair: %d", code)
	}
	path := laptop.app.relay.path
	if err := control.JoinRelay(ctx, path, hub.url, "AAAAA-AAAAA", "laptop"); err == nil {
		t.Fatal("joined with a wrong code")
	}
	if err := control.JoinRelay(ctx, path, hub.url, strings.ToLower(pairing.Code), "laptop"); err != nil {
		t.Fatal(err)
	}
	if err := control.JoinRelay(ctx, path, hub.url, pairing.Code, "laptop"); err == nil {
		t.Fatal("a code worked twice")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the token's file: %v %v", info, err)
	}
	relay, err := control.ReadRelay(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, header := range []http.Header{{}, {"Authorization": {"Bearer wrong"}, control.RelayDeviceHeader: {relay.ID}}} {
		request, _ := http.NewRequestWithContext(ctx, "GET", hub.url+control.RelayConnectPath, nil)
		request.Header = header
		response, err := http.DefaultClient.Do(request)
		if err != nil || response.StatusCode < 400 {
			t.Fatalf("connected without the token: %v %v", response, err)
		}
		_ = response.Body.Close()
	}

	request, _ := http.NewRequestWithContext(ctx, "GET", hub.url+"/v8/management/control/events", nil)
	request.Header.Set("Authorization", "Bearer management-secret")
	stream, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	lines := bufio.NewReader(stream.Body)
	hub.until(lines, `"type":"snapshot"`, `"name":"hub","status":"online"`, `"name":"laptop","status":"connecting"`)
	laptop.app.RunRelay(t.Logf)
	hub.until(lines, `"type":"device"`, `"status":"online"`)
	// The machine's own events come wrapped with its ID.
	hub.until(lines, `"type":"remote"`, `"device":"`+relay.ID+`"`, `"type":"snapshot"`)

	on := "on/" + relay.ID + "/"
	folder, _ := json.Marshal(t.TempDir())
	var project, thread struct{ ID string }
	if code := hub.call("POST", on+"projects", `{"path":`+string(folder)+`}`, &project); code != http.StatusOK {
		t.Fatalf("project: %d", code)
	}
	if code := hub.call("POST", on+"threads", `{"projectId":"`+project.ID+`","harness":"claude","permission":"supervised"}`, &thread); code != http.StatusOK {
		t.Fatalf("thread: %d", code)
	}
	hub.until(lines, `"type":"remote"`, thread.ID)

	// Follow the thread on the laptop through the hub.
	request, _ = http.NewRequestWithContext(ctx, "GET", hub.url+"/v8/management/control/events?device="+relay.ID+"&thread="+thread.ID, nil)
	request.Header.Set("Authorization", "Bearer management-secret")
	transcript, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer transcript.Body.Close()
	replies := bufio.NewReader(transcript.Body)
	hub.until(replies, `"type":"remote"`, `"type":"snapshot"`, `"items":[]`)
	if code := hub.call("POST", on+"threads/"+thread.ID+"/messages", `{"text":"hello"}`, nil); code != http.StatusNoContent {
		t.Fatalf("message: %d", code)
	}
	hub.until(replies, `"type":"remote"`, "secret:.")

	// The machine offers harness control only, and refuses in its own words.
	var refused struct{ Error struct{ Message string } }
	if code := hub.call("POST", on+"threads/missing/stop", "{}", &refused); code != http.StatusNotFound || refused.Error.Message != "thread not found" {
		t.Fatalf("missing thread: %d %+v", code, refused)
	}
	for _, path := range []string{on + "devices/pair", on + "on/x/projects", on + "../config", "on/unknown/projects"} {
		if code := hub.call("POST", path, "{}", nil); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d", path, code)
		}
	}

	// Disconnecting ends the link, and requests then say why they fail.
	if code := hub.call("POST", "devices/"+relay.ID, `{"connected":false}`, nil); code != http.StatusNoContent {
		t.Fatalf("disconnect: %d", code)
	}
	hub.until(lines, `"type":"device"`, `"status":"offline"`)
	if code := hub.call("GET", on+"folders", "", &refused); code != http.StatusBadRequest || refused.Error.Message != "laptop is not connected" {
		t.Fatalf("offline: %d %+v", code, refused)
	}
	if code := hub.call("POST", "devices/"+relay.ID, `{"connected":true}`, nil); code != http.StatusNoContent {
		t.Fatalf("connect: %d", code)
	}
	hub.until(lines, `"type":"device"`, `"status":"online"`)
	if code := hub.call("POST", "devices/"+relay.ID+"/delete", "{}", nil); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	hub.until(lines, `"type":"deviceDeleted"`)
	if err := control.JoinRelay(ctx, path, hub.url, "", "laptop"); err == nil {
		t.Fatal("joined without a code")
	}
}
