package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const validFloorResponse = `{"is_floor_plan":true,"floor_name":"一层","title_text":"一层平面图","plan_area":{"x":0,"y":0,"width":100,"height":100},"spaces":[{"name":"门厅","category":"entrance_hall","has_label":true,"bbox":{"x":2,"y":3,"width":12,"height":15}}]}`
const validStyleResponse = `{"name":"新宋式","palette":[{"name":"木色","hex":"#8B5A2B"}],"materials":["胡桃木"],"lighting":"柔光","furniture_language":"简洁","description":"温暖"}`

func TestDesignOutputSchemaGatewayCompatibility(t *testing.T) {
	for _, tc := range []struct{ name, schema, reply string }{{analyzePlanSchemaName, analyzePlanSchema, validFloorResponse}, {createStyleSchemaName, createStyleSchema, validStyleResponse}} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			adapter := responsesTestAdapter(t, responsesTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				var body struct {
					Text struct {
						Format struct {
							Type   string
							Name   string
							Strict bool
							Schema json.RawMessage
						}
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				format := body.Text.Format
				if format.Type != "json_schema" || !format.Strict || format.Name != tc.name || !strings.Contains(string(format.Schema), `"additionalProperties":false`) || !strings.Contains(string(format.Schema), `"required":`) {
					t.Fatal("strict output structure was lost")
				}
				if tc.name == analyzePlanSchemaName && !strings.Contains(string(format.Schema), `"entrance_hall"`) {
					t.Fatal("room category enum was removed")
				}
				for _, k := range []string{"maxLength", "minLength", "maxItems", "minimum", "maximum"} {
					if strings.Contains(string(format.Schema), `"`+k+`":`) {
						return responsesTestReply(io.NopCloser(strings.NewReader(`{"error":{"message":"unsupported strict field"}}`)), http.StatusBadRequest), nil
					}
				}
				encoded, _ := json.Marshal(tc.reply)
				message := strings.Replace(responsesTestMessage, `"完整答复"`, string(encoded), 1)
				return responsesTestReply(io.NopCloser(strings.NewReader(responsesTestTerminal("completed", message, responsesTestUsage))), 200), nil
			}))
			req := responsesTestRequest(t)
			req.SchemaName, req.OutputSchema = tc.name, json.RawMessage(tc.schema)
			got, err := adapter.Respond(context.Background(), req, nil)
			if err != nil || calls != 1 || got == nil || got.Text != tc.reply || got.Usage.State != "valid" || string(req.OutputSchema) != tc.schema {
				t.Fatalf("gateway calls=%d err=%#v", calls, err)
			}
		})
	}
}

func TestDesignOutputRejectsMalformedBeforeSaving(t *testing.T) {
	for _, style := range []bool{false, true} {
		input := validFloorResponse
		if style {
			input = validStyleResponse
		}
		run := func(t *testing.T, raw string, wantOK bool) {
			t.Helper()
			caller := &planToolFakeModel{answer: raw}
			tasks := &taskStateFake{}
			var result ToolOutcome
			var err error
			if style {
				tool := NewCreateStyleTool()
				tool.StyleRef = func(context.Context, int64, string) (AttachmentInput, error) {
					t.Fatal("unexpected style reference")
					return AttachmentInput{}, nil
				}
				result, err = tool.Advance(context.Background(), styleInv(t, json.RawMessage(`{"style_name":"新宋式","reference_attachment_ids":[]}`), caller, tasks))
			} else {
				inv, _ := analyseTestInvocation(t, 1, newInternalAssetsFake(), 41, 50)
				inv.Model, inv.Tasks = caller, tasks
				result, err = NewAnalyzePlanTool().Advance(context.Background(), inv)
			}
			wantStatus, wantSaves := "failed", 0
			if wantOK {
				wantStatus, wantSaves = "completed", 1
			}
			if err != nil || len(caller.calls) != 1 || result.Status != wantStatus || len(tasks.claims) != wantSaves {
				t.Errorf("got status=%s saves=%d calls=%d err=%v", result.Status, len(tasks.claims), len(caller.calls), err)
			}
		}
		t.Run(map[bool]string{false: "plan", true: "style"}[style], func(t *testing.T) {
			run(t, input, true)
			var changes map[string][2]string
			if !style {
				room := strings.Split(strings.Split(input, `"spaces":[`)[1], `]`)[0]
				changes = map[string][2]string{
					"too_many_rooms": {room, strings.Repeat(room+",", 128) + room},
					"long_name":      {"门厅", strings.Repeat("厅", 65)},
					"bad_category":   {"entrance_hall", "other_unknown"},
					"duplicate":      {`"x":2`, `"x":2,"x":10`},
					"missing":        {`"x":2,`, ""},
					"null_number":    {`"x":2`, `"x":null`},
					"wrong_type":     {`"has_label":true`, `"has_label":"true"`},
					"unknown":        {`"x":2`, `"x":2,"extra":1`},
				}
				t.Run("max_unicode", func(t *testing.T) { run(t, strings.Replace(input, "门厅", strings.Repeat("厅", 64), 1), true) })
			} else {
				changes = map[string][2]string{
					"long_name":        {"木色", strings.Repeat("木", 33)},
					"bad_hex":          {`"#8B5A2B"`, `12`},
					"long_material":    {"胡桃木", strings.Repeat("木", 65)},
					"too_many_colors":  {`{"name":"木色","hex":"#8B5A2B"}`, strings.Repeat(`{"name":"黑色","hex":"#000000"},`, 16) + `{"name":"白色","hex":"#FFFFFF"}`},
					"too_many":         {`"胡桃木"`, strings.Repeat(`"橡木",`, 32) + `"胡桃木"`},
					"bad_material":     {`"胡桃木"`, `null`},
					"missing":          {`"lighting":"柔光",`, ""},
					"extra":            {`"lighting":"柔光"`, `"lighting":"柔光","extra":false`},
					"duplicate":        {`"lighting":"柔光"`, `"lighting":"柔光","lighting":"冷光"`},
					"long_description": {"温暖", strings.Repeat("暖", 2049)},
				}
			}
			for name, edit := range changes {
				t.Run(name, func(t *testing.T) {
					changed := strings.Replace(input, edit[0], edit[1], 1)
					if changed == input || !json.Valid([]byte(changed)) {
						t.Fatal("bad fixture")
					}
					run(t, changed, false)
				})
			}
		})
	}
}
