package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"service/model"
)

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
	if !strings.HasPrefix(path, assetRoot) || !filepath.IsAbs(path) {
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
