// Package executor composes routing, conversations, and provider adapters for
// one durable non-streaming gateway attempt.
package executor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/storm-software/mindctl/internal/accounts"
	"github.com/storm-software/mindctl/internal/classifier"
	"github.com/storm-software/mindctl/internal/compression"
	"github.com/storm-software/mindctl/internal/contextmode"
	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/limits"
	"github.com/storm-software/mindctl/internal/provider"
	"github.com/storm-software/mindctl/internal/router"
	"github.com/storm-software/mindctl/internal/upstreamauth"
)

const automaticModel = inference.AutomaticModel

// Input is the fully authenticated, canonical request plus the immutable
// routing snapshot supplied by application wiring. Features may add gateway
// requirements that are not represented in the portable request, such as a
// provider-hosted tool type.
type Input struct {
	ClientID                                  string
	RequiredProvider                          string
	Request                                   inference.Request
	Models                                    []domain.Model
	Features                                  domain.RequestFeatures
	MinTier, MaxTier                          *domain.Tier
	SafeFallbackTier                          domain.Tier
	AllowEscalation                           *bool
	ProviderCredentials, ProviderAvailability map[string]bool
	// SavingsBaseline is the configured model ID automatically routed
	// requests are priced against; empty uses the savings package default.
	SavingsBaseline string
	// ExpectedOutputTokens ranks candidates by this output size until a
	// session has observed one; zero keeps the max_tokens worst case.
	ExpectedOutputTokens int64
	// Session prices a session-bound request's model over future turns.
	Session SessionSettings
	// AccountSessionKey binds a named model to an account. It is independent
	// of the automatic routing-session model pin.
	AccountSessionKey, ParentSessionKey string
	Guardian                            bool
}

// SessionSettings configures how session-bound requests are priced.
// DefaultCacheHitRatio applies until a session has observed usage.
type SessionSettings struct {
	HorizonTurns         int
	DefaultCacheHitRatio float64
}

// Service owns no provider or storage state; its dependencies are injected so
// selection stays deterministic and provider I/O remains testable.
type Service struct {
	classifier    classifier.Classifier
	policy        *router.Policy
	providers     *provider.Registry
	conversations conversation.Service
	compressor    atomic.Pointer[compression.Compressor]
	contexts      *contextmode.Store
	logger        *slog.Logger
	selector      accounts.Selector
	aliases       []accounts.Alias
	protocols     func(string) (provider.Provider, bool)
	billing       map[string]string
	recordLimits  func(providerID, accountID string, windows []limits.Window)
	observe       func(inference.Exchange)
	// routingDisabled serves every request with exactly the model it names.
	routingDisabled bool
	// compressionOptional sends the original request when compression fails.
	compressionOptional atomic.Bool
	compressionBypassed atomic.Bool
}

// New composes the dependencies needed for one routed execution path.
func New(
	classifier classifier.Classifier,
	policy *router.Policy,
	providers *provider.Registry,
	conversations conversation.Service,
) *Service {
	return NewWithCompressor(classifier, policy, providers, conversations, nil, nil)
}

// NewWithLogger composes the execution path with optional content-safe debug tracing.
func NewWithLogger(
	classifier classifier.Classifier,
	policy *router.Policy,
	providers *provider.Registry,
	conversations conversation.Service,
	logger *slog.Logger,
) *Service {
	return NewWithCompressor(classifier, policy, providers, conversations, nil, logger)
}

// NewWithCompressor composes the execution path with optional managed
// compression.
func NewWithCompressor(
	classifier classifier.Classifier,
	policy *router.Policy,
	providers *provider.Registry,
	conversations conversation.Service,
	compressor compression.Compressor,
	logger *slog.Logger,
) *Service {
	s := &Service{
		classifier: classifier, policy: policy, providers: providers,
		conversations: conversations, logger: logger,
	}
	s.SetCompressor(compressor)
	return s
}

// SetCompressor replaces what compresses requests, also while requests run. Nil
// sends them as they are.
func (s *Service) SetCompressor(compressor compression.Compressor) {
	if s == nil {
		return
	}
	if compressor == nil {
		s.compressor.Store(nil)
		s.compressionBypassed.Store(false)
		return
	}
	s.compressor.Store(&compressor)
}

// SetAccountRouting installs named-model account selection. A nil selector
// leaves named models on the single configured credential.
func (s *Service) SetAccountRouting(selector accounts.Selector, aliases []accounts.Alias) {
	if s == nil {
		return
	}
	s.selector = selector
	s.aliases = append([]accounts.Alias(nil), aliases...)
}

