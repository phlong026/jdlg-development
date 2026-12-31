package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

const cameraExample = `{"polygon":[[0,0],[120,0],[120,100],[0,100]],"origins":[[20,80],[20,50],[25,50]],"fov":90,"targets":[{"kind":"bed","wall":"b","point":[100,55],"required":true},{"kind":"window","wall":"a","point":[80,0],"required":false}]}`

func withRoomCamera(room, camera string) string {
	return strings.TrimSuffix(room, "}") + `,"camera":` + camera + "}"
}

func TestRoomCameraChoosesWidestCoverageThenFirst(t *testing.T) {
	r := runRoomPreflight(t, withRoomCamera(preflightExample, cameraExample))[0]
	raw, _ := json.Marshal(r)
	for _, part := range []string{`"status":"ready"`, `"origin":[20,50]`, `"facing":"b"`, `"fov":90`, `"side":"right","visibility":"visible"`, `"side":"left","visibility":"visible"`, "像素", "90°", "床", "窗"} {
		if !strings.Contains(string(raw), part) {
			t.Fatalf("missing %q in %s", part, raw)
		}
	}
}

func TestRoomCameraRequiredBeforeCoverage(t *testing.T) {
	room := strings.NewReplacer(`"wall":"a","count":1`, `"wall":"a","count":2`, `"wall":"left","count":1`, `"wall":"left","count":2`).Replace(preflightExample)
	c := strings.NewReplacer(`[20,80],[20,50],[25,50]`, `[20,10],[20,90]`, `[100,55]`, `[80,90]`, `[80,0],"required":false}`, `[80,0],"required":false},{"kind":"window","wall":"a","point":[60,0],"required":false}`).Replace(cameraExample)
	// Both viewpoints see a fixture. Only the second sees the required bed.
	room = strings.ReplaceAll(room, `"anchors":[`, `"anchors":[{"kind":"chair","wall":"center","count":1},`)
	c = strings.Replace(c, `"targets":[`, `"targets":[{"kind":"chair","wall":"center","point":[70,50],"required":false},`, 1)
	for _, must := range []bool{false, true} {
		if must {
			room = strings.Replace(room, `"facing":"b"`, `"facing":"b","must_show":["bed"]`, 1)
			c = strings.Replace(c, "true", "false", 1)
		}
		v := runRoomPreflight(t, withRoomCamera(room, c))[0]
		if v.Status != "ready" || v.Camera.Origin != (cameraPoint{20, 90}) || !v.Camera.visible("bed") || v.Camera.visible("window") || !strings.Contains(v.Guidance, "不得强行入镜") {
			t.Fatalf("must %v: %+v", must, v)
		}
	}
}

func TestRoomCameraVisibility(t *testing.T) {
	base := strings.Replace(cameraExample, `[20,80],[20,50],[25,50]`, `[20,50]`, 1)
	for _, tc := range []struct{ name, point, blockers, want string }{
		{"aligned", "[100,50]", "", "visible"},
		{"fov-edge", "[60,90]", "", "visible"},
		{"off-axis", "[59,90]", "", "outside_fov"},
		{"side", "[20,70]", "", "outside_fov"},
		{"behind", "[10,70]", "", "behind"},
		{"partition", "[100,50]", "[[60,20],[60,90]]", "occluded"},
		{"segment-end", "[100,50]", "[[60,20],[60,50]]", "occluded"},
		{"collinear", "[100,50]", "[[50,50],[80,50]]", "occluded"},
		{"past-target", "[100,50]", "[[110,20],[110,90]]", "visible"},
		{"behind-origin", "[100,50]", "[[10,20],[10,90]]", "visible"},
		{"boundary-target", "[120,50]", "[[60,70],[60,100]]", "visible"},
		{"notch", "[100,50]", "", "occluded"},
		{"grazing", "[100,50]", "", "occluded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := strings.Replace(base, "[100,55]", tc.point, 1)
			if tc.blockers != "" {
				c = strings.Replace(c, `"fov"`, `"blockers":[`+tc.blockers+`],"fov"`, 1)
			}
			if tc.name == "notch" || tc.name == "grazing" {
				indent := "[50,60],[70,60]"
				if tc.name == "grazing" {
					indent = "[60,50]"
				}
				c = strings.Replace(c, "[120,0]", "[50,0],"+indent+",[70,0],[120,0]", 1)
			}
			v := runRoomPreflight(t, withRoomCamera(preflightExample, c))[0]
			if v.Camera == nil || v.Camera.Targets[0].Visibility != tc.want || (v.Status == "ready") != (tc.want == "visible") || (v.Guidance != "") != (v.Status == "ready") {
				t.Fatalf("%+v camera=%+v", v, v.Camera)
			}
		})
	}
}

