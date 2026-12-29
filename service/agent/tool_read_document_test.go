package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"service/component"
	"service/model"
)

type readDocumentFake struct {
	pages   []component.PDFPageSize
	sizes   error
	render  map[int][]byte
	renderN int
	text    map[int][]component.PDFTextSpan
	textN   int
	pdf     []byte
}

// readDocumentFailOnceTasks simulates a process loss after page images reached
// private storage but before the task checkpoint was committed.
type readDocumentFailOnceTasks struct {
	*taskStateFake
	failUpdates int
}

func (f *readDocumentFailOnceTasks) Update(ctx context.Context, claim model.AgentTaskUpdate, mutate func(*model.AgentTaskState) error) (*model.AgentTaskState, error) {
	if f.failUpdates > 0 {
		f.failUpdates--
		return nil, errors.New("fixture checkpoint unavailable")
	}
	return f.taskStateFake.Update(ctx, claim, mutate)
}

func (f *readDocumentFake) PageSizes(_ context.Context, pdf []byte) ([]component.PDFPageSize, error) {
	f.pdf = append([]byte(nil), pdf...)
	return f.pages, f.sizes
}

func (f *readDocumentFake) RenderPage(_ context.Context, _ []byte, page int, _ component.PDFPageSize, _ int) ([]byte, int, int, error) {
	f.renderN++
	return f.render[page], 1024, 828, nil
}

func (f *readDocumentFake) TextLayer(_ context.Context, _ []byte, page int) ([]component.PDFTextSpan, error) {
	f.textN++
	return f.text[page], nil
}

