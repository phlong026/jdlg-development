package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"service/model"
)

func TestFullBatchQuoteRequiresExplicitScopeAndCeiling(t *testing.T) {
	service, record, g, _ := designQueryFixture(t)
	record.Run.Status = model.AgentRunStatusCompleted
	record.Run.IsCurrent = true
	record.Run.UsageUnknown = false
	g.Items[2].ExecutionID = ""
	onePDF := int64(1)
	g.Intent.ExpectedCount = &onePDF
	for i := 2; i <= 5; i++ {
		g.Items = append(g.Items, DesignTarget{ID: fmt.Sprintf("D1P%d", i), Page: i, Source: g.Sources[0], Kind: "color_plan", Label: fmt.Sprintf("%d层彩平", i)})
	}
	g.refreshQuote(8, "style", 71)
	snapshot := func() map[string]any {
		data, _ := json.Marshal(queryDesignRun(t, service, record, g).DesignProgress)
		var p map[string]any
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	v := snapshot()
	token, _ := v["full_batch_token"].(string)
	if len(token) != 32 || token == v["batch_token"] || v["full_batch_count"] != float64(5) || v["full_batch_max_stones"] != float64(40) {
		t.Fatalf("missing distinct full-set confirmation: token=%q count=%v limit=%v", token, v["full_batch_count"], v["full_batch_max_stones"])
	}
	prompt := "整套出图 " + token + " 5 40"
	r := runServiceInputFixture()
	r.ConversationID = "conv_" + strings.Repeat("1", 32)
	r.Prompt = prompt
	if _, _, err := normalizeCreateRun(r); err != nil {
		t.Fatal(err)
	}
	r.ClientRequestID = "auto_batch_run_" + strings.Repeat("1", 32)
	if _, _, err := normalizeCreateRun(r); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal("reserved key accepted from client", err)
	}
	r = runServiceInputFixture()
	r.Prompt = prompt
	if _, _, err := normalizeCreateRun(r); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal("missing conversation accepted", err)
	}
	raw, _ := json.Marshal(g)
	var next designGoal
	for _, invalid := range []string{"整套出图 " + token + " 4 40", "整套出图 " + token + " 5 41", "整套出图 " + g.batchToken() + " 5 40", prompt + " 额外出图", "继续整套出图", "确认", "请" + prompt} {
		if _, _, err := next.prepareMobileBatch(invalid, 71, 72, raw); !errors.Is(err, model.ErrAgentRunConflict) {
			t.Errorf("invalid auth: %q", invalid)
		}
	}
	if _, _, err := next.prepareMobileBatch(prompt, 70, 72, raw); !errors.Is(err, model.ErrAgentRunConflict) {
		t.Fatal("stale conversation accepted")
	}
	_, intent, err := next.prepareMobileBatch(prompt, 71, 72, raw)
	if err != nil || !slices.Equal(next.BatchTargets, []string{"D1P1R2", "D1P2", "D1P3"}) || next.allowsDrawing(73) || !next.allowsDrawing(72) {
		t.Fatalf("first batch=%v %v", next.BatchTargets, err)
	}
	if intent.Plan.ExpectedCount == nil || *intent.Plan.ExpectedCount != 3 || *next.Intent.ExpectedCount != 1 {
		t.Fatal("parent billing would treat a one-PDF request as a one-image cap")
	}
	next.startFullBatch(73, 3, 0)
	if _, intent, err := next.mobileBatchRecord(); err != nil || intent.Plan.ExpectedCount == nil || *intent.Plan.ExpectedCount != 2 {
		t.Fatal("last two images were not frozen separately from the PDF count")
	}
	if strings.Contains(modelBatchText(prompt), token) {
		t.Fatal("revision leaked to model")
	}
	record.Run.UsageUnknown = true
	if snapshot()["full_batch_token"] != nil {
		t.Fatal("unknown usage authorised")
	}
	record.Run.UsageUnknown = false
	g.FullBatchExpired = true
	if v := snapshot(); v["full_batch_paused"] != true || v["full_batch_token"] != token {
		t.Fatal("price change hid the fresh offer")
	}
	g.FullBatchExpired = false
	g.Items[2].ExecutionID = "unknown"
	if snapshot()["full_batch_token"] != nil {
		t.Fatal("unresolved image authorised")
	}
	g.Items[2].ExecutionID = ""
	g.refreshQuote(9, "style", 71)
	raw, _ = json.Marshal(g)
	if _, _, err := next.prepareMobileBatch(prompt, 71, 72, raw); !errors.Is(err, model.ErrAgentRunConflict) {
		t.Fatal("old quote accepted")
	}
}

func TestFullBatchPDFStateRequiresAllImagesAndARealReceipt(t *testing.T) {
	service, record, g, _ := designQueryFixture(t)
	state := func() any {
		t.Helper()
		raw, _ := json.Marshal(queryDesignRun(t, service, record, g).DesignProgress)
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		return p["pdf_state"]
	}
	if state() != nil {
		t.Fatal("incomplete images appeared ready for publication")
	}
	g.Items = g.Items[:2]
	if state() != "pending" {
		t.Fatal("images alone are not a published PDF")
	}
	g.Document = publishedDesignNo
	if state() != "generated" {
		t.Fatal("existing PDF needs no further request")
	}
	record.DesignArtifacts = nil
	if state() != nil {
		t.Fatal("unavailable images may not be counted as displayed")
	}
}

func TestFullBatchBookletContinuationRequiresNewSections(t *testing.T) {
	_, _, g, _ := designQueryFixture(t)
	g.Items = g.Items[:2]
	g.Quote = designQuote{Code: "0123456789", Unit: 5, IssuedRun: 60}
	g.FullBatch = &fullBatchApproval{Version: g.Version, QuoteCode: g.Quote.Code, Unit: 5, MaxStones: 5, Targets: []string{g.Items[1].ID}}
	g.startFullBatch(72, 1, 3)
	lease := &runProcessorLease{}
	lease.claim.Run = model.AgentRun{ID: 72, TaskNo: "run_" + strings.Repeat("1", 32)}
	x := &runProcessorExecution{lease: lease, state: &RunExecutionContext{FullBatch: true, DesignVersion: g.Version}}
	before, _ := json.Marshal(g)
	if next, err := x.nextFullBatch(g, before, 3); err != nil || next != nil {
		t.Fatal("booklet without progress repeated", err)
	}
	next, err := x.nextFullBatch(g, before, 4)
	if err != nil || next == nil || next.Spec.Run.UserPrompt != autoBookletPrompt {
		t.Fatal("cannot continue a growing booklet", err)
	}
	g.Items[0].Label = "变更的报价范围"
	changed, _ := json.Marshal(g)
	if _, _, err := next.Spec.PrepareDesignBatch(72, 73, changed); !errors.Is(err, model.ErrAgentRunConflict) {
		t.Fatal("a concurrent change crossed the lock", err)
	}
	lease.userCancel.Store(true)
	if next, err := x.nextFullBatch(g, before, 4); err != nil || next != nil {
		t.Fatal("cancelled work continued", err)
	}
}
