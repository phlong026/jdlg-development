package agent

import (
	"encoding/json"
	"testing"

	"service/model"
)

func TestMobileTaskSummaryUsesOnlyCurrentReceipts(t *testing.T) {
	g := designGoal{Version: 3, LastRun: 7, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Items: []DesignTarget{
		{ID: "D1P1", ArtifactID: "art_11111111111111111111111111111111", RunID: 4}, {ID: "D1P1R1"}, {ID: "D1P1R2"},
	}}
	check := func(run int64, status, code, want string, total, done, retry int) {
		t.Helper()
		raw, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		got := SummarizeTask(run, status, code, raw)
		if got.TaskState != want || got.DesignTotal != total || got.DesignCompleted != done || got.RetryCount != retry {
			t.Fatalf("want %s %d/%d retry=%d, got %+v", want, done, total, retry, got)
		}
	}
	check(7, "completed", "", "waiting", 3, 1, 0)
	check(8, "completed", "", "completed", 0, 0, 0)
	check(7, "waiting_child_task", "", "working", 3, 1, 0)
	g.Items[1].RunID = 7
	check(7, "failed", "design_incomplete", "partial", 3, 1, 1)
	g.Items[1].ExecutionID = "in-flight"
	check(7, "failed", "design_incomplete", "unknown", 3, 1, 0)
	check(7, "executing_tool", "", "working", 3, 1, 0)
	g.Items[1].ExecutionID = ""
	check(7, "cancelled", "", "cancelled", 3, 1, 1)
	check(7, "failed", "provider_outcome_unknown", "unknown", 3, 1, 1)
	g.Items[1].ArtifactID = "art_22222222222222222222222222222222"
	g.Items[2].ArtifactID = "art_33333333333333333333333333333333"
	check(7, "completed", "", "waiting", 3, 3, 0)
	g.Document = "doc"
	check(7, "completed", "", "completed", 3, 3, 0)
	g.Items = nil
	g.SelectionPending = true
	check(7, "completed", "", "waiting", 0, 0, 0)
}
