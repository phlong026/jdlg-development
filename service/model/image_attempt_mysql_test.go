package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestImageAttemptSchemaMySQL(t *testing.T) {
	db := agentDrawTestDB(t, false)
	if err := NewAITaskModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	const q = "INSERT INTO ai_image_attempts (task_no,slot,attempt,model,quality,estimated_usd) VALUES('schema-test',1,1,'gpt-image-2.6-web','2K',0.03)"
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(q); err == nil {
		t.Fatal("duplicate dispatch accepted")
	}
	var actual *float64
	var state string
	if err := db.QueryRow("SELECT actual_usd,state FROM ai_image_attempts WHERE task_no='schema-test'").Scan(&actual, &state); err != nil || actual != nil || state != "pending" {
		t.Fatalf("new assignment must be unconfirmed, got %s %v %v", state, actual, err)
	}
}

func TestImageAttemptMySQL(t *testing.T) {
	db := agentDrawTestDB(t, false)
	ctx := context.Background()
	m := NewAITaskModel(db)
	store := NewAIDrawStore(db)
	task := agentDrawFixtureLegacy(t, store, 3, "ai_draw_multi")
	if _, err := store.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	a := ImageAttempt{TaskNo: task.TaskNo, Slot: 1, Attempt: 1, Model: "gpt-image-2.6-web", Quality: "2K", EstimatedUSD: 0.03}
	if err := m.ReserveImageAttempt(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := a
	b.Attempt = 2
	b.Model = "gemini-nano-banana-3"
	b.EstimatedUSD = .035
	if err := m.ReserveImageAttempt(ctx, b); err == nil {
		t.Fatal("unconfirmed primary authorized another charge")
	}
	a.State = "unbilled"
	a.HTTPStatus = 429
	a.EstimatedUSD = 0
	a.RequestID = "req_1"
	if err := m.FinishImageAttempt(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := m.ReserveImageAttempt(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := m.ReserveImageAttempt(ctx, b); err == nil {
		t.Fatal("duplicate fallback")
	}
	b.State = "delivered"
	b.Delivered = true
	b.RequestID = "req_2"
	b.HTTPStatus = 200
	if err := m.FinishImageAttempt(ctx, b); err != nil {
		t.Fatal(err)
	}
	a = ImageAttempt{TaskNo: task.TaskNo, Slot: 2, Attempt: 1, Model: a.Model, Quality: "2K", EstimatedUSD: .03}
	if err := m.ReserveImageAttempt(ctx, a); err != nil {
		t.Fatal(err)
	}
	a.State = "pending"
	if err := m.FinishImageAttempt(ctx, a); err != nil {
		t.Fatal(err)
	}
	b.Slot = 2
	if err := m.ReserveImageAttempt(ctx, b); err == nil {
		t.Fatal("replayed timeout")
	}
	if _, err := store.Settle(ctx, AIDrawSettlement{TaskNo: a.TaskNo, Status: "success", GeneratedCount: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Settle(ctx, AIDrawSettlement{TaskNo: a.TaskNo, Status: "success", GeneratedCount: 1}); err != nil {
		t.Fatal(err)
	}
	if got := agentDrawBalance(t, db, 1); got != 980 {
		t.Fatalf("wrong wallet after replay: %d", got)
	}
	for _, bad := range []struct{ id, name string }{{"missing", b.Model}, {"req_2", "unrelated"}} {
		if err := m.ReconcileImageAttempt(ctx, bad.id, bad.name, 35000); err == nil {
			t.Fatal("accepted unmatched bill")
		}
	}
	for i := 0; i < 2; i++ {
		if err := m.ReconcileImageAttempt(ctx, "req_2", b.Model, 35000); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.ReconcileImageAttempt(ctx, "req_2", b.Model, 36000); err == nil {
		t.Fatal("silently changed reconciled fee")
	}
	rows, err := m.ImageAttempts(ctx, a.TaskNo)
	if err != nil || len(rows) != 3 || rows[1].ActualUSD == nil || *rows[1].ActualUSD != .035 || rows[2].ActualUSD != nil {
		t.Fatalf("bad rows %+v %v", rows, err)
	}
	report, err := m.ImageSpendSince(ctx, time.Now().Add(-24*time.Hour))
	if err != nil || report.Attempts != 3 || report.Delivered != 1 || report.Pending != 1 || report.Reconciled != 1 || report.RefundedStones != 40 || report.EstimatedUSD != .065 || report.ActualUSD == nil || *report.ActualUSD != .035 {
		t.Fatalf("bad report %+v %v", report, err)
	}
}

func TestImageManualRetryRequiresProof(t *testing.T) {
	zero, paid := 0.0, .03
	for _, tc := range []struct {
		a       ImageAttempt
		blocked bool
	}{
		{ImageAttempt{State: "unbilled"}, false},
		{ImageAttempt{State: "pending"}, true},
		{ImageAttempt{State: "undelivered"}, true},
		{ImageAttempt{State: "unbilled", ActualUSD: &paid}, true},
		{ImageAttempt{State: "pending", ActualUSD: &zero}, false},
		{ImageAttempt{State: "delivered", Delivered: true, ActualUSD: &zero}, true},
	} {
		if ImageRetryBlocked([]ImageAttempt{tc.a}) != tc.blocked {
			t.Fatalf("retry evidence: %+v", tc.a)
		}
	}
}

func TestImageAttemptPositiveBillOverridesRejection(t *testing.T) {
	db := agentDrawTestDB(t, false)
	ctx := context.Background()
	m := NewAITaskModel(db)
	a := ImageAttempt{TaskNo: "billed", Slot: 1, Attempt: 1, Model: "gpt-image-2.6-web", Quality: "2K"}
	if err := m.ReserveImageAttempt(ctx, a); err != nil {
		t.Fatal(err)
	}
	a.HTTPStatus = 503
	a.State = "unbilled"
	a.RequestID = "fixture-billed"
	if err := m.FinishImageAttempt(ctx, a); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := m.ReconcileImageAttempt(ctx, a.RequestID, a.Model, 30017); err != nil {
			t.Fatalf("lost precision or rejected identical charge: %v", err)
		}
	}
	rows, err := m.ImageAttempts(ctx, a.TaskNo)
	if err != nil || len(rows) != 1 || rows[0].ActualUSD == nil || *rows[0].ActualUSD != .030017 {
		t.Fatalf("billing import must preserve six decimal places: %+v %v", rows, err)
	}
	a.Attempt = 2
	a.Model = "gemini-nano-banana-3"
	if err := m.ReserveImageAttempt(ctx, a); err == nil {
		t.Fatal("a confirmed charge cannot permit another generation")
	}
}

func TestImageCompensationAtMostOnceMySQL(t *testing.T) {
	db := agentDrawTestDB(t, false)
	tasks := NewAITaskModel(db)
	failed := &AITask{TaskNo: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", UserID: 1, Scene: "ai_draw_single", Status: "failed", RequestPayload: "{}"}
	if err := tasks.Create(failed); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	ids := make(chan int64, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, err := tasks.CreateImageCompensation(failed)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- task.ID
		}()
	}
	wg.Wait()
	close(ids)
	var id int64
	for current := range ids {
		if current == 0 || (id != 0 && id != current) {
			t.Fatal("multiple compensation tasks")
		}
		id = current
	}
	if id == 0 || agentDrawCount(t, db, "ai_tasks") != 2 {
		t.Fatal("expected original plus one compensation")
	}
}

func TestImageCompensationRechecksLatestEvidenceMySQL(t *testing.T) {
	db := agentDrawTestDB(t, false)
	tasks := NewAITaskModel(db)
	for i, change := range []string{"billed", "delivered", "pending", "status", "same_user_other_payload", "verified_zero"} {
		t.Run(change, func(t *testing.T) {
			original := &AITask{TaskNo: fmt.Sprintf("%032x", i+8), UserID: 1, Scene: "ai_draw_single", Status: "failed", RequestPayload: "{}"}
			if err := tasks.Create(original); err != nil {
				t.Fatal(err)
			}
			reqID := "before-retry-" + change
			if _, err := db.Exec(`INSERT INTO ai_image_attempts (task_no,slot,attempt,model,quality,agent,state,request_id,finished_at,estimated_usd) VALUES (?,1,1,'gpt-image-2.5-web','2K',0,'unbilled',?,NOW(3),0)`, original.TaskNo, reqID); err != nil {
				t.Fatal(err)
			}
			rows, err := tasks.ImageAttempts(t.Context(), original.TaskNo)
			if err != nil || ImageRetryBlocked(rows) {
				t.Fatalf("preflight must initially allow compensation: %v", err)
			}
			switch change {
			case "billed":
				err = tasks.ReconcileImageAttempt(t.Context(), reqID, "gpt-image-2.5-web", 30000)
			case "delivered":
				_, err = db.Exec("UPDATE ai_image_attempts SET state='delivered', delivered=1 WHERE request_id=?", reqID)
			case "pending", "verified_zero":
				_, err = db.Exec("UPDATE ai_image_attempts SET state='pending' WHERE request_id=?", reqID)
				if err == nil && change == "verified_zero" {
					err = tasks.ReconcileImageAttempt(t.Context(), reqID, "gpt-image-2.5-web", 0)
				}
			case "status":
				_, err = db.Exec("UPDATE ai_tasks SET status='running' WHERE task_no=?", original.TaskNo)
			case "same_user_other_payload":
				original.RequestPayload = `{"changed":true}`
			}
			if err != nil {
				t.Fatal(err)
			}
			before := agentDrawCount(t, db, "ai_tasks")
			got, err := tasks.CreateImageCompensation(original)
			if change == "verified_zero" {
				if err != nil || got == nil || got.ID == 0 || got.StonesUsed != 0 || agentDrawCount(t, db, "ai_tasks") != before+1 {
					t.Fatalf("zero bill should permit one compensation: %v", err)
				}
			} else if !errors.Is(err, ErrAIDrawConflict) || got != nil || agentDrawCount(t, db, "ai_tasks") != before {
				t.Fatal("stale compensation was not blocked after " + change)
			}
		})
	}
}
