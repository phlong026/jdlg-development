package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"service/model"
)

type queryRepoFixture struct {
	snapshot   *model.AgentRunSnapshotRecord
	list       *model.AgentConversationPage
	detail     *model.AgentConversationDetailRecord
	events     *model.AgentRunEventPage
	err        error
	calls      int
	userID     int64
	no, cursor string
	limit      int
	after      uint64
}

func (f *queryRepoFixture) OwnedRunSnapshot(_ context.Context, userID int64, no string) (*model.AgentRunSnapshotRecord, error) {
	f.calls++
	f.userID, f.no = userID, no
	return f.snapshot, f.err
}
func (f *queryRepoFixture) ListOwnedConversations(_ context.Context, userID int64, cursor string, limit int) (*model.AgentConversationPage, error) {
	f.calls++
	f.userID, f.cursor, f.limit = userID, cursor, limit
	return f.list, f.err
}
func (f *queryRepoFixture) OwnedConversationDetail(_ context.Context, userID int64, no, cursor string, limit int) (*model.AgentConversationDetailRecord, error) {
	f.calls++
	f.userID, f.no, f.cursor, f.limit = userID, no, cursor, limit
	return f.detail, f.err
}
func (f *queryRepoFixture) OwnedRunEvents(_ context.Context, userID int64, no string, after uint64, limit int) (*model.AgentRunEventPage, error) {
	f.calls++
	f.userID, f.no, f.after, f.limit = userID, no, after, limit
	return f.events, f.err
}

type querySignerFixture struct {
	keys          []string
	fail          bool
	failKeySuffix string
	url           string
}

func (s *querySignerFixture) PreviewURL(ctx context.Context, key string) (string, error) {
	s.keys = append(s.keys, key)
	if _, ok := ctx.Deadline(); !ok {
		return "", errors.New("missing signing deadline")
	}
	if s.fail || s.failKeySuffix != "" && strings.HasSuffix(key, s.failKeySuffix) {
		return "", errors.New("storage secret credential")
	}
	if s.url != "" {
		return s.url, nil
	}
	return fmt.Sprintf("https://private.example.test/preview?signature=test-%d", len(s.keys)), nil
}

func queryFixture() (*QueryService, *queryRepoFixture, *querySignerFixture, *querySignerFixture) {
	userID, convID, runID, previousRun := int64(41), int64(50), int64(71), int64(60)
	no, conv := "run_"+strings.Repeat("1", 32), "conv_"+strings.Repeat("2", 32)
	attachmentNo, artifactNo := "att_"+strings.Repeat("3", 32), "art_"+strings.Repeat("4", 32)
	child := "agt_" + strings.Repeat("a", 28)
	folder := "tenant/assets/agent/results/41/" + child + "/" + strings.Repeat("b", 32) + "/"
	object := func(kind string) model.AgentStoredObject {
		return model.AgentStoredObject{ObjectKey: folder + kind + ".png", Size: 100, MIMEType: "image/png", SHA256: strings.Repeat("c", 64)}
	}
	artifact := model.AgentQueryArtifact{TaskNo: no, DownloadImageIndex: 1, Record: model.AgentArtifactRecord{
		Artifact: model.AgentArtifact{ID: 81, ArtifactNo: artifactNo, UserID: userID, ConversationID: convID, RunID: runID, ArtifactType: "image", VersionNo: 1, ObjectKey: folder + "raw.png", ChildAITaskNo: child, Title: "现代中式别墅", Description: "已完成外观方案", Status: "ready", MetadataJSON: "INTERNAL_MANIFEST_SECRET"},
		Metadata: model.AgentArtifactMetadata{Version: 1, ImageIndex: 2, Raw: object("raw"), Preview: object("preview"), PreviewFileID: 90},
	}}
	run := model.AgentQueryRun{ID: runID, UserID: userID, ConversationID: convID, TaskNo: no, ConversationNo: conv, Title: "我的设计需求", ModelCode: "design_pro", Status: model.AgentRunStatusCompleted, CurrentStage: "finalize_result", InputTokens: 100, OutputTokens: 50, CreatedAt: time.Unix(100, 0), UpdatedAt: time.Unix(200, 0)}
	snapshot := &model.AgentRunSnapshotRecord{Run: run, Request: model.AgentRunRequestMeta{AttachmentIDs: []string{attachmentNo}, RequestDigest: "PRIVATE_REQUEST_DIGEST"}, LastEventID: 1<<53 + 7,
		Messages:    []model.AgentQueryMessage{{TaskNo: no, Role: "user", MessageType: "text", ContentText: "请参考我的 PDF 生成现代中式别墅", SequenceNo: 1}, {TaskNo: no, Role: "assistant", MessageType: "text", ContentText: "效果图已生成 🌳\n请查看方案。", SequenceNo: 2}},
		Attachments: []model.AgentAttachmentRecord{{AgentAttachment: model.AgentAttachment{ID: 91, AttachmentNo: attachmentNo, UserID: userID, ConversationID: &convID, RunID: &previousRun, FileName: "设计需求.pdf", MIMEType: "application/pdf", FileSize: 1024, FileKind: "pdf", ParseStatus: "ready", SHA256: strings.Repeat("d", 64), OpenAIFileID: "OPENAI_FILE_SECRET"}, ObjectKey: "tenant/agent/attachments/41/" + attachmentNo + ".pdf"}},
		Steps:       []model.AgentQueryStep{{StepCode: "finalize_result", StepName: "DO_NOT_DISPLAY_INTERNAL_LABEL", StepOrder: 900, Status: "completed", Progress: 100}}, Artifacts: []model.AgentQueryArtifact{artifact},
	}
	convItem := model.AgentConversationListItem{ID: convID, UserID: userID, ConversationNo: conv, Title: run.Title, Status: "active", LastRunTaskNo: no, LastRunStatus: run.Status, CoverArtifact: &artifact}
	repo := &queryRepoFixture{snapshot: snapshot, list: &model.AgentConversationPage{Items: []model.AgentConversationListItem{convItem}}, detail: &model.AgentConversationDetailRecord{Conversation: convItem, Runs: []model.AgentQueryRun{run}, Messages: snapshot.Messages, Artifacts: []model.AgentQueryArtifact{artifact}}, events: &model.AgentRunEventPage{Run: run}}
	attachments, artifacts := &querySignerFixture{}, &querySignerFixture{}
	return NewQueryService(repo, attachments, artifacts, queryTestTools()), repo, attachments, artifacts
}

