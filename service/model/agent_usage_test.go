package model

import (
	"errors"
	"testing"
)

func TestAgentUsageCostExactRoundingAndOverflow(t *testing.T) {
	max := ^uint64(0)
	for _, tc := range []struct {
		name  string
		usage AgentModelUsage
		want  uint64
		err   error
	}{
		{"zero", AgentModelUsage{}, 0, nil},
		{"one fractional microdollar", AgentModelUsage{InputTokens: 1, InputPricePerMillion: 1}, 1, nil},
		{"sum then ceil once", AgentModelUsage{InputTokens: 1, OutputTokens: 1, InputPricePerMillion: 1, OutputPricePerMillion: 1}, 1, nil},
		{"cached input separate", AgentModelUsage{InputTokens: 1000, CachedInputTokens: 400, OutputTokens: 200, InputPricePerMillion: 2500000, CachedInputPricePerMillion: 1250000, OutputPricePerMillion: 10000000}, 4000, nil},
		{"free cached input", AgentModelUsage{InputTokens: 100, CachedInputTokens: 100, InputPricePerMillion: 1000000}, 0, nil},
		{"wide intermediate fits", AgentModelUsage{InputTokens: max, InputPricePerMillion: 1000000}, max, nil},
		{"cached exceeds input", AgentModelUsage{InputTokens: 1, CachedInputTokens: 2}, 0, ErrAgentUsageInvalid},
		{"result overflow", AgentModelUsage{InputTokens: max, InputPricePerMillion: max}, 0, ErrAgentUsageOverflow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EstimateAgentUsageCost(tc.usage)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("cost=%d err=%v, want=%d err=%v", got, err, tc.want, tc.err)
			}
		})
	}
}
