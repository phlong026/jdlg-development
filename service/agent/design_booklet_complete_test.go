package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"service/model"
)

// Four floors, two versions of the second floor, 23 rooms. The source page
// number need not equal the floor number after a version has been chosen.
func completeBookletFixture(t *testing.T) (*model.AgentTaskState, designGoal, *proposalImageReaderFake) {
	t.Helper()
	source := "att_" + strings.Repeat("c", 32)
	g := designGoal{Version: 8, LastRun: 9, Sources: []string{source}, Choices: []string{"D1P3"}, Intent: model.AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf"}}
	pages := []designPage{designFixturePage(1, "一层", 6), designFixturePage(2, "二层", 7), designFixturePage(3, "二层", 7), designFixturePage(4, "三层", 6), designFixturePage(5, "四层", 4)}
	for i := range pages {
		pages[i].Source = source
	}
	items, note := g.selectTargets(pages)
	if len(items) != 27 || note != "" {
		t.Fatalf("selected %d images: %s", len(items), note)
	}
	sections := []savedSection{
		{Kind: "design_note", Title: "设计说明", Content: "共四层，二层按第三页方案。"},
		{Kind: "concept", Title: "设计理念", Content: "会客区朝向庭院，卧室远离入口。"},
		{Kind: "material_table", Title: "材料表", Content: "|部位|材料|\n|---|---|\n|地面|木地板|"},
	}
	reader := &proposalImageReaderFake{data: map[string][]byte{}}
	for i := range items {
		item := &items[i]
		item.ArtifactID = fmt.Sprintf("art_%032x", i+1)
		reader.data[item.ArtifactID] = thumbnailTestImage(t, 200+i, 160, "png")
		if item.Kind == "room_render" {
			sections = append(sections, savedSection{Kind: "room_note", Title: item.Label, TargetID: item.ID, Content: item.Label + "的灯光与动线说明。"})
		}
	}
	g.Items = items
	raw, err := json.Marshal(map[string]any{"sections": sections})
	if err != nil {
		t.Fatal(err)
	}
	return &model.AgentTaskState{Document: raw}, g, reader
}

func TestDesignBookletRejectsIncompleteOrMispairedSelection(t *testing.T) {
	for name, change := range map[string]func(*designGoal){
		"original page replaced":    func(g *designGoal) { g.Items[0].Page = 2 },
		"one room from another PDF": func(g *designGoal) { g.Items[4].Source = "att_" + strings.Repeat("e", 32) },
		"missing selected room":     func(g *designGoal) { g.Selection = []string{"D1P1", "D1P1R1"}; g.Items = g.Items[:1] },
		"duplicated target":         func(g *designGoal) { g.Items[0].ID = g.Items[1].ID },
		"one drawing used twice":    func(g *designGoal) { g.Items[0].ArtifactID = g.Items[1].ArtifactID },
		"unresolved floor version":  func(g *designGoal) { g.SelectionPending = true },
	} {
		t.Run(name, func(t *testing.T) {
			s, g, _ := completeBookletFixture(t)
			change(&g)
			if err := g.store(s); err != nil {
				t.Fatal(err)
			}
			if _, err := filterDesignDocumentState(s); err == nil {
				t.Fatal("invalid formal booklet manifest accepted")
			}
		})
	}
}

func TestDesignBookletFourFloorsAndEveryRoom(t *testing.T) {
	if testing.Short() {
		t.Skip("real PDF renderer")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	script, err := filepath.Abs("../designproposalpdf/render.py")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	renderer, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script, AssetRoot: root, Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	var receipt proposalPDFReceipt
	run := renderer.runner
	renderer.runner = func(ctx context.Context, dir, python string, args ...string) ([]byte, error) {
		raw, err := run(ctx, dir, python, args...)
		if err == nil {
			err = json.Unmarshal(raw, &receipt)
		}
		return raw, err
	}
	s, g, reader := completeBookletFixture(t)
	if err := g.store(s); err != nil {
		t.Fatal(err)
	}
	tool := NewBuildDocumentTool(renderer)
	tool.Images, tool.AssetRoot = reader, root
	publications := 0
	tool.Publish = func(_ context.Context, _ ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
		publications++
		if !bytes.HasPrefix(pdf, []byte("%PDF")) || bytes.Count(pdf, []byte("/Subtype /Image")) != 27 {
			t.Fatal("missing image or invalid PDF")
		}
		return &model.AgentDocument{DocumentNo: "doc_" + strings.Repeat("3", 32), VersionNo: 1, Title: title}, nil
	}
	inv := buildDocInv(t, json.RawMessage(`{"title":"四层私宅方案","subtitle":null,"date":null}`), &taskStateFake{state: s})
	out, err := tool.Advance(context.Background(), inv)
	if err != nil || out.Status != "completed" || publications != 1 || receipt.Images != 27 || receipt.Sections != 26 || receipt.Pages < 30 || receipt.CheckedPages != receipt.Pages || receipt.Materials != 1 {
		t.Fatalf("out=%+v err=%v preflight=%+v", out, err, receipt)
	}
	t.Logf("checked %d pages, %d primary images, %d sections, %d material rows", receipt.CheckedPages, receipt.Images, receipt.Sections, receipt.Materials)
}
