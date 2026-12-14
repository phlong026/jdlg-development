package agent

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"service/model"
)

func TestDesignSectionsManagedBookletKeepsRequiredAndOneCurrentRoom(t *testing.T) {
	goal := designGoal{Version: 1, Items: []DesignTarget{
		{ID: "D1P1", Kind: "color_plan", Label: "一层彩平"},
		{ID: "D1P1R1", Kind: "room_render", Label: "一层·主卧"},
		{ID: "D1P1R2", Kind: "room_render", Label: "一层·儿童房"},
	}}
	state := &model.AgentTaskState{Document: json.RawMessage(`{"sections":[
		{"kind":"design_note","title":"设计说明","content":"保留"},
		{"kind":"design_note","title":"重复说明","content":"不要挤占"},
		{"kind":"concept","title":"设计理念","content":"保留"},
		{"kind":"material_table","title":"材料表","content":"保留"},
		{"kind":"other","title":"附言","content":"不要挤占"},
		{"kind":"room_note","title":"D1P1R1 一层·主卧","target_id":"D1P1R1","content":"主卧保留"},
		{"kind":"room_note","title":"D1P1R1 一层·主卧","target_id":"D1P1R1","content":"重复房间"},
		{"kind":"room_note","title":"D1P1R2 一层·儿童房","target_id":"D1P1R2","content":"儿童房保留"},
		{"kind":"room_note","title":"旧房间","target_id":"D1P1R9","content":"不要挤占"}
	]}`)}
	var saved struct {
		Sections []savedSection `json:"sections"`
	}
	if err := json.Unmarshal(state.Document, &saved); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 45; i++ {
		saved.Sections = append(saved.Sections, savedSection{Kind: "other", Title: "历史附言", Content: "不要挤占"})
	}
	state.Document, _ = json.Marshal(saved)

	sections, missing, err := designSections(state, &goal)
	if err != nil || len(missing) != 0 {
		t.Fatalf("managed sections: sections=%+v missing=%v err=%v", sections, missing, err)
	}
	if len(sections) != 5 {
		t.Fatalf("managed booklet kept duplicate or other sections: %+v", sections)
	}
	for _, section := range sections {
		if section.Kind == "other" || section.Content == "重复说明" || section.Content == "重复房间" || section.Content == "不要挤占" {
			t.Fatalf("unmanaged section reached booklet: %+v", section)
		}
	}
}

func TestFilterDesignDocumentKeepsTargetIdentityAndPurpose(t *testing.T) {
	state := &model.AgentTaskState{Document: json.RawMessage(`{"sections":[
		{"kind":"design_note","title":"设计说明","content":"说明"},
		{"kind":"concept","title":"设计理念","content":"理念"},
		{"kind":"material_table","title":"材料表","content":"|材料|位置|"},
		{"kind":"room_note","title":"卧室","target_id":"D1P1R1","content":"一层说明"},
		{"kind":"room_note","title":"卧室","target_id":"D2P1R1","content":"二层说明"}
	]}`)}
	goal := designGoal{Version: 2, Items: []DesignTarget{
		{ID: "D1P1R1", Kind: "room_render", Label: "卧室", ArtifactID: "art_" + strings.Repeat("1", 32)},
		{ID: "D2P1R1", Kind: "room_render", Label: "卧室", ArtifactID: "art_" + strings.Repeat("2", 32)},
	}}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	filtered, err := filterDesignDocumentState(state)
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		Images []struct {
			TargetID string          `json:"target_id"`
			Purpose  string          `json:"purpose"`
			PageKey  string          `json:"page_key"`
			RoomBox  *analyzePlanBox `json:"room_box"`
		} `json:"images"`
	}
	if err := json.Unmarshal(filtered.Plan, &plan); err != nil || len(plan.Images) != 2 || plan.Images[0].TargetID != "D1P1R1" || plan.Images[1].TargetID != "D2P1R1" || plan.Images[0].Purpose != "room_render" || plan.Images[0].PageKey != "D1P1" {
		t.Fatalf("filtered targets: %+v err=%v", plan.Images, err)
	}
}

func TestDesignSectionsRejectsMoreThanRendererSectionLimit(t *testing.T) {
	goal := designGoal{Version: 1}
	sections := []savedSection{
		{Kind: "design_note", Title: "设计说明", Content: "说明"},
		{Kind: "concept", Title: "设计理念", Content: "理念"},
		{Kind: "material_table", Title: "材料表", Content: "材料"},
	}
	for i := 1; i <= 38; i++ {
		id := "D1P1R" + strconv.Itoa(i)
		label := "一层·房间" + strconv.Itoa(i)
		goal.Items = append(goal.Items, DesignTarget{ID: id, Kind: "room_render", Label: label})
		sections = append(sections, savedSection{Kind: "room_note", Title: id + " " + label, TargetID: id, Content: "房间说明"})
	}
	document, err := json.Marshal(struct {
		Sections []savedSection `json:"sections"`
	}{Sections: sections})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := designSections(&model.AgentTaskState{Document: document}, &goal); !errors.Is(err, ErrToolResultInvalid) {
		t.Fatalf("required 41st section must be rejected before rendering: %v", err)
	}
}

func TestDesignBookletReadoutOrdersSectionsBeforePublication(t *testing.T) {
	goal := &designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document"}, Items: []DesignTarget{
		{ID: "D1P1", Kind: "color_plan", Label: "一层彩平"},
		{ID: "D1P1R1", Kind: "room_render", Label: "一层·茶室"},
	}}
	x := runProcessorExecution{design: goal, state: &RunExecutionContext{}}
	text := x.designReadout(&model.AgentTaskState{})
	for _, part := range []string{"方案册大纲", "设计说明", "设计理念", "D1P1R1", "同层平面", "无需另行出图", "材料表", "一行一项", "资料未提供"} {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q from outline: %s", part, text)
		}
	}
	goal.Intent.Workflow = "floorplan_color"
	if strings.Contains(x.designReadout(&model.AgentTaskState{}), "方案册大纲") {
		t.Fatal("image-only request turned into a PDF task")
	}
}
