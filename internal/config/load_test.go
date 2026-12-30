package config

import (
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestShippedExampleReachesSecretValidation(t *testing.T) {
	_, err := Load("../../config.example.yaml", func(string) (string, bool) { return "", false })
	if err == nil || !strings.Contains(err.Error(), "MINDCTL_GATEWAY_TOKEN") {
		t.Fatalf("shipped example did not reach runtime secret validation: %v", err)
	}
}

func TestCompressionConfigDefaultsAndValidation(t *testing.T) {
	defaultConfig, err := Read(writeConfig(t, "debug: false\n"))
	if err != nil {
		t.Fatalf("Read default config: %v", err)
	}
	if !defaultConfig.Compression.EnabledValue() || defaultConfig.Compression.ModeValue() != "cache" {
		t.Fatalf("default compression config = %+v", defaultConfig.Compression)
	}

	for _, mode := range []string{"cache", "token"} {
		t.Run(mode, func(t *testing.T) {
			cfg := validConfig()
			cfg.Compression = CompressionConfig{Enabled: new(true), Mode: mode}
			if err := cfg.Validate(testEnv); err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
		})
	}

	if defaultConfig.Compression.Required() || !(CompressionConfig{Enabled: new(true)}).Required() {
		t.Fatal("only an explicit compression.enabled: true makes compression required")
	}
	if (CompressionConfig{Enabled: new(false)}).EnabledValue() {
		t.Fatal("explicit compression.enabled: false was ignored")
	}

	invalid := validConfig()
	invalid.Compression.Mode = "invalid"
	if err := invalid.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "compression mode") {
		t.Fatalf("Validate() error = %v; want invalid compression mode", err)
	}
	if _, err := Read("../../config.example.yaml"); err != nil {
		t.Fatalf("shipped example is not readable: %v", err)
	}
}

func TestRoutingDisabledNeedsNoClassifier(t *testing.T) {
	cfg := validConfig()
	cfg.Classifier = ClassifierConfig{}
	cfg.Routing = RoutingConfig{}
	if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "classifier") {
		t.Fatalf("Validate() error = %v; want a missing classifier", err)
	}
	cfg.Routing.Enabled = new(false)
	if err := cfg.Validate(testEnv); err != nil {
		t.Fatalf("Validate() with routing disabled: %v", err)
	}
	cfg.Routing.MinTier = "T9"
	if err := cfg.Validate(testEnv); err == nil {
		t.Fatal("an invalid tier was accepted")
	}
}

func TestShippedExampleIncludesChatGPTProModelCatalog(t *testing.T) {
	cfg, err := Read("../../config.example.yaml")
	if err != nil {
		t.Fatalf("Read shipped example: %v", err)
	}

	wantPrices := map[string]struct {
		input, cachedInput, output float64
		capabilities               []string
		available                  bool
	}{
		"gpt-6.2-astra": {
			input: 8, cachedInput: .4, output: 40,
			capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"},
			available:    true,
		},
		"gpt-6.2-sol": {
			input: 2, cachedInput: .1, output: 10,
			capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"},
			available:    true,
		},
		"gpt-6-astra":   {input: 10, cachedInput: 1, output: 50, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: true},
		"gpt-6.1-sol":   {input: 2, cachedInput: .1, output: 10, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: true},
		"gpt-6.1-terra": {input: 1, cachedInput: .05, output: 5, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: true},
		"gpt-6-sol":     {input: 2, cachedInput: .2, output: 10, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: true},
		"gpt-6-luna":    {input: .1, cachedInput: .01, output: .5, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: true},
		"gpt-5.6-sol":   {input: 4, cachedInput: .4, output: 20, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: true},
		"gpt-5.6-terra": {input: 2, cachedInput: .2, output: 12, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: true},
		"gpt-5.6-luna":  {input: .2, cachedInput: .02, output: 1.2, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: true},
		"gpt-5.3-codex": {input: 1.75, cachedInput: .175, output: 14, capabilities: []string{"chat", "tools", "images", "json_schema", "web_search"}, available: false},
	}
	wantModelCount := len(wantPrices)
	matchedModels := 0
	for _, model := range cfg.Models {
		if model.ID == "gpt-5.3-codex-spark" {
			t.Error("retired Codex-Spark is still in the shipped catalog")
		}
		want, ok := wantPrices[model.ID]
		if !ok {
			continue
		}
		matchedModels++
		delete(wantPrices, model.ID)
		if model.Provider != "openai" || model.Available != want.available {
			t.Errorf("model %s provider/available = %q/%t, want openai/%t", model.ID, model.Provider, model.Available, want.available)
		}
		if model.InputPrice != want.input || model.CachedInputPrice() != want.cachedInput || model.OutputPrice != want.output {
			t.Errorf("model %s prices = input %g cached %g output %g, want input %g cached %g output %g", model.ID, model.InputPrice, model.CachedInputPrice(), model.OutputPrice, want.input, want.cachedInput, want.output)
		}
		if !slices.Equal(model.Capabilities, want.capabilities) {
			t.Errorf("model %s capabilities = %v, want %v", model.ID, model.Capabilities, want.capabilities)
		}
		if model.ID == "gpt-5.3-codex" {
			if model.ContextWindow != 400_000 || model.MaxOutputTokens != 128_000 {
				t.Errorf("model %s context/output = %d/%d, want 400000/128000", model.ID, model.ContextWindow, model.MaxOutputTokens)
			}
		}
	}
	if matchedModels != wantModelCount {
		t.Fatalf("shipped OpenAI model count = %d, want %d", matchedModels, wantModelCount)
	}
	for modelID := range wantPrices {
		t.Errorf("missing shipped model %q", modelID)
	}
	reviewers := 0
	for _, model := range cfg.Models {
		if model.ID == "codex-auto-review" {
			reviewers++
			if model.Provider != "openai" || !model.Available || !model.ExplicitOnly {
				t.Errorf("shipped reviewer = %#v", model)
			}
		}
	}
	if reviewers != 1 {
		t.Errorf("shipped reviewer count = %d, want 1", reviewers)
	}
}