func TestRoomCameraReviewAndConflict(t *testing.T) {
	for _, tc := range []struct{ name, room, camera, status string }{
		{"no-origin", preflightExample, strings.Replace(cameraExample, `[20,80],[20,50],[25,50]`, "", 1), "review"},
		{"no-target", preflightExample, strings.Split(cameraExample, `"targets"`)[0] + `"targets":[]}`, "review"},
		{"no-coverage", preflightExample, strings.NewReplacer("true", "false", `[20,80],[20,50],[25,50]`, `[110,50]`).Replace(cameraExample), "review"},
		{"incomplete-count", strings.NewReplacer(`"wall":"a","count":1`, `"wall":"a","count":2`, `"wall":"left","count":1`, `"wall":"left","count":2`).Replace(preflightExample), cameraExample, "review"},
		{"must-show-omitted", strings.Replace(preflightExample, `"facing":"b"`, `"facing":"b","must_show":["window"]`, 1), strings.Split(cameraExample, `,{"kind":"window"`)[0] + `]}`, "review"},
		{"known-conflict", strings.Replace(preflightExample, `"wall":"left"`, `"wall":"right"`, 1), strings.Replace(cameraExample, `[20,80],[20,50],[25,50]`, "", 1), "conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := runRoomPreflight(t, withRoomCamera(tc.room, tc.camera))[0]
			if v.Status != tc.status || v.Guidance != "" || len(v.Issues) == 0 {
				t.Fatal(v)
			}
		})
	}
}

func TestRoomCameraMalformedRejectsWholeBatch(t *testing.T) {
	room := strings.Replace(preflightExample, "D1P1R1", "D1P1R2", 1)
	for _, tc := range []struct{ from, to string }{
		{`"fov":90`, `"fov":0`}, {`"fov":90`, `"fov":180`}, {`"fov":90`, `"fov":90.5`},
		{`"origins":[[20,80],[20,50],[25,50]]`, `"origins":null`},
		{`"required":false`, `"required":null`}, {`,"required":false`, ""},
		{"[20,80]", "[20]"}, {"[20,80]", "[20,80,1]"}, {"[20,80]", "[20,50]"},
		{"[20,80]", "[0,80]"}, {"[20,80]", "[121,80]"}, {"[20,80]", "[100,55]"},
		{"[100,55]", "[125,50]"}, {"[100,55]", "[80,0]"}, {"[120,100]", "[100001,100]"},
		{"[0,100]", "[-1,100]"}, {"[0,100]", "[0,100],[0,0]"}, {"[120,0],[120,100]", "[120,100],[120,0]"},
		{"[120,0]", "[120,0],[80,0]"}, {"[120,100],[0,100]", "[40,0]"},
		{`"kind":"bed"`, `"kind":"sofa"`}, {`"wall":"b"`, `"wall":"c"`},
		{`"targets":[`, `"targets":[{"kind":"bed","wall":"b","point":[99,54],"required":true},`},
		{`"fov"`, `"blockers":[[[10,10],[10,10]]],"fov"`},
		{`"fov"`, `"blockers":[[[10,10],[130,30]]],"fov"`},
		{`"fov"`, `"blockers":[[[10,10],[10,90]],[[10,90],[10,10]]],"fov"`},
		{`"fov"`, `"blockers":[[[20,10],[20,90]]],"fov"`},
		{`"fov"`, `"blockers":[[[20,10]]],"fov"`},
	} {
		c := strings.Replace(cameraExample, tc.from, tc.to, 1)
		raw := "[" + preflightExample + "," + withRoomCamera(room, c) + "]"
		if got, err := CheckRoomPreflight(context.Background(), []byte(raw)); err == nil || got != nil {
			t.Errorf("accepted malformed camera %s", c)
		}
	}
}

func TestRoomCameraFourDirections(t *testing.T) {
	for i, face := range paperSides {
		c := roomCamera{Polygon: []cameraPoint{{0, 0}, {0, 100000}, {100000, 100000}, {100000, 0}}, FOV: 90}
		p := cameraPoint{50000, 50000}
		for _, tc := range []struct {
			point            cameraPoint
			side, visibility string
		}{
			{cameraPoint{10000, 0}, "left", "visible"},
			{cameraPoint{50000, 0}, "center", "visible"},
			{cameraPoint{90000, 0}, "right", "visible"},
			{cameraPoint{50000, 100000}, "center", "behind"},
		} {
			point := tc.point
			for j := 0; j < i; j++ {
				point = cameraPoint{100000 - point[1], point[0]}
			}
			o := c.observe(p, i, roomCameraTarget{Point: point})
			if o.Side != tc.side || o.Visibility != tc.visibility {
				t.Errorf("facing %q at %v: %+v", face, point, o)
			}
		}
	}
}

