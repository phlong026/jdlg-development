package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"service/component"
	"service/model"
)

func managedPlanGeometryFixture(t *testing.T, divider int) ([]byte, []byte) {
	t.Helper()
	compose := func(pixel func(int, int) color.RGBA) []byte {
		im := image.NewRGBA(image.Rect(0, 0, 400, 300))
		for y := 0; y < 300; y++ {
			for x := 0; x < 400; x++ {
				im.SetRGBA(x, y, pixel(x, y))
			}
		}
		var out bytes.Buffer
		if err := png.Encode(&out, im); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	source := compose(func(x, y int) color.RGBA {
		if x >= 40 && x <= 360 && (y == 55 || y == 245) || y >= 55 && y <= 245 && (x == 40 || x == 360 || x == divider) || y >= 261 && y <= 272 && x >= 112 && x < 141 && x%3 == 0 {
			return color.RGBA{R: 39, G: 39, B: 39, A: 255}
		}
		return color.RGBA{R: 255, G: 255, B: 255, A: 255}
	})
	candidate := compose(func(x, y int) color.RGBA {
		if x >= 260 && x <= 276 {
			return color.RGBA{A: 255}
		}
		return color.RGBA{R: 214, G: 180, B: 137, A: 255}
	})
	locked, _, err := component.LockPlanGeometry(candidate, source)
	if err != nil {
		t.Fatal(err)
	}
	return source, locked
}

func TestBuildDocumentAdvanceUsesRealPythonRendererWithEmbeddedImage(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	script, err := filepath.Abs("../designproposalpdf/render.py")
	if err != nil {
		t.Fatal(err)
	}
	assetRoot := t.TempDir()
	renderer, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script, AssetRoot: assetRoot, Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	artID := "art_" + strings.Repeat("b", 32)
	tasks := &taskStateFake{state: proposalTestState()}
	goal, _ := json.Marshal(designGoal{Version: 1, Items: []DesignTarget{{ID: "P1", Kind: "color_plan", Label: "一层", ArtifactID: artID}}})
	tasks.state.Goal = goal
	tool := NewBuildDocumentTool(renderer)
	tool.AssetRoot = assetRoot
	tool.VerifyPlanGeometry = true
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{artID: thumbnailTestImage(t, 64, 48, "png")}}
	var pdf []byte
	tool.Publish = func(_ context.Context, _ ToolInvocation, data []byte, _ string) (*model.AgentDocument, error) {
		pdf = append([]byte(nil), data...)
		return &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("a", 32), VersionNo: 1, Title: "方案"}, nil
	}
	out, err := tool.Advance(context.Background(), buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), tasks))
	if err != nil || out.Status != "completed" {
		t.Fatalf("real renderer: %+v %v", out, err)
	}
	// The renderer output must contain an image object, not only a valid text PDF.
	if !bytes.Contains(out.Output, []byte("document_no")) || !bytes.Contains(pdf, []byte("/Subtype /Image")) {
		t.Fatalf("missing document/image result: %s pdf=%d", out.Output, len(pdf))
	}
}

func TestBuildDocumentManagedProposalRequiresAssetReaderAndDirectory(t *testing.T) {
	state := proposalTestState()
	(&designGoal{Version: 1, Items: []DesignTarget{{ID: "D1P1", Kind: "color_plan", Label: "一层", ArtifactID: "art_" + strings.Repeat("b", 32)}}}).store(state)
	for _, missing := range []string{"root", "reader"} {
		t.Run(missing, func(t *testing.T) {
			tool := NewBuildDocumentTool(&proposalRenderFake{pdf: []byte("%PDF")})
			if missing == "reader" {
				tool.AssetRoot = t.TempDir()
			} else {
				tool.Images = &proposalImageReaderFake{}
			}
			tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
				t.Fatal("text-only PDF published for image goal")
				return nil, nil
			}
			out, err := tool.Advance(context.Background(), buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), &taskStateFake{state: state}))
			if err != nil || out.ErrorCode != "document_unavailable" {
				t.Fatalf("out=%+v err=%v", out, err)
			}
		})
	}
}

