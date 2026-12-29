package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"service/component"
	"service/model"
)

type planExportRenderer struct {
	t     *testing.T
	image []byte
}

func (r *planExportRenderer) Render(_ context.Context, data []byte, _ string) ([]byte, error) {
	var snap proposalSnapshot
	if err := json.Unmarshal(data, &snap); err != nil || !snap.Comparison || len(snap.Pages) != 1 {
		r.t.Fatal("incomplete comparison", err)
	}
	var err error
	r.image, err = os.ReadFile(snap.Assets[snap.Pages[0].Image]["path"])
	if err != nil {
		r.t.Fatal(err)
	}
	return []byte("%PDF fixture"), nil
}

func historicalPlanInvocation(t *testing.T) (*BuildDocumentTool, ToolInvocation, *planExportRenderer, []byte, []byte) {
	ctx := context.Background()
	source, _ := managedPlanGeometryFixture(t, 175)
	_, legacy := managedPlanGeometryFixture(t, 225)
	store := newInternalAssetsFake()
	ref, err := store.Put(ctx, 41, 50, "image/png", source)
	if err != nil {
		t.Fatal(err)
	}
	att := "att_" + strings.Repeat("a", 32)
	id := "art_" + strings.Repeat("5", 32)
	page := designPage{Source: att, Page: 1, FloorName: "一层", Reference: ref}
	plan, err := json.Marshal(map[string]any{"sources": []readDocumentSource{{AttachmentID: att, TotalPages: 1, Pages: []readDocumentSourcePage{{Page: 1, Reference: ref, DimensionChains: 4}}}}, "pages": []designPage{page}})
	if err != nil {
		t.Fatal(err)
	}
	g := designGoal{Version: 3, LastRun: 9, Intent: model.AgentIntentPlan{Workflow: "floorplan_color", ExpectedOutput: "pdf", Scope: "all"}, Sources: []string{att}, PageAssets: map[string]model.AgentInternalObject{"D1P1": ref},
		Items: []DesignTarget{{ID: "D1P1", Source: att, Page: 1, Kind: "color_plan", Label: "一层彩平", ArtifactID: id, RunID: 3}}}
	tasks := &taskStateFake{state: &model.AgentTaskState{Plan: plan}}
	if err := g.store(tasks.state); err != nil {
		t.Fatal(err)
	}
	renderer := &planExportRenderer{t: t}
	tool := NewBuildDocumentTool(renderer)
	tool.VerifyPlanGeometry, tool.AssetRoot, tool.InternalAssets = true, t.TempDir(), store
	tool.ImageSource = func(context.Context, int64, int64, string) ([]byte, error) { return []byte("old preview"), nil }
	tool.RawImageSource = func(context.Context, int64, int64, string) ([]byte, error) { return legacy, nil }
	tool.Publish = func(_ context.Context, _ ToolInvocation, _ []byte, title string) (*model.AgentDocument, error) {
		return &model.AgentDocument{Title: title, RunID: 9, UserID: 41, ConversationID: 50, DocumentNo: "doc_" + strings.Repeat("b", 32), VersionNo: 1}, nil
	}
	in := buildDocInv(t, json.RawMessage(`{"title":"住宅","subtitle":null,"date":null}`), tasks)
	return tool, in, renderer, source, legacy
}

func TestHistoricalPlanRebuildsBeforePublication(t *testing.T) {
	tool, in, renderer, source, legacy := historicalPlanInvocation(t)
	out, err := tool.Advance(context.Background(), in)
	if err != nil || out.Status != "completed" {
		t.Fatalf("legacy plan was not repaired: %+v %v", out, err)
	}
	locked, _, err := component.LockPlanGeometry(legacy, source)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := component.AddWatermark(locked, "")
	if err != nil || !bytes.Equal(preview, renderer.image) || bytes.Equal(locked, renderer.image) {
		t.Fatal("booklet must use a watermarked copy of the repaired raw", err)
	}
}

func TestHistoricalPlanStagingNeverExposesFailedPublication(t *testing.T) {
	ctx := context.Background()
	tool, in, _, _, _ := historicalPlanInvocation(t)
	tasks := in.Tasks.(*taskStateFake)
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		return nil, ErrUnavailable
	}
	out, err := tool.Advance(ctx, in)
	g, _ := loadDesignGoal(tasks.state)
	if err != nil || out.Status != "failed" || g.PendingPlans == nil || g.ExportedPlans != nil || g.Document != "" {
		t.Fatalf("premature publication %+v %v", out, err)
	}
	g.activatePlans(12, "doc_"+strings.Repeat("1", 32))
	if g.ExportedPlans != nil {
		t.Fatal("adopted another run's staged plan")
	}
	tool, in, _, _, _ = historicalPlanInvocation(t)
	tool.InternalAssets.(*internalAssetsFake).putFail = true
	out, err = tool.Advance(ctx, in)
	if err != nil || out.Status != "failed" {
		t.Fatal("published on storage failure", out, err)
	}
}

