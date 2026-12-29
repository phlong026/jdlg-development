package agent

import (
	"context"
	"encoding/json"
	"testing"

	"service/model"
)

type pageBookQueryRepo struct {
	QueryRepository
	estimates int
	owner     int64
}

func (r *pageBookQueryRepo) DesignEstimate(_ context.Context, owner int64, _ int) (*model.AgentDesignEstimate, error) {
	r.estimates++
	r.owner = owner
	return &model.AgentDesignEstimate{Balance: 1000}, nil
}

func TestPageBookEstimateRequiresReviewedCurrentQuote(t *testing.T) {
	for _, tc := range []struct {
		name             string
		revision         int
		current, unknown bool
		estimates        int
	}{
		{"ordinary", 0, true, false, 0},
		{"confirmed", 1, true, false, 1},
		{"historical", 1, false, false, 0},
		{"unsettled", 1, true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, record, goal, _ := designQueryFixture(t)
			repo := &pageBookQueryRepo{QueryRepository: service.repo}
			service.repo = repo
			record.Run.IsCurrent, record.Run.UsageUnknown = tc.current, tc.unknown
			goal.PlanRevision = tc.revision
			goal.Quote = designQuote{IssuedRun: record.Run.ID, Code: "1234567890", Unit: 20}
			goal.Items[2].ExecutionID = ""
			p := queryDesignRun(t, service, record, goal).DesignProgress
			if p == nil || repo.estimates != tc.estimates || (p.Estimate != nil) != (tc.estimates > 0) {
				t.Fatalf("estimate lookups = %d, want %d", repo.estimates, tc.estimates)
			}
			if tc.estimates > 0 && (repo.owner != record.Run.UserID || p.Estimate.Balance != 1000 || !p.PlanConfirmed) {
				t.Fatal("review estimate must describe the current owner and reviewed revision")
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(mustJSON(t, p), &fields); err != nil || fields["can_review_plan"] != nil {
				t.Fatal("unregistered review page was advertised")
			}
			token, ids, cost := goal.fullBatchOffer()
			if tc.current && !tc.unknown {
				if p.BatchToken == "" || p.BatchToken != goal.batchToken() || p.FullBatchToken != token || token == "" || p.FullBatchCount != len(ids) || p.FullBatchMaxStones != cost || cost != 20 {
					t.Fatal("quote for an owned, settled batch changed")
				}
			} else if p.FullBatchToken != "" || p.FullBatchMaxStones != 0 {
				t.Fatal("historical or unresolved quote became actionable")
			}
		})
	}
}
