package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

const sharedExample = `{"id":"run1","kind":"counter","wall":"a","from_room":"D1P1R1","to_room":"D1P1R2","from_kind":"cooktop","to_kind":"table","width":1000,"height":800,"start":[150,70],"end":[750,70]}`

func sharedTestRooms(t *testing.T) []preflightRoom {
	t.Helper()
	var run sharedRun
	if err := json.Unmarshal([]byte(sharedExample), &run); err != nil {
		t.Fatal(err)
	}
	rooms := make([]preflightRoom, 2)
	for i, row := range []struct{ kind, wall, side, neighbor, id string }{
		{"cooktop", "b", "right", run.ToRoom, run.FromRoom},
		{"table", "d", "left", run.FromRoom, run.ToRoom},
	} {
		r := &rooms[i]
		if err := json.Unmarshal([]byte(preflightExample), r); err != nil {
			t.Fatal(err)
		}
		r.ID, r.Facing = row.id, "a"
		r.Box = analyzePlanBox{X: .1 + .4*float64(i), Y: .1, Width: .4, Height: .4}
		r.Plan.Walls = []string{"solid", "solid", "solid", "solid"}
		r.Plan.Walls[slices.Index(paperSides, row.wall)] = "open"
		r.Shot.Walls = slices.Clone(r.Plan.Walls)
		r.Plan.Neighbors = []roomNeighbor{{ID: row.neighbor, Wall: row.wall}}
		r.Shot.Neighbors = []roomNeighbor{{ID: row.neighbor, Wall: row.side}}
		r.Plan.Anchors = []roomAnchor{{Kind: row.kind, Wall: "a", Count: 1}}
		r.Shot.Anchors = []roomAnchor{{Kind: row.kind, Wall: "front", Count: 1}}
		r.Shared = []sharedRun{run}
	}
	rooms[1].Plan.Anchors[0].Wall = "center"
	rooms[1].Shot.Anchors[0].Wall = "center"
	return rooms
}

func sharedReports(t *testing.T, rooms []preflightRoom) []RoomPreflightReport {
	t.Helper()
	raw, err := json.Marshal(rooms)
	if err != nil {
		t.Fatal(err)
	}
	got, err := CheckRoomPreflight(context.Background(), raw)
	if err != nil || len(got) != len(rooms) {
		t.Fatal(err, got)
	}
	return got
}

func TestSharedRunBothViews(t *testing.T) {
	for _, row := range sharedReports(t, sharedTestRooms(t)) {
		if row.Status != "ready" || !strings.Contains(row.Guidance, "灶台") || !strings.Contains(row.Guidance, "餐桌后方") || !strings.Contains(row.Guidance, "不得在房界截断") {
			t.Errorf("%+v", row)
		}
	}
}

func TestSharedRunRotations(t *testing.T) {
	for i, points := range [][2][2]int{{{150, 70}, {750, 70}}, {{880, 120}, {880, 600}}, {{850, 700}, {250, 700}}, {{120, 680}, {120, 200}}} {
		rooms := sharedTestRooms(t)
		for j := range rooms {
			r := &rooms[j]
			s := &r.Shared[0]
			s.Wall, s.Start, s.End = paperSides[i], points[0], points[1]
			r.Facing = s.Wall
			link := (i + 1 + 2*j) % 4
			r.Plan.Neighbors[0].Wall = paperSides[link]
			r.Plan.Walls = []string{"solid", "solid", "solid", "solid"}
			r.Plan.Walls[link] = "open"
			if j == 0 {
				r.Plan.Anchors[0].Wall = s.Wall
			}
			if i >= 2 {
				r.Box.X = .6 - r.Box.X
			}
			if i%2 == 1 {
				r.Box.X, r.Box.Y = r.Box.Y, r.Box.X
			}
			// Rotate the footprint about the centre of the entire page.
			if i == 1 {
				r.Box.X = .5
			}
			if i == 2 {
				r.Box.Y = .5
			}
		}
		for _, row := range sharedReports(t, rooms) {
			if row.Status != "ready" {
				t.Errorf("wall %s: %+v", paperSides[i], row)
			}
		}
		for j := range rooms {
			s := &rooms[j].Shared[0]
			s.Start, s.End = s.End, s.Start
		}
		for _, row := range sharedReports(t, rooms) {
			if row.Status != "conflict" || row.Guidance != "" {
				t.Errorf("reversed %s: %+v", paperSides[i], row)
			}
		}
	}
}

