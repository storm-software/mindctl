package router

import (
	"github.com/storm-software/mindctl/internal/domain"
	"testing"
)

func TestUnavailableClassifierFallsBackToT4(t *testing.T) {
	got, err := NewPolicy(PolicyConfig{}).Decide(DecisionInput{Floor: FloorFromJudgment(nil, nil, domain.T4), Models: []domain.Model{policyModel("cheap", domain.T0, 0, 1), policyModel("safe", domain.T4, 1, 1)}})
	if err != nil || got.Tier != domain.T4 {
		t.Fatalf("decision=%+v err=%v", got, err)
	}
}

func TestFloorFromJudgmentPreservesPinAndPolicyConfidence(t *testing.T) {
	for _, tc := range []struct {
		name           string
		judgment       *domain.ClassifierJudgment
		pin            *Pin
		fallback, want domain.Tier
	}{
		{"strong pin", nil, &Pin{ModelID: "pinned", Provider: "openai", Floor: domain.T5}, domain.T4, domain.T5},
		{"pin wins over fallback", nil, &Pin{Floor: domain.T2}, domain.T4, domain.T2},
		{"configured fallback", nil, nil, domain.T6, domain.T6},
		{"successful signal left to policy", &domain.ClassifierJudgment{MinimumTier: domain.T6, TierConfidence: .1}, nil, domain.T4, domain.T0},
		{"successful signal preserves pin", &domain.ClassifierJudgment{MinimumTier: domain.T1, TierConfidence: 1}, &Pin{Floor: domain.T5}, domain.T4, domain.T5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := FloorFromJudgment(tc.judgment, tc.pin, tc.fallback); got != tc.want {
				t.Fatalf("floor=%s want=%s", got, tc.want)
			}
		})
	}
}

func TestClassifierTierIsAPreference(t *testing.T) {
	cheap, mid, safe := policyModel("cheap", domain.T0, 0, 1), policyModel("mid", domain.T3, 1, 1), policyModel("safe", domain.T4, 2, 1)
	all, maxTier := []domain.Model{cheap, mid, safe}, domain.T3
	pin := &Pin{ModelID: "cheap", Provider: cheap.Provider}
	for _, tc := range []struct {
		name       string
		confidence float64
		judged     domain.Tier
		models     []domain.Model
		pin        *Pin
		maxTier    *domain.Tier
		want       string
	}{
		{"unsure uses the fallback", .1, domain.T0, all, nil, nil, "safe"},
		{"unsure keeps a pin", .1, domain.T4, all, pin, nil, "cheap"},
		{"unsure without a fallback model", .1, domain.T0, []domain.Model{cheap, mid}, nil, nil, "mid"},
		{"unsure above the maximum", .1, domain.T0, all, nil, &maxTier, "mid"},
		{"confident and easy", .8, domain.T0, all, nil, nil, "cheap"},
		{"confident raises a pin", .8, domain.T4, all, pin, nil, "safe"},
		{"confident without a strong model", .8, domain.T4, []domain.Model{cheap, mid}, nil, nil, "mid"},
		{"confident above the maximum", .8, domain.T4, all, nil, &maxTier, "mid"},
		{"confident pin above the maximum", .8, domain.T4, all, pin, &maxTier, "mid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewPolicy(PolicyConfig{MinClassifierConfidence: .7}).Decide(DecisionInput{
				Models: tc.models, Pin: tc.pin, MaxTier: tc.maxTier, LowConfidenceFloor: domain.T4,
				Judgment: &domain.ClassifierJudgment{MinimumTier: tc.judged, TierConfidence: tc.confidence},
			})
			if err != nil || got.ModelID != tc.want {
				t.Fatalf("model=%s want=%s err=%v", got.ModelID, tc.want, err)
			}
		})
	}
	got, err := NewPolicy(PolicyConfig{}).Decide(DecisionInput{Models: all, LowConfidenceFloor: domain.T4, Judgment: &domain.ClassifierJudgment{MinimumTier: domain.T3, TierConfidence: .01}})
	if err != nil || got.ModelID != "mid" {
		t.Fatalf("default minimum ignored the judged tier: model=%s err=%v", got.ModelID, err)
	}
}
