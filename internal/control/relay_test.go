package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunRelayNoticesANewPairingWhileItWaits(t *testing.T) {
	poll := relayPoll
	relayPoll = 10 * time.Millisecond
	tokens := make(chan string, 16)
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	path := filepath.Join(t.TempDir(), "relay.json")
	join := func(token string) {
		body, _ := json.Marshal(Relay{Router: router.URL, ID: "laptop", Token: token})
		if err := os.WriteFile(path+".new", body, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	join("old")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); RunRelay(ctx, path, nil, t.Logf) }()
	t.Cleanup(func() { cancel(); <-done; router.Close(); relayPoll = poll })

	// The router refuses it twice, so the next attempt is two seconds away.
	<-tokens
	<-tokens
	join("new")
	select {
	case token := <-tokens:
		if token != "Bearer new" {
			t.Fatalf("connected with %q", token)
		}
	case <-time.After(time.Second):
		t.Fatal("it waited on although the machine joined again")
	}
}

func TestMeshRouterIsNotReachedOutsideMesh(t *testing.T) {
	if relayClient("http://100.96.0.1:8080").Transport != meshTransport {
		t.Error("plain HTTP to a Mesh IP is not checked")
	}
	for _, router := range []string{"http://127.0.0.1:8080", "https://100.96.0.1", "https://router.example.test"} {
		if relayClient(router).Transport != nil {
			t.Errorf("%s needs Mesh", router)
		}
	}

	// A server that this machine reaches from an address outside Mesh.
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer server.Close()
	_, err := (&http.Client{Transport: meshTransport}).Get(server.URL)
	if err == nil || !strings.Contains(err.Error(), "not connected to Cloudflare Mesh") || called {
		t.Errorf("got %v, called %v", err, called)
	}
}
