package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/classifier"
	"github.com/storm-software/mindctl/internal/compression"
	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/provider"
	"github.com/storm-software/mindctl/internal/router"
	"github.com/storm-software/mindctl/internal/savings"
	"github.com/storm-software/mindctl/internal/upstreamauth"
)

type inspectingClaudeProvider struct {
	provider.Provider
	hasClaude bool
}

func (p *inspectingClaudeProvider) Execute(ctx context.Context, model domain.Model, request inference.Request) (inference.Result, error) {
	_, p.hasClaude = upstreamauth.Claude(ctx)
	return p.Provider.Execute(ctx, model, request)
}

func TestExecuteDoesNotGiveClaudeCredentialToDifferentProvider(t *testing.T) {
	deps := fakeDeps()
	inspector := &inspectingClaudeProvider{Provider: deps.OpenAI}
	deps.Executor = New(deps.Classifier, router.NewPolicy(router.PolicyConfig{}), provider.NewRegistry(map[string]provider.Provider{"openai": inspector, "anthropic": deps.Anthropic}), deps.Conversations)
	ctx := upstreamauth.WithClaude(context.Background(), upstreamauth.ClaudeCredential{AccessToken: "native-secret", Beta: "feature-x"})
	if _, err := deps.Executor.Execute(ctx, deps.input(concreteModelInput("gpt-test"))); err != nil {
		t.Fatal(err)
	}
	if inspector.hasClaude {
		t.Fatal("Claude credential crossed provider boundary")
	}
}

func TestExecuteSkipsClassifierForCompatibleConversationPin(t *testing.T) {
	deps := fakeDepsWithPin("gpt-pinned", domain.T3)
	got, err := deps.Executor.Execute(context.Background(), deps.input(inputWithPreviousResponse()))
	if err != nil || deps.Classifier.Calls != 0 || deps.OpenAI.Calls != 1 || got.Result.Model != "gpt-pinned" {
		t.Fatalf("got=%+v deps=%+v err=%v", got, deps, err)
	}
}

