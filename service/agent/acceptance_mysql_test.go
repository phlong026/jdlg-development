package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"service/model"
)

// One outer test owns the real request pool: its public initializer is a
// process singleton. CI uses -count=1 and this test never runs in parallel.
func TestAgentAcceptanceMySQLDocumentImageRevisionAndRecovery(t *testing.T) {
	f := newAcceptanceFixture(t)
	pdfBytes, imageBytes := acceptancePDF(), acceptancePNG(t, 30)
	pdf, err := f.files.Upload(f.ctx, 1, "", "设计需求.pdf", pdfBytes)
	if err != nil || pdf.Status != "ready" || pdf.FileKind != "pdf" {
		t.Fatalf("PDF upload: status=%s error=%v", pdf.Status, err)
	}
	photo, err := f.files.Upload(f.ctx, 1, "", "参考图.png", imageBytes)
	if err != nil || photo.Status != "ready" || photo.FileKind != "image" {
		t.Fatalf("image upload: status=%s error=%v", photo.Status, err)
	}
	inputs := []string{pdf.AttachmentID, photo.AttachmentID}
	request := CreateRunInput{ClientRequestID: "acceptance_revision_v1", ModelCode: "acceptance_design",
		Prompt: "根据这份 PDF 和参考图生成两层现代中式别墅效果图，保留建筑结构。", AttachmentIDs: inputs}
	var first, second RunReceipt
	var firstRun, secondRun *model.AgentRunRecord
	var firstArtifact, secondArtifact QueryArtifactView
	v1Image, v2Image := acceptancePNG(t, 70), acceptancePNG(t, 110)

	if !t.Run("PDF_and_image_to_V1_recover_both_committed_replies", func(t *testing.T) {
		f.replies([]acceptanceModelReply{acceptanceIntentReply(t, "generate", inputs, "", 1),
			{name: "generate_image", arguments: acceptanceArguments(t, []string{photo.AttachmentID}, "", 1)},
			{text: "已结合需求文档和参考图生成方案，保留两层体量与坡屋顶。"}}, acceptanceDrawReply{status: http.StatusOK, data: v1Image})
		first, err = f.service.Create(f.ctx, 1, request)
		if err != nil || first.Status != model.AgentRunStatusQueued {
			t.Fatalf("new run: status=%s error=%v", first.Status, err)
		}
		f.draw.loseReply.Store(true)
		firstRun = f.confirmAndAdvance(t, first.TaskNo, 1, 7)
		child := f.child(t, firstRun.Run.ID)
		if child.Status != "pending" || child.ChargedStones != 7 || firstRun.Run.Status != model.AgentRunStatusRetryWaiting {
			t.Fatalf("lost child reply: child=%s run=%s charged=%d", child.Status, firstRun.Run.Status, child.ChargedStones)
		}
		f.expectScalar(t, 993, "SELECT stones FROM users WHERE id=1")
		replay, err := f.service.Create(f.ctx, 1, request)
		if err != nil || !replay.Reused || replay.TaskNo != first.TaskNo {
			t.Fatal("client retry did not reuse committed Run", err)
		}
		changed := request
		changed.Prompt = "不同的需求不能复用同一个请求编号"
		if _, err := f.service.Create(f.ctx, 1, changed); !errors.Is(err, model.ErrAgentRunConflict) {
			t.Fatal("same client key accepted different content", err)
		}
		// A recovered child must use its stored billing snapshot, even if the
		// price has changed since the first transaction committed.
		if _, err := f.db.ExecContext(f.ctx, "UPDATE ai_pricing SET stones=500 WHERE scene='ai_draw_single'"); err != nil {
			t.Fatal(err)
		}
		firstRun = f.advance(t, first.TaskNo)
		if firstRun.Run.Status != model.AgentRunStatusWaitingChildTask || f.child(t, firstRun.Run.ID).TaskNo != child.TaskNo {
			t.Fatal("restart did not reconcile the same child")
		}
		if _, err := f.db.ExecContext(f.ctx, "UPDATE ai_pricing SET stones=7 WHERE scene='ai_draw_single'"); err != nil {
			t.Fatal(err)
		}
		f.expectScalar(t, 1, "SELECT COUNT(*) FROM ai_tasks WHERE agent_run_id=?", firstRun.Run.ID)
		f.checkLedger(t, child.TaskNo, 7, 0)
		settled := f.dispatch(t, child, "resolved")
		if settled.Status != "success" || settled.GeneratedCount != 1 || settled.RefundedStones != 0 {
			t.Fatalf("real private drawing worker did not settle success: status=%s dispatch=%s generated=%d refunded=%d error_code=%s",
				settled.Status, settled.DispatchState, settled.GeneratedCount, settled.RefundedStones, acceptanceSettlementErrorCode(settled))
		}
		f.artifactFault.loseReply.Store(true)
		firstRun = f.advance(t, first.TaskNo)
		if firstRun.Run.Status != model.AgentRunStatusRetryWaiting {
			t.Fatal("lost artifact reply was not recoverable")
		}
		f.expectScalar(t, 1, "SELECT COUNT(*) FROM agent_artifacts WHERE run_id=?", firstRun.Run.ID)
		f.expectScalar(t, 1, "SELECT COUNT(*) FROM agent_run_events WHERE run_id=? AND event_type='artifact.created'", firstRun.Run.ID)
		firstRun = f.advance(t, first.TaskNo)
		firstArtifact = f.checkCompleted(t, firstRun, inputs, 1, "")
		f.checkLedger(t, child.TaskNo, 7, 0)
		f.expectScalar(t, 993, "SELECT stones FROM users WHERE id=1")
		f.checkCounts(t, 3, 1)
		f.checkInitialModelBytes(t, pdfBytes, imageBytes)
		f.checkDrawImages(t, 0, [][]byte{imageBytes})
		f.mu.Lock()
		secondRequest, _ := json.Marshal(f.modelRequests[2])
		f.mu.Unlock()
		if !strings.Contains(string(secondRequest), "function_call_output") || !strings.Contains(string(secondRequest), "acceptance-private-reasoning") {
			t.Fatal("Responses continuation omitted the actual tool result or replay items")
		}
	}) {
		return
	}

	if !t.Run("continue_same_conversation_as_V2_preserving_V1_and_ordered_inputs", func(t *testing.T) {
		f.replies([]acceptanceModelReply{acceptanceIntentReply(t, "revise", inputs, firstArtifact.ArtifactID, 1),
			{name: "generate_image", arguments: acceptanceArguments(t, []string{photo.AttachmentID}, firstArtifact.ArtifactID, 1)},
			{text: "已在 V1 基础上把外墙调整为浅色石材，原有结构保持不变。"}}, acceptanceDrawReply{status: http.StatusOK, data: v2Image})
		second, err = f.service.Create(f.ctx, 1, CreateRunInput{ClientRequestID: "acceptance_revision_v2", ConversationID: first.ConversationID,
			Prompt: "在刚才的方案上把外墙换成浅色石材，保留结构。", ModelCode: request.ModelCode, AttachmentIDs: inputs, SourceArtifactID: firstArtifact.ArtifactID})
		if err != nil || second.ConversationID != first.ConversationID || second.TaskNo == first.TaskNo {
			t.Fatal("revision did not create a new Run in the original conversation", err)
		}
		secondRun = f.confirmAndAdvance(t, second.TaskNo, 1, 11)
		child := f.child(t, secondRun.Run.ID)
		if child.ChargedStones != 11 || child.RequestedCount != 1 {
			t.Fatal("source plus attachment did not use the shared multi-reference price")
		}
		f.dispatch(t, child, "resolved")
		secondRun = f.advance(t, second.TaskNo)
		secondArtifact = f.checkCompleted(t, secondRun, inputs, 2, firstArtifact.ArtifactID)
		if secondArtifact.ArtifactID == firstArtifact.ArtifactID {
			t.Fatal("V2 overwrote V1 identity")
		}
		f.checkDrawImages(t, 1, [][]byte{v1Image, imageBytes})
		f.checkLedger(t, child.TaskNo, 11, 0)
		f.expectScalar(t, 982, "SELECT stones FROM users WHERE id=1")
		f.expectScalar(t, 2, "SELECT COUNT(*) FROM agent_attachments WHERE run_id=? AND conversation_id=?", firstRun.Run.ID, firstRun.Run.ConversationID)
		old, err := f.query.RunSnapshot(f.ctx, 1, first.TaskNo)
		if err != nil || len(old.Artifacts) != 1 || old.Artifacts[0].ArtifactID != firstArtifact.ArtifactID || old.Artifacts[0].VersionNo != 1 {
			t.Fatal("reading V1 after modification no longer returns V1", err)
		}
		page, err := f.query.Conversations(f.ctx, 1, "", 1)
		if err != nil || len(page.Items) != 1 || page.Items[0].LastRunTaskNo != second.TaskNo || page.Items[0].CoverArtifact == nil || page.Items[0].CoverArtifact.ArtifactID != secondArtifact.ArtifactID {
			t.Fatal("history did not show the completed revision", err)
		}
		detail, err := f.query.Conversation(f.ctx, 1, first.ConversationID, "", 1)
		if err != nil || len(detail.Runs) != 1 || detail.Runs[0].TaskNo != second.TaskNo || len(detail.Messages) != 2 || !detail.HasMore {
			t.Fatal("history Run page omitted its complete messages", err)
		}
		older, err := f.query.Conversation(f.ctx, 1, first.ConversationID, detail.NextCursor, 1)
		if err != nil || len(older.Runs) != 1 || older.Runs[0].TaskNo != first.TaskNo || len(older.Messages) != 2 || older.HasMore {
			t.Fatal("history cursor did not reach the preceding version", err)
		}
		acceptanceSafeJSON(t, page)
		acceptanceSafeJSON(t, detail)
		f.checkCounts(t, 6, 2)
		f.expectScalar(t, 6, "SELECT COUNT(*) FROM agent_model_usage")
		f.expectScalar(t, 162, "SELECT SUM(estimated_cost_microusd) FROM agent_model_usage")
	}) {
		return
	}

	if !t.Run("ownership_and_PDF_reference_rejections_do_not_create_paid_children", func(t *testing.T) {
		if _, err := f.query.RunSnapshot(f.ctx, 2, first.TaskNo); !errors.Is(err, model.ErrAgentRunNotFound) {
			t.Fatal("other account read Run", err)
		}
		if _, err := f.query.Conversation(f.ctx, 2, first.ConversationID, "", 1); !errors.Is(err, model.ErrAgentRunNotFound) {
			t.Fatal("other account read conversation", err)
		}
		if _, err := f.files.Read(f.ctx, 2, photo.AttachmentID); !errors.Is(err, ErrNotFound) {
			t.Fatal("other account read attachment", err)
		}
		if _, err := f.artifacts.GetOwned(f.ctx, 2, firstRun.Run.ConversationID, firstArtifact.ArtifactID); !errors.Is(err, model.ErrAgentArtifactNotFound) {
			t.Fatal("other account read source artifact", err)
		}
		if _, err := f.service.Create(f.ctx, 2, CreateRunInput{ClientRequestID: "acceptance_cross_owner", Prompt: "修改别人的方案", ModelCode: request.ModelCode,
			ConversationID: first.ConversationID, AttachmentIDs: inputs, SourceArtifactID: firstArtifact.ArtifactID}); !errors.Is(err, model.ErrAgentRunNotFound) {
			t.Fatal("other account created a Run from private references", err)
		}
		f.expectScalar(t, 0, "SELECT COUNT(*) FROM agent_runs WHERE user_id=2")
		f.expectScalar(t, 1000, "SELECT stones FROM users WHERE id=2")
		f.replies([]acceptanceModelReply{acceptanceIntentReply(t, "generate", inputs, "", 1),
			{name: "generate_image", arguments: acceptanceArguments(t, []string{pdf.AttachmentID}, "", 1)}})
		rejected, err := f.service.Create(f.ctx, 1, CreateRunInput{ClientRequestID: "acceptance_pdf_not_image", ConversationID: first.ConversationID,
			Prompt: "生成下一版方案", ModelCode: request.ModelCode, AttachmentIDs: inputs})
		if err != nil {
			t.Fatal(err)
		}
		run := f.confirmAndAdvance(t, rejected.TaskNo, 1, 7)
		if run.Run.Status != model.AgentRunStatusFailed || run.Run.ErrorCode != "image_reference_unavailable" {
			t.Fatalf("non-image tool reference: status=%s code=%s", run.Run.Status, run.Run.ErrorCode)
		}
		f.expectScalar(t, 0, "SELECT COUNT(*) FROM ai_tasks WHERE agent_run_id=?", run.Run.ID)
		f.expectScalar(t, 2, "SELECT COUNT(*) FROM user_orders")
		f.expectScalar(t, 982, "SELECT stones FROM users WHERE id=1")
		f.checkCounts(t, 8, 2)
	}) {
		return
	}

	if !t.Run("partial_generation_refunds_missing_image_once", func(t *testing.T) {
		f.replies([]acceptanceModelReply{acceptanceIntentReply(t, "generate", nil, "", 2),
			{name: "generate_image", arguments: acceptanceArguments(t, nil, "", 2)}, {text: "已生成一张方案，另一张未成功，已退还对应灵石。"}},
			acceptanceDrawReply{status: http.StatusOK, data: acceptancePNG(t, 150)}, acceptanceDrawReply{status: http.StatusBadRequest})
		receipt, err := f.service.Create(f.ctx, 1, CreateRunInput{ClientRequestID: "acceptance_partial_images", Prompt: "生成两张别墅设计方案", ModelCode: request.ModelCode})
		if err != nil {
			t.Fatal(err)
		}
		run := f.confirmAndAdvance(t, receipt.TaskNo, 2, 7)
		child := f.child(t, run.Run.ID)
		if child.RequestedCount != 2 || child.ChargedStones != 14 {
			t.Fatal("batch did not freeze requested count and total charge")
		}
		f.expectScalar(t, 968, "SELECT stones FROM users WHERE id=1")
		settled := f.dispatch(t, child, "resolved")
		if settled.Status != "success" || settled.GeneratedCount != 1 || settled.RefundedStones != 7 || settled.StonesUsed != 7 {
			t.Fatalf("known partial failure was not settled with one refund: status=%s dispatch=%s generated=%d refunded=%d used=%d error_code=%s",
				settled.Status, settled.DispatchState, settled.GeneratedCount, settled.RefundedStones, settled.StonesUsed, acceptanceSettlementErrorCode(settled))
		}
		run = f.advance(t, receipt.TaskNo)
		f.checkCompleted(t, run, nil, 1, "")
		duplicate, err := f.store.Settle(f.ctx, model.AIDrawSettlement{TaskNo: child.TaskNo, Status: "success", GeneratedCount: 1,
			ResultPayload: json.RawMessage(settled.ResultPayload.String), UsedModel: settled.Model.String, ProviderCode: settled.ProviderCode.String})
		if err != nil || !duplicate.Reused || duplicate.RefundedStones != 7 {
			t.Fatal("duplicate callback changed settled billing", err)
		}
		f.checkLedger(t, child.TaskNo, 14, 7)
		f.expectScalar(t, 975, "SELECT stones FROM users WHERE id=1")
		f.checkCounts(t, 11, 4)
	}) {
		return
	}

	if !t.Run("release125_draw_and_revise_without_synthetic_approval", func(t *testing.T) {
		var conversation, source string
		for i, action := range []string{"generate", "revise"} {
			f.replies([]acceptanceModelReply{acceptanceIntentReply(t, action, nil, source, 1),
				{name: "generate_image", arguments: acceptanceArguments(t, nil, source, 1)},
				{text: "效果图已生成。"}}, acceptanceDrawReply{status: http.StatusOK, data: acceptancePNG(t, uint8(200+i))})
			in := CreateRunInput{DirectImageRelease: model.AgentDirectImageRelease125, ClientRequestID: "release125_" + action, ConversationID: conversation, SourceArtifactID: source, Prompt: "生成一张现代中式别墅外观效果图", ModelCode: request.ModelCode}
			if i == 1 {
				in.Prompt = "按原图把外墙改成浅色石材。"
			}
			receipt, err := f.service.Create(f.ctx, 1, in)
			if err != nil {
				t.Fatal(err)
			}
			// Emulate the historical user message as stored before the cutover.
			// Even the legacy hint above may not mark a freshly-created task.
			saved, err := f.db.ExecContext(f.ctx, `UPDATE agent_messages m JOIN agent_runs r ON m.run_id=r.id
    SET m.content_json=JSON_SET(m.content_json, '$.direct_image_release', ?)
    WHERE r.task_no=? AND r.user_id=1 AND m.role='user'
      AND JSON_CONTAINS_PATH(m.content_json,'one','$.direct_image_release','$.image_approval')=0`,
				model.AgentDirectImageRelease125, receipt.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			if rows, err := saved.RowsAffected(); err != nil || rows != 1 {
				t.Fatalf("historical fixture requires one new unapproved user message, got %d: %v", rows, err)
			}
			run := f.advance(t, receipt.TaskNo)
			if !run.Request.DirectImageFlow() || run.Request.ImageApproval != nil || run.Run.ErrorCode == model.AgentImageConfirmationRequired {
				t.Fatal("legacy flow stalled or manufactured approval", run.Run.Status, run.Run.ErrorCode)
			}
			child := f.child(t, run.Run.ID)
			in.DirectImageRelease = ""
			replay, err := f.service.Create(f.ctx, 1, in)
			if err != nil || !replay.Reused || replay.TaskNo != receipt.TaskNo {
				t.Fatal("cross-version retry replaced task", err)
			}
			f.dispatch(t, child, "resolved")
			run = f.advance(t, receipt.TaskNo)
			artifact := f.checkCompleted(t, run, nil, uint32(i+1), source)
			f.checkLedger(t, child.TaskNo, 7, 0)
			f.expectScalar(t, 1, "SELECT COUNT(*) FROM ai_tasks WHERE agent_run_id=?", run.Run.ID)
			f.expectScalar(t, 0, "SELECT COUNT(*) FROM agent_messages WHERE run_id=? AND role='user' AND JSON_CONTAINS_PATH(content_json,'one','$.image_approval')=1", run.Run.ID)
			source, conversation = artifact.ArtifactID, receipt.ConversationID
		}
		// A new client in the same conversation must still wait for approval.
		f.replies([]acceptanceModelReply{acceptanceIntentReply(t, "revise", nil, source, 1)})
		in := CreateRunInput{ClientRequestID: "release129_revise", ConversationID: conversation, SourceArtifactID: source, Prompt: "按原图把外墙改成灰色。", ModelCode: request.ModelCode}
		receipt, err := f.service.Create(f.ctx, 1, in)
		if err != nil {
			t.Fatal(err)
		}
		in.DirectImageRelease = model.AgentDirectImageRelease125
		if replay, err := f.service.Create(f.ctx, 1, in); err != nil || !replay.Reused || replay.TaskNo != receipt.TaskNo {
			t.Fatal("old client changed new request", err)
		}
		run := f.advance(t, receipt.TaskNo)
		if run.Request.DirectImageFlow() || run.Run.ErrorCode != model.AgentImageConfirmationRequired || run.Run.Status != model.AgentRunStatusRetryWaiting {
			t.Fatal("new request inherited direct draw policy", run.Run.Status, run.Run.ErrorCode)
		}
		f.expectScalar(t, 0, "SELECT COUNT(*) FROM ai_tasks WHERE agent_run_id=?", run.Run.ID)
		f.expectScalar(t, 961, "SELECT stones FROM users WHERE id=1")
		f.checkCounts(t, 18, 6)
	}) {
		return
	}

	// Keep the unsettled case last. Its outstanding retry can otherwise be
	// claimed by the worker of the next scenario on a slower race build.
	t.Run("unknown_provider_outcome_survives_restart_and_cancel_without_replay_or_refund", func(t *testing.T) {
		f.replies([]acceptanceModelReply{acceptanceIntentReply(t, "generate", nil, "", 1),
			{name: "generate_image", arguments: acceptanceArguments(t, nil, "", 1)}}, acceptanceDrawReply{unknown: true})
		input := CreateRunInput{ClientRequestID: "acceptance_unknown_outcome", Prompt: "生成新的别墅方案", ModelCode: request.ModelCode}
		receipt, err := f.service.Create(f.ctx, 1, input)
		if err != nil {
			t.Fatal(err)
		}
		run := f.confirmAndAdvance(t, receipt.TaskNo, 1, 7)
		child := f.child(t, run.Run.ID)
		settled := f.dispatch(t, child, "uncertain")
		if settled.RefundedStones != 0 || settled.StonesUsed != 7 || settled.Status == "failed" {
			t.Fatal("ambiguous provider response was refunded as a known failure")
		}
		replay, err := f.service.Create(f.ctx, 1, input)
		if err != nil || !replay.Reused || replay.TaskNo != receipt.TaskNo {
			t.Fatal("client retry replaced an unresolved paid task", err)
		}
		f.advance(t, receipt.TaskNo)
		if err := f.processor.ProcessSingleTask(child.TaskNo); err != nil {
			t.Fatal(err)
		}
		cancelled, err := f.service.Cancel(f.ctx, 1, receipt.TaskNo)
		if err != nil || cancelled.Status != model.AgentRunStatusCancelRequested {
			t.Fatal("active uncertain child was falsely marked cancelled", err)
		}
		run = f.advance(t, receipt.TaskNo)
		view, err := f.query.RunSnapshot(f.ctx, 1, receipt.TaskNo)
		if err != nil || view.Status != model.AgentRunStatusCancelRequested || !view.CancelRequested || len(view.Artifacts) != 0 || view.Retryable {
			t.Fatal("query concealed the unresolved active child", err)
		}
		f.expectScalar(t, 1, "SELECT COUNT(*) FROM ai_tasks WHERE agent_run_id=?", run.Run.ID)
		f.expectScalar(t, 0, "SELECT COUNT(*) FROM agent_run_events WHERE run_id=? AND event_type IN ('run.failed','run.cancelled','run.completed')", run.Run.ID)
		f.checkLedger(t, child.TaskNo, 7, 0)
		f.expectScalar(t, 954, "SELECT stones FROM users WHERE id=1")
		f.checkCounts(t, 20, 7)
		acceptanceSafeJSON(t, view)
	})
}

func acceptanceSettlementErrorCode(task *model.AIDrawTask) string {
	var result struct {
		Code string `json:"error_code"`
	}
	_ = json.Unmarshal([]byte(task.ResultPayload.String), &result)
	// Error codes are generated locally; do not dump the private result manifest
	// or any provider error text when diagnosing a failed acceptance assertion.
	if len(result.Code) > 64 || strings.IndexFunc(result.Code, func(r rune) bool { return r != '_' && (r < 'a' || r > 'z') }) >= 0 {
		return "invalid_code"
	}
	return result.Code
}

func acceptanceArguments(t *testing.T, refs []string, source string, count int) json.RawMessage {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
		t.Fatal(err)
	}
	if refs == nil {
		refs = []string{}
	}
	args["reference_attachment_ids"], args["generate_count"] = refs, count
	if source != "" {
		args["source_artifact_id"] = source
	}
	if len(refs) != 0 || source != "" {
		args["generation_mode"] = "image_to_image"
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f *acceptanceFixture) expectScalar(t *testing.T, expected int64, query string, args ...any) {
	t.Helper()
	var actual int64
	if err := f.db.QueryRowContext(f.ctx, query, args...).Scan(&actual); err != nil || actual != expected {
		t.Fatalf("database assertion: got=%d want=%d error=%v query=%s", actual, expected, err, query)
	}
}

func (f *acceptanceFixture) checkLedger(t *testing.T, no string, charged, refunded int64) {
	t.Helper()
	f.expectScalar(t, 1, "SELECT COUNT(*) FROM stone_records WHERE user_id=1 AND type='consume' AND remark=?", no)
	f.expectScalar(t, charged, "SELECT SUM(amount) FROM stone_records WHERE user_id=1 AND type='consume' AND remark=?", no)
	f.expectScalar(t, refunded, "SELECT COALESCE(SUM(amount),0) FROM stone_records WHERE user_id=1 AND type='task' AND remark=?", "AI refund "+no)
	f.expectScalar(t, 1, "SELECT COUNT(*) FROM user_orders WHERE user_id=1 AND description=? AND business_key IS NOT NULL", no)
	f.expectScalar(t, -charged, "SELECT amount FROM user_orders WHERE user_id=1 AND description=?", no)
}

func (f *acceptanceFixture) checkCounts(t *testing.T, models, drawings int) {
	t.Helper()
	gotModels, gotDrawings := f.counts()
	if gotModels != models || gotDrawings != drawings {
		t.Fatalf("actual external dispatches: models=%d/%d drawings=%d/%d", gotModels, models, gotDrawings, drawings)
	}
}

func (f *acceptanceFixture) checkCompleted(t *testing.T, run *model.AgentRunRecord, attachments []string, version uint32, parent string) QueryArtifactView {
	t.Helper()
	if run.Run.Status != model.AgentRunStatusCompleted || run.Run.ContextCiphertext != "" || run.Run.LeaseOwner != "" ||
		run.Run.InputTokens != 30 || run.Run.OutputTokens != 15 || run.Run.EstimatedCostMicroUSD != 81 {
		t.Fatalf("completed Run did not release its lease/context or aggregate actual usage: status=%s input=%d output=%d cost=%d", run.Run.Status, run.Run.InputTokens, run.Run.OutputTokens, run.Run.EstimatedCostMicroUSD)
	}
	view, err := f.query.RunSnapshot(f.ctx, 1, run.Run.TaskNo)
	if err != nil || view.Status != model.AgentRunStatusCompleted || len(view.Artifacts) != 1 || len(view.Steps) != 4 ||
		view.AssistantMessage.ContentText == "" || view.Usage.Unknown || view.Usage.InputTokens != 30 || view.Usage.OutputTokens != 15 {
		t.Fatal("completed public snapshot is incomplete", err)
	}
	if strings.Contains(view.AssistantMessage.ContentText, `"action":`) {
		t.Fatal("planner JSON leaked into the visible assistant message")
	}
	var visibleReplay string
	if err := f.db.QueryRowContext(f.ctx, `SELECT COALESCE(GROUP_CONCAT(JSON_UNQUOTE(JSON_EXTRACT(payload_json,'$.delta')) ORDER BY event_seq SEPARATOR ''),'') FROM agent_run_events WHERE run_id=? AND event_type='message.delta'`, run.Run.ID).Scan(&visibleReplay); err != nil || visibleReplay != view.AssistantMessage.ContentText {
		t.Fatalf("planning deltas leaked or visible message/replay disagreed: %v", err)
	}
	if len(view.Attachments) != len(attachments) {
		t.Fatal("original attachments are missing")
	}
	for i, id := range attachments {
		if view.Attachments[i].AttachmentID != id || view.Attachments[i].Status != "ready" {
			t.Fatal("original attachment order or first-binding reuse was lost")
		}
	}
	artifact := view.Artifacts[0]
	if artifact.VersionNo != version || artifact.ParentArtifactID != parent || artifact.ImageIndex != 0 || artifact.DownloadImageIndex != 0 ||
		artifact.PreviewUnavailable || artifact.PreviewURL == "" || artifact.ThumbnailURL == "" {
		t.Fatal("artifact version, download index or private preview is invalid")
	}
	if parent != "" && (view.SourceArtifact == nil || view.SourceArtifact.ArtifactID != parent) {
		t.Fatal("revision snapshot lost its chosen source")
	}
	f.expectScalar(t, 3, "SELECT COUNT(*) FROM agent_model_usage WHERE run_id=? AND request_status='success' AND estimated_cost_microusd=27 AND cached_input_tokens=4", run.Run.ID)
	f.expectScalar(t, 1, "SELECT COUNT(*) FROM agent_run_events WHERE run_id=? AND event_type='artifact.created'", run.Run.ID)
	f.expectScalar(t, 3, "SELECT COUNT(*) FROM oss_files WHERE task_no=? AND file_url=''", artifact.ChildTaskNo)
	var after uint64
	created, completed := 0, 0
	for pageNumber := 0; pageNumber < 50; pageNumber++ {
		page, err := f.query.RunEvents(f.ctx, 1, run.Run.TaskNo, after, 3)
		if err != nil {
			t.Fatal("persisted events cannot replay through public projection", err)
		}
		for _, event := range page.Events {
			if event.Seq != after+1 {
				t.Fatal("event sequence has a duplicate or gap")
			}
			after = event.Seq
			if event.Type == "artifact.created" {
				created++
			}
			if event.Type == "run.completed" {
				completed++
			}
			acceptanceSafeJSON(t, event.Payload)
		}
		if !page.HasMore {
			if after != page.LastEventID || strconv.FormatUint(after, 10) != view.LastEventID {
				t.Fatal("event page and completed snapshot disagree about their head")
			}
			break
		}
	}
	if created != 1 || completed != 1 {
		t.Fatal("artifact or terminal event duplicated during recovery")
	}
	acceptanceSafeJSON(t, view)
	f.objects.mu.Lock()
	defer f.objects.mu.Unlock()
	for _, key := range f.objects.signed {
		if strings.Contains(key, "/raw.") {
			t.Fatal("public query signed an original drawing")
		}
	}
	return artifact
}

func acceptanceSafeJSON(t *testing.T, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"acceptance-private-", "acceptance-model-credential", "acceptance-draw-credential", "context_ciphertext", "tool_arguments", "agent_storage", "object_key", "/raw."} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("public projection exposed private field %q", private)
		}
	}
}