func TestShippedExampleIncludesClaudeSubscriptionModelCatalog(t *testing.T) {
	cfg, err := Read("../../config.example.yaml")
	if err != nil {
		t.Fatalf("Read shipped example: %v", err)
	}

	providers := make(map[string]ProviderConfig, len(cfg.Providers))
	for _, provider := range cfg.Providers {
		providers[provider.ID] = provider
	}
	provider, ok := providers["anthropic"]
	if !ok || provider.BaseURL != "https://api.anthropic.com" || provider.AuthMode() != ProviderAuthClaudeOAuthPassthrough {
		t.Fatalf("Anthropic provider = %#v, want Claude OAuth provider", provider)
	}

	wantModels := map[string]struct {
		tier                                   string
		context, outputLimit                   int
		input, cachedInput, cacheWrite, output float64
	}{
		"claude-fable-5-2": {
			tier: "T6", context: 1_000_000, outputLimit: 128_000,
			input: 8, cachedInput: .2, cacheWrite: 10, output: 40,
		},
		"claude-fable-5-1":  {tier: "T6", context: 1_000_000, outputLimit: 128_000, input: 10, cachedInput: .25, cacheWrite: 12.5, output: 50},
		"claude-opus-5-5":   {tier: "T5", context: 1_000_000, outputLimit: 128_000, input: 4, cachedInput: .2, cacheWrite: 5, output: 20},
		"claude-sonnet-5-5": {tier: "T4", context: 1_000_000, outputLimit: 128_000, input: 2, cachedInput: .1, cacheWrite: 2.5, output: 10},
		"claude-haiku-5-5":  {tier: "T2", context: 1_000_000, outputLimit: 128_000, input: .1, cachedInput: .01, cacheWrite: .125, output: .5},
		"claude-haiku-4-5":  {tier: "T2", context: 200_000, outputLimit: 64_000, input: 1, cachedInput: .1, cacheWrite: 1.25, output: 5},
	}
	for _, model := range cfg.Models {
		want, ok := wantModels[model.ID]
		if !ok {
			continue
		}
		delete(wantModels, model.ID)
		if model.Provider != "anthropic" || model.Tier != want.tier || !model.Available {
			t.Errorf("model %s provider/tier/available = %q/%q/%t", model.ID, model.Provider, model.Tier, model.Available)
		}
		if model.ContextWindow != want.context || model.MaxOutputTokens != want.outputLimit {
			t.Errorf("model %s context/output = %d/%d", model.ID, model.ContextWindow, model.MaxOutputTokens)
		}
		if model.InputPrice != want.input || model.CachedInputPrice() != want.cachedInput || model.OutputPrice != want.output {
			t.Errorf("model %s prices = input %g cached %g output %g", model.ID, model.InputPrice, model.CachedInputPrice(), model.OutputPrice)
		}
		if model.CacheWriteInputPrice() != want.cacheWrite {
			t.Errorf("model %s cache write price = %g, want %g", model.ID, model.CacheWriteInputPrice(), want.cacheWrite)
		}
		if !slices.Equal(model.Capabilities, []string{"chat", "tools", "images", "json_schema"}) {
			t.Errorf("model %s capabilities = %v", model.ID, model.Capabilities)
		}
	}
	for modelID := range wantModels {
		t.Errorf("missing shipped Claude model %q", modelID)
	}
}

func TestShippedExampleIncludesMetaModelCatalog(t *testing.T) {
	cfg, err := Read("../../config.example.yaml")
	if err != nil {
		t.Fatalf("Read shipped example: %v", err)
	}

	wantPrices := map[string]struct {
		input, cachedInput, output float64
	}{
		"muse-spark-1.3":             {input: 1.25, cachedInput: .15, output: 4.25},
		"muse-spark-1.3-contributor": {input: .1, cachedInput: .002, output: .2},
		"muse-wonder-1.0":            {input: 4, cachedInput: .2, output: 20},
		"muse-ember-1.0":             {input: .1, cachedInput: .004, output: .5},
	}
	for _, model := range cfg.Models {
		if model.ID == "muse-wonder" {
			t.Error("unversioned Muse Wonder is still in the shipped catalog")
		}
		want, ok := wantPrices[model.ID]
		if !ok {
			continue
		}
		delete(wantPrices, model.ID)
		if model.Provider != "meta" || !model.Available {
			t.Errorf("model %s provider/available = %q/%t, want meta/true", model.ID, model.Provider, model.Available)
		}
		if model.InputPrice != want.input || model.CachedInputPrice() != want.cachedInput || model.OutputPrice != want.output {
			t.Errorf("model %s prices = input %g cached %g output %g, want input %g cached %g output %g", model.ID, model.InputPrice, model.CachedInputPrice(), model.OutputPrice, want.input, want.cachedInput, want.output)
		}
	}
	for modelID := range wantPrices {
		t.Errorf("missing shipped Meta model %q", modelID)
	}
	for _, model := range cfg.Models {
		if model.Provider == "meta" && model.CacheWriteInputPrice() != 0 {
			t.Errorf("%s cache write price = %g, want 0", model.ID, model.CacheWriteInputPrice())
		}
	}
}

func TestShippedExampleIncludesGeminiModelCatalog(t *testing.T) {
	cfg, err := Read("../../config.example.yaml")
	if err != nil {
		t.Fatalf("Read shipped example: %v", err)
	}

	providers := make(map[string]ProviderConfig, len(cfg.Providers))
	for _, provider := range cfg.Providers {
		providers[provider.ID] = provider
	}
	gemini, ok := providers["gemini"]
	if !ok {
		t.Fatal("shipped example does not enable the Gemini provider")
	}
	if gemini.BaseURL != "https://generativelanguage.googleapis.com" || gemini.AuthMode() != ProviderAuthAPIKey || gemini.APIKeyEnv != "GEMINI_API_KEY" {
		t.Errorf("Gemini provider = %#v, want api-key provider at https://generativelanguage.googleapis.com using GEMINI_API_KEY", gemini)
	}

	wantModels := map[string]struct {
		tier                       string
		input, cachedInput, output float64
	}{
		"gemini-4-carbon":        {tier: "T6", input: 2, cachedInput: .1, output: 10},
		"gemini-4-hydrogen":      {tier: "T3", input: 1.5, cachedInput: .075, output: 7.5},
		"gemini-3.1-pro-preview": {tier: "T5", input: 2, cachedInput: .2, output: 12},
		"gemini-4-argon":         {tier: "T5", input: 2, cachedInput: .1, output: 10},
		"gemini-3.8-flash":       {tier: "T3", input: .75, cachedInput: .075, output: 3.75},
	}
	for _, model := range cfg.Models {
		if model.ID == "gemini-3.1-pro" {
			t.Error("Cursor's Gemini 3.1 Pro alias is still in the direct API catalog")
		}
		want, ok := wantModels[model.ID]
		if !ok {
			continue
		}
		delete(wantModels, model.ID)
		if model.Provider != "gemini" || model.Tier != want.tier || !model.Available {
			t.Errorf("model %s provider/tier/available = %q/%q/%t, want gemini/%s/true", model.ID, model.Provider, model.Tier, model.Available, want.tier)
		}
		if model.ContextWindow != 1_000_000 || model.MaxOutputTokens != 65_536 {
			t.Errorf("model %s context/output = %d/%d, want 1000000/65536", model.ID, model.ContextWindow, model.MaxOutputTokens)
		}
		if model.InputPrice != want.input || model.CachedInputPrice() != want.cachedInput || model.CacheWriteInputPrice() != 0 || model.OutputPrice != want.output {
			t.Errorf("model %s prices = input %g cached %g cache-write %g output %g", model.ID, model.InputPrice, model.CachedInputPrice(), model.CacheWriteInputPrice(), model.OutputPrice)
		}
	}
	for modelID := range wantModels {
		t.Errorf("missing shipped Gemini model %q", modelID)
	}
}

