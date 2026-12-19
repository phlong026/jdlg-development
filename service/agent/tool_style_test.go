package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"service/model"
)

func styleInv(t *testing.T, args json.RawMessage, caller *planToolFakeModel, tasks *taskStateFake) ToolInvocation {
	t.Helper()
	return ToolInvocation{
		Call:          ToolCall{Name: "create_style", CallID: "call_1", Arguments: args},
		Claim:         model.AgentRunClaim{AgentRunRecord: model.AgentRunRecord{Run: model.AgentRun{ID: 9, UserID: 41, ConversationID: 50}}},
		Model:         caller,
		Tasks:         tasks,
		TaskClaim:     model.AgentTaskUpdate{RunID: 9, UserID: 41, ConversationID: 50},
		AttachmentIDs: []string{"att_11111111111111111111111111111111"},
	}
}

func TestCreateStyleDefinitionAndArguments(t *testing.T) {
	if defs := NewCreateStyleTool().Definitions(); len(defs) != 1 || defs[0].Name != "create_style" {
		t.Fatalf("definition: %+v", defs)
	}
	const id = "att_11111111111111111111111111111111"
	tool := NewCreateStyleTool()
	for name, tc := range map[string]struct {
		args  string
		valid bool
	}{
		"with_ref":    {`{"style_name":"新宋式","reference_attachment_ids":["` + id + `"]}`, true},
		"no_ref":      {`{"style_name":"新宋式","reference_attachment_ids":[]}`, true},
		"empty_name":  {`{"style_name":"","reference_attachment_ids":[]}`, false},
		"foreign_ref": {`{"style_name":"新宋式","reference_attachment_ids":["att_22222222222222222222222222222222"]}`, false},
		"too_long":    {`{"style_name":"` + strings.Repeat("宋", 200) + `","reference_attachment_ids":[]}`, false},
		"extra":       {`{"style_name":"新宋式","reference_attachment_ids":[],"prompt":"hack"}`, false},
	} {
		_, err := tool.parse(json.RawMessage(tc.args), []string{id})
		if tc.valid && err != nil || !tc.valid && err == nil {
			t.Fatalf("%s: valid=%v err=%v", name, tc.valid, err)
		}
	}
}

func TestCreateStyleToolBuildsStyleCardAndSavesIt(t *testing.T) {
	const answer = `{"name":"新宋式","palette":[{"name":"木色","hex":"#8B5A2B"},{"name":"米白","hex":"#F5F0E6"}],"materials":["胡桃木","微水泥"],"lighting":"柔和暖光","furniture_language":"简洁线条","description":"新宋风格，克制的木色与留白"}`
	tool := NewCreateStyleTool()
	modelCall := &planToolFakeModel{answer: answer}
	tasks := &taskStateFake{}
	args := json.RawMessage(`{"style_name":"新宋式","reference_attachment_ids":["att_11111111111111111111111111111111"],"notes":"配色参考这张图"}`)
	inv := styleInv(t, args, modelCall, tasks)
	// The style tool reads the reference image bytes from Assets.
	store := newInternalAssetsFake()
	_ = store
	inv.Assets = nil // style references are user uploads, read below via PDF-style reader
	tool.StyleRef = func(context.Context, int64, string) (AttachmentInput, error) {
		data := thumbnailTestImage(t, 8, 8, "png")
		return AttachmentInput{AttachmentView: AttachmentView{AttachmentID: "att_11111111111111111111111111111111", FileKind: "image", MIMEType: "image/png", Status: "ready", FileSize: int64(len(data))}, Data: data}, nil
	}
	out, err := tool.Advance(context.Background(), inv)
	if err != nil || out.Status != "completed" || !json.Valid(out.Output) {
		t.Fatalf("advance: %+v %v", out, err)
	}
	if len(modelCall.calls) != 1 || !strings.Contains(modelCall.calls[0].Instructions, "风格") {
		t.Fatalf("model call missing or wrong: %+v", modelCall.calls)
	}
	if len(tasks.claims) != 1 || len(tasks.state.Style) == 0 {
		t.Fatalf("style card not saved: claims=%d state=%+v", len(tasks.claims), tasks.state)
	}
	var style struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(tasks.state.Style, &style); err != nil || style.Name != "新宋式" {
		t.Fatalf("saved style: %s %v", tasks.state.Style, err)
	}
}

func TestCreateStyleToolFailureDoesNotSave(t *testing.T) {
	tool := NewCreateStyleTool()
	modelCall := &planToolFakeModel{err: ErrModelCallLimit}
	tasks := &taskStateFake{}
	args := json.RawMessage(`{"style_name":"新宋式","reference_attachment_ids":[]}`)
	inv := styleInv(t, args, modelCall, tasks)
	tool.StyleRef = func(context.Context, int64, string) (AttachmentInput, error) {
		return AttachmentInput{}, errors.New("must not read a reference")
	}
	out, err := tool.Advance(context.Background(), inv)
	if err != nil || out.Status != "failed" || out.ErrorCode != "model_call_limit" || len(tasks.claims) != 0 {
		t.Fatalf("failed style saved state: %+v %v claims=%d", out, err, len(tasks.claims))
	}
}

func TestCreateStyleToolSpecTimeout(t *testing.T) {
	spec := CreateStyleToolSpec()
	if spec.Label != "确定风格" || spec.Timeout <= 0 || spec.Timeout > toolMaxTimeout {
		t.Fatalf("style spec: %+v", spec)
	}
	if spec.Timeout < time.Second {
		t.Fatal("style timeout below the registry minimum")
	}
}

// A strict tool schema requires every property in required; production logged
// "确定风格工具注册失败" because notes was optional and the registry refused it.
func TestCreateStyleRegistersUnderStrictSchema(t *testing.T) {
	registry := NewToolRegistry()
	if err := registry.Register(NewCreateStyleTool(), CreateStyleToolSpec()); err != nil {
		t.Fatalf("create_style registration: %v", err)
	}
	if unknown := registry.Enable("create_style"); len(unknown) != 0 {
		t.Fatalf("enable reported unknown tools: %v", unknown)
	}
}

func TestCreateStyleAcceptsNullNotes(t *testing.T) {
	const id = "att_11111111111111111111111111111111"
	tool := NewCreateStyleTool()
	parsed, err := tool.parse(json.RawMessage(`{"style_name":"新宋式","reference_attachment_ids":[],"notes":null}`), []string{id})
	if err != nil || parsed.name != "新宋式" || parsed.notes != "" {
		t.Fatalf("null notes: %+v err=%v", parsed, err)
	}
}
