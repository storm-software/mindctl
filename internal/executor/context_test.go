package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/compression"
	"github.com/storm-software/mindctl/internal/config"
	"github.com/storm-software/mindctl/internal/contentcrypto"
	"github.com/storm-software/mindctl/internal/contextmode"
	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/provider"
	"github.com/storm-software/mindctl/internal/provider/anthropic"
	"github.com/storm-software/mindctl/internal/provider/openai"
	"github.com/storm-software/mindctl/internal/router"
	"github.com/storm-software/mindctl/internal/storage"
	"github.com/storm-software/mindctl/internal/storage/sqlite"
)

const contextSearchTool = "mcp__ctx__ctx_search"

var (
	contextScope  = contextmode.Scope{ClientID: "client_stream", Workspace: "w", Session: "s"}
	contextHandle = regexp.MustCompile(`ctx_[A-Z2-7]{26}`)
)

func contextDB(t *testing.T) *sqlite.DB {
	t.Helper()
	keys, err := contentcrypto.New("test", map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(context.Background(), sqlite.Options{Path: filepath.Join(t.TempDir(), "context.db"), Keyring: keys})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func contextInput(model string) Input {
	result := func(id, text string) inference.Item {
		output, _ := json.Marshal(text)
		return inference.Item{Type: "function_call_output", CallID: id, Output: output}
	}
	call := func(id, name, arguments string) inference.Item {
		return inference.Item{Type: "function_call", CallID: id, Name: name, Arguments: json.RawMessage(arguments)}
	}
	var long strings.Builder
	for line := range 800 {
		if line == 400 {
			long.WriteString("SENTINEL-omitted\n")
		}
		fmt.Fprintf(&long, "match number %d\n", line)
	}
	return Input{ClientID: contextScope.ClientID, Request: inference.Request{
		Model: model, Tools: []inference.Tool{{Type: "function", Name: contextSearchTool, Parameters: json.RawMessage(`{"type":"object"}`)}},
		Input: []inference.Item{
			{Type: "message", Role: "user", Text: "find it"},
			call("grep", "Grep", `{"pattern":"x"}`), call("read", "Read", `{"file_path":"x"}`), call("search", contextSearchTool, `{}`),
			result("grep", long.String()), result("read", "VERBOSE file"), result("search", "RETRIEVED snippet"),
		},
	}}
}

// The matrix inspects what real adapters put on the wire after both stages.
func TestToolContextAndCompressionOnTheWire(t *testing.T) {
	for _, providerID := range []string{"openai", "anthropic"} {
		for _, mode := range []struct{ context, compression bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
			t.Run(fmt.Sprintf("%s context=%v compression=%v", providerID, mode.context, mode.compression), func(t *testing.T) {
				var wire []byte
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					wire, _ = io.ReadAll(r.Body)
					w.Header().Set("Content-Type", "application/json")
					if providerID == "anthropic" {
						_, _ = io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
						return
					}
					_, _ = io.WriteString(w, `{"id":"r","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
				}))
				defer upstream.Close()
				// This sidecar shortens every tool message it is given.
				sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						Messages []map[string]any `json:"messages"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					for _, message := range body.Messages {
						if message["role"] == "tool" {
							message["content"] = "COMPRESSED"
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"messages": body.Messages, "tokens_before": 100, "tokens_after": 40, "tokens_saved": 60})
				}))
				defer sidecar.Close()

				var adapter provider.Provider = openai.NewClient(upstream.URL, "key", nil)
				if providerID == "anthropic" {
					adapter = anthropic.NewClient(upstream.URL, "key", nil)
				}
				var compressor compression.Compressor
				if mode.compression {
					compressor = compression.NewClient(sidecar.URL, "token", nil)
				}
				db := contextDB(t)
				conversations := conversation.New(db)
				service := NewWithCompressor(nil, router.NewPolicy(router.PolicyConfig{}), provider.NewRegistry(map[string]provider.Provider{providerID: adapter}), conversations, compressor, nil)
				enabled := mode.context
				store := contextmode.New(db, config.ContextManagerConfig{Enabled: &enabled})
				service.SetContextStore(store)
				in := contextInput("m")
				in.Models = []domain.Model{{ID: "m", UpstreamID: "m", Provider: providerID, Tier: domain.T4, Available: true, ContextWindow: 200_000, MaxOutputTokens: 4096,
					Capabilities: domain.Capabilities{Text: true, Functions: true}, Pricing: domain.Pricing{InputPerMillion: 2}}}
				ctx := contextmode.WithBinding(context.Background(), contextmode.Binding{Scope: contextScope, SearchTool: contextSearchTool})
				output, err := service.Execute(ctx, in)
				if err != nil {
					t.Fatal(err)
				}

				body := string(wire)
				for _, id := range []string{"grep", "read", "search"} {
					if strings.Count(body, `"`+id+`"`) != 2 {
						t.Errorf("tool pair %s is broken", id)
					}
				}
				handle := contextHandle.FindString(body)
				if (handle != "") != mode.context {
					t.Fatalf("handle = %q", handle)
				}
				if strings.Contains(body, "SENTINEL-omitted") == (mode.context || mode.compression) {
					t.Error("original result presence is wrong")
				}
				if strings.Contains(body, "VERBOSE file") == mode.compression || !strings.Contains(body, "RETRIEVED snippet") {
					t.Errorf("compression rewrote the wrong results: %s", body)
				}
				if mode.context {
					page, err := store.Search(ctx, contextScope, contextmode.Query{Handle: handle, Queries: []string{"SENTINEL-omitted"}})
					if err != nil || !strings.Contains(page.Snippets[0].Text, "SENTINEL-omitted") {
						t.Errorf("handle does not work: %v", err)
					}
				}

				summary, err := db.SummarizeSavings(ctx, storage.SavingsFilter{})
				if err != nil {
					t.Fatal(err)
				}
				total := summary.Total
				if total.Attempts != 1 || total.ToolTokensSaved > 0 != mode.context || total.ToolTokensBefore > 0 != mode.context ||
					total.ToolSavings != float64(total.ToolTokensSaved)/1e6*2 || total.CompressionTokensSaved > 0 != mode.compression {
					t.Errorf("savings = %+v", total)
				}

				// A continuation replays the original and earns its own savings.
				in.Request.PreviousResponseID = output.Result.ID
				in.Request.Input = []inference.Item{{Type: "message", Role: "user", Text: "next"}}
				if _, err := service.Execute(ctx, in); err != nil {
					t.Fatal(err)
				}
				if got := contextHandle.FindString(string(wire)); got != handle {
					t.Errorf("replayed handle = %q, want %q", got, handle)
				}
				turn, err := conversations.Resume(ctx, contextScope.ClientID, output.Result.ID)
				if err != nil {
					t.Fatal(err)
				}
				if history, _ := json.Marshal(turn.Transcript); !strings.Contains(string(history), "SENTINEL-omitted") || contextHandle.Match(history) {
					t.Error("stored history changed")
				}
				summary, _ = db.SummarizeSavings(ctx, storage.SavingsFilter{})
				if summary.Total.ToolTokensSaved != 2*total.ToolTokensSaved {
					t.Errorf("tool tokens after replay = %d, want %d", summary.Total.ToolTokensSaved, 2*total.ToolTokensSaved)
				}
				var sources int
				if err := db.SQL().QueryRow("SELECT count(*) FROM context_sources").Scan(&sources); err != nil || sources == 1 != mode.context {
					t.Errorf("sources = %d err = %v", sources, err)
				}
			})
		}
	}
}