func TestShippedExampleIncludesEnabledDeepSeekV4ModelCatalog(t *testing.T) {
	cfg, err := Read("../../config.example.yaml")
	if err != nil {
		t.Fatalf("Read shipped example: %v", err)
	}

	providers := make(map[string]ProviderConfig, len(cfg.Providers))
	for _, provider := range cfg.Providers {
		providers[provider.ID] = provider
	}
	deepSeek, ok := providers["deepseek"]
	if !ok {
		t.Fatal("shipped example does not enable the DeepSeek provider")
	}
	if deepSeek.BaseURL != "https://api.deepseek.com" || deepSeek.AuthMode() != ProviderAuthAPIKey || deepSeek.APIKeyEnv != "DEEPSEEK_API_TOKEN" {
		t.Errorf("DeepSeek provider = %#v, want api-key provider at https://api.deepseek.com using DEEPSEEK_API_TOKEN", deepSeek)
	}

	wantModels := map[string]struct {
		tier                       string
		input, cachedInput, output float64
		capabilities               []string
	}{
		"deepseek-flash":  {tier: "T3", input: .15, cachedInput: .003, output: .6, capabilities: []string{"chat", "tools", "images", "json_schema"}},
		"deepseek-v4-pro": {tier: "T5", input: .66, cachedInput: .022, output: 1.98, capabilities: []string{"chat", "tools", "json_schema"}},
	}
	for _, model := range cfg.Models {
		want, ok := wantModels[model.ID]
		if !ok {
			continue
		}
		delete(wantModels, model.ID)
		if model.Provider != "deepseek" || model.Tier != want.tier || !model.Available {
			t.Errorf("model %s provider/tier/available = %q/%q/%t, want deepseek/%s/true", model.ID, model.Provider, model.Tier, model.Available, want.tier)
		}
		if model.ContextWindow != 1_000_000 || model.MaxOutputTokens != 384_000 {
			t.Errorf("model %s context/output = %d/%d, want 1000000/384000", model.ID, model.ContextWindow, model.MaxOutputTokens)
		}
		if !slices.Equal(model.Capabilities, want.capabilities) {
			t.Errorf("model %s capabilities = %v, want %v", model.ID, model.Capabilities, want.capabilities)
		}
		if model.InputPrice != want.input || model.CachedInputPrice() != want.cachedInput || model.OutputPrice != want.output {
			t.Errorf("model %s prices = input %g cached %g output %g, want input %g cached %g output %g", model.ID, model.InputPrice, model.CachedInputPrice(), model.OutputPrice, want.input, want.cachedInput, want.output)
		}
		if model.CacheWriteInputPrice() != 0 {
			t.Errorf("%s cache write price = %g, want 0", model.ID, model.CacheWriteInputPrice())
		}
	}
	for modelID := range wantModels {
		t.Errorf("missing shipped DeepSeek model %q", modelID)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	path := writeConfig(t, "listen: ':8080'\nunknown: true\n")
	_, err := Load(path, func(string) (string, bool) { return "", false })
	if err == nil || !strings.Contains(err.Error(), "field unknown not found") {
		t.Fatalf("expected unknown-field error, got %v", err)
	}
}

func TestLoadRejectsLegacyJevConfiguration(t *testing.T) {
	body, err := yaml.Marshal(validConfig())
	if err != nil {
		t.Fatal(err)
	}
	_, err = Load(writeConfig(t, string(body)+"jev:\n  api_key_env: JEV_API_KEY\n"), testEnv)
	if err == nil || !strings.Contains(err.Error(), "field jev not found") {
		t.Fatalf("err=%v", err)
	}
}

func TestLoadRejectsSecondDocument(t *testing.T) {
	path := writeConfig(t, `
listen: ":8080"
client_auth:
  token_env: GATEWAY_TOKEN
classifier:
  endpoint: https://laya.example.test
  token_env: LAYA_CLASSIFIER_TOKEN
sqlite:
  path: mindctl.db
encryption:
  active_key_id: active
  keys:
    active: ENCRYPTION_KEY
routing:
  min_tier: T0
  max_tier: T6
providers:
  - id: openai
    api_key_env: OPENAI_API_KEY
models:
  - id: gpt-test
    provider: openai
    tier: T4
---
unknown: true
`)

	_, err := Load(path, testEnv)
	if err == nil || !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Fatalf("expected second-document error, got %v", err)
	}
}

func TestReadDecodesCatalogWithoutResolvingSecrets(t *testing.T) {
	body, err := yaml.Marshal(validConfig())
	if err != nil {
		t.Fatal(err)
	}
	path := writeConfig(t, string(body))

	cfg, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(cfg.Models) != 1 || cfg.Models[0].ID != "gpt-test" {
		t.Fatalf("models = %#v", cfg.Models)
	}
	if cfg.ClientAuth.MaxBodyBytes != DefaultMaxBodyBytes {
		t.Fatalf("max body bytes = %d, want %d", cfg.ClientAuth.MaxBodyBytes, DefaultMaxBodyBytes)
	}
}

func TestReadAddsExplicitOnlyReviewerForChatGPTOAuth(t *testing.T) {
	cfg := validConfig()
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.Providers[0].Auth = string(ProviderAuthChatGPTOAuthPassthrough)
	cfg.Providers[0].APIKeyEnv = ""
	body, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := writeConfig(t, string(body))

	for _, read := range []struct {
		name string
		load func() (Config, error)
	}{
		{name: "offline", load: func() (Config, error) { return Read(path) }},
		{name: "gateway", load: func() (Config, error) { return Load(path, testEnv) }},
	} {
		t.Run(read.name, func(t *testing.T) {
			loaded, err := read.load()
			if err != nil {
				t.Fatal(err)
			}
			if len(loaded.Models) != 2 {
				t.Fatalf("models = %#v, want original and reviewer", loaded.Models)
			}
			reviewer := loaded.Models[1]
			if reviewer.ID != "codex-auto-review" || reviewer.Provider != "openai" || !reviewer.ExplicitOnly || !reviewer.Available {
				t.Fatalf("reviewer = %#v", reviewer)
			}
			if reviewer.Tier == "" || reviewer.ContextWindow <= 0 || reviewer.MaxOutputTokens <= 0 || reviewer.SuccessPrior <= 0 || !slices.Contains(reviewer.Capabilities, "chat") {
				t.Fatalf("reviewer missing routing attributes: %#v", reviewer)
			}
		})
	}
}