func TestBuildDocumentAdvanceFailsWhenSelectedImageIsMissing(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	script, _ := filepath.Abs("../designproposalpdf/render.py")
	assetRoot := t.TempDir()
	renderer, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script, AssetRoot: assetRoot, Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	artID := "art_" + strings.Repeat("c", 32)
	tasks := &taskStateFake{state: proposalTestState()}
	goal, _ := json.Marshal(designGoal{Version: 1, Items: []DesignTarget{{ID: "P1", Kind: "color_plan", Label: "一层", ArtifactID: artID}}})
	tasks.state.Goal = goal
	tool := NewBuildDocumentTool(renderer)
	tool.AssetRoot, tool.Images = assetRoot, &proposalImageReaderFake{data: map[string][]byte{}}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("missing image must not publish")
		return nil, nil
	}
	out, err := tool.Advance(context.Background(), buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), tasks))
	if err != nil || out.Status != "failed" || out.ErrorCode != "document_unavailable" {
		t.Fatalf("missing image: %+v %v", out, err)
	}
}

type proposalImageReaderFake struct {
	data map[string][]byte
	err  error
}

func (f *proposalImageReaderFake) Read(ctx context.Context, userID, conversationID int64, artifactID string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.data[artifactID], nil
}

func TestBuildDocumentWritesResultImagesToAssetRoot(t *testing.T) {
	artID := "art_" + strings.Repeat("b", 32)
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 proposal")}
	tool := NewBuildDocumentTool(renderer)
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{artID: thumbnailTestImage(t, 64, 48, "png")}}
	assetRoot := t.TempDir()
	tool.AssetRoot = assetRoot
	state := proposalTestState() // plan.images has one image with artID
	snap, err := tool.buildSnapshot(state, "方案", tool.prepareAssets(context.Background(), state, assetRoot, 41, 50))
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Pages) != 2 || snap.Pages[1].ArtifactID != artID || snap.Pages[1].Image == "" {
		t.Fatalf("image page not linked to an asset: %+v", snap.Pages)
	}
	if _, ok := snap.Assets[snap.Pages[1].Image]; !ok {
		t.Fatalf("asset map missing: %+v", snap.Assets)
	}
	// The file exists under asset root with a safe generated name.
	path := snap.Assets[snap.Pages[1].Image]["path"]
	if !strings.HasPrefix(path, assetRoot) || !filepath.IsAbs(path) || strings.Contains(snap.Pages[1].Image, ".") {
		t.Fatalf("asset path outside root: %s", path)
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("asset file not written: %s %v", path, err)
	}
}

func TestBuildDocumentRoomPagesUseSameFloorColorPlanAcrossDuplicateNames(t *testing.T) {
	ids := []string{
		"art_" + strings.Repeat("1", 32), "art_" + strings.Repeat("2", 32),
		"art_" + strings.Repeat("3", 32), "art_" + strings.Repeat("4", 32),
	}
	box := &analyzePlanBox{X: 3, Y: 7, Width: 21, Height: 18}
	goal := designGoal{Version: 1, Items: []DesignTarget{
		{ID: "D1P1", Kind: "color_plan", Label: "一层彩平", ArtifactID: ids[0]},
		{ID: "D1P1R1", Kind: "room_render", Label: "卧室", ArtifactID: ids[1], RoomBox: box},
		{ID: "D2P1", Kind: "color_plan", Label: "二层彩平", ArtifactID: ids[2]},
		{ID: "D2P1R1", Kind: "room_render", Label: "卧室", ArtifactID: ids[3], RoomBox: box},
	}}
	state := proposalTestState()
	state.Document, _ = json.Marshal(map[string]any{"sections": []any{
		map[string]any{"kind": "design_note", "title": "设计说明", "content": "说明"},
		map[string]any{"kind": "concept", "title": "设计理念", "content": "理念"},
		map[string]any{"kind": "material_table", "title": "材料表", "content": "|材料|位置|"},
		map[string]any{"kind": "room_note", "title": "卧室", "target_id": "D1P1R1", "content": "一层说明"},
		map[string]any{"kind": "room_note", "title": "卧室", "target_id": "D2P1R1", "content": "二层说明"},
	}})
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	filtered, err := filterDesignDocumentState(state)
	if err != nil {
		t.Fatal(err)
	}
	assets := map[string]map[string]string{}
	for _, id := range ids {
		assets["artifact-"+id] = map[string]string{"path": "/tmp/" + id + ".png"}
	}
	snap, err := NewBuildDocumentTool(nil).buildSnapshot(filtered, "方案", assets)
	if err != nil {
		t.Fatal(err)
	}
	rooms := map[string]proposalPage{}
	for _, page := range snap.Pages {
		if page.Purpose == "room_render" {
			rooms[page.TargetID] = page
		}
	}
	if rooms["D1P1R1"].PlanImage != "artifact-"+ids[0] || rooms["D2P1R1"].PlanImage != "artifact-"+ids[2] || rooms["D1P1R1"].RoomBox == nil || rooms["D1P1R1"].RoomBox.X != box.X {
		t.Fatalf("rooms crossed floor plans: %+v", rooms)
	}
}

