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
	mu        sync.Mutex
	providers map[string]cachedModels
}

type cachedModels struct {
	at  time.Time
	ids []string
}

// cached returns provider's model IDs, calling fetch at most once per
// upstreamModelsTTL. An empty answer is not cached, so the next call retries.
// ponytail: one lock serializes all fetches; per-provider locks if listing
// latency with many providers matters.
func (f *Forwarder) cached(provider string, fetch func() []string) []string {
	f.cache.mu.Lock()
	defer f.cache.mu.Unlock()
	if hit, ok := f.cache.providers[provider]; ok && time.Since(hit.at) < upstreamModelsTTL {
		return hit.ids
	}
	ids := fetch()
	if len(ids) > 0 {
		if f.cache.providers == nil {
			f.cache.providers = map[string]cachedModels{}
		}
		f.cache.providers[provider] = cachedModels{at: time.Now(), ids: ids}
	}
	return ids
}

// UpstreamModels lists the models each catalog provider's accounts offer.
// A provider that fails to answer is skipped, so the result is best effort
// and never blocks the configured catalog.
func (f *Forwarder) UpstreamModels(ctx context.Context) []UpstreamModel {
	if f == nil || f.Selector == nil {
		return nil
	}
	var entries []UpstreamModel
	seen := map[string]bool{}
	for _, model := range f.models() {
		if seen[model.Provider] {
			continue
		}
		seen[model.Provider] = true
		ids := f.cached(model.Provider, func() []string {
			selection, err := f.Selector.Select(ctx, accounts.SelectRequest{ModelID: model.ID, Provider: model.Provider})
			if err != nil {
				return nil
			}
			return f.listAccountModels(ctx, selection)
		})
		for _, id := range ids {
			entries = append(entries, UpstreamModel{ID: id, Provider: model.Provider})
		}
	}
	return entries
}

// ClaudeModels lists the models a Claude OAuth token can use, for the
// claude_oauth_passthrough provider that has no pooled account.
func (f *Forwarder) ClaudeModels(ctx context.Context, baseURL, token string) []UpstreamModel {
	if f == nil || baseURL == "" || token == "" {
		return nil
	}
	ids := f.cached("anthropic", func() []string {
		return f.listAccountModels(ctx, accounts.Selection{
			Account: accounts.Account{Provider: "anthropic", BaseURL: baseURL, Kind: accounts.KindOAuth},
			Secret:  accounts.Secret{AccessToken: token},
		})
	})
	entries := make([]UpstreamModel, 0, len(ids))
	for _, id := range ids {
		entries = append(entries, UpstreamModel{ID: id, Provider: "anthropic"})
	}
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
	case protocol == "anthropic":
		path = "/v1/models?limit=1000"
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
