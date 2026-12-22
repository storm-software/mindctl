package forward

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/storm-software/mindctl/internal/accounts"
)

// upstreamModelsTTL bounds how often GET /v1/models reaches upstream accounts.
const upstreamModelsTTL = 10 * time.Minute

// UpstreamModel is one model an upstream account offers.
type UpstreamModel struct {
	ID, Provider string
}

type modelCache struct {
	mu      sync.Mutex
	at      time.Time
	entries []UpstreamModel
}

// UpstreamModels lists the models each catalog provider's accounts offer,
// cached for upstreamModelsTTL. A provider that fails to answer is skipped, so
// the result is best effort and never blocks the configured catalog.
func (f *Forwarder) UpstreamModels(ctx context.Context) []UpstreamModel {
	if f == nil || f.Selector == nil {
		return nil
	}
	f.cache.mu.Lock()
	defer f.cache.mu.Unlock()
	if !f.cache.at.IsZero() && time.Since(f.cache.at) < upstreamModelsTTL {
		return f.cache.entries
	}
	// ponytail: providers are queried one after another under the lock; fan
	// out if listing latency with many providers matters.
	var entries []UpstreamModel
	seen := map[string]bool{}
	for _, model := range f.models() {
		if seen[model.Provider] {
			continue
		}
		seen[model.Provider] = true
		selection, err := f.Selector.Select(ctx, accounts.SelectRequest{ModelID: model.ID, Provider: model.Provider})
		if err != nil {
			continue
		}
		for _, id := range f.listAccountModels(ctx, selection) {
			entries = append(entries, UpstreamModel{ID: id, Provider: model.Provider})
		}
	}
	f.cache.at, f.cache.entries = time.Now(), entries
	return entries
}

func (f *Forwarder) listAccountModels(ctx context.Context, selection accounts.Selection) []string {
	protocol := accounts.ProtocolFamily(selection.Account.Protocol)
	if protocol == "" {
		protocol = accounts.ProtocolFamily(nativeProtocol(selection.Account.Provider))
	}
	path := "/v1/models"
	switch {
	case strings.Contains(selection.Account.BaseURL, "/backend-api/codex"):
		path = "/models?client_version=1.0.0"
	case protocol == "gemini":
		path = "/v1beta/models"
	}
	timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	header := http.Header{"Accept": {"application/json"}}
	result, err := f.once(timeout, selection, Call{Method: http.MethodGet, Path: path, Header: header}, nil)
	if err != nil || result.Status != http.StatusOK {
		return nil
	}
	return parseModelIDs(result.Body)
}

// parseModelIDs reads OpenAI/Anthropic {"data":[{"id"}]}, Codex
// {"models":[{"slug"}]}, and Gemini {"models":[{"name":"models/x"}]} lists.
func parseModelIDs(body []byte) []string {
	type entry struct {
		ID, Slug, Name string
	}
	var decoded struct {
		Data, Models []entry
	}
	if json.Unmarshal(body, &decoded) != nil {
		return nil
	}
	ids := []string{}
	for _, item := range append(decoded.Data, decoded.Models...) {
		id := item.ID
		if id == "" {
			id = item.Slug
		}
		if id == "" {
			id = strings.TrimPrefix(item.Name, "models/")
		}
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
