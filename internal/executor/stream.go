package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/storm-software/mindctl/internal/accounts"
	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/provider"
	"github.com/storm-software/mindctl/internal/router"
)

// StreamMetadata is content-free routing state published to the HTTP boundary
// before its first SSE frame is written.
type StreamMetadata struct {
	ResponseID, Model, DecisionID string
	Provider                      string
	Tier                          domain.Tier
	Attempts                      int
}

// EventWriter receives canonical stream events. Implementations must not expose
// ProviderRequestID or provider-native Event.Data to API callers.
type EventWriter interface {
	Start(StreamMetadata) error
	WriteEvent(context.Context, inference.Event) error
	WriteTerminalError(context.Context, error) error
}

// Stream executes a routed provider stream. A retry may begin only before the
// writer observes a visible event; afterwards a failure is terminal.
func (s *Service) Stream(ctx context.Context, in Input, writer EventWriter) (failed error) {
	if err := inference.ValidateRequest(in.Request); err != nil {
		return err
	}
	if !in.Request.Stream {
		return inference.Invalid("stream", "requires stream=true")
	}
	if s == nil || s.policy == nil || s.providers == nil || s.conversations == nil || writer == nil {
		return errors.New("executor: dependencies and event writer are required")
	}
	if err := s.applyRoutingDisabled(&in); err != nil {
		return err
	}
	if err := s.checkPinned(ctx, in); err != nil {
		return err
	}
	s.applyAlias(&in)

	turn, decision, err := s.streamDecision(ctx, in)
	if err != nil {
		return err
	}
	committed, ended := false, s.observed(in, turn)
	defer func() {
		if !committed {
			ended(nil, failed)
		}
	}()
	decisions := s.streamCandidates(in, decision)
	s.trace("route.stream.candidates",
		"response_id", turn.ResponseID,
		"count", len(decisions),
		"candidates", slog.AnyValue(decisions),
	)
	explicitAlternativesExpanded := false
	scheduled := make(map[string]struct{}, len(decisions))
	for _, candidate := range decisions {
		scheduled[candidate.Provider+"\x00"+candidate.ModelID] = struct{}{}
	}
	emitted := false
	var lastErr error
	accountTried := map[string][]string{}
	for index := 0; index < len(decisions); index++ {
		candidate := decisions[index]
		model, ok := selectedModel(in.Models, candidate)
		if !ok {
			lastErr = fmt.Errorf("executor: selected model %q is not configured", candidate.ModelID)
			break
		}
		adapter, ok := s.providers.Get(candidate.Provider)
		if !ok {
			lastErr = fmt.Errorf("executor: provider %q is unavailable", candidate.Provider)
			break
		}
		attemptCtx := providerScopedContext(ctx, candidate.Provider)
		var selection accounts.Selection
		if s.selector != nil && namedModel(in.Request.Model) {
			identity := candidate.Provider + "\x00" + candidate.ModelID
			selected, selectErr := s.selector.Select(ctx, s.accountRequest(in, candidate, 0, accountTried[identity]))
			if selectErr != nil {
				lastErr = selectErr
				var cooling *accounts.UnavailableError
				if errors.As(selectErr, &cooling) {
					if cooling.RetryAfter > 0 && !emitted {
						if waitErr := waitCooldown(ctx, cooling.RetryAfter); waitErr != nil {
							return waitErr
						}
						index--
						continue
					}
					return selectErr
				}
				if errors.Is(selectErr, accounts.ErrNone) {
					delete(accountTried, identity)
					continue
				}
				return selectErr
			}
			selection = selected
			accountTried[identity] = append(accountTried[identity], selection.Account.ID)
			scoped, scopeErr := s.attemptContext(ctx, selection)
			if scopeErr != nil {
				s.selector.ReportFailure(ctx, in.AccountSessionKey, selection.Account.ID, accounts.FailureAuth)
				return scopeErr
			}
			attemptCtx = providerScopedContext(scoped, candidate.Provider)
			if replacement, replaceErr := s.protocolAdapter(candidate.Provider, selection.Account); replaceErr != nil {
				return replaceErr
			} else if replacement != nil {
				adapter = replacement
			}
		}
		attempt, err := s.conversations.BeginAttempt(s.withBilling(attemptCtx, in, turn, model), turn, candidate)
		if err != nil {
			return err
		}
		s.trace("route.attempt.started",
			"response_id", turn.ResponseID,
			"attempt_id", attempt.ID,
			"attempt_number", index+1,
			"provider", candidate.Provider,
			"model", candidate.ModelID,
			"tier", candidate.Tier.String(),
			"stream", true,
		)
		request, reduced, err := s.prepare(ctx, in, turn, candidate, model, attempt.ID)
		if err != nil {
			attempt.Unbilled = true // It was never sent.
			if failErr := s.failStreamAttempt(ctx, attempt, "", err); failErr != nil {
				return errors.Join(err, failErr)
			}
			return err
		}
		if err := writer.Start(StreamMetadata{ResponseID: turn.ResponseID, Model: candidate.ModelID, Provider: candidate.Provider, DecisionID: attempt.ID, Tier: candidate.Tier, Attempts: index + 1}); err != nil {
			attempt.Unbilled = true
			return s.failStreamAttempt(ctx, attempt, "", err)
		}
		stream, err := adapter.Stream(attemptCtx, model, request)
		var result inference.Result
		attempt.Unbilled = refused(err)
		if err == nil {
			var completion inference.Event
			var attemptEmitted bool
			result, completion, attemptEmitted, err = drainStream(ctx, stream, turn.ResponseID, candidate.ModelID, candidate.Provider, writer)
			emitted = emitted || attemptEmitted
			if closeErr := stream.Close(); closeErr != nil && err == nil {
				err = closeErr
			}
			if err == nil {
				result.ID, result.Model = turn.ResponseID, candidate.ModelID
				pin := router.Pin{ModelID: candidate.ModelID, Provider: candidate.Provider, Floor: candidate.Tier}
				persistCtx, cancel := persistenceContext(ctx)
				err = s.conversations.CommitResult(persistCtx, turn, pin, result)
				if err == nil {
					// Before the client hears of it, and so can ask what comes next.
					committed = true
					ended(&result, nil)
					s.recordSavings(persistCtx, in, attempt, model, result.Usage, reduced)
				}
				cancel()
				if err == nil {
					if selection.Account.ID != "" {
						s.selector.ReportSuccess(ctx, in.AccountSessionKey, selection.Account.ID)
					}
					completion.ResponseID = turn.ResponseID
					completion.Status = result.Status
					completion.Usage = result.Usage
					completion.StopReason = result.StopReason
					completion.ProviderRequestID = result.ProviderRequestID
					if writeErr := writer.WriteEvent(ctx, completion); writeErr != nil {
						return writeErr
					}
					s.trace("route.attempt.completed",
						"response_id", turn.ResponseID,
						"attempt_id", attempt.ID,
						"attempt_number", index+1,
						"provider_request_id", result.ProviderRequestID,
						"status", result.Status,
						"input_tokens", result.Usage.InputTokens,
						"cached_input_tokens", result.Usage.CachedInputTokens,
						"output_tokens", result.Usage.OutputTokens,
						"stream", true,
					)
					return nil
				}
			}
		}

		lastErr = err
		attempt.MaxCost = observedMaxCost(model, in.Request, result.Usage)
		if selection.Account.ID != "" {
			s.selector.ReportFailure(ctx, in.AccountSessionKey, selection.Account.ID, failureClass(err))
		}
		observedProviderRequestID := result.ProviderRequestID
		if observedProviderRequestID == "" {
			observedProviderRequestID = providerRequestID(err)
		}
		if failErr := s.failStreamAttempt(ctx, attempt, observedProviderRequestID, err); failErr != nil {
			lastErr = errors.Join(lastErr, failErr)
		}
		attributes := []any{
			"response_id", turn.ResponseID,
			"attempt_id", attempt.ID,
			"attempt_number", index + 1,
			"provider_request_id", observedProviderRequestID,
			"error_kind", errorKind(err),
			"visible_output", emitted,
			"stream", true,
		}
		attributes = append(attributes, errorDiagnostic(err)...)
		s.trace("route.attempt.failed", attributes...)
		if emitted {
			persistCtx, cancel := persistenceContext(ctx)
			floorErr := s.conversations.RaiseFloor(persistCtx, turn, nextTier(candidate.Tier))
			cancel()
			if floorErr != nil {
				lastErr = errors.Join(lastErr, floorErr)
			}
			if ctx.Err() == nil {
				if writeErr := writer.WriteTerminalError(ctx, lastErr); writeErr != nil {
					lastErr = errors.Join(lastErr, writeErr)
				}
			}
			return lastErr
		}
		if selection.Account.ID != "" && retryableStreamError(err) {
			identity := candidate.Provider + "\x00" + candidate.ModelID
			if s.selector.HasEligible(s.accountRequest(in, candidate, 0, accountTried[identity])) {
				tail := append([]router.Decision{candidate}, decisions[index+1:]...)
				decisions = append(decisions[:index+1], tail...)
				s.trace("route.stream.account_retry",
					"response_id", turn.ResponseID,
					"account_id", selection.Account.ID,
					"model", candidate.ModelID,
				)
				continue
			}
		}
		if retryableStreamError(err) && index == len(decisions)-1 && !explicitAlternativesExpanded {
			explicitAlternativesExpanded = true
			additional, candidateErr := s.explicitStreamCandidates(in, turn, decision)
			if candidateErr != nil {
				return errors.Join(lastErr, candidateErr)
			}
			for _, candidate := range additional {
				identity := candidate.Provider + "\x00" + candidate.ModelID
				if _, ok := scheduled[identity]; ok {
					continue
				}
				scheduled[identity] = struct{}{}
				decisions = append(decisions, candidate)
			}
			if index < len(decisions)-1 {
				s.trace("route.stream.retry",
					"response_id", turn.ResponseID,
					"completed_attempts", index+1,
					"remaining_candidates", len(decisions)-index-1,
				)
				continue
			}
		}
		if !retryableStreamError(err) || index == len(decisions)-1 {
			return lastErr
		}
		s.trace("route.stream.retry",
			"response_id", turn.ResponseID,
			"completed_attempts", index+1,
			"remaining_candidates", len(decisions)-index-1,
		)
	}
	if lastErr == nil {
		lastErr = errors.New("executor: no stream candidate")
	}
	return lastErr
}

