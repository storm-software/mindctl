package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/upstreamauth"
	"gopkg.in/yaml.v3"
)

const (
	DefaultMaxBodyBytes     int64 = 16 << 20
	DefaultClientAuthHeader       = "Authorization"
)

// ProviderAuthMode selects exactly one source of upstream credentials.
type ProviderAuthMode string

const (
	ProviderAuthAPIKey                  ProviderAuthMode = "api_key"
	ProviderAuthOAuth                   ProviderAuthMode = "oauth"
	ProviderAuthChatGPTOAuthPassthrough ProviderAuthMode = "chatgpt_oauth_passthrough"
	ProviderAuthClaudeOAuthPassthrough  ProviderAuthMode = "claude_oauth_passthrough"
)

// Config is the complete gateway configuration loaded from YAML.
type Config struct {
	// ComputerID names this computer in log lines and in mindctl report. Empty
	// leaves it out.
	ComputerID string `yaml:"computer_id"`
	Debug      bool   `yaml:"debug"`
	// DebugBodies also saves the raw body of each failed request next to the
	// debug trace. It has no effect unless Debug is on.
	DebugBodies    bool                 `yaml:"debug_bodies"`
	Listen         string               `yaml:"listen"`
	ClientAuth     ClientAuthConfig     `yaml:"client_auth"`
	ClaudeMessages ClaudeMessagesConfig `yaml:"claude_messages"`
	Compression    CompressionConfig    `yaml:"compression"`
	ContextManager ContextManagerConfig `yaml:"context_manager"`
	CacheManager   CacheManagerConfig   `yaml:"cache_manager"`
	Savings        SavingsConfig        `yaml:"savings"`
	Classifier     ClassifierConfig     `yaml:"classifier"`
	SQLite         SQLiteConfig         `yaml:"sqlite"`
	Encryption     EncryptionConfig     `yaml:"encryption"`
	Routing        RoutingConfig        `yaml:"routing"`
	OAuth          OAuthConfig          `yaml:"oauth"`
	Management     ManagementConfig     `yaml:"management"`
	Plugins        PluginsConfig        `yaml:"plugins"`
	Home           HomeConfig           `yaml:"home"`
	Providers      []ProviderConfig     `yaml:"providers"`
	Models         []ModelConfig        `yaml:"models"`
	// Path is the file New was given. It is not part of the YAML document.
	Path string `yaml:"-"`
	// Version is the release of this build, which servers set up over SSH
	// install.
	Version string `yaml:"-"`
}

// CompressionConfig controls the locally managed compression sidecar. It is on
// unless Enabled is explicitly false.
type CompressionConfig struct {
	Enabled *bool  `yaml:"enabled"`
	Mode    string `yaml:"mode"`
}

// EnabledValue reports whether requests are compressed; it defaults to true.
func (c CompressionConfig) EnabledValue() bool { return c.Enabled == nil || *c.Enabled }

// Required reports whether requests must fail when they cannot be compressed.
// Only an explicit enabled: true asks for that; by default they are sent
// uncompressed.
func (c CompressionConfig) Required() bool { return c.Enabled != nil && *c.Enabled }

// ModeValue returns the configured proxy mode while keeping the empty mode
// backward-compatible with the default cache strategy.
func (c CompressionConfig) ModeValue() string {
	if c.Mode == "" {
		return "cache"
	}
	return c.Mode
}

// ContextManagerConfig controls keeping large tool results searchable outside the
// model prompt. It is on for Claude Code unless Enabled is explicitly false, and
// for Codex only when Codex is also set. Limits are pointers so an explicit zero is rejected instead of read as unset.
type ContextManagerConfig struct {
	Enabled *bool `yaml:"enabled"`
	// Codex installs the bridge for Codex. It is off by default because Codex
	// reads files through its shell, so few of its results can be shortened.
	Codex bool `yaml:"codex"`
	// DisabledClients lists authenticated client IDs that are exempt.
	DisabledClients   []string       `yaml:"disabled_clients"`
	ThresholdTokens   *int64         `yaml:"threshold_tokens"`
	ReplacementTokens *int64         `yaml:"replacement_tokens"`
	SearchTokens      *int64         `yaml:"search_tokens"`
	Retention         *time.Duration `yaml:"retention"`
	MaxSourceBytes    *int64         `yaml:"max_source_bytes"`
	// MaxSessionBytes bounds live source text per client, workspace and session.
	MaxSessionBytes *int64 `yaml:"max_session_bytes"`
}

// ContextManagerLimits are the configured context manager limits with defaults applied.
type ContextManagerLimits struct {
	ThresholdTokens, ReplacementTokens, SearchTokens int64
	Retention                                        time.Duration
	MaxSourceBytes, MaxSessionBytes                  int64
}

// EnabledByDefault reports the global setting.
func (c ContextManagerConfig) EnabledByDefault() bool { return c.Enabled == nil || *c.Enabled }

// EnabledForCodex reports whether Codex gets the bridge. Without one its tool
// results are always sent in full.
func (c ContextManagerConfig) EnabledForCodex() bool { return c.EnabledByDefault() && c.Codex }

// EnabledFor reports whether results from the authenticated client may be stored.
func (c ContextManagerConfig) EnabledFor(clientID string) bool {
	return c.EnabledByDefault() && !slices.Contains(c.DisabledClients, clientID)
}

// Limits returns the configured limits, using the default for each omitted one.
func (c ContextManagerConfig) Limits() ContextManagerLimits {
	return ContextManagerLimits{
		ThresholdTokens:   valueOr(c.ThresholdTokens, 2048),
		ReplacementTokens: valueOr(c.ReplacementTokens, 256),
		SearchTokens:      valueOr(c.SearchTokens, 1024),
		Retention:         valueOr(c.Retention, 24*time.Hour),
		MaxSourceBytes:    valueOr(c.MaxSourceBytes, 8<<20),
		MaxSessionBytes:   valueOr(c.MaxSessionBytes, 64<<20),
	}
}

func valueOr[T any](value *T, fallback T) T {
	if value == nil {
		return fallback
	}
	return *value
}

func (c ContextManagerConfig) validate() error {
	limits := c.Limits()
	var errs []error
	if min(limits.ThresholdTokens, limits.ReplacementTokens, limits.SearchTokens, int64(limits.Retention), limits.MaxSourceBytes, limits.MaxSessionBytes) <= 0 {
		errs = append(errs, errors.New("context_manager limits must be positive"))
	}
	if limits.ReplacementTokens >= limits.ThresholdTokens {
		errs = append(errs, errors.New("context_manager replacement_tokens must be below threshold_tokens"))
	}
	if slices.Contains(c.DisabledClients, "") {
		errs = append(errs, errors.New("context_manager disabled_clients must not contain an empty client ID"))
	}
	return errors.Join(errs...)
}