func TestAgentQuerySnapshotProjectionAndPartialDownloadIndex(t *testing.T) {
	service, repo, attachments, artifacts := queryFixture()
	view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	if view.LastEventID != "9007199254740999" || view.AssistantMessage.ContentText != repo.snapshot.Messages[1].ContentText || view.UserMessage.SequenceNo != "1" {
		t.Fatalf("snapshot/cursor mismatch: %+v", view)
	}
	if len(view.Artifacts) != 1 || view.Artifacts[0].ImageIndex != 2 || view.Artifacts[0].DownloadImageIndex != 1 {
		t.Fatal("partial image slot was confused with download position")
	}
	if len(attachments.keys) != 1 || len(artifacts.keys) != 1 || !strings.HasSuffix(artifacts.keys[0], "/preview.png") {
		t.Fatal("wrong private signing operation")
	}
	if view.Steps[0].StepName != "整理最终结果" || view.Attachments[0].AttachmentID != repo.snapshot.Request.AttachmentIDs[0] {
		t.Fatal("public step or original attachment order changed")
	}
	encoded, _ := json.Marshal(view)
	for _, secret := range []string{"INTERNAL_MANIFEST_SECRET", "PRIVATE_REQUEST_DIGEST", "OPENAI_FILE_SECRET", "DO_NOT_DISPLAY_INTERNAL_LABEL", "raw.png", "object_key", "sha256", "context_ciphertext", "provider_code", "model_id", "estimated_cost", "tool_arguments", "content_json"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("private field leaked: %s", secret)
		}
	}
}

func TestAgentQueryHistoricalWindowIsExplicitPerRun(t *testing.T) {
	service, repo, _, _ := queryFixture()
	repo.snapshot.Run.ArtifactsTruncated = true
	repo.detail.Runs[0].ArtifactsTruncated = true
	snap, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
	if err != nil || !snap.ArtifactsTruncated {
		t.Fatalf("snapshot window: %v", err)
	}
	detail, err := service.Conversation(context.Background(), 41, repo.detail.Conversation.ConversationNo, "run_cursor", 0)
	if err != nil || len(detail.Runs) == 0 || !detail.Runs[0].ArtifactsTruncated {
		t.Fatalf("history window: %v", err)
	}
	for _, view := range []any{snap, detail} {
		wire, err := json.Marshal(view)
		if err != nil || strings.Count(string(wire), `"artifacts_truncated":true`) != 1 {
			t.Fatal("window missing or attached to wrong run")
		}
	}
}

