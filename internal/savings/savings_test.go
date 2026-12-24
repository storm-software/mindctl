package savings

import (
	"math"
	"testing"

	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
)

func approx(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func TestCostHonorsProviderCacheSemantics(t *testing.T) {
	pricing := domain.Pricing{InputPerMillion: 10, CachedInputPerMillion: 1, OutputPerMillion: 20, PerRequestUSD: 0.5}
	usage := inference.Usage{InputTokens: 1_000_000, CachedInputTokens: 400_000, OutputTokens: 100_000, Known: true}

	// OpenAI and Gemini input tokens include cached tokens.
	approx(t, "openai cost", Cost(pricing, usage, "openai"), 6+0.4+2+0.5)
	// Anthropic reports cache reads in addition to input tokens.
	approx(t, "anthropic cost", Cost(pricing, usage, "anthropic"), 10+0.4+2+0.5)
	approx(t, "unknown usage cost", Cost(pricing, inference.Usage{InputTokens: 1_000_000}, "openai"), 0)
}

func TestCostPricesCacheWritesAtCacheWriteRate(t *testing.T) {
	pricing := domain.Pricing{InputPerMillion: 10, CachedInputPerMillion: 1, CacheWriteInputPerMillion: 12.5, OutputPerMillion: 20}
	usage := inference.Usage{InputTokens: 1_000_000, CachedInputTokens: 400_000, CacheWriteInputTokens: 200_000, OutputTokens: 100_000, Known: true}

	// Anthropic input_tokens excludes both cache reads and cache writes.
	approx(t, "anthropic cost", Cost(pricing, usage, "anthropic"), 10+0.4+2.5+2)
	// Providers that fold cache writes into input tokens are not billed twice.
	approx(t, "openai cost", Cost(pricing, usage, "openai"), 4+0.4+2.5+2)
}

func TestComputePricesObservedUsageAtBaselineAndServedRates(t *testing.T) {
	served := domain.Model{ID: "small", Provider: "openai", Pricing: domain.Pricing{InputPerMillion: 1, CachedInputPerMillion: 0.1, OutputPerMillion: 4}}
	baseline := domain.Model{ID: "large", Provider: "anthropic", Pricing: domain.Pricing{InputPerMillion: 10, CachedInputPerMillion: 1, OutputPerMillion: 40}}
	record := Compute(Input{
		Served:      served,
		Baseline:    &baseline,
		Usage:       inference.Usage{InputTokens: 2_000_000, CachedInputTokens: 1_000_000, OutputTokens: 500_000, Known: true},
		Compression: Compression{TokensBefore: 3_000_000, TokensSaved: 1_000_000},
	})

	approx(t, "actual cost", record.ActualCost, 1+0.1+2)
	// The baseline is priced with the served provider's token semantics.
	approx(t, "baseline cost", record.BaselineCost, 10+1+20)
	approx(t, "routing savings", record.RoutingSavings(), 31-3.1)
	approx(t, "compression savings", record.CompressionSavings, 1)
	approx(t, "total savings", record.TotalSavings(), 27.9+1)
	if record.BaselineProvider != "anthropic" || record.BaselineModelID != "large" {
		t.Errorf("baseline = %s/%s", record.BaselineProvider, record.BaselineModelID)
	}
	if record.InputTokens != 2_000_000 || record.CachedInputTokens != 1_000_000 || record.OutputTokens != 500_000 {
		t.Errorf("tokens = %d/%d/%d", record.InputTokens, record.CachedInputTokens, record.OutputTokens)
	}
	if record.CompressionTokensBefore != 3_000_000 || record.CompressionTokensSaved != 1_000_000 {
		t.Errorf("compression tokens = %d/%d", record.CompressionTokensBefore, record.CompressionTokensSaved)
	}
}

func TestComputeKeepsNegativeRoutingSavingsAndHandlesMissingInputs(t *testing.T) {
	cheap := domain.Model{ID: "cheap", Provider: "openai", Pricing: domain.Pricing{InputPerMillion: 1}}
	pricey := domain.Model{ID: "pricey", Provider: "openai", Pricing: domain.Pricing{InputPerMillion: 5}}
	usage := inference.Usage{InputTokens: 1_000_000, Known: true}

	escalated := Compute(Input{Served: pricey, Baseline: &cheap, Usage: usage})
	approx(t, "escalated routing savings", escalated.RoutingSavings(), -4)

	unpriced := Compute(Input{Served: cheap, Usage: usage})
	if unpriced.BaselineModelID != "" {
		t.Errorf("unpriced baseline = %q", unpriced.BaselineModelID)
	}
	approx(t, "unpriced routing savings", unpriced.RoutingSavings(), 0)

	unknown := Compute(Input{Served: cheap, Baseline: &pricey, Compression: Compression{TokensBefore: 10, TokensSaved: 20}})
	if unknown.BaselineModelID != "pricey" || unknown.ActualCost != 0 || unknown.BaselineCost != 0 {
		t.Errorf("unknown usage record = %+v", unknown)
	}
	if unknown.CompressionTokensSaved != 0 || unknown.CompressionSavings != 0 {
		t.Errorf("inconsistent compression metrics were recorded: %+v", unknown)
	}
}

func TestComputeToolContextSavings(t *testing.T) {
	served := domain.Pricing{InputPerMillion: 2}
	priced := func(perMillion float64) domain.Pricing { return domain.Pricing{InputPerMillion: perMillion} }
	for _, test := range []struct {
		name                    string
		pricing                 domain.Pricing
		tool, compression       Compression
		before, saved           int64
		toolUSD, compressionUSD float64
	}{
		{"reduction alone", served, Compression{10_000, 9_800}, Compression{}, 10_000, 9_800, 0.0196, 0},
		{"reduction then compression", served, Compression{10_000, 9_800}, Compression{1_000, 500}, 10_000, 9_800, 0.0196, 0.001},
		{"eligible but unchanged", served, Compression{10_000, 0}, Compression{}, 10_000, 0, 0, 0},
		{"nothing eligible", served, Compression{}, Compression{}, 0, 0, 0, 0},
		{"everything saved", served, Compression{10, 10}, Compression{}, 10, 10, 0.00002, 0},
		{"saved above original", served, Compression{10, 20}, Compression{1_000, 500}, 0, 0, 0, 0.001},
		{"negative saved", served, Compression{10, -1}, Compression{}, 0, 0, 0, 0},
		{"negative original", served, Compression{-10, -20}, Compression{}, 0, 0, 0, 0},
		{"missing price keeps counts", domain.Pricing{}, Compression{10_000, 9_800}, Compression{}, 10_000, 9_800, 0, 0},
		{"negative price keeps counts", priced(-2), Compression{10_000, 9_800}, Compression{}, 10_000, 9_800, 0, 0},
		{"NaN price keeps counts", priced(math.NaN()), Compression{10_000, 9_800}, Compression{}, 10_000, 9_800, 0, 0},
		{"infinite price keeps counts", priced(math.Inf(1)), Compression{10_000, 9_800}, Compression{}, 10_000, 9_800, 0, 0},
		// Tool savings are gross: cache rates never discount them.
		{"cache rates are ignored", domain.Pricing{InputPerMillion: 2, CachedInputPerMillion: 0.2, CacheWriteInputPerMillion: 2.5}, Compression{10_000, 9_800}, Compression{}, 10_000, 9_800, 0.0196, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Usage is unknown, so only the measured reductions count.
			record := Compute(Input{
				Served: domain.Model{ID: "served", Provider: "openai", Pricing: test.pricing}, Baseline: &domain.Model{ID: "large", Pricing: priced(10)},
				ToolContext: test.tool, Compression: test.compression,
			})
			if record.ToolTokensBefore != test.before || record.ToolTokensSaved != test.saved {
				t.Errorf("tool tokens = %d/%d, want %d/%d", record.ToolTokensBefore, record.ToolTokensSaved, test.before, test.saved)
			}
			approx(t, "tool savings", record.ToolSavings, test.toolUSD)
			approx(t, "compression savings", record.CompressionSavings, test.compressionUSD)
			approx(t, "routing savings", record.RoutingSavings(), 0)
			approx(t, "total savings", record.TotalSavings(), test.toolUSD+test.compressionUSD)
		})
	}
}

