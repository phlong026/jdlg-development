package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"service/model"
)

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
