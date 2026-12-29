package model

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"service/internal/testmysql"
)

// Seed a durable multi-slot POST as it would exist before importing the bill.
// A complete match includes all slots, their bound task, model and attempt.
func TestImageBatchInvoiceEvidenceMySQL(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"missing_member", "DELETE FROM ai_image_attempts WHERE slot=2"},
		{"other_task", "UPDATE ai_image_attempts SET task_no='other' WHERE slot=2"},
		{"other_model", "UPDATE ai_image_attempts SET model='Seedream-4-5-251128' WHERE slot=2"},
		{"other_attempt", "UPDATE ai_image_attempts SET attempt=2 WHERE slot=2"},
		{"unfinished", "UPDATE ai_image_attempts SET finished_at=NULL WHERE slot=2"},
		{"second_request", "UPDATE ai_image_attempts SET request_id='second-post' WHERE slot=2"},
		{"incomplete_marker", "UPDATE ai_image_attempts SET batch_slots=NULL WHERE slot=2"},
		{"missing_anchor_marker", "UPDATE ai_image_attempts SET batch_slots=NULL WHERE slot=1"},
		{"bad_mask", "UPDATE ai_image_attempts SET batch_slots=15"},
		{"bad_ordinal", "UPDATE ai_image_attempts SET attempt=5"},
		{"unexpected_agent", "UPDATE ai_image_attempts SET agent=1 WHERE slot=2"},
		{"prior_partial_invoice", "UPDATE ai_image_attempts SET reconciled_at=NOW(3) WHERE slot=2"},
		{"out_of_quote", "UPDATE ai_tasks SET request_payload='{}'"},
		{"orphan_task", "DELETE FROM ai_tasks"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, task := newImageBatchTask(t)
			db := m.DB
			for slot := 1; slot <= 3; slot++ {
				var id any
				if slot == 1 {
					id = "bill-case"
				}
				if _, err := db.Exec(`INSERT INTO ai_image_attempts(task_no,slot,attempt,model,quality,request_id,estimated_usd,finished_at,batch_slots,http_status)
				VALUES(?,?,1,'seedream-4-5-251128','2K',?,0,NOW(3),7,200)`, task.TaskNo, slot, id); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec(tc.change); err != nil {
				t.Fatal(err)
			}
			if err := m.ReconcileImageAttempt(t.Context(), "bill-case", "seedream-4-5-251128", 67123); err == nil {
				t.Error("incomplete or contradictory batch accepted")
			}
			var charged int
			if err := db.QueryRow("SELECT COUNT(actual_usd) FROM ai_image_attempts").Scan(&charged); err != nil || charged != 0 {
				t.Errorf("partial ledger change: billed rows=%d, err=%v", charged, err)
			}
		})
	}
}

func newImageBatchTask(t *testing.T) (*AITaskModel, *AITask) {
	t.Helper()
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	m := NewAITaskModel(db)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	task := &AITask{TaskNo: strings.Repeat("d", 32), UserID: 1, Scene: "ai_draw_multi", RequestPayload: `{"generate_count":3}`, Status: "running", StonesUsed: 60}
	if err := m.Create(task); err != nil {
		t.Fatal(err)
	}
	return m, task
}