func (s *Service) streamDecision(ctx context.Context, in Input) (conversation.Turn, router.Decision, error) {
	turn, err := s.conversations.Start(ctx, in.ClientID, in.Request)
	if err != nil {
		return conversation.Turn{}, router.Decision{}, err
	}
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
		"stream", true,
	)
	features, session := sessionFeatures(in, turn)
	s.traceFeatures(turn.ResponseID, features)
	decisionInput := router.DecisionInput{
		Features: features, Models: in.Models, MinTier: in.MinTier, MaxTier: in.MaxTier,
		RequiredProvider:    in.RequiredProvider,
		ProviderCredentials: in.ProviderCredentials, ProviderAvailability: providerAvailability(in.Models, in.ProviderAvailability, s.providers),
		Session: session, LowConfidenceFloor: fallbackTier(in.SafeFallbackTier),
	}
	if in.Request.Model != automaticModel {
		decisionInput.ModelID, decisionInput.Floor = in.Request.Model, turn.Floor
		decision, err := s.policy.Decide(decisionInput)
		if err != nil {
			s.traceDecision(turn.ResponseID, decision, false)
			return conversation.Turn{}, router.Decision{}, explicitError(in.Request.Model, decision, err)
		}
		s.traceDecision(turn.ResponseID, decision, true)
		return turn, decision, nil
	}
	if pin := turnPin(turn); pin != nil {
		decisionInput.Pin, decisionInput.Floor = pin, pin.Floor
		if reason, skip := classifierSkipReason(turn, in.Request); skip {
			decision, err := s.policy.Decide(decisionInput)
			if err == nil && decision.ModelID == pin.ModelID && decision.Provider == pin.Provider {
				s.trace("route.classifier.skipped", "response_id", turn.ResponseID, "reason", reason)
				s.traceDecision(turn.ResponseID, decision, true)
				return turn, decision, nil
			}
		}
	}
	judgment, classifyErr := s.classify(ctx, in.Request, turn, features, in.Models)
	if classifyErr == nil {
		s.traceClassifier(turn.ResponseID, judgment)
		decisionInput.Judgment, decisionInput.TaskType = &judgment, judgment.TaskType
		decisionInput.Floor = router.FloorFromJudgment(&judgment, decisionInput.Pin, fallbackTier(in.SafeFallbackTier))
	} else {
		s.trace("route.classifier.fallback", "response_id", turn.ResponseID, "error_kind", errorKind(classifyErr))
		decisionInput.Floor = router.FloorFromJudgment(nil, decisionInput.Pin, fallbackTier(in.SafeFallbackTier))
	}
	if turn.Floor.Valid() && turn.Floor > decisionInput.Floor {
		decisionInput.Floor = turn.Floor
	}
	decision, err := s.policy.Decide(decisionInput)
	if err != nil {
		s.traceDecision(turn.ResponseID, decision, false)
		return conversation.Turn{}, router.Decision{}, err
	}
	s.traceDecision(turn.ResponseID, decision, true)
	return turn, decision, nil
}

