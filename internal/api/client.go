package api

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/storm-software/mindctl/internal/inference"
)

// compacting starts the message with which Claude Code asks for a summary of
// the conversation so far.
const compacting = "CRITICAL: Respond with TEXT ONLY. Do NOT call any tools."

// requestClient reads which conversation of which program a request belongs
// to, from what the program says about itself.
func requestClient(r *http.Request, request inference.Request, metadataUserID string) inference.Client {
	client := inference.Client{Session: clientSessionID(r, metadataUserID)}
	agent := strings.ToLower(r.UserAgent())
	codex := codexTurn(r)
	switch {
	case strings.HasPrefix(agent, "claude-cli/") || r.Header.Get("X-Claude-Code-Session-Id") != "":
		client.App = "claude"
		client.Agent = normalizeClientSessionID(r.Header.Get("X-Claude-Code-Agent-Id"))
		client.Side = client.Agent == "" && claudeSideRequest(request)
	case codex.ThreadID != "" || strings.HasPrefix(strings.ToLower(r.Header.Get("Originator")), "codex"):
		client.App = "codex"
		if thread := normalizeClientSessionID(cmp.Or(r.Header.Get("Thread-Id"), codex.ThreadID)); thread != client.Session {
			client.Agent = thread
		}
		client.Side = codex.RequestKind != "" && codex.RequestKind != "turn"
	case strings.Contains(agent, "cursor"):
		client.App = "cursor"
	}
	return client
}

type codexTurnMetadata struct {
	ThreadID    string `json:"thread_id"`
	RequestKind string `json:"request_kind"`
}

func codexTurn(r *http.Request) codexTurnMetadata {
	var turn codexTurnMetadata
	_ = json.Unmarshal([]byte(r.Header.Get("X-Codex-Turn-Metadata")), &turn)
	return turn
}

// claudeSideRequest reports whether Claude Code asks on its own behalf, for a
// title, a web search or a summary. Its conversation always has its tools.
func claudeSideRequest(request inference.Request) bool {
	if !slices.ContainsFunc(request.Tools, func(tool inference.Tool) bool { return tool.Name != "web_search" }) {
		return true
	}
	if len(request.Input) == 0 {
		return false
	}
	last := request.Input[len(request.Input)-1]
	return last.Role == "user" && strings.HasPrefix(strings.TrimSpace(last.Text), compacting)
}
