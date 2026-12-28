package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Commands that ask the running router need its address and token, but not the
// secrets that only the router uses.
func TestRouterCommandsIgnoreTheRoutersSecrets(t *testing.T) {
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/control/workers" || r.Header.Get("Authorization") != "Bearer management" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"threads":[{"id":"T1","status":"idle","agent":"cursor","title":"hello"}]}`)
	}))
	defer router.Close()
	path := filepath.Join(t.TempDir(), "config.yaml")
	document := "listen: " + strings.TrimPrefix(router.URL, "http://") + `
client_auth: { token_env: ROUTER_GATEWAY_TOKEN }
routing: { enabled: false }
sqlite: { path: router.db }
encryption: { active_key_id: primary, keys: { primary: ROUTER_ENCRYPTION_KEY } }
management: { enabled: true, token_env: ROUTER_MANAGEMENT_TOKEN, control: { enabled: true } }
`
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MINDCTL_AGENT_TOKEN", "")
	t.Setenv("ROUTER_GATEWAY_TOKEN", "gateway")
	t.Setenv("ROUTER_ENCRYPTION_KEY", "another router's key")

	t.Setenv("ROUTER_MANAGEMENT_TOKEN", "management")
	var out bytes.Buffer
	if err := run(context.Background(), []string{"thread", "list", "--config", path}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "T1  idle  cursor") {
		t.Fatalf("listed %q, %v", out.String(), err)
	}
	t.Setenv("ROUTER_MANAGEMENT_TOKEN", "")
	if err := run(context.Background(), []string{"thread", "list", "--config", path}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "management token") {
		t.Fatalf("without a management token: %v", err)
	}
}
