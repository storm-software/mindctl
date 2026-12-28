package api

import (
	"net/http/httptest"
	"testing"

	"github.com/storm-software/mindctl/internal/inference"
)

func TestRequestClient(t *testing.T) {
	const session, thread = "0f5e7c1a-3b2d-4e6f-8a9b-1c2d3e4f5a6b", "1f5e7c1a-3b2d-4e6f-8a9b-1c2d3e4f5a6b"
	tools := []inference.Tool{{Name: "Bash"}}
	asks := func(text string) []inference.Item {
		return []inference.Item{{Type: "message", Role: "user", Text: text}}
	}
	for _, test := range []struct {
		name    string
		headers map[string]string
		request inference.Request
		want    inference.Client
	}{
		{"Claude Code", map[string]string{"User-Agent": "claude-cli/2.1.354 (external, cli)", "X-Claude-Code-Session-Id": session},
			inference.Request{Tools: tools, Input: asks("hi")}, inference.Client{App: "claude", Session: session}},
		{"its subagent", map[string]string{"X-Claude-Code-Session-Id": session, "X-Claude-Code-Agent-Id": "a9a76990a3e289f94"},
			inference.Request{Tools: tools, Input: asks("hi")}, inference.Client{App: "claude", Session: session, Agent: "a9a76990a3e289f94"}},
		{"its title", map[string]string{"X-Claude-Code-Session-Id": session},
			inference.Request{Input: asks("hi")}, inference.Client{App: "claude", Session: session, Side: true}},
		{"its web search", map[string]string{"X-Claude-Code-Session-Id": session},
			inference.Request{Tools: []inference.Tool{{Name: "web_search"}}, Input: asks("hi")}, inference.Client{App: "claude", Session: session, Side: true}},
		{"its summary", map[string]string{"X-Claude-Code-Session-Id": session},
			inference.Request{Tools: tools, Input: asks(compacting + "\n\nSummarize")}, inference.Client{App: "claude", Session: session, Side: true}},
		{"Codex", map[string]string{"Originator": "codex_exec", "Session-Id": session, "Thread-Id": session, "X-Codex-Turn-Metadata": `{"request_kind":"turn"}`},
			inference.Request{}, inference.Client{App: "codex", Session: session}},
		{"its subagent", map[string]string{"Originator": "codex_exec", "Session-Id": session, "Thread-Id": thread},
			inference.Request{}, inference.Client{App: "codex", Session: session, Agent: thread}},
		{"its summary", map[string]string{"Session-Id": session, "X-Codex-Turn-Metadata": `{"thread_id":"` + session + `","request_kind":"compaction"}`},
			inference.Request{}, inference.Client{App: "codex", Session: session, Side: true}},
		{"another program", nil, inference.Request{Input: asks("hi")}, inference.Client{}},
	} {
		r := httptest.NewRequest("POST", "/v1/messages", nil)
		for name, value := range test.headers {
			r.Header.Set(name, value)
		}
		if got := requestClient(r, test.request, ""); got != test.want {
			t.Errorf("%s = %+v, want %+v", test.name, got, test.want)
		}
	}
}
