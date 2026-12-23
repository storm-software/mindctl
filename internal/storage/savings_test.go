package storage

import (
	"math"
	"testing"
)

func TestSavingsTotalsIncludeToolContext(t *testing.T) {
	var total SavingsTotals
	total.Add(SavingsTotals{BaselineCost: 0.04, ActualCost: 0.03, ToolTokensBefore: 10_000, ToolTokensSaved: 9_800, ToolSavings: 0.0196})
	total.Add(SavingsTotals{ToolTokensBefore: 5_000, CompressionSavings: 0.001})
	if total.ToolTokensBefore != 15_000 || total.ToolTokensSaved != 9_800 {
		t.Errorf("tool tokens = %d/%d", total.ToolTokensBefore, total.ToolTokensSaved)
	}
	if got := total.TotalSavings(); math.Abs(got-0.0306) > 1e-9 {
		t.Errorf("total savings = %v, want 0.0306", got)
	}
}
