package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

const preflightExample = `{"id":"D1P1R1","plan_id":"D1P1","label_sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","page_sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","box":{"x":0,"y":0.2,"width":0.3,"height":0.4},"facing":"b","plan":{"walls":["solid","solid","solid","open"],"anchors":[{"kind":"window","wall":"a","count":1},{"kind":"bed","wall":"b","count":1}]},"shot":{"walls":["solid","solid","open","solid"],"anchors":[{"kind":"bed","wall":"front","count":1},{"kind":"window","wall":"left","count":1}]}}`

func runRoomPreflight(t *testing.T, rooms ...string) []RoomPreflightReport {
	t.Helper()
	got, err := CheckRoomPreflight(context.Background(), []byte("["+strings.Join(rooms, ",")+"]"))
	if err != nil || len(got) != len(rooms) {
		t.Fatalf("unexpected batch: %v %v", got, err)
	}
	return got
}
func TestRoomPreflightProjection(t *testing.T) {
	for _, tc := range []struct{ from, to, status, reason string }{
		{"", "", "ready", ""},
		{`"wall":"left"`, `"wall":"right"`, "conflict", "anchor_side"},
		{`"wall":"left"`, `"wall":"unknown"`, "review", "anchor_unknown"},
		{`"wall":"front","count":1`, `"wall":"front","count":2`, "conflict", "anchor_count"},
		{`"open","solid"`, `"void","solid"`, "conflict", "wall_type"},
		{`"open","solid"`, `"unknown","solid"`, "review", "wall_unknown"},
		{`,{"kind":"window","wall":"left","count":1}`, "", "conflict", "anchor_missing"},
		{`"wall":"left"`, `"wall":"left","position":"end"`, "review", "position_unknown"},
		{`"facing":"b"`, `"facing":"b","must_show":["door"]`, "conflict", "camera_missing"},
		{`"facing":"b"`, `"facing":"b","must_show":["bed"]`, "ready", ""},
		{`"facing":"b"`, `"facing":"unknown"`, "review", "camera_unknown"},
	} {
		got := runRoomPreflight(t, strings.Replace(preflightExample, tc.from, tc.to, 1))[0]
		raw, _ := json.Marshal(got.Issues)
		if got.Status != tc.status || !strings.Contains(string(raw), tc.reason) || (got.Guidance != "") != (tc.status == "ready") {
			t.Errorf("%s: %+v", tc.to, got)
		}
		if got.Status == "ready" && (!strings.Contains(got.Guidance, "左侧") || !strings.Contains(got.Guidance, "窗")) {
			t.Error(got.Guidance)
		}
	}
}

