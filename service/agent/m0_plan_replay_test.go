package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"service/component"
	"service/model"
)

func TestAnalyzePlanCleanKeepsNamedRoomsAndReviewsUnlabelledAreas(t *testing.T) {
	// The public bathroom and its neighbouring fragment are real M0 boxes.
	// Narrow overlap between two named bedrooms must not erase either label.
	raw := analyzePlanResult{Spaces: []analyzePlanRoom{
		{Name: "未命名", Category: "bathroom", BBox: analyzePlanBox{49.7, 30.3, 2.8, 6.8}},
		{Name: "公卫", Category: "bathroom", HasLabel: true, BBox: analyzePlanBox{43.9, 24, 8.6, 5.7}},
		{Name: "次卧", Category: "bedroom", HasLabel: true, BBox: analyzePlanBox{1, 1, 20, 20}},
		{Name: "主人房", Category: "bedroom", HasLabel: true, BBox: analyzePlanBox{20.8, 1, 20, 20}},
		{Name: "未命名", Category: "entrance_hall", BBox: analyzePlanBox{39.1, 37.1, 19.2, 9.3}},
		{Name: "未命名", Category: "bathroom", BBox: analyzePlanBox{80, 60, 6, 7}},
	}}
	plan := analyzePlanClean(raw)
	if len(plan.Spaces) != 4 || plan.Spaces[0].Name != "公卫" || plan.Spaces[1].Name != "次卧" || plan.Spaces[2].Name != "主人房" || plan.Spaces[3].Category != "bathroom" {
		t.Errorf("expected labelled rooms and an independent unlabelled bathroom; got %+v", plan.Spaces)
	}
	state := &model.AgentTaskState{}
	if err := mergePlanSection(state, 1, model.AgentInternalObject{}, plan); err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Pages []struct {
			Review []analyzePlanRoom `json:"review_spaces"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(state.Plan, &stored); err != nil || len(stored.Pages) != 1 || len(stored.Pages[0].Review) != 1 || stored.Pages[0].Review[0].Category != "entrance_hall" {
		t.Fatalf("the unlabelled hall needs a user decision before billing: %s (%v)", state.Plan, err)
	}
}

func TestAnalyzePlanCleanAmbiguousBathroomNeedsReview(t *testing.T) {
	rooms := []analyzePlanRoom{
		{Name: "私卫", Category: "bathroom", HasLabel: true, BBox: analyzePlanBox{0, 0, 10, 10}},
		{Name: "私卫", Category: "bathroom", HasLabel: true, BBox: analyzePlanBox{0, 15, 10, 10}},
		{Name: "未命名", Category: "bathroom", BBox: analyzePlanBox{0, 10.25, 4, 4.5}},
	}
	got := analyzePlanClean(analyzePlanResult{Spaces: rooms})
	if !slices.Equal(got.Spaces, rooms[:2]) || !slices.Equal(got.ReviewSpaces, rooms[2:]) {
		t.Fatalf("uncertain fixture was charged or assigned to one of two labelled bathrooms: %+v", got)
	}
}

// This optional replay uses local M0 outputs. No provider credentials, source
// PDF or downloaded images are needed, and none of the archive is committed.
func TestM0ArchiveDesignPlanAndText(t *testing.T) {
	root := os.Getenv("JDLG_M0_OUT")
	if root == "" {
		t.Skip("set JDLG_M0_OUT to the M0 out directory")
	}
	read := func(name string, dest any) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, dest); err != nil {
			t.Fatal(name, err)
		}
	}
	const attachment = "att_11111111111111111111111111111111"
	assets, tasks := newInternalAssetsFake(), &taskStateFake{}
	renderer := &readDocumentFake{render: map[int][]byte{}, text: map[int][]component.PDFTextSpan{}}
	for page, width := range []float64{5649, 5936, 5936, 5936, 5936} {
		number := page + 1
		var spans []component.PDFTextSpan
		read(fmt.Sprintf("t03-text-%d.json", number), &spans)
		renderer.pages = append(renderer.pages, component.PDFPageSize{Width: width, Height: 4572})
		pageRaster, err := os.ReadFile(filepath.Join(root, fmt.Sprintf("t03-p36-%d.png", number)))
		if err != nil {
			t.Fatal(err)
		}
		renderer.render[number] = pageRaster
		renderer.text[number] = spans
	}
	doc := NewReadDocumentTool(renderer)
	doc.PDF = func(context.Context, int64, string) (AttachmentInput, error) {
		data := []byte("%PDF-1.4 fixture")
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: attachment, FileName: "fixture.pdf", MIMEType: "application/pdf", FileKind: "pdf", Status: "ready", FileSize: int64(len(data))}, Data: data}, nil
	}
	inv := readDocumentInvocation(readDocumentArgs(t, attachment, "[1,2,3,4,5]"))
	inv.Claim.Run = model.AgentRun{ID: 9, UserID: 41, ConversationID: 50}
	inv.Assets, inv.Tasks = assets, tasks
	inv.TaskClaim = model.AgentTaskUpdate{RunID: 9, UserID: 41, ConversationID: 50}
	out, err := doc.Advance(context.Background(), inv)
	if err != nil || out.Status != "completed" {
		t.Fatalf("read: %s %v", out.ErrorCode, err)
	}
	var rendered readDocumentOutput
	if err := json.Unmarshal(out.Output, &rendered); err != nil || len(rendered.Pages) != 5 {
		t.Fatalf("decode rendered pages: %v", err)
	}
	expectedSpans := []int{34, 38, 38, 39, 31}
	expectedRooms := []int{6, 7, 7, 7, 3}
	for index, page := range rendered.Pages {
		if n, conflict := checkPlanDimensions(page.Layer); n != 4 || conflict {
			t.Errorf("archived text page %d has %d verified chains, conflict=%v", page.Page, n, conflict)
		}
		if len(page.Layer) != expectedSpans[index] {
			t.Errorf("page %d: %d of %d text spans", page.Page, len(page.Layer), expectedSpans[index])
		}
		if len(page.Layer) == expectedSpans[index] {
			for i, original := range renderer.text[page.Page] {
				x, y := original.Center()
				size := renderer.pages[index]
				want := readDocumentTextSpan{Text: original.Text, CX: round1(100 * x / size.Width), CY: round1(100 * y / size.Height)}
				if page.Layer[i] != want {
					t.Errorf("page %d span %d: got %+v, want %+v", page.Page, i, page.Layer[i], want)
				}
			}
		}
		var response struct {
			Output []struct{ Content []struct{ Type, Text string } }
		}
		read(fmt.Sprintf("t04-p%d.json", page.Page), &response)
		var answer string
		for _, block := range response.Output {
			for _, item := range block.Content {
				if item.Type == "output_text" {
					answer = item.Text
				}
			}
		}
		if answer == "" {
			t.Fatal("missing recognition output", page.Page)
		}
		args, err := json.Marshal(map[string]any{"page": page.Page, "reference": page.Reference, "text_layer": page.Layer})
		if err != nil {
			t.Fatal(err)
		}
		inv.Call = ToolCall{Name: "analyze_plan", CallID: fmt.Sprintf("call_%d", page.Page+1), Arguments: args}
		inv.Model = &planToolFakeModel{answer: answer}
		result, err := NewAnalyzePlanTool().Advance(context.Background(), inv)
		var receipt struct {
			Rooms int `json:"room_count"`
		}
		if err != nil || result.Status != "completed" || json.Unmarshal(result.Output, &receipt) != nil {
			t.Fatalf("recognition page %d: %s %v", page.Page, result.ErrorCode, err)
		}
		if receipt.Rooms != expectedRooms[index] {
			t.Errorf("page %d rooms: got %d, want %d", page.Page, receipt.Rooms, expectedRooms[index])
		}
		t.Logf("page %d: %d text spans, %d rooms", page.Page, len(page.Layer), receipt.Rooms)
	}
	g := designGoal{Sources: []string{attachment}, Intent: model.AgentIntentPlan{Workflow: "design_document", Scope: "all"}}
	pages, note, err := g.designPages(tasks.state)
	if err != nil || note != "" {
		t.Fatalf("saved page selection: %s %v", note, err)
	}
	second := []string{"主人房", "主卫", "衣帽间", "儿童房", "私卫", "书房", "生活阳台"}
	expectedNames := [][]string{
		{"入户大堂", "储物间", "公卫", "厨房", "餐厅", "接待区"},
		second, second,
		{"主人房", "主卫", "私卫", "私卫", "次卧", "小孩房", "生活阳台"},
		{"接待区\\学习区", "洗衣房", "未命名"},
	}
	for i, p := range pages {
		raster, err := assets.GetOwned(context.Background(), inv.Claim.Run.UserID, inv.Claim.Run.ConversationID, p.Reference)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, room := range p.Spaces {
			box := room.BBox
			crop, err := component.CropImagePercent(raster, box.X, box.Y, box.Width, box.Height)
			if err != nil || len(crop) == 0 {
				t.Fatalf("page %d room %s crop failed: %v", p.Page, room.Name, err)
			}
			if room.named() {
				inside := slices.ContainsFunc(rendered.Pages[i].Layer, func(span readDocumentTextSpan) bool {
					return strings.Join(strings.Fields(span.Text), "") == strings.Join(strings.Fields(room.Name), "") &&
						span.CX >= box.X && span.CX <= box.X+box.Width && span.CY >= box.Y && span.CY <= box.Y+box.Height
				})
				if !inside {
					t.Errorf("page %d: room crop did not include its original label %q", p.Page, room.Name)
				}
			}
			names = append(names, room.Name)
			if !room.named() && (room.Category != "bathroom" || i != 4) {
				t.Errorf("unexpected unlabelled room on page %d: %+v", p.Page, room)
			}
		}
		slices.Sort(names)
		slices.Sort(expectedNames[i])
		if !slices.Equal(names, expectedNames[i]) {
			t.Errorf("page %d names: %v; want %v", p.Page, names, expectedNames[i])
		}
	}
	var stored struct {
		Pages []struct {
			Review []analyzePlanRoom `json:"review_spaces"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(tasks.state.Plan, &stored); err != nil {
		t.Fatal(err)
	}
	for i, p := range stored.Pages {
		if i == 2 {
			if len(p.Review) != 1 || p.Review[0].Category != "entrance_hall" {
				t.Errorf("page 3 optional hall: %+v", p.Review)
			}
		} else if len(p.Review) != 0 {
			t.Errorf("unexpected candidate on page %d: %+v", i+1, p.Review)
		}
	}
	t.Run("original line art", func(t *testing.T) {
		line, err := os.ReadFile(filepath.Join(root, "t02-inputA.jpg"))
		if err != nil {
			t.Fatal(err)
		}
		colors, err := os.ReadFile(filepath.Join(root, "t02-c-direct-preview.jpg"))
		if err != nil {
			t.Fatal(err)
		}
		composite, err := component.ComposeColorPlan(colors, line, 11)
		if err != nil {
			t.Fatal(err)
		}
		before, _, err := image.Decode(bytes.NewReader(line))
		if err != nil {
			t.Fatal(err)
		}
		after, _, err := image.Decode(bytes.NewReader(composite))
		if err != nil {
			t.Fatal(err)
		}
		if before.Bounds() != after.Bounds() {
			t.Fatalf("changed drawing bounds %v -> %v", before.Bounds(), after.Bounds())
		}
		ink, painted := 0, 0
		for y := before.Bounds().Min.Y; y < before.Bounds().Max.Y; y++ {
			for x := before.Bounds().Min.X; x < before.Bounds().Max.X; x++ {
				r, g, b, _ := before.At(x, y).RGBA()
				R, G, B, _ := after.At(x, y).RGBA()
				if max(r, g, b) < 0x2020 {
					ink++
					if R > r || G > g || B > b {
						t.Fatalf("original ink pixel lightened at %d,%d", x, y)
					}
				}
				if min(r, g, b) > 0xf0f0 && max(R, G, B)-min(R, G, B) > 0x1010 {
					painted++
				}
			}
		}
		if ink == 0 || painted == 0 {
			t.Fatal("expected original ink and added color", ink, painted)
		}
		t.Logf("original raster %dx%d: %d dark pixels retained, %d white pixels visibly colored", before.Bounds().Dx(), before.Bounds().Dy(), ink, painted)
	})
	for _, variant := range []string{"D1P2", "D1P3"} {
		if !g.selectionCommand("采用 "+variant, pages) {
			t.Fatal("invalid variant", variant)
		}
		items, note := g.selectTargets(pages)
		if note != "" || len(items) != 27 {
			t.Errorf("%s: got %d deliverables, want 27: %s", variant, len(items), note)
		}
		t.Logf("%s: %d deliverables", variant, len(items))
	}
}