// CacheManagerConfig controls the mindctl-cache-manager plugin and hooks that
// keep provider prompt caches warm. It is on unless Enabled is explicitly false.
type CacheManagerConfig struct {
	Enabled *bool `yaml:"enabled"`
	// DisabledClients lists harness IDs (claude, codex) that are exempt.
	DisabledClients []string `yaml:"disabled_clients"`
}

// EnabledByDefault reports the global setting.
func (c CacheManagerConfig) EnabledByDefault() bool { return c.Enabled == nil || *c.Enabled }

// EnabledFor reports whether cache manager may run for the named client.
func (c CacheManagerConfig) EnabledFor(clientID string) bool {
	return c.EnabledByDefault() && !slices.Contains(c.DisabledClients, clientID)
}

func (c CacheManagerConfig) validate() error {
	if slices.Contains(c.DisabledClients, "") {
		return errors.New("cache_manager disabled_clients must not contain an empty client ID")
	}
	return nil
}

// SavingsConfig controls how token usage savings are estimated. BaselineModel
// is the configured model ID that automatically routed requests are compared
// against; empty uses the highest-tier model eligible for automatic routing.
type SavingsConfig struct {
	BaselineModel string `yaml:"baseline_model"`
}

// ClientAuthConfig configures gateway authentication using a referenced secret,
// a rotating token file, an external introspection endpoint, or any combination.
type ClientAuthConfig struct {
	TokenEnv string `yaml:"token_env"`
	// TokenFile names a file holding a gateway token. It is read on every
	// request, so a token rotated in place is used without a restart; the token
	// it replaced keeps working for an hour.
	TokenFile     string              `yaml:"token_file"`
	Header        string              `yaml:"header"`
	MaxBodyBytes  int64               `yaml:"max_body_bytes"`
	Introspection IntrospectionConfig `yaml:"introspection"`
}

// IntrospectionConfig checks gateway credentials with an RFC 7662 endpoint.
// Mindctl authenticates to it with HTTP Basic client credentials.
type IntrospectionConfig struct {
	URL             string `yaml:"url"`
	ClientID        string `yaml:"client_id"`
	ClientSecretEnv string `yaml:"client_secret_env"`
	// ClientSecretFile, instead of ClientSecretEnv, names a file holding the
	// secret. It is read on every introspection call, so a key rotated in place
	// is used without a restart.
	ClientSecretFile string `yaml:"client_secret_file"`
	// Audience, when set, must appear in the introspection response's aud.
	Audience string `yaml:"audience"`
	// CacheTTL bounds how long an active answer is reused, which is also how
	// long a revoked credential keeps working. Zero uses one minute.
	CacheTTL time.Duration `yaml:"cache_ttl"`
}

// Enabled reports whether any introspection field is set.
func (c IntrospectionConfig) Enabled() bool { return c != IntrospectionConfig{} }

// CacheTTLValue returns the configured cache lifetime or the one-minute default.
func (c IntrospectionConfig) CacheTTLValue() time.Duration {
	if c.CacheTTL == 0 {
		return time.Minute
	}
	return c.CacheTTL
}

type ClaudeMessagesConfig struct {
	Enabled bool `yaml:"enabled"`
}

// HeaderName returns the configured gateway credential header while retaining
// Authorization as the backward-compatible default.
func (c ClientAuthConfig) HeaderName() string {
	if c.Header == "" {
		return DefaultClientAuthHeader
	}
	return c.Header
}

// ClassifierConfig configures the provider-neutral classifier endpoint using a
// referenced bearer token. Application wiring is responsible for resolving the
// token from TokenEnv exactly once during startup.
type ClassifierConfig struct {
	Endpoint   string        `yaml:"endpoint"`
	TokenEnv   string        `yaml:"token_env"`
	Timeout    time.Duration `yaml:"timeout"`
	MaxRetries int           `yaml:"max_retries"`
}

// SQLiteConfig controls local durable storage. Zero retention means unlimited
// and starts no retention maintenance. For finite retention, a zero maintenance
// interval uses the application's bounded default; nonzero intervals are Go
// duration strings such as "15m".
type SQLiteConfig struct {
	Path                         string        `yaml:"path"`
	Retention                    time.Duration `yaml:"retention"`
	RetentionMaintenanceInterval time.Duration `yaml:"retention_maintenance_interval"`
}

// EncryptionConfig maps key IDs to environment-variable names.
type EncryptionConfig struct {
	ActiveKeyID string            `yaml:"active_key_id"`
	Keys        map[string]string `yaml:"keys"`
}

// RoutingConfig supplies the immutable deterministic routing policy. Dollar
// values are USD, probability values are fractions in [0, 1], and durations
// use Go duration strings such as "500ms" or "2s". Zero cost/limit values
// disable the corresponding budget or penalty; zero MinClassifierConfidence uses
// every tier the classifier picks.
type RoutingConfig struct {
	// Enabled turns automatic model selection on; it defaults to true. When
	// false every request keeps the model it names, mindctl-auto is neither
	// listed nor accepted, and the classifier and tier bounds are unused.
	Enabled                    *bool               `yaml:"enabled"`
	MinTier                    string              `yaml:"min_tier"`
	MaxTier                    string              `yaml:"max_tier"`
	SafeFallbackTier           string              `yaml:"safe_fallback_tier"`
	FailureEscalationCostUSD   float64             `yaml:"failure_escalation_cost_usd"`
	LatencyPenaltyUSDPerSecond float64             `yaml:"latency_penalty_usd_per_second"`
	MinSuccessProbability      float64             `yaml:"min_success_probability"`
	MaxDirectCostUSD           float64             `yaml:"max_direct_cost_usd"`
	MaxExpectedCostUSD         float64             `yaml:"max_expected_cost_usd"`
	MaxLatency                 time.Duration       `yaml:"max_latency"`
	MinClassifierConfidence    float64             `yaml:"min_classifier_confidence"`
	ReasoningFloors            []SignalFloorConfig `yaml:"reasoning_floors"`
	CodingFloors               []SignalFloorConfig `yaml:"coding_floors"`
	RiskFloors                 []SignalFloorConfig `yaml:"risk_floors"`
	UnderspecificationFloors   []SignalFloorConfig `yaml:"underspecification_floors"`
	// ExpectedOutputTokens ranks candidates by this output size when no
	// session usage has been observed. Zero keeps the legacy max_tokens estimate.
	ExpectedOutputTokens int64                `yaml:"expected_output_tokens"`
	Session              SessionConfig        `yaml:"session"`
	Accounts             AccountRoutingConfig `yaml:"accounts"`
	Aliases              []AliasConfig        `yaml:"aliases"`
}

