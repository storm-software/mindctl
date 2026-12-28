package executor

import (
	"math"
	"net"
	"strings"
	"testing"

	"github.com/storm-software/mindctl/internal/conversation"
	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/provider"
)

func TestMaxCost(t *testing.T) {
	claude := domain.Model{ID: "m", Provider: "anthropic", ContextWindow: 200_000, MaxOutputTokens: 10_000,
		Pricing: domain.Pricing{InputPerMillion: 4, CachedInputPerMillion: 0.4, CacheWriteInputPerMillion: 5, OutputPerMillion: 20}}
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	request := inference.Request{Model: "m"}
	// Larger than the window: all of it written to the cache, and all output.
	request.Instructions = strings.Repeat("word ", 200_000)
	full := requestTokens(claude, request, conversation.Turn{})
	near("a full window", maxCost(claude, request, full), 200_000*5e-6+10_000*20e-6)
	other := claude
	other.Provider = "openai"
	near("cache writes among the input", maxCost(other, request, requestTokens(other, request, conversation.Turn{})), 200_000*5e-6+10_000*20e-6)
	request.MaxOutputTokens = 1000
	near("a short output", maxCost(claude, request, full), 200_000*5e-6+1000*20e-6)
	// The provider said that most of it came from the cache.
	seen := inference.Usage{Known: true, InputTokens: 1000, CachedInputTokens: 100_000, OutputTokens: 1}
	near("reported input", observedMaxCost(claude, request, seen), 1000*4e-6+100_000*0.4e-6+1000*20e-6)
	near("nothing reported", observedMaxCost(claude, request, inference.Usage{}), 0)
	small := requestTokens(claude, inference.Request{Instructions: strings.Repeat("a", 3000)}, conversation.Turn{})
	if small.CacheWriteInputTokens < 1000 || small.CacheWriteInputTokens > 2000 {
		t.Errorf("3000 bytes are %d tokens", small.CacheWriteInputTokens)
	}

	borrowed, endless := claude, claude
	borrowed.PriceBorrowed = true
	endless.MaxOutputTokens, endless.ContextWindow = 0, 0
	request.MaxOutputTokens = 0
	near("a borrowed price", maxCost(borrowed, request, full), 0)
	near("no known length", maxCost(endless, request, full), 0)

	if !refused(&provider.Error{Kind: provider.ErrorRetryable, Err: &net.OpError{Op: "dial"}}) || refused(&provider.Error{Kind: provider.ErrorRetryable, Err: &net.OpError{Op: "read"}}) {
		t.Error("only a provider that was never reached is free")
	}
}