func TestSharedRunMalformedBatch(t *testing.T) {
	base, _ := json.Marshal(sharedTestRooms(t))
	for _, tc := range []struct{ from, to string }{
		{`"id":"run1"`, `"id":"run01"`}, {`"id":"run1"`, `"id":"run1 乱写"`},
		{`"kind":"counter"`, `"kind":"free"`}, {`"from_kind":"cooktop"`, `"from_kind":"free"`},
		{`"to_room":"D1P1R2"`, `"to_room":"D1P2R1"`}, {`"to_room":"D1P1R2"`, `"to_room":"D1P1R1"`},
		{`"from_room":"D1P1R1"`, `"from_room":"D1P1R5"`}, {`"width":1000`, `"width":0`},
		{`"height":800`, `"height":100001`}, {`[150,70]`, `[-1,70]`}, {`[150,70]`, `[150]`},
		{`[150,70]`, `[150,70,20]`}, {`[150,70]`, `[150,70.5]`}, {`[750,70]`, `[1000,70]`},
		{sharedExample, sharedExample + "," + sharedExample},
		{sharedExample, sharedExample + "," + strings.Replace(sharedExample, "run1", "run2", 1)},
	} {
		payload := strings.Replace(string(base), tc.from, tc.to, 1)
		got, err := CheckRoomPreflight(context.Background(), []byte(payload))
		if !errors.Is(err, ErrToolResultInvalid) || got != nil {
			t.Errorf("accepted %s: %+v %v", tc.to, got, err)
		}
	}
}

func TestSharedRunProtectsBothEnds(t *testing.T) {
	for _, tc := range []string{"absent", "unpaired", "different endpoint", "different anchor", "different id", "wrong room", "tilted", "no connection", "wrong connection", "blind wall", "no anchor", "wrong anchor wall", "missing shot", "unproven support", "duplicate page id"} {
		t.Run(tc, func(t *testing.T) {
			rooms := sharedTestRooms(t)
			b := &rooms[1]
			switch tc {
			case "absent":
				rooms = rooms[:1]
			case "unpaired":
				b.Shared = nil
			case "different endpoint":
				b.Shared[0].End[0]++
			case "different anchor":
				b.Shared[0].ToKind = "cabinet"
			case "different id":
				b.Shared[0].ID = "run2"
			case "wrong room":
				for i := range rooms {
					rooms[i].Shared[0].End[0] = 300
				}
			case "tilted":
				for i := range rooms {
					rooms[i].Shared[0].End[1]++
				}
			case "no connection":
				for i := range rooms {
					rooms[i].Plan.Neighbors = nil
					rooms[i].Shot.Neighbors = nil
				}
			case "wrong connection":
				b.Plan.Neighbors[0].Wall = "b"
			case "blind wall":
				rooms[0].Plan.Walls[1] = "solid"
				rooms[0].Shot.Walls[1] = "solid"
				b.Plan.Walls[3] = "solid"
				b.Shot.Walls[3] = "solid"
			case "no anchor":
				b.Plan.Anchors[0].Kind = "desk"
				b.Shot.Anchors[0].Kind = "desk"
			case "wrong anchor wall":
				b.Plan.Anchors[0].Wall = "b"
				b.Shot.Anchors[0].Wall = "right"
			case "missing shot":
				b.Shot.Anchors = []roomAnchor{}
			case "unproven support":
				b.Plan.Walls[0] = "open"
				b.Shot.Walls[0] = "open"
			case "duplicate page id":
				raw, _ := json.Marshal(rooms)
				var others []preflightRoom
				if err := json.Unmarshal([]byte(strings.ReplaceAll(string(raw), "D1P1", "D1P2")), &others); err != nil {
					t.Fatal(err)
				}
				rooms = append(rooms, others...)
			}
			for _, row := range sharedReports(t, rooms) {
				if row.Status == "ready" || row.Guidance != "" || !slices.ContainsFunc(row.Issues, func(i RoomPreflightIssue) bool { return strings.HasPrefix(i.Code, "shared_") }) {
					t.Fatal(row)
				}
			}
		})
	}
}

func TestSharedRunDistinctComponentsPreserveIssues(t *testing.T) {
	rooms := sharedTestRooms(t)
	for i := range rooms {
		for j, kind := range []string{"cabinet", "window_band"} {
			s := rooms[i].Shared[0]
			s.ID, s.Kind = []string{"run2", "run3"}[j], kind
			rooms[i].Shared = append(rooms[i].Shared, s)
		}
	}
	for _, row := range sharedReports(t, rooms) {
		for _, s := range []string{"台面", "柜体", "窗带"} {
			if strings.Count(row.Guidance, s) != 1 {
				t.Fatal(row)
			}
		}
	}
	rooms[0].Shot.Walls[2] = "void"
	rooms[1].Shot.Walls[2] = "unknown"
	got := sharedReports(t, rooms)
	if got[0].Status != "conflict" || got[0].Issues[0].Code != "wall_type" || got[1].Status != "review" || got[1].Issues[0].Code != "wall_unknown" {
		t.Fatal(got)
	}
}

func sharedTestViews() []geometryRoom {
	a, b := sampleReview(), sampleReview()
	b.ID = "D1P1R2"
	b.Box.X = .5
	a.Facts[0] = sampleObservation("厨房视角", "延至餐桌后方", "止于灶台右侧")
	b.Facts[0] = sampleObservation("餐厅视角", "延至餐桌后方", "止于灶台右侧")
	a.Facts[0].SharedID, b.Facts[0].SharedID = "run1", "run1"
	return []geometryRoom{a, b}
}

