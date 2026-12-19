package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"service/model"
)

// This uses the durable task row rather than a fake TaskStore: competing tool
// executions must not both reserve the same quoted deliverable after workers
// overlap or a claimed run is retried.
func TestDesignClaimMySQLSerializesTargetAndReplaysWinner(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, repo, _, _, _ := runMySQLV2Fixture(t, nil)
	applyAgentMigrationFile(t, ctx, db, "agent_tools_v1_up.sql")
	tasks := model.NewAgentTaskModel(db)

	claim, err := repo.Claim(ctx, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim design run: claim=%+v err=%v", claim, err)
	}
	ref := imageToolInternalRef(claim.Run.UserID, claim.Run.ConversationID, 1)
	box := &analyzePlanBox{X: 1, Y: 2, Width: 30, Height: 20}
	goal := designGoal{
		Version:      claim.Run.ID,
		Intent:       model.AgentIntentPlan{Action: "generate", Workflow: "room_render", Scope: "all", Target: "四个空间效果图"},
		PageAssets:   map[string]model.AgentInternalObject{"D1P1": ref},
		BatchRun:     claim.Run.ID,
		BatchTargets: []string{"D1P1R1", "D1P1R2", "D1P1R3"},
		Quote:        designQuote{Code: "confirmed", Unit: 11, IssuedRun: claim.Run.ID - 1, ApprovedRun: claim.Run.ID},
		Items: []DesignTarget{
			{ID: "D1P1R1", Kind: "room_render", Label: "客厅", Page: 1, Room: 1, RoomBox: box},
			{ID: "D1P1R2", Kind: "room_render", Label: "主卧", Page: 1, Room: 2, RoomBox: box},
			{ID: "D1P1R3", Kind: "room_render", Label: "书房", Page: 1, Room: 3, RoomBox: box},
			{ID: "D1P1R4", Kind: "room_render", Label: "餐厅", Page: 1, Room: 4, RoomBox: box},
		},
	}
	update := model.AgentTaskUpdate{RunID: claim.Run.ID, UserID: claim.Run.UserID, ConversationID: claim.Run.ConversationID, LeaseOwner: claim.Run.LeaseOwner}
	if _, err := tasks.Update(ctx, update, func(state *model.AgentTaskState) error { return goal.store(state) }); err != nil {
		t.Fatalf("seed confirmed quote: %v", err)
	}
	seeded, err := tasks.Load(ctx, claim.Run.UserID, claim.Run.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	seededGoal, err := loadDesignGoal(seeded)
	if err != nil || !seededGoal.allowsDrawing(claim.Run.ID) {
		t.Fatalf("seeded goal cannot draw: goal=%+v err=%v run=%d", seededGoal, err, claim.Run.ID)
	}

	newExecution := func() *runProcessorExecution {
		return &runProcessorExecution{
			p:     &RunProcessor{Tasks: tasks},
			lease: &runProcessorLease{claim: *claim},
			state: &RunExecutionContext{DesignPolicy: true, DesignVersion: claim.Run.ID},
		}
	}
	invocation := func(executionID, step string) *ToolInvocation {
		arguments, marshalErr := json.Marshal(map[string]any{"step_name": step, "purpose": "room_render", "generate_count": 1})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		return &ToolInvocation{Claim: *claim, ExecutionID: executionID, Tasks: tasks, TaskClaim: update, Call: ToolCall{Name: "generate_image", Arguments: arguments}}
	}

	type claimResult struct {
		executionID string
		target      *DesignTarget
		err         error
	}
	start := make(chan struct{})
	results := make(chan claimResult, 2)
	var group sync.WaitGroup
	for _, executionID := range []string{"execution_a", "execution_b"} {
		group.Add(1)
		go func(executionID string) {
			defer group.Done()
			<-start
			target, claimErr := newExecution().claimDesignTarget(ctx, invocation(executionID, "D1P1R1"))
			results <- claimResult{executionID: executionID, target: target, err: claimErr}
		}(executionID)
	}
	close(start)
	group.Wait()
	close(results)

	var winner *DesignTarget
	var attempts []claimResult
	for result := range results {
		attempts = append(attempts, result)
		if result.err == nil {
			if winner != nil {
				t.Fatalf("two executions claimed one target: %+v and %+v", winner, result.target)
			}
			winner = result.target
			continue
		}
		if !errors.Is(result.err, errDesignNotAllowed) {
			t.Fatalf("losing execution error = %v", result.err)
		}
	}
	if winner == nil || winner.UnitStones != 11 || winner.Reference != ref {
		t.Fatalf("winner did not receive quoted target: winner=%+v attempts=%+v", winner, attempts)
	}

	// A fresh execution object models a worker restart. It has no in-memory
	// target, so a successful replay proves the price/reference/attempt came
	// back from the real task row rather than from the first caller.
	replayed, err := newExecution().claimDesignTarget(ctx, invocation(winner.ExecutionID, "D1P1R1"))
	if err != nil || replayed == nil || replayed.ExecutionID != winner.ExecutionID || replayed.UnitStones != winner.UnitStones || replayed.Reference != winner.Reference {
		t.Fatalf("winner replay=%+v err=%v, original=%+v", replayed, err, winner)
	}
	state, err := tasks.Load(ctx, claim.Run.UserID, claim.Run.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := loadDesignGoal(state)
	if err != nil || persisted.Attempts != 1 || persisted.Items[0].ExecutionID != winner.ExecutionID || persisted.Items[0].ClaimUnit != 11 {
		t.Fatalf("first durable claim=%+v err=%v", persisted, err)
	}

	for i, executionID := range []string{"execution_c", "execution_d"} {
		if target, err := newExecution().claimDesignTarget(ctx, invocation(executionID, "D1P1R"+string(rune('2'+i)))); err != nil || target == nil {
			t.Fatalf("batch target %d: target=%+v err=%v", i+2, target, err)
		}
	}
	if target, err := newExecution().claimDesignTarget(ctx, invocation("execution_e", "D1P1R4")); !errors.Is(err, errDesignNotAllowed) || target != nil {
		t.Fatalf("fourth target bypassed first-batch limit: target=%+v err=%v", target, err)
	}
	state, err = tasks.Load(ctx, claim.Run.UserID, claim.Run.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err = loadDesignGoal(state)
	if err != nil || persisted.Attempts != 3 || persisted.Items[3].ExecutionID != "" || persisted.Items[3].ClaimUnit != 0 {
		t.Fatalf("batch state after three claims=%+v err=%v", persisted, err)
	}
}
