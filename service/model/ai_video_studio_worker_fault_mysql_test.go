package model

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"service/aivideostudio"
)

type interruptedStudioProvider struct {
	studioWorkerFake
	afterSend  func()
	externalID string
	err        error
}

func (p *interruptedStudioProvider) Submit(context.Context, aivideostudio.GenerationRequest) (aivideostudio.GenerationReceipt, error) {
	p.submits.Add(1)
	if p.afterSend != nil {
		p.afterSend()
	}
	return aivideostudio.GenerationReceipt{ExternalID: p.externalID}, p.err
}

func studioRecoveryFixture(t *testing.T) (*AIVideoStudioStore, string, *StudioWorker, *interruptedStudioProvider) {
	t.Helper()
	db := executionTestDB(t)
	s := NewAIVideoStudioStore(db)
	for _, fn := range []func() error{s.InitTables, s.InitExecutionTables, s.InitWorkerTables, NewStoneRecordModel(db).InitTable} {
		if e := fn(); e != nil {
			t.Fatal(e)
		}
	}
	id, batch := uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		query string
		args  []any
	}{
		{"CREATE TABLE users(id BIGINT PRIMARY KEY,stones BIGINT UNSIGNED NOT NULL)", nil},
		{"INSERT INTO users VALUES (1,95)", nil},
		{`INSERT INTO ai_video_studio_batches(id,user_id,draft_id,quote_id,idempotency_key,mode,status,input_snapshot,total_stones)
          VALUES(?,1,1,?,?,'text','queued','{"mode":"text","prompt":"test"}',5)`, []any{batch, uuid.NewString(), batch}},
		{`INSERT INTO ai_video_studio_tasks(id,batch_id,user_id,item_index,status) VALUES(?,?,1,0,'queued')`, []any{id, batch}},
		{`INSERT INTO ai_video_studio_fees(batch_id,task_id,user_id,quote_id,kind,amount,status,idempotency_key) VALUES(?,?,1,?,'reserve',5,'reserved',?)`, []any{batch, id, uuid.NewString(), id + ":reserve"}},
	} {
		if _, err := db.Exec(q.query, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	provider := &interruptedStudioProvider{externalID: "upstream-accepted"}
	worker := &StudioWorker{Store: s, Provider: provider, Build: func(context.Context, StudioWorkerTask) (aivideostudio.GenerationRequest, error) {
		return aivideostudio.GenerationRequest{}, nil
	}}
	return s, id, worker, provider
}

func studioRecoveryState(t *testing.T, s *AIVideoStudioStore, id, status, external string, balance, settled, refunded int) {
	t.Helper()
	var state, upstream string
	var stones, charges, returns int
	err := s.DB.QueryRow(`SELECT status,external_id,(SELECT stones FROM users WHERE id=t.user_id),
        (SELECT COUNT(*) FROM ai_video_studio_fees WHERE task_id=t.id AND kind='settle'),
        (SELECT COUNT(*) FROM ai_video_studio_fees WHERE task_id=t.id AND kind='refund')
        FROM ai_video_studio_tasks t WHERE id=?`, id).Scan(&state, &upstream, &stones, &charges, &returns)
	if err != nil || state != status || upstream != external || stones != balance || charges != settled || returns != refunded {
		t.Fatalf("state=%s upstream=%s balance=%d settle=%d refunds=%d err=%v", state, upstream, stones, charges, returns, err)
	}
}

func TestStudioWorkerAcceptedReceiptSurvivesCancellationAndWriteFault(t *testing.T) {
	for _, fault := range []string{"caller_cancelled", "first_write_lost", "receipt_and_error"} {
		t.Run(fault, func(t *testing.T) {
			s, id, w, p := studioRecoveryFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			state := "submitted"
			switch fault {
			case "caller_cancelled":
				p.afterSend = cancel
			case "first_write_lost":
				// One connection makes the nontransactional session flag
				// deterministic across the failed write and its retry.
				s.DB.SetMaxOpenConns(1)
				if _, err := s.DB.Exec(`CREATE TRIGGER first_receipt_fault BEFORE UPDATE ON ai_video_studio_tasks FOR EACH ROW BEGIN
                    IF NEW.external_id<>'' AND @fail_once IS NULL THEN SET @fail_once=1;
                    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='one lost receipt'; END IF; END`); err != nil {
					t.Fatal(err)
				}
			case "receipt_and_error":
				p.err = aivideostudio.ErrSubmissionUncertain
				state = "uncertain"
			}
			if err := w.Step(ctx); err != nil {
				t.Fatal(err)
			}
			studioRecoveryState(t, s, id, state, "upstream-accepted", 95, 0, 0)
			if _, err := s.DB.Exec("UPDATE ai_video_studio_tasks SET next_poll_at=NULL WHERE id=?", id); err != nil {
				t.Fatal(err)
			}
			w.Store = NewAIVideoStudioStore(s.DB)
			for i := 0; i < 2; i++ {
				if err := w.Step(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if p.submits.Load() != 1 || p.queries.Load() != 1 {
				t.Fatal("resubmission or duplicate query")
			}
			studioRecoveryState(t, s, id, "completed", "upstream-accepted", 95, 1, 0)
		})
	}
}

func TestStudioWorkerReceiptCannotOverwriteUnsettledResult(t *testing.T) {
	s, id, w, p := studioRecoveryFixture(t)
	ctx := context.Background()
	if err := w.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("UPDATE ai_video_studio_tasks SET next_poll_at=NULL WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`CREATE TRIGGER block_studio_settle BEFORE INSERT ON ai_video_studio_fees FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='settlement interrupted'`); err != nil {
		t.Fatal(err)
	}
	if err := w.Step(ctx); err == nil {
		t.Fatal("settlement fault not reached")
	}
	if _, err := s.DB.Exec("DROP TRIGGER block_studio_settle"); err != nil {
		t.Fatal(err)
	}
	studioRecoveryState(t, s, id, "submitted", "upstream-accepted", 95, 0, 0)
	for _, o := range []StudioTaskOutcome{{Status: "failed"}, {Status: "completed", ResultURL: "https://example.com/other.mp4", OutputSeconds: 9}, {Status: "completed", ResultURL: "https://example.com/test.mp4", OutputSeconds: 9}} {
		if err := s.FinalizeTask(ctx, id, o); !errors.Is(err, ErrAIVideoStudioConflict) {
			t.Fatal("unsettled result overwritten by conflicting outcome", err)
		}
	}
	if _, err := s.DB.Exec("UPDATE ai_video_studio_tasks SET lease_until=NULL WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	w.Store = NewAIVideoStudioStore(s.DB)
	if err := w.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if p.submits.Load() != 1 || p.queries.Load() != 1 {
		t.Fatal("result lost on restart")
	}
	studioRecoveryState(t, s, id, "completed", "upstream-accepted", 95, 1, 0)
	var url string
	if err := s.DB.QueryRow("SELECT result_url FROM ai_video_studio_tasks WHERE id=?", id).Scan(&url); err != nil || url != "https://example.com/test.mp4" {
		t.Fatal("wrong restored URL", err)
	}
}

func TestStudioWorkerAuditedRefundCannotBecomeAnotherDecision(t *testing.T) {
	s, id, _, _ := studioRecoveryFixture(t)
	ctx := context.Background()
	if _, err := s.DB.Exec("UPDATE ai_video_studio_tasks SET status='uncertain' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	const evidence = "供应商后台已核对该次请求未被受理"
	if _, err := s.DB.Exec(`CREATE TRIGGER defer_refund BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test interrupted'`); err != nil {
		t.Fatal(err)
	}
	refund := func() error {
		return s.ReconcileStudioTask(ctx, id, "refund_confirmed_rejected", "", evidence, 1, "admin")
	}
	if err := refund(); err == nil {
		t.Fatal("fault not observed")
	}
	if _, err := s.DB.Exec("DROP TRIGGER defer_refund"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("UPDATE ai_video_studio_tasks SET lease_until=NULL WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileStudioTask(ctx, id, "attach_external_id", "different", evidence, 2, "other"); !errors.Is(err, ErrAIVideoStudioConflict) {
		t.Fatal("conflicting decision accepted", err)
	}
	studioRecoveryState(t, s, id, "uncertain", "", 95, 0, 0)
	for i := 0; i < 2; i++ {
		if err := refund(); err != nil {
			t.Fatal(err)
		}
	}
	studioRecoveryState(t, s, id, "failed", "", 100, 0, 1)
	var n int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM ai_video_studio_reconciliations WHERE task_id=?", id).Scan(&n); err != nil || n != 1 {
		t.Fatal("contradictory evidence", err, n)
	}
}

func TestStudioWorkerUnownedCallbackCannotSettleLeasedVideo(t *testing.T) {
	s, id, _, _ := studioRecoveryFixture(t)
	ctx := context.Background()
	task, err := s.claimStudioTask(ctx)
	if err != nil || task == nil {
		t.Fatal("claim", err)
	}
	for _, o := range []StudioTaskOutcome{{Status: "failed"}, {Status: "completed", ResultURL: "https://example.com/other.mp4", DeliveryType: "direct"}} {
		if err := s.FinalizeTask(ctx, id, o); !errors.Is(err, ErrAIVideoStudioConflict) {
			t.Fatal("unowned callback settled a leased task", err)
		}
	}
	studioRecoveryState(t, s, id, "submitting", "", 95, 0, 0)
	for i := 0; i < 2; i++ {
		if err := s.saveStudioReceipt(ctx, task, "accepted", nil); err != nil {
			t.Fatal("duplicate commit acknowledgement", err)
		}
	}
	if err := s.saveStudioReceipt(ctx, task, "replacement", nil); !errors.Is(err, ErrAIVideoStudioConflict) {
		t.Fatal("replaced ID", err)
	}
	studioRecoveryState(t, s, id, "submitted", "accepted", 95, 0, 0)
}

func TestStudioWorkerOversizedReceiptHeldWithFullEvidence(t *testing.T) {
	for _, tc := range []struct{ name, external string }{
		{"normal_191", strings.Repeat("a", 191)},
		{"multibyte_192", strings.Repeat("界", 64)},
		{"full_256", strings.Repeat("x", 255) + " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, id, w, p := studioRecoveryFixture(t)
			p.externalID = tc.external
			ctx := context.Background()
			stepCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			if tc.name == "multibyte_192" {
				p.afterSend = cancel
			}
			if tc.name == "full_256" {
				// A reply alongside an ambiguous error is still evidence.
				p.err = aivideostudio.ErrSubmissionUncertain
				s.DB.SetMaxOpenConns(1)
				if _, err := s.DB.Exec(`CREATE TRIGGER first_evidence_fault BEFORE INSERT ON ai_video_studio_reconciliations FOR EACH ROW BEGIN
					IF @fail_evidence IS NULL THEN SET @fail_evidence=1;
					SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='lost evidence write'; END IF; END`); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Step(stepCtx); err != nil {
				t.Fatal(err)
			}
			if len(tc.external) == 191 {
				studioRecoveryState(t, s, id, "submitted", tc.external, 95, 0, 0)
				return
			}
			studioRecoveryState(t, s, id, "uncertain", "", 95, 0, 0)
			var got string
			if err := s.DB.QueryRow(`SELECT FROM_BASE64(r.evidence) FROM ai_video_studio_reconciliations r
				JOIN ai_video_studio_tasks t ON t.id=r.task_id WHERE t.id=? AND t.error_code='external_id_too_long'
				AND r.action='hold_oversized_external_id' AND r.actor_id=0 AND r.actor_name='studio_worker' AND r.external_id=''`, id).Scan(&got); err != nil || got != tc.external {
				t.Errorf("receipt evidence bytes=%d want=%d err=%v", len(got), len(tc.external), err)
			}
			w.Store = NewAIVideoStudioStore(s.DB)
			if _, err := s.DB.Exec(`UPDATE ai_video_studio_tasks SET next_poll_at=NULL WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
			if err := w.Step(ctx); err != nil {
				t.Fatal(err)
			}
			if p.submits.Load() != 1 || p.queries.Load() != 0 {
				t.Fatal("frozen task resubmitted or queried")
			}
			const proof = "管理员提交的人工对账说明，不能覆盖机器回执"
			if err := w.Store.ReconcileStudioTask(ctx, id, "refund_confirmed_rejected", "", proof, 1, "admin"); !errors.Is(err, ErrAIVideoStudioConflict) {
				t.Errorf("refund crossed hold: %v", err)
			}
			if err := w.Store.ReconcileStudioTask(ctx, id, "attach_external_id", "alternate", proof, 1, "admin"); !errors.Is(err, ErrAIVideoStudioConflict) {
				t.Errorf("attachment crossed hold: %v", err)
			}
			studioRecoveryState(t, s, id, "uncertain", "", 95, 0, 0)
		})
	}
}

func TestStudioWorkerOversizedReceiptCommitReplay(t *testing.T) {
	s, id, _, _ := studioRecoveryFixture(t)
	ctx := context.Background()
	task, err := s.claimStudioTask(ctx)
	if err != nil || task == nil {
		t.Fatalf("claim: %v", err)
	}
	receipt := strings.Repeat("a", 192)
	stale := *task
	stale.Owner = uuid.NewString()
	if err := s.saveStudioReceipt(ctx, &stale, receipt, nil); !errors.Is(err, ErrAIVideoStudioConflict) {
		t.Fatalf("lost lease accepted: %v", err)
	}
	// Even when the evidence INSERT succeeded, a failed task update must
	// roll it back so the rightful owner can retry from the same receipt.
	if _, err := s.DB.Exec(`CREATE TRIGGER reject_hold BEFORE UPDATE ON ai_video_studio_tasks FOR EACH ROW
		SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='hold update failed'`); err != nil {
		t.Fatal(err)
	}
	if err := s.saveStudioReceipt(ctx, task, receipt, nil); err == nil {
		t.Fatal("failed update reported a durable receipt")
	}
	var n int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM ai_video_studio_reconciliations WHERE task_id=?", id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("orphaned evidence count=%d err=%v", n, err)
	}
	studioRecoveryState(t, s, id, "submitting", "", 95, 0, 0)
	if _, err := s.DB.Exec("DROP TRIGGER reject_hold"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.saveStudioReceipt(ctx, task, receipt, nil); err != nil {
			t.Fatalf("same receipt replay %d: %v", i, err)
		}
	}
	if err := s.saveStudioReceipt(ctx, task, receipt+"b", nil); !errors.Is(err, ErrAIVideoStudioConflict) {
		t.Fatalf("different receipt replay: %v", err)
	}
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM ai_video_studio_reconciliations WHERE task_id=?", id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("evidence count=%d err=%v", n, err)
	}
	studioRecoveryState(t, s, id, "uncertain", "", 95, 0, 0)
}

func TestStudioWorkerManualReceiptByteLimit(t *testing.T) {
	s, id, w, p := studioRecoveryFixture(t)
	p.externalID = ""
	p.err = aivideostudio.ErrSubmissionUncertain
	ctx := context.Background()
	if err := w.Step(ctx); err != nil {
		t.Fatal(err)
	}
	attach := func(external string) error {
		return s.ReconcileStudioTask(ctx, id, "attach_external_id", external, "供应商后台已复核并提供该笔受理号", 1, "admin")
	}
	if err := attach(strings.Repeat("界", 64)); !errors.Is(err, ErrAIVideoStudioConflict) {
		t.Fatalf("accepted oversized manual ID: %v", err)
	}
	valid := strings.Repeat("x", 191)
	if err := attach(valid); err != nil {
		t.Fatal(err)
	}
	studioRecoveryState(t, s, id, "submitted", valid, 95, 0, 0)
}