func (s *Service) streamCandidates(in Input, initial router.Decision) []router.Decision {
	decisions := []router.Decision{initial}
	allow := streamEscalationAllowed(in)
	if !allow {
		return decisions
	}
	if in.Request.Model != automaticModel {
		return decisions
	}
	// A transport failure before the first frame may be transient even when no
	// other model can satisfy the request. Bound the original candidate to one
	// re-open before considering equal-or-stronger alternatives.
	decisions = append(decisions, initial)
	rejected := make(map[string]bool, len(initial.Rejections))
	for _, rejection := range initial.Rejections {
		rejected[rejection.ModelID] = true
	}
	for _, score := range initial.Candidates {
		if score.ModelID == initial.ModelID || rejected[score.ModelID] {
			continue
		}
		for _, model := range in.Models {
			if model.ID != score.ModelID || model.Provider != score.Provider || model.Tier < initial.Tier {
				continue
			}
			candidate := initial
			candidate.ModelID, candidate.Provider, candidate.Tier = model.ID, model.Provider, model.Tier
			candidate.Reasons = append(append([]string(nil), initial.Reasons...), "retry selected an equal-or-stronger candidate before stream emission")
			decisions = append(decisions, candidate)
			break
		}
	}
	return decisions
}

func streamEscalationAllowed(in Input) bool {
	allow := in.Request.Model == automaticModel
	if in.AllowEscalation != nil {
		allow = *in.AllowEscalation
	}
	return allow
}

