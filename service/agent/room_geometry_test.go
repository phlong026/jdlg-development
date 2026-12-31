package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func sampleObservation(k, p, r string) geometryFact {
	return geometryFact{Key: k, Kind: "structure", Plan: p, Survey: p, Render: r, Review: r}
}
func sampleReview() geometryRoom {
	return geometryRoom{ID: "D1P1R1", PlanID: "D1P1", Box: analyzePlanBox{X: .1, Y: .1, Width: .5, Height: .5}, Facts: []geometryFact{sampleObservation("入口", "左", "左")}}
}
func TestRoomGeometryAxes(t *testing.T) {
	for _, tc := range []struct{ facing, left, right string }{{"上", "图左", "图右"}, {"右", "图上", "图下"}, {"下", "图右", "图左"}, {"左", "图下", "图上"}} {
		for _, p := range []string{"图上", "图右", "图下", "图左"} {
			want := "unknown"
			if p == tc.left {
				want = "match"
			} else if p == tc.right {
				want = "conflict"
			}
			f := sampleObservation("花洒", p, "左")
			f.Facing = tc.facing
			if got := compareGeometry(f); got.Status != want {
				t.Errorf("%+v => %+v; want %s", f, got, want)
			}
		}
	}
}
func TestRoomGeometryEvidence(t *testing.T) {
	for _, tc := range []struct{ p, r, f, want string }{
		{"图左", "中间", "上", "unknown"}, {"图左", "右", "", "unknown"}, {"X", "右", "", "unknown"},
		{"无窗", "连续实墙", "", "match"}, {"无窗", "实墙与壁龛", "", "match"}, {"无窗", "玻璃门", "", "unknown"},
		{"有窗", "实墙与壁龛", "", "conflict"}, {"无柜体符号", "空墙至地面", "", "unknown"},
		{"盆、厕、淋浴", "厕、盆、淋浴", "", "conflict"},
	} {
		f := sampleObservation("K", tc.p, tc.r)
		f.Facing = tc.f
		if got := compareGeometry(f); got.Status != tc.want {
			t.Errorf("%+v => %+v; want %s", f, got, tc.want)
		}
	}
	f := sampleObservation("门洞", "开", "关")
	f.Review = "X"
	if compareGeometry(f).Status != "unknown" {
		t.Fatal("occlusion turned into conflict")
	}
	f.Review = f.Render
	f.Survey = "关"
	if compareGeometry(f).Status != "unknown" {
		t.Fatal("plan disagreement ignored")
	}
}
func TestRoomGeometryRegistry(t *testing.T) {
	r := sampleReview()
	f := sampleObservation("花洒", "图左", "右")
	f.Facing = "上"
	g := sampleObservation("台盆", "图右", "左")
	g.Facing = "上"
	u := sampleObservation("窗", "有", "X")
	r.Facts = []geometryFact{f, g, u}
	b := sampleReview()
	b.ID = "D1P1R2"
	b.Box = analyzePlanBox{X: .15, Y: .15, Width: .1, Height: .1}
	c := b
	c.ID = "D1P2R1"
	c.PlanID = "D1P2"
	raw, _ := json.Marshal([]geometryRoom{r, b, c})
	results, err := ReviewRoomGeometry(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 || results[0].Verdict != "conflict" || !results[0].MirrorRisk || len(results[0].Overlaps) != 1 || results[0].Overlaps[0] != "D1P1R2" || results[0].Checks[2].Status != "unknown" || len(results[2].Overlaps) != 0 {
		t.Fatalf("%+v", results)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ReviewRoomGeometry(ctx, raw); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
func TestRoomGeometryContracts(t *testing.T) {
	for _, tc := range []string{"duplicate", "no facts", "bad box", "bad facing", "missing answer", "empty batch", "duplicate key", "wrong kind", "wrong plan"} {
		r := sampleReview()
		batch := []geometryRoom{r}
		switch tc {
		case "duplicate":
			batch = append(batch, r)
		case "no facts":
			batch[0].Facts = nil
		case "bad box":
			batch[0].Box.X = 1
		case "bad facing":
			batch[0].Facts[0].Facing = "东"
		case "missing answer":
			batch[0].Facts[0].Plan = ""
		case "empty batch":
			batch = nil
		case "duplicate key":
			batch[0].Facts = append(r.Facts, r.Facts...)
		case "wrong kind":
			batch[0].Facts[0].Kind = "other"
		case "wrong plan":
			batch[0].PlanID = "D1P10"
		}
		raw, _ := json.Marshal(batch)
		if _, err := ReviewRoomGeometry(context.Background(), raw); err == nil {
			t.Error(tc)
		}
	}
}
func TestRoomGeometryPriority(t *testing.T) {
	f := sampleObservation("椅子", "有", "无")
	f.Kind = "furniture"
	r := sampleReview()
	r.Facts = append(r.Facts, f)
	for _, want := range []string{"furniture", "unknown", "conflict"} {
		raw, _ := json.Marshal([]geometryRoom{r})
		got, err := ReviewRoomGeometry(context.Background(), raw)
		if err != nil || got[0].Verdict != want {
			t.Fatal(want, got, err)
		}
		if want == "furniture" {
			r.Facts = append(r.Facts, sampleObservation("门", "有", "X"))
		} else {
			r.Facts = append(r.Facts, sampleObservation("墙", "有", "无"))
		}
	}
}

func TestRoomGeometryPhysicalBoundary(t *testing.T) {
	tests := []struct{ plan, render, kind, wall, edge, want string }{
		{"室内", "室内", "boundary", "partition", "drop", "conflict"},
		{"室内", "X", "boundary", "open", "window", "conflict"},
		{"室外", "室外", "boundary", "outside", "drop", "match"},
		{"生活阳台", "X", "boundary", "balcony", "window", "unknown"},
		{"室内", "室内", "boundary", "partition", "partition", "match"},
		{"有", "无", "span", "near_corner", "solid", "unknown"},
		{"有", "无", "span", "window", "occluded", "unknown"},
		{"有", "无", "span", "window", "solid", "conflict"},
		{"有", "X", "span", "window", "occluded", "unknown"},
	}
	for _, tc := range tests {
		f := sampleObservation("独立墙段", tc.plan, tc.render)
		f.Edge = &geometryEdge{Kind: tc.kind, Wall: tc.wall, Edge: tc.edge}
		if got := compareGeometry(f); got.Status != tc.want {
			t.Errorf("%+v => %+v", tc, got)
		}
	}
}

func TestRoomGeometryContradictorySpecialist(t *testing.T) {
	for _, tc := range []struct{ plan, render, kind, wall, edge string }{
		{"有", "无", "span", "solid", "solid"}, {"无", "有", "span", "window", "window"},
		{"有", "有", "span", "window", "solid"}, {"室内", "室内", "boundary", "outside", "partition"},
		{"室外", "室外", "boundary", "partition", "drop"}, {"室内", "室外", "boundary", "partition", "partition"},
		{"有窗", "实墙与壁龛", "span", "window", "occluded"},
		{"室内走廊", "室内走廊", "boundary", "outside", "partition"},
	} {
		f := sampleObservation("结构", tc.plan, tc.render)
		f.Edge = &geometryEdge{Kind: tc.kind, Wall: tc.wall, Edge: tc.edge}
		if got := compareGeometry(f); got.Status != "unknown" {
			t.Errorf("contradictory %+v gave %+v", tc, got)
		}
	}
}

func TestRoomGeometryMirrorRequiresSameFrame(t *testing.T) {
	a := sampleObservation("一", "图左", "右")
	a.Facing = "上"
	b := sampleObservation("二", "图左", "左")
	b.Facing = "下"
	r := sampleReview()
	r.Facts = []geometryFact{a, b}
	raw, _ := json.Marshal([]geometryRoom{r})
	rows, err := ReviewRoomGeometry(context.Background(), raw)
	if err != nil || rows[0].MirrorRisk {
		t.Fatal(err, rows)
	}
}