func (f *acceptanceFixture) checkInitialModelBytes(t *testing.T, pdf, image []byte) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.modelRequests) < 2 {
		t.Fatal("planning and execution requests were not both sent")
	}
	for index, body := range f.modelRequests[:2] {
		input := string(body["input"])
		for _, expected := range []string{"data:application/pdf;base64," + base64.StdEncoding.EncodeToString(pdf), "data:image/png;base64," + base64.StdEncoding.EncodeToString(image), "设计需求.pdf"} {
			if !strings.Contains(input, expected) {
				t.Fatal("PDF/image bytes or filename changed before actual Responses transport")
			}
		}
		if string(body["store"]) != "false" || body["previous_response_id"] != nil ||
			(index == 1) != strings.Contains(string(body["tools"]), "generate_image") {
			t.Fatal("planning exposed a tool or execution lost the actual drawing tool")
		}
	}
}

func (f *acceptanceFixture) checkDrawImages(t *testing.T, index int, images [][]byte) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	trace := f.drawRequests[index]
	if len(trace.references) != len(images) {
		t.Fatal("drawing reference count changed")
	}
	for i, data := range images {
		if !bytes.Equal(trace.references[i], data) {
			t.Fatal("drawing reference bytes or source-first order changed")
		}
	}
	body := trace.fields
	for key := range body {
		if strings.HasPrefix(key, "agent_") {
			t.Fatal("internal billing/reference metadata escaped into provider request")
		}
	}
	var prompt string
	if json.Unmarshal(body["prompt"], &prompt) != nil || !strings.Contains(prompt, "石材") || !strings.Contains(prompt, "结构") {
		t.Fatal("structured brief was dropped when preparing the drawing request")
	}
}