// SetRoutingEnabled controls whether the service may choose models. It is on by
// default; when off, automatic requests are rejected and named requests ignore
// tier bounds, conversation floors, and escalation.
func (s *Service) SetRoutingEnabled(enabled bool) {
	if s != nil {
		s.routingDisabled = !enabled
	}
}

// SetCompressionOptional controls what happens when compression fails: when
// optional, the original request is sent; otherwise, the default, it fails.
func (s *Service) SetCompressionOptional(optional bool) {
	if s != nil {
		s.compressionOptional.Store(optional)
	}
}

// CompressionBypassed reports whether the latest request that should have been
// compressed was sent uncompressed because compression failed.
func (s *Service) CompressionBypassed() bool { return s.compressionBypassed.Load() }

// checkPinned refuses what would not select an account, for a request that is
// bound to one.
func (s *Service) checkPinned(ctx context.Context, in Input) error {
	if _, pinned := accounts.Only(ctx); pinned && (s.selector == nil || !namedModel(in.Request.Model)) {
		return inference.Invalid("model", "a thread that is bound to an account needs a named model")
	}
	return nil
}

// applyRoutingDisabled removes the model-choosing inputs from a request.
func (s *Service) applyRoutingDisabled(in *Input) error {
	if !s.routingDisabled {
		return nil
	}
	if in.Request.Model == automaticModel {
		return inference.Invalid("", "mindctl-auto is unavailable because routing is disabled; name a model")
	}
	escalate := false
	in.MinTier, in.MaxTier, in.AllowEscalation = nil, nil, &escalate
	return nil
}

// SetContextStore installs tool result reduction. A nil store sends every tool
// result in full.
func (s *Service) SetContextStore(store *contextmode.Store) {
	if s != nil {
		s.contexts = store
	}
}

// SetLimitRecorder receives the subscription limits named models' responses
// report. It runs before the response is read, so it must not block.
func (s *Service) SetLimitRecorder(record func(providerID, accountID string, windows []limits.Window)) {
	if s != nil {
		s.recordLimits = record
	}
}

// SetObserver receives every accepted request when it starts and when it ends.
// It runs on the request's path, so it must not block.
func (s *Service) SetObserver(observe func(inference.Exchange)) {
	if s != nil {
		s.observe = observe
	}
}

// observed reports that a request started, and returns what reports its end.
func (s *Service) observed(in Input, turn conversation.Turn) func(*inference.Result, error) {
	if s.observe == nil {
		return func(*inference.Result, error) {}
	}
	exchange := inference.Exchange{ClientID: in.ClientID, ResponseID: turn.ResponseID, ConversationID: turn.ConversationID, Request: in.Request}
	s.observe(exchange)
	return func(result *inference.Result, err error) {
		exchange.Done, exchange.Result, exchange.Err = true, result, err
		s.observe(exchange)
	}
}

// SetConfiguredBilling says how each provider's configured credential, which
// automatic routing uses, is charged: "api" or "subscription".
func (s *Service) SetConfiguredBilling(billing map[string]string) {
	if s != nil {
		s.billing = billing
	}
}

// withBilling completes the billing of an attempt without a selected account,
// and adds the most that one charged per token can cost.
func (s *Service) withBilling(ctx context.Context, in Input, turn conversation.Turn, model domain.Model) context.Context {
	if conversation.Billing(ctx) == "" {
		ctx = conversation.WithBilling(ctx, s.billing[model.Provider])
	}
	if conversation.Billing(ctx) != accounts.BillingAPI {
		return ctx
	}
	return conversation.WithMaxCost(ctx, maxCost(model, in.Request, requestTokens(model, in.Request, turn)))
}

// refused reports whether the provider answered with an error instead of a
// response, or was never reached. It does not charge for either.
func refused(err error) bool {
	var network *net.OpError
	if errors.As(err, &network) && network.Op == "dial" {
		return true
	}
	var providerErr *provider.Error
	return errors.As(err, &providerErr) && providerErr.Status >= 400
}

// SetProtocolClients supplies adapters used only when a named model's account
// speaks a different protocol than the provider registered for that model.
// Automatic routing never calls the factory.
func (s *Service) SetProtocolClients(factory func(protocol string) (provider.Provider, bool)) {
	if s == nil {
		return
	}
	s.protocols = factory
}

