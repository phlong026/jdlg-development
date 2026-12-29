package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"service/model"
)

type proposalRenderFake struct {
	calls    int
	snapshot []byte
	pdf      []byte
	err      error
}

func (f *proposalRenderFake) Render(ctx context.Context, snapshot []byte, mode string) ([]byte, error) {
	f.calls++
	f.snapshot = append([]byte(nil), snapshot...)
	return f.pdf, f.err
}

func proposalTestState() *model.AgentTaskState {
	doc, _ := json.Marshal(map[string]any{"sections": []any{
		map[string]any{"kind": "design_note", "title": "设计说明", "content": "新宋式以留白为主。"},
		map[string]any{"kind": "concept", "title": "设计理念", "content": "比例与留白。"},
		map[string]any{"kind": "material_table", "title": "材料表", "content": "| 材料 | 位置 |\n| 橡木 | 客厅 |"},
	}})
	plan, _ := json.Marshal(map[string]any{"pages": []any{map[string]any{"page": 1, "floor_name": "一层"}},
		"images": []any{map[string]any{"artifact_id": "art_" + strings.Repeat("b", 32), "purpose": "color_plan", "step_name": "彩平·一层"}}})
	return &model.AgentTaskState{Document: doc, Plan: plan}
}

func buildDocInv(t *testing.T, args json.RawMessage, tasks *taskStateFake) ToolInvocation {
	t.Helper()
	return ToolInvocation{
		Call:      ToolCall{Name: "build_document", CallID: "call_1", Arguments: args},
		Claim:     model.AgentRunClaim{AgentRunRecord: model.AgentRunRecord{Run: model.AgentRun{ID: 9, UserID: 41, ConversationID: 50, LeaseOwner: "lease"}}},
		Tasks:     tasks,
		TaskClaim: model.AgentTaskUpdate{RunID: 9, UserID: 41, ConversationID: 50, LeaseOwner: "lease"},
	}
}

func TestBuildDocumentDefinitionAndArguments(t *testing.T) {
	if defs := NewBuildDocumentTool(nil).Definitions(); len(defs) != 1 || defs[0].Name != "build_document" {
		t.Fatalf("definition: %+v", defs)
	}
	tool := NewBuildDocumentTool(nil)
	for name, tc := range map[string]struct {
		args  string
		valid bool
	}{
		"full":     {`{"title":"方案","subtitle":"新宋式","date":"2026 年 12 月"}`, true},
		"minimal":  {`{"title":"方案","subtitle":null,"date":null}`, true},
		"no_title": {`{"title":"","subtitle":null,"date":null}`, false},
		"extra":    {`{"title":"方案","subtitle":null,"date":null,"x":1}`, false},
		"too_long": {`{"title":"` + string(make([]byte, 200)) + `","subtitle":null,"date":null}`, false},
	} {
		_, err := tool.parseArgs(json.RawMessage(tc.args))
		if tc.valid && err != nil || !tc.valid && err == nil {
			t.Fatalf("%s: valid=%v err=%v", name, tc.valid, err)
		}
	}
}

func TestBuildDocumentAssemblesSnapshotFromProgress(t *testing.T) {
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 proposal")}
	tool := NewBuildDocumentTool(renderer)
	state := proposalTestState()
	snap, err := tool.buildSnapshot(state, "黄总私宅", nil)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Title != "黄总私宅" || len(snap.Sections) != 3 || snap.Sections[0].Kind != "design_note" || len(snap.Pages) != 2 || snap.Pages[1].ArtifactID == "" || snap.Pages[1].Title != "彩平·一层" || snap.Pages[1].Purpose != "color_plan" {
		t.Fatalf("snapshot: %+v", snap)
	}
}

func TestBuildDocumentSnapshotKeepsTargetIdentityForDuplicateRoomNames(t *testing.T) {
	state := proposalTestState()
	state.Plan, _ = json.Marshal(map[string]any{"images": []any{
		map[string]any{"artifact_id": "art_" + strings.Repeat("a", 32), "purpose": "room_render", "step_name": "卧室", "target_id": "D1P1R1"},
		map[string]any{"artifact_id": "art_" + strings.Repeat("b", 32), "purpose": "room_render", "step_name": "卧室", "target_id": "D2P1R1"},
	}})
	snap, err := NewBuildDocumentTool(nil).buildSnapshot(state, "方案", nil)
	if err != nil || len(snap.Pages) != 2 || snap.Pages[0].TargetID != "D1P1R1" || snap.Pages[1].TargetID != "D2P1R1" || snap.Pages[0].Purpose != "room_render" {
		t.Fatalf("targets lost: %+v err=%v", snap.Pages, err)
	}
}

