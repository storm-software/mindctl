package executor

import (
	"context"
	"encoding/json"

	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/savings"
)

// recordSavings prices a committed attempt against its baseline. The result
// is already durable, so a telemetry failure is traced rather than returned.
func (s *Service) recordSavings(
	ctx context.Context,
	in Input,
	attempt conversation.Attempt,
	served domain.Model,
	usage inference.Usage,
	reduced reductions,
) {
	record := savings.Compute(savings.Input{
		Served:      served,
		Baseline:    savings.Baseline(in.Models, in.Request.Model, in.SavingsBaseline),
		Usage:       usage,
		ToolContext: savings.Compression{TokensBefore: reduced.toolContext.TokensBefore, TokensSaved: reduced.toolContext.TokensSaved},
		Compression: savings.Compression{TokensBefore: reduced.compression.TokensBefore, TokensSaved: reduced.compression.TokensSaved},
	})
	if err := s.conversations.RecordSavings(ctx, attempt, record); err != nil {
		s.trace("route.savings.failed", "response_id", attempt.ResponseID, "attempt_id", attempt.ID, "error_kind", errorKind(err))
		return
	}
	s.trace("route.savings.recorded",
		"response_id", attempt.ResponseID,
		"attempt_id", attempt.ID,
		"baseline_provider", record.BaselineProvider,
		"baseline_model", record.BaselineModelID,
		"actual_cost_usd", record.ActualCost,
		"baseline_cost_usd", record.BaselineCost,
		"routing_savings_usd", record.RoutingSavings(),
		"tool_tokens_saved", record.ToolTokensSaved,
		"tool_savings_usd", record.ToolSavings,
		"compression_tokens_saved", record.CompressionTokensSaved,
		"compression_savings_usd", record.CompressionSavings,
	)
}

// requestTokens estimates the most input tokens of a request, from its size
// with a token for every three bytes, up to the context window.
func requestTokens(model domain.Model, request inference.Request, turn conversation.Turn) inference.Usage {
	request.Input = turn.TranscriptFor(model.Provider)
	body, err := json.Marshal(request)
	tokens := int64(len(body)+2) / 3
	if model.ContextWindow > 0 && (err != nil || tokens > model.ContextWindow) {
		tokens = model.ContextWindow
	}
	usage := inference.Usage{Known: err == nil || model.ContextWindow > 0, InputTokens: tokens}
	// At the dearest input price, because it may be written to a cache.
	if model.Pricing.CacheWriteInputPerMillion > model.Pricing.InputPerMillion {
		usage.CacheWriteInputTokens = tokens
		if model.Provider == "anthropic" {
			usage.InputTokens = 0 // The others count it among the input.
		}
	}
	return usage
}

// maxCost prices an input with the longest output that the request allows. It
// is zero when the price or that length is not known.
func maxCost(model domain.Model, request inference.Request, input inference.Usage) float64 {
	output := request.MaxOutputTokens
	if output <= 0 {
		output = model.MaxOutputTokens
	}
	if output <= 0 {
		output = model.ContextWindow
	}
	if !input.Known || !model.Priced() || output <= 0 {
		return 0
	}
	input.OutputTokens = max(output, input.OutputTokens)
	return savings.Cost(model.Pricing, input, model.Provider)
}

// observedMaxCost is maxCost with the input that the provider reported before
// a response was cut off, if it did. How much it went on to write is not known.
func observedMaxCost(model domain.Model, request inference.Request, usage inference.Usage) float64 {
	return maxCost(model, request, usage)
}