func TestRoomCameraBoundsAndConcaveSegments(t *testing.T) {
	var r preflightRoom
	if err := json.Unmarshal([]byte(withRoomCamera(preflightExample, cameraExample)), &r); err != nil {
		t.Fatal(err)
	}
	c := r.Camera
	c.Polygon = []cameraPoint{{0, 0}, {50, 0}, {50, 60}, {70, 60}, {70, 0}, {120, 0}, {120, 100}, {0, 100}}
	for _, tc := range []struct {
		a, b  cameraPoint
		valid bool
	}{
		{cameraPoint{0, 90}, cameraPoint{120, 90}, true},
		{cameraPoint{0, 30}, cameraPoint{120, 30}, false},
		{cameraPoint{50, 30}, cameraPoint{70, 30}, false},
		{cameraPoint{60, 50}, cameraPoint{70, 80}, false},
		{cameraPoint{50, 30}, cameraPoint{50, 50}, false},
	} {
		c.Blockers = &[][2]cameraPoint{{tc.a, tc.b}}
		if c.valid(r) != tc.valid {
			t.Errorf("unexpected blocker validation %v", tc)
		}
	}
	c.Blockers = &[][2]cameraPoint{}
	if !c.valid(r) {
		t.Fatal("empty blocker array must be allowed")
	}
	small := *c
	for i := 0; i < 4; i++ {
		large := small
		switch i {
		case 0:
			large.Polygon = make([]cameraPoint, 65)
		case 1:
			large.Origins = make([]cameraPoint, 17)
		case 2:
			large.Targets = make([]roomCameraTarget, 33)
		case 3:
			blocks := make([][2]cameraPoint, 33)
			large.Blockers = &blocks
		}
		if large.valid(r) {
			t.Errorf("oversized input %d accepted", i)
		}
	}
}

func TestRoomCameraSharedLaundryFootprint(t *testing.T) {
	r := orderFixture(t)
	r.Plan.Anchors = []roomAnchor{{"washer", "b", 1, "start"}, {"dryer", "b", 1, "start"}}
	r.Shot.Anchors = []roomAnchor{{"washer", "front", 1, "start"}, {"dryer", "front", 1, "start"}}
	c := `{"polygon":[[0,0],[120,0],[120,100],[0,100]],"origins":[[20,50]],"fov":90,"targets":[{"kind":"washer","wall":"b","point":[100,35],"required":true},{"kind":"dryer","wall":"b","point":[100,35],"required":false}]}`
	const together = `{"wall":"b","layout":[["washer","dryer"]],"verify":[["washer","dryer"]]}`
	const apart = `{"wall":"b","layout":[["washer"],["dryer"]],"verify":[["washer"],["dryer"]]}`
	for _, tc := range []struct{ order, camera, status string }{
		{together, c, "ready"},
		{"", c, "review"},
		{apart, c, "review"},
		{together, strings.Replace(c, "[100,35]", "[100,20]", 1), "review"},
	} {
		v := runRoomPreflight(t, withRoomCamera(withOrder(t, r, tc.order), tc.camera))[0]
		if v.Status != tc.status || strings.Contains(v.Guidance, "叠放") {
			t.Errorf("%s: %+v", tc.order, v)
		}
	}
}

func TestRoomCameraGuidanceKeepsPhysicalWall(t *testing.T) {
	// With an offset lens a point can project across the optical axis.
	// Its image coordinate must never be used to reassign its physical wall.
	c := strings.NewReplacer("[20,80],[20,50],[25,50]", "[20,50]", "[80,0]", "[80,60]", "[100,55]", "[100,50]").Replace(cameraExample)
	v := runRoomPreflight(t, withRoomCamera(preflightExample, c))[0]
	if v.Status != "ready" || v.Camera.Targets[1].Side != "right" || !strings.Contains(v.Guidance, "左侧窗") || strings.Contains(v.Guidance, "画面偏右") || !strings.Contains(v.Guidance, "须入镜") {
		t.Fatalf("contradictory camera guidance: %s", v.Guidance)
	}
}