func TestAgentQueryHistoricalReadDoesNotRequireCatalogCipherOrStorage(t *testing.T) {
	_, repo, _, _ := queryFixture()
	service := NewQueryService(repo, nil, nil, nil)
	repo.snapshot.Run.ModelCode = "removed_model_code"
	view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
	if err != nil || view.AssistantMessage.ContentText == "" || !view.Artifacts[0].PreviewUnavailable || view.Artifacts[0].PreviewURL != "" || !view.Attachments[0].PreviewUnavailable {
		t.Fatalf("history depended on active runtime configuration: %+v err=%v", view, err)
	}
}

func TestAgentQueryPreviewFailureIsLocalAndNeverSignsRaw(t *testing.T) {
	for _, mode := range []string{"failed", "unsafe_url", "thumbnail_failed"} {
		t.Run(mode, func(t *testing.T) {
			service, repo, _, artifacts := queryFixture()
			if mode == "failed" {
				artifacts.fail = true
			} else if mode == "unsafe_url" {
				artifacts.url = "javascript:alert(1)"
			} else {
				thumbnail := repo.snapshot.Artifacts[0].Record.Metadata.Preview
				thumbnail.ObjectKey = strings.Replace(thumbnail.ObjectKey, "preview.png", "thumbnail.png", 1)
				repo.snapshot.Artifacts[0].Record.Metadata.Thumbnail = &thumbnail
				artifacts.failKeySuffix = "/thumbnail.png"
			}
			view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			if view.AssistantMessage.ContentText == "" || len(view.Steps) == 0 {
				t.Fatal("preview failure discarded readable text")
			}
			if mode != "thumbnail_failed" && (!view.Artifacts[0].PreviewUnavailable || view.Artifacts[0].PreviewURL != "" || view.Artifacts[0].ThumbnailURL != "") {
				t.Fatal("unsafe preview fallback")
			}
			if mode == "thumbnail_failed" && (view.Artifacts[0].PreviewUnavailable || view.Artifacts[0].PreviewURL == "" || view.Artifacts[0].ThumbnailURL != view.Artifacts[0].PreviewURL || len(artifacts.keys) != 2) {
				t.Fatal("thumbnail failure did not preserve the watermarked preview")
			}
			for _, key := range artifacts.keys {
				if strings.Contains(key, "/raw.") {
					t.Fatal("raw original was signed by query")
				}
			}
		})
	}
}

func TestAgentQueryOwnershipAndNamespaceAssertions(t *testing.T) {
	for _, test := range []struct {
		name     string
		edit     func(*model.AgentRunSnapshotRecord)
		notFound bool
	}{
		{"foreign_run", func(r *model.AgentRunSnapshotRecord) { r.Run.UserID = 99 }, true},
		{"wrong_run_number", func(r *model.AgentRunSnapshotRecord) { r.Run.TaskNo = "run_" + strings.Repeat("9", 32) }, true},
		{"foreign_attachment", func(r *model.AgentRunSnapshotRecord) { r.Attachments[0].UserID = 99 }, true},
		{"attachment_order", func(r *model.AgentRunSnapshotRecord) { r.Request.AttachmentIDs[0] = "att_" + strings.Repeat("9", 32) }, false},
		{"foreign_artifact", func(r *model.AgentRunSnapshotRecord) { r.Artifacts[0].Record.Artifact.UserID = 99 }, true},
		{"foreign_key", func(r *model.AgentRunSnapshotRecord) {
			r.Artifacts[0].Record.Metadata.Preview.ObjectKey = strings.Replace(r.Artifacts[0].Record.Metadata.Preview.ObjectKey, "/41/", "/99/", 1)
		}, false},
		{"raw_as_preview", func(r *model.AgentRunSnapshotRecord) {
			r.Artifacts[0].Record.Metadata.Preview = r.Artifacts[0].Record.Metadata.Raw
		}, false},
		{"bad_download_index", func(r *model.AgentRunSnapshotRecord) { r.Artifacts[0].DownloadImageIndex = 3 }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, repo, _, signer := queryFixture()
			test.edit(repo.snapshot)
			_, err := service.RunSnapshot(context.Background(), 41, "run_"+strings.Repeat("1", 32))
			want := ErrQueryUnavailable
			if test.notFound {
				want = model.ErrAgentRunNotFound
			}
			if !errors.Is(err, want) || len(signer.keys) != 0 {
				t.Fatalf("unsafe record reached preview signing: err=%v calls=%d", err, len(signer.keys))
			}
		})
	}
}