func TestHistoricalPlanArchiveUsesVerifiedRevisionOnlyAfterActivation(t *testing.T) {
	ctx := context.Background()
	tool, in, _, source, legacy := historicalPlanInvocation(t)
	out, err := tool.Advance(ctx, in)
	if err != nil || out.Status != "completed" {
		t.Fatal(err, out)
	}
	current, err := loadDesignGoal(in.Tasks.(*taskStateFake).state)
	if err != nil || current.PendingPlans == nil || current.ExportedPlans != nil {
		t.Fatal("missing pending copy or switched too early")
	}
	q, r, g, _ := designQueryFixture(t)
	g.Items = g.Items[:1]
	g.PageAssets = current.PageAssets
	g.PageAssets["D1P2"] = current.PageAssets["D1P1"]
	g.PendingPlans = current.PendingPlans
	g.PendingPlans.RunID = r.Run.ID
	g.Document = "doc_" + strings.Repeat("b", 32)
	a := &r.DesignArtifacts[0].Record
	if a.Artifact.ArtifactNo != g.Items[0].ArtifactID {
		t.Fatal("fixture changed")
	}
	raw := &a.Metadata.Raw
	raw.Size, raw.SHA256 = int64(len(legacy)), fmt.Sprintf("%x", sha256.Sum256(legacy))
	f := archiveFixture{data: map[string][]byte{raw.ObjectKey: legacy}}
	export := DeliverableService{Queries: q, Images: f, Assets: tool.InternalAssets}
	read := func(wantErr bool) []byte {
		t.Helper()
		receipt, err := g.archivedReceipt()
		if err != nil {
			t.Fatal(err)
		}
		r.DesignGoal = receipt
		var buf bytes.Buffer
		err = export.Write(ctx, &buf, 41, r.Run.TaskNo, "D1P1")
		if wantErr {
			if err == nil {
				t.Fatal("downloaded a stale or unverified revision")
			}
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil || len(z.File) != 1 {
			t.Fatal("missing ZIP plan", err)
		}
		h, err := z.File[0].Open()
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		data, err := io.ReadAll(h)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if !bytes.Equal(read(false), legacy) {
		t.Fatal("exposed pending correction")
	}
	g.activatePlans(r.Run.ID, g.Document)
	g.activatePlans(r.Run.ID, g.Document)
	corrected := read(false)
	if bytes.Equal(corrected, legacy) || !bytes.Equal(f.data[raw.ObjectKey], legacy) {
		t.Fatal("revision missing or original overwritten")
	}
	if _, err := component.CheckPlanGeometry(corrected, source); err != nil {
		t.Fatal(err)
	}
	var restored designGoal
	if err := json.Unmarshal(r.DesignGoal, &restored); err != nil {
		t.Fatal(err)
	}
	ref := g.PageAssets["D1P1"]
	if len(restored.PageAssets) != 1 || restored.PageAssets["D1P1"] != (model.AgentInternalObject{SHA256: ref.SHA256}) || ref.ObjectKey == "" || bytes.Contains(r.DesignGoal, []byte(ref.ObjectKey)) {
		t.Fatal("archive must retain only the corrected page source digest without mutating live inputs")
	}
	g.PageAssets["D1P1"] = model.AgentInternalObject{SHA256: strings.Repeat("0", 64)}
	read(true)
	delete(g.PageAssets, "D1P1")
	read(true)
	g.PageAssets["D1P1"] = ref
	locked := g.ExportedPlans.Pages["D1P1"].Corrected
	tool.InternalAssets.(*internalAssetsFake).objects[locked.ObjectKey][3] ^= 1
	read(true)
}

func TestHistoricalPlanReplacementCannotRaceChangedPage(t *testing.T) {
	tool, in, _, _, _ := historicalPlanInvocation(t)
	read := tool.RawImageSource
	tool.RawImageSource = func(ctx context.Context, user, conversation int64, id string) ([]byte, error) {
		state := in.Tasks.(*taskStateFake).state
		g, _ := loadDesignGoal(state)
		g.Items[0].ArtifactID = "art_" + strings.Repeat("6", 32)
		if err := g.store(state); err != nil {
			t.Fatal(err)
		}
		return read(ctx, user, conversation, id)
	}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("published against changed input")
		return nil, nil
	}
	if _, err := tool.Advance(context.Background(), in); !errors.Is(err, model.ErrAgentTaskConflict) {
		t.Fatalf("wanted stale revision conflict, got %v", err)
	}
}