// Explicitly cross the same user-confirmation boundary for every paid scenario,
// including lost replies, partial results and uncertain provider outcomes.
func (f *acceptanceFixture) confirmAndAdvance(t *testing.T, no string, count, unit int64) *model.AgentRunRecord {
	t.Helper()
	waiting := f.advance(t, no)
	view, err := f.query.RunSnapshot(f.ctx, 1, no)
	if err != nil || waiting.Run.Status != model.AgentRunStatusRetryWaiting || view.ErrorCode != model.AgentImageConfirmationRequired || view.Intent == nil || view.Intent.ImageQuote == nil || waiting.Request.ImageApproval != nil || waiting.Run.NextRetryAt == nil {
		t.Fatal("missing original task confirmation", err, waiting.Run.Status, waiting.Run.ErrorCode)
	}
	q := *view.Intent.ImageQuote
	if q.Count != count || q.UnitStones != unit || !q.Matches(1, no, view.Intent) {
		t.Fatal("invalid quote", q)
	}
	f.expectScalar(t, 0, "SELECT COUNT(*) FROM ai_tasks WHERE agent_run_id=?", waiting.Run.ID)
	if _, err = f.service.ConfirmImages(f.ctx, 2, no, q); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("other account approved", err)
	}
	for _, invalid := range []model.AgentImageQuote{{ID: q.ID, Count: q.Count, UnitStones: q.UnitStones + 1}, {ID: q.ID, Count: q.Count + 1, UnitStones: q.UnitStones}, {ID: strings.Repeat("d", 64), Count: q.Count, UnitStones: q.UnitStones}} {
		if _, err = f.service.ConfirmImages(f.ctx, 1, no, invalid); !errors.Is(err, model.ErrAgentImageConfirmation) {
			t.Fatal("edited approval", err)
		}
	}
	if receipt, err := f.service.ConfirmImages(f.ctx, 1, no, q); err != nil || receipt.TaskNo != no || receipt.Status != model.AgentRunStatusUnderstanding {
		t.Fatal("explicit confirmation did not resume original", err)
	}
	if _, err = f.service.ConfirmImages(f.ctx, 1, no, q); !errors.Is(err, model.ErrAgentImageConfirmation) {
		t.Fatal("duplicate approval", err)
	}
	return f.advance(t, no)
}