func TestReadDoesNotAddReviewerForAPIKeyProvider(t *testing.T) {
	cfg := validConfig()
	body, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Read(writeConfig(t, string(body)))
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Models) != 1 || loaded.Models[0].ID != cfg.Models[0].ID {
		t.Fatalf("API-key catalog changed: %#v", loaded.Models)
	}
}

func TestReadPreservesExplicitOnlyReviewerAndRejectsConflicts(t *testing.T) {
	for _, test := range []struct {
		name      string
		provider  string
		explicit  bool
		wantError bool
	}{
		{name: "explicit OAuth entry", provider: "openai", explicit: true},
		{name: "nonexplicit OAuth entry", provider: "openai", wantError: true},
		{name: "wrong provider entry", provider: "other", explicit: true, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Providers[0].Auth = string(ProviderAuthChatGPTOAuthPassthrough)
			cfg.Providers[0].APIKeyEnv = ""
			cfg.Providers = append(cfg.Providers, ProviderConfig{ID: "other", APIKeyEnv: "OPENAI_API_KEY"})
			cfg.Models = append(cfg.Models, ModelConfig{ID: "codex-auto-review", Provider: test.provider, Tier: "T3", ExplicitOnly: test.explicit})
			body, err := yaml.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := Read(writeConfig(t, string(body)))
			if test.wantError {
				if err == nil || !strings.Contains(err.Error(), "codex-auto-review") {
					t.Fatalf("Read error = %v; want reviewer conflict", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(loaded.Models) != len(cfg.Models) || loaded.Models[1].ID != "codex-auto-review" || loaded.Models[1].Tier != "T3" || !loaded.Models[1].ExplicitOnly {
				t.Fatalf("configured reviewer was replaced or duplicated: %#v", loaded.Models)
			}
		})
	}
}

func TestReadReviewerRespectsPersistedAllowList(t *testing.T) {
	cfg := validConfig()
	cfg.Providers[0].Auth = string(ProviderAuthChatGPTOAuthPassthrough)
	cfg.Providers[0].APIKeyEnv = ""
	body, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Read(writeConfig(t, string(body)))
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(t.TempDir(), "providers.yaml")
	if err := os.WriteFile(statePath, []byte("providers:\n  openai:\n    - gpt-test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyProvidersFile(statePath, &loaded); err != nil {
		t.Fatal(err)
	}
	if len(loaded.Models) != 2 || loaded.Models[1].Available {
		t.Fatalf("persisted allow-list enabled reviewer: %#v", loaded.Models)
	}
}

func TestReadDecodesDebugSetting(t *testing.T) {
	cfg := validConfig()
	cfg.Debug = true
	body, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := Read(writeConfig(t, string(body)))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !loaded.Debug {
		t.Fatal("debug setting was not decoded")
	}
}

func TestModelConfigDecodesExplicitOnly(t *testing.T) {
	cfg := validConfig()
	cfg.Models[0].ExplicitOnly = true
	body, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "explicit_only: true") {
		t.Fatal("explicit_only setting was not encoded")
	}
	loaded, err := Read(writeConfig(t, string(body)))
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Models[0].ExplicitOnly {
		t.Fatal("explicit_only setting was not decoded")
	}
}

func TestModelConfigCacheWritePriceDefaultsToInputMultiplier(t *testing.T) {
	var omitted, explicit, zero ModelConfig
	if err := yaml.Unmarshal([]byte("input_price: 4\n"), &omitted); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte("input_price: 4\ncache_write_input_price_usd_per_million: 8\n"), &explicit); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte("input_price: 4\ncache_write_input_price_usd_per_million: 0\n"), &zero); err != nil {
		t.Fatal(err)
	}
	if got := omitted.CacheWriteInputPrice(); got != 5 {
		t.Errorf("omitted cache write price = %g, want 5", got)
	}
	if got := explicit.CacheWriteInputPrice(); got != 8 {
		t.Errorf("explicit cache write price = %g, want 8", got)
	}
	if got := zero.CacheWriteInputPrice(); got != 0 {
		t.Errorf("explicit zero cache write price = %g, want 0", got)
	}
}

func TestValidateCatalogRejectsBrokenIdentitiesWithoutResolvingSecrets(t *testing.T) {
	cfg := Config{
		Providers: []ProviderConfig{{ID: "duplicate"}, {ID: "duplicate"}},
		Models: []ModelConfig{
			{ID: "same", Provider: "duplicate"},
			{ID: "same", Provider: "missing"},
		},
		Savings: SavingsConfig{BaselineModel: "absent"},
	}
	err := cfg.ValidateCatalog()
	if err == nil {
		t.Fatal("ValidateCatalog succeeded")
	}
	for _, want := range []string{"duplicate provider ID", "duplicate model ID", "references missing provider", "savings baseline references missing model absent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("ValidateCatalog error %q missing %q", err, want)
		}
	}
}

func TestLoadDefaultsSafeFallbackToT4(t *testing.T) {
	path := writeConfig(t, `
listen: ":8080"
client_auth:
  token_env: GATEWAY_TOKEN
classifier:
  endpoint: https://laya.example.test
  token_env: LAYA_CLASSIFIER_TOKEN
sqlite:
  path: mindctl.db
encryption:
  active_key_id: active
  keys:
    active: ENCRYPTION_KEY
routing:
  min_tier: T0
  max_tier: T6
providers:
  - id: openai
    api_key_env: OPENAI_API_KEY
models:
  - id: gpt-test
    provider: openai
    tier: T4
`)

	cfg, err := Load(path, testEnv)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Routing.SafeFallbackTier != "T4" {
		t.Fatalf("safe fallback = %q, want T4", cfg.Routing.SafeFallbackTier)
	}
	if cfg.ClientAuth.MaxBodyBytes != DefaultMaxBodyBytes {
		t.Fatalf("max body bytes = %d, want %d", cfg.ClientAuth.MaxBodyBytes, DefaultMaxBodyBytes)
	}
}

func TestValidateRejectsMissingSecretAndDuplicateModel(t *testing.T) {
	cfg := validConfig()
	cfg.Models = append(cfg.Models, cfg.Models[0])
	err := cfg.Validate(func(string) (string, bool) { return "", false })
	if err == nil || !strings.Contains(err.Error(), "duplicate model") ||
		!strings.Contains(err.Error(), "missing environment variable") {
		t.Fatalf("expected combined validation error, got %v", err)
	}
}

func TestValidateRejectsInvalidTierBounds(t *testing.T) {
	cfg := validConfig()
	cfg.Routing.MinTier, cfg.Routing.MaxTier = "T5", "T3"
	if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "min_tier") {
		t.Fatalf("expected min tier above max tier to fail, got %v", err)
	}
}