func TestBuildDocumentToolRendersAndRegisters(t *testing.T) {
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 proposal pdf content")}
	tool := NewBuildDocumentTool(renderer)
	tool.Publish = func(ctx context.Context, in ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
		if len(pdf) == 0 || title != "黄总私宅" || in.Claim.Run.UserID != 41 {
			t.Fatalf("publish got wrong inputs: pdf=%d title=%s user=%d", len(pdf), title, in.Claim.Run.UserID)
		}
		return &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("a", 32), VersionNo: 1, Title: title}, nil
	}
	tasks := &taskStateFake{state: proposalTestState()}
	// This unit covers registration. Image handoff has a real-renderer test.
	tasks.state.Plan = nil
	args := json.RawMessage(`{"title":"黄总私宅","subtitle":null,"date":null}`)
	out, err := tool.Advance(context.Background(), buildDocInv(t, args, tasks))
	if err != nil || out.Status != "completed" || !json.Valid(out.Output) || renderer.calls != 1 {
		t.Fatalf("advance: %+v err=%v calls=%d", out, err, renderer.calls)
	}
	var result struct {
		DocumentNo string `json:"document_no"`
		VersionNo  uint32 `json:"version_no"`
	}
	if err := json.Unmarshal(out.Output, &result); err != nil || result.VersionNo != 1 || result.DocumentNo == "" {
		t.Fatalf("output: %s %v", out.Output, err)
	}
}

func TestBuildDocumentReusesPublishedRunBeforeRendering(t *testing.T) {
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 should-not-render")}
	tool := NewBuildDocumentTool(renderer)
	tool.FindPublished = func(context.Context, int64, int64, int64) (*model.AgentDocument, error) {
		return &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("a", 32), VersionNo: 3, Title: "已发布方案"}, nil
	}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("published run must not render or publish again")
		return nil, nil
	}
	out, err := tool.Advance(context.Background(), buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), &taskStateFake{}))
	if err != nil || out.Status != "completed" || renderer.calls != 0 || !bytes.Contains(out.Output, []byte(`"version_no":3`)) {
		t.Fatalf("published replay rendered or changed receipt: %+v %v calls=%d", out, err, renderer.calls)
	}
}

func TestBuildDocumentFormalPublicationLostReplyReadsDurableReceipt(t *testing.T) {
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 proposal")}
	tool := NewBuildDocumentTool(renderer)
	state := proposalTestState()
	state.Plan = nil
	issued := &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("c", 32), VersionNo: 4, Title: "方案"}
	finds, publishes := 0, 0
	tool.FindPublished = func(_ context.Context, userID, conversationID, runID int64) (*model.AgentDocument, error) {
		finds++
		if userID != 41 || conversationID != 50 || runID != 9 {
			t.Fatalf("wrong publication identity: %d/%d/%d", userID, conversationID, runID)
		}
		if finds == 1 {
			return nil, model.ErrAgentDocumentNotFound
		}
		return issued, nil
	}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		publishes++
		return nil, errors.New("lost commit reply")
	}
	out, err := tool.Advance(context.Background(), buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), &taskStateFake{state: state}))
	if err != nil || out.Status != "completed" || publishes != 1 || finds != 2 || !bytes.Contains(out.Output, []byte(issued.DocumentNo)) {
		t.Fatalf("lost reply was not recovered: out=%+v err=%v publishes=%d finds=%d", out, err, publishes, finds)
	}
}

func TestBuildDocumentFormalLostReplyWithoutReceiptNeverReportsSuccess(t *testing.T) {
	tool := NewBuildDocumentTool(&proposalRenderFake{pdf: []byte("%PDF-1.4 proposal")})
	state := proposalTestState()
	state.Plan = nil
	finds := 0
	tool.FindPublished = func(context.Context, int64, int64, int64) (*model.AgentDocument, error) {
		finds++
		return nil, model.ErrAgentDocumentNotFound
	}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		return nil, errors.New("lost commit reply")
	}
	out, err := tool.Advance(context.Background(), buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), &taskStateFake{state: state}))
	if err != nil || out.Status != "failed" || out.ErrorCode != "document_unavailable" || finds != 2 {
		t.Fatalf("missing receipt accepted: out=%+v err=%v finds=%d", out, err, finds)
	}
}