func TestRoomCameraClockwiseWallOrder(t *testing.T) {
	for i, wall := range []string{"b", "c", "d", "a"} {
		rotate := func(p cameraPoint) cameraPoint {
			for k := 0; k < i; k++ {
				p = cameraPoint{120 - p[1], p[0]}
			}
			return p
		}
		for _, tc := range []struct {
			name            string
			withGroups      bool
			window, cooktop cameraPoint
			want            string
		}{
			{"reversed-order", true, cameraPoint{120, 80}, cameraPoint{120, 20}, "review"},
			{"confirmed-order", true, cameraPoint{120, 20}, cameraPoint{120, 80}, "ready"},
			{"reversed-segments", false, cameraPoint{120, 80}, cameraPoint{120, 20}, "review"},
			{"no-inferred-lengths", false, cameraPoint{120, 20}, cameraPoint{120, 21}, "ready"},
		} {
			t.Run(wall+"/"+tc.name, func(t *testing.T) {
				r := orderFixture(t)
				r.Facing = wall
				for j, w := range r.Shot.Walls {
					r.Plan.Walls[(j+i+1)%4] = w
				}
				r.Plan.Anchors[0].Wall, r.Plan.Anchors[1].Wall = wall, wall
				if tc.withGroups {
					r.Orders = []roomWallOrder{{Wall: wall, Layout: [][]string{{"window"}, {"cooktop"}}, Verify: [][]string{{"window"}, {"cooktop"}}}}
				} else {
					r.Shot.Anchors[1].Position = "start"
					r.Plan.Anchors[1].Position = "end"
				}
				r.Camera = &roomCamera{Polygon: []cameraPoint{{0, 0}, {120, 0}, {120, 120}, {0, 120}}, Origins: []cameraPoint{rotate(cameraPoint{20, 50})}, FOV: 90, Targets: []roomCameraTarget{
					{"cooktop", wall, rotate(tc.cooktop), true},
					{"window", wall, rotate(tc.window), true},
				}}
				v := runRoomPreflight(t, string(mustJSON(t, r)))[0]
				if v.Status != tc.want || (v.Guidance != "") != (tc.want == "ready") {
					t.Fatalf("status=%s, issues=%v, guidance=%s", v.Status, v.Issues, v.Guidance)
				}
			})
		}
	}
}

func TestRoomCameraNeedsVisibleFixture(t *testing.T) {
	var r preflightRoom
	if err := json.Unmarshal([]byte(withRoomCamera(preflightExample, cameraExample)), &r); err != nil {
		t.Fatal(err)
	}
	c := r.Camera
	c.Targets[0].Point, c.Targets[0].Required = cameraPoint{45, 90}, false
	for _, tc := range []struct {
		name    string
		origins []cameraPoint
		skipBed bool
		status  string
	}{
		{"window-only", []cameraPoint{{20, 10}}, true, "review"},
		{"bed-outside-view", []cameraPoint{{20, 10}}, false, "review"},
		{"choose-bed", []cameraPoint{{20, 10}, {20, 90}}, false, "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := *c
			view.Origins = tc.origins
			if tc.skipBed {
				view.Targets = view.Targets[1:]
			}
			r.Camera = &view
			v := runRoomPreflight(t, string(mustJSON(t, r)))[0]
			if v.Status != tc.status || (v.Guidance != "") != (tc.status == "ready") || tc.status == "ready" && !v.Camera.visible("bed") {
				t.Fatalf("status=%s, issues=%v, camera=%+v", v.Status, v.Issues, v.Camera)
			}
		})
	}
}

func TestRoomCameraAvoidsRearWallBeforeMaximizingCoverage(t *testing.T) {
	var r preflightRoom
	if err := json.Unmarshal([]byte(withRoomCamera(preflightExample, cameraExample)), &r); err != nil {
		t.Fatal(err)
	}
	r.Plan.Walls[3], r.Shot.Walls[2] = "solid", "solid"
	r.Plan.Anchors[0] = roomAnchor{Kind: "door", Wall: "d", Count: 1}
	r.Shot.Anchors[1] = roomAnchor{Kind: "door", Wall: "back", Count: 1}
	r.Camera.Origins = []cameraPoint{{20, 50}, {70, 50}}
	r.Camera.Targets = []roomCameraTarget{{"door", "d", cameraPoint{55, 50}, false}, {"bed", "b", cameraPoint{100, 50}, true}}
	v := runRoomPreflight(t, string(mustJSON(t, r)))[0]
	if v.Status != "ready" || v.Camera.Origin != (cameraPoint{70, 50}) || v.Camera.visible("door") || !v.Camera.visible("bed") {
		t.Fatalf("status=%s, issues=%v, camera=%+v", v.Status, v.Issues, v.Camera)
	}
	r.Camera.Origins = r.Camera.Origins[:1]
	if only := runRoomPreflight(t, string(mustJSON(t, r)))[0]; only.Status != "review" || only.Guidance != "" {
		t.Fatalf("back wall conflict was lost: %+v", only)
	}
}