func TestAgentQuerySourceArtifactUsesOwnedEarlierRun(t *testing.T) {
	service, repo, _, _ := queryFixture()
	source := repo.snapshot.Artifacts[0]
	source.Record.Artifact.ID = 70
	source.Record.Artifact.ArtifactNo = "art_" + strings.Repeat("5", 32)
	source.Record.Artifact.RunID = 60
	source.TaskNo = "run_" + strings.Repeat("6", 32)
	repo.snapshot.Request.SourceArtifactID = source.Record.Artifact.ArtifactNo
	repo.snapshot.SourceArtifact = &source
	view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
	if err != nil || view.SourceArtifact == nil || view.SourceArtifact.TaskNo != source.TaskNo || view.SourceArtifact.DownloadImageIndex != 1 {
		t.Fatalf("owned source from older Run rejected: %+v err=%v", view.SourceArtifact, err)
	}
	source.Record.Artifact.ConversationID = 999
	if _, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("source from another conversation accepted")
	}
}

func TestAgentQuerySafeBusinessErrorsAndUsage(t *testing.T) {
	for _, code := range []string{"provider_outcome_unknown", "rate_limited", "SECRET_PROVIDER_ERROR"} {
		t.Run(code, func(t *testing.T) {
			service, repo, _, _ := queryFixture()
			repo.snapshot.Run.Status = "failed"
			repo.snapshot.Run.ErrorCode = code
			if code == "rate_limited" {
				// Only a known preflight rejection, not a paid historical run.
				repo.snapshot.Run.CurrentStage = "understand_requirements"
				repo.snapshot.Steps, repo.snapshot.Artifacts = nil, nil
			}
			repo.snapshot.Run.UsageUnknown = code == "provider_outcome_unknown"
			view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(view.ErrorCode, "SECRET") || strings.Contains(view.ErrorMessage, "SECRET") || view.Usage.InputTokens != 100 || view.Usage.OutputTokens != 50 {
				t.Fatal("unsafe error or wrong confirmed usage")
			}
			if code == "provider_outcome_unknown" && (view.Retryable || !view.Usage.Unknown) {
				t.Fatal("unknown paid outcome offered automatic retry")
			}
			if code == "rate_limited" && !view.Retryable {
				t.Fatal("known rejected request cannot be retried")
			}
		})
	}
}

func TestAgentQueryLegacyDrawingDoesNotOfferFreshRun(t *testing.T) {
	for _, code := range []string{"rate_limited", "files_unavailable"} {
		for _, evidence := range []string{"artifact", "drawing_step", "finalizing", "malformed", "approval"} {
			service, repo, _, _ := queryFixture()
			r := repo.snapshot
			r.Run.Status, r.Run.ErrorCode, r.Run.CurrentStage = "failed", code, "understand_requirements"
			r.Steps = nil
			if evidence != "artifact" {
				r.Artifacts = nil
			}
			switch evidence {
			case "drawing_step":
				r.Steps = []model.AgentQueryStep{{StepCode: "generate_image_1", Status: "failed", ToolName: "generate_image"}}
			case "finalizing":
				r.Run.CurrentStage = "finalize_result"
			case "malformed":
				r.Run.DesignBriefJSON = "{"
			case "approval":
				r.Request.ImageApproval = &model.AgentImageQuote{}
			}
			view, err := service.RunSnapshot(context.Background(), 41, r.Run.TaskNo)
			if err != nil || view.Retryable {
				t.Fatalf("%s %s: offered a new run or hid the historical task: %v", code, evidence, err)
			}
		}
	}
}

