package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"service/model"
)

func TestDesignSectionPromptOnlyOffersCallsThatFit(t *testing.T) {
	g := &designGoal{Intent: model.AgentIntentPlan{Workflow: "design_document", ExpectedOutput: "pdf"}}
	for i := 1; i <= 5; i++ {
		g.Items = append(g.Items, DesignTarget{ID: fmt.Sprintf("D1P4R%d", i), Label: fmt.Sprintf("三层·房间%d", i),
			Kind: "room_render", ArtifactID: fmt.Sprintf("saved%d", i)})
	}
	x := runProcessorExecution{design: g, state: &RunExecutionContext{}, budget: runBudget{toolCalls: 12}}
	state := &model.AgentTaskState{}
	prompt := x.designReadout(state)
	for _, want := range []string{"design_note", "concept", "material_table", "最多 3 次", "每间不超过", "一行一项"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q from first chapter request: %s", want, prompt)
		}
	}
	if strings.Contains(prompt, "D1P4R") || strings.Contains(prompt, "step_name") {
		t.Fatal("first response could start room notes or redraw before the first three chapters", prompt)
	}
	doc, err := json.Marshal(map[string]any{"sections": []savedSection{
		{Kind: "design_note", Content: "说明"}, {Kind: "concept", Content: "理念"}, {Kind: "material_table", Content: "材料"},
		{Kind: "room_note", TargetID: "D1P4R2", Title: "D1P4R2 三层·房间2", Content: "已保存"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	state.Document = doc
	for _, tc := range []struct {
		used uint32
		want []int
	}{{3, []int{1, 3, 4}}, {10, []int{1, 3}}, {11, []int{1}}, {12, nil}} {
		x.state.ToolCount = tc.used
		prompt = x.designReadout(state)
		if strings.Count(prompt, "D1P4R") != len(tc.want) {
			t.Errorf("used %d: wrong remaining room count: %s", tc.used, prompt)
		}
		for _, n := range tc.want {
			title := fmt.Sprintf("D1P4R%d 三层·房间%d", n, n)
			if !strings.Contains(prompt, title) || strings.Contains(prompt, title+"说明") || !strings.Contains(prompt, "room_note") ||
				!strings.Contains(prompt, fmt.Sprintf("最多 %d 次", len(tc.want))) {
				t.Errorf("used %d: wrong title or call limit: %s", tc.used, prompt)
			}
		}
	}
	x.state.ToolCount = 0
	g.Items[0].ArtifactID = ""
	if prompt = x.designReadout(state); strings.Contains(prompt, "待保存章节") {
		t.Fatal("asked to call save_section while images are missing", prompt)
	}
}
