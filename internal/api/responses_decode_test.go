package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/upstreamauth"
)

func TestDecodeResponseRequest(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{
      "model":"mindctl-auto","instructions":"be concise","input":"hello","stream":false
    }`))
	got, controls, err := DecodeResponseRequest(httptest.NewRecorder(), req, 1<<20)
	if err != nil || got.Model != "mindctl-auto" || len(got.Input) != 1 || got.Input[0].Text != "hello" || controls.AllowEscalation != nil {
		t.Fatalf("request=%+v controls=%+v err=%v", got, controls, err)
	}
}

func TestDecodeResponseRequestPreservesPortableItems(t *testing.T) {
	got, controls, err := decode(t, `{
  "model":"mindctl-auto",
  "previous_response_id":"resp_prior_1",
  "input":[
    {"type":"message","role":"user","content":[
      {"type":"input_text","text":"look"},
      {"type":"input_image","image_url":"https://example.test/image.png"}
    ]},
    {"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"q\":\"mindctl\"}"},
    {"type":"function_call_output","call_id":"call_1","output":"{\"result\":true}"}
  ],
  "tools":[{"type":"function","name":"lookup","description":"find","parameters":{"type":"object"}}],
  "text":{"format":{"type":"json_schema","name":"answer","schema":{"type":"object"},"strict":true}},
  "max_output_tokens":123
}`, 1<<20)
	if err != nil || len(got.Input) != 3 || got.Input[1].CallID != "call_1" || len(got.Input[0].Content) != 2 || got.Input[0].Content[0].Type != "input_text" || got.Input[0].Content[1].Type != "input_image" || got.Tools[0].Name != "lookup" || got.TextFormat == nil || got.TextFormat.Name != "answer" || got.MaxOutputTokens != 123 {
		t.Fatalf("request=%+v controls=%+v err=%v", got, controls, err)
	}
	if got.PreviousResponseID != "resp_prior_1" {
		t.Fatalf("previous response ID = %q", got.PreviousResponseID)
	}
}

func TestDecodeResponseRequestPreservesCodexReasoningContinuation(t *testing.T) {
	got, _, err := decode(t, `{
	  "model":"mindctl-auto",
	  "input":[{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"safe summary"}],"encrypted_content":"opaque-openai-state"}]
	}`, 1<<20)
	if err != nil || len(got.Input) != 1 || got.Input[0].Type != "reasoning" || got.Input[0].ID != "rs_1" ||
		string(got.Input[0].Summary) != `[{"type":"summary_text","text":"safe summary"}]` ||
		string(got.Input[0].EncryptedContent) != `"opaque-openai-state"` || got.Input[0].ContinuationProvider != "openai" {
		t.Fatalf("request=%+v err=%v", got, err)
	}
}

func TestDecodeResponseRequestPreservesCodexAgentMessage(t *testing.T) {
	for _, test := range []struct {
		content          string
		typeName, text   string
		encryptedContent string
	}{
		{content: `[{"type":"input_text","text":"subagent result"}]`, typeName: "input_text", text: "subagent result"},
		{content: `[{"type":"encrypted_content","encrypted_content":"opaque-agent-message"}]`, typeName: "encrypted_content", encryptedContent: "opaque-agent-message"},
	} {
		body := `{"model":"mindctl-auto","input":[{"id":"amsg_1","type":"agent_message","author":"/root/research","recipient":"/root","content":` + test.content + `}]}`
		got, _, err := decode(t, body, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Input) != 1 {
			t.Fatalf("agent message was not preserved: %+v", got.Input)
		}
		item := got.Input[0]
		if item.Type != "agent_message" || item.ID != "amsg_1" || item.Author != "/root/research" ||
			item.Recipient != "/root" || item.ContinuationProvider != "openai" || len(item.Content) != 1 ||
			item.Content[0].Type != test.typeName || item.Content[0].Text != test.text ||
			item.Content[0].EncryptedContent != test.encryptedContent {
			t.Fatalf("agent message fields were lost: %+v", item)
		}
	}
}

func TestDecodeResponseRequestPreservesCodexComputerCallOutput(t *testing.T) {
	got, _, err := decode(t, `{
  "model":"mindctl-auto",
  "input":[{"type":"computer_call_output","call_id":"call_computer","output":""}]
}`, 1<<20)
	if err != nil || len(got.Input) != 1 || got.Input[0].Type != "computer_call_output" || got.Input[0].CallID != "call_computer" || string(got.Input[0].Output) != `""` {
		t.Fatalf("request=%+v err=%v", got, err)
	}
}

func TestDecodeResponseRequestAcceptsCodexFunctionCallOutputStatus(t *testing.T) {
	got, _, err := decode(t, `{
  "model":"mindctl-auto",
  "input":[{"type":"function_call_output","call_id":"call_spawn","output":"done","status":"completed"}]
}`, 1<<20)
	if err != nil || len(got.Input) != 1 || got.Input[0].Type != "function_call_output" ||
		got.Input[0].CallID != "call_spawn" || string(got.Input[0].Output) != `"done"` {
		t.Fatalf("request=%+v err=%v", got, err)
	}
}

func TestDecodeResponseRequestPreservesCodexWebSearchTool(t *testing.T) {
	got, _, err := decode(t, `{
  "model":"mindctl-auto",
  "input":[{"id":"msg_1","type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}],
  "tools":[{"type":"web_search","external_web_access":true}]
}`, 1<<20)
	if err != nil || len(got.Tools) != 1 || got.Tools[0].Type != "web_search" || got.Tools[0].ExternalWebAccess == nil || !*got.Tools[0].ExternalWebAccess {
		t.Fatalf("request=%+v err=%v", got, err)
	}
}

func TestDecodeResponseRequestIgnoresEmptyCodexAdditionalTools(t *testing.T) {
	got, _, err := decode(t, `{
  "model":"mindctl-auto",
  "input":[
    {"type":"additional_tools","role":"developer","tools":[]},
    {"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}
  ]
}`, 1<<20)
	if err != nil || len(got.Input) != 1 || got.Input[0].Type != "message" || got.Input[0].Text != "hello" {
		t.Fatalf("request=%+v err=%v", got, err)
	}
}

func TestDecodeRejectsUnknownMalformedAndOversizedBodies(t *testing.T) {
	for _, body := range []string{`{"model":"mindctl-auto","wat":1}`, `{`, ``} {
		_, _, err := decode(t, body, 1<<20)
		if err == nil {
			t.Fatalf("body %q unexpectedly passed", body)
		}
	}
	_, _, err := decode(t, `{"model":"mindctl-auto","input":"0123456789"}`, 8)
	if !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("err=%v", err)
	}
}

func TestDecodeRejectsUnknownNestedFieldsAndMultipleDocuments(t *testing.T) {
	for _, body := range []string{
		`{"model":"mindctl-auto","input":[{"type":"message","role":"user","content":"hello","wat":1}]}`,
		`{"model":"mindctl-auto","input":"hello"} {}`,
		`{"model":"mindctl-auto","input":"hello","previous_response_id":"not-a-response-id"}`,
		`{"model":"mindctl-auto","input":"hello","store":true}`,
		`{"model":"mindctl-auto","input":"hello","tool_choice":"required"}`,
		`{"model":"mindctl-auto","input":"hello","text":{"verbosity":"loud"}}`,
	} {
		_, _, err := decode(t, body, 1<<20)
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("body %q err=%v", body, err)
		}
	}
}

func TestDecodeRejectsJSONSchemaFormatWithoutObjectSchema(t *testing.T) {
	for _, body := range []string{
		`{"model":"mindctl-auto","input":"hello","text":{"format":{"type":"json_schema","name":"answer"}}}`,
		`{"model":"mindctl-auto","input":"hello","text":{"format":{"type":"json_schema","name":"answer","schema":null}}}`,
		`{"model":"mindctl-auto","input":"hello","text":{"format":{"type":"json_schema","name":"answer","schema":[]}}}`,
	} {
		_, _, err := decode(t, body, 1<<20)
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("body %q err=%v", body, err)
		}
	}
}

func TestAuthenticateUsesConstantTimeTokenMatch(t *testing.T) {
	called := false
	h := Authenticate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }), "Authorization", StaticTokens{{ID: "client-a", Value: "client-a"}})
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	req.Header.Set("Authorization", "Bearer client-a")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !called {
		t.Fatalf("status=%d called=%v", rr.Code, called)
	}
}

func TestAuthenticateRejectsMissingOrInvalidBearerTokens(t *testing.T) {
	for _, header := range []string{"", "Basic client-a", "Bearer wrong"} {
		called := false
		h := Authenticate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }), "Authorization", StaticTokens{{ID: "client-a", Value: "client-a"}})
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized || called {
			t.Fatalf("header=%q status=%d called=%v", header, rr.Code, called)
		}
	}
}

func TestAuthenticateSupportsDedicatedRawTokenHeader(t *testing.T) {
	gotClient := ""
	h := Authenticate(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		gotClient, _ = ClientID(r.Context())
	}), "X-Mindctl-Token", StaticTokens{{ID: "client-a", Value: "gateway-secret"}})
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	req.Header.Set("X-Mindctl-Token", "gateway-secret")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || gotClient != "client-a" {
		t.Fatalf("status=%d client=%q", rr.Code, gotClient)
	}
}

func TestAuthenticateRejectsDuplicateGatewayHeaders(t *testing.T) {
	called := false
	h := Authenticate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }), "X-Mindctl-Token", StaticTokens{{ID: "client-a", Value: "gateway-secret"}})
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	req.Header.Add("X-Mindctl-Token", "gateway-secret")
	req.Header.Add("X-Mindctl-Token", "gateway-secret")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized || called {
		t.Fatalf("status=%d called=%v", rr.Code, called)
	}
}

func TestCaptureChatGPTOAuthRequiresOneCompleteCredential(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		authorization, account               string
		extraAuthorization, extraAccount, ok bool
	}{
		{"valid", "bearer oauth.jwt", "account-1", false, false, true},
		{"missing token", "", "account-1", false, false, false},
		{"token whitespace", "Bearer oauth token", "account-1", false, false, false},
		{"account whitespace", "Bearer oauth.jwt", " ", false, false, false},
		{"duplicate token", "Bearer first", "account-1", true, false, false},
		{"duplicate account", "Bearer oauth.jwt", "account-1", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got upstreamauth.ChatGPTCredential
			var present bool
			h := CaptureChatGPTOAuth(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, present = upstreamauth.ChatGPT(r.Context())
			}))
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			if tc.authorization != "" {
				req.Header.Add("Authorization", tc.authorization)
			}
			if tc.extraAuthorization {
				req.Header.Add("Authorization", "Bearer second")
			}
			if tc.account != "" {
				req.Header.Add("ChatGPT-Account-Id", tc.account)
			}
			req.Header.Set("Originator", "codex_exec")
			req.Header.Set("User-Agent", "codex_exec/0.156.1")
			if tc.extraAccount {
				req.Header.Add("ChatGPT-Account-Id", "account-2")
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			if present != tc.ok {
				t.Fatalf("present=%v want=%v", present, tc.ok)
			}
			if tc.ok && (got.AccessToken != "oauth.jwt" || got.AccountID != "account-1" || got.Originator != "codex_exec" || got.UserAgent != "codex_exec/0.156.1") {
				t.Fatalf("credential=%+v", got)
			}
		})
	}
}

func TestCaptureClaudeOAuthRequiresOneValidToken(t *testing.T) {
	for _, tc := range []struct {
		name, token string
		duplicate   bool
		want        bool
	}{
		{name: "valid", token: "oauth-token", want: true},
		{name: "missing"},
		{name: "whitespace", token: "oauth token"},
		{name: "surrounding whitespace", token: " oauth-token"},
		{name: "duplicate", token: "first", duplicate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got upstreamauth.ClaudeCredential
			var present bool
			h := CaptureClaudeOAuth(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, present = upstreamauth.Claude(r.Context())
			}))
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			if tc.token != "" {
				req.Header.Add("X-Mindctl-Claude-Token", tc.token)
			}
			if tc.duplicate {
				req.Header.Add("X-Mindctl-Claude-Token", "second")
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			if present != tc.want {
				t.Fatalf("present=%v want=%v", present, tc.want)
			}
			if tc.want && got.AccessToken != tc.token {
				t.Fatalf("credential=%+v", got)
			}
		})
	}
}

func TestDecodeControlsValidatesTierAndEscalationHeaders(t *testing.T) {
	req := validRequest()
	req.Header.Set("X-Mindctl-Min-Tier", "T5")
	req.Header.Set("X-Mindctl-Max-Tier", "T3")
	if _, _, err := DecodeResponseRequest(httptest.NewRecorder(), req, 1<<20); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected invalid bounds, got %v", err)
	}

	req = validRequest()
	req.Header.Set("X-Mindctl-Min-Tier", "T3")
	req.Header.Set("X-Mindctl-Max-Tier", "T5")
	req.Header.Set("X-Mindctl-Allow-Escalation", "true")
	_, controls, err := DecodeResponseRequest(httptest.NewRecorder(), req, 1<<20)
	if err != nil || controls.MinTier == nil || *controls.MinTier != domain.T3 || controls.MaxTier == nil || *controls.MaxTier != domain.T5 || controls.AllowEscalation == nil || !*controls.AllowEscalation {
		t.Fatalf("controls=%+v err=%v", controls, err)
	}
}

func TestWriteErrorDoesNotExposeUnexpectedErrorText(t *testing.T) {
	rr := httptest.NewRecorder()
	WriteError(rr, errors.New("SQLite password=private"))
	if rr.Code != http.StatusInternalServerError || strings.Contains(rr.Body.String(), "private") || !strings.Contains(rr.Body.String(), `"type":"server_error"`) {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func decode(t *testing.T, body string, limit int64) (request inference.Request, controls Controls, err error) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
	return DecodeResponseRequest(httptest.NewRecorder(), req, limit)
}

func validRequest() *http.Request {
	return httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"mindctl-auto","input":"hello"}`))
}

// Codex sends "detail" with every image it attaches; refusing it refused the image.
func TestDecodeResponseRequestKeepsImageDetail(t *testing.T) {
	got, _, err := decode(t, `{"model":"mindctl-auto","input":[{"type":"message","role":"user","content":[
  {"type":"input_image","image_url":"data:image/jpeg;base64,AA==","detail":"high"},
  {"type":"input_image","image_url":"data:image/jpeg;base64,AA=="}
]}]}`, 1<<20)
	if err != nil || len(got.Input) != 1 || len(got.Input[0].Content) != 2 {
		t.Fatalf("request=%+v err=%v", got, err)
	}
	if first, second := got.Input[0].Content[0], got.Input[0].Content[1]; first.ImageDetail != "high" || second.ImageDetail != "" {
		t.Fatalf("content=%+v", got.Input[0].Content)
	}
	if _, _, err := decode(t, `{"model":"mindctl-auto","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"x","detail":"high"}]}]}`, 1<<20); err == nil {
		t.Fatal("detail on a text part was accepted")
	}
}