func TestRoomPreflightStrictBatch(t *testing.T) {
	r := preflightExample
	for _, bad := range []string{r + "," + r, r + ",{}", strings.Replace(r, `"x":0,`, "", 1), strings.Replace(r, `"facing":`, `"facing":"d","facing":`, 1), strings.Replace(r, `"facing":`, `"Facing":"d","facing":`, 1),
		strings.Replace(r, `"width":0.3`, `"width":30`, 1), strings.Replace(r, "01234567", "ZZZZZZZZ", 1), strings.Replace(r, `"b","count"`, `"b","prompt":"send","count"`, 1), strings.Replace(r, "bed", "write_tool", 1), strings.ReplaceAll(r, "D1P1", "D1P01"), strings.Replace(r, "front", "a", 1), strings.Replace(r, `"count":1`, `"count":0`, 1),
		r + "," + strings.Replace(strings.Replace(r, "D1P1R1", "D1P1R2", 1), "01234567", "11234567", 1)} {
		if got, err := CheckRoomPreflight(context.Background(), []byte("["+bad+"]")); err == nil || got != nil {
			t.Errorf("accepted invalid batch %s", bad)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := CheckRoomPreflight(ctx, []byte("["+r+"]")); err != context.Canceled || got != nil {
		t.Error(err, got)
	}
}

func TestRoomPreflightPageMeasurements(t *testing.T) {
	r := preflightExample
	r2 := strings.Replace(r, "D1P1R1", "D1P1R2", 1)
	for _, tc := range []struct {
		total  string
		status string
	}{{"10000", "ready"}, {"9900", "conflict"}} {
		with := strings.ReplaceAll(r, `"walls":`, `"chain":{"parts_mm":[2000,8000],"total_mm":`+tc.total+`},"walls":`)
		for _, v := range runRoomPreflight(t, with, r2) {
			if v.Status != tc.status {
				t.Errorf("inconsistent page decision %+v", v)
			}
		}
	}
}

func TestRoomPreflightAdjacent(t *testing.T) {
	with := func(r, plan, shot, to string) string {
		r = strings.Replace(r, `"plan":{`, `"plan":{"neighbors":[{"wall":"`+plan+`","id":"`+to+`"}],`, 1)
		return strings.Replace(r, `"shot":{`, `"shot":{"neighbors":[{"wall":"`+shot+`","id":"`+to+`"}],`, 1)
	}
	a := with(preflightExample, "b", "front", "D1P1R2")
	b := strings.Replace(preflightExample, "D1P1R1", "D1P1R2", 1)
	if v := runRoomPreflight(t, a)[0]; v.Status != "review" {
		t.Fatal(v)
	}
	for _, v := range runRoomPreflight(t, a, with(b, "d", "back", "D1P1R1")) {
		if v.Status != "conflict" {
			t.Fatal(v)
		}
	}
	a = strings.ReplaceAll(preflightExample, "window", "door")
	b = strings.NewReplacer("window", "door", `"wall":"a"`, `"wall":"c"`, `"wall":"left"`, `"wall":"right"`).Replace(b)
	for _, v := range runRoomPreflight(t, with(a, "a", "left", "D1P1R2"), with(b, "c", "right", "D1P1R1")) {
		if v.Status != "ready" {
			t.Fatal(v)
		}
	}
}

func TestRoomPreflightSharedWallRequiresOrder(t *testing.T) {
	same := strings.NewReplacer(`"wall":"a"`, `"wall":"b"`, `"wall":"left"`, `"wall":"front"`).Replace(preflightExample)
	if v := runRoomPreflight(t, same)[0]; v.Status != "review" {
		t.Fatalf("missing order permitted: %+v", v)
	}
	positioned := strings.NewReplacer(`"kind":"bed"`, `"kind":"bed","position":"end"`, `"kind":"window"`, `"kind":"window","position":"start"`).Replace(same)
	if v := runRoomPreflight(t, positioned)[0]; v.Status != "ready" {
		t.Fatal(v)
	}
	reversed := strings.Replace(positioned, `"position":"start"`, `"position":"end"`, 1)
	if v := runRoomPreflight(t, reversed)[0]; v.Status != "conflict" || v.Issues[0].Code != "anchor_position" {
		t.Fatal(v)
	}
}

func TestRoomPreflightCameraAndRepeatedObject(t *testing.T) {
	for _, tc := range []struct {
		face, window, bed string
		walls             []string
	}{
		{"a", "front", "right", []string{"solid", "solid", "solid", "open"}},
		{"b", "left", "front", []string{"solid", "solid", "open", "solid"}},
		{"c", "back", "left", []string{"solid", "open", "solid", "solid"}},
		{"d", "right", "back", []string{"open", "solid", "solid", "solid"}},
	} {
		var r preflightRoom
		if err := json.Unmarshal([]byte(preflightExample), &r); err != nil {
			t.Fatal(err)
		}
		r.Facing = tc.face
		r.Shot.Walls = tc.walls
		r.Shot.Anchors[0].Wall = tc.bed
		r.Shot.Anchors[1].Wall = tc.window
		r.MustShow = []string{"bed"}
		raw, _ := json.Marshal(r)
		v := runRoomPreflight(t, string(raw))[0]
		if (v.Status == "ready") != (tc.bed != "back") {
			t.Fatal(tc.face, v)
		}
	}
	repeated := strings.Replace(preflightExample, `"anchors":[`, `"anchors":[{"kind":"window","wall":"c","count":1},`, 1)
	if v := runRoomPreflight(t, repeated)[0]; v.Status != "conflict" || len(v.Issues) != 1 || v.Issues[0].Expected != "right" {
		t.Fatal(v)
	}
}

func TestRoomPreflightNeighborNeedsDoorAndReverseShot(t *testing.T) {
	a := strings.Replace(preflightExample, `"plan":{`, `"plan":{"neighbors":[{"wall":"a","id":"D1P1R2"}],`, 1)
	a = strings.Replace(a, `"shot":{`, `"shot":{"neighbors":[{"wall":"left","id":"D1P1R2"}],`, 1)
	b := strings.Replace(preflightExample, "D1P1R1", "D1P1R2", 1)
	b = strings.Replace(b, `"plan":{`, `"plan":{"neighbors":[{"wall":"c","id":"D1P1R1"}],`, 1)
	for _, v := range runRoomPreflight(t, a, b) {
		if v.Status == "ready" {
			t.Fatal("blind wall or missing reverse link accepted", v)
		}
	}
}

func TestRoomPreflightImpreciseAndHidden(t *testing.T) {
	hidden := strings.NewReplacer(`"wall":"b"`, `"wall":"d"`, `"wall":"front"`, `"wall":"back"`).Replace(preflightExample)
	if v := runRoomPreflight(t, hidden)[0]; v.Status == "ready" {
		t.Error("all main fixtures behind camera", v)
	}
	close := strings.NewReplacer(`"wall":"a"`, `"wall":"b"`, `"wall":"left"`, `"wall":"front"`, `"kind":"window"`, `"kind":"sink","position":"start"`, `"kind":"bed"`, `"kind":"cooktop","position":"start"`).Replace(preflightExample)
	if v := runRoomPreflight(t, close)[0]; v.Status != "review" {
		t.Error("uncertain order", v)
	}
	near := strings.Replace(close, `"position":"start"`, `"position":"middle"`, 1)
	if v := runRoomPreflight(t, near)[0]; v.Status != "review" {
		t.Error("nearby thirds are an estimation issue", v)
	}
}

func TestRoomPreflightSharedPassage(t *testing.T) {
	room := func(id, wall, side string, neighbors ...string) preflightRoom {
		var r preflightRoom
		if err := json.Unmarshal([]byte(preflightExample), &r); err != nil {
			t.Fatal(err)
		}
		r.ID = id
		r.Plan.Anchors[0] = roomAnchor{Kind: "door", Wall: wall, Count: 1}
		r.Shot.Anchors[1] = roomAnchor{Kind: "door", Wall: side, Count: 1}
		for _, n := range neighbors {
			r.Plan.Neighbors = append(r.Plan.Neighbors, roomNeighbor{ID: n, Wall: wall})
			r.Shot.Neighbors = append(r.Shot.Neighbors, roomNeighbor{ID: n, Wall: side})
		}
		return r
	}
	check := func(rooms ...preflightRoom) {
		t.Helper()
		data, _ := json.Marshal(rooms)
		results, err := CheckRoomPreflight(context.Background(), data)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range results {
			if v.Status == "ready" {
				t.Error("unconfirmed passage", v.ID)
			}
		}
	}
	a := room("D1P1R1", "a", "left", "D1P1R2")
	for _, mode := range []string{"missing", "count", "wall", "position", "extra-link"} {
		b := room("D1P1R2", "c", "right", "D1P1R1")
		switch mode {
		case "missing":
			b.Shot.Anchors = b.Shot.Anchors[:1]
		case "count":
			b.Shot.Anchors[1].Count++
		case "wall":
			b.Shot.Walls[1] = "void"
		case "extra-link":
			b.Shot.Neighbors = append(b.Shot.Neighbors, roomNeighbor{ID: "D1P1R3", Wall: "right"})
		case "position":
			b.Shot.Anchors[1].Position = "unknown"
		}
		check(a, b)
	}
	check(room("D1P1R1", "a", "left", "D1P1R2", "D1P1R3"), room("D1P1R2", "c", "right", "D1P1R1"), room("D1P1R3", "c", "right", "D1P1R1"))
}