// Output is returned only after the encrypted result and conversation pin have
// committed successfully. Result.ID is always the gateway-owned response ID.
type Output struct {
	Result    inference.Result
	Decision  router.Decision
	AttemptID string
}

// Execute performs exactly one non-streaming provider attempt. It deliberately
// does not retry, verify, or escalate; those behaviors are layered on later.
func (s *Service) Execute(ctx context.Context, in Input) (output Output, failed error) {
	if err := inference.ValidateRequest(in.Request); err != nil {
		return Output{}, err
	}
	if in.Request.Stream {
		return Output{}, inference.Invalid("stream", "requires the streaming executor")
	}
	if s == nil || s.policy == nil || s.providers == nil || s.conversations == nil {
		return Output{}, errors.New("executor: dependencies are required")
	}
	if err := s.applyRoutingDisabled(&in); err != nil {
		return Output{}, err
	}
	if err := s.checkPinned(ctx, in); err != nil {
		return Output{}, err
	}
	s.applyAlias(&in)

	turn, err := s.conversations.Start(ctx, in.ClientID, in.Request)
	if err != nil {
		return Output{}, err
	}
	ended := s.observed(in, turn)
	defer func() {
		if failed != nil {
			ended(nil, failed)
		} else {
			ended(&output.Result, nil)
		}
	}()
	if s.routingDisabled {
		turn.Floor = domain.T0
	}
	s.trace("route.started",
		"client_id", in.ClientID,
		"response_id", turn.ResponseID,
		"conversation_id", turn.ConversationID,
		"session_bound", turn.SessionKey != "",
		"session_key_prefix", sessionKeyPrefix(turn),
		"requested_model", in.Request.Model,
		"stream", false,
	)
	features, session := sessionFeatures(in, turn)
	s.traceFeatures(turn.ResponseID, features)
	availability := providerAvailability(in.Models, in.ProviderAvailability, s.providers)
	decisionInput := router.DecisionInput{
		Features: features, Models: in.Models, MinTier: in.MinTier, MaxTier: in.MaxTier,
		RequiredProvider:    in.RequiredProvider,
		ProviderCredentials: in.ProviderCredentials, ProviderAvailability: availability,
		Session: session, LowConfidenceFloor: fallbackTier(in.SafeFallbackTier),
	}

	automatic := in.Request.Model == automaticModel
	var decision router.Decision
	if !automatic {
		// Explicit requests may replace a pin only at or above the persisted
		// conversation floor. The policy then validates that one exact model.
		decisionInput.ModelID = in.Request.Model
		decisionInput.Floor = turn.Floor
		decision, err = s.policy.Decide(decisionInput)
		if err != nil {
			s.traceDecision(turn.ResponseID, decision, false)
			return Output{}, explicitError(in.Request.Model, decision, err)
		}
		if s.selector != nil {
			s.traceDecision(turn.ResponseID, decision, true)
			return s.executeNamed(ctx, in, turn, decision)
		}
	} else {
		pin := turnPin(turn)
		if pin != nil {
			decisionInput.Pin = pin
			decisionInput.Floor = pin.Floor
			// A policy-confirmed compatible pin is deterministic and does not
			// need a classifier call, except on a session's new user request.
			if reason, skip := classifierSkipReason(turn, in.Request); skip {
				decision, err = s.policy.Decide(decisionInput)
				if err == nil && decision.ModelID == pin.ModelID && decision.Provider == pin.Provider {
					s.trace("route.classifier.skipped", "response_id", turn.ResponseID, "reason", reason)
					s.traceDecision(turn.ResponseID, decision, true)
					return s.executeDecision(ctx, in, turn, decision)
				}
			}
		}

		judgment, classifyErr := s.classify(ctx, in.Request, turn, features, in.Models)
		if classifyErr == nil {
			s.traceClassifier(turn.ResponseID, judgment)
			decisionInput.Judgment = &judgment
			decisionInput.Floor = router.FloorFromJudgment(&judgment, decisionInput.Pin, fallbackTier(in.SafeFallbackTier))
			decisionInput.TaskType = judgment.TaskType
		} else {
			s.trace("route.classifier.fallback", "response_id", turn.ResponseID, "error_kind", errorKind(classifyErr))
			decisionInput.Floor = router.FloorFromJudgment(nil, decisionInput.Pin, fallbackTier(in.SafeFallbackTier))
		}
		decision, err = s.policy.Decide(decisionInput)
		if err != nil {
			s.traceDecision(turn.ResponseID, decision, false)
			return Output{}, err
		}
	}
	s.traceDecision(turn.ResponseID, decision, true)
	return s.executeDecision(ctx, in, turn, decision)
}