func TestExecuteUsesClassifierForUncertainAutomaticRequest(t *testing.T) {
	deps := fakeDepsWithJudgment(domain.T4)
	got, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err != nil || deps.Classifier.Calls != 1 || got.Decision.Tier < domain.T4 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestAutoRouteDoesNotOfferExplicitOnlyModelToClassifier(t *testing.T) {
	deps := fakeDeps()
	reviewer := fakeModel("codex-auto-review", "openai", domain.T6, 0)
	reviewer.ExplicitOnly = true
	deps.Models = append([]domain.Model{reviewer}, deps.Models...)
	got, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err != nil || got.Decision.ModelID != "gpt-test" {
		t.Fatalf("automatic decision=%+v err=%v", got.Decision, err)
	}
	for _, modelID := range deps.Classifier.LastInput.AvailableModels {
		if modelID == reviewer.ID {
			t.Fatalf("reviewer offered to classifier: %v", deps.Classifier.LastInput.AvailableModels)
		}
	}
}

func TestExecuteExplicitOnlyModelWithoutClassifier(t *testing.T) {
	deps := fakeDeps()
	reviewer := fakeModel("codex-auto-review", "openai", domain.T6, 0)
	reviewer.ExplicitOnly = true
	deps.Models = append(deps.Models, reviewer)
	got, err := deps.Executor.Execute(context.Background(), deps.input(concreteModelInput(reviewer.ID)))
	if err != nil || got.Decision.ModelID != reviewer.ID || deps.Classifier.Calls != 0 {
		t.Fatalf("explicit decision=%+v classifier_calls=%d err=%v", got.Decision, deps.Classifier.Calls, err)
	}
}

func TestExecuteWritesDetailedContentSafeDebugTrace(t *testing.T) {
	deps := fakeDeps()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	deps.Executor = NewWithLogger(
		deps.Classifier,
		router.NewPolicy(router.PolicyConfig{}),
		provider.NewRegistry(map[string]provider.Provider{"openai": deps.OpenAI, "anthropic": deps.Anthropic}),
		deps.Conversations,
		logger,
	)
	input := newAutomaticInput()
	input.Request.Input[0].Text = "PROMPT-SECRET-7b92"
	deps.OpenAI.Result.Output = []inference.Item{{Type: "message", Text: "RESPONSE-SECRET-a31f"}}

	if _, err := deps.Executor.Execute(context.Background(), deps.input(input)); err != nil {
		t.Fatal(err)
	}
	trace := logs.String()
	for _, want := range []string{
		`"msg":"route.started"`,
		`"msg":"route.features"`,
		`"msg":"route.classifier.completed"`,
		`"msg":"route.decision"`,
		`"msg":"route.attempt.started"`,
		`"msg":"route.attempt.completed"`,
		`"response_id":"resp_test"`,
		`"model":"gpt-test"`,
		`"candidates"`,
	} {
		if !strings.Contains(trace, want) {
			t.Errorf("debug trace missing %s:\n%s", want, trace)
		}
	}
	for _, secret := range []string{"PROMPT-SECRET-7b92", "RESPONSE-SECRET-a31f"} {
		if strings.Contains(trace, secret) {
			t.Errorf("debug trace leaked %q:\n%s", secret, trace)
		}
	}
}

func TestExecuteTracesAllowlistedProviderInvalidRequestDiagnostic(t *testing.T) {
	deps := fakeDeps()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	deps.Executor = NewWithLogger(
		deps.Classifier,
		router.NewPolicy(router.PolicyConfig{}),
		provider.NewRegistry(map[string]provider.Provider{"openai": deps.OpenAI, "anthropic": deps.Anthropic}),
		deps.Conversations,
		logger,
	)
	deps.OpenAI.Err = &provider.Error{
		Kind:            provider.ErrorInvalidRequest,
		Status:          400,
		UpstreamCode:    "unsupported_parameter",
		UpstreamParam:   "input[0].tools[0].description",
		UpstreamMessage: "Unsupported parameter: 'input[0].tools[0].description'.",
		Err:             errors.New("private upstream error body"),
	}

	_, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err == nil {
		t.Fatal("expected provider error")
	}
	trace := logs.String()
	for _, want := range []string{
		`"upstream_status":400`,
		`"upstream_code":"unsupported_parameter"`,
		`"upstream_param":"input[0].tools[0].description"`,
		`"upstream_message":"Unsupported parameter: 'input[0].tools[0].description'."`,
	} {
		if !strings.Contains(trace, want) {
			t.Errorf("debug trace missing %s:\n%s", want, trace)
		}
	}
	if strings.Contains(trace, "private upstream error body") {
		t.Fatalf("debug trace leaked provider error: %s", trace)
	}
}

func TestExecuteHonorsConcreteModelWithoutClassifier(t *testing.T) {
	deps := fakeDeps()
	got, err := deps.Executor.Execute(context.Background(), deps.input(concreteModelInput("claude-test")))
	if err != nil || got.Decision.ModelID != "claude-test" || deps.Classifier.Calls != 0 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestAutoRouteExcludesProviderWithoutHostedTool(t *testing.T) {
	deps := fakeDepsWithHostedToolModels()
	got, err := deps.Executor.Execute(context.Background(), deps.input(hostedToolInput("web_search")))
	if err != nil || got.Decision.Provider != "openai" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestAutoRouteExcludesNonOpenAIModelForNativeCodexTools(t *testing.T) {
	tests := map[string]func(*inference.Request){
		"responses lite": func(request *inference.Request) {
			request.Input = append([]inference.Item{{Type: "additional_tools", Role: "developer", Tools: []inference.Tool{{Type: "function", Name: "lookup"}}}}, request.Input...)
		},
		"custom continuation": func(request *inference.Request) {
			request.Input = append(request.Input, inference.Item{Type: "custom_tool_call", CallID: "call_patch", Name: "apply_patch", Input: "patch"})
		},
		"custom definition": func(request *inference.Request) {
			request.Tools = []inference.Tool{{Type: "custom", Name: "apply_patch", Format: &inference.ToolFormat{Type: "grammar", Definition: "start: PATCH"}}}
		},
	}
	for name, modify := range tests {
		t.Run(name, func(t *testing.T) {
			deps := fakeDeps()
			deps.Models = []domain.Model{
				fakeModel("anthropic-functions", "anthropic", domain.T4, 1),
				fakeModel("openai-native", "openai", domain.T4, 2),
			}
			deps.Models[0].Capabilities.Functions = true
			deps.Models[1].Capabilities.Functions = true
			input := newAutomaticInput()
			modify(&input.Request)

			got, err := deps.Executor.Execute(context.Background(), deps.input(input))
			if err != nil || got.Decision.ModelID != "openai-native" || deps.OpenAI.Calls != 1 || deps.Anthropic.Calls != 0 {
				t.Fatalf("got=%+v openai_calls=%d anthropic_calls=%d err=%v", got, deps.OpenAI.Calls, deps.Anthropic.Calls, err)
			}
		})
	}
}

func TestAutoRouteExcludesUnavailableModel(t *testing.T) {
	deps := fakeDepsWithUnavailableCheapModel()
	got, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err != nil || got.Decision.ModelID == "unavailable-cheap" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestExecuteRejectsBeforeProviderWhenAttemptCannotBePersisted(t *testing.T) {
	deps := fakeDeps()
	deps.Conversations.BeginAttemptErr = errors.New("sqlite unavailable")
	_, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err == nil || deps.OpenAI.Calls != 0 {
		t.Fatalf("calls=%d err=%v", deps.OpenAI.Calls, err)
	}
}

func TestExecuteFailsAttemptWhenProviderFails(t *testing.T) {
	deps := fakeDeps()
	deps.OpenAI.Err = errors.New("provider unavailable")
	_, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err == nil || deps.Conversations.FailCalls != 1 {
		t.Fatalf("fail calls=%d err=%v", deps.Conversations.FailCalls, err)
	}
}

func TestExecuteRewritesAndCommitsOnlyGatewayResult(t *testing.T) {
	deps := fakeDeps()
	deps.OpenAI.Result = inference.Result{ID: "provider-response", Model: "provider-model", ProviderRequestID: "upstream-1", Status: "completed"}
	got, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err != nil || got.Result.ID != deps.Conversations.Turn.ResponseID || got.Result.Model != got.Decision.ModelID || got.Result.ProviderRequestID != "" || deps.Conversations.Committed.ID != got.Result.ID || deps.Conversations.Committed.Model != got.Result.Model || deps.Conversations.Committed.ProviderRequestID != "upstream-1" {
		t.Fatalf("got=%+v committed=%+v err=%v", got, deps.Conversations.Committed, err)
	}
}

func TestExecuteRejectsUnacceptableProviderStatusBeforeCommit(t *testing.T) {
	deps := fakeDeps()
	deps.OpenAI.Result.Status = "failed"
	_, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err == nil || deps.Conversations.CommitCalls != 0 || deps.Conversations.FailCalls != 1 {
		t.Fatalf("commit=%d failed=%d err=%v", deps.Conversations.CommitCalls, deps.Conversations.FailCalls, err)
	}
}

func TestExecuteCommitsIncompleteProviderStatus(t *testing.T) {
	deps := fakeDeps()
	deps.OpenAI.Result = inference.Result{ID: "provider-response", ProviderRequestID: "upstream-1", Status: "incomplete"}
	got, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if err != nil || got.Result.Status != "incomplete" || deps.Conversations.CommitCalls != 1 || deps.Conversations.FailCalls != 0 {
		t.Fatalf("status=%q commit=%d failed=%d err=%v", got.Result.Status, deps.Conversations.CommitCalls, deps.Conversations.FailCalls, err)
	}
}

type fakeDependencies struct {
	Executor      *Service
	Classifier    *fakeClassifier
	OpenAI        *fakeProvider
	Anthropic     *fakeProvider
	Conversations *fakeConversations
	Models        []domain.Model
}

func (d *fakeDependencies) input(input Input) Input {
	input.Models = append([]domain.Model(nil), d.Models...)
	return input
}

func fakeDeps() *fakeDependencies {
	classifier := &fakeClassifier{Judgment: domain.ClassifierJudgment{MinimumTier: domain.T4, TierConfidence: 1, TaskType: domain.TaskGeneration}}
	openai := &fakeProvider{Result: inference.Result{ID: "provider-response", Model: "provider-model", ProviderRequestID: "upstream-1", Status: "completed"}}
	anthropic := &fakeProvider{Result: inference.Result{ID: "provider-response", Model: "provider-model", ProviderRequestID: "upstream-2", Status: "completed"}}
	conversations := &fakeConversations{Turn: conversation.Turn{ConversationID: "conv_test", ResponseID: "resp_test", ClientID: "client_test", Floor: domain.T0}}
	deps := &fakeDependencies{Classifier: classifier, OpenAI: openai, Anthropic: anthropic, Conversations: conversations}
	deps.Models = []domain.Model{
		fakeModel("gpt-test", "openai", domain.T4, 1),
		fakeModel("claude-test", "anthropic", domain.T4, 2),
	}
	deps.Executor = New(classifier, router.NewPolicy(router.PolicyConfig{}), provider.NewRegistry(map[string]provider.Provider{"openai": openai, "anthropic": anthropic}), conversations)
	return deps
}

func fakeDepsWithPin(modelID string, tier domain.Tier) *fakeDependencies {
	deps := fakeDeps()
	deps.Models = []domain.Model{fakeModel(modelID, "openai", tier, 1), fakeModel("stronger", "anthropic", domain.T4, 2)}
	deps.Conversations.Turn.Pin = router.Pin{ModelID: modelID, Provider: "openai", Floor: tier}
	deps.Conversations.Turn.Floor = tier
	return deps
}

func fakeDepsWithJudgment(tier domain.Tier) *fakeDependencies {
	deps := fakeDeps()
	deps.Classifier.Judgment.MinimumTier = tier
	return deps
}

func fakeDepsWithHostedToolModels() *fakeDependencies {
	deps := fakeDeps()
	deps.Models = []domain.Model{
		fakeModel("openai-tools", "openai", domain.T4, 2),
		fakeModel("anthropic-no-tools", "anthropic", domain.T4, 1),
	}
	deps.Models[0].Capabilities.HostedTools = map[string]bool{"web_search": true}
	return deps
}

func fakeDepsWithUnavailableCheapModel() *fakeDependencies {
	deps := fakeDeps()
	deps.Models = []domain.Model{
		fakeModel("unavailable-cheap", "openai", domain.T4, 1),
		fakeModel("available", "anthropic", domain.T4, 2),
	}
	deps.Models[0].Available = false
	return deps
}

func fakeModel(id, providerID string, tier domain.Tier, order int) domain.Model {
	return domain.Model{ID: id, UpstreamID: id, Provider: providerID, Tier: tier, Order: order, Available: true, ContextWindow: 32_000, MaxOutputTokens: 4_096, DefaultSuccessPrior: 1, Capabilities: domain.Capabilities{Text: true}, Pricing: domain.Pricing{}}
}

func newAutomaticInput() Input {
	return Input{ClientID: "client_test", Request: inference.Request{Model: "mindctl-auto", Input: []inference.Item{{Type: "message", Role: "user", Text: "hello"}}}}
}

func inputWithPreviousResponse() Input {
	in := newAutomaticInput()
	in.Request.PreviousResponseID = "resp_previous"
	return in
}

func concreteModelInput(model string) Input {
	in := newAutomaticInput()
	in.Request.Model = model
	return in
}

func hostedToolInput(tool string) Input {
	in := newAutomaticInput()
	in.Features.HostedToolTypes = []string{tool}
	return in
}

func TestNormalizedFeaturesTreatsWebSearchAsHostedTool(t *testing.T) {
	features := normalizedFeatures(domain.RequestFeatures{}, inference.Request{
		Input: []inference.Item{{Type: "message", Role: "user", Text: "hello"}},
		Tools: []inference.Tool{{Type: "web_search"}},
	}, conversation.Turn{})
	if !features.NeedsHostedTools || features.NeedsFunctions || features.NeedsNativeTools || len(features.HostedToolTypes) != 1 || features.HostedToolTypes[0] != "web_search" {
		t.Fatalf("features=%+v", features)
	}
}

func TestNormalizedFeaturesTreatsComputerCallOutputAsNativeFunctionUse(t *testing.T) {
	features := normalizedFeatures(domain.RequestFeatures{}, inference.Request{
		Input: []inference.Item{{
			Type:   "computer_call_output",
			CallID: "call_computer",
			Output: json.RawMessage(`""`),
		}},
	}, conversation.Turn{})
	if !features.NeedsFunctions || !features.NeedsNativeTools {
		t.Fatalf("features=%+v", features)
	}
}

type fakeClassifier struct {
	Calls     int
	Judgment  domain.ClassifierJudgment
	Err       error
	LastInput classifier.Input
}

func (f *fakeClassifier) Classify(_ context.Context, input classifier.Input) (domain.ClassifierJudgment, error) {
	f.Calls++
	f.LastInput = input
	return f.Judgment, f.Err
}

type fakeProvider struct {
	Calls    int
	Failures int
	Result   inference.Result
	Err      error
	Request  inference.Request
}

func (f *fakeProvider) Execute(_ context.Context, _ domain.Model, request inference.Request) (inference.Result, error) {
	f.Calls++
	f.Request = request
	if f.Failures > 0 {
		f.Failures--
		return inference.Result{}, &provider.Error{Kind: provider.ErrorRateLimit, Status: 429}
	}
	return f.Result, f.Err
}

func (f *fakeProvider) Stream(context.Context, domain.Model, inference.Request) (provider.Stream, error) {
	return nil, errors.New("streaming is not part of this executor test")
}

type fakeConversations struct {
	Turn            conversation.Turn
	BeginAttemptErr error
	CommitErr       error
	BeginCalls      int
	CommitCalls     int
	FailCalls       int
	AccountIDs      []string
	Committed       inference.Result
	Savings         []savings.Record
}

func (f *fakeConversations) Start(_ context.Context, clientID string, request inference.Request) (conversation.Turn, error) {
	turn := f.Turn
	turn.ClientID = clientID
	return turn, nil
}

func (f *fakeConversations) Resume(context.Context, string, string) (conversation.Turn, error) {
	return f.Turn, nil
}

func (f *fakeConversations) BeginAttempt(ctx context.Context, turn conversation.Turn, _ router.Decision) (conversation.Attempt, error) {
	f.BeginCalls++
	if accountID := conversation.AccountID(ctx); accountID != "" {
		f.AccountIDs = append(f.AccountIDs, accountID)
	}
	if f.BeginAttemptErr != nil {
		return conversation.Attempt{}, f.BeginAttemptErr
	}
	return conversation.Attempt{ID: "att_test", ResponseID: turn.ResponseID, ClientID: turn.ClientID}, nil
}

func (f *fakeConversations) CommitResult(_ context.Context, _ conversation.Turn, _ router.Pin, result inference.Result) error {
	f.CommitCalls++
	f.Committed = result
	return f.CommitErr
}

func (f *fakeConversations) RecordSavings(_ context.Context, _ conversation.Attempt, record savings.Record) error {
	f.Savings = append(f.Savings, record)
	return nil
}

func (f *fakeConversations) FailAttempt(context.Context, conversation.Attempt, string, error) error {
	f.FailCalls++
	return nil
}

func (f *fakeConversations) RaiseFloor(context.Context, conversation.Turn, domain.Tier) error {
	return nil
}

type fakeCompressor struct {
	metrics compression.Metrics
	err     error
}

func (f fakeCompressor) Compress(_ context.Context, _ domain.Model, _, _ string, request inference.Request, _ []int) (inference.Request, compression.Metrics, error) {
	if f.err != nil {
		return inference.Request{}, compression.Metrics{}, f.err
	}
	return request, f.metrics, nil
}

func TestExecuteDoesNotForwardUncompressedRequestWhenCompressionFails(t *testing.T) {
	deps := fakeDeps()
	deps.Executor = NewWithCompressor(deps.Classifier, router.NewPolicy(router.PolicyConfig{}),
		provider.NewRegistry(map[string]provider.Provider{"openai": deps.OpenAI, "anthropic": deps.Anthropic}), deps.Conversations,
		fakeCompressor{err: compression.ErrUnavailable}, nil)

	_, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput()))
	if !errors.Is(err, compression.ErrUnavailable) {
		t.Fatalf("error = %v, want compression unavailable", err)
	}
	if deps.OpenAI.Calls != 0 || deps.Conversations.FailCalls != 1 || deps.Conversations.CommitCalls != 0 {
		t.Fatalf("provider calls=%d fail calls=%d commit calls=%d", deps.OpenAI.Calls, deps.Conversations.FailCalls, deps.Conversations.CommitCalls)
	}
}

func TestExecuteForwardsUncompressedRequestWhenCompressionIsOptional(t *testing.T) {
	deps := fakeDeps()
	compressor := &fakeCompressor{err: compression.ErrUnavailable}
	deps.Executor = NewWithCompressor(deps.Classifier, router.NewPolicy(router.PolicyConfig{}),
		provider.NewRegistry(map[string]provider.Provider{"openai": deps.OpenAI, "anthropic": deps.Anthropic}), deps.Conversations,
		compressor, nil)
	deps.Executor.SetCompressionOptional(true)

	if _, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput())); err != nil {
		t.Fatalf("error = %v, want uncompressed request forwarded", err)
	}
	if deps.OpenAI.Calls != 1 || !deps.Executor.CompressionBypassed() {
		t.Fatalf("provider calls=%d bypassed=%t", deps.OpenAI.Calls, deps.Executor.CompressionBypassed())
	}

	compressor.err = nil
	if _, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput())); err != nil {
		t.Fatal(err)
	}
	if deps.Executor.CompressionBypassed() {
		t.Fatal("bypass still reported after compression recovered")
	}

	// Turned off while the router runs, and bypassing until then.
	compressor.err = compression.ErrUnavailable
	if _, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput())); err != nil || !deps.Executor.CompressionBypassed() {
		t.Fatalf("error = %v, bypassed=%t", err, deps.Executor.CompressionBypassed())
	}
	deps.Executor.SetCompressor(nil)
	deps.Executor.SetCompressionOptional(false)
	if _, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput())); err != nil || deps.Executor.CompressionBypassed() {
		t.Fatalf("error = %v, bypassed=%t", err, deps.Executor.CompressionBypassed())
	}
}

