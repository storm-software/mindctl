package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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

func startMachine(t *testing.T, name string, changes ...func(*config.ControlConfig)) *machine {
	t.Helper()
	// Each has its own state, which the app looks up as it starts.
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg, env := fixture(t)
	env["TEST_MANAGEMENT_TOKEN"] = "management-secret"
	cfg.ComputerID = name
	cfg.Management = config.ManagementConfig{Enabled: true, TokenEnv: "TEST_MANAGEMENT_TOKEN", Control: config.ControlConfig{Enabled: true}}
	for _, change := range changes {
		change(&cfg.Management.Control)
	}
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
	// The project is a repository with a remote, and gh is a stand-in.
	work, origin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho https://github.com/storm/example/pull/7\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A Git hook that runs the tests sets these to the repository being
	// committed to, and the commands below would change that one.
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_COMMON_DIR"} {
		t.Setenv(name, "") // Puts it back afterwards.
		_ = os.Unsetenv(name)
	}
	for _, arguments := range [][]string{
		{"init", "--quiet", "--bare", origin}, {"init", "--quiet", "--initial-branch=main", work},
		{"-C", work, "config", "user.name", "Test"}, {"-C", work, "config", "user.email", "test@example.com"},
		// Not the signing setup of whoever runs the test.
		{"-C", work, "config", "commit.gpgsign", "false"},
		{"-C", work, "commit", "--quiet", "--allow-empty", "--message", "Start"},
		{"-C", work, "remote", "add", "origin", origin},
	} {
		if output, err := exec.Command("git", arguments...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", arguments, output)
		}
	}
	folder, _ := json.Marshal(work)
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

	// The thread publishes its work with the machine's own Git and gh.
	if err := os.WriteFile(filepath.Join(work, "made.txt"), []byte("by the agent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var status control.GitStatus
	git := on + "threads/" + thread.ID + "/git"
	if code := hub.call("POST", git, `{"action":"commit","title":"Add a file"}`, &status); code != http.StatusOK || status.Changed != 0 || status.Ahead != 2 {
		t.Fatalf("commit: %d %+v", code, status)
	}
	if code := hub.call("POST", git, `{"action":"pull-request","title":"Add a file"}`, &status); code != http.StatusOK || status.Ahead != 0 || status.Upstream != "origin/main" {
		t.Fatalf("pull request: %d %+v", code, status)
	}
	hub.until(lines, `"type":"remote"`, `"pullRequest":"https://github.com/storm/example/pull/7"`)
	if pushed, err := exec.Command("git", "-C", origin, "log", "--format=%s", "-1", "main").Output(); err != nil || strings.TrimSpace(string(pushed)) != "Add a file" {
		t.Fatalf("the remote has %q: %v", pushed, err)
	}

	// Starting workers is for agents, which hold a token of their thread.
	for _, token := range []string{"", "management-secret"} {
		request, _ := http.NewRequestWithContext(ctx, "GET", hub.url+"/v8/agent/a2a", nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(request)
		if err != nil || response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("workers with the token %q: %v %v", token, response, err)
		}
		_ = response.Body.Close()
	}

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