func TestToolContextSavingsAddToRoutingAcrossCacheClasses(t *testing.T) {
	small := domain.Model{ID: "small", Provider: "openai", Pricing: domain.Pricing{InputPerMillion: 2, CachedInputPerMillion: 0.2, CacheWriteInputPerMillion: 2.5}}
	large := domain.Model{ID: "large", Provider: "openai", Pricing: domain.Pricing{InputPerMillion: 4, CachedInputPerMillion: 0.4, CacheWriteInputPerMillion: 5}}
	for _, test := range []struct {
		name             string
		served, baseline domain.Model
		usage            inference.Usage
		routing, tool    float64
	}{
		{"uncached", small, large, inference.Usage{Known: true, InputTokens: 100_000}, 0.2, 0.0196},
		{"cache read", small, large, inference.Usage{Known: true, InputTokens: 100_000, CachedInputTokens: 100_000}, 0.02, 0.0196},
		{"cache write", small, large, inference.Usage{Known: true, InputTokens: 100_000, CacheWriteInputTokens: 100_000}, 0.25, 0.0196},
		{"negative routing is kept", large, small, inference.Usage{Known: true, InputTokens: 100_000}, -0.2, 0.0392},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := Compute(Input{Served: test.served, Baseline: &test.baseline, Usage: test.usage, ToolContext: Compression{10_000, 9_800}})
			approx(t, "routing savings", record.RoutingSavings(), test.routing)
			approx(t, "tool savings", record.ToolSavings, test.tool)
			approx(t, "total savings", record.TotalSavings(), test.routing+test.tool)
		})
	}
}