func TestBuildDocumentLegacySelectedImageNeedsReadableAsset(t *testing.T) {
	state := proposalTestState()
	state.Goal = nil
	tool := NewBuildDocumentTool(&proposalRenderFake{pdf: []byte("%PDF-1.4 proposal")})
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("selected image was silently omitted")
		return nil, nil
	}
	out, err := tool.Advance(context.Background(), buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), &taskStateFake{state: state}))
	if err != nil || out.Status != "failed" || out.ErrorCode != "document_unavailable" {
		t.Fatalf("missing legacy image accepted: out=%+v err=%v", out, err)
	}
}

func TestBuildDocumentToolFailureDoesNotPublish(t *testing.T) {
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 proposal"), err: errors.New("renderer down")}
	tool := NewBuildDocumentTool(renderer)
	published := false
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		published = true
		return nil, nil
	}
	tasks := &taskStateFake{state: proposalTestState()}
	tasks.state.Plan = nil
	args := json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`)
	out, err := tool.Advance(context.Background(), buildDocInv(t, args, tasks))
	if err != nil || out.Status != "failed" || out.ErrorCode != "document_unavailable" || published || renderer.calls != 1 {
		t.Fatalf("renderer failure published: %+v %v published=%v", out, err, published)
	}
}

// TestProposalSnapshotRoundTrip verifies the snapshot can be handed to the
// Python renderer without private object keys.
func TestProposalSnapshotRoundTrip(t *testing.T) {
	snap := proposalSnapshot{Title: "方案", Sections: []proposalSection{{Kind: "design_note", Title: "说明", Content: "正文"}},
		Pages: []proposalPage{{Title: "一层"}}, Assets: map[string]map[string]string{"plan1": {"path": filepath.Join(os.TempDir(), "plan.png")}}}
	raw, _ := json.Marshal(snap)
	var parsed proposalSnapshot
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Sections) != 1 || parsed.Assets["plan1"]["path"] == "" || bytes.Contains(raw, []byte(`"draft"`)) {
		t.Fatalf("snapshot round trip: %s", raw)
	}
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type proposalWriterFake struct {
	objects map[string][]byte
}

func (f *proposalWriterFake) Put(_ context.Context, key, mime string, data []byte) error {
	if f.objects == nil {
		f.objects = map[string][]byte{}
	}
	f.objects[key] = append([]byte(nil), data...)
	return nil
}

type proposalDocStoreFake struct {
	input model.AgentDocumentInput
	doc   *model.AgentDocument
}

func (f *proposalDocStoreFake) Ensure(_ context.Context, in model.AgentDocumentInput) (*model.AgentDocument, error) {
	f.input = in
	f.doc = &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("a", 32), VersionNo: 1, Title: in.Title}
	return f.doc, nil
}

func TestProposalPublisherStoresAndRegistersDocument(t *testing.T) {
	writer := &proposalWriterFake{}
	docs := &proposalDocStoreFake{}
	pub := &ProposalPublisher{Objects: writer, Documents: docs}
	pdf := []byte("%PDF-1.4 proposal content")
	in := buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), &taskStateFake{})
	doc, err := pub.Publish(context.Background(), in, pdf, "黄总私宅")
	if err != nil || doc == nil || doc.VersionNo != 1 {
		t.Fatalf("publish: %+v %v", doc, err)
	}
	if len(writer.objects) != 2 || docs.input.PDF.ObjectKey == "" || docs.input.Cover.ObjectKey == "" || docs.input.LeaseOwner != "lease" {
		t.Fatalf("stored objects/registered input: %+v %+v", writer.objects, docs.input)
	}
	if !strings.HasPrefix(docs.input.PDF.ObjectKey, "agent/documents/41/50/9/") || !strings.HasSuffix(docs.input.PDF.ObjectKey, ".pdf") {
		t.Fatalf("pdf key not server-derived: %s", docs.input.PDF.ObjectKey)
	}
	if _, ok := writer.objects[docs.input.PDF.ObjectKey]; !ok || hashOf(pdf) != docs.input.PDF.SHA256 {
		t.Fatalf("pdf bytes/hash mismatched: %s %s", docs.input.PDF.ObjectKey, docs.input.PDF.SHA256)
	}
}

func TestProposalPublisherRefusesBadInputBeforeWriting(t *testing.T) {
	writer := &proposalWriterFake{}
	pub := &ProposalPublisher{Objects: writer, Documents: &proposalDocStoreFake{}}
	in := buildDocInv(t, nil, &taskStateFake{})
	if _, err := pub.Publish(context.Background(), in, nil, "方案"); err == nil {
		t.Fatal("empty PDF accepted")
	}
	if len(writer.objects) != 0 {
		t.Fatalf("empty PDF wrote %d objects", len(writer.objects))
	}
	in.Claim.Run.UserID = 0
	if _, err := pub.Publish(context.Background(), in, []byte("%PDF-1.4"), "方案"); err == nil {
		t.Fatal("unowned run accepted")
	}
}

func TestBuildDocumentKeepsRoomIdentityOutOfPrintedTitle(t *testing.T) {
	state := proposalTestState()
	state.Document = json.RawMessage(`{"sections":[{"kind":"room_note","title":"D1P1R1 一层·接待区","target_id":"D1P1R1","content":"A"},{"kind":"room_note","title":"D1P1R2 主题","target_id":"D1P1R1","content":"B"}]}`)
	snap, err := NewBuildDocumentTool(nil).buildSnapshot(state, "方案", nil)
	if err != nil || len(snap.Sections) != 2 || snap.Sections[0].Title != "一层·接待区" || snap.Sections[0].TargetID != "D1P1R1" || snap.Sections[1].Title != "D1P1R2 主题" {
		t.Fatalf("room identity or user heading lost: %+v, %v", snap.Sections, err)
	}
}

func TestBuildDocumentReplayBindsPurposeAndOriginal(t *testing.T) {
	args := json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`)
	original := "doc_" + strings.Repeat("a", 32)
	other := "doc_" + strings.Repeat("d", 32)
	for _, tc := range []struct {
		req, stored, title string
		draft              int64
	}{
		{original, other, "方案", 0}, {original, "", "方案", 0}, {"", original, "方案", 0}, {"", "", "方案（草稿）", 0}, {"", "", "方案", 1},
	} {
		renderer := &proposalRenderFake{}
		tool := NewBuildDocumentTool(renderer)
		tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
			t.Fatal("conflicting run published")
			return nil, nil
		}
		tool.FindPublished = func(context.Context, int64, int64, int64) (*model.AgentDocument, error) {
			return &model.AgentDocument{UserID: 41, ConversationID: 50, RunID: 9, VersionNo: 2, DocumentNo: "doc_" + strings.Repeat("f", 32), ParentDocumentNo: tc.stored, Title: tc.title}, nil
		}
		in := buildDocInv(t, args, &taskStateFake{})
		in.SpatialParent, in.DraftGoalVersion = tc.req, tc.draft
		if out, e := tool.Advance(context.Background(), in); e != nil || out.Status != "failed" || renderer.calls != 0 {
			t.Errorf("reused wrong receipt %+v: %s", tc, out.Status)
		}
	}
}