func TestExecuteForwardsOriginalRequestWhenCompressionRejectsRewrite(t *testing.T) {
	deps := fakeDeps()
	deps.Executor = NewWithCompressor(deps.Classifier, router.NewPolicy(router.PolicyConfig{}),
		provider.NewRegistry(map[string]provider.Provider{"openai": deps.OpenAI, "anthropic": deps.Anthropic}), deps.Conversations,
		fakeCompressor{err: fmt.Errorf("%w: message 0 (user): user text changed", compression.ErrRejected)}, nil)

	if _, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput())); err != nil {
		t.Fatalf("error = %v, want original request forwarded", err)
	}
	if deps.OpenAI.Calls != 1 || deps.Conversations.CommitCalls != 1 {
		t.Fatalf("provider calls=%d commit calls=%d", deps.OpenAI.Calls, deps.Conversations.CommitCalls)
	}
}

func TestExecuteRecordsRoutingAndCompressionSavings(t *testing.T) {
	deps := fakeDeps()
	deps.Models[0].Pricing = domain.Pricing{InputPerMillion: 1, OutputPerMillion: 2}
	deps.Models[1].Pricing = domain.Pricing{InputPerMillion: 10, OutputPerMillion: 20}
	deps.OpenAI.Result.Usage = inference.Usage{InputTokens: 1_000_000, OutputTokens: 500_000, Known: true}
	deps.Executor = NewWithCompressor(deps.Classifier, router.NewPolicy(router.PolicyConfig{}),
		provider.NewRegistry(map[string]provider.Provider{"openai": deps.OpenAI, "anthropic": deps.Anthropic}), deps.Conversations,
		fakeCompressor{metrics: compression.Metrics{TokensBefore: 3_000_000, TokensAfter: 1_000_000, TokensSaved: 2_000_000}}, nil)
	in := deps.input(newAutomaticInput())
	in.SavingsBaseline = "claude-test"

	got, err := deps.Executor.Execute(context.Background(), in)
	if err != nil || got.Decision.ModelID != "gpt-test" {
		t.Fatalf("decision=%+v err=%v", got.Decision, err)
	}
	if len(deps.Conversations.Savings) != 1 {
		t.Fatalf("savings records = %d", len(deps.Conversations.Savings))
	}
	record := deps.Conversations.Savings[0]
	if record.BaselineModelID != "claude-test" || record.ActualCost != 2 || record.BaselineCost != 20 ||
		record.RoutingSavings() != 18 || record.CompressionTokensSaved != 2_000_000 || record.CompressionSavings != 2 {
		t.Fatalf("savings record = %+v", record)
	}
}

func TestExecuteRecordsNoSavingsForFailedAttempt(t *testing.T) {
	deps := fakeDeps()
	deps.OpenAI.Result.Status = "failed"
	if _, err := deps.Executor.Execute(context.Background(), deps.input(newAutomaticInput())); err == nil {
		t.Fatal("failed provider status succeeded")
	}
	if len(deps.Conversations.Savings) != 0 {
		t.Fatalf("savings recorded for failed attempt: %+v", deps.Conversations.Savings)
	}
}