// EnabledValue reports whether Mindctl may choose models; it defaults to true.
func (c RoutingConfig) EnabledValue() bool { return c.Enabled == nil || *c.Enabled }

// OAuthConfig points at the local directory of account auth files.
// An empty AuthDir means the caller has not chosen one; the serve command
// fills the user-config default. Secrets in that directory are never copied
// into this struct.
type OAuthConfig struct {
	AuthDir string `yaml:"auth_dir"`
}

// AccountRoutingConfig is the named-model account pool policy.
// Zero values are not defaults; accounts.Settings.Normalize applies those
// when a pool is built. An empty strategy is valid.
type AccountRoutingConfig struct {
	Strategy            string        `yaml:"strategy"`
	SessionAffinity     bool          `yaml:"session_affinity"`
	SessionAffinityTTL  time.Duration `yaml:"session_affinity_ttl"`
	Subagents           *bool         `yaml:"subagents"`
	RebindOn            string        `yaml:"rebind_on"`
	RequestRetry        *int          `yaml:"request_retry"`
	MaxRetryCredentials int           `yaml:"max_retry_credentials"`
	MaxRetryInterval    time.Duration `yaml:"max_retry_interval"`
	DisableCooling      bool          `yaml:"disable_cooling"`
	ForceModelPrefix    bool          `yaml:"force_model_prefix"`
}

// AliasConfig maps a client model name to one catalog model.
type AliasConfig struct {
	Name     string `yaml:"name"`
	Alias    string `yaml:"alias"`
	Provider string `yaml:"provider"`
}

// ManagementConfig exposes the authenticated control API when Enabled.
type ManagementConfig struct {
	Enabled  bool       `yaml:"enabled"`
	TokenEnv string     `yaml:"token_env"`
	OIDC     OIDCConfig `yaml:"oidc"`
	// AllowedOrigins lists dashboards hosted on other origins, such as
	// `mindctl dashboard serve` on another machine, that may call the
	// management API and OIDC sign-in from the browser. Empty keeps them
	// same-origin only.
	AllowedOrigins []string      `yaml:"allowed_origins"`
	Control        ControlConfig `yaml:"control"`
}

// ControlConfig lets clients of the management API run coding harnesses such
// as Claude Code and Codex on this machine. It is off by default because it
// lets anyone with management access run commands as the user mindctl runs as.
type ControlConfig struct {
	Enabled bool `yaml:"enabled"`
	// RoutedThreads also shows the conversations of programs that use this
	// router as threads, to everyone with management access.
	RoutedThreads bool `yaml:"routed_threads"`
	// Harnesses adds agents that speak the Agent Client Protocol on their
	// standard input and output, beside the built-in ones.
	Harnesses []HarnessConfig `yaml:"harnesses"`
	// UsageMaxAge is how old a subscription's reported usage may be when a
	// scheduled task checks it. Zero is 15 minutes.
	UsageMaxAge time.Duration `yaml:"usage_max_age"`
	// UsageSources are the providers, openai, anthropic or cursor, that a
	// scheduled task may ask how much of a subscription is used. It uses the endpoint of
	// the provider's own CLI, which is not a documented API. For a Claude login
	// that is not mindctl's own, it runs Claude Code with a tiny prompt instead.
	// With cursor, the plan of the cursor-agent provider is read every five
	// minutes, only to report it: tasks cannot wait for it.
	UsageSources []string `yaml:"usage_sources"`
	// A2A lets other agents use the threads of this machine.
	A2A A2AConfig `yaml:"a2a"`
}

// A2AConfig serves threads over the Agent2Agent protocol to clients with
// management access. It also lets the agents that mindctl starts read and
// message every thread of the machine, and not only their own workers. It is
// off by default because it is another way to run commands here.
type A2AConfig struct {
	Enabled bool `yaml:"enabled"`
	// Devices lets those agents also start, read and message threads on the
	// machines that are paired with this one.
	Devices bool `yaml:"devices"`
}

// HarnessConfig is an agent that harness control starts as a command, or an
// agent elsewhere that speaks the Agent2Agent protocol.
type HarnessConfig struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name"`
	// Command is the program and Args what puts it in ACP mode.
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
	// A2A is the address of an agent card, in place of a command. TokenEnv
	// names the variable with the bearer token for that agent, if it wants one.
	A2A      string `yaml:"a2a"`
	TokenEnv string `yaml:"token_env"`
	// Project is where that agent works, if it is a mindctl with several.
	Project string `yaml:"project"`
}

// OIDCConfig signs dashboard users in with an external OpenID Connect issuer
// and accepts its JWT access tokens on the management API.
type OIDCConfig struct {
	Issuer string `yaml:"issuer"`
	// ClientID is the dashboard's public client, which signs in with PKCE.
	ClientID string `yaml:"client_id"`
	// Audience is the resource identifier requested for, and required in, the
	// access token's aud. It must differ from ClientID so ID tokens are refused.
	Audience string `yaml:"audience"`
	// RequiredScope, when set, must appear in the access token's scope claim.
	RequiredScope string `yaml:"required_scope"`
}

// Enabled reports whether any OIDC field is set.
func (c OIDCConfig) Enabled() bool { return c != OIDCConfig{} }

// PluginsConfig loads optional executors and translators.
// The host stays disabled until Enabled is set, and a plugin cannot replace
// the classifier.
type PluginsConfig struct {
	Enabled bool   `yaml:"enabled"`
	Path    string `yaml:"path"`
}

// HomeConfig delegates named-model account choice when a bootstrap JWT is set.
// The classifier still chooses the model when the request does not name one.
type HomeConfig struct {
	Endpoint                string `yaml:"endpoint"`
	DisableClusterDiscovery bool   `yaml:"disable_cluster_discovery"`
	JWT                     string `yaml:"-"`
}

// Session defaults. MaxSessionHorizonTurns bounds how far ahead a sticky
// model is priced.
const (
	DefaultSessionIdleTTL       = time.Hour
	DefaultSessionHorizonTurns  = 3
	DefaultSessionCacheHitRatio = .8
	MaxSessionHorizonTurns      = 20
)

// SessionConfig controls routing affinity for stateless clients that identify
// their session, such as Claude Code and Codex. An omitted field uses its
// default, while an explicit zero is honored: a zero IdleTTL never expires.
type SessionConfig struct {
	Enabled              *bool         `yaml:"enabled"`
	IdleTTL              time.Duration `yaml:"idle_ttl"`
	HorizonTurns         int           `yaml:"horizon_turns"`
	DefaultCacheHitRatio float64       `yaml:"default_cache_hit_ratio"`
	idleTTLConfigured    bool
	horizonConfigured    bool
	hitRatioConfigured   bool
}

