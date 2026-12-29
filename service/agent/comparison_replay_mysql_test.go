package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"service/model"
)

// Keep private inputs outside the repository. The two workflows have
// different provider pixels even when they reference the same floor.
func comparisonArchive(t *testing.T, path string) func(string, string) []byte {
	t.Helper()
	if !filepath.IsAbs(path) {
		t.Fatal("absolute comparison archive path required")
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { z.Close() })
	return func(id, label string) []byte {
		t.Helper()
		data, err := fs.ReadFile(&z.Reader, fmt.Sprintf("工作流一-逐层对照/%s-%s.png", id, label))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
}

// Opt in with an external input.pdf directory and the original delivery ZIP.
// Floor labels are replayed. Selection, assembly, rendering and preflight are real.
// This test uses neither a database nor a live model, storage or drawing provider.
func TestComparisonReplayFourFloors(t *testing.T) {
	fixture, archive := os.Getenv("JDLG_REPLAY_FIXTURE"), os.Getenv("JDLG_COMPARISON_ZIP")
	if archive == "" {
		t.Skip("requires the private workflow-one archive")
	}
	if !filepath.IsAbs(fixture) || !filepath.IsAbs(archive) {
		t.Fatal("use absolute paths for the fixture directory and ZIP")
	}
	t.Setenv("PYTHONDONTWRITEBYTECODE", "1")
	t.Setenv("PYTHONOPTIMIZE", "")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	raw, err := os.ReadFile(filepath.Join(fixture, "input.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	split := &replayPlanPages{dir: t.TempDir()}
	if _, err := split.PageSizes(ctx, raw); err != nil {
		t.Fatal(err)
	}
	approved := comparisonArchive(t, archive)
	var original func(string, string) []byte
	if os.Getenv("JDLG_GEOMETRY_REPLAY") == "1" {
		base := os.Getenv("JDLG_GEOMETRY_ORIGINAL_ZIP")
		if base == archive {
			t.Fatal("original provider archive required")
		}
		original = comparisonArchive(t, base)
	}

	plan, request := floorPDFRequest(t)
	intent, err := resolveRunIntent(plan, request)
	if err != nil || intent.Decision != "execute" || !floorComparison(intent.Plan) {
		t.Fatalf("wrong workflow: %v", err)
	}
	g := designGoal{Version: 9, LastRun: 9, Intent: intent.Plan, Sources: plan.AttachmentIDs[:1],
		Choices: []string{"D1P2"}, PageAssets: map[string]model.AgentInternalObject{}}
	assets, images := newInternalAssetsFake(), &proposalImageReaderFake{data: map[string][]byte{}}
	var pages []designPage
	for i, floor := range []string{"一层", "二层", "二层", "三层", "四层"} {
		ref, err := assets.Put(ctx, 41, 50, "image/png", split.render[i+1])
		if err != nil {
			t.Fatal(err)
		}
		page := designPage{Source: g.Sources[0], Page: i + 1, FloorName: floor, Reference: ref}
		pages = append(pages, page)
		g.PageAssets[page.key()] = ref
	}
	items, note := g.selectTargets(pages)
	if note != "" || len(items) != 4 {
		t.Fatalf("expected four floor plans, got %d", len(items))
	}
	for i, page := range []int{1, 2, 4, 5} {
		item := &items[i]
		if item.Page != page || item.Kind != "color_plan" || item.ID != fmt.Sprintf("D1P%d", page) {
			t.Fatalf("wrong source for floor %d", i+1)
		}
		item.ArtifactID = fmt.Sprintf("art_%032x", page)
		data := approved(item.ID, item.Label)
		if original != nil {
			data = replayLockedPlan(t, split.render[page], original(item.ID, item.Label), data)
		}
		images.data[item.ArtifactID] = data
	}
	g.Items = items
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../designproposalpdf/render.py")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	// The booklet fixture's subset fonts omit glyphs used by comparison captions.
	// An explicitly supplied comparison font set must pass the same preflight.
	renderer, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script,
		AssetRoot: root, FontDir: os.Getenv("JDLG_COMPARISON_FONTS")})
	if err != nil {
		t.Fatal(err)
	}
	book := NewBuildDocumentTool(renderer)
	book.VerifyPlanGeometry = os.Getenv("JDLG_GEOMETRY_REPLAY") == "1"
	book.InternalAssets, book.Images, book.AssetRoot = assets, images, root
	var splitPlan json.RawMessage
	if book.VerifyPlanGeometry {
		layers, err := replayPlanDimensions(ctx, raw)
		if err != nil || len(layers) != len(pages) {
			t.Fatal("incomplete source text layer", err)
		}
		source := readDocumentSource{AttachmentID: g.Sources[0], TotalPages: len(pages)}
		for i, p := range pages {
			n, conflict := checkPlanDimensions(layers[i])
			if n != 4 || conflict {
				t.Fatalf("inconsistent dimensions on page %d", i+1)
			}
			source.Pages = append(source.Pages, readDocumentSourcePage{Page: p.Page, Reference: p.Reference, DimensionChains: n, DimensionConflict: conflict})
		}
		splitPlan = mustJSON(t, map[string]any{"sources": []readDocumentSource{source}, "pages": pages})
	}
	var published []byte
	book.Publish = func(_ context.Context, _ ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
		if published != nil {
			t.Fatal("unexpected second publication")
		}
		published = pdf
		return &model.AgentDocument{DocumentNo: fmt.Sprintf("doc_%032x", 1), Title: title, VersionNo: 1}, nil
	}
	build := func(want string) {
		t.Helper()
		state := &model.AgentTaskState{Plan: splitPlan}
		if err := g.store(state); err != nil {
			t.Fatal(err)
		}
		args := json.RawMessage(`{"title":"四层平面图对照","subtitle":null,"date":null}`)
		out, err := book.Advance(ctx, buildDocInv(t, args, &taskStateFake{state: state}))
		if err != nil || out.Status != want {
			t.Fatalf("build: want %s, got %s (%s), %v", want, out.Status, out.ErrorCode, err)
		}
	}
	build("completed")
	// Read back the final PDF independently against the original rasters and ZIP,
	// never against the renderer's own (potentially mispaired) asset manifest.
	check := exec.CommandContext(ctx, python, "-B", "-c", `
import io, sys, zipfile
from pathlib import Path
from pypdf import PdfReader
from reportlab.lib.utils import ImageReader

pdf = PdfReader(io.BytesIO(sys.stdin.buffer.read()), strict=True)
assert len(pdf.pages) == 5
assert [pdf.get_destination_page_number(d) for d in pdf.outline] == list(range(5))
links = [a.get_object()["/Dest"][0] for a in pdf.pages[0]["/Annots"]]
assert links == [p.indirect_reference for p in pdf.pages[1:]]
with zipfile.ZipFile(sys.argv[2]) as z:
    for floor, n, page in zip("一二三四", (1, 2, 4, 5), pdf.pages[1:]):
        draws = []
        def visit(op, args, *_):
            if op == b"Do":
                draws.append(page["/Resources"]["/XObject"][args[0]].get_data())
        text = "".join(page.extract_text(visitor_operand_before=visit).split())
        assert all(word in text for word in (floor+"层", "原始平面图", "彩色平面图"))
        original = ImageReader(str(Path(sys.argv[1]) / f"page-{n}.png"))
        color = ImageReader(io.BytesIO(z.read(f"工作流一-逐层对照/D1P{n}-{floor}层彩平.png")))
        assert draws == [original.getRGBData(), color.getRGBData()], n
`, split.dir, archive)
	check.Stdin = bytes.NewReader(published)
	if msg, err := check.CombinedOutput(); err != nil {
		t.Fatalf("comparison PDF check: %v: %s", err, msg)
	}
	delete(images.data, items[2].ArtifactID)
	build("failed")
	if path := os.Getenv("JDLG_COMPARISON_OUTPUT"); path != "" {
		if !filepath.IsAbs(path) || !book.VerifyPlanGeometry {
			t.Fatal("export requires absolute path and geometry checks")
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := file.Write(published)
		if err = file.Close(); err != nil || writeErr != nil {
			t.Fatalf("export: %v, %v", writeErr, err)
		}
	}
	t.Log("5 pages, 5 bookmarks, 4 links, 4 exact source/color pairs (1,2,4,5), missing color blocked")
}