func TestValidateAggregatesInvalidCatalogAndKeyErrors(t *testing.T) {
	cfg := validConfig()
	cfg.Models[0].Tier = "T9"
	cfg.Models[0].Provider = "missing"
	cfg.Models[0].InputPrice = -1
	cfg.Models[0].OutputPrice = -1
	cfg.Encryption.Keys["active"] = "INVALID_ENCRYPTION_KEY"

	err := cfg.Validate(testEnv)
	for _, want := range []string{
		"unknown tier", "missing provider", "negative input price", "negative output price", "base64-encoded 32-byte",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q in combined validation error, got %v", want, err)
		}
	}
}

func TestValidateExternalIdentityProvidersReplaceStaticTokens(t *testing.T) {
	env := func(name string) (string, bool) {
		if name == "IDP_SECRET" {
			return "idp-secret", true
		}
		return testEnv(name)
	}
	cfg := validConfig()
	cfg.ClientAuth.TokenEnv = ""
	cfg.ClientAuth.Introspection = IntrospectionConfig{URL: "https://auth.example.test/api/mindctl/introspect", ClientID: "mindctl", ClientSecretEnv: "IDP_SECRET"}
	cfg.Management = ManagementConfig{Enabled: true, OIDC: OIDCConfig{Issuer: "https://auth.example.test/api/auth", ClientID: "dashboard", Audience: "https://mindctl.example.test"}}
	if err := cfg.Validate(env); err != nil {
		t.Fatalf("external providers without static tokens: %v", err)
	}

	cfg.ClientAuth.Introspection.URL = ""
	cfg.ClientAuth.Introspection.CacheTTL = -time.Second
	cfg.Management.OIDC.Audience = "dashboard"
	cfg.Management.TokenEnv = "MISSING_MANAGEMENT_TOKEN"
	err := cfg.Validate(env)
	for _, want := range []string{"introspection url", "cache_ttl", "audience must differ", "MISSING_MANAGEMENT_TOKEN"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("expected %q in %v", want, err)
		}
	}
}

func TestValidateIntrospectionSecretFromAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mindctl.key")
	if err := os.WriteFile(file, []byte("svc_key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := validConfig()
	cfg.ClientAuth.TokenEnv = ""
	cfg.ClientAuth.Introspection = IntrospectionConfig{URL: "https://auth.example.test/api/mindctl/introspect", ClientID: "mindctl", ClientSecretFile: file}
	if err := cfg.Validate(testEnv); err != nil {
		t.Fatalf("secret file: %v", err)
	}

	cfg.ClientAuth.Introspection.ClientSecretEnv = "IDP_SECRET"
	if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("both sources: %v", err)
	}
	cfg.ClientAuth.Introspection.ClientSecretEnv = ""
	for _, contents := range []string{"", " \n"} {
		if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "client_secret_file") {
			t.Errorf("empty file %q: %v", contents, err)
		}
	}
	cfg.ClientAuth.Introspection.ClientSecretFile = filepath.Join(t.TempDir(), "missing.key")
	if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "client_secret_file") {
		t.Errorf("missing file: %v", err)
	}
}

func TestValidateAcceptsZeroRetentionAsUnlimited(t *testing.T) {
	cfg := validConfig()
	if cfg.SQLite.Retention != 0 {
		t.Fatalf("test setup retention = %v, want zero", cfg.SQLite.Retention)
	}
	if err := cfg.Validate(testEnv); err != nil {
		t.Fatalf("expected valid unlimited-retention config, got %v", err)
	}
}

func TestValidateRejectsEmptyClassifierFragment(t *testing.T) {
	cfg := validConfig()
	cfg.Classifier.Endpoint = "https://laya.example.test#"
	if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "invalid classifier endpoint") {
		t.Fatalf("err=%v", err)
	}
}

func TestValidateRejectsNegativeRetentionMaintenanceInterval(t *testing.T) {
	cfg := validConfig()
	cfg.SQLite.RetentionMaintenanceInterval = -time.Second
	if err := cfg.Validate(testEnv); err == nil {
		t.Fatal("negative retention maintenance interval was accepted")
	}
}

func TestValidateRejectsNegativeMaximumBodyBytes(t *testing.T) {
	cfg := validConfig()
	cfg.ClientAuth.MaxBodyBytes = -1
	if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "maximum body bytes") {
		t.Fatalf("negative maximum body bytes was accepted: %v", err)
	}
}

