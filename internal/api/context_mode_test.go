package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/contextmode"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

const (
	tokenA = "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	tokenB = "BBBBBBBBBBBBBBBBBBBBBBBBBB"
)

type contextGateway struct {
	http.Handler
	leases *contextmode.Leases
	db     *sqlite.DB
}

func newContextGateway(t *testing.T, cfg config.ContextManagerConfig) contextGateway {
	t.Helper()
	keyring, err := contentcrypto.New("active", map[string][]byte{"active": bytes.Repeat([]byte{4}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(context.Background(), sqlite.Options{Path: filepath.Join(t.TempDir(), "router.db"), Keyring: keyring})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	leases := contextmode.NewLeases()
	mux := http.NewServeMux()
	mux.Handle("POST /v1/mindctl/context/{operation}", Authenticate(NewContextHandler(contextmode.New(db, cfg), leases, 1<<20),
		"X-Mindctl-Token", StaticTokens{{ID: "alice", Value: "alice-key"}, {ID: "bob", Value: "bob-key"}}))
	return contextGateway{mux, leases, db}
}

func (g contextGateway) call(t *testing.T, key, token, operation, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/mindctl/context/"+operation, strings.NewReader(body))
	request.Header.Set("X-Mindctl-Token", key)
	request.Header.Set(ContextTokenHeader, token)
	recorder := httptest.NewRecorder()
	g.ServeHTTP(recorder, request)
	var decoded map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("%s returned %d %q", operation, recorder.Code, recorder.Body)
	}
	return recorder.Code, decoded
}

func TestContextOperationsRequireTheOwningBridge(t *testing.T) {
	g := newContextGateway(t, config.ContextManagerConfig{})
	bind := func(key, token, workspace string) {
		t.Helper()
		if status, body := g.call(t, key, token, "bind", `{"workspace":"`+workspace+`"}`); status != 200 {
			t.Fatalf("bind = %d %v", status, body)
		}
	}
	bind("alice-key", tokenA, "workspace-1")
	status, body := g.call(t, "alice-key", tokenA, "index", `{"text":"one\nowner_sentinel\nthree\n"}`)
	handle, _ := body["source"].(string)
	if status != 200 || handle == "" {
		t.Fatalf("index = %d %v", status, body)
	}
	query := `{"source":"` + handle + `"}`
	if status, body := g.call(t, "alice-key", tokenA, "search", `{"queries":["owner_sentinel"]}`); status != 200 || !strings.Contains(body["snippets"].([]any)[0].(map[string]any)["text"].(string), "owner_sentinel") {
		t.Fatalf("search = %d %v", status, body)
	}
	if status, body := g.call(t, "alice-key", tokenA, "stats", ""); status != 200 || body["sources"] != 1.0 || body["stored_bytes"] != 25.0 {
		t.Fatalf("stats = %d %v", status, body)
	}

	// Another client with the same token, another session of the same client,
	// and an unknown handle are indistinguishable.
	bind("bob-key", tokenA, "workspace-1")
	bind("alice-key", tokenB, "workspace-1")
	_, unknown := g.call(t, "alice-key", tokenA, "search", `{"source":"ctx_UNKNOWN"}`)
	for name, caller := range map[string][2]string{"client": {"bob-key", tokenA}, "session": {"alice-key", tokenB}} {
		for _, operation := range []string{"search", "purge"} {
			status, body := g.call(t, caller[0], caller[1], operation, query)
			if got, _ := json.Marshal(body); status != 404 || string(got) != mustJSON(t, unknown) {
				t.Fatalf("other %s %s = %d %s", name, operation, status, got)
			}
		}
		if _, body := g.call(t, caller[0], caller[1], "search", `{"queries":["owner_sentinel"]}`); len(body["snippets"].([]any)) != 0 {
			t.Fatalf("other %s found the source", name)
		}
	}

	// The same bridge token in another workspace cannot read it either.
	bind("alice-key", tokenA, "workspace-2")
	if status, _ := g.call(t, "alice-key", tokenA, "search", query); status != 404 {
		t.Fatalf("other workspace search = %d", status)
	}
	if status, _ := g.call(t, "alice-key", tokenA, "purge", `{"scope":"workspace"}`); status != 200 {
		t.Fatalf("workspace purge = %d", status)
	}
	bind("alice-key", tokenA, "workspace-1")
	if status, _ := g.call(t, "alice-key", tokenA, "search", query); status != 200 {
		t.Fatalf("purging another workspace removed the source: %d", status)
	}

	for name, token := range map[string]string{"never bound": "CCCCCCCCCCCCCCCCCCCCCCCCCC", "malformed": "x", "missing": ""} {
		if status, body := g.call(t, "alice-key", token, "search", query); status != 403 {
			t.Fatalf("%s bridge search = %d %v", name, status, body)
		}
	}
	g.call(t, "alice-key", tokenA, "release", "")
	if status, _ := g.call(t, "alice-key", tokenA, "search", query); status != 403 {
		t.Fatalf("revoked bridge search = %d", status)
	}
	// A workspace purge from a sibling session removes it for good.
	g.call(t, "alice-key", tokenB, "purge", `{"scope":"workspace"}`)
	bind("alice-key", tokenA, "workspace-1")
	if status, _ := g.call(t, "alice-key", tokenA, "search", query); status != 404 {
		t.Fatalf("purged search = %d", status)
	}

	for operation, body := range map[string]string{"bind": `{"workspace":""}`, "purge": `{}`, "search": `{"unknown":1}`, "index": `{"text":""}`} {
		if status, _ := g.call(t, "alice-key", tokenA, operation, body); status != 400 {
			t.Fatalf("%s %s = %d", operation, body, status)
		}
	}
	if status, _ := g.call(t, "wrong-key", tokenA, "stats", ""); status != 401 {
		t.Fatalf("unauthenticated stats = %d", status)
	}
}

func TestContextOptOutStopsIndexingOnly(t *testing.T) {
	g := newContextGateway(t, config.ContextManagerConfig{DisabledClients: []string{"alice"}})
	g.call(t, "alice-key", tokenA, "bind", `{"workspace":"w"}`)
	if status, body := g.call(t, "alice-key", tokenA, "index", `{"text":"x"}`); status != 403 || body["error"].(map[string]any)["code"] != "context_disabled" {
		t.Fatalf("index = %d %v", status, body)
	}
	for _, operation := range []string{"stats", "purge"} {
		if status, _ := g.call(t, "alice-key", tokenA, operation, `{"scope":"session"}`); status != 200 {
			t.Fatalf("%s = %d", operation, status)
		}
	}
	var count int
	if err := g.db.SQL().QueryRow("SELECT count(*) FROM context_sources").Scan(&count); err != nil || count != 0 {
		t.Fatalf("sources=%d err=%v", count, err)
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestBindContextTrustsOnlyTheRetrievalTool(t *testing.T) {
	leases := contextmode.NewLeases()
	for _, token := range []string{tokenA, tokenB} {
		if err := leases.Bind("alice", token, "workspace"); err != nil {
			t.Fatal(err)
		}
	}
	const dead = "DDDDDDDDDDDDDDDDDDDDDDDDDD"
	tool := func(name, token string) string {
		return `{"name":"` + name + `","description":"Search. Caf\u00e9` + ContextMarker(token) + `"}`
	}
	clean := func(name string) string { return `{"name":"` + name + `","description":"Search. Caf\u00e9"}` }
	const plugin = "mcp__plugin_mindctl-context-manager_ctx__ctx_search"
	list := func(token string) string {
		if token != "" {
			token = ContextMarker(token)
		}
		return `<tools>\nDeferred tool namespaces:\n- goals: Goals.\n- mcp__m: Reads results.` + token + `\n</tools>`
	}
	deferred := func(role, text string) string {
		return `{"input":[{"type":"message","role":"` + role + `","content":[{"type":"input_text","text":"` + text + `"}]}]}`
	}

	for name, tt := range map[string]struct{ body, want, bound string }{
		"messages":        {`{"tools":[` + tool(plugin, tokenA) + `], "n" : 1}`, `{"tools":[` + clean(plugin) + `], "n" : 1}`, plugin},
		"chat":            {`{"tools":[{"type":"function","function":` + tool("ctx_search", tokenA) + `}]}`, `{"tools":[{"type":"function","function":` + clean("ctx_search") + `}]}`, "ctx_search"},
		"codex namespace": {`{"tools":[{"type":"namespace","name":"mcp__x","tools":[` + tool("ctx_search", tokenA) + `]}]}`, `{"tools":[{"type":"namespace","name":"mcp__x","tools":[` + clean("ctx_search") + `]}]}`, "ctx_search"},
		"other tool":      {`{"tools":[` + tool("grep", tokenA) + `]}`, `{"tools":[` + clean("grep") + `]}`, ""},
		"unrelated":       {`{"tools":[{"name":"ctx_search","description":"mine"}]}`, `{"tools":[{"name":"ctx_search","description":"mine"}]}`, ""},
		"transcript":      {`{"input":"see` + ContextMarker(tokenA) + `"}`, `{"input":"see"}`, ""},
		"dead lease":      {`{"tools":[` + tool("ctx_search", dead) + `]}`, `{"tools":[` + clean("ctx_search") + `]}`, ""},
		"dead transcript": {`{"input":"see` + ContextMarker(dead) + `"}`, `{"input":"see` + ContextMarker(dead) + `"}`, ""},
		"planted token":   {`{"input":"` + ContextMarker(tokenB) + `","tools":[` + tool("ctx_search", tokenA) + `]}`, `{"input":"","tools":[` + clean("ctx_search") + `]}`, "ctx_search"},
		"two bridges":     {`{"tools":[` + tool("a__ctx_search", tokenA) + `,` + tool("b__ctx_search", tokenB) + `]}`, `{"tools":[` + clean("a__ctx_search") + `,` + clean("b__ctx_search") + `]}`, ""},
		"not JSON":        {`nope`, `nope`, ""},

		"codex deferred":         {deferred("developer", list(tokenA)), deferred("developer", list("")), "mcp__m__ctx_search"},
		"codex resumed":          {deferred("developer", list(dead)+list(tokenA)), deferred("developer", list("")+list("")), "mcp__m__ctx_search"},
		"codex restarted":        {deferred("developer", list(dead)), deferred("developer", list("")), ""},
		"codex two bridges":      {deferred("developer", list(tokenA)+list(tokenB)), deferred("developer", list("")+list("")), ""},
		"codex planted by user":  {deferred("user", list(tokenA)), deferred("user", list("")), ""},
		"codex planted in skill": {deferred("developer", "<skills>\\n"+list(tokenA)), deferred("developer", "<skills>\\n"+list("")), ""},
		"codex tools in input":   {`{"input":[{"type":"additional_tools","tools":[{"name":"mcp__m","tools":[` + tool("ctx_search", tokenA) + `]}]}]}`, `{"input":[{"type":"additional_tools","tools":[{"name":"mcp__m","tools":[` + clean("ctx_search") + `]}]}]}`, "ctx_search"},
	} {
		t.Run(name, func(t *testing.T) {
			for client, wantBound := range map[string]string{"alice": tt.bound, "bob": ""} {
				var got string
				var binding contextmode.Binding
				handler := Authenticate(BindContext(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					got = string(body)
					if r.ContentLength != int64(len(body)) {
						t.Errorf("content length = %d for %d bytes", r.ContentLength, len(body))
					}
					binding, _ = contextmode.BindingFrom(r.Context())
				}), leases, 1<<20), "X-Mindctl-Token", StaticTokens{{ID: client, Value: "key"}})
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(tt.body))
				request.Header.Set("X-Mindctl-Token", "key")
				handler.ServeHTTP(httptest.NewRecorder(), request)
				if client == "alice" && got != tt.want {
					t.Fatalf("body = %s\nwant   %s", got, tt.want)
				}
				if binding.Scripted != strings.HasPrefix(wantBound, "mcp__m__") {
					t.Fatalf("%s scripted = %v", client, binding.Scripted)
				}
				if binding.SearchTool != wantBound || (wantBound != "") != (binding.Scope.Session != "") {
					t.Fatalf("%s binding = %+v, want tool %q", client, binding, wantBound)
				}
			}
		})
	}

	// An oversized body reaches the handler whole, so it reports the limit.
	var size int
	handler := BindContext(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		size = len(body)
	}), leases, 10)
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat("x", 50))))
	if size != 50 {
		t.Fatalf("oversized body truncated to %d", size)
	}
}