func TestAgentQueryConversationsAndCompleteRunPages(t *testing.T) {
	service, repo, _, _ := queryFixture()
	repo.list.Items[0].LastRunStatus, repo.list.Items[0].ImageConfirmationPending = "retry_waiting", true
	repo.list.NextCursor = "opaque_anchor_cursor"
	repo.list.HasMore = true
	list, err := service.Conversations(context.Background(), 41, "previous_cursor", 0)
	if err != nil || repo.limit != 20 || repo.cursor != "previous_cursor" || !list.HasMore || !list.Items[0].ImageConfirmationPending || list.NextCursor != "opaque_anchor_cursor" || list.Items[0].CoverArtifact.DownloadImageIndex != 1 {
		t.Fatalf("conversation page changed: %+v err=%v", list, err)
	}
	detail, err := service.Conversation(context.Background(), 41, repo.detail.Conversation.ConversationNo, "run_cursor", 0)
	if err != nil || repo.limit != 3 || len(detail.Runs) != 1 || len(detail.Messages) != 2 || detail.Messages[1].ContentText != repo.snapshot.Messages[1].ContentText || detail.Artifacts[0].DownloadImageIndex != 1 {
		t.Fatalf("run page was truncated or changed: %+v err=%v", detail, err)
	}
	repo.detail.Messages[0].TaskNo = "run_" + strings.Repeat("9", 32)
	if _, err := service.Conversation(context.Background(), 41, repo.detail.Conversation.ConversationNo, "", 3); !errors.Is(err, ErrQueryUnavailable) {
		t.Fatal("message outside the selected Run page accepted")
	}
}

func TestAgentQueryInputValidationAndSafeRepositoryFailures(t *testing.T) {
	service, repo, _, _ := queryFixture()
	if _, err := service.RunSnapshot(context.Background(), 0, repo.snapshot.Run.TaskNo); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal(err)
	}
	if _, err := service.RunSnapshot(context.Background(), 41, "../other"); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal(err)
	}
	if _, err := service.Conversations(context.Background(), 41, "", 51); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal(err)
	}
	if _, err := service.Conversation(context.Background(), 41, repo.detail.Conversation.ConversationNo, "", 6); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal(err)
	}
	if _, err := service.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, 0, 101); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal(err)
	}
	if repo.calls != 0 {
		t.Fatal("invalid requests reached repository")
	}
	for _, expected := range []error{model.ErrAgentRunNotFound, model.ErrAgentRunInvalid, model.ErrAgentQueryResetRequired, ErrQueryUnavailable} {
		repo.err = expected
		if expected == ErrQueryUnavailable {
			repo.err = errors.New("SECRET_SQL_AND_PROVIDER_INFORMATION")
		}
		_, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
		if !errors.Is(err, expected) || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("unsafe repository error: %v", err)
		}
	}
}

func queryEventFixture(repo *queryRepoFixture, kind string, payload map[string]any) {
	encoded, _ := json.Marshal(payload)
	repo.events = &model.AgentRunEventPage{Run: repo.snapshot.Run, Events: []model.AgentQueryEvent{{Seq: 11, Type: kind, PayloadJSON: string(encoded)}}, LastEventID: 11, NextAfterSeq: 11}
}

func TestAgentQueryEventsDisplayAllowlist(t *testing.T) {
	child := "agt_" + strings.Repeat("a", 28)
	for _, test := range []struct {
		kind    string
		payload map[string]any
	}{
		{"run.status", map[string]any{"status": "understanding", "stage": "understand_requirements"}},
		{"step.updated", map[string]any{"step": "read_files", "status": "completed", "label": "SECRET_LABEL", "progress": 100}},
		{"message.delta", map[string]any{"delta": "中文 🌳\n第二行"}},
		{"tool.started", map[string]any{"step": "generate_image_1", "tool": "generate_image", "status": "running", "execution_id": "SECRET_EXECUTION"}},
		{"tool.completed", map[string]any{"step": "generate_image_1", "tool": "generate_image", "status": "completed", "child_task_no": child}},
		{"artifact.created", map[string]any{"artifact_id": "art_" + strings.Repeat("4", 32), "artifact_type": "image", "version_no": 1, "image_index": 2, "child_task_no": child, "title": "别墅效果图"}},
		{"attachment.processed", map[string]any{"attachment_id": "att_" + strings.Repeat("3", 32), "status": "ready"}},
		{"run.completed", map[string]any{"status": "completed"}},
		{"run.failed", map[string]any{"status": "failed", "error_code": "provider_outcome_unknown", "error_message": "SECRET_PROVIDER_ERROR"}},
		{"run.cancelled", map[string]any{"status": "cancelled", "error_code": "user_cancelled"}},
	} {
		t.Run(test.kind, func(t *testing.T) {
			service, repo, _, _ := queryFixture()
			test.payload["provider_code"] = "SECRET_PROVIDER"
			test.payload["context_ciphertext"] = "SECRET_CONTEXT"
			test.payload["raw"] = "SECRET_ORIGINAL"
			test.payload["preview_url"] = "https://SECRET.example/raw?key=SECRET"
			queryEventFixture(repo, test.kind, test.payload)
			page, err := service.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, 10, 0)
			if err != nil || len(page.Events) != 1 || page.Events[0].Seq != 11 || page.NextAfterSeq != 11 || repo.limit != 100 || page.HasMore {
				t.Fatalf("event page invalid: %+v err=%v", page, err)
			}
			if strings.Contains(string(page.Events[0].Payload), "SECRET") || strings.Contains(string(page.Events[0].Payload), "execution_id") {
				t.Fatal("internal event field leaked")
			}
			if test.kind == "message.delta" {
				var got map[string]string
				_ = json.Unmarshal(page.Events[0].Payload, &got)
				if got["delta"] != test.payload["delta"] {
					t.Fatal("unicode/delta changed")
				}
			}
		})
	}
}