func TestBaselineSelection(t *testing.T) {
	models := []domain.Model{
		{ID: "mid", Provider: "openai", Tier: domain.T3, Available: true, Order: 0},
		{ID: "top-b", Provider: "openai", Tier: domain.T5, Available: true, Order: 2},
		{ID: "top-a", Provider: "anthropic", Tier: domain.T5, Available: true, Order: 1},
		{ID: "disabled", Provider: "openai", Tier: domain.T6, Order: 3},
		{ID: "explicit-only", Provider: "openai", Tier: domain.T6, Available: true, ExplicitOnly: true, Order: 4},
	}
	for _, test := range []struct {
		name, requested, configured, want string
	}{
		{"explicit request is its own baseline", "mid", "top-b", "mid"},
		{"explicit-only request is its own baseline", "explicit-only", "", "explicit-only"},
		{"configured baseline for automatic routing", inference.AutomaticModel, "mid", "mid"},
		{"highest routable tier by catalog order", inference.AutomaticModel, "", "top-a"},
		{"unknown configured baseline falls back", inference.AutomaticModel, "missing", "top-a"},
		{"unknown explicit model has no baseline", "missing", "mid", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := Baseline(models, test.requested, test.configured)
			if test.want == "" {
				if got != nil {
					t.Fatalf("baseline = %q, want none", got.ID)
				}
				return
			}
			if got == nil || got.ID != test.want {
				t.Fatalf("baseline = %v, want %q", got, test.want)
			}
		})
	}
	if Baseline(nil, inference.AutomaticModel, "") != nil {
		t.Error("empty catalog produced a baseline")
	}
}

func TestTokenClassesMatchSavingsPricing(t *testing.T) {
	for _, tc := range []struct {
		name, provider                     string
		usage                              inference.Usage
		uncached, read, write, outputCount int64
	}{
		{"anthropic reports disjoint counts", "anthropic", inference.Usage{Known: true, InputTokens: 10, CachedInputTokens: 900, CacheWriteInputTokens: 90, OutputTokens: 5}, 10, 900, 90, 5},
		{"openai reports cached as a subset", "openai", inference.Usage{Known: true, InputTokens: 1000, CachedInputTokens: 900, OutputTokens: 5}, 100, 900, 0, 5},
		{"gemini caps cached at input", "gemini", inference.Usage{Known: true, InputTokens: 100, CachedInputTokens: 900, OutputTokens: 5}, 0, 100, 0, 5},
		{"negative counts are zero", "openai", inference.Usage{Known: true, InputTokens: -1, CachedInputTokens: -1, OutputTokens: -1}, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uncached, read, write, output := TokenClasses(tc.provider, tc.usage)
			if uncached != tc.uncached || read != tc.read || write != tc.write || output != tc.outputCount {
				t.Fatalf("TokenClasses() = %d, %d, %d, %d; want %d, %d, %d, %d", uncached, read, write, output, tc.uncached, tc.read, tc.write, tc.outputCount)
			}
			pricing := domain.Pricing{InputPerMillion: 1e6, CachedInputPerMillion: 1e5, CacheWriteInputPerMillion: 1e7, OutputPerMillion: 1e8}
			want := float64(uncached) + float64(read)*.1 + float64(write)*10 + float64(output)*100
			if got := Cost(pricing, tc.usage, tc.provider); math.Abs(got-want) > 1e-9 {
				t.Fatalf("Cost() = %v; want %v from token classes", got, want)
			}
		})
	}
}