func TestProviderAuthenticationDefaultsRemainCompatible(t *testing.T) {
	cfg := validConfig()
	if cfg.ClientAuth.HeaderName() != "Authorization" || cfg.Providers[0].AuthMode() != ProviderAuthAPIKey {
		t.Fatalf("header=%q auth=%q", cfg.ClientAuth.HeaderName(), cfg.Providers[0].AuthMode())
	}
	if err := cfg.Validate(testEnv); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAcceptsChatGPTOAuthWithoutAPIKey(t *testing.T) {
	cfg := validConfig()
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.Providers[0].Auth = string(ProviderAuthChatGPTOAuthPassthrough)
	cfg.Providers[0].BaseURL = "https://chatgpt.com/backend-api/codex"
	cfg.Providers[0].APIKeyEnv = ""
	if err := cfg.Validate(testEnv); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAcceptsClaudeOAuthWithoutAPIKey(t *testing.T) {
	cfg := validConfig()
	cfg.Providers[0] = ProviderConfig{
		ID:      "anthropic",
		BaseURL: "https://api.anthropic.com",
		Auth:    string(ProviderAuthClaudeOAuthPassthrough),
	}
	cfg.Models[0].Provider = "anthropic"
	if err := cfg.Validate(testEnv); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAcceptsGatewayHeldCredentials(t *testing.T) {
	cfg := validConfig()
	cfg.ClientAuth.Header = "X-Mindctl-Token"
	cfg.Providers = []ProviderConfig{
		{ID: "openai", BaseURL: "https://chatgpt.com/backend-api/codex", Auth: string(ProviderAuthChatGPTOAuthPassthrough), CredentialFile: "/home/user/.codex/auth.json"},
		{ID: "anthropic", BaseURL: "https://api.anthropic.com", Auth: string(ProviderAuthClaudeOAuthPassthrough), CredentialEnv: "GATEWAY_TOKEN"},
	}
	if err := cfg.Validate(testEnv); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejectsInvalidAuthenticationCombinations(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"unknown mode", func(c *Config) { c.Providers[0].Auth = "unknown" }, "unknown provider authentication mode"},
		{"oauth with api key", func(c *Config) {
			c.ClientAuth.Header = "X-Mindctl-Token"
			c.Providers[0].Auth = string(ProviderAuthChatGPTOAuthPassthrough)
		}, "must not configure api_key_env"},
		{"oauth on anthropic", func(c *Config) {
			c.ClientAuth.Header = "X-Mindctl-Token"
			c.Providers[0] = ProviderConfig{ID: "anthropic", Auth: string(ProviderAuthChatGPTOAuthPassthrough)}
		}, "only supported for openai"},
		{"Claude OAuth on OpenAI", func(c *Config) {
			c.Providers[0].Auth = string(ProviderAuthClaudeOAuthPassthrough)
			c.Providers[0].APIKeyEnv = ""
		}, "only supported for anthropic"},
		{"Claude OAuth with API key", func(c *Config) {
			c.Providers[0] = ProviderConfig{
				ID:        "anthropic",
				Auth:      string(ProviderAuthClaudeOAuthPassthrough),
				APIKeyEnv: "ANTHROPIC_API_KEY",
			}
		}, "must not configure api_key_env"},
		{"Claude token header conflict", func(c *Config) {
			c.ClientAuth.Header = "x-mindctl-claude-token"
			c.Providers[0] = ProviderConfig{ID: "anthropic", Auth: string(ProviderAuthClaudeOAuthPassthrough)}
		}, "conflicts with Claude OAuth"},
		{"authorization conflict", func(c *Config) {
			c.Providers[0].Auth = string(ProviderAuthChatGPTOAuthPassthrough)
			c.Providers[0].APIKeyEnv = ""
		}, "conflicts with ChatGPT OAuth"},
		{"account conflict", func(c *Config) {
			c.ClientAuth.Header = "chatgpt-account-id"
			c.Providers[0].Auth = string(ProviderAuthChatGPTOAuthPassthrough)
			c.Providers[0].APIKeyEnv = ""
		}, "conflicts with ChatGPT OAuth"},
		{"invalid header", func(c *Config) { c.ClientAuth.Header = "Bad Header" }, "invalid client authentication header"},
		{"credential with API key", func(c *Config) { c.Providers[0].CredentialFile = "/home/user/.codex/auth.json" }, "must not configure credential_env or credential_file"},
		{"relative Codex credential file", func(c *Config) {
			c.ClientAuth.Header = "X-Mindctl-Token"
			c.Providers[0].Auth = string(ProviderAuthChatGPTOAuthPassthrough)
			c.Providers[0].APIKeyEnv = ""
			c.Providers[0].CredentialFile = "~/.codex/auth.json"
		}, "credential_file must be an absolute path"},
		{"Claude credential file", func(c *Config) {
			c.Providers[0] = ProviderConfig{ID: "anthropic", Auth: string(ProviderAuthClaudeOAuthPassthrough), CredentialFile: "/auth.json"}
		}, "must not configure credential_file with Claude OAuth"},
		{"missing Claude credential", func(c *Config) {
			c.Providers[0] = ProviderConfig{ID: "anthropic", Auth: string(ProviderAuthClaudeOAuthPassthrough), CredentialEnv: "UNSET_CLAUDE_TOKEN"}
		}, "missing environment variable for provider anthropic credential"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(&cfg)
			if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
		})
	}
}

func TestValidateRejectsInvalidConfiguredPolicyValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*RoutingConfig)
	}{
		{name: "negative failure escalation cost", mutate: func(r *RoutingConfig) { r.FailureEscalationCostUSD = -0.01 }},
		{name: "nonfinite latency penalty", mutate: func(r *RoutingConfig) { r.LatencyPenaltyUSDPerSecond = math.Inf(1) }},
		{name: "negative direct cost limit", mutate: func(r *RoutingConfig) { r.MaxDirectCostUSD = -0.01 }},
		{name: "nonfinite expected cost limit", mutate: func(r *RoutingConfig) { r.MaxExpectedCostUSD = math.NaN() }},
		{name: "success probability above one", mutate: func(r *RoutingConfig) { r.MinSuccessProbability = 1.01 }},
		{name: "classifier confidence below zero", mutate: func(r *RoutingConfig) { r.MinClassifierConfidence = -0.01 }},
		{name: "negative latency limit", mutate: func(r *RoutingConfig) { r.MaxLatency = -time.Second }},
		{name: "invalid reasoning threshold", mutate: func(r *RoutingConfig) { r.ReasoningFloors = []SignalFloorConfig{{Threshold: math.Inf(1), Floor: "T4"}} }},
		{name: "invalid coding floor", mutate: func(r *RoutingConfig) { r.CodingFloors = []SignalFloorConfig{{Threshold: 1, Floor: "T9"}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(&cfg.Routing)
			if err := cfg.Validate(testEnv); err == nil {
				t.Fatal("invalid policy configuration was accepted")
			}
		})
	}
}

func TestRoutingSessionConfigDefaultsAndValidation(t *testing.T) {
	defaults, err := Read(writeConfig(t, "debug: false\n"))
	if err != nil {
		t.Fatalf("Read default config: %v", err)
	}
	session := defaults.Routing.Session
	if !session.EnabledValue() || session.IdleTTLValue() != time.Hour || session.HorizonTurnsValue() != 3 ||
		session.DefaultCacheHitRatioValue() != .8 || defaults.Routing.ExpectedOutputTokens != 0 {
		t.Fatalf("default session config = enabled:%v ttl:%v horizon:%d ratio:%v expected output:%d",
			session.EnabledValue(), session.IdleTTLValue(), session.HorizonTurnsValue(),
			session.DefaultCacheHitRatioValue(), defaults.Routing.ExpectedOutputTokens)
	}

	explicit, err := Read(writeConfig(t, `routing:
  expected_output_tokens: 4096
  session:
    enabled: false
    idle_ttl: 0s
    horizon_turns: 0
    default_cache_hit_ratio: 0
`))
	if err != nil {
		t.Fatalf("Read explicit config: %v", err)
	}
	session = explicit.Routing.Session
	if session.EnabledValue() || session.IdleTTLValue() != 0 || session.HorizonTurnsValue() != 0 ||
		session.DefaultCacheHitRatioValue() != 0 || explicit.Routing.ExpectedOutputTokens != 4096 {
		t.Fatalf("explicit zero session config was replaced by defaults: %+v", explicit.Routing)
	}

	for _, tc := range []struct {
		name, field string
		mutate      func(*RoutingConfig)
	}{
		{"negative idle ttl", "idle_ttl", func(r *RoutingConfig) { r.Session.IdleTTL = -time.Second }},
		{"negative horizon", "horizon_turns", func(r *RoutingConfig) { r.Session.HorizonTurns = -1 }},
		{"horizon above maximum", "horizon_turns", func(r *RoutingConfig) { r.Session.HorizonTurns = 21 }},
		{"negative hit ratio", "default_cache_hit_ratio", func(r *RoutingConfig) { r.Session.DefaultCacheHitRatio = -.1 }},
		{"hit ratio above one", "default_cache_hit_ratio", func(r *RoutingConfig) { r.Session.DefaultCacheHitRatio = 1.1 }},
		{"nonfinite hit ratio", "default_cache_hit_ratio", func(r *RoutingConfig) { r.Session.DefaultCacheHitRatio = math.NaN() }},
		{"negative expected output", "expected_output_tokens", func(r *RoutingConfig) { r.ExpectedOutputTokens = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(&cfg.Routing)
			if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("Validate() error = %v; want %s error", err, tc.field)
			}
		})
	}
	if _, err := Read("../../config.example.yaml"); err != nil {
		t.Fatalf("shipped example is not readable: %v", err)
	}
}