func TestAgentQueryArtifactEventMatchesPersistedSummary(t *testing.T) {
	service, repo, _, _ := queryFixture()
	artifact := repo.snapshot.Artifacts[0].Record
	parent := int64(70)
	artifact.Artifact.ParentArtifactID = &parent
	artifact.ParentArtifactNo = "art_" + strings.Repeat("5", 32)
	encoded, err := json.Marshal(artifact.Summary())
	if err != nil {
		t.Fatal(err)
	}
	repo.events = &model.AgentRunEventPage{Run: repo.snapshot.Run, Events: []model.AgentQueryEvent{{Seq: 11, Type: "artifact.created", PayloadJSON: string(encoded)}}, LastEventID: 11, NextAfterSeq: 11}
	page, err := service.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, 10, 100)
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("persisted artifact summary rejected: %+v %v", page, err)
	}
	var result model.AgentArtifactSummary
	if err := json.Unmarshal(page.Events[0].Payload, &result); err != nil || result != artifact.Summary() {
		t.Fatalf("public artifact summary changed: %+v %v", result, err)
	}
}

func TestAgentQueryEventsResetOnMalformedOrUnreplayableData(t *testing.T) {
	for _, name := range []string{"unknown_type", "invalid_json", "empty_delta", "foreign_task", "gap", "repeat", "cursor_ahead", "wrong_next", "wrong_more", "empty_missing_events"} {
		t.Run(name, func(t *testing.T) {
			service, repo, _, _ := queryFixture()
			queryEventFixture(repo, "message.delta", map[string]any{"delta": "hello"})
			switch name {
			case "unknown_type":
				repo.events.Events[0].Type = "raw.reasoning"
			case "invalid_json":
				repo.events.Events[0].PayloadJSON = "{SECRET"
			case "empty_delta":
				repo.events.Events[0].PayloadJSON = `{"delta":""}`
			case "foreign_task":
				repo.events.Events[0].PayloadJSON = `{"delta":"x","task_no":"run_` + strings.Repeat("9", 32) + `"}`
			case "gap":
				repo.events.Events[0].Seq = 12
				repo.events.LastEventID = 12
				repo.events.NextAfterSeq = 12
			case "repeat":
				repo.events.Events[0].Seq = 10
			case "cursor_ahead":
				repo.events.LastEventID = 9
			case "wrong_next":
				repo.events.NextAfterSeq = 10
				repo.events.HasMore = true
			case "wrong_more":
				repo.events.HasMore = true
			case "empty_missing_events":
				repo.events.Events = nil
				repo.events.NextAfterSeq = 10
				repo.events.HasMore = true
			}
			page, err := service.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, 10, 100)
			if !errors.Is(err, model.ErrAgentQueryResetRequired) || len(page.Events) != 0 {
				t.Fatalf("bad event silently skipped/forwarded: %+v err=%v", page, err)
			}
		})
	}
}