// UnmarshalYAML records which optional fields were present so explicit zeros
// are distinguishable from omitted defaults.
func (s *SessionConfig) UnmarshalYAML(value *yaml.Node) error {
	type plain SessionConfig
	var decoded plain
	if err := value.Decode(&decoded); err != nil {
		return err
	}
	*s = SessionConfig(decoded)
	for index := 0; index+1 < len(value.Content); index += 2 {
		switch value.Content[index].Value {
		case "idle_ttl":
			s.idleTTLConfigured = true
		case "horizon_turns":
			s.horizonConfigured = true
		case "default_cache_hit_ratio":
			s.hitRatioConfigured = true
		}
	}
	return nil
}

// EnabledValue reports whether session affinity is enabled; it defaults to true.
func (s SessionConfig) EnabledValue() bool { return s.Enabled == nil || *s.Enabled }

// IdleTTLValue returns how long an idle session keeps its pin and floor.
func (s SessionConfig) IdleTTLValue() time.Duration {
	if s.idleTTLConfigured || s.IdleTTL != 0 {
		return s.IdleTTL
	}
	return DefaultSessionIdleTTL
}

// HorizonTurnsValue returns how many future turns a sticky model is priced for.
func (s SessionConfig) HorizonTurnsValue() int {
	if s.horizonConfigured || s.HorizonTurns != 0 {
		return s.HorizonTurns
	}
	return DefaultSessionHorizonTurns
}

// DefaultCacheHitRatioValue returns the cache hit ratio assumed before a
// session has observed usage.
func (s SessionConfig) DefaultCacheHitRatioValue() float64 {
	if s.hitRatioConfigured || s.DefaultCacheHitRatio != 0 {
		return s.DefaultCacheHitRatio
	}
	return DefaultSessionCacheHitRatio
}

// SignalFloorConfig raises, but never lowers, the deterministic policy floor
// when a configured classifier signal reaches Threshold.
type SignalFloorConfig struct {
	Threshold float64 `yaml:"threshold"`
	Floor     string  `yaml:"floor"`
}

// ProviderConfig configures one provider endpoint and secret reference.
type ProviderConfig struct {
	ID        string `yaml:"id"`
	BaseURL   string `yaml:"base_url"`
	Auth      string `yaml:"auth"`
	APIKeyEnv string `yaml:"api_key_env"`
	// CredentialEnv names a gateway-held Claude subscription token (from
	// `claude setup-token`) used instead of any caller credential. Only valid
	// with claude_oauth_passthrough.
	CredentialEnv string `yaml:"credential_env"`
	// CredentialFile is an absolute path to a Codex auth.json whose ChatGPT
	// login is used instead of any caller credential. Only valid with
	// chatgpt_oauth_passthrough.
	CredentialFile string `yaml:"credential_file"`
	// Protocol selects the native adapter used for this provider. Empty keeps
	// the built-in protocol for openai, anthropic, gemini, deepseek, and meta.
	// openai-compatible covers subscription gateways such as OpenRouter.
	Protocol string `yaml:"protocol"`
	// Prefix limits the configured credential to model IDs with this prefix.
	Prefix string `yaml:"prefix"`
	// Bridge is the absolute path of the Cursor SDK Bridge executable, and Owner
	// the one gateway client whose Cursor account the key belongs to. Both are
	// only for the cursor-agent protocol.
	Bridge string `yaml:"bridge"`
	Owner  string `yaml:"owner"`
}

// ProtocolCursorAgent runs a local Cursor SDK agent for each request.
const ProtocolCursorAgent = "cursor-agent"

// UsageSourceCursor in usage_sources names the cursor-agent provider, whatever
// its ID is.
const UsageSourceCursor = "cursor"

// validateCursorAgent keeps a personal Cursor plan to its owner and to models
// that a request names.
func (cfg Config) validateCursorAgent() error {
	var errs []error
	agents := map[string]bool{}
	for _, provider := range cfg.Providers {
		if provider.Protocol != ProtocolCursorAgent {
			if provider.Bridge != "" || provider.Owner != "" {
				errs = append(errs, fmt.Errorf("provider %s: bridge and owner are only for protocol cursor-agent", provider.ID))
			}
			continue
		}
		agents[provider.ID] = true
		switch provider.ID {
		case "openai", "anthropic", "gemini", "deepseek", "meta":
			errs = append(errs, fmt.Errorf("provider %s cannot use protocol cursor-agent", provider.ID))
		}
		if provider.AuthMode() != ProviderAuthAPIKey {
			errs = append(errs, fmt.Errorf("provider %s: protocol cursor-agent needs auth api_key", provider.ID))
		}
		if provider.BaseURL != "" {
			errs = append(errs, fmt.Errorf("provider %s: protocol cursor-agent takes no base_url", provider.ID))
		}
		if !filepath.IsAbs(provider.Bridge) {
			errs = append(errs, fmt.Errorf("provider %s: bridge must be an absolute path", provider.ID))
		}
		if provider.Owner == "" {
			errs = append(errs, fmt.Errorf("provider %s: owner must name the client that the Cursor key belongs to", provider.ID))
		}
	}
	if len(agents) > 1 {
		errs = append(errs, errors.New("only one provider can use protocol cursor-agent"))
	}
	for _, model := range cfg.Models {
		if !agents[model.Provider] {
			continue
		}
		id, prefixed := strings.CutPrefix(model.ID, ProtocolCursorAgent+"/")
		if !prefixed || id == "" || id == "auto" || id == "auto-smart" || id == "default" {
			errs = append(errs, fmt.Errorf("model %s: use cursor-agent/ and the ID of one fixed SDK model", model.ID))
		}
		if !model.ExplicitOnly {
			errs = append(errs, fmt.Errorf("model %s: cursor-agent models need explicit_only: true", model.ID))
		}
	}
	return errors.Join(errs...)
}

// AuthMode returns the configured upstream authentication mode while retaining
// API keys as the backward-compatible default.
func (p ProviderConfig) AuthMode() ProviderAuthMode {
	if p.Auth == "" {
		return ProviderAuthAPIKey
	}
	return ProviderAuthMode(p.Auth)
}