func TestBookletRechecksSelectedSourceAndRoomAfterFreeze(t *testing.T) {
	f := newSpatialVisionFixture(t)
	state := f.in.Tasks.(*taskStateFake).state
	g := f.goal
	if pending, e := g.bookletSourceReview(state); e != nil || !pending {
		t.Fatal("unmeasured scan treated as verified", pending, e)
	}
	var plan struct {
		Sources []readDocumentSource `json:"sources"`
		Pages   []designPage         `json:"pages"`
	}
	if e := json.Unmarshal(state.Plan, &plan); e != nil {
		t.Fatal(e)
	}
	entry := &plan.Sources[0].Pages[0]
	entry.DimensionChains = 4
	state.Plan = mustJSON(t, plan)
	if pending, e := g.bookletSourceReview(state); e != nil || pending {
		t.Fatal("valid plan refused", pending, e)
	}
	entry.DimensionConflict = true
	state.Plan = mustJSON(t, plan)
	if _, e := g.bookletSourceReview(state); e == nil {
		t.Fatal("post-approval dimension conflict ignored")
	}
	entry.DimensionConflict = false
	state.Plan = mustJSON(t, plan)
	g.Items[1].RoomBox.X++
	if _, e := g.bookletSourceReview(state); e == nil {
		t.Fatal("different room accepted")
	}
	g.PlanRevision, g.Items[1].Revision = 1, 1
	g.Items[1].InputHash = reviewedRoomHash(g.Items[1], entry.Reference)
	if _, e := g.bookletSourceReview(state); e != nil {
		t.Fatal("owner correction refused", e)
	}
	g.Items[1].InputHash = "stale"
	if _, e := g.bookletSourceReview(state); e == nil {
		t.Fatal("stale owner edit accepted")
	}
}