func TestAgentQueryEventPaginationAndActiveHead(t *testing.T) {
	service, repo, _, _ := queryFixture()
	queryEventFixture(repo, "message.delta", map[string]any{"delta": "A"})
	repo.events.Run.Status = "understanding"
	repo.events.LastEventID = 12
	repo.events.HasMore = true
	first, err := service.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, 10, 1)
	if err != nil || !first.HasMore || first.NextAfterSeq != 11 || first.LastEventID != 12 {
		t.Fatalf("first page: %+v %v", first, err)
	}
	repo.events.Events = []model.AgentQueryEvent{{Seq: 12, Type: "message.delta", PayloadJSON: `{"delta":"B"}`}}
	repo.events.NextAfterSeq = 12
	repo.events.HasMore = false
	second, err := service.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, first.NextAfterSeq, 1)
	if err != nil || second.Events[0].Seq != 12 || second.HasMore || second.Status != "understanding" {
		t.Fatalf("second page: %+v %v", second, err)
	}
	repo.events.Events = nil
	last, err := service.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, 12, 1)
	if err != nil || last.HasMore || len(last.Events) != 0 || last.Status != "understanding" || last.NextAfterSeq != 12 {
		t.Fatalf("active caught-up page must remain pollable: %+v %v", last, err)
	}
}

func TestAgentQueryReportRetryDoesNotReopenDraws(t *testing.T) {
	service, repo, _, _ := queryFixture()
	registry := queryTestTools()
	var reached []string
	designTestRegister(t, registry, registryTestNamedLeaf("build_report", &reached), ToolSpec{Label: "生成报告"})
	service.steps = registry
	s := repo.snapshot
	s.Artifacts = nil
	s.Run.Status, s.Run.ErrorCode, s.Run.CurrentStage = "failed", "document_unavailable", "build_report_1"
	s.Run.DesignBriefJSON = `{"version":1,"decision":"execute","plan":{"domain":"general","action":"generate","workflow":"general_document","scope":"single","expected_output":"pdf"}}`
	s.Steps = []model.AgentQueryStep{{StepCode: "build_report_1", Status: "failed", ToolName: "build_report"}}
	view, err := service.RunSnapshot(context.Background(), 41, s.Run.TaskNo)
	if err != nil || !view.Retryable {
		t.Fatalf("non-billable report retry lost: %v", err)
	}
	s.Steps = append(s.Steps, model.AgentQueryStep{StepCode: "generate_image_2", Status: "completed", ToolName: "generate_image"})
	view, err = service.RunSnapshot(context.Background(), 41, s.Run.TaskNo)
	if err != nil || view.Retryable {
		t.Fatalf("report retry ignored a drawing step: %v", err)
	}
}

func TestAgentQueryHistoricalImageStepsWithoutRegistry(t *testing.T) {
	_, repo, _, _ := queryFixture()
	service := NewQueryService(repo, nil, nil, nil)
	repo.snapshot.Steps = []model.AgentQueryStep{{
		StepCode: "generate_image_3", Status: "completed", ToolName: "generate_image",
		ChildTaskNo: "agt_" + strings.Repeat("a", 28),
	}}
	view, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo)
	if err != nil || len(view.Steps) != 1 || view.Steps[0].StepName != "生成效果图" {
		t.Fatalf("historical drawing step no longer readable: %v", err)
	}
}

func TestAgentQueryRejectsDrawingChildrenOnUnrelatedSteps(t *testing.T) {
	service, repo, _, _ := queryFixture()
	child := "agt_" + strings.Repeat("a", 28)
	for _, step := range []model.AgentQueryStep{
		{StepCode: "read_files", Status: "completed", ChildTaskNo: child},
		{StepCode: "analyze_plan_1", ToolName: "analyze_plan", Status: "completed", ChildTaskNo: child},
	} {
		repo.snapshot.Steps = []model.AgentQueryStep{step}
		if _, err := service.RunSnapshot(context.Background(), 41, repo.snapshot.Run.TaskNo); !errors.Is(err, ErrQueryUnavailable) {
			t.Errorf("step %s exposed a drawing child: %v", step.StepCode, err)
		}
		for _, event := range []string{"step.updated", "tool.completed"} {
			queryEventFixture(repo, event, map[string]any{"step": step.StepCode, "tool": step.ToolName, "status": "completed", "child_task_no": child})
			if _, err := service.RunEvents(context.Background(), 41, repo.snapshot.Run.TaskNo, 10, 0); !errors.Is(err, model.ErrAgentQueryResetRequired) {
				t.Errorf("event %s on %s exposed a drawing child: %v", event, step.StepCode, err)
			}
		}
	}
}
