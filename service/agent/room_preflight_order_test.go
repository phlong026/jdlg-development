package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func orderFixture(t *testing.T) preflightRoom {
	t.Helper()
	var r preflightRoom
	if err := json.Unmarshal([]byte(preflightExample), &r); err != nil {
		t.Fatal(err)
	}
	r.Plan.Anchors = []roomAnchor{{"window", "b", 1, "start"}, {"cooktop", "b", 1, "middle"}}
	r.Shot.Anchors = []roomAnchor{{"cooktop", "front", 1, "end"}, {"window", "front", 1, "middle"}}
	return r
}

func withOrder(t *testing.T, r preflightRoom, order string) string {
	t.Helper()
	b := string(mustJSON(t, r))
	if order == "" {
		return b
	}
	return b[:len(b)-1] + `,"orders":[` + order + `]}`
}

const windowOrder = `{"wall":"b","layout":[["window"],["cooktop"]],"verify":[["window"],["cooktop"]]}`

func TestRoomPreflightOrderDisputedThirds(t *testing.T) {
	r := orderFixture(t)
	if old := runRoomPreflight(t, withOrder(t, r, ""))[0]; old.Status != "review" || len(old.Issues) != 2 {
		t.Fatal(old)
	}
	v := runRoomPreflight(t, withOrder(t, r, windowOrder))[0]
	if v.Status != "ready" || !strings.Contains(v.Guidance, "正前从左到右依次为窗、灶台") || strings.Contains(v.Guidance, "中段") || strings.Contains(v.Guidance, "偏右") {
		t.Fatal(v)
	}
	for _, a := range v.plan.Anchors {
		if a.Position != "unknown" {
			t.Fatal("disputed absolute position persisted", a)
		}
	}
	var b roomBrief
	b.Evidence.Openings = roomBriefGroupEvidence{Visibility: "clear", Confidence: "high", Basis: "已确认"}
	b.Evidence.FixedFeatures = b.Evidence.Openings
	b.Openings = []roomBriefOpening{{Kind: "window", Wall: "b", Position: "unknown", Count: 1}}
	b.FixedFeatures = []roomBriefFeature{{Kind: "cooktop", Wall: "b", Position: "unknown", Count: 1}}
	if !v.matchesBrief(b) {
		t.Fatal("a consistent snapshot must remain usable")
	}
	b.Openings[0].Position = "end"
	if v.matchesBrief(b) {
		t.Fatal("a stale absolute position was trusted")
	}
}