func TestBuildDocumentSingleRoomUsesOwnedFrozenFloorPlan(t *testing.T) {
	store := newInternalAssetsFake()
	ref, err := store.Put(context.Background(), 41, 50, "image/png", thumbnailTestImage(t, 120, 90, "png"))
	if err != nil {
		t.Fatal(err)
	}
	roomID := "art_" + strings.Repeat("5", 32)
	state := proposalTestState()
	state.Document, _ = json.Marshal(map[string]any{"sections": []any{
		map[string]any{"kind": "design_note", "title": "设计说明", "content": "说明"},
		map[string]any{"kind": "concept", "title": "设计理念", "content": "理念"},
		map[string]any{"kind": "material_table", "title": "材料表", "content": "|材料|位置|"},
		map[string]any{"kind": "room_note", "title": "卧室", "target_id": "D1P1R2", "content": "房间说明"},
	}})
	goal := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document"},
		Items:      []DesignTarget{{ID: "D1P1R2", Kind: "room_render", Label: "一层·卧室", ArtifactID: roomID, RoomBox: &analyzePlanBox{X: 8, Y: 9, Width: 30, Height: 22}}},
		PageAssets: map[string]model.AgentInternalObject{"D1P1": ref}}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	filtered, err := filterDesignDocumentState(state)
	if err != nil {
		t.Fatal(err)
	}
	tool := NewBuildDocumentTool(nil)
	tool.InternalAssets = store
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{roomID: thumbnailTestImage(t, 64, 48, "png")}}
	root := t.TempDir()
	assets, missing, err := tool.prepareDocumentAssets(context.Background(), filtered, root, 41, 50, false)
	if err != nil || len(missing) != 0 {
		t.Fatalf("assets: %v missing=%v", err, missing)
	}
	snap, err := tool.buildSnapshot(filtered, "单房间", assets)
	if err != nil || len(snap.Pages) != 1 || snap.Pages[0].PlanImage != "floor-D1P1" || snap.Pages[0].RoomBox == nil {
		t.Fatalf("frozen floor missing: %+v err=%v", snap.Pages, err)
	}
	if path := snap.Assets["floor-D1P1"]["path"]; !filepath.IsAbs(path) || !strings.HasPrefix(path, root) {
		t.Fatalf("floor asset escaped root: %q", path)
	}
}

func TestBuildDocumentFormalRoomFailsWhenFrozenFloorCannotBeRead(t *testing.T) {
	roomID := "art_" + strings.Repeat("6", 32)
	state := proposalTestState()
	goal := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document"},
		Items:      []DesignTarget{{ID: "D1P1R1", Kind: "room_render", Label: "卧室", ArtifactID: roomID}},
		PageAssets: map[string]model.AgentInternalObject{"D1P1": {ObjectKey: "missing"}}}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	tool := NewBuildDocumentTool(&proposalRenderFake{pdf: []byte("%PDF")})
	tool.AssetRoot, tool.InternalAssets = t.TempDir(), newInternalAssetsFake()
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{roomID: thumbnailTestImage(t, 64, 48, "png")}}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("missing plan published")
		return nil, nil
	}
	out, err := tool.Advance(context.Background(), buildDocInv(t, json.RawMessage(`{"title":"方案","subtitle":null,"date":null}`), &taskStateFake{state: state}))
	if err != nil || out.ErrorCode != "document_unavailable" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestBuildDocumentGeometryGateChecksEveryColorPlanAgainstFrozenSource(t *testing.T) {
	sourceOne, resultOne := managedPlanGeometryFixture(t, 175)
	sourceTwo, resultTwo := managedPlanGeometryFixture(t, 210)
	store := newInternalAssetsFake()
	refOne, err := store.Put(context.Background(), 41, 50, "image/png", sourceOne)
	if err != nil {
		t.Fatal(err)
	}
	refTwo, err := store.Put(context.Background(), 41, 50, "image/png", sourceTwo)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{"art_" + strings.Repeat("1", 32), "art_" + strings.Repeat("2", 32)}
	state := proposalTestState()
	goal := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Items: []DesignTarget{
		{ID: "D1P1", Kind: "color_plan", ArtifactID: ids[0]},
		{ID: "D2P1", Kind: "color_plan", ArtifactID: ids[1]},
	}, PageAssets: map[string]model.AgentInternalObject{"D1P1": refOne, "D2P1": refTwo}}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	filtered, err := filterDesignDocumentState(state)
	if err != nil {
		t.Fatal(err)
	}
	tool := NewBuildDocumentTool(nil)
	tool.VerifyPlanGeometry, tool.InternalAssets = true, store
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{ids[0]: resultOne, ids[1]: resultTwo}}
	if err := tool.verifyPlanGeometry(context.Background(), filtered, 41, 50); err != nil {
		t.Fatal(err)
	}
	delete(tool.Images.(*proposalImageReaderFake).data, ids[1])
	if err := tool.verifyPlanGeometry(context.Background(), filtered, 41, 50); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing second color plan accepted: %v", err)
	}
}