// reductions are the measured prompt reductions of one provider attempt.
type reductions struct {
	toolContext contextmode.Metrics
	compression compression.Metrics
}

// prepare builds the request for one provider attempt. Each attempt starts from
// the stored transcript, which no reduction ever changes. Compression runs last
// and must keep the replacements and retrieved snippets as they are.
func (s *Service) prepare(ctx context.Context, in Input, turn conversation.Turn, decision router.Decision, model domain.Model, attemptID string) (inference.Request, reductions, error) {
	request := in.Request
	request.ID, request.Model, request.PreviousResponseID = turn.ResponseID, decision.ModelID, ""
	request.Input = turn.TranscriptFor(decision.Provider)
	request = providerScopedRequest(request, decision.Provider)
	var reduced reductions
	var err error
	if s.contexts != nil {
		if request, reduced.toolContext, err = s.contexts.Reduce(ctx, request); err != nil {
			return inference.Request{}, reductions{}, err
		}
		s.trace("route.context.reduced",
			"response_id", turn.ResponseID,
			"attempt_id", attemptID,
			"replaced", reduced.toolContext.Replaced,
			"tokens_before", reduced.toolContext.TokensBefore,
			"tokens_saved", reduced.toolContext.TokensSaved,
			"skipped", slog.AnyValue(reduced.toolContext.Skipped),
		)
	}
	request, reduced.compression, err = s.compress(ctx, model, turn, decision.Provider, attemptID, request, reduced.toolContext.Protected)
	return request, reduced, err
}

// compress prevents an uncompressed provider request when required compression
// fails; optional compression falls back to the original request. A rejected rewrite is deterministic for the content, so failing would
// only make clients retry into the same error; the original is sent instead.
func (s *Service) compress(ctx context.Context, model domain.Model, turn conversation.Turn, providerID, attemptID string, request inference.Request, protected []int) (inference.Request, compression.Metrics, error) {
	compressor := s.compressor.Load()
	if compressor == nil {
		return request, compression.Metrics{}, nil
	}
	compressed, metrics, err := (*compressor).Compress(ctx, model, turn.AffinityID(), providerID, request, protected)
	if errors.Is(err, compression.ErrRejected) {
		s.compressionBypassed.Store(false) // Compression itself is working
		if s.logger != nil {
			s.logger.Warn("route.compression.rejected",
				"response_id", turn.ResponseID,
				"attempt_id", attemptID,
				"provider", providerID,
				"error", err.Error(),
			)
		}
		return request, compression.Metrics{}, nil
	}
	// A canceled client says nothing about compression and needs no provider call.
	if err != nil && s.compressionOptional.Load() && ctx.Err() == nil {
		s.compressionBypassed.Store(true)
		if s.logger != nil {
			s.logger.Warn("route.compression.bypassed",
				"response_id", turn.ResponseID,
				"attempt_id", attemptID,
				"provider", providerID,
				"error", err.Error(),
			)
		}
		return request, compression.Metrics{}, nil
	}
	if err != nil {
		s.trace("route.compression.failed",
			"response_id", turn.ResponseID,
			"attempt_id", attemptID,
			"provider", providerID,
			"error", err.Error(),
		)
		return inference.Request{}, compression.Metrics{}, compression.ErrUnavailable
	}
	s.compressionBypassed.Store(false)
	return compressed, metrics, nil
}

