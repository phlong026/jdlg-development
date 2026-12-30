package component

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"service/internal/testmysql"
	"service/model"
)

// The worker has acquired its dispatch fence and charged the original quote.
// Exercise actual receipt writes, private output handling and wallet settlement.
func TestAgentDrawReceiptSettlementMySQL(t *testing.T) {
	for _, tc := range []struct {
		name       string
		body       string
		failWrite  bool
		wantImages int64
		wantRefund int64
	}{
		{"empty_429", "", false, 0, 0},
		{"generic_429", `{"error":{"message":"try later"}}`, false, 0, 0},
		{"confirmed_429", `{"error":{"code":"rate_limit_exceeded"}}`, false, 0, 20},
		{"refused_receipt_fault", `{"error":{"code":"rate_limit_exceeded"}}`, true, 0, 0},
		{"delivered_receipt_fault", "", true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
					t.Fatal(err)
				}
			}
			p, task, _ := agentDrawFixture(t)
			tasks := model.NewAITaskModel(db)
			if err := tasks.InitTable(); err != nil {
				t.Fatal(err)
			}
			if err := model.NewStoneRecordModel(db).InitTable(); err != nil {
				t.Fatal(err)
			}
			task.imageStore = tasks
			task.agentTask.DispatchState = "request_sent"
			task.FallbackConfigs = []*AIAPIConfigData{{APIEndpoint: "https://fallback.example.test/generate"}}
			count := int64(1)
			if tc.wantRefund == 0 {
				// A second planned slot must not start when the first becomes unknown.
				count = 2
			}
			task.agentTask.RequestedCount = count
			exec("CREATE TABLE users(id BIGINT PRIMARY KEY, stones BIGINT)")
			exec("INSERT INTO users VALUES (?,?)", task.UserID, 1000-20*count)
			exec("CREATE TABLE agent_runs(id BIGINT PRIMARY KEY, user_id BIGINT, conversation_id BIGINT)")
			exec("INSERT INTO agent_runs VALUES (?,?,1)", *task.agentTask.AgentRunID, task.UserID)
			exec(`ALTER TABLE ai_tasks ADD COLUMN agent_run_id BIGINT, ADD COLUMN agent_tool_call_id VARCHAR(128),
			  ADD COLUMN agent_dispatch_state VARCHAR(24), ADD COLUMN agent_dispatched_at DATETIME(3)`)
			payload := fmt.Sprintf(`{"agent_billing":{"version":1,"requested_count":%d,"charged_stones":%d,"unit_stones":20,"request_digest":"%s"}}`, count, 20*count, strings.Repeat("a", 64))
			exec(`INSERT INTO ai_tasks(task_no,user_id,scene,request_payload,status,stones_used,agent_run_id,agent_tool_call_id,agent_dispatch_state,agent_dispatched_at)
		        VALUES (?,?,'ai_draw_single',?,'processing',?,?,?,'request_sent',NOW(3))`, task.TaskNo, task.UserID, payload, 20*count, *task.agentTask.AgentRunID, task.agentTask.ExecutionID)
			if tc.failWrite {
				exec("CREATE TRIGGER fail_agent_receipt BEFORE UPDATE ON ai_image_attempts FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='receipt fault'")
			}
			calls := 0
			p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != "images.example.test" || r.Method != http.MethodPost {
					t.Fatal("unexpected supplier or replay")
				}
				if tc.wantImages > 0 {
					return agentDrawHTTPResponse(200, agentDrawImageResponse(agentDrawPNG(t, 95))), nil
				}
				return agentDrawHTTPResponse(429, []byte(tc.body)), nil
			})}
			result := p.executeAITask(task)
			store := model.NewAIDrawStore(db)
			proc := &AITaskProcessor{drawService: NewAIDrawService(store)}
			proc.handleTaskResult(&task.agentTask.AITask, result)
			proc.handleTaskResult(&task.agentTask.AITask, result)
			wantOutcome, wantStatus, wantDispatch, wantReceipt := "uncertain", "processing", "uncertain", "pending"
			if tc.wantRefund > 0 {
				wantOutcome, wantStatus, wantDispatch, wantReceipt = "failed", "failed", "resolved", "unbilled"
			}
			if calls != 1 || result.Success || result.AgentOutcome != wantOutcome || result.PreDispatchFailure {
				t.Errorf("calls=%d success=%v outcome=%s, want one dispatch and %s", calls, result.Success, result.AgentOutcome, wantOutcome)
			}
			saved, err := store.GetByTaskNo(t.Context(), task.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			if saved.Status != wantStatus || saved.DispatchState != wantDispatch || saved.GeneratedCount != tc.wantImages || saved.RefundedStones != tc.wantRefund || saved.StonesUsed != 20*count-tc.wantRefund {
				t.Errorf("status=%s dispatch=%s generated=%d refund=%d stones=%d", saved.Status, saved.DispatchState, saved.GeneratedCount, saved.RefundedStones, saved.StonesUsed)
			}
			if tc.wantImages > 0 {
				if images, err := model.AgentCompleteImages(saved.GetResultPayload(), saved.UserID, saved.TaskNo); err != nil || len(images) != 1 {
					t.Error("successful private image lost on receipt failure")
				}
			}
			rows, err := tasks.ImageAttempts(t.Context(), task.TaskNo)
			if err != nil || len(rows) != 1 || rows[0].State != wantReceipt || !rows[0].Agent || rows[0].Slot != 1 || rows[0].Attempt != 1 {
				t.Errorf("incorrect image receipt %+v, err=%v", rows, err)
			}
			var balance, refunds int64
			if err := db.QueryRow("SELECT stones,(SELECT COUNT(*) FROM stone_records WHERE type='task') FROM users WHERE id=?", task.UserID).Scan(&balance, &refunds); err != nil {
				t.Fatal(err)
			}
			if balance != 1000-20*count+tc.wantRefund || refunds != min(int64(1), tc.wantRefund) {
				t.Errorf("balance=%d refunds=%d", balance, refunds)
			}
		})
	}
}
