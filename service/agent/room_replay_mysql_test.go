package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"service/model"
)

// Off by default. Private inputs contain independent plan annotations and
// observations, not provider credentials or answers retrieved over the network.
type roomReplay struct {
	data map[string]struct {
		Brief       json.RawMessage
		Observation json.RawMessage
	}
	extracted, checked map[string]int
}

func newRoomReplay(t *testing.T, read func(string) []byte, registry *ToolRegistry, reader *proposalImageReaderFake) *roomReplay {
	if os.Getenv("JDLG_ROOM_REPLAY") != "1" {
		return nil
	}
	r := &roomReplay{extracted: map[string]int{}, checked: map[string]int{}}
	if json.Unmarshal(read("rooms.json"), &r.data) != nil || len(r.data) != 23 {
		t.Fatal("expected 23 frozen observations")
	}
	designTestRegister(t, registry, NewSpatialReviewTool(reader.Read), SpatialReviewToolSpec())
	return r
}

func (r *roomReplay) respond(t *testing.T, req ResponsesRequest, target DesignTarget) *ResponsesResult {
	row, ok := r.data[target.ID]
	if !ok || len(req.InputItems) != 1 || !bytes.Contains(req.InputItems[0], []byte(target.ID)) || target.Kind != "room_render" {
		t.Fatalf("wrong bound room %s", target.ID)
	}
	id := target.ID
	p := req.InputItems[0]
	if req.SchemaName == "room_brief" {
		if r.extracted[id] != 0 || bytes.Count(p, []byte("input_image")) != 1 {
			t.Fatalf("duplicate or unbound brief %s", id)
		}
		r.extracted[id]++
		return processorTestResult(100+len(r.extracted), string(row.Brief))
	}
	var brief roomBrief
	if json.Unmarshal(row.Brief, &brief) != nil || r.extracted[id] != 1 || r.checked[id] != 0 || bytes.Count(p, []byte("input_image")) != 2 || !bytes.Contains(p, []byte(brief.guidance())) {
		t.Fatalf("inspection missing constraint, source or result, or duplicate %s", id)
	}
	var obs spatialObservation
	if json.Unmarshal(row.Observation, &obs) != nil || obs.TargetID != id {
		t.Fatal("observation misbound", id)
	}
	if bytes.Contains(p, []byte(`\"style_card\":{`)) {
		obs.StyleCheck = "match"
	}
	r.checked[id]++
	return processorTestResult(200+len(r.checked), string(mustJSON(t, obs)))
}

func (r *roomReplay) finish(t *testing.T, state *model.AgentTaskState, progress *QueryDesignProgress, audit map[string]any) {
	g, e := loadDesignGoal(state)
	if e != nil || len(r.extracted) != 23 || len(r.checked) != 23 || g.Spatial == nil || g.Spatial.Checked != 23 || g.Spatial.Attempts != 0 || g.Spatial.Limit != 0 || g.Spatial.Status != "needs_review" {
		t.Fatalf("missing observations or unauthorized redraw: %d, %d, %v", len(r.extracted), len(r.checked), e)
	}
	if progress == nil || len(progress.Items) != len(g.Items) || progress.PDFState != "generated" {
		t.Fatal("missing public completion snapshot")
	}
	var views []QueryDesignItem
	for index, room := range g.Items {
		if room.Kind != "room_render" {
			continue
		}
		view := progress.Items[index]
		if view.ID != room.ID || view.Status != "completed" || view.Artifact == nil || view.Artifact.ArtifactID != room.ArtifactID {
			t.Fatalf("missing completed room in public snapshot: %s", room.ID)
		}
		// Retain public review fields without copying temporary preview URLs.
		view.Artifact = nil
		if room.currentInspection() == nil || view.RoomCheck != room.Inspection.Verdict || view.RoomCheck == SpatialPass || len(view.RoomNotes) == 0 || savedRoomBrief(state, room, g.PageAssets[room.pageKey()]) == nil {
			t.Fatalf("unverified measurements must not pass %s: %+v", room.ID, view)
		}
		views = append(views, view)
	}
	audit["room_replay"] = map[string]any{"extractions": r.extracted, "inspections": r.checked, "items": views, "counters_bytes": len(state.Counters), "goal_bytes": len(state.Goal), "source": "offline annotated observations, not a provider accuracy test"}
}