func (s *Service) executeDecision(ctx context.Context, in Input, turn conversation.Turn, decision router.Decision) (Output, error) {
	model, ok := selectedModel(in.Models, decision)
	if !ok {
		return Output{}, fmt.Errorf("executor: selected model %q is not configured", decision.ModelID)
	}
	adapter, ok := protocolAdapterFrom(ctx)
	if !ok {
		adapter, ok = s.providers.Get(decision.Provider)
	}
	if !ok || adapter == nil {
		return Output{}, fmt.Errorf("executor: provider %q is unavailable", decision.Provider)
	}
	attempt, err := s.conversations.BeginAttempt(s.withBilling(ctx, in, turn, model), turn, decision)
	if err != nil {
		return Output{}, err
	}
	s.trace("route.attempt.started",
		"response_id", turn.ResponseID,
		"attempt_id", attempt.ID,
		"provider", decision.Provider,
		"model", decision.ModelID,
		"tier", decision.Tier.String(),
	)
	request, reduced, err := s.prepare(ctx, in, turn, decision, model, attempt.ID)
	if err != nil {
		attempt.Unbilled = true // It was never sent.
		if failErr := s.conversations.FailAttempt(ctx, attempt, "", err); failErr != nil {
			return Output{}, errors.Join(err, failErr)
		}
		return Output{}, err
	}
	result, err := adapter.Execute(providerScopedContext(ctx, decision.Provider), model, request)
	if err != nil {
		attributes := []any{
			"response_id", turn.ResponseID,
			"attempt_id", attempt.ID,
			"provider_request_id", providerRequestID(err),
			"error_kind", errorKind(err),
		}
		attributes = append(attributes, errorDiagnostic(err)...)
		s.trace("route.attempt.failed", attributes...)
		attempt.Unbilled = refused(err)
		if failErr := s.conversations.FailAttempt(ctx, attempt, providerRequestID(err), err); failErr != nil {
			return Output{}, errors.Join(err, failErr)
		}
		return Output{}, err
	}
	if !provider.IsSuccessfulCompletion(result.Status) {
		err := provider.UnsuccessfulCompletionError(result.ProviderRequestID)
		attempt.MaxCost = observedMaxCost(model, in.Request, result.Usage)
		s.trace("route.attempt.failed",
			"response_id", turn.ResponseID,
			"attempt_id", attempt.ID,
			"provider_request_id", result.ProviderRequestID,
			"error_kind", errorKind(err),
		)
		if failErr := s.conversations.FailAttempt(ctx, attempt, result.ProviderRequestID, err); failErr != nil {
			return Output{}, errors.Join(err, failErr)
		}
		return Output{}, err
	}
	// Provider IDs remain encrypted attempt metadata; callers receive only the
	// gateway response identity and the actual selected concrete model.
	result.ID = turn.ResponseID
	result.Model = decision.ModelID
	pin := router.Pin{ModelID: decision.ModelID, Provider: decision.Provider, Floor: decision.Tier}
	if err := s.conversations.CommitResult(ctx, turn, pin, result); err != nil {
		s.trace("route.attempt.failed", "response_id", turn.ResponseID, "attempt_id", attempt.ID, "error_kind", "storage")
		return Output{}, err
	}
	s.trace("route.attempt.completed",
		"response_id", turn.ResponseID,
		"attempt_id", attempt.ID,
		"provider_request_id", result.ProviderRequestID,
		"status", result.Status,
		"input_tokens", result.Usage.InputTokens,
		"cached_input_tokens", result.Usage.CachedInputTokens,
		"output_tokens", result.Usage.OutputTokens,
	)
	s.recordSavings(ctx, in, attempt, model, result.Usage, reduced)
	callerResult := result
	callerResult.ProviderRequestID = ""
	return Output{Result: callerResult, Decision: decision, AttemptID: attempt.ID}, nil
}

func providerScopedContext(ctx context.Context, providerID string) context.Context {
	if providerID != "anthropic" {
		return upstreamauth.WithoutClaude(ctx)
	}

	return ctx
}

func providerScopedRequest(request inference.Request, providerID string) inference.Request {
	if providerID != "anthropic" {
		request.Thinking = nil
		request.AnthropicSystem = nil
		request.AnthropicToolChoice = nil
		request.AnthropicExtra = nil
		var tools []inference.Tool
		for _, tool := range request.Tools {
			// Anthropic server tools have no schema and no portable form.
			if len(tool.AnthropicNative) != 0 && len(tool.Parameters) == 0 {
				continue
			}
			tool.CacheControl, tool.AnthropicNative = nil, nil
			tools = append(tools, tool)
		}
		request.Tools = tools
	}
	return request
}

func (s *Service) classify(ctx context.Context, request inference.Request, turn conversation.Turn, features domain.RequestFeatures, models []domain.Model) (domain.ClassifierJudgment, error) {
	if s.classifier == nil {
		return domain.ClassifierJudgment{}, classifier.ErrUnavailable
	}
	available := make([]string, 0, len(models))
	for _, model := range models {
		if model.Available && !model.ExplicitOnly {
			available = append(available, model.ID)
		}
	}
	return s.classifier.Classify(ctx, classifier.Input{
		Prompt:          classifierPrompt(request, turn),
		Features:        features,
		CurrentModel:    turn.Pin.ModelID,
		AvailableModels: available,
	})
}

