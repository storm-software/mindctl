package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/storm-software/mindctl/internal/contextmode"
	"github.com/storm-software/mindctl/internal/storage"
)

const (
	// ContextTokenHeader carries the bridge token on context operations.
	ContextTokenHeader = "X-Mindctl-Context"
	// ContextSearchTool is the bridge's retrieval tool. Clients prefix the name.
	ContextSearchTool   = "ctx_search"
	contextMarkerPrefix = "[mindctl-context:"
)

var contextMarkerPattern = regexp.MustCompile(` ?\[mindctl-context:([A-Z2-7]{26})\]`)

// ContextMarker is the text a bridge appends to its retrieval tool's
// description, so every model request that offers the tool also names the
// bridge. It needs no JSON escaping.
func ContextMarker(token string) string { return " " + contextMarkerPrefix + token + "]" }

var errContextUnbound = errors.New("context bridge is not bound")

// NewContextHandler serves the bridge operations. It must run behind gateway
// authentication on a route with an {operation} path value.
func NewContextHandler(store *contextmode.Store, leases *contextmode.Leases, maxBodyBytes int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result, err := contextOperation(store, leases, maxBodyBytes, w, r)
		if err != nil {
			writeContextError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

// ContextSnippet is one cited piece of a stored tool result.
type ContextSnippet struct {
	Source    string `json:"source"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Text      string `json:"text"`
}

// ContextPage is the search response.
type ContextPage struct {
	Snippets   []ContextSnippet `json:"snippets"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// ContextQuery is the search request.
type ContextQuery struct {
	Source    string   `json:"source,omitempty"`
	Queries   []string `json:"queries,omitempty"`
	StartLine int      `json:"start_line,omitempty"`
	EndLine   int      `json:"end_line,omitempty"`
	Cursor    string   `json:"cursor,omitempty"`
}

// ContextStats is the stats response.
type ContextStats struct {
	Sources     int64 `json:"sources"`
	StoredBytes int64 `json:"stored_bytes"`
}

func contextOperation(store *contextmode.Store, leases *contextmode.Leases, maxBodyBytes int64, w http.ResponseWriter, r *http.Request) (any, error) {
	clientID, ok := ClientID(r.Context())
	if !ok {
		return nil, ErrUnauthorized
	}
	decode := func(into any) error {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				return ErrBodyTooLarge
			}
			return ErrInvalidRequest
		}
		return nil
	}
	token, ctx, done := r.Header.Get(ContextTokenHeader), r.Context(), map[string]bool{"ok": true}
	switch r.PathValue("operation") {
	case "bind":
		var body struct {
			Workspace string `json:"workspace"`
		}
		if err := decode(&body); err != nil {
			return nil, err
		}
		// Bridges stop storing results locally too when their client is opted out.
		return map[string]bool{"ok": true, "enabled": store.Enabled(clientID)}, leases.Bind(clientID, token, body.Workspace)
	case "release":
		leases.Release(clientID, token)
		return done, nil
	}

	scope, ok := leases.Scope(clientID, token)
	if !ok {
		return nil, errContextUnbound
	}
	switch r.PathValue("operation") {
	case "index":
		var body struct {
			Text string `json:"text"`
		}
		if err := decode(&body); err != nil {
			return nil, err
		}
		handle, err := store.Put(ctx, scope, contextmode.Source{Text: body.Text})
		return map[string]string{"source": handle}, err
	case "search":
		var body ContextQuery
		if err := decode(&body); err != nil {
			return nil, err
		}
		page, err := store.Search(ctx, scope, contextmode.Query{
			Handle: body.Source, Queries: body.Queries, StartLine: body.StartLine, EndLine: body.EndLine, Cursor: body.Cursor,
		})
		result := ContextPage{Snippets: make([]ContextSnippet, len(page.Snippets)), NextCursor: page.Next}
		for i, snippet := range page.Snippets {
			result.Snippets[i] = ContextSnippet{Source: snippet.Handle, StartLine: snippet.StartLine, EndLine: snippet.EndLine, Text: snippet.Text}
		}
		return result, err
	case "stats":
		sources, stored, err := store.Stats(ctx, scope)
		return ContextStats{Sources: sources, StoredBytes: stored}, err
	case "purge":
		var body struct {
			Source string `json:"source"`
			Scope  string `json:"scope"`
		}
		if err := decode(&body); err != nil {
			return nil, err
		}
		switch {
		case body.Source != "" && body.Scope == "":
			return done, store.Purge(ctx, scope, body.Source)
		case body.Source == "" && body.Scope == "session":
			return done, store.Purge(ctx, scope, "")
		case body.Source == "" && body.Scope == "workspace":
			return done, store.PurgeWorkspace(ctx, scope)
		}
		return nil, contextmode.ErrInvalid
	}
	return nil, errContextOperation
}

var errContextOperation = errors.New("unknown context operation")

// writeContextError reports unknown, expired and foreign sources identically.
func writeContextError(w http.ResponseWriter, err error) {
	for _, known := range []struct {
		err           error
		status        int
		code, message string
	}{
		{errContextUnbound, http.StatusForbidden, "context_not_bound", "the context bridge is not bound"},
		{errContextOperation, http.StatusNotFound, "not_found", "unknown context operation"},
		{storage.ErrNotFound, http.StatusNotFound, "context_source_not_found", "context source not found or expired"},
		{storage.ErrContextQuota, http.StatusRequestEntityTooLarge, "context_quota_exceeded", "stored context is full; purge sources first"},
		{contextmode.ErrTooLarge, http.StatusRequestEntityTooLarge, "context_source_too_large", "context source is too large"},
		{contextmode.ErrDisabled, http.StatusForbidden, "context_disabled", "context manager is disabled for this client"},
		{contextmode.ErrTooManyLeases, http.StatusTooManyRequests, "context_too_many_bridges", "too many live context bridges"},
		{contextmode.ErrCursor, http.StatusBadRequest, "context_cursor_invalid", "the cursor is no longer valid; search again without it"},
		{contextmode.ErrInvalid, http.StatusBadRequest, "invalid_context_request", "invalid context request"},
	} {
		if errors.Is(err, known.err) {
			writeJSON(w, known.status, ErrorBody{Error: ErrorDetail{Message: known.message, Type: "invalid_request_error", Code: known.code}})
			return
		}
	}
	WriteError(w, err)
}

// BindContext removes bridge tokens from a request body before anything can
// log or forward it, and attaches the binding when the request offers the
// retrieval tool of exactly one live bridge. It must run after authentication.
func BindContext(next http.Handler, leases *contextmode.Leases, maxBodyBytes int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType := r.Header.Get("Content-Type")
		if r.Method != http.MethodPost || r.Body == nil || contentType != "" && !strings.Contains(contentType, "json") {
			next.ServeHTTP(w, r)
			return
		}
		original := r.Body
		body, err := io.ReadAll(io.LimitReader(original, maxBodyBytes+1))
		complete := err == nil && int64(len(body)) <= maxBodyBytes
		if !complete || !bytes.Contains(body, []byte(contextMarkerPrefix)) {
			// The handler sees the same bytes and reports oversized or broken bodies.
			r.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(body), original), original}
			next.ServeHTTP(w, r)
			return
		}

		clientID, _ := ClientID(r.Context())
		// Only the tool definition proves which bridge the agent runs. A token
		// quoted anywhere else could have been planted in the transcript.
		advertised := map[string]contextmode.Binding{}
		var request struct {
			Tools any             `json:"tools"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(body, &request) == nil {
			contextTools(request.Tools, advertised)
			var input []contextInput
			if json.Unmarshal(request.Input, &input) == nil {
				for _, item := range input {
					item.contextTools(advertised)
				}
			}
		}
		body = contextMarkerPattern.ReplaceAllFunc(body, func(marker []byte) []byte {
			token := string(contextMarkerPattern.FindSubmatch(marker)[1])
			if _, live := leases.Scope(clientID, token); live {
				return nil
			}
			if _, offered := advertised[token]; offered {
				return nil
			}
			return marker
		})
		// A resumed session still lists the bridge it used before.
		var bindings []contextmode.Binding
		for token, binding := range advertised {
			if scope, live := leases.Scope(clientID, token); live {
				binding.Scope = scope
				bindings = append(bindings, binding)
			}
		}
		if len(bindings) == 1 {
			r = r.WithContext(contextmode.WithBinding(r.Context(), bindings[0]))
		}
		_ = original.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		if r.Header.Get("Content-Length") != "" {
			r.Header.Set("Content-Length", strconv.Itoa(len(body)))
		}
		next.ServeHTTP(w, r)
	})
}

// contextTools collects the bridge token and visible name of every retrieval
// tool in a tools array: flat (Responses, Messages), nested under function
// (Chat Completions) or inside a Codex namespace.
func contextTools(value any, found map[string]contextmode.Binding) {
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			contextTools(item, found)
		}
	case map[string]any:
		name, _ := value["name"].(string)
		description, _ := value["description"].(string)
		if name == ContextSearchTool || strings.HasSuffix(name, "__"+ContextSearchTool) {
			if match := contextMarkerPattern.FindStringSubmatch(description); match != nil {
				found[match[1]] = contextmode.Binding{SearchTool: name}
			}
			return
		}
		contextTools(value["tools"], found)
		contextTools(value["function"], found)
	}
}

// deferredContextTools matches the bridge in the list of tools that Codex keeps
// out of the request. The model calls them from an exec script. The text after
// the name is what the bridge returned as its instructions.
var deferredContextTools = regexp.MustCompile(`(?m)^- (mcp__\w+): .*\[mindctl-context:([A-Z2-7]{26})\]`)

// contextInput is the part of a Responses input item that can offer tools.
type contextInput struct {
	Type    string          `json:"type"`
	Role    string          `json:"role"`
	Tools   any             `json:"tools"`
	Content json.RawMessage `json:"content"`
}

func (item contextInput) contextTools(found map[string]contextmode.Binding) {
	if item.Type == "additional_tools" {
		contextTools(item.Tools, found)
		return
	}
	// Codex writes developer messages itself, and this list is a part of its
	// own. Text from files and tools arrives in other roles.
	var parts []struct {
		Text string `json:"text"`
	}
	if item.Type != "message" || item.Role != "developer" || json.Unmarshal(item.Content, &parts) != nil {
		return
	}
	for _, part := range parts {
		if !strings.HasPrefix(part.Text, "<tools>\n") {
			continue
		}
		for _, match := range deferredContextTools.FindAllStringSubmatch(part.Text, -1) {
			found[match[2]] = contextmode.Binding{SearchTool: match[1] + "__" + ContextSearchTool, Scripted: true}
		}
	}
}