func TestStreamRetryRecordsOnlyTheWinningReduction(t *testing.T) {
	deps := newStreamDependencies(failingStream(), failingStream(), successfulStream("ok"))
	for index := range deps.models {
		deps.models[index].Capabilities.Functions = true
		deps.models[index].Pricing.InputPerMillion = float64(index + 1)
	}
	db := contextDB(t)
	deps.executor.conversations = conversation.New(db)
	deps.executor.SetContextStore(contextmode.New(db, config.ContextManagerConfig{}))
	in := deps.input()
	in.Request.Input, in.Request.Tools = contextInput("").Request.Input, contextInput("").Request.Tools
	ctx := contextmode.WithBinding(context.Background(), contextmode.Binding{Scope: contextScope, SearchTool: contextSearchTool})
	if err := deps.executor.Stream(ctx, in, deps.writer); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(deps.provider.models) != "[first first second]" {
		t.Fatalf("models = %v", deps.provider.models)
	}
	first := string(deps.provider.requests[0].Input[4].Output)
	for _, request := range deps.provider.requests {
		if got := string(request.Input[4].Output); got != first || !contextHandle.MatchString(got) || strings.Contains(got, "SENTINEL") {
			t.Fatalf("attempt output = %s", got)
		}
	}
	summary, err := db.SummarizeSavings(ctx, storage.SavingsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.Models) != 1 || summary.Models[0].ModelID != "second" || summary.Total.Attempts != 1 || summary.Total.ToolTokensSaved == 0 ||
		summary.Total.ToolSavings != float64(summary.Total.ToolTokensSaved)/1e6*2 {
		t.Fatalf("savings = %+v", summary)
	}
}

func TestCancelledReductionReachesNoProvider(t *testing.T) {
	deps := newStreamDependencies(successfulStream("unexpected"))
	deps.models[0].Capabilities.Functions = true
	deps.executor.SetContextStore(contextmode.New(contextDB(t), config.ContextManagerConfig{}))
	turn := conversation.Turn{ResponseID: "resp", ClientID: contextScope.ClientID}
	ctx, cancel := context.WithCancel(contextmode.WithBinding(context.Background(), contextmode.Binding{Scope: contextScope, SearchTool: contextSearchTool}))
	cancel()
	// The fake conversation has no transcript, so cancellation only matters
	// once a result has to be stored.
	in := contextInput("first")
	if _, _, err := deps.executor.prepare(ctx, in, turn, router.Decision{Provider: "openai", ModelID: "first"}, deps.models[0], "att"); err != nil {
		t.Fatalf("nothing to store: %v", err)
	}
	db := contextDB(t)
	stored, err := conversation.New(db).Start(context.Background(), contextScope.ClientID, in.Request)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := deps.executor.prepare(ctx, in, stored, router.Decision{Provider: "openai", ModelID: "first"}, deps.models[0], "att"); err != context.Canceled {
		t.Fatalf("err = %v, want cancellation", err)
	}
}