// ModelConfig describes one configured provider model. InputPrice and
// OutputPrice are USD per million tokens; CachedInputPriceUSDPerMillion,
// CacheWriteInputPriceUSDPerMillion (Anthropic cache-creation input), and
// PerRequestPriceUSD make their units explicit. Zero MaxOutputTokens
// advertises no positive output capacity, and zero LatencyP95 means no
// latency prior.
type ModelConfig struct {
	ID                                string             `yaml:"id"`
	Provider                          string             `yaml:"provider"`
	Tier                              string             `yaml:"tier"`
	Capabilities                      []string           `yaml:"capabilities"`
	ContextWindow                     int                `yaml:"context_window"`
	MaxOutputTokens                   int                `yaml:"max_output_tokens"`
	Available                         bool               `yaml:"available"`
	ExplicitOnly                      bool               `yaml:"explicit_only"`
	InputPrice                        float64            `yaml:"input_price"`
	CachedInputPriceUSDPerMillion     float64            `yaml:"cached_input_price_usd_per_million"`
	CacheWriteInputPriceUSDPerMillion float64            `yaml:"cache_write_input_price_usd_per_million"`
	OutputPrice                       float64            `yaml:"output_price"`
	PerRequestPriceUSD                float64            `yaml:"per_request_price_usd"`
	LatencyP95                        time.Duration      `yaml:"latency_p95"`
	SuccessPrior                      float64            `yaml:"success_prior"`
	TaskSuccessPriors                 map[string]float64 `yaml:"task_success_priors"`
	cachedInputPriceConfigured        bool
	cacheWriteInputPriceConfigured    bool
}

// DefaultCacheWriteMultiplier prices cache writes relative to the input price
// when a model omits cache_write_input_price_usd_per_million. It matches
// Anthropic's five-minute cache-write rate and Weave Router's default.
const DefaultCacheWriteMultiplier = 1.25

// UnmarshalYAML keeps legacy catalogs compatible: an omitted cached input
// price means the ordinary input price and an omitted cache-write price means
// DefaultCacheWriteMultiplier times it, while an explicit zero remains a real
// configured price.
func (m *ModelConfig) UnmarshalYAML(value *yaml.Node) error {
	type plain ModelConfig
	var decoded plain
	if err := value.Decode(&decoded); err != nil {
		return err
	}
	*m = ModelConfig(decoded)
	for index := 0; index+1 < len(value.Content); index += 2 {
		switch value.Content[index].Value {
		case "cached_input_price_usd_per_million":
			m.cachedInputPriceConfigured = true
		case "cache_write_input_price_usd_per_million":
			m.cacheWriteInputPriceConfigured = true
		}
	}
	return nil
}

// CachedInputPrice returns the configured cached price or the input price for
// legacy catalog entries that omitted the optional cached-price field.
func (m ModelConfig) CachedInputPrice() float64 {
	if m.cachedInputPriceConfigured || m.CachedInputPriceUSDPerMillion != 0 {
		return m.CachedInputPriceUSDPerMillion
	}
	return m.InputPrice
}

// CacheWriteInputPrice returns the configured cache-write price or the input
// price scaled by DefaultCacheWriteMultiplier when the field was omitted.
func (m ModelConfig) CacheWriteInputPrice() float64 {
	if m.cacheWriteInputPriceConfigured || m.CacheWriteInputPriceUSDPerMillion != 0 {
		return m.CacheWriteInputPriceUSDPerMillion
	}
	return m.InputPrice * DefaultCacheWriteMultiplier
}

// ValidateCatalog checks provider and model identities without resolving
// runtime secrets, so offline catalog commands cannot persist invalid state.
func (cfg Config) ValidateCatalog() error {
	var errs []error
	providerIDs := make(map[string]struct{}, len(cfg.Providers))
	for _, provider := range cfg.Providers {
		if provider.ID == "" {
			errs = append(errs, errors.New("missing provider ID"))
			continue
		}
		if _, exists := providerIDs[provider.ID]; exists {
			errs = append(errs, fmt.Errorf("duplicate provider ID: %s", provider.ID))
			continue
		}
		providerIDs[provider.ID] = struct{}{}
	}

	modelIDs := make(map[string]struct{}, len(cfg.Models))
	for _, model := range cfg.Models {
		if model.ID == "" {
			errs = append(errs, errors.New("missing model ID"))
		} else if _, exists := modelIDs[model.ID]; exists {
			errs = append(errs, fmt.Errorf("duplicate model ID: %s", model.ID))
		} else {
			modelIDs[model.ID] = struct{}{}
		}
		if _, ok := providerIDs[model.Provider]; !ok {
			errs = append(errs, fmt.Errorf("model %s references missing provider %s", model.ID, model.Provider))
		}
	}
	if baseline := cfg.Savings.BaselineModel; baseline != "" {
		if _, ok := modelIDs[baseline]; !ok {
			errs = append(errs, fmt.Errorf("savings baseline references missing model %s", baseline))
		}
	}
	return errors.Join(errs...)
}

