package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/storm-software/mindctl/internal/a2a"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/control"
)

func TestA2A(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake harness is a shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	off := startMachine(t, "off")
	if response, err := http.Get(off.url + a2a.CardPath); err != nil || response.StatusCode != http.StatusNotFound {
		t.Fatalf("a card by default: %v %v", response, err)
	}
	if code := off.call("POST", "a2a", "{}", nil); code != http.StatusNotFound {
		t.Fatalf("A2A by default: %d", code)
	}

	on := func(control *config.ControlConfig) { control.A2A.Enabled = true }
	hub, laptop := startMachine(t, "hub", on), startMachine(t, "laptop", on)
	response, err := http.Get(hub.url + a2a.CardPath)
	if err != nil {
		t.Fatal(err)
	}
	card, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("ETag") == "" || strings.Contains(string(card), "hub") {
		t.Fatalf("the public card: %d %s", response.StatusCode, card)
	}
	if _, err := a2a.NewClient(hub.url+"/v8/management/control/a2a", "wrong").ListTasks(ctx, a2a.ListTasksRequest{}); err == nil {
		t.Fatal("listed tasks without the management token")
	}

	// The card leads to a thread on this machine.
	folder := func(m *machine) {
		body, _ := json.Marshal(map[string]string{"path": t.TempDir()})
		if code := m.call("POST", "projects", string(body), nil); code != http.StatusOK {
			t.Fatalf("project: %d", code)
		}
	}
	folder(hub)
	hello := a2a.SendMessageRequest{Message: a2a.Message{MessageID: "M", Role: a2a.RoleUser, Parts: []a2a.Part{a2a.TextPart("hello")}}}
	client, err := a2a.Fetch(ctx, hub.url+a2a.CardPath, "management-secret")
	if err != nil {
		t.Fatal(err)
	}
	if sent, err := client.SendMessage(ctx, hello); err != nil || sent.Task.Status.State != a2a.StateCompleted {
		t.Fatalf("sent: %+v %v", sent, err)
	}

	// A paired machine is reached through this one, streams included.
	var pairing control.Pairing
	hub.call("POST", "devices/pair", "{}", &pairing)
	if err := control.JoinRelay(ctx, laptop.app.relay.path, hub.url, pairing.Code, "laptop"); err != nil {
		t.Fatal(err)
	}
	relay, err := control.ReadRelay(laptop.app.relay.path)
	if err != nil {
		t.Fatal(err)
	}
	laptop.app.RunRelay(t.Logf)
	for hub.call("GET", "on/"+relay.ID+"/folders", "", nil) != http.StatusOK {
		if ctx.Err() != nil {
			t.Fatal("the laptop did not connect")
		}
		time.Sleep(20 * time.Millisecond)
	}
	folder(laptop)
	address := hub.url + "/v8/management/control/on/" + relay.ID + "/a2a"
	client = a2a.NewClient(address, "management-secret")
	extended, err := client.GetExtendedAgentCard(ctx)
	if err != nil || extended.Name != "mindctl on laptop" || extended.SupportedInterfaces[0].URL != address {
		t.Fatalf("the laptop's card: %+v %v", extended, err)
	}
	var last a2a.StreamResponse
	if err := client.SendStreamingMessage(ctx, hello, func(update a2a.StreamResponse) error { last = update; return nil }); err != nil ||
		last.StatusUpdate == nil || last.StatusUpdate.Status.State != a2a.StateCompleted {
		t.Fatalf("streamed: %+v %v", last, err)
	}
}