func normalizedFeatures(supplied domain.RequestFeatures, request inference.Request, turn conversation.Turn) domain.RequestFeatures {
	features := supplied.Normalize()
	items := turn.Transcript
	if len(items) == 0 {
		items = request.Input
	}
	var tokens int64
	for _, item := range items {
		tokens += inference.EstimateTokens(item.Text)
		if item.Type == "input_image" || len(item.ImageURL) != 0 {
			features.NeedsImages = true
		}
		if strings.HasSuffix(item.Type, "_call_output") || item.Type == "function_call" ||
			item.Type == "custom_tool_call" || item.Type == "additional_tools" {
			features.NeedsFunctions = true
		}
		if (strings.HasSuffix(item.Type, "_call_output") && item.Type != "function_call_output") ||
			item.Type == "custom_tool_call" || item.Type == "additional_tools" {
			features.NeedsNativeTools = true
		}
	}
	if request.Instructions != "" {
		tokens += inference.EstimateTokens(request.Instructions)
	}
	if tokens > features.InputTokens {
		features.InputTokens = tokens
	}
	if tokens > features.ContextTokens {
		features.ContextTokens = tokens
	}
	if request.MaxOutputTokens > features.MaxOutputTokens {
		features.MaxOutputTokens = request.MaxOutputTokens
	}
	for _, tool := range request.Tools {
		switch tool.Type {
		case "web_search":
			features.HostedToolTypes = append(features.HostedToolTypes, tool.Type)
		case "function":
			features.NeedsFunctions = true
		default:
			features.NeedsFunctions = true
			features.NeedsNativeTools = true
		}
	}
	features.NeedsJSONSchema = features.NeedsJSONSchema || request.TextFormat != nil
	for _, item := range items {
		if item.Text != "" {
			features.NeedsText = true
			break
		}
	}
	return features.Normalize()
}

func providerAvailability(models []domain.Model, configured map[string]bool, providers *provider.Registry) map[string]bool {
	availability := make(map[string]bool, len(models))
	for _, model := range models {
		available := true
		if configured != nil {
			available = configured[model.Provider]
		}
		_, registered := providers.Get(model.Provider)
		availability[model.Provider] = available && registered
	}
	return availability
}

func turnPin(turn conversation.Turn) *router.Pin {
	if turn.Pin.ModelID == "" || turn.Pin.Provider == "" || !turn.Pin.Floor.Valid() {
		return nil
	}
	pin := turn.Pin
	if turn.Floor.Valid() && turn.Floor > pin.Floor {
		pin.Floor = turn.Floor
	}
	return &pin
}

func fallbackTier(tier domain.Tier) domain.Tier {
	if tier.Valid() {
		return tier
	}
	return domain.T4
}

func selectedModel(models []domain.Model, decision router.Decision) (domain.Model, bool) {
	for _, model := range models {
		if model.ID == decision.ModelID && model.Provider == decision.Provider {
			return model, true
		}
	}
	return domain.Model{}, false
}

func explicitError(modelID string, decision router.Decision, err error) error {
	for _, rejection := range decision.Rejections {
		if rejection.ModelID != modelID {
			continue
		}
		for _, code := range rejection.Codes {
			if code == router.RejectTools || code == router.RejectModality {
				return &provider.UnsupportedFeatureError{Feature: strings.Join(rejection.Reasons, "; ")}
			}
		}
	}
	return err
}

func providerRequestID(err error) string {
	var providerErr *provider.Error
	if errors.As(err, &providerErr) {
		return providerErr.RequestID
	}
	return ""
}

// systemReminder matches context that Claude Code adds to user messages.
var systemReminder = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

// classifierPrompt returns the user's text, newest first, because the
// classifier reads only the start of a long prompt. Reminders and instructions
// blur its scores, so they stand in only when there is no user text.
func classifierPrompt(request inference.Request, turn conversation.Turn) string {
	items := turn.Transcript
	if len(items) == 0 {
		items = request.Input
	}
	if turn.SessionKey != "" {
		// The client resends its whole history each turn; the classifier
		// judges only the request that opened this turn.
		items = currentUserTurn(items)
	}
	var asked, reminders []string
	for _, item := range slices.Backward(items) {
		if item.Role != "user" {
			continue
		}
		if text := strings.TrimSpace(systemReminder.ReplaceAllString(item.Text, "")); text != "" {
			asked = append(asked, text)
		}
		reminders = append(reminders, systemReminder.FindAllString(item.Text, -1)...)
	}
	if len(asked) == 0 {
		asked = append(reminders, request.Instructions)
	}
	return strings.TrimSpace(strings.Join(asked, "\n"))
}
