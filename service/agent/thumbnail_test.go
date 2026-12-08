package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"service/model"
)

func thumbnailTestImage(t *testing.T, width, height int, format string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 0x40, 0xff})
		}
	}
	var buf bytes.Buffer
	var err error
	switch format {
	case "png":
		err = png.Encode(&buf, img)
	case "jpeg":
		err = jpeg.Encode(&buf, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func thumbnailTestSize(t *testing.T, data []byte) (int, int) {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}

func TestAgentThumbnailShrinksLongEdge(t *testing.T) {
	preview, mime, err := thumbnailImage(thumbnailTestImage(t, 2048, 512, "png"), "image/png")
	if width, height := thumbnailTestSize(t, preview); err != nil || width != thumbnailLongEdge || height != thumbnailLongEdge/4 || mime != "image/png" {
		t.Fatalf("wide image not shrunk to the long edge: %dx%d mime=%s err=%v", width, height, mime, err)
	}
	preview, mime, err = thumbnailImage(thumbnailTestImage(t, 600, 1800, "jpeg"), "image/jpeg")
	if width, height := thumbnailTestSize(t, preview); err != nil || width != thumbnailLongEdge/3 || height != thumbnailLongEdge || mime != "image/jpeg" {
		t.Fatalf("tall image not shrunk to the long edge: %dx%d mime=%s err=%v", width, height, mime, err)
	}
	small := thumbnailTestImage(t, 300, 200, "jpeg")
	if preview, mime, err = thumbnailImage(small, "image/jpeg"); err != nil || mime != "image/jpeg" || !bytes.Equal(preview, small) {
		t.Fatal("an image within the bound must be sent unchanged")
	}
	if _, _, err = thumbnailImage([]byte("not an image"), "image/png"); err == nil {
		t.Fatal("undecodable bytes were reported as a thumbnail")
	}
}

// withAttachment gives the fixture one uploaded file and a reader for it.
func withAttachment(t *testing.T, f *processorTestFixture, data []byte, name, mime, kind string) {
	t.Helper()
	digest := sha256.Sum256(data)
	id := "att_" + strings.Repeat("a", 32)
	f.editState(t, func(record *model.AgentRunRecord, state *RunExecutionContext) {
		record.Request.AttachmentIDs = []string{id}
		state.Attachments = []RunAttachmentRef{{ID: id, Name: name, MIMEType: mime, Kind: kind, Size: uint64(len(data)), SHA256: hex.EncodeToString(digest[:])}}
	})
	f.p.files = processorTestFiles(func(context.Context, int64, string) (AttachmentInput, error) {
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: id, FileName: name, MIMEType: mime, FileKind: kind, FileSize: int64(len(data)), Status: "ready"}, Data: data}, nil
	})
}

// imageWidths returns the pixel widths of every image data URL in a request.
func imageWidths(t *testing.T, items []json.RawMessage) []int {
	t.Helper()
	raw, _ := json.Marshal(items)
	var widths []int
	for _, part := range bytes.Split(raw, []byte(`"image_url":"data:image/`))[1:] {
		end := bytes.Index(part, []byte(`"`))
		parts := bytes.SplitN(part[:end], []byte(";base64,"), 2)
		if len(parts) != 2 {
			t.Fatalf("malformed image data URL: %s", part[:end])
		}
		decoded, err := base64.StdEncoding.DecodeString(string(parts[1]))
		if err != nil {
			t.Fatal(err)
		}
		width, _ := thumbnailTestSize(t, decoded)
		widths = append(widths, width)
	}
	return widths
}

func TestAgentRunProcessorSendsImageThumbnailsOnlyInExtendedRuns(t *testing.T) {
	original := thumbnailTestImage(t, 2048, 512, "png")
	var reached []string
	for _, tc := range []struct {
		name    string
		tools   func(*testing.T) ToolRuntime
		wantLen int
		want    []int
	}{
		{"extended_sends_a_preview", func(t *testing.T) ToolRuntime { return llmJSONTestRegistry(t, alwaysFinish(&reached)) }, 2, []int{thumbnailLongEdge}},
		{"legacy_sends_the_original", func(t *testing.T) ToolRuntime { return legacyImageRegistry(t, &reached) }, 1, []int{2048}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProcessorTestFixture(t, tc.tools(t))
			withAttachment(t, f, original, "参考图.png", "image/png", "image")
			var got []int
			var items int
			f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				got, items = imageWidths(t, req.InputItems), len(req.InputItems)
				return processorTestResult(n, "好的"), nil
			}
			f.run(t)
			if record, _, _ := f.repo.snapshot(); record.Run.Status != model.AgentRunStatusCompleted || items != tc.wantLen || len(got) != 1 || got[0] != tc.want[0] {
				t.Fatalf("uploaded image sent at the wrong size: status=%s items=%d widths=%v", record.Run.Status, items, got)
			}
		})
	}
}

// legacyImageRegistry offers only the billed image tool.
func legacyImageRegistry(t *testing.T, reached *[]string) ToolRuntime {
	t.Helper()
	registry := NewToolRegistry()
	if err := registry.Register(registryTestLeaf(responsesTestTool(), reached), ImageToolSpec()); err != nil {
		t.Fatal(err)
	}
	registry.Enable("generate_image")
	return registry
}

func TestAgentRunProcessorLeavesPDFToTheDocumentTool(t *testing.T) {
	var reached []string
	document := registryTestDefinition("read_document", registryTestPlanSchema)
	for _, tc := range []struct {
		name       string
		withReader bool
		inlined    bool
	}{
		{"reader_registered", true, false},
		{"no_reader", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewToolRegistry()
			if err := registry.Register(alwaysFinish(&reached), ToolSpec{Label: "识别平面图"}); err != nil {
				t.Fatal(err)
			}
			if tc.withReader {
				if err := registry.Register(registryTestLeaf(document, &reached), ToolSpec{Label: "拆分文档"}); err != nil {
					t.Fatal(err)
				}
				registry.Enable("generate_image", "analyze_plan", "read_document")
			} else {
				registry.Enable("generate_image", "analyze_plan")
			}
			f := newProcessorTestFixture(t, registry)
			withAttachment(t, f, attachmentTestPDF, "需求.pdf", "application/pdf", "pdf")
			var inlined bool
			f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				raw, _ := json.Marshal(req.InputItems)
				inlined = bytes.Contains(raw, []byte("data:application/pdf;base64,"))
				return processorTestResult(n, "好的"), nil
			}
			f.run(t)
			if record, _, _ := f.repo.snapshot(); record.Run.Status != model.AgentRunStatusCompleted || inlined != tc.inlined {
				t.Fatalf("PDF inlined=%v, want %v: status=%s code=%s", inlined, tc.inlined, record.Run.Status, record.Run.ErrorCode)
			}
		})
	}
}