func readDocumentArgs(t *testing.T, attachment, pages string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"attachment_id": attachment, "pages": json.RawMessage(pages), "page_from": nil, "page_to": nil})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// readDocumentRangeArgs uses the page_from/page_to form.
func readDocumentRangeArgs(t *testing.T, attachment, from, to string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"attachment_id": attachment, "pages": nil, "page_from": json.RawMessage(from), "page_to": json.RawMessage(to)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func readDocumentInvocation(raw json.RawMessage) ToolInvocation {
	return ToolInvocation{Call: ToolCall{Name: "read_document", CallID: "call_1", Arguments: raw},
		AttachmentIDs: []string{"att_11111111111111111111111111111111"}}
}

func TestReadDocumentDefinitionAndArguments(t *testing.T) {
	tool := NewReadDocumentTool(&readDocumentFake{})
	defs := tool.Definitions()
	if len(defs) != 1 || defs[0].Name != "read_document" {
		t.Fatalf("definition: %+v", defs)
	}
	const id = "att_11111111111111111111111111111111"
	for name, tc := range map[string]struct {
		args  json.RawMessage
		valid bool
	}{
		"one_page":         {readDocumentArgs(t, id, "[1]"), true},
		"two_pages":        {readDocumentArgs(t, id, "[2,1]"), true},
		"whole_range":      {readDocumentRangeArgs(t, id, "1", "5"), true},
		"range_over_pages": {readDocumentRangeArgs(t, id, "1", "20"), false},
		"empty":            {readDocumentArgs(t, id, "[]"), true}, // empty means every page
		"all_null":         {json.RawMessage(`{"attachment_id":"` + id + `","pages":null,"page_from":null,"page_to":null}`), true},
		"not_pdf":          {readDocumentArgs(t, "att_22222222222222222222222222222222", "[1]"), false},
		"foreign_id":       {readDocumentArgs(t, "att_33333333333333333333333333333333", "[1]"), false},
		"bad_number":       {readDocumentRangeArgs(t, id, "0", "2"), false},
		"too_many":         {readDocumentArgs(t, id, "[1,2,3,4,5,6,7,8,9,10,11]"), false},
		"duplicate":        {readDocumentArgs(t, id, "[1,1]"), false},
		"extra_field":      {json.RawMessage(`{"attachment_id":"` + id + `","pages":[1],"page_from":null,"page_to":null,"prompt":"hi"}`), false},
	} {
		_, err := tool.parse(readDocumentInvocation(tc.args), 5)
		if tc.valid && err != nil || !tc.valid && !errors.Is(err, ErrToolResultInvalid) && !errors.Is(err, ErrImageToolInvalid) && err == nil {
			t.Fatalf("%s: valid=%v err=%v", name, tc.valid, err)
		}
	}
}

func TestReadDocumentToolStoresPagesAndTextOnly(t *testing.T) {
	const id = "att_11111111111111111111111111111111"
	pages := []byte("%PDF-1.4 fixture")
	pageOne := thumbnailTestImage(t, 64, 48, "png")
	pageTwo := thumbnailTestImage(t, 48, 64, "png")
	fake := &readDocumentFake{pages: []component.PDFPageSize{{Width: 5649, Height: 4572}, {Width: 5936, Height: 4572}, {Width: 5936, Height: 4572}},
		render: map[int][]byte{1: pageOne, 2: pageTwo},
		text:   map[int][]component.PDFTextSpan{1: {{Text: "一层平面图", X0: 2801, Y0: 389, X1: 3003, Y1: 389, Size: 81.0588}}}}
	assets := newInternalAssetsFake()
	tool := NewReadDocumentTool(fake)
	tool.PDF = func(context.Context, int64, string) (AttachmentInput, error) {
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: id, FileName: "黄总私宅1121.pdf", MIMEType: "application/pdf", FileKind: "pdf", Status: "ready", FileSize: int64(len(pages))}, Data: pages}, nil
	}
	tool.Assets = assets
	inv := readDocumentInvocation(readDocumentArgs(t, id, "[1,2]"))
	inv.Claim.Run = model.AgentRun{ID: 9, UserID: 41, ConversationID: 50}
	out, err := tool.Advance(context.Background(), inv)
	if err != nil || out.Status != "completed" || !json.Valid(out.Output) {
		t.Fatalf("advance: %+v %v", out, err)
	}
	if len(out.Images) != 2 || fake.renderN != 2 || fake.textN != 2 {
		t.Fatalf("images=%d renders=%d text=%d", len(out.Images), fake.renderN, fake.textN)
	}
	// The output carries small page thumbnails, never the raw rendered pages.
	var result struct {
		Pages []struct {
			Page      int                    `json:"page"`
			Width     int                    `json:"width"`
			Height    int                    `json:"height"`
			Spans     int                    `json:"text_spans"`
			Layer     []readDocumentTextSpan `json:"text_layer"`
			Reference struct {
				ObjectKey string `json:"object_key"`
				SHA256    string `json:"sha256"`
			} `json:"reference"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(out.Output, &result); err != nil || len(result.Pages) != 2 || result.Pages[0].Page != 1 || result.Pages[0].Spans != 1 || result.Pages[1].Page != 2 {
		t.Fatalf("output: %s %v", out.Output, err)
	}
	if result.Pages[0].Width != 1024 || len(result.Pages[0].Layer) != 1 || result.Pages[0].Layer[0].CX != 51.4 || result.Pages[0].Layer[0].CY != 7.9 {
		t.Fatalf("page point labels misplaced on pixel preview: %+v", result.Pages[0])
	}
	if strings.Contains(string(out.Output), "data:image") {
		t.Fatalf("page data leaked into the tool output: %s", out.Output)
	}
	if result.Pages[0].Reference.ObjectKey == "" || result.Pages[0].Reference.SHA256 == "" {
		t.Fatalf("page reference missing so the model cannot pass it on: %s", out.Output)
	}
	for i, ref := range out.Images {
		if stored, err := assets.GetOwned(context.Background(), 41, 50, ref); err != nil || len(stored) == 0 {
			t.Fatalf("page %d not stored: %v", i+1, err)
		}
	}
	if len(fake.pdf) != len(pages) || string(fake.pdf) != string(pages) {
		t.Fatal("the renderer did not receive the original PDF")
	}
}

func TestReadDocumentToolMergesBatchesForOnePDFAndKeepsOtherPDFPagesSeparate(t *testing.T) {
	const first = "att_11111111111111111111111111111111"
	const second = "att_22222222222222222222222222222222"
	pdf := []byte("%PDF-1.4 fixture")
	fake := &readDocumentFake{pages: []component.PDFPageSize{{Width: 100, Height: 100}, {Width: 100, Height: 100}},
		render: map[int][]byte{1: thumbnailTestImage(t, 24, 24, "png"), 2: thumbnailTestImage(t, 32, 24, "png")}, text: map[int][]component.PDFTextSpan{}}
	assets := newInternalAssetsFake()
	state := &taskStateFake{}
	tool := NewReadDocumentTool(fake)
	tool.PDF = func(_ context.Context, _ int64, id string) (AttachmentInput, error) {
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: id, MIMEType: "application/pdf", FileKind: "pdf", Status: "ready", FileSize: int64(len(pdf))}, Data: pdf}, nil
	}
	tool.Assets = assets
	run := model.AgentRun{ID: 9, UserID: 41, ConversationID: 50}
	call := func(id string, page int) {
		inv := readDocumentInvocation(readDocumentArgs(t, id, "["+strconv.Itoa(page)+"]"))
		inv.AttachmentIDs = []string{first, second}
		inv.Claim.Run, inv.Tasks = run, state
		inv.TaskClaim = model.AgentTaskUpdate{RunID: run.ID, UserID: run.UserID, ConversationID: run.ConversationID}
		out, err := tool.Advance(context.Background(), inv)
		if err != nil || out.Status != "completed" {
			t.Fatalf("read %s/%d: %+v %v", id, page, out, err)
		}
	}
	call(first, 1)
	call(first, 2)
	call(second, 1)
	var plan struct {
		Sources []readDocumentSource `json:"sources"`
	}
	if err := json.Unmarshal(state.state.Plan, &plan); err != nil || len(plan.Sources) != 2 || len(plan.Sources[0].Pages) != 2 || len(plan.Sources[1].Pages) != 1 {
		t.Fatalf("source pages were overwritten or cross-PDF merged: %s %v", state.state.Plan, err)
	}
}

func TestReadDocumentToolRetryAfterCheckpointFailureKeepsPageEvidence(t *testing.T) {
	const id = "att_11111111111111111111111111111111"
	pdf := []byte("%PDF-1.4 fixture")
	fake := &readDocumentFake{pages: []component.PDFPageSize{{Width: 100, Height: 100}, {Width: 100, Height: 100}},
		render: map[int][]byte{1: thumbnailTestImage(t, 24, 24, "png"), 2: thumbnailTestImage(t, 32, 24, "png")}, text: map[int][]component.PDFTextSpan{}}
	tool := NewReadDocumentTool(fake)
	tool.Assets = newInternalAssetsFake()
	tool.PDF = func(context.Context, int64, string) (AttachmentInput, error) {
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: id, MIMEType: "application/pdf", FileKind: "pdf", Status: "ready", FileSize: int64(len(pdf))}, Data: pdf}, nil
	}
	tasks := &readDocumentFailOnceTasks{taskStateFake: &taskStateFake{}, failUpdates: 1}
	run := model.AgentRun{ID: 9, UserID: 41, ConversationID: 50}
	inv := readDocumentInvocation(readDocumentArgs(t, id, "[1,2]"))
	inv.Claim.Run, inv.Tasks = run, tasks
	inv.TaskClaim = model.AgentTaskUpdate{RunID: run.ID, UserID: run.UserID, ConversationID: run.ConversationID}
	if _, err := tool.Advance(context.Background(), inv); err == nil || tasks.state != nil {
		t.Fatalf("uncommitted checkpoint appeared recoverable: err=%v state=%+v", err, tasks.state)
	}
	out, err := tool.Advance(context.Background(), inv)
	if err != nil || out.Status != "completed" {
		t.Fatalf("retry did not recreate page evidence: %+v %v", out, err)
	}
	var plan struct {
		Sources []readDocumentSource `json:"sources"`
	}
	if err := json.Unmarshal(tasks.state.Plan, &plan); err != nil || len(plan.Sources) != 1 || len(plan.Sources[0].Pages) != 2 {
		t.Fatalf("retry lost or mixed page evidence: %s %v", tasks.state.Plan, err)
	}
}

func TestReadDocumentToolFailureIsBusinessWording(t *testing.T) {
	const id = "att_11111111111111111111111111111111"
	pages := []byte("%PDF-1.4 fixture")
	for name, tc := range map[string]struct {
		renderErr error
		assetErr  error
		want      string
	}{
		"unreadable_pdf": {renderErr: component.ErrPDFRenderProcess, want: "pdf_unavailable"},
		"asset_outage":   {assetErr: ErrUnavailable, want: "internal_assets_unavailable"},
	} {
		fake := &readDocumentFake{pages: []component.PDFPageSize{{Width: 500, Height: 500}}, render: map[int][]byte{1: thumbnailTestImage(t, 32, 32, "png")}}
		if tc.renderErr != nil {
			fake.pages, fake.sizes = nil, tc.renderErr
		}
		assets := newInternalAssetsFake()
		if tc.assetErr != nil {
			assets.putFail = true
		}
		tool := NewReadDocumentTool(fake)
		tool.PDF = func(context.Context, int64, string) (AttachmentInput, error) {
			return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: id, MIMEType: "application/pdf", FileKind: "pdf", Status: "ready", FileSize: int64(len(pages))}, Data: pages}, nil
		}
		tool.Assets = assets
		inv := readDocumentInvocation(readDocumentArgs(t, id, "[1]"))
		inv.Claim.Run = model.AgentRun{ID: 9, UserID: 41, ConversationID: 50}
		out, err := tool.Advance(context.Background(), inv)
		if err != nil || out.Status != "failed" || out.ErrorCode != tc.want || out.Output != nil || strings.Contains(out.ErrorMessage, "ghostscript") {
			t.Fatalf("%s: %+v %v", name, out, err)
		}
	}
}

func TestReadDocumentKeepsPlanDetailAndBlocksOnlySelectedConflict(t *testing.T) {
	const id = "att_11111111111111111111111111111111"
	pdf := []byte("%PDF-1.4 fixture")
	raw := thumbnailTestImage(t, 1550, 1100, "png")
	render := &readDocumentFake{pages: []component.PDFPageSize{{Width: 100, Height: 100}, {Width: 100, Height: 100}}, render: map[int][]byte{1: raw, 2: raw}, text: map[int][]component.PDFTextSpan{}}
	for _, n := range []int{1, 2} {
		for _, s := range horizontalDimensionChain(86.4, 89.4, []int{3900, 120, 1960, 120, 5500}, 11600+(n-1)*20) {
			render.text[n] = append(render.text[n], component.PDFTextSpan{Text: s.Text, X0: s.CX, X1: s.CX, Y0: s.CY, Y1: s.CY})
		}
	}
	store := newInternalAssetsFake()
	tool := NewReadDocumentTool(render)
	tool.Assets = store
	tool.PDF = func(context.Context, int64, string) (AttachmentInput, error) {
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: id, MIMEType: "application/pdf", FileKind: "pdf", Status: "ready", FileSize: int64(len(pdf))}, Data: pdf}, nil
	}
	state := &taskStateFake{}
	inv := readDocumentInvocation(readDocumentArgs(t, id, "[1,2]"))
	inv.Claim.Run = model.AgentRun{ID: 9, UserID: 41, ConversationID: 50}
	inv.Tasks = state
	inv.TaskClaim = model.AgentTaskUpdate{RunID: 9, UserID: 41, ConversationID: 50}
	out, err := tool.Advance(context.Background(), inv)
	if err != nil || out.Status != "completed" || len(out.Images) != 2 {
		t.Fatal(out.Status, err)
	}
	var plan struct {
		Sources []readDocumentSource `json:"sources"`
		Pages   []designPage         `json:"pages"`
	}
	if err = json.Unmarshal(state.state.Plan, &plan); err != nil {
		t.Fatal(err)
	}
	preview, err := store.GetOwned(context.Background(), 41, 50, out.Images[0])
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := thumbnailTestSize(t, preview); w != 1024 {
		t.Fatalf("preview width %d", w)
	}
	for _, p := range plan.Sources[0].Pages {
		if p.Reference.SHA256 != hashOf(raw) {
			t.Fatal("original detail lost")
		}
		plan.Pages = append(plan.Pages, designPage{Source: id, Page: p.Page, Reference: p.Reference, FloorName: "二层"})
	}
	state.state.Plan = mustJSON(t, plan)
	intent, _ := floorPDFRequest(t)
	g := designGoal{Sources: []string{id}, Intent: intent, Choices: []string{"D1P2"}}
	pages, why, err := g.designPages(state.state)
	if err != nil || why != "" {
		t.Fatal(why, err)
	}
	if targets, msg := g.selectTargets(pages); len(targets) != 0 || !strings.Contains(msg, "尺寸") {
		t.Fatalf("bad source admitted %d %s", len(targets), msg)
	}
	g.Choices = []string{"D1P1"}
	if targets, msg := g.selectTargets(pages); len(targets) != 1 || msg != "" {
		t.Fatalf("unselected variant blocked %d %s", len(targets), msg)
	}
}
