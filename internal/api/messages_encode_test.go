package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/compression"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/provider"
	"github.com/storm-software/mindctl/internal/router"
)

func TestMessageFromResult(t *testing.T) {
	for _, test := range []struct {
		name, provider, stop string
		result               inference.Result
		wantBlocks           int
		wantError            bool
	}{
		{name: "portable text", provider: "openai", stop: "end_turn", wantBlocks: 1, result: inference.Result{ID: "msg_1", Model: "gpt-test", Status: "completed", Output: []inference.Item{{Type: "message", Text: "hi"}}}},
		{name: "portable tool", provider: "gemini", stop: "tool_use", wantBlocks: 2, result: inference.Result{Model: "gemini-test", Output: []inference.Item{{Type: "message", Text: "looking"}, {Type: "function_call", CallID: "call_1", Name: "search", Arguments: []byte(`{"q":"hi"}`)}}}},
		{name: "native signature", provider: "anthropic", stop: "end_turn", wantBlocks: 2, result: inference.Result{Model: "claude-test", Status: "completed", Output: []inference.Item{{Type: "message", Text: "hi", ProviderData: []byte(`{"anthropic_content_block":{"type":"text","text":"hi"},"anthropic_prefix":[{"type":"thinking","thinking":"secret","signature":"signed"}]}`)}}}},
		{name: "omitted thinking retains empty text", provider: "anthropic", stop: "end_turn", wantBlocks: 2, result: inference.Result{Model: "claude-test", Status: "completed", Output: []inference.Item{{Type: "message", Text: "hi", ProviderData: []byte(`{"anthropic_content_block":{"type":"text","text":"hi"},"anthropic_prefix":[{"type":"thinking","thinking":"","signature":"signed"}]}`)}}}},
		{name: "native block is not portable", provider: "openai", stop: "end_turn", wantBlocks: 1, result: inference.Result{Status: "completed", Output: []inference.Item{{Type: "message", Text: "hi", ProviderData: []byte(`{"anthropic_prefix":[{"type":"thinking","signature":"signed"}]}`)}}}},
		{name: "server tool blocks relay verbatim", provider: "anthropic", stop: "end_turn", wantBlocks: 4, result: inference.Result{Model: "claude-test", Status: "completed", Output: []inference.Item{{Type: "message", Text: "found", ProviderData: []byte(`{"anthropic_prefix":[{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_regex","input":{"pattern":"x"}},{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"tool_search_tool_search_result","tool_references":[]}}],"anthropic_content_block":{"type":"text","text":"found","citations":null},"anthropic_suffix":[{"type":"redacted_thinking","data":"opaque"}]}`)}}}},
		{name: "untyped native output", provider: "anthropic", result: inference.Result{Output: []inference.Item{{Type: "message", Text: "hi", ProviderData: []byte(`{"anthropic_prefix":[{"id":"x"}],"anthropic_content_block":{"type":"text","text":"hi"}}`)}}}, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := messageFromResult(test.result, test.provider)
			if (err != nil) != test.wantError {
				t.Fatalf("err=%v", err)
			}
			if test.wantError {
				return
			}
			if body.StopReason != test.stop || len(body.Content) != test.wantBlocks {
				t.Fatalf("body=%+v", body)
			}
			if test.name == "server tool blocks relay verbatim" {
				encoded, _ := json.Marshal(body.Content)
				want := `[{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_regex","input":{"pattern":"x"}},{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"tool_search_tool_search_result","tool_references":[]}},{"type":"text","text":"found","citations":null},{"type":"redacted_thinking","data":"opaque"}]`
				if string(encoded) != want {
					t.Fatalf("content=%s", encoded)
				}
			}
			if test.name == "omitted thinking retains empty text" {
				encoded, _ := json.Marshal(body)
				if !strings.Contains(string(encoded), `"thinking":""`) {
					t.Fatalf("missing empty signed thinking: %s", encoded)
				}
			}
		})
	}
}

func TestMessageFromResultReportsCacheUsage(t *testing.T) {
	usage := inference.Usage{InputTokens: 100, CachedInputTokens: 30, CacheWriteInputTokens: 20, CacheWrite1hInputTokens: 15, OutputTokens: 7, Known: true}
	for _, test := range []struct {
		provider string
		usage    inference.Usage
		want     string
	}{
		{"anthropic", usage, `{"input_tokens":100,"output_tokens":7,"cache_creation_input_tokens":20,"cache_read_input_tokens":30,"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":15}}`},
		{"openai", usage, `{"input_tokens":50,"output_tokens":7,"cache_creation_input_tokens":20,"cache_read_input_tokens":30}`},
		{"gemini", inference.Usage{InputTokens: 100, OutputTokens: 7, Known: true}, `{"input_tokens":100,"output_tokens":7}`},
	} {
		body, err := messageFromResult(inference.Result{Status: "completed", Usage: test.usage}, test.provider)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(body.Usage)
		if string(encoded) != test.want {
			t.Errorf("provider=%s usage=%s, want %s", test.provider, encoded, test.want)
		}
	}
	body, err := messageFromResult(inference.Result{Status: "completed"}, "anthropic")
	if err != nil || body.Usage != nil {
		t.Fatalf("unknown usage=%+v err=%v", body.Usage, err)
	}
}

func TestWriteMessagesError(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want int
	}{
		{name: "invalid", err: ErrInvalidRequest, want: http.StatusBadRequest},
		{name: "auth", err: ErrUnauthorized, want: http.StatusUnauthorized},
		{name: "no model", err: &router.NoEligibleModelError{}, want: http.StatusBadRequest},
		{name: "rate", err: &provider.Error{Kind: provider.ErrorRateLimit, Err: errors.New("private oauth")}, want: http.StatusTooManyRequests},
		{name: "server", err: &provider.Error{Kind: provider.ErrorRetryable, Err: errors.New("private oauth")}, want: http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			writeMessagesError(response, test.err)
			var body struct {
				Type  string `json:"type"`
				Error struct {
					Type, Message string
				} `json:"error"`
			}
			if json.Unmarshal(response.Body.Bytes(), &body) != nil || response.Code != test.want || body.Type != "error" || body.Error.Type == "" || strings.Contains(response.Body.String(), "private") {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}

func TestCompressionUnavailableResponseFormats(t *testing.T) {
	for _, test := range []struct {
		name  string
		write func(http.ResponseWriter, error)
		body  string
	}{
		{name: "responses", write: WriteError, body: `"code":"compression_unavailable"`},
		{name: "messages", write: WriteMessagesError, body: `"code":"compression_unavailable"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			test.write(response, errors.Join(compression.ErrUnavailable, errors.New("private secret")))
			if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), test.body) {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if !strings.Contains(response.Body.String(), "compression.enabled: false") || strings.Contains(response.Body.String(), "private secret") {
				t.Fatalf("unsafe compression error body: %s", response.Body.String())
			}
		})
	}
}
