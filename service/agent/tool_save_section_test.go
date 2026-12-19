package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"service/model"
)

func saveSectionInv(args json.RawMessage, tasks *taskStateFake) ToolInvocation {
	return ToolInvocation{
		Call:      ToolCall{Name: "save_section", CallID: "call_1", Arguments: args},
		Claim:     model.AgentRunClaim{AgentRunRecord: model.AgentRunRecord{Run: model.AgentRun{ID: 9, UserID: 41, ConversationID: 50, LeaseOwner: "lease"}}},
		Tasks:     tasks,
		TaskClaim: model.AgentTaskUpdate{RunID: 9, UserID: 41, ConversationID: 50, LeaseOwner: "lease"},
	}
}

func TestSaveSectionDefinitionAndArguments(t *testing.T) {
	if defs := NewSaveSectionTool().Definitions(); len(defs) != 1 || defs[0].Name != "save_section" {
		t.Fatalf("definition: %+v", defs)
	}
	tool := NewSaveSectionTool()
	valid := `{"kind":"design_note","title":"设计说明","content":"新宋式以留白与木色为主。"}`
	validTable := `{"kind":"material_table","title":"材料表","content":"| 部位 | 材料 |\n| 地面 | 微水泥 |"}`
	for name, tc := range map[string]struct {
		args  string
		valid bool
	}{
		"design_note":   {valid, true},
		"table":         {validTable, true},
		"all_kinds":     {`{"kind":"concept","title":"设计理念","content":"简约"}`, true},
		"room_note":     {`{"kind":"room_note","title":"主人房","content":"温馨"}`, true},
		"bad_kind":      {`{"kind":"hack","title":"x","content":"y"}`, false},
		"empty_title":   {`{"kind":"design_note","title":"","content":"y"}`, false},
		"empty_content": {`{"kind":"design_note","title":"x","content":""}`, false},
		"extra":         {`{"kind":"design_note","title":"x","content":"y","url":"http://evil"}`, false},
		"too_long":      {`{"kind":"design_note","title":"x","content":"` + strings.Repeat("字", 20000) + `"}`, false},
	} {
		_, err := tool.parse(json.RawMessage(tc.args))
		if tc.valid && err != nil || !tc.valid && err == nil {
			t.Fatalf("%s: valid=%v err=%v", name, tc.valid, err)
		}
	}
}