func TestBuildDocumentGeometryGateRejectsWrongFloorAndPreviewFallback(t *testing.T) {
	source, result := managedPlanGeometryFixture(t, 175)
	wrongSource, _ := managedPlanGeometryFixture(t, 210)
	store := newInternalAssetsFake()
	ref, err := store.Put(context.Background(), 41, 50, "image/png", wrongSource)
	if err != nil {
		t.Fatal(err)
	}
	id := "art_" + strings.Repeat("3", 32)
	state := proposalTestState()
	goal := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Items: []DesignTarget{{ID: "D1P1", Kind: "color_plan", ArtifactID: id}}, PageAssets: map[string]model.AgentInternalObject{"D1P1": ref}}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	filtered, err := filterDesignDocumentState(state)
	if err != nil {
		t.Fatal(err)
	}
	tool := NewBuildDocumentTool(nil)
	tool.VerifyPlanGeometry, tool.InternalAssets = true, store
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{id: result}}
	if err := tool.verifyPlanGeometry(context.Background(), filtered, 41, 50); !errors.Is(err, errPlanGeometryReview) {
		t.Fatalf("wrong floor accepted: %v", err)
	}

	ref, err = store.Put(context.Background(), 41, 50, "image/png", source)
	if err != nil {
		t.Fatal(err)
	}
	goal.PageAssets["D1P1"] = ref
	if err := goal.store(filtered); err != nil {
		t.Fatal(err)
	}
	tool.ImageSource = func(context.Context, int64, int64, string) ([]byte, error) { return result, nil }
	if err := tool.verifyPlanGeometry(context.Background(), filtered, 41, 50); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("production preview used as raw: %v", err)
	}
	tool.RawImageSource = func(context.Context, int64, int64, string) ([]byte, error) { return result, nil }
	if err := tool.verifyPlanGeometry(context.Background(), filtered, 41, 50); err != nil {
		t.Fatalf("owned raw rejected: %v", err)
	}
}

func TestBuildDocumentGeometryGateIsServerOnlyAndIgnoresRoomRenders(t *testing.T) {
	state := proposalTestState()
	state.Plan, _ = json.Marshal(map[string]any{"images": []any{map[string]any{"artifact_id": "art_" + strings.Repeat("4", 32), "purpose": "room_render", "target_id": "D1P1R1", "page_key": "D1P1"}}})
	tool := NewBuildDocumentTool(nil)
	if err := tool.verifyPlanGeometry(context.Background(), state, 41, 50); err != nil {
		t.Fatalf("disabled gate changed ordinary document: %v", err)
	}
	tool.VerifyPlanGeometry = true
	if err := tool.verifyPlanGeometry(context.Background(), state, 41, 50); err != nil {
		t.Fatalf("room-only document was forced through color-plan gate: %v", err)
	}
}

