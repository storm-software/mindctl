package domain

import "testing"

func TestUnlisted(t *testing.T) {
	models := []Model{
		{ID: "claude-haiku-4-5", Provider: "anthropic", Tier: T1, Available: true},
		{ID: "claude-opus-4-8", Provider: "anthropic", Tier: T5, Available: true},
		{ID: "gpt-5.3-codex", Provider: "openai", Tier: T4, Available: true},
	}
	got, ok := Unlisted(models, "claude-opus-4-9", "")
	if !ok || got.Provider != "anthropic" || got.Tier != T5 || got.UpstreamID != "claude-opus-4-9" || !got.ExplicitOnly {
		t.Fatalf("opus: %+v %v", got, ok)
	}
	if got, ok := Unlisted(models, "gpt-5.5-codex", ""); !ok || got.Provider != "openai" {
		t.Fatalf("codex: %+v %v", got, ok)
	}
	if _, ok := Unlisted(models, "gemini-3-pro", ""); ok {
		t.Fatal("gemini has no configured provider model")
	}
	if _, ok := Unlisted(models, "mystery", ""); ok {
		t.Fatal("uninferable name")
	}
	if got := WithUnlisted(models, "claude-opus-4-8", ""); len(got) != len(models) {
		t.Fatal("configured model must not be duplicated")
	}
}