func TestClaudeMessagesRequiresSeparateClientHeaderAndOAuthProvider(t *testing.T) {
	for _, test := range []struct {
		name      string
		enabled   bool
		header    string
		withOAuth bool
		wantError string
	}{
		{name: "disabled preserves default"},
		{name: "enabled with dedicated header and OAuth", enabled: true, header: "X-Mindctl-Token", withOAuth: true},
		{name: "enabled with Authorization", enabled: true, withOAuth: true, wantError: "Authorization"},
		{name: "enabled without Anthropic OAuth", enabled: true, header: "X-Mindctl-Token", wantError: "Claude OAuth"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.ClaudeMessages.Enabled = test.enabled
			cfg.ClientAuth.Header = test.header
			if test.withOAuth {
				cfg.Providers = append(cfg.Providers, ProviderConfig{
					ID: "anthropic", BaseURL: "https://api.anthropic.com", Auth: string(ProviderAuthClaudeOAuthPassthrough),
				})
			}
			err := cfg.Validate(testEnv)
			if test.wantError == "" && err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if test.wantError != "" && (err == nil || !strings.Contains(err.Error(), test.wantError)) {
				t.Fatalf("Validate() error = %v; want %q", err, test.wantError)
			}
		})
	}
	path := writeConfig(t, "claude_messages:\n  enabled: true\n")
	cfg, err := Read(path)
	if err != nil || !cfg.ClaudeMessages.Enabled {
		t.Fatalf("Read() = %+v, %v; want enabled", cfg.ClaudeMessages, err)
	}
	path = writeConfig(t, "claude_messages:\n  unknowable: true\n")
	if _, err := Read(path); err == nil {
		t.Fatal("Read() accepted unknown Claude Messages config")
	}
}

func validConfig() Config {
	return Config{
		Listen:     ":8080",
		ClientAuth: ClientAuthConfig{TokenEnv: "GATEWAY_TOKEN"},
		Classifier: ClassifierConfig{Endpoint: "https://laya.example.test", TokenEnv: "LAYA_CLASSIFIER_TOKEN"},
		SQLite:     SQLiteConfig{Path: "mindctl.db"},
		Encryption: EncryptionConfig{
			ActiveKeyID: "active",
			Keys:        map[string]string{"active": "ENCRYPTION_KEY"},
		},
		Routing: RoutingConfig{MinTier: "T0", MaxTier: "T6", SafeFallbackTier: "T4"},
		Providers: []ProviderConfig{{
			ID: "openai", BaseURL: "https://api.openai.com", APIKeyEnv: "OPENAI_API_KEY",
		}},
		Models: []ModelConfig{{
			ID: "gpt-test", Provider: "openai", Tier: "T4", InputPrice: 0.1, OutputPrice: 0.2,
		}},
	}
}

func testEnv(name string) (string, bool) {
	values := map[string]string{
		"GATEWAY_TOKEN":          "gateway-token",
		"LAYA_CLASSIFIER_TOKEN":  "laya-token",
		"OPENAI_API_KEY":         "provider-key",
		"ENCRYPTION_KEY":         base64.StdEncoding.EncodeToString(make([]byte, 32)),
		"INVALID_ENCRYPTION_KEY": "not-base64",
	}
	value, ok := values[name]
	return value, ok
}

func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidateManagementControlNeedsManagement(t *testing.T) {
	cfg := validConfig()
	cfg.Management.Control.Enabled = true
	if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "management control requires management") {
		t.Fatalf("control without management: %v", err)
	}
}

func TestValidateManagementControlA2A(t *testing.T) {
	refusal := func(control ControlConfig) string {
		cfg := validConfig()
		cfg.Management.Control = control
		return fmt.Sprint(cfg.Validate(testEnv))
	}
	if got := refusal(ControlConfig{A2A: A2AConfig{Enabled: true}}); !strings.Contains(got, "a2a requires control") {
		t.Errorf("a2a without control: %s", got)
	}
	if got := refusal(ControlConfig{Enabled: true, A2A: A2AConfig{Devices: true}}); !strings.Contains(got, "devices requires a2a") {
		t.Errorf("devices without a2a: %s", got)
	}
	for want, harness := range map[string]HarnessConfig{
		"either a command or a2a":      {ID: "x"},
		"needs an id of its own":       {ID: "x", Command: "x", A2A: "https://x.test/card"},
		"URL of an agent card":         {ID: "x", A2A: "x.test"},
		"token_env is for a2a only":    {ID: "x", Command: "x", TokenEnv: "MISSING"},
		"project is for a2a only":      {ID: "x", Command: "x", Project: "app"},
		"missing environment variable": {ID: "x", A2A: "https://x.test/card", TokenEnv: "MISSING"},
	} {
		if got := refusal(ControlConfig{Harnesses: []HarnessConfig{harness}}); !strings.Contains(got, want) {
			t.Errorf("%+v: %s", harness, got)
		}
	}
	if got := refusal(ControlConfig{Harnesses: []HarnessConfig{{ID: "x", A2A: "https://x.test/card"}}}); strings.Contains(got, "harness") {
		t.Errorf("a valid agent: %s", got)
	}
}

func TestValidateUsageSources(t *testing.T) {
	refused := func(cfg Config) bool {
		err := cfg.Validate(func(string) (string, bool) { return "", false })
		return err != nil && strings.Contains(err.Error(), "usage_sources")
	}
	cfg := cursorAgentCatalog()
	cfg.Management.Control.UsageSources = []string{"openai", "anthropic", "cursor"}
	if refused(cfg) {
		t.Error("known sources were refused")
	}
	cfg.Providers = nil
	if !refused(cfg) {
		t.Error("cursor was accepted without its provider")
	}
	cfg.Management.Control.UsageSources = []string{"gemini"}
	if !refused(cfg) {
		t.Error("an unknown source was accepted")
	}
}

func TestValidateManagementAllowedOrigins(t *testing.T) {
	cfg := validConfig()
	cfg.Management = ManagementConfig{Enabled: true, TokenEnv: "MINDCTL_MANAGEMENT_TOKEN", AllowedOrigins: []string{
		"https://dashboard.example.test", "https://dashboard.example.test:8443", "http://localhost:5173", "http://127.0.0.1:8090",
	}}
	env := func(name string) (string, bool) {
		if name == "MINDCTL_MANAGEMENT_TOKEN" {
			return "token", true
		}
		return testEnv(name)
	}
	if err := cfg.Validate(env); err != nil {
		t.Fatalf("valid origins: %v", err)
	}
	for _, origin := range []string{
		"*", "null", "dashboard.example.test", "http://dashboard.example.test", "https://dashboard.example.test/",
		"https://dashboard.example.test/dashboard", "https://user@dashboard.example.test", "https://dashboard.example.test?x=1", "ftp://dashboard.example.test",
	} {
		cfg.Management.AllowedOrigins = []string{origin}
		if err := cfg.Validate(env); err == nil || !strings.Contains(err.Error(), "allowed_origins") {
			t.Errorf("%q: err = %v", origin, err)
		}
	}
}

func TestParseOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Dashboard.Example.test":     "https://dashboard.example.test",
		"https://dashboard.example.test:443": "https://dashboard.example.test",
		"http://localhost:5173":              "http://localhost:5173",
		"http://[::1]:8090":                  "http://[::1]:8090",
	} {
		if got, err := ParseOrigin(raw); err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestParseRouterAcceptsPlainHTTPOnMesh(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://router.example.test": true,
		"http://127.0.0.1:8080":       true,
		"http://100.96.0.1:8080":      true,
		"http://100.111.255.255:8080": true,
		"http://100.95.255.255:8080":  false,
		"http://100.112.0.0:8080":     false, // Tailscale and carriers use these.
		"http://10.0.0.7:8080":        false,
		"http://router.example.test":  false,
		"http://100.96.0.1.nip.io":    false,
	} {
		if got, err := ParseRouter(raw); (err == nil) != want || (want && got != raw) {
			t.Errorf("%q: got %q, %v", raw, got, err)
		}
	}
	// A browser's origin may hold the management token, so it stays strict.
	if _, err := ParseOrigin("http://100.96.0.1:8080"); err == nil {
		t.Error("plain HTTP to a Mesh IP was accepted as a browser origin")
	}
}

func TestValidateTokenFileMakesTokenEnvOptional(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gateway.key")
	if err := os.WriteFile(file, []byte("svc_key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := validConfig()
	cfg.ClientAuth.TokenEnv = ""
	if err := cfg.Validate(testEnv); err == nil {
		t.Fatal("no gateway credential was accepted")
	}
	cfg.ClientAuth.TokenFile = file
	if err := cfg.Validate(testEnv); err != nil {
		t.Fatalf("token file: %v", err)
	}
	cfg.ClientAuth.TokenFile = file + ".missing"
	if err := cfg.Validate(testEnv); err == nil || !strings.Contains(err.Error(), "token_file") {
		t.Errorf("missing file: %v", err)
	}
}

func TestContextManagerDefaultsAndOptOut(t *testing.T) {
	base, err := yaml.Marshal(validConfig())
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(base, &document); err != nil {
		t.Fatal(err)
	}
	delete(document, "context_manager")
	if base, err = yaml.Marshal(document); err != nil {
		t.Fatal(err)
	}
	load := func(section string) (Config, error) {
		return Load(writeConfig(t, string(base)+section), testEnv)
	}

	for name, tt := range map[string]struct {
		section   string
		enabled   bool
		build     bool
		threshold int64
		codex     bool
	}{
		"codex":       {"context_manager:\n  codex: true\n", true, true, 2048, true},
		"codex only":  {"context_manager:\n  enabled: false\n  codex: true\n", false, false, 2048, false},
		"omitted":     {"", true, true, 2048, false},
		"empty":       {"context_manager:\n", true, true, 2048, false},
		"empty map":   {"context_manager: {}\n", true, true, 2048, false},
		"limits only": {"context_manager:\n  threshold_tokens: 4096\n", true, true, 4096, false},
		"true":        {"context_manager:\n  enabled: true\n", true, true, 2048, false},
		"false":       {"context_manager:\n  enabled: false\n", false, false, 2048, false},
		"client":      {"context_manager:\n  disabled_clients: [build-bot]\n", true, false, 2048, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := load(tt.section)
			if err != nil {
				t.Fatal(err)
			}
			mode := cfg.ContextManager
			if mode.EnabledByDefault() != tt.enabled || mode.EnabledForCodex() != tt.codex || mode.EnabledFor("build-bot") != tt.build || mode.EnabledFor("Build-Bot") != tt.enabled {
				t.Fatalf("policy = %+v", mode)
			}
			want := ContextManagerLimits{
				ThresholdTokens: tt.threshold, ReplacementTokens: 256, SearchTokens: 1024,
				Retention: 24 * time.Hour, MaxSourceBytes: 8 << 20, MaxSessionBytes: 64 << 20,
			}
			if mode.Limits() != want {
				t.Fatalf("limits = %+v, want %+v", mode.Limits(), want)
			}
		})
	}

	for _, section := range []string{
		"enabled: maybe", "enable: false", "disabled_clients: {a: b}", "disabled_clients: ['']",
		"threshold_tokens: 0", "replacement_tokens: -1", "search_tokens: 0", "retention: 0s",
		"max_source_bytes: 0", "max_session_bytes: -5", "replacement_tokens: 2048", "threshold_tokens: 256",
	} {
		if _, err := load("context_manager:\n  " + section + "\n"); err == nil {
			t.Errorf("%q was accepted", section)
		}
	}
	if _, err := load("context_mode:\n  enabled: false\n"); err == nil {
		t.Fatal("legacy context_mode was accepted")
	}
}

func TestCacheManagerDefaultsAndOptOut(t *testing.T) {
	base, err := yaml.Marshal(validConfig())
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(base, &document); err != nil {
		t.Fatal(err)
	}
	delete(document, "cache_manager")
	if base, err = yaml.Marshal(document); err != nil {
		t.Fatal(err)
	}
	load := func(section string) (Config, error) {
		return Load(writeConfig(t, string(base)+section), testEnv)
	}

	for name, tt := range map[string]struct {
		section string
		enabled bool
		claude  bool
	}{
		"omitted":   {"", true, true},
		"empty":     {"cache_manager:\n", true, true},
		"empty map": {"cache_manager: {}\n", true, true},
		"true":      {"cache_manager:\n  enabled: true\n", true, true},
		"false":     {"cache_manager:\n  enabled: false\n", false, false},
		"client":    {"cache_manager:\n  disabled_clients: [claude]\n", true, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := load(tt.section)
			if err != nil {
				t.Fatal(err)
			}
			manager := cfg.CacheManager
			if manager.EnabledByDefault() != tt.enabled || manager.EnabledFor("claude") != tt.claude || manager.EnabledFor("Claude") != tt.enabled {
				t.Fatalf("policy = %+v", manager)
			}
		})
	}

	for _, section := range []string{
		"enabled: maybe", "enable: false", "disabled_clients: {a: b}", "disabled_clients: ['']",
	} {
		if _, err := load("cache_manager:\n  " + section + "\n"); err == nil {
			t.Errorf("%q was accepted", section)
		}
	}
}