func TestBuildDocumentDraftRejectsHistoricalUnlockedColorPlanWithoutReplacingDocument(t *testing.T) {
	source, _ := managedPlanGeometryFixture(t, 175)
	store := newInternalAssetsFake()
	ref, err := store.Put(context.Background(), 41, 50, "image/png", source)
	if err != nil {
		t.Fatal(err)
	}
	id := "art_" + strings.Repeat("5", 32)
	state := proposalTestState()
	oldDocument := "doc_" + strings.Repeat("e", 32)
	goal := designGoal{Version: 9, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Document: oldDocument,
		Items:      []DesignTarget{{ID: "D1P1", Kind: "color_plan", Label: "一层彩平", ArtifactID: id}},
		PageAssets: map[string]model.AgentInternalObject{"D1P1": ref}}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	bad := thumbnailTestImage(t, 400, 300, "png")
	renderer := &proposalRenderFake{pdf: []byte("%PDF")}
	tool := NewBuildDocumentTool(renderer)
	tool.AssetRoot, tool.InternalAssets, tool.VerifyPlanGeometry = t.TempDir(), store, true
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{id: bad}}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("unlocked historical plan published")
		return nil, nil
	}
	in := buildDocInv(t, json.RawMessage(`{"title":"住宅","subtitle":null,"date":null}`), &taskStateFake{state: state})
	in.DraftGoalVersion = goal.Version
	out, err := tool.Advance(context.Background(), in)
	if err != nil || out.ErrorCode != "document_unavailable" || !strings.Contains(out.ErrorMessage, "需重绘后再出册") || renderer.calls != 0 {
		t.Fatalf("historical draft gate: %+v err=%v renders=%d", out, err, renderer.calls)
	}
	after, err := loadDesignGoal(state)
	if err != nil || after.Document != oldDocument {
		t.Fatalf("old document overwritten: document=%q err=%v", after.Document, err)
	}
}

func TestBuildDocumentOmitsInvalidRoomBoxButKeepsPlan(t *testing.T) {
	state := proposalTestState()
	state.Plan, _ = json.Marshal(map[string]any{"images": []any{
		map[string]any{"artifact_id": "art_" + strings.Repeat("7", 32), "purpose": "color_plan", "target_id": "D1P1", "page_key": "D1P1"},
		map[string]any{"artifact_id": "art_" + strings.Repeat("8", 32), "purpose": "room_render", "target_id": "D1P1R1", "page_key": "D1P1", "room_box": map[string]any{"x": -1, "y": 0, "width": 20, "height": 20}},
	}})
	assets := map[string]map[string]string{
		"artifact-art_" + strings.Repeat("7", 32): {"path": "/tmp/plan.png"},
		"artifact-art_" + strings.Repeat("8", 32): {"path": "/tmp/room.png"},
	}
	snap, err := NewBuildDocumentTool(nil).buildSnapshot(state, "方案", assets)
	if err != nil || snap.Pages[1].PlanImage == "" || snap.Pages[1].RoomBox != nil {
		t.Fatalf("invalid box leaked: %+v err=%v", snap.Pages[1], err)
	}
}

func TestBuildDocumentRejectsConflictingSourceForSamePageKey(t *testing.T) {
	state := proposalTestState()
	state.Plan, _ = json.Marshal(map[string]any{"images": []any{
		map[string]any{"artifact_id": "art_" + strings.Repeat("a", 32), "purpose": "color_plan", "target_id": "D1P1", "page_key": "D1P1", "source": "att-a", "page": 1},
		map[string]any{"artifact_id": "art_" + strings.Repeat("b", 32), "purpose": "room_render", "target_id": "D1P1R1", "page_key": "D1P1", "source": "att-b", "page": 1},
	}})
	tool := NewBuildDocumentTool(nil)
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{
		"art_" + strings.Repeat("a", 32): thumbnailTestImage(t, 30, 20, "png"),
		"art_" + strings.Repeat("b", 32): thumbnailTestImage(t, 30, 20, "png"),
	}}
	_, _, err := tool.prepareDocumentAssets(context.Background(), state, t.TempDir(), 41, 50, false)
	if !errors.Is(err, ErrToolResultInvalid) {
		t.Fatalf("conflicting source accepted: %v", err)
	}
}

func TestBuildDocumentToleratesMissingImageWithoutFailing(t *testing.T) {
	tool := NewBuildDocumentTool(&proposalRenderFake{pdf: []byte("%PDF-1.4")})
	tool.Images = &proposalImageReaderFake{err: context.DeadlineExceeded}
	tool.AssetRoot = t.TempDir()
	state := proposalTestState()
	assets := tool.prepareAssets(context.Background(), state, tool.AssetRoot, 41, 50)
	snap, err := tool.buildSnapshot(state, "方案", assets)
	if err != nil || len(snap.Pages) != 2 || len(snap.Assets) != 0 {
		t.Fatalf("missing image should not break the document: %+v %v", snap, err)
	}
}