func TestSaveSectionToolSavesIntoDocumentProgress(t *testing.T) {
	tasks := &taskStateFake{}
	tool := NewSaveSectionTool()
	args := json.RawMessage(`{"kind":"design_note","title":"设计说明","content":"新宋式以留白与木色为主。"}`)
	out, err := tool.Advance(context.Background(), saveSectionInv(args, tasks))
	if err != nil || out.Status != "completed" || !json.Valid(out.Output) {
		t.Fatalf("advance: %+v %v", out, err)
	}
	if len(tasks.claims) != 1 || len(tasks.state.Document) == 0 {
		t.Fatalf("section not saved: claims=%d state=%+v", len(tasks.claims), tasks.state)
	}
	var doc struct {
		Sections []struct {
			Kind    string `json:"kind"`
			Title   string `json:"title"`
			Content string `json:"content"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(tasks.state.Document, &doc); err != nil || len(doc.Sections) != 1 || doc.Sections[0].Kind != "design_note" || doc.Sections[0].Title != "设计说明" {
		t.Fatalf("saved sections: %s %v", tasks.state.Document, err)
	}
}

func TestSaveSectionToolReplacesSameKindAndKeepsOthers(t *testing.T) {
	tasks := &taskStateFake{state: &model.AgentTaskState{Document: json.RawMessage(`{"sections":[{"kind":"design_note","title":"旧","content":"旧内容"},{"kind":"material_table","title":"材料表","content":"旧表"}]}`)}}
	tool := NewSaveSectionTool()
	args := json.RawMessage(`{"kind":"design_note","title":"设计说明","content":"新内容"}`)
	if _, err := tool.Advance(context.Background(), saveSectionInv(args, tasks)); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sections []struct {
			Kind    string `json:"kind"`
			Content string `json:"content"`
		} `json:"sections"`
	}
	_ = json.Unmarshal(tasks.state.Document, &doc)
	if len(doc.Sections) != 2 || doc.Sections[0].Content != "新内容" || doc.Sections[1].Content != "旧表" {
		t.Fatalf("section replace wrong: %s", tasks.state.Document)
	}
}

func TestSaveSectionToolKeepsDistinctRoomNotesAcrossRounds(t *testing.T) {
	tasks := &taskStateFake{state: &model.AgentTaskState{Document: json.RawMessage(`{"sections":[{"kind":"room_note","title":"主人房","content":"旧主人房"}]}`)}}
	tool := NewSaveSectionTool()
	args := json.RawMessage(`{"kind":"room_note","title":"儿童房","content":"儿童房说明"}`)
	if _, err := tool.Advance(context.Background(), saveSectionInv(args, tasks)); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sections []savedSection `json:"sections"`
	}
	if err := json.Unmarshal(tasks.state.Document, &doc); err != nil || len(doc.Sections) != 2 {
		t.Fatalf("distinct room note was lost: %s %v", tasks.state.Document, err)
	}
	args = json.RawMessage(`{"kind":"room_note","title":"主人房","content":"新主人房"}`)
	if _, err := tool.Advance(context.Background(), saveSectionInv(args, tasks)); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(tasks.state.Document, &doc); err != nil || len(doc.Sections) != 2 || doc.Sections[0].Content != "新主人房" {
		t.Fatalf("same room was not replaced in place: %s %v", tasks.state.Document, err)
	}
}

func TestSaveSectionToolRejectsDocumentOverTaskSectionLimit(t *testing.T) {
	existing := savedSection{Kind: "other", Title: "已有记录", Content: strings.Repeat("a", 32768)}
	document, err := json.Marshal(struct {
		Sections []savedSection `json:"sections"`
	}{Sections: []savedSection{existing}})
	if err != nil {
		t.Fatal(err)
	}
	tasks := &taskStateFake{state: &model.AgentTaskState{Document: document}}
	args := json.RawMessage(`{"kind":"design_note","title":"设计说明","content":"` + strings.Repeat("b", 32768) + `"}`)
	out, err := NewSaveSectionTool().Advance(context.Background(), saveSectionInv(args, tasks))
	if err != nil || out.Status != "failed" || out.ErrorCode != "section_too_large" || !strings.Contains(out.ErrorMessage, "缩短说明或材料表") {
		t.Fatalf("oversized document must be a correctable tool failure: %+v %v", out, err)
	}
	if string(tasks.state.Document) != string(document) {
		t.Fatalf("oversized section changed saved state: %d -> %d", len(document), len(tasks.state.Document))
	}
}

func TestSectionTooLargeFeedbackIsCorrectable(t *testing.T) {
	output, err := buildToolFailureOutput("call_1", "section_too_large")
	var wrapped struct {
		Output string `json:"output"`
	}
	if json.Unmarshal(output, &wrapped) != nil || err != nil || !bytes.Contains([]byte(wrapped.Output), []byte(`"error_code":"section_too_large"`)) ||
		!bytes.Contains([]byte(wrapped.Output), []byte(`"retryable":true`)) || !bytes.Contains([]byte(wrapped.Output), []byte("缩短说明或材料表")) {
		t.Fatalf("section limit feedback: %s %v", output, err)
	}
}

func TestSectionTooLargeHasPublicCorrectiveMessage(t *testing.T) {
	code, message := queryError("section_too_large")
	if code != "section_too_large" || !strings.Contains(message, "缩短说明或材料表") {
		t.Fatalf("public section-limit error: code=%q message=%q", code, message)
	}
}

func TestSaveSectionToolSpecTimeout(t *testing.T) {
	spec := SaveSectionToolSpec()
	if spec.Label != "保存章节" || spec.Timeout <= 0 || spec.Timeout > toolMaxTimeout {
		t.Fatalf("save section spec: %+v", spec)
	}
}