// explicitStreamCandidates reconstructs the unconstrained policy candidate
// set only after an opted-in concrete-model stream fails before emission.
func (s *Service) explicitStreamCandidates(in Input, turn conversation.Turn, initial router.Decision) ([]router.Decision, error) {
	if in.Request.Model == automaticModel || !streamEscalationAllowed(in) {
		return nil, nil
	}
	if model, ok := selectedModel(in.Models, initial); ok && model.ExplicitOnly {
		return nil, nil
	}
	features := normalizedFeatures(in.Features, in.Request, turn)
	floor := initial.Tier
	if turn.Floor.Valid() && turn.Floor > floor {
		floor = turn.Floor
	}
	decision, err := s.policy.Decide(router.DecisionInput{
		Features: features, Models: in.Models, Floor: floor, MinTier: in.MinTier, MaxTier: in.MaxTier,
		RequiredProvider:    in.RequiredProvider,
		ProviderCredentials: in.ProviderCredentials, ProviderAvailability: providerAvailability(in.Models, in.ProviderAvailability, s.providers),
	})
	if err != nil {
		return nil, err
	}
	rejected := make(map[string]bool, len(decision.Rejections))
	for _, rejection := range decision.Rejections {
		rejected[rejection.ModelID] = true
	}
	var alternatives []router.Decision
	for _, score := range decision.Candidates {
		if score.ModelID == initial.ModelID || rejected[score.ModelID] {
			continue
		}
		for _, model := range in.Models {
			if model.ID != score.ModelID || model.Provider != score.Provider || model.Tier < initial.Tier {
				continue
			}
			candidate := decision
			candidate.ModelID, candidate.Provider, candidate.Tier = model.ID, model.Provider, model.Tier
			candidate.Reasons = append(append([]string(nil), decision.Reasons...), "retry selected an equal-or-stronger candidate after explicit stream failure")
			alternatives = append(alternatives, candidate)
			break
		}
	}
	return alternatives, nil
}

func (s *Service) failStreamAttempt(ctx context.Context, attempt conversation.Attempt, observedProviderRequestID string, cause error) error {
	persistCtx, cancel := persistenceContext(ctx)
	defer cancel()
	if observedProviderRequestID == "" {
		observedProviderRequestID = providerRequestID(cause)
	}
	return s.conversations.FailAttempt(persistCtx, attempt, observedProviderRequestID, cause)
}

func persistenceContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

func retryableStreamError(err error) bool {
	var providerErr *provider.Error
	if !errors.As(err, &providerErr) || providerErr.Final {
		return false
	}
	switch providerErr.Kind {
	case provider.ErrorRetryable, provider.ErrorRateLimit, provider.ErrorOverloaded:
		return true
	default:
		return false
	}
}

func nextTier(tier domain.Tier) domain.Tier {
	if tier >= domain.T6 {
		return domain.T6
	}
	return tier + 1
}

func drainStream(ctx context.Context, stream provider.Stream, responseID, model, selectedProvider string, writer EventWriter) (inference.Result, inference.Event, bool, error) {
	accumulator := streamAccumulator{model: model, text: make(map[string]int), functions: make(map[string]int), customTools: make(map[string]int)}
	var completion inference.Event
	emitted := false
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				result := accumulator.result(responseID)
				if accumulator.currentNative != nil {
					return result, completion, emitted, inference.Invalid("output", "incomplete native content block")
				}
				if !accumulator.terminal || !provider.IsSuccessfulCompletion(result.Status) {
					return result, completion, emitted, provider.UnsuccessfulCompletionError(result.ProviderRequestID)
				}
				if completion.Type == "" {
					completion = inference.Event{Type: "response.completed", ResponseID: responseID, Status: result.Status, Usage: result.Usage, ProviderRequestID: result.ProviderRequestID}
				}
				return result, completion, emitted, nil
			}
			return accumulator.result(responseID), completion, emitted, err
		}
		rawEvent := event
		if selectedProvider == "anthropic" {
			if nativeWriter, ok := writer.(interface{ MessagesEvents() bool }); ok && nativeWriter.MessagesEvents() {
				if err := accumulator.observeNative(rawEvent); err != nil {
					return accumulator.result(responseID), completion, emitted, err
				}
			}
		}
		event, visible := canonicalStreamEvent(event)
		accumulator.observe(event)
		if event.Status != "" && event.Status != "in_progress" && !provider.IsSuccessfulCompletion(event.Status) {
			return accumulator.result(responseID), completion, emitted, provider.UnsuccessfulCompletionError(accumulator.providerRequestID)
		}
		if nativeWriter, ok := writer.(interface{ MessagesEvents() bool }); ok && nativeWriter.MessagesEvents() {
			if strings.HasPrefix(rawEvent.Type, "content_block_") || rawEvent.Type == "message_start" {
				event, visible = rawEvent, true
			} else if rawEvent.Type == "message_delta" || rawEvent.Type == "message_stop" {
				visible = false
			}
		}
		if !visible {
			continue
		}
		event.ResponseID = responseID
		if event.Type == "response.completed" {
			completion = event
			continue
		}
		emitted = true
		if err := writer.WriteEvent(ctx, event); err != nil {
			return accumulator.result(responseID), completion, emitted, err
		}
	}
}

// canonicalStreamEvent translates adapter lifecycle names into the portable
// Responses event vocabulary. Provider-native payload bytes remain internal.
func canonicalStreamEvent(event inference.Event) (inference.Event, bool) {
	switch event.Type {
	case "content_block_delta":
		if event.Delta != "" {
			event.Type = "response.output_text.delta"
			return event, true
		}
		if event.ArgumentsDelta != "" {
			event.Type = "response.function_call_arguments.delta"
			return event, true
		}
		return event, false
	case "message_start":
		event.Type = "response.in_progress"
		return event, true
	case "message_delta", "message_stop":
		if event.Status == "" {
			return event, false
		}
		event.Type = "response.completed"
		return event, true
	default:
		if strings.HasPrefix(event.Type, "response.") {
			return event, true
		}
		if event.Status == "" {
			return event, false
		}
		if event.Status == "in_progress" {
			event.Type = "response.in_progress"
		} else {
			event.Type = "response.completed"
		}
		return event, true
	}
}

type streamAccumulator struct {
	model, status, providerRequestID, stopReason string
	usage                                        inference.Usage
	terminal                                     bool
	items                                        []inference.Item
	outputIndexes                                []int
	text, functions                              map[string]int
	customTools                                  map[string]int
	currentNative                                *nativeBlock
	pendingNative                                []json.RawMessage
	nativeFor                                    map[int][]json.RawMessage
}