func replayPageBook(t *testing.T, db *sql.DB, tool *BuildDocumentTool, cfg ProposalPDFConfig, task, out string) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 6*time.Minute)
	defer stop()
	service, e := NewPageBookService(ctx, t.TempDir(), model.NewAgentQueryModel(db), model.NewAgentTaskModel(db), tool, cfg)
	if e != nil {
		t.Fatal(e)
	}
	view, e := service.Read(ctx, 1, task)
	if e != nil || view.Total != 30 || view.Status != "outline" || view.ReviewNote == "" {
		t.Fatalf("wrong outline %s %d %v", view.Status, view.Total, e)
	}
	view, e = service.Change(ctx, 1, task, BookCommand{Action: "start", Revision: view.Revision})
	if e != nil {
		t.Fatal(e)
	}
	seen := 0
	for ctx.Err() == nil {
		view, e = service.Read(ctx, 1, task)
		if e != nil || view.Status == "failed" {
			t.Fatalf("page %d: %s %v", view.Current, view.Error, e)
		}
		for seen < view.Done {
			page := view.Pages[seen]
			_, e = service.File(ctx, 1, task, page.Number, page.Version)
			if e != nil || page.Status != "passed" || len(page.Checks) == 0 || page.Number != seen+1 {
				t.Fatal("missing checked preview", seen+1, e)
			}
			seen++
		}
		if view.Status == "ready" {
			if seen != view.Total {
				t.Fatal("merge before all previews")
			}
			view, e = service.Change(ctx, 1, task, BookCommand{Action: "finish", Revision: view.Revision})
			if e != nil {
				t.Fatal("merge checked pages", e)
			}
		}
		if view.Status == "completed" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	data, e := service.File(ctx, 1, task, 0, view.Revision)
	if e != nil || seen != 30 {
		t.Fatal("missing final book", seen, e)
	}
	_, dir, e := service.resolve(ctx, 1, task)
	if e != nil {
		t.Fatal(e)
	}
	receipt, e := os.ReadFile(filepath.Join(dir, "booklet.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(out, 0700); e != nil {
		t.Fatal(e)
	}
	for name, b := range map[string][]byte{"booklet.json": receipt, "booklet.pdf": data, "public.json": mustJSON(t, view)} {
		if e = os.WriteFile(filepath.Join(out, name), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	digest := bookHash(data)
	if e = freezeReplayPageArchive(ctx, cfg, dir, out, receipt, digest); e != nil {
		t.Fatal("freeze private page replay", e)
	}
	t.Logf("verified %d page previews and complete PDF %s", seen, digest)
}

// Keep this opt-in. A normal replay must not distribute private page checkpoints.
// Run synchronously after the last accepted preview and the original full merge,
// before testing removes the page service's temporary directory.
func freezeReplayPageArchive(ctx context.Context, cfg ProposalPDFConfig, dir, out string, receipt []byte, digest string) error {
	root := os.Getenv("JDLG_REPLAY_PAGE_ARCHIVE")
	if root == "" {
		return nil
	}
	if !filepath.IsAbs(root) {
		return ErrProposalPDFInvalid
	}
	dest := filepath.Join(root, filepath.Base(filepath.Dir(out)))
	script := filepath.Join(filepath.Dir(cfg.ScriptPath), "page_archive.py")
	result, err := runProposalCommand(ctx, dir, cfg.PythonPath, "-B", script, "--freeze-replay", dir,
		"--archive", dest, "--reference", filepath.Join(out, "booklet.json"), "--pdftoppm", cfg.PDFToPPM)
	if err != nil {
		return err
	}
	return checkReplayPageArchive(dest, result, receipt, digest)
}

func checkReplayPageArchive(dir string, result, receipt []byte, digest string) error {
	saved, err := os.ReadFile(filepath.Join(dir, "archive.json"))
	if err != nil {
		return err
	}
	var proof struct {
		Pin    string          `json:"manifest_sha256"`
		Finish json.RawMessage `json:"finish"`
	}
	if !bytes.Equal(saved, result) || json.Unmarshal(result, &proof) != nil || !bookDigest(proof.Pin) || !bytes.Equal(proof.Finish, receipt) {
		return ErrProposalPDFOutput
	}
	sum, err := bookFileHash(filepath.Join(dir, "archive", "booklet.pdf"), "%PDF-")
	if err != nil {
		return err
	}
	if sum != digest {
		return ErrProposalPDFOutput
	}
	return nil
}
