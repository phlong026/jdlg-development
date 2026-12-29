package agent

import (
	"context"
	"testing"
	"time"

	"service/model"
)

// The single worker must poll again after the injected tool panic, but the
// uncertain run still belongs to its first lease. Stop on the second poll.
type p2HistoryWorkerRepo struct {
	*processorTestRepo
	polls int
	stop  context.CancelFunc
}

func (r *p2HistoryWorkerRepo) Claim(ctx context.Context, lease time.Duration) (*model.AgentRunClaim, error) {
	r.polls++
	claim, err := r.processorTestRepo.Claim(ctx, lease)
	if r.polls == 2 {
		r.stop()
	}
	return claim, err
}

func TestP2HistoryToolPanicKeepsLeaseAndResumesSameExecution(t *testing.T) {
	var executions []string
	tool := &processorTestTool{advance: func(_ context.Context, call ToolInvocation) (ToolOutcome, error) {
		executions = append(executions, call.ExecutionID)
		if len(executions) == 1 {
			panic("test tool failed after dispatch")
		}
		return ToolOutcome{Status: "pending", ChildTaskNo: "child_fixture"}, nil
	}}
	f := newProcessorTestFixture(t, tool)
	f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		return processorTestToolResult(n), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	repo := &p2HistoryWorkerRepo{processorTestRepo: f.repo, stop: cancel}
	f.p.repo, f.p.Workers, f.p.PollInterval = repo, 1, time.Millisecond
	f.p.Run(ctx)
	if repo.polls != 2 || len(executions) != 1 || executions[0] == "" {
		t.Fatalf("worker stopped or duplicated a dispatch, polls=%d calls=%d", repo.polls, len(executions))
	}
	record, _, _ := f.repo.snapshot()
	state := f.state(t)
	if record.Run.LeaseOwner == "" || record.Run.AttemptCount != 1 || state.Phase != RunPhaseToolPending ||
		len(state.Pending.ToolCalls) != 1 || !state.Pending.ToolCalls[0].Started {
		t.Fatal("panic released the lease or discarded the dispatch checkpoint")
	}
	f.repo.expire()
	f.run(t)
	if len(executions) != 2 || executions[0] != executions[1] || f.responder.calls.Load() != 1 {
		t.Fatal("lease recovery opened another model request or changed the tool execution ID")
	}
	if f.state(t).Pending.ToolCalls[0].ChildTaskNo != "child_fixture" {
		t.Fatal("recovered child task was not checkpointed")
	}
}
