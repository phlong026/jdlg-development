package component

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"

	"service/model"
)

func TestAgentPlanControlYawMarksSlopedArrow(t *testing.T) {
	c := model.AgentPlanControl{Width: 100, Height: 100, Origin: [2]int{9, 32}, Facing: "b", YawMilli: 26565, FOV: 90, Blockers: [][2][2]int{}, Visible: [][2]int{}}
	box := model.AgentImageRegion{X: 25, Y: 25, Width: 50, Height: 50}
	bounds, start, direction, ok := c.Project(box)
	dst := image.NewRGBA(image.Rect(0, 0, 50, 50))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	if !ok || !drawAgentPlanMarks(dst, bounds, start, direction, c) {
		t.Fatal("missing diagonal arrow")
	}
	blue := func(x, y int) bool { col := dst.RGBAAt(x, y); return col.B > col.R && col.B > col.G }
	if !blue(0, 15) || !blue(2, 16) || !blue(4, 17) || !blue(8, 19) || blue(8, 15) || blue(0, 23) {
		t.Fatal("arrow failed to follow the original ray into the viewport")
	}
}

// Fractional percentages floor to the half-open page rectangle [25,76) × [20,60).
func planControlFixture(t *testing.T) (*RequestPool, *AITaskContext, []byte) {
	t.Helper()
	p, task, _ := agentDrawFixture(t)
	page := image.NewRGBA(image.Rect(0, 0, 101, 81))
	draw.Draw(page, page.Bounds(), image.White, image.Point{}, draw.Src)
	for x := 0; x < 101; x++ {
		page.Set(x, 40, color.Black)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, page); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{
		"agent_reference_objects":[{"object_key":"plan"}],"agent_target_reference_index":0,
		"agent_crop_box":{"x":25.5,"y":24.75,"width":50,"height":50},
		"agent_plan_control":{"width":101,"height":81,"origin":[36,45],"facing":"b","fov":90,
		"blockers":[[[54,0],[54,80]]],"visible":[[65,32]]}
	}`), &task.Payload); err != nil {
		t.Fatal(err)
	}
	calls := 0
	task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
		calls++
		if calls > 1 {
			t.Fatal("resolved the same page twice")
		}
		return []PrivateReferenceImage{{MIMEType: "image/png", Data: buf.Bytes()}}, nil
	})
	return p, task, buf.Bytes()
}

func TestAgentPlanControlMarksOnlyTemporaryRoomCrop(t *testing.T) {
	p, task, page := planControlFixture(t)
	original := bytes.Clone(page)
	if err := p.materializeAgentReferences(task); err != nil {
		t.Fatal(err)
	}
	if len(task.agentImages) != 1 || task.agentImages[0].MIMEType != "image/png" || !bytes.Equal(page, original) {
		t.Fatal("changed the archived page, reference count or output format")
	}
	out, err := png.Decode(bytes.NewReader(task.agentImages[0].Data))
	if err != nil || out.Bounds() != image.Rect(0, 0, 51, 40) {
		t.Fatalf("wrong crop dimensions: %v", err)
	}
	blue, orange, red, gaps := 0, 0, 0, 0
	for y := 0; y < 40; y++ {
		for x := 0; x < 51; x++ {
			c := color.RGBAModel.Convert(out.At(x, y)).(color.RGBA)
			switch {
			case y == 20:
				if c != (color.RGBA{A: 255}) {
					t.Fatalf("ink obscured at (%d,%d)", x, y)
				}
			case c == (color.RGBA{255, 255, 255, 255}):
				if x == 29 {
					gaps++
				}
			case c.B > c.R && c.B > c.G && y >= 21 && y <= 29 && x >= 11 && x < 28:
				blue++
			case c.R > c.G && c.G > c.B && x >= 35 && x <= 45 && y >= 7 && y <= 17 && !(x == 40 && y == 12):
				orange++
			case c.R > c.G && c.R > c.B && x == 29:
				red++
			default:
				t.Fatalf("unexpected mark or filled target center at (%d,%d): %v", x, y, c)
			}
		}
	}
	if blue < 5 || orange < 8 || red < 8 || gaps < 4 {
		t.Fatalf("missing directional arrow, hollow target or dashed blocker: %d %d %d %d", blue, orange, red, gaps)
	}
}

func TestAgentPlanControlRejectsInvalidBinding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any, map[string]any)
	}{
		{"source size", func(_, c map[string]any) { c["width"] = 102 }},
		{"crop missing", func(p, _ map[string]any) { delete(p, "agent_crop_box") }},
		{"index missing", func(p, _ map[string]any) { delete(p, "agent_target_reference_index") }},
		{"object missing", func(p, _ map[string]any) { delete(p, "agent_reference_objects") }},
		{"upload", func(p, _ map[string]any) {
			delete(p, "agent_reference_objects")
			p["agent_reference_attachment_ids"] = []string{"upload"}
		}},
		{"color plan", func(p, _ map[string]any) { p["agent_target_kind"] = "color_plan" }},
		{"repair", func(p, _ map[string]any) { p["agent_repair_box"] = p["agent_crop_box"] }},
		{"null", func(p, _ map[string]any) { p["agent_plan_control"] = nil }},
		{"short origin", func(_, c map[string]any) { c["origin"] = []int{36} }},
		{"long target", func(_, c map[string]any) { c["visible"] = [][]int{{65, 32, 0}} }},
		{"outside target", func(_, c map[string]any) { c["visible"] = [][]int{{76, 32}} }},
		{"untrusted key", func(_, c map[string]any) { c["extra"] = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, task, _ := planControlFixture(t)
			tc.mutate(task.Payload, task.Payload["agent_plan_control"].(map[string]any))
			if err := p.materializeAgentReferences(task); err == nil {
				t.Fatal("accepted invalid plan control")
			}
		})
	}
}

func TestAgentPlanControlLegacyCropUnchanged(t *testing.T) {
	p, task, page := planControlFixture(t)
	delete(task.Payload, "agent_plan_control")
	want, err := CropImagePercent(page, 25.5, 24.75, 50, 50)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.materializeAgentReferences(task); err != nil || len(task.agentImages) != 1 || !bytes.Equal(task.agentImages[0].Data, want) {
		t.Fatalf("legacy reference changed: %v", err)
	}
}

func TestAgentPlanControlPassageArrowEntersAlongOriginalAxis(t *testing.T) {
	for _, tc := range []struct {
		facing      string
		origin      [2]int
		start, step image.Point
	}{
		{"a", [2]int{36, 75}, image.Pt(11, 39), image.Pt(0, -1)},
		{"b", [2]int{10, 45}, image.Pt(0, 25), image.Pt(1, 0)},
		{"c", [2]int{36, 5}, image.Pt(11, 0), image.Pt(0, 1)},
		{"d", [2]int{90, 45}, image.Pt(50, 25), image.Pt(-1, 0)},
	} {
		t.Run(tc.facing, func(t *testing.T) {
			p, task, _ := planControlFixture(t)
			c := task.Payload["agent_plan_control"].(map[string]any)
			c["origin"], c["facing"] = tc.origin, tc.facing
			c["visible"], c["blockers"] = [][2]int{}, [][2][2]int{}
			if err := p.materializeAgentReferences(task); err != nil {
				t.Fatal(err)
			}
			im, err := png.Decode(bytes.NewReader(task.agentImages[0].Data))
			if err != nil || im.Bounds().Size() != image.Pt(51, 40) {
				t.Fatalf("changed crop: %v", err)
			}
			for i := range 5 {
				q := tc.start.Add(tc.step.Mul(i))
				r, g, b, _ := im.At(q.X, q.Y).RGBA()
				if b <= r || b <= g {
					t.Fatalf("missing entry arrow at %v", q)
				}
			}
		})
	}
}

func TestAgentPlanControlInvalidSourceStopsBeforeDispatch(t *testing.T) {
	p, task, _ := planControlFixture(t)
	task.Payload["agent_plan_control"].(map[string]any)["height"] = 82
	dispatched := false
	task.agentDispatch = func(context.Context) error {
		dispatched = true
		return context.Canceled
	}
	got := p.executeAgentDrawTask(task)
	if dispatched || !got.PreDispatchFailure || got.AgentErrorCode != "reference_invalid" || task.agentImages != nil {
		t.Fatalf("invalid source reached dispatch or retained input: dispatched=%t, result=%+v", dispatched, got)
	}
}

func TestAgentPlanControlProtectsFineGrayStrokes(t *testing.T) {
	_, task, _ := planControlFixture(t)
	c, err := agentPlanControl(task.Payload, 1)
	if err != nil {
		t.Fatal(err)
	}
	bounds, start, direction, ok := c.Project(model.AgentImageRegion{X: 25.5, Y: 24.75, Width: 50, Height: 50})
	if !ok {
		t.Fatal("missing projection")
	}
	out := image.NewRGBA(image.Rect(0, 0, 51, 40))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	out.Set(29, 15, color.Gray{Y: 200})
	drawAgentPlanMarks(out, bounds, start, direction, *c)
	under, near := out.RGBAAt(29, 15), out.RGBAAt(29, 16)
	if under.R <= under.G || near.R <= near.G || under.R >= near.R {
		t.Fatalf("lost fine line under blocker: stroked=%v nearby=%v", under, near)
	}
}

func TestAgentPlanControlKeepsAlignedBlackPartitionVisible(t *testing.T) {
	_, task, _ := planControlFixture(t)
	c, err := agentPlanControl(task.Payload, 1)
	if err != nil {
		t.Fatal(err)
	}
	box := model.AgentImageRegion{X: 25.5, Y: 24.75, Width: 50, Height: 50}
	bounds, start, direction, _ := c.Project(box)
	dst := image.NewRGBA(image.Rect(0, 0, 51, 40))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	for y := 0; y < 40; y++ {
		dst.Set(29, y, color.Black)
	}
	drawAgentPlanMarks(dst, bounds, start, direction, *c)
	n := 0
	for y := 0; y < 40; y++ {
		if dst.RGBAAt(29, y) != (color.RGBA{A: 255}) {
			t.Fatal("black line changed")
		}
		for _, x := range []int{28, 30} {
			v := dst.RGBAAt(x, y)
			if v.R > v.G && v.R > v.B {
				n++
			}
		}
	}
	if n < 6 {
		t.Fatal("no indicator beside dark partition")
	}
}
func TestAgentPlanControlRejectsInvisibleArrow(t *testing.T) {
	_, task, _ := planControlFixture(t)
	c, err := agentPlanControl(task.Payload, 1)
	if err != nil {
		t.Fatal(err)
	}
	var source, crop bytes.Buffer
	for b, bounds := range map[*bytes.Buffer]image.Rectangle{&source: image.Rect(0, 0, 101, 81), &crop: image.Rect(0, 0, 51, 40)} {
		page := image.NewRGBA(bounds)
		draw.Draw(page, bounds, image.Black, image.Point{}, draw.Src)
		if err := png.Encode(b, page); err != nil {
			t.Fatal(err)
		}
	}
	box := model.AgentImageRegion{X: 25.5, Y: 24.75, Width: 50, Height: 50}
	if _, err := markAgentPlanCrop(source.Bytes(), crop.Bytes(), box, *c); err == nil {
		t.Fatal("no visible arrow")
	}
}