// Validate checks configuration and referenced environment variables without
// placing secret values in YAML. All independent faults are returned together.
func (cfg Config) Validate(getenv func(string) (string, bool)) error {
	var errs []error
	errs = append(errs, cfg.ValidateCatalog())
	if mode := cfg.Compression.ModeValue(); mode != "cache" && mode != "token" {
		errs = append(errs, fmt.Errorf("compression mode must be cache or token: %s", cfg.Compression.Mode))
	}

	errs = append(errs, cfg.ContextManager.validate())
	errs = append(errs, cfg.CacheManager.validate())

	requireEnv := func(label, name string) {
		value, ok := getenv(name)
		if name == "" || !ok || value == "" {
			errs = append(errs, fmt.Errorf("missing environment variable for %s: %s", label, name))
		}
	}

	// A token file or an external verifier makes the static token optional; one
	// that is still named must resolve.
	if cfg.ClientAuth.TokenEnv != "" || (cfg.ClientAuth.TokenFile == "" && !cfg.ClientAuth.Introspection.Enabled()) {
		requireEnv("client authentication", cfg.ClientAuth.TokenEnv)
	}
	if file := cfg.ClientAuth.TokenFile; file != "" {
		if token, err := os.ReadFile(file); err != nil || strings.TrimSpace(string(token)) == "" {
			errs = append(errs, fmt.Errorf("unreadable or empty client authentication token_file: %s", file))
		}
	}
	if introspection := cfg.ClientAuth.Introspection; introspection.Enabled() {
		if !validServiceURL(introspection.URL) {
			errs = append(errs, errors.New("invalid client authentication introspection url"))
		}
		if introspection.ClientID == "" {
			errs = append(errs, errors.New("client authentication introspection requires client_id"))
		}
		switch {
		case introspection.ClientSecretFile != "" && introspection.ClientSecretEnv != "":
			errs = append(errs, errors.New("client authentication introspection takes client_secret_env or client_secret_file, not both"))
		case introspection.ClientSecretFile != "":
			if secret, err := os.ReadFile(introspection.ClientSecretFile); err != nil || strings.TrimSpace(string(secret)) == "" {
				errs = append(errs, fmt.Errorf("unreadable or empty client authentication introspection client_secret_file: %s", introspection.ClientSecretFile))
			}
		default:
			requireEnv("client authentication introspection", introspection.ClientSecretEnv)
		}
		if introspection.CacheTTL < 0 {
			errs = append(errs, errors.New("client authentication introspection cache_ttl must not be negative"))
		}
	}
	clientAuthHeader := cfg.ClientAuth.HeaderName()
	if !validHeaderFieldName(clientAuthHeader) {
		errs = append(errs, errors.New("invalid client authentication header"))
	}
	if cfg.ClientAuth.MaxBodyBytes < 0 {
		errs = append(errs, errors.New("maximum body bytes must not be negative"))
	}
	if cfg.Routing.EnabledValue() {
		requireEnv("classifier", cfg.Classifier.TokenEnv)
		if !validServiceURL(cfg.Classifier.Endpoint) {
			errs = append(errs, errors.New("invalid classifier endpoint"))
		}
	}

	chatGPTOAuthConfigured := false
	claudeOAuthConfigured := false
	for _, provider := range cfg.Providers {
		switch provider.AuthMode() {
		case ProviderAuthAPIKey:
			requireEnv("provider "+provider.ID, provider.APIKeyEnv)
			if provider.CredentialEnv != "" || provider.CredentialFile != "" {
				errs = append(errs, fmt.Errorf("provider %s must not configure credential_env or credential_file with API keys", provider.ID))
			}
		case ProviderAuthChatGPTOAuthPassthrough:
			chatGPTOAuthConfigured = true
			if provider.ID != "openai" {
				errs = append(errs, fmt.Errorf("ChatGPT OAuth passthrough is only supported for openai provider: %s", provider.ID))
			}
			if provider.APIKeyEnv != "" {
				errs = append(errs, fmt.Errorf("provider %s must not configure api_key_env with ChatGPT OAuth passthrough", provider.ID))
			}
			if provider.CredentialEnv != "" {
				errs = append(errs, fmt.Errorf("provider %s must not configure credential_env with ChatGPT OAuth passthrough", provider.ID))
			}
			if provider.CredentialFile != "" && !filepath.IsAbs(provider.CredentialFile) {
				errs = append(errs, fmt.Errorf("provider %s credential_file must be an absolute path", provider.ID))
			}
		case ProviderAuthOAuth:
			if provider.APIKeyEnv != "" {
				requireEnv("provider "+provider.ID, provider.APIKeyEnv)
			}
			if provider.CredentialEnv != "" || provider.CredentialFile != "" {
				errs = append(errs, fmt.Errorf("provider %s must not configure credential_env or credential_file with oauth", provider.ID))
			}
		case ProviderAuthClaudeOAuthPassthrough:
			claudeOAuthConfigured = true
			if provider.ID != "anthropic" {
				errs = append(errs, fmt.Errorf("Claude OAuth passthrough is only supported for anthropic provider: %s", provider.ID))
			}
			if provider.APIKeyEnv != "" {
				errs = append(errs, fmt.Errorf("provider %s must not configure api_key_env with Claude OAuth passthrough", provider.ID))
			}
			if provider.CredentialFile != "" {
				errs = append(errs, fmt.Errorf("provider %s must not configure credential_file with Claude OAuth passthrough", provider.ID))
			}
			if provider.CredentialEnv != "" {
				requireEnv("provider "+provider.ID+" credential", provider.CredentialEnv)
			}
		default:
			errs = append(errs, fmt.Errorf("unknown provider authentication mode for %s: %s", provider.ID, provider.Auth))
		}
		if !validProviderProtocol(provider.Protocol) {
			errs = append(errs, fmt.Errorf("unknown protocol for provider %s: %s", provider.ID, provider.Protocol))
		}
		switch provider.ID {
		case "openai", "anthropic", "gemini", "deepseek", "meta":
		default:
			if provider.Protocol == "" {
				errs = append(errs, fmt.Errorf("provider %s requires a protocol", provider.ID))
			}
		}
	}
	if oidc := cfg.Management.OIDC; cfg.Management.Enabled && oidc.Enabled() {
		if cfg.Management.TokenEnv != "" {
			requireEnv("management", cfg.Management.TokenEnv)
		}
		if !validServiceURL(oidc.Issuer) {
			errs = append(errs, errors.New("invalid management oidc issuer"))
		}
		if oidc.ClientID == "" || oidc.Audience == "" {
			errs = append(errs, errors.New("management oidc requires client_id and audience"))
		} else if oidc.ClientID == oidc.Audience {
			errs = append(errs, errors.New("management oidc audience must differ from client_id"))
		}
	} else if cfg.Management.Enabled {
		requireEnv("management", cfg.Management.TokenEnv)
	}
	harnessIDs := map[string]bool{"claude": true, "codex": true, "cursor": true, "opencode": true}
	for _, harness := range cfg.Management.Control.Harnesses {
		if harness.ID == "" || (harness.Command == "") == (harness.A2A == "") || harnessIDs[harness.ID] {
			errs = append(errs, fmt.Errorf("management control harness %q needs an id of its own, and either a command or a2a", harness.ID))
		}
		if harness.A2A != "" && !validServiceURL(harness.A2A) {
			errs = append(errs, fmt.Errorf("management control harness %q: a2a must be the URL of an agent card", harness.ID))
		}
		if harness.TokenEnv != "" {
			if harness.A2A == "" {
				errs = append(errs, fmt.Errorf("management control harness %q: token_env is for a2a only", harness.ID))
			}
			requireEnv("management control harness "+harness.ID, harness.TokenEnv)
		}
		if harness.Project != "" && harness.A2A == "" {
			errs = append(errs, fmt.Errorf("management control harness %q: project is for a2a only", harness.ID))
		}
		harnessIDs[harness.ID] = true
	}
	if cfg.Management.Control.UsageMaxAge < 0 {
		errs = append(errs, errors.New("management control usage_max_age must not be negative"))
	}
	for _, source := range cfg.Management.Control.UsageSources {
		switch source {
		case "openai", "anthropic":
		case UsageSourceCursor:
			if !slices.ContainsFunc(cfg.Providers, func(p ProviderConfig) bool { return p.Protocol == ProtocolCursorAgent }) {
				errs = append(errs, errors.New("management control usage_sources: cursor needs a provider with protocol cursor-agent"))
			}
		default:
			errs = append(errs, fmt.Errorf("management control usage_sources: %q is not openai, anthropic or cursor", source))
		}
	}
	if cfg.Management.Control.RoutedThreads && !cfg.Management.Control.Enabled {
		errs = append(errs, errors.New("management control routed_threads requires control to be enabled"))
	}
	if cfg.Management.Control.A2A.Enabled && !cfg.Management.Control.Enabled {
		errs = append(errs, errors.New("management control a2a requires control to be enabled"))
	}
	if cfg.Management.Control.A2A.Devices && !cfg.Management.Control.A2A.Enabled {
		errs = append(errs, errors.New("management control a2a devices requires a2a to be enabled"))
	}
	if cfg.Management.Control.Enabled && !cfg.Management.Enabled {
		errs = append(errs, errors.New("management control requires management to be enabled"))
	}
	for _, origin := range cfg.Management.AllowedOrigins {
		if _, err := ParseOrigin(origin); err != nil {
			errs = append(errs, fmt.Errorf("management allowed_origins: %w", err))
		}
	}
	if chatGPTOAuthConfigured && (strings.EqualFold(clientAuthHeader, "Authorization") || strings.EqualFold(clientAuthHeader, "ChatGPT-Account-Id")) {
		errs = append(errs, fmt.Errorf("client authentication header %s conflicts with ChatGPT OAuth", clientAuthHeader))
	}
	if claudeOAuthConfigured && strings.EqualFold(clientAuthHeader, upstreamauth.ClaudeTokenHeader) {
		errs = append(errs, fmt.Errorf("client authentication header %s conflicts with Claude OAuth", clientAuthHeader))
	}
	if cfg.ClaudeMessages.Enabled {
		if strings.EqualFold(clientAuthHeader, "Authorization") {
			errs = append(errs, errors.New("Claude Messages requires a separate client authentication header instead of Authorization"))
		}
		if !claudeOAuthConfigured {
			errs = append(errs, errors.New("Claude Messages requires an Anthropic Claude OAuth passthrough provider"))
		}
	}

	for keyID, envName := range cfg.Encryption.Keys {
		value, ok := getenv(envName)
		if envName == "" || !ok || value == "" {
			errs = append(errs, fmt.Errorf("missing environment variable for encryption key %s: %s", keyID, envName))
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(value)
		if err != nil || len(decoded) != 32 {
			errs = append(errs, fmt.Errorf("encryption key %s must be a base64-encoded 32-byte value", keyID))
		}
	}
	if cfg.Encryption.ActiveKeyID == "" {
		errs = append(errs, errors.New("missing active encryption key ID"))
	} else if _, ok := cfg.Encryption.Keys[cfg.Encryption.ActiveKeyID]; !ok {
		errs = append(errs, fmt.Errorf("missing encryption key reference for active key %s", cfg.Encryption.ActiveKeyID))
	}

	// Tier bounds may be omitted when nothing is routed.
	tierRequired := func(tier string) bool { return tier != "" || cfg.Routing.EnabledValue() }
	minRank, minOK := tierRank(cfg.Routing.MinTier)
	if !minOK && tierRequired(cfg.Routing.MinTier) {
		errs = append(errs, fmt.Errorf("unknown tier for min_tier: %s", cfg.Routing.MinTier))
	}
	maxRank, maxOK := tierRank(cfg.Routing.MaxTier)
	if !maxOK && tierRequired(cfg.Routing.MaxTier) {
		errs = append(errs, fmt.Errorf("unknown tier for max_tier: %s", cfg.Routing.MaxTier))
	}
	safeFallback := cfg.Routing.SafeFallbackTier
	if safeFallback == "" {
		safeFallback = "T4"
	}
	if _, ok := tierRank(safeFallback); !ok {
		errs = append(errs, fmt.Errorf("unknown tier for safe_fallback_tier: %s", safeFallback))
	}
	if minOK && maxOK && minRank > maxRank {
		errs = append(errs, fmt.Errorf("min_tier %s exceeds max_tier %s", cfg.Routing.MinTier, cfg.Routing.MaxTier))
	}
	if cfg.SQLite.Retention < 0 {
		errs = append(errs, errors.New("SQLite retention must not be negative"))
	}
	if cfg.SQLite.RetentionMaintenanceInterval < 0 {
		errs = append(errs, errors.New("SQLite retention maintenance interval must not be negative"))
	}
	if cfg.Classifier.Timeout < 0 {
		errs = append(errs, errors.New("classifier timeout must not be negative"))
	}
	if cfg.Classifier.MaxRetries < 0 {
		errs = append(errs, errors.New("classifier max retries must not be negative"))
	}
	validateRouting := func() {
		for _, value := range []struct {
			name  string
			value float64
		}{
			{"failure escalation cost", cfg.Routing.FailureEscalationCostUSD},
			{"latency penalty", cfg.Routing.LatencyPenaltyUSDPerSecond},
			{"maximum direct cost", cfg.Routing.MaxDirectCostUSD},
			{"maximum expected cost", cfg.Routing.MaxExpectedCostUSD},
		} {
			if !nonnegativeFinite(value.value) {
				errs = append(errs, fmt.Errorf("%s must be finite and nonnegative", value.name))
			}
		}
		for _, value := range []struct {
			name  string
			value float64
		}{
			{"minimum success probability", cfg.Routing.MinSuccessProbability},
			{"minimum classifier confidence", cfg.Routing.MinClassifierConfidence},
		} {
			if !probability(value.value) {
				errs = append(errs, fmt.Errorf("%s must be finite and in [0, 1]", value.name))
			}
		}
		if cfg.Routing.MaxLatency < 0 {
			errs = append(errs, errors.New("maximum latency must not be negative"))
		}
		if cfg.Routing.ExpectedOutputTokens < 0 {
			errs = append(errs, errors.New("routing expected_output_tokens must not be negative"))
		}
		session := cfg.Routing.Session
		if session.IdleTTL < 0 {
			errs = append(errs, errors.New("routing session idle_ttl must not be negative"))
		}
		if session.HorizonTurns < 0 || session.HorizonTurns > MaxSessionHorizonTurns {
			errs = append(errs, fmt.Errorf("routing session horizon_turns must be in [0, %d]", MaxSessionHorizonTurns))
		}
		if !probability(session.DefaultCacheHitRatio) {
			errs = append(errs, errors.New("routing session default_cache_hit_ratio must be finite and in [0, 1]"))
		}
		switch cfg.Routing.Accounts.Strategy {
		case "", "round-robin", "weighted-round-robin", "fill-first":
		default:
			errs = append(errs, fmt.Errorf("unknown account routing strategy: %s", cfg.Routing.Accounts.Strategy))
		}
		switch cfg.Routing.Accounts.RebindOn {
		case "", "any", "quota":
		default:
			errs = append(errs, fmt.Errorf("unknown account rebind mode: %s", cfg.Routing.Accounts.RebindOn))
		}
		if cfg.Routing.Accounts.SessionAffinityTTL < 0 {
			errs = append(errs, errors.New("account session affinity ttl must not be negative"))
		}
		if cfg.Routing.Accounts.RequestRetry != nil && *cfg.Routing.Accounts.RequestRetry < 0 {
			errs = append(errs, errors.New("account request retry must not be negative"))
		}
		if cfg.Routing.Accounts.MaxRetryCredentials < 0 {
			errs = append(errs, errors.New("account max retry credentials must not be negative"))
		}
		if cfg.Routing.Accounts.MaxRetryInterval < 0 {
			errs = append(errs, errors.New("account max retry interval must not be negative"))
		}
		aliases := make(map[string]struct{}, len(cfg.Routing.Aliases))
		for _, alias := range cfg.Routing.Aliases {
			if alias.Name == "" || alias.Alias == "" {
				errs = append(errs, errors.New("model alias requires name and alias"))
				continue
			}
			if _, exists := aliases[alias.Alias]; exists {
				errs = append(errs, fmt.Errorf("duplicate model alias: %s", alias.Alias))
			}
			aliases[alias.Alias] = struct{}{}
			if !aliasModelExists(cfg, alias.Name) {
				errs = append(errs, fmt.Errorf("model alias %s references missing model %s", alias.Alias, alias.Name))
			}
			if alias.Provider != "" && !catalogHasProvider(cfg, alias.Provider) {
				errs = append(errs, fmt.Errorf("model alias %s references missing provider %s", alias.Alias, alias.Provider))
			}
		}
		for _, rules := range []struct {
			name  string
			rules []SignalFloorConfig
		}{
			{"reasoning", cfg.Routing.ReasoningFloors},
			{"coding", cfg.Routing.CodingFloors},
			{"risk", cfg.Routing.RiskFloors},
			{"underspecification", cfg.Routing.UnderspecificationFloors},
		} {
			for _, rule := range rules.rules {
				if !nonnegativeFinite(rule.Threshold) {
					errs = append(errs, fmt.Errorf("%s signal threshold must be finite and nonnegative", rules.name))
				}
				if _, ok := tierRank(rule.Floor); !ok {
					errs = append(errs, fmt.Errorf("unknown %s signal floor tier: %s", rules.name, rule.Floor))
				}
			}
		}
	}
	validateRouting()
	errs = append(errs, cfg.validateCursorAgent())

	for _, model := range cfg.Models {
		if _, ok := tierRank(model.Tier); !ok {
			errs = append(errs, fmt.Errorf("unknown tier for model %s: %s", model.ID, model.Tier))
		}
		for _, value := range []struct {
			name  string
			value float64
		}{
			{"input price", model.InputPrice},
			{"cached input price", model.CachedInputPrice()},
			{"cache write input price", model.CacheWriteInputPrice()},
			{"output price", model.OutputPrice},
			{"per-request price", model.PerRequestPriceUSD},
		} {
			if value.value < 0 {
				errs = append(errs, fmt.Errorf("negative %s for model %s", value.name, model.ID))
				continue
			}
			if !nonnegativeFinite(value.value) {
				errs = append(errs, fmt.Errorf("%s for model %s must be finite and nonnegative", value.name, model.ID))
			}
		}
		if model.ContextWindow < 0 {
			errs = append(errs, fmt.Errorf("context window for model %s must not be negative", model.ID))
		}
		if model.MaxOutputTokens < 0 {
			errs = append(errs, fmt.Errorf("maximum output tokens for model %s must not be negative", model.ID))
		}
		if model.LatencyP95 < 0 {
			errs = append(errs, fmt.Errorf("P95 latency for model %s must not be negative", model.ID))
		}
		if !probability(model.SuccessPrior) {
			errs = append(errs, fmt.Errorf("success prior for model %s must be finite and in [0, 1]", model.ID))
		}
		for task, prior := range model.TaskSuccessPriors {
			if !probability(prior) {
				errs = append(errs, fmt.Errorf("success prior for model %s task %s must be finite and in [0, 1]", model.ID, task))
			}
		}
	}

	return errors.Join(errs...)
}

func validProviderProtocol(protocol string) bool {
	switch protocol {
	case "", "openai", "openai-compatible", "codex", "anthropic", "gemini", ProtocolCursorAgent:
		return true
	default:
		return false
	}
}

func aliasModelExists(cfg Config, id string) bool {
	for _, model := range cfg.Models {
		if model.ID == id {
			return true
		}
	}
	return false
}

func validServiceURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && !strings.Contains(raw, "#")
}

