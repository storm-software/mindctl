package domain

import "strings"

// InferProvider guesses the provider that serves a model name missing from
// the catalog. It returns "" when the name gives no hint.
func InferProvider(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if slash := strings.IndexByte(id, '/'); slash >= 0 {
		id = id[slash+1:]
	}
	switch {
	case strings.HasPrefix(id, "claude"):
		return "anthropic"
	case strings.HasPrefix(id, "gemini"), strings.HasPrefix(id, "gemma"):
		return "gemini"
	case strings.HasPrefix(id, "deepseek"):
		return "deepseek"
	case strings.HasPrefix(id, "llama"):
		return "meta"
	case strings.HasPrefix(id, "gpt"), strings.HasPrefix(id, "codex"), strings.HasPrefix(id, "chatgpt"),
		len(id) > 1 && id[0] == 'o' && id[1] >= '0' && id[1] <= '9':
		return "openai"
	}
	return ""
}

// Unlisted builds a catalog entry for id, a model the harness offers that is
// not configured. It borrows tier, limits, pricing, and capabilities from the
// configured model of the same provider whose ID shares the longest prefix
// with id, so claude-opus-x inherits from claude-opus-y. provider overrides
// inference. ok is false when no configured model shares the provider.
func Unlisted(models []Model, id, provider string) (Model, bool) {
	if provider == "" {
		provider = InferProvider(id)
	}
	if provider == "" || strings.TrimSpace(id) == "" {
		return Model{}, false
	}
	best, bestShared, found := Model{}, -1, false
	for _, model := range models {
		if model.Provider != provider || !model.Available {
			continue
		}
		shared := commonPrefix(model.ID, id)
		if shared > bestShared || (shared == bestShared && model.Tier > best.Tier) {
			best, bestShared, found = model, shared, true
		}
	}
	if !found {
		return Model{}, false
	}
	best.ID, best.UpstreamID, best.ExplicitOnly, best.PriceBorrowed = id, id, true, true
	return best, true
}

// WithUnlisted returns models plus an Unlisted entry for id when id is not
// already configured for provider ("" matches any provider).
func WithUnlisted(models []Model, id, provider string) []Model {
	for _, model := range models {
		if model.ID == id && (provider == "" || model.Provider == provider) {
			return models
		}
	}
	extra, ok := Unlisted(models, id, provider)
	if !ok {
		return models
	}
	return append(append(make([]Model, 0, len(models)+1), models...), extra)
}

func commonPrefix(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}