func TestSharedGeometryViews(t *testing.T) {
	for _, tc := range []struct{ name, status, reason string }{
		{"both short", "conflict", "shared_shortened"},
		{"different views", "conflict", "shared_view_disagreement"},
		{"occluded", "unknown", "shared_unconfirmed"},
		{"different plans", "unknown", "shared_plan_disagreement"},
		{"same difference", "conflict", "shared_difference"},
		{"same endpoint", "conflict", "shared_difference"},
		{"match", "match", "shared_agreement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rooms := sharedTestViews()
			a, b := &rooms[0].Facts[0], &rooms[1].Facts[0]
			switch tc.name {
			case "different views":
				b.Render, b.Review = b.Plan, b.Plan
			case "occluded":
				b.Review = "X"
			case "different plans":
				b.Plan, b.Survey = "至窗边", "至窗边"
			case "same endpoint":
				for _, f := range []*geometryFact{a, b} {
					f.Render, f.Review = "止于餐桌后方", "止于餐桌后方"
				}
			case "same difference":
				for _, f := range []*geometryFact{a, b} {
					f.Plan, f.Survey, f.Render, f.Review = "有窗", "有窗", "无窗", "无窗"
				}
			case "match":
				for _, f := range []*geometryFact{a, b} {
					f.Render, f.Review = f.Plan, f.Plan
				}
			}
			raw, _ := json.Marshal(rooms)
			got, err := ReviewRoomGeometry(context.Background(), raw)
			if err != nil || len(got) != 2 {
				t.Fatal(err, got)
			}
			for i, row := range got {
				want := compareGeometry(rooms[i].Facts[0])
				if len(row.Shared) != 1 || len(row.Checks) != 1 || row.Checks[0] != want || row.Verdict != want.Status {
					t.Fatal(row)
				}
				s := row.Shared[0]
				if s.ID != "run1" || s.Status != tc.status || s.Reason != tc.reason || !slices.Equal(s.Rooms, []string{rooms[0].ID, rooms[1].ID}) {
					t.Fatal(s)
				}
			}
		})
	}
}

func TestSharedGeometryInvalidPair(t *testing.T) {
	for _, tc := range []string{"orphan", "unexpected id", "duplicate", "cross page", "furniture", "relative"} {
		rooms := sharedTestViews()
		b := &rooms[1]
		switch tc {
		case "orphan":
			b.Facts[0].SharedID = ""
		case "unexpected id":
			rooms[0].Facts[0].SharedID = "wrong id"
			b.Facts[0].SharedID = "wrong id"
		case "duplicate":
			f := b.Facts[0]
			f.Key = "重复"
			b.Facts = append(b.Facts, f)
		case "cross page":
			b.ID, b.PlanID = "D1P2R1", "D1P2"
		case "furniture":
			b.Facts[0].Kind = "furniture"
		case "relative":
			b.Facts[0].Facing = "上"
		}
		raw, _ := json.Marshal(rooms)
		got, err := ReviewRoomGeometry(context.Background(), raw)
		if !errors.Is(err, ErrToolResultInvalid) || got != nil {
			t.Errorf("%s: %+v %v", tc, got, err)
		}
	}
}

func TestSharedGeometryExplicitGroupsOnly(t *testing.T) {
	rooms := sharedTestViews()
	c := sampleReview()
	c.ID = "D1P1R3"
	c.Facts[0] = rooms[0].Facts[0]
	rooms = append(rooms, c)
	for i := range rooms {
		f := sampleObservation("相同名称", "有窗", "有窗")
		rooms[i].Facts = append(rooms[i].Facts, f)
		if i != 1 {
			f.Key = "另一构件"
			f.SharedID = "run2"
			rooms[i].Facts = append(rooms[i].Facts, f)
		}
	}
	raw, _ := json.Marshal(rooms)
	got, err := ReviewRoomGeometry(context.Background(), raw)
	if err != nil || len(got) != 3 {
		t.Fatal(err, got)
	}
	for i, row := range got {
		if len(row.Shared) == 0 || len(row.Shared[0].Rooms) != 3 || row.Shared[0].Status != "conflict" || row.Verdict != "conflict" {
			t.Fatal(row)
		}
		if i == 1 {
			if len(row.Shared) != 1 {
				t.Fatal(row)
			}
		} else if len(row.Shared) != 2 || row.Shared[1].ID != "run2" || row.Shared[1].Status != "match" || !slices.Equal(row.Shared[1].Rooms, []string{rooms[0].ID, rooms[2].ID}) {
			t.Fatal(row)
		}
	}
}

func TestSharedRunNotOnAnotherSideOfPage(t *testing.T) {
	rooms := sharedTestRooms(t)
	for i := range rooms {
		rooms[i].Shared[0].Start[1] = 799
		rooms[i].Shared[0].End[1] = 799
	}
	for _, r := range sharedReports(t, rooms) {
		if r.Status == "ready" {
			t.Error("wrong page position accepted")
		}
	}
}