// ParseOrigin returns the canonical form of an exact browser origin
// (scheme://host[:port]) that browsers send in the Origin header. Plain HTTP
// is accepted only for loopback hosts, since anything served over it can be
// altered to steal the management token.
func ParseOrigin(raw string) (string, error) {
	return parseOrigin(raw, isLoopbackHost, "a loopback address")
}

// ParseRouter returns the canonical form of the URL at which a machine joins
// a router. Besides what ParseOrigin accepts, that is plain HTTP to a
// Cloudflare Mesh IP: Mesh encrypts it. Whoever connects must check that the
// connection does go over Mesh.
func ParseRouter(raw string) (string, error) {
	return parseOrigin(raw, func(host string) bool {
		return isLoopbackHost(host) || IsMeshIP(net.ParseIP(host))
	}, "a loopback address or a Cloudflare Mesh IP")
}

// meshIPs is the range from which Cloudflare Mesh gives machines an address.
var meshIPs = net.IPNet{IP: net.IPv4(100, 96, 0, 0).To4(), Mask: net.CIDRMask(12, 32)}

// IsMeshIP reports whether ip is in the range of Cloudflare Mesh.
func IsMeshIP(ip net.IP) bool { return meshIPs.Contains(ip) }

func parseOrigin(raw string, plainHTTP func(host string) bool, unless string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(raw, "/") {
		return "", fmt.Errorf("%q is not an origin such as https://dashboard.example.com", raw)
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme == "http" && !plainHTTP(host) {
		return "", fmt.Errorf("%q must use https unless it is %s", raw, unless)
	}
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return u.Scheme + "://" + host, nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func nonnegativeFinite(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func probability(value float64) bool {
	return nonnegativeFinite(value) && value <= 1
}

func validHeaderFieldName(name string) bool {
	if name == "" {
		return false
	}
	for index := range len(name) {
		character := name[index]
		if ('a' <= character && character <= 'z') || ('A' <= character && character <= 'Z') ||
			('0' <= character && character <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", rune(character)) {
			continue
		}
		return false
	}
	return true
}

func tierRank(tier string) (int, bool) {
	switch tier {
	case "T0":
		return 0, true
	case "T1":
		return 1, true
	case "T2":
		return 2, true
	case "T3":
		return 3, true
	case "T4":
		return 4, true
	case "T5":
		return 5, true
	case "T6":
		return 6, true
	default:
		return 0, false
	}
}