func TestRoomPreflightOrderCannotOverrule(t *testing.T) {
	for name, change := range map[string]func(*preflightRoom){
		"missing":       func(r *preflightRoom) { r.Shot.Anchors = r.Shot.Anchors[:1] },
		"reversed":      func(r *preflightRoom) { r.Shot.Anchors[0].Position = "start" },
		"opposite_end":  func(r *preflightRoom) { r.Shot.Anchors[1].Position = "end" },
		"count":         func(r *preflightRoom) { r.Shot.Anchors[0].Count = 2 },
		"both_multiple": func(r *preflightRoom) { r.Plan.Anchors[1].Count = 2; r.Shot.Anchors[0].Count = 2 },
		"unknown":       func(r *preflightRoom) { r.Shot.Anchors[1].Position = "unknown" },
		"wall":          func(r *preflightRoom) { r.Shot.Walls[0] = "open" },
		"side":          func(r *preflightRoom) { r.Shot.Anchors[0].Wall = "right" },
		"dimension": func(r *preflightRoom) {
			r.Plan.Chain = &pageDimensionChain{90, []int{30, 40}}
			r.Shot.Chain = r.Plan.Chain
		},
		"other_wall": func(r *preflightRoom) {
			r.Plan.Anchors = append(r.Plan.Anchors, roomAnchor{"window", "a", 1, "middle"})
			r.Shot.Anchors = append(r.Shot.Anchors, roomAnchor{"window", "left", 1, "end"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := orderFixture(t)
			change(&r)
			v := runRoomPreflight(t, withOrder(t, r, windowOrder))[0]
			if v.Status == "ready" || v.Guidance != "" {
				t.Fatal(v)
			}
		})
	}
	r := orderFixture(t)
	for _, o := range []string{
		strings.Replace(windowOrder, `[["window"],["cooktop"]]`, `[["cooktop"],["window"]]`, 1),
		strings.ReplaceAll(windowOrder, `[["window"],["cooktop"]]`, `[["cooktop"],["window"]]`),
		strings.ReplaceAll(windowOrder, "window", "sink"),
		strings.ReplaceAll(windowOrder, `"b"`, `"a"`),
	} {
		if v := runRoomPreflight(t, withOrder(t, r, o))[0]; v.Status != "review" || v.Guidance != "" {
			t.Fatal(v)
		}
	}
}

func TestRoomPreflightOrderGroup(t *testing.T) {
	r := orderFixture(t)
	r.Plan.Anchors = []roomAnchor{{"washer", "b", 1, "start"}, {"dryer", "b", 1, "start"}, {"sink", "b", 1, "end"}}
	r.Shot.Anchors = []roomAnchor{{"dryer", "front", 1, "start"}, {"sink", "front", 1, "end"}, {"washer", "front", 1, "start"}}
	const group = `{"wall":"b","layout":[["washer","dryer"],["sink"]],"verify":[["washer","dryer"],["sink"]]}`
	if v := runRoomPreflight(t, withOrder(t, r, ""))[0]; v.Status != "review" {
		t.Fatal(v)
	}
	v := runRoomPreflight(t, withOrder(t, r, group))[0]
	if v.Status != "ready" || !strings.Contains(v.Guidance, "洗衣机与烘干机共用机位、水槽") || strings.Contains(v.Guidance, "叠放") {
		t.Fatal(v)
	}
	r.Shot.Anchors[0].Position = "middle"
	if v := runRoomPreflight(t, withOrder(t, r, group))[0]; v.Status == "ready" {
		t.Fatal(v)
	}
}

func TestRoomPreflightOrderStrict(t *testing.T) {
	r := orderFixture(t)
	for _, o := range []string{windowOrder + "," + windowOrder, strings.Replace(windowOrder, "window", "injected", 1), strings.Replace(windowOrder, "cooktop", "window", 1), strings.Replace(windowOrder, `["window"],["cooktop"]`, `["window","cooktop"]`, 1), strings.Replace(windowOrder, `"b"`, `"front"`, 1), `{"wall":"b","layout":[]}`} {
		if got, err := CheckRoomPreflight(context.Background(), []byte("["+withOrder(t, r, o)+"]")); err == nil || got != nil {
			t.Error(o, got)
		}
	}
}

func TestRoomPreflightOrderRequiresStraightPartition(t *testing.T) {
	r := orderFixture(t)
	for _, edge := range []string{"railing", "open", "void"} {
		r.Plan.Walls[1], r.Shot.Walls[0] = edge, edge
		r.Plan.Anchors[0].Kind, r.Shot.Anchors[1].Kind = "sink", "sink"
		if v := runRoomPreflight(t, withOrder(t, r, strings.ReplaceAll(windowOrder, "window", "sink")))[0]; v.Status != "review" || v.Guidance != "" {
			t.Error(edge, v)
		}
	}
	r = orderFixture(t)
	r.Plan.Anchors[0].Kind, r.Shot.Anchors[1].Kind = "door", "door"
	if v := runRoomPreflight(t, withOrder(t, r, strings.ReplaceAll(windowOrder, "window", "door")))[0]; v.Status != "review" || v.Guidance != "" {
		t.Error(v)
	}
}

func TestRoomPreflightOrderDirections(t *testing.T) {
	for i, direction := range []string{"正前从左到右", "右侧从前到后", "身后从右到左", "左侧从后到前"} {
		r := orderFixture(t)
		r.Facing = paperSides[(5-i)%4]
		for j := range r.Shot.Walls {
			r.Shot.Walls[j] = r.Plan.Walls[(j+5-i)%4]
		}
		for j := range r.Shot.Anchors {
			r.Shot.Anchors[j].Wall = shotSides[i]
		}
		r.Plan.Anchors = append(r.Plan.Anchors, roomAnchor{"table", "center", 1, ""})
		r.Shot.Anchors = append(r.Shot.Anchors, roomAnchor{"table", "center", 1, ""})
		if v := runRoomPreflight(t, withOrder(t, r, windowOrder))[0]; v.Status != "ready" || !strings.Contains(v.Guidance, direction+"依次为窗、灶台") {
			t.Error(i, v)
		}
	}
}

func TestRoomPreflightOrderCannotReuseContradictoryLaundryBrief(t *testing.T) {
	r := orderFixture(t)
	r.Plan.Anchors = []roomAnchor{{"washer", "b", 1, "start"}, {"dryer", "b", 1, "start"}}
	r.Shot.Anchors = []roomAnchor{{"dryer", "front", 1, "start"}, {"washer", "front", 1, "start"}}
	const separate = `{"wall":"b","layout":[["washer"],["dryer"]],"verify":[["washer"],["dryer"]]}`
	const together = `{"wall":"b","layout":[["washer","dryer"]],"verify":[["washer","dryer"]]}`
	var b roomBrief
	b.Evidence.FixedFeatures = roomBriefGroupEvidence{Visibility: "clear", Confidence: "high", Basis: "已确认"}
	b.Evidence.Relations = b.Evidence.FixedFeatures
	b.FixedFeatures = []roomBriefFeature{{Kind: "washer", Wall: "b", Position: "start", Count: 1}, {Kind: "dryer", Wall: "b", Position: "start", Count: 1}}
	for _, tc := range []struct {
		order, kind string
		ok          bool
	}{{separate, "stacked", false}, {together, "stacked", true}, {together, "opposite", false}, {together, "adjacent", false}, {separate, "adjacent", true}, {separate, "same_wall", true}} {
		v := runRoomPreflight(t, withOrder(t, r, tc.order))[0]
		b.Relations = []roomBriefRelation{{Kind: tc.kind, First: "dryer", Second: "washer"}}
		if v.Status != "ready" || v.matchesBrief(b) != tc.ok {
			t.Errorf("%s %s got %v", tc.order, tc.kind, v.matchesBrief(b))
		}
	}
}