// An agent reaches the threads of a paired machine, if the user allows it.
func TestAgentOnPairedMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake harness is a shell script")
	}
	bin := t.TempDir()
	// It tells its token, which only an agent has.
	script := strings.ReplaceAll(fakeClaude, "$TEST_MANAGEMENT_TOKEN", "$MINDCTL_AGENT_TOKEN")
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	closed := startMachine(t, "closed", func(control *config.ControlConfig) { control.A2A.Enabled = true })
	hub := startMachine(t, "hub", func(control *config.ControlConfig) { control.A2A = config.A2AConfig{Enabled: true, Devices: true} })
	laptop := startMachine(t, "laptop") // The setting of the router counts.
	hello := a2a.SendMessageRequest{Message: a2a.Message{MessageID: "M", Role: a2a.RoleUser, Parts: []a2a.Part{a2a.TextPart("hello")}}}
	// agent starts a thread, and returns its ID and its agent's token.
	agent := func(m *machine) (string, string) {
		m.app.Listening(strings.TrimPrefix(m.url, "http://"))
		body, _ := json.Marshal(map[string]string{"path": t.TempDir()})
		if code := m.call("POST", "projects", string(body), nil); code != http.StatusOK {
			t.Fatalf("project: %d", code)
		}
		sent, err := a2a.NewClient(m.url+"/v8/management/control/a2a", "management-secret").SendMessage(ctx, hello)
		if err != nil {
			t.Fatal(err)
		}
		_, token, _ := strings.Cut(*sent.Task.Artifacts[0].Parts[0].Text, "secret:")
		return sent.Task.ContextID, strings.TrimSuffix(token, ".")
	}
	refused := func(m *machine, token, device, want string) {
		t.Helper()
		_, err := a2a.NewClient(m.url+"/v8/agent/on/"+device+"/a2a", token).SendMessage(ctx, hello)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s from %s: %v, not %q", device, m.app.control.Devices()[0].Name, err, want)
		}
	}
	_, token := agent(closed)
	refused(closed, token, "laptop", "management.control.a2a.devices")
	thread, token := agent(hub)
	refused(hub, token, "laptop", "no machine is paired")

	var pairing control.Pairing
	hub.call("POST", "devices/pair", "{}", &pairing)
	if err := control.JoinRelay(ctx, laptop.app.relay.path, hub.url, pairing.Code, "laptop"); err != nil {
		t.Fatal(err)
	}
	refused(hub, token, "laptop", "laptop is not connected")
	relay, err := control.ReadRelay(laptop.app.relay.path)
	if err != nil {
		t.Fatal(err)
	}
	laptop.app.RunRelay(t.Logf)
	for hub.call("GET", "on/"+relay.ID+"/folders", "", nil) != http.StatusOK {
		if ctx.Err() != nil {
			t.Fatal("the laptop did not connect")
		}
		time.Sleep(20 * time.Millisecond)
	}
	refused(hub, token, "desktop", "there is laptop")
	refused(hub, "management-secret", "laptop", "") // It is not an agent's.
	folder, _ := json.Marshal(map[string]string{"path": t.TempDir()})
	laptop.call("POST", "projects", string(folder), nil)

	for _, name := range []string{"Laptop", relay.ID} {
		var last a2a.StreamResponse
		client := a2a.NewClient(hub.url+"/v8/agent/on/"+name+"/a2a", token)
		if err := client.SendStreamingMessage(ctx, hello, func(update a2a.StreamResponse) error { last = update; return nil }); err != nil ||
			last.StatusUpdate == nil || last.StatusUpdate.Status.State != a2a.StateCompleted {
			t.Fatalf("streamed from %s: %+v %v", name, last, err)
		}
		var about control.Worker
		if err := json.Unmarshal(last.StatusUpdate.Metadata["mindctl"], &about); err != nil || about.Parent != thread {
			t.Fatalf("the worker on %s: %+v %v", name, about, err)
		}
		if _, err := laptop.app.control.Worker(thread, about.ID); err != nil {
			t.Fatalf("it is not on the laptop: %v", err)
		}
	}
	// Only the router may say that an agent calls.
	if code := laptop.call("POST", "agent", "{}", nil); code != http.StatusNotFound {
		t.Fatalf("the route for agents, without the router: %d", code)
	}
	if code := hub.call("POST", "on/"+relay.ID+"/agent", "{}", nil); code != http.StatusBadRequest {
		t.Fatalf("a call from no thread: %d", code)
	}
}