// nativeBlock assembles an Anthropic-only content block, such as signed
// thinking or server_tool_use, from its start frame and deltas.
type nativeBlock struct {
	fields                           map[string]json.RawMessage
	thinking, signature, partialJSON string
}

func (a *streamAccumulator) observeNative(event inference.Event) error {
	switch event.Type {
	case "content_block_start":
		if event.ItemType == "text" || event.ItemType == "tool_use" {
			return nil
		}
		var frame struct {
			ContentBlock map[string]json.RawMessage `json:"content_block"`
		}
		if json.Unmarshal(event.Data, &frame) != nil || frame.ContentBlock == nil {
			kind, _ := json.Marshal(event.ItemType)
			frame.ContentBlock = map[string]json.RawMessage{"type": kind}
		}
		a.currentNative = &nativeBlock{fields: frame.ContentBlock}
	case "content_block_delta":
		if a.currentNative != nil {
			var frame struct {
				Delta struct {
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
			}
			_ = json.Unmarshal(event.Data, &frame)
			a.currentNative.thinking += event.Thinking
			a.currentNative.signature += event.Signature
			a.currentNative.partialJSON += frame.Delta.PartialJSON
		}
	case "content_block_stop":
		if a.currentNative != nil {
			block, err := a.currentNative.encode()
			if err != nil {
				return err
			}
			a.pendingNative = append(a.pendingNative, block)
			a.currentNative = nil
		}
	}
	return nil
}

func (b *nativeBlock) encode() (json.RawMessage, error) {
	var kind string
	_ = json.Unmarshal(b.fields["type"], &kind)
	if kind == "thinking" {
		if b.signature == "" {
			return nil, inference.Invalid("output", "incomplete signed thinking continuation")
		}
		b.fields["thinking"], _ = json.Marshal(b.thinking)
		b.fields["signature"], _ = json.Marshal(b.signature)
	}
	if b.partialJSON != "" {
		if !json.Valid([]byte(b.partialJSON)) {
			return nil, inference.Invalid("output", "incomplete native tool input")
		}
		b.fields["input"] = json.RawMessage(b.partialJSON)
	}
	return json.Marshal(b.fields)
}

func (a *streamAccumulator) attachNative(index int) {
	if len(a.pendingNative) == 0 {
		return
	}
	if a.nativeFor == nil {
		a.nativeFor = make(map[int][]json.RawMessage)
	}
	a.nativeFor[index] = append([]json.RawMessage(nil), a.pendingNative...)
	a.pendingNative = nil
}

func (a *streamAccumulator) observe(event inference.Event) {
	if event.ProviderRequestID != "" {
		a.providerRequestID = event.ProviderRequestID
	}
	if event.Status != "" {
		a.status = event.Status
		if event.Status != "in_progress" {
			a.terminal = true
		}
	}
	if event.StopReason != "" {
		a.stopReason = event.StopReason
	}
	if event.Usage.Known {
		a.usage = event.Usage
	}
	switch event.Type {
	case "response.output_text.delta":
		a.appendText(event, false)
	case "response.output_text.done":
		a.appendText(event, true)
	case "response.function_call_arguments.delta":
		a.appendFunctionArguments(event, false)
	case "response.function_call_arguments.done":
		a.appendFunctionArguments(event, true)
	case "response.output_item.done":
		switch event.ItemType {
		case "message":
			event.Delta = event.ItemText
			a.appendText(event, true)
		case "reasoning":
			a.appendReasoning(event)
		case "function_call":
			a.appendFunctionArguments(event, true)
		case "custom_tool_call":
			a.appendCustomToolCall(event)
		}
	}
}

func (a *streamAccumulator) appendReasoning(event inference.Event) {
	if event.ItemID == "" || len(event.EncryptedContent) == 0 {
		return
	}
	for _, item := range a.items {
		if item.ID == event.ItemID {
			return
		}
	}
	a.appendItem(inference.Item{
		ID: event.ItemID, Type: "reasoning", Summary: append(json.RawMessage(nil), event.Summary...), EncryptedContent: append(json.RawMessage(nil), event.EncryptedContent...),
	}, event.OutputIndex)
}

func (a *streamAccumulator) appendItem(item inference.Item, outputIndex int) int {
	a.items = append(a.items, item)
	a.outputIndexes = append(a.outputIndexes, outputIndex)
	return len(a.items) - 1
}

func (a *streamAccumulator) appendCustomToolCall(event inference.Event) {
	key := event.CallID
	if key == "" {
		key = event.ItemID
	}
	if key == "" {
		return
	}
	if _, exists := a.customTools[key]; exists {
		return
	}
	a.customTools[key] = a.appendItem(inference.Item{
		ID: event.ItemID, Type: "custom_tool_call", CallID: event.CallID,
		Name: event.Name, Namespace: event.Namespace, Input: event.Input,
	}, event.OutputIndex)
}

func (a *streamAccumulator) appendText(event inference.Event, onlyIfAbsent bool) {
	key := event.ItemID
	if key == "" {
		key = "text"
	}
	index, ok := a.text[key]
	if !ok {
		index = a.appendItem(inference.Item{Type: "message", Role: "assistant"}, event.OutputIndex)
		a.text[key] = index
		a.attachNative(index)
	}
	if event.ItemID != "" {
		a.items[index].ID = event.ItemID
	}
	if onlyIfAbsent && ok {
		return
	}
	a.items[index].Text += event.Delta
}

func (a *streamAccumulator) appendFunctionArguments(event inference.Event, onlyIfAbsent bool) {
	index, ok := 0, false
	if event.ItemID != "" {
		index, ok = a.functions[event.ItemID]
	}
	if !ok && event.CallID != "" {
		index, ok = a.functions[event.CallID]
	}
	if event.ItemID == "" && event.CallID == "" {
		return
	}
	if !ok {
		index = a.appendItem(inference.Item{Type: "function_call"}, event.OutputIndex)
		a.attachNative(index)
	}
	if event.ItemID != "" {
		a.functions[event.ItemID] = index
		a.items[index].ID = event.ItemID
	}
	if event.CallID != "" {
		a.functions[event.CallID] = index
		a.items[index].CallID = event.CallID
	}
	if event.Name != "" {
		a.items[index].Name = event.Name
	}
	if event.Namespace != "" {
		a.items[index].Namespace = event.Namespace
	}
	if onlyIfAbsent && len(a.items[index].Arguments) != 0 {
		return
	}
	a.items[index].Arguments = append(a.items[index].Arguments, event.ArgumentsDelta...)
}

func (a *streamAccumulator) result(responseID string) inference.Result {
	status := a.status
	items := make([]inference.Item, 0, len(a.items))
	positions := make([]int, len(a.items))
	for index := range a.items {
		positions[index] = index
	}
	sort.SliceStable(positions, func(left, right int) bool {
		return a.outputIndexes[positions[left]] < a.outputIndexes[positions[right]]
	})
	for index, position := range positions {
		item := a.items[position]
		if item.Type == "function_call" && len(item.Arguments) != 0 && !json.Valid(item.Arguments) {
			continue
		}
		prefix := a.nativeFor[position]
		// Trailing native blocks, such as a server_tool_use before pause_turn,
		// stay with the last item.
		var suffix []json.RawMessage
		if index == len(positions)-1 {
			suffix = a.pendingNative
		}
		if len(prefix) != 0 || len(suffix) != 0 {
			content := map[string]any{"type": "text", "text": item.Text}
			if item.Type == "function_call" {
				content = map[string]any{"type": "tool_use", "id": item.CallID, "name": item.Name, "input": item.Arguments}
			}
			data := map[string]any{"anthropic_content_block": content}
			if len(prefix) != 0 {
				data["anthropic_prefix"] = prefix
			}
			if len(suffix) != 0 {
				data["anthropic_suffix"] = suffix
			}
			item.ProviderData, _ = json.Marshal(data)
			item.ContinuationProvider = "anthropic"
		}
		items = append(items, item)
	}
	if len(items) == 0 && len(a.pendingNative) != 0 {
		// A textless carrier keeps a response made only of native blocks.
		data, _ := json.Marshal(map[string]any{"anthropic_suffix": a.pendingNative})
		items = append(items, inference.Item{Type: "message", Role: "assistant", ContinuationProvider: "anthropic", ProviderData: data})
	}
	return inference.Result{ID: responseID, Model: a.model, ProviderRequestID: a.providerRequestID, Status: status, StopReason: a.stopReason, Output: items, Usage: a.usage}
}