func TestBuildDocumentWithoutAssetRootSkipsImages(t *testing.T) {
	tool := NewBuildDocumentTool(&proposalRenderFake{pdf: []byte("%PDF-1.4")})
	tool.Images = &proposalImageReaderFake{data: map[string][]byte{"art_" + strings.Repeat("b", 32): []byte("png")}}
	state := proposalTestState()
	if assets := tool.prepareAssets(context.Background(), state, "", 41, 50); len(assets) != 0 {
		t.Fatalf("assets written without a root: %+v", assets)
	}
}

var _ = model.AgentTaskState{}

func TestBuildDocumentAdvanceLegacyGeometryCompatibility(t *testing.T) {
	id := "art_" + strings.Repeat("b", 32)
	for _, tc := range []struct {
		name   string
		legacy bool
	}{
		{"ordinary", true}, {"unmanaged", true}, {"comparison", false}, {"revision", false}, {"frozen_page", false},
		{"frozen_hash", false}, {"source", false}, {"source_in_plan", false}, {"reference_in_plan", false},
		{"source_in_image", false}, {"book", false}, {"draft", false}, {"new_run", false},
		{"frozen_execution", false}, {"frozen_target", false}, {"intent_attachment", false}, {"intent_source", false},
		{"published_revision", false}, {"spatial_review", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := proposalTestState()
			g := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Items: []DesignTarget{{ID: "P1", Kind: "color_plan", Label: "一层", ArtifactID: id}}}
			switch tc.name {
			case "comparison":
				g.Intent.Workflow, g.Intent.ExpectedOutput = "floorplan_color", "pdf"
			case "revision":
				g.PlanRevision = 1
			case "frozen_page":
				g.PageAssets = map[string]model.AgentInternalObject{"P1": {SHA256: strings.Repeat("a", 64)}}
			case "frozen_hash":
				g.Items[0].InputHash = "frozen"
			case "source":
				g.Items[0].Source = "att_" + strings.Repeat("a", 32)
			case "source_in_plan":
				state.Plan = []byte(`{"sources":[{"attachment_id":"att_source"}]}`)
			case "reference_in_plan":
				state.Plan = []byte(`{"pages":[{"page":1,"reference":{"sha256":"present"}}]}`)
			case "source_in_image":
				state.Plan = []byte(`{"images":[{"source":"att_source"}]}`)
			case "book":
				g.BookHeader = &bookHeader{Document: publishedDesignNo}
			case "new_run":
				g.RoomChecks = true
			case "intent_attachment":
				g.Intent.AttachmentIDs = []string{"att_source"}
			case "intent_source":
				g.Intent.SourceArtifactID = id
			case "published_revision":
				g.ExportedPlans = &planEdition{RunID: 1, Document: publishedDesignNo}
			case "spatial_review":
				g.Spatial = &spatialState{Status: "completed"}
			}
			if tc.name != "unmanaged" {
				if err := g.store(state); err != nil {
					t.Fatal(err)
				}
			}
			renderer := &proposalRenderFake{pdf: []byte("%PDF-test")}
			tool := NewBuildDocumentTool(renderer)
			tool.AssetRoot, tool.VerifyPlanGeometry, tool.InternalAssets = t.TempDir(), true, newInternalAssetsFake()
			tool.ImageSource = func(context.Context, int64, int64, string) ([]byte, error) { return []byte("owned preview"), nil }
			published := false
			tool.Publish = func(_ context.Context, _ ToolInvocation, _ []byte, title string) (*model.AgentDocument, error) {
				published = true
				return &model.AgentDocument{DocumentNo: publishedDesignNo, Title: title, VersionNo: 1}, nil
			}
			in := buildDocInv(t, json.RawMessage(`{"title":"住宅","subtitle":null,"date":null}`), &taskStateFake{state: state})
			switch tc.name {
			case "draft":
				in.DraftGoalVersion = g.Version
			case "frozen_target":
				in.FrozenTarget = &model.AgentIntentRecord{Plan: g.Intent}
			case "frozen_execution":
				in.FrozenExecution = true
			}
			out, err := tool.Advance(context.Background(), in)
			if err != nil || published != tc.legacy || (out.Status == "completed") != tc.legacy || (renderer.calls == 1) != tc.legacy {
				t.Fatalf("published=%v renders=%d result=%+v err=%v", published, renderer.calls, out, err)
			}
		})
	}
}