func TestImageBatchInvoiceConcurrentMySQL(t *testing.T) {
	for _, micros := range []int64{0, 67123} {
		t.Run(fmt.Sprint(micros), func(t *testing.T) {
			m, task := newImageBatchTask(t)
			ctx := t.Context()
			// The middle slot was not rejected. The native backup may cover
			// only the other two, at attempt 2.
			for i := 1; i <= 3; i++ {
				a := ImageAttempt{TaskNo: task.TaskNo, Model: "primary", Slot: i, Attempt: 1, Quality: "2K"}
				if err := m.ReserveImageAttempt(ctx, a); err != nil {
					t.Fatal(err)
				}
				a.RequestID = fmt.Sprintf("primary-%d", i)
				a.State, a.HTTPStatus = "unbilled", 429
				if i == 2 {
					a.State, a.HTTPStatus = "pending", 504
				}
				if err := m.FinishImageAttempt(ctx, a); err != nil {
					t.Fatal(err)
				}
			}
			batch := []ImageAttempt{
				{TaskNo: task.TaskNo, Model: "seedream-4-5-251128", Slot: 1, Attempt: 2, Quality: "2K"},
				{TaskNo: task.TaskNo, Model: "seedream-4-5-251128", Slot: 3, Attempt: 2, Quality: "2K"},
			}
			bad := slices.Clone(batch)
			bad[1].Slot = 2
			if err := m.ReserveImageBatch(ctx, bad); err == nil {
				t.Fatal("unconfirmed slot allowed a batch")
			}
			if rows, err := m.ImageAttempts(ctx, task.TaskNo); err != nil || len(rows) != 3 {
				t.Fatal("failed reservation left an orphan")
			}
			if err := m.ReserveImageBatch(ctx, batch); err != nil {
				t.Fatal(err)
			}
			if err := m.ReserveImageBatch(ctx, batch); err == nil {
				t.Fatal("duplicate batch accepted")
			}
			batch[0].RequestID = "invoice-2"
			for i := range batch {
				batch[i].HTTPStatus = 429
				batch[i].State = "unbilled"
			}
			if err := m.FinishImageAttempt(ctx, batch[0]); err == nil {
				t.Fatal("a single slot completed part of a batch")
			}
			if err := m.FinishImageBatch(ctx, batch); err != nil {
				t.Fatal(err)
			}
			if err := m.FinishImageBatch(ctx, batch); err == nil {
				t.Fatal("receipt replaced")
			}
			for _, bad := range []struct{ id, name string }{{"Invoice-2", batch[0].Model}, {"invoice-2 ", batch[0].Model}, {"invoice-2", "Seedream-4-5-251128"}} {
				if err := m.ReconcileImageAttempt(ctx, bad.id, bad.name, micros); err == nil {
					t.Fatal("accepted inaccurate identity")
				}
			}
			imports := make(chan error, 8)
			for range cap(imports) {
				go func() { imports <- m.ReconcileImageAttempt(ctx, "invoice-2", batch[0].Model, micros) }()
			}
			for range cap(imports) {
				if err := <-imports; err != nil {
					t.Fatalf("idempotent billing: %v", err)
				}
			}
			if err := m.ReconcileImageAttempt(ctx, "invoice-2", batch[0].Model, micros+1); err == nil {
				t.Fatal("changed settled amount")
			}
			rows, err := m.ImageAttempts(ctx, task.TaskNo)
			if err != nil || len(rows) != 5 {
				t.Fatalf("unexpected ledger: %v", err)
			}
			var native []ImageAttempt
			for _, r := range rows {
				if r.Attempt == 1 {
					if r.Reconciled || r.ActualUSD != nil || r.BatchSlots != nil {
						t.Fatal("unrelated request was changed")
					}
					continue
				}
				if r.BatchSlots == nil || *r.BatchSlots != 5 || !r.Reconciled {
					t.Fatal("group coverage lost")
				}
				native = append(native, r)
			}
			if len(native) != 2 || native[0].ActualUSD == nil || *native[0].ActualUSD != float64(micros)/1e6 || native[0].RequestID != "invoice-2" || native[1].ActualUSD != nil || native[1].RequestID != "" || !native[0].DispatchedAt.Equal(native[1].DispatchedAt) {
				t.Fatal("provider ID, amount or timestamp duplicated or lost")
			}
			if ImageRetryBlocked(native) != (micros > 0) || !ImageRetryBlocked(native[1:]) {
				t.Fatal("manual compensation ignored batch evidence")
			}
			report, err := m.ImageSpendSince(ctx, time.Now().Add(-time.Hour))
			if err != nil || report.ActualUSD == nil || *report.ActualUSD != float64(micros)/1e6 || report.Reconciled != 2 || report.Pending != 1 {
				t.Fatalf("unexpected report: %+v %v", report, err)
			}
			next := ImageAttempt{TaskNo: task.TaskNo, Model: "last", Slot: 3, Attempt: 3, Quality: "2K"}
			if err := m.ReserveLaterImageFallback(ctx, next); (err != nil) != (micros > 0) {
				t.Fatalf("non-leading sibling paid guard: %v", err)
			}
		})
	}
}

func TestImageBatchSlotsRequireOriginalOrderAndProof(t *testing.T) {
	valid := []ImageAttempt{{TaskNo: "test", Slot: 2, Attempt: 4, Model: "seedream"}, {TaskNo: "test", Slot: 3, Attempt: 4, Model: "seedream"}}
	if mask, err := imageBatchMask(valid); err != nil || mask != 6 {
		t.Fatal("valid non-leading batch rejected")
	}
	for _, tc := range []struct {
		name   string
		change func(*ImageAttempt)
	}{
		{"same slot", func(a *ImageAttempt) { a.Slot = 2 }},
		{"out of order", func(a *ImageAttempt) { a.Slot = 1 }},
		{"too many slots", func(a *ImageAttempt) { a.Slot = 4 }},
		{"wrong attempt", func(a *ImageAttempt) { a.Attempt = 3 }},
		{"other task", func(a *ImageAttempt) { a.TaskNo = "other" }},
		{"other model", func(a *ImageAttempt) { a.Model = "other" }},
		{"assistant", func(a *ImageAttempt) { a.Agent = true }},
		{"other ID", func(a *ImageAttempt) { a.RequestID = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := slices.Clone(valid)
			tc.change(&group[1])
			if _, err := imageBatchMask(group); err == nil {
				t.Fatal("inconsistent batch accepted")
			}
		})
	}
}

func TestImageBatchLegacyNeverGroupedMySQL(t *testing.T) {
	m, task := newImageBatchTask(t)
	ctx := t.Context()
	if _, err := m.DB.Exec(`INSERT INTO ai_image_attempts(task_no,slot,attempt,model,quality,request_id,estimated_usd,finished_at,dispatched_at)
	VALUES (?,1,1,'seedream-4-5-251128','2K','old',0,NOW(3),NOW(3)), (?,2,1,'seedream-4-5-251128','2K',NULL,0,NOW(3),NOW(3))`, task.TaskNo, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if err := m.ReconcileImageAttempt(ctx, "old", "seedream-4-5-251128", 67123); err != nil {
		t.Fatal(err)
	}
	rows, err := m.ImageAttempts(ctx, task.TaskNo)
	if err != nil || len(rows) != 2 || !rows[0].Reconciled || rows[1].Reconciled || rows[1].BatchSlots != nil || rows[1].ActualUSD != nil {
		t.Fatalf("historical evidence inferred from model/time: %+v %v", rows, err)
	}
}
