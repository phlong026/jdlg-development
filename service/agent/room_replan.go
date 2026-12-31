package agent

import (
	"context"
	"slices"
)

// The host binds both readings to the original pages and the frozen batch.
// A reading contains observations only. Neither reader can submit a verdict,
// a replacement layout, camera settings or text for the drawing prompt.
type roomReplanInput struct {
	Locate  constraintRead `json:"locate"`
	Confirm constraintRead `json:"confirm"`
}
type constraintRead struct {
	JambStart     *cameraPoint `json:"bath_jamb_start,omitempty"`
	JambEnd       *cameraPoint `json:"bath_jamb_end,omitempty"`
	ScreenStart   *cameraPoint `json:"desk_screen_start,omitempty"`
	ScreenEnd     *cameraPoint `json:"desk_screen_end,omitempty"`
	EntryZone     string       `json:"entry_zone,omitempty"`
	Upper         string       `json:"upper,omitempty"`
	Right         string       `json:"right,omitempty"`
	Lower         string       `json:"lower,omitempty"`
	Left          string       `json:"left,omitempty"`
	Fixture       string       `json:"fixture,omitempty"`
	Sink          string       `json:"sink,omitempty"`
	WetPartition  string       `json:"wet_partition,omitempty"`
	Door          string       `json:"door,omitempty"`
	Wardrobe      string       `json:"wardrobe,omitempty"`
	BathSide      string       `json:"bath_side,omitempty"`
	BathSegment   string       `json:"bath_segment,omitempty"`
	GymOrder      string       `json:"gym_order,omitempty"`
	Screen        string       `json:"screen,omitempty"`
	Laundry       string       `json:"laundry,omitempty"`
	BathDoor      *cameraPoint `json:"bath_door,omitempty"`
	WetDoor       *cameraPoint `json:"wet_door,omitempty"`
	CabinetPoint  *cameraPoint `json:"cabinet_point,omitempty"`
	SuiteDoor     *cameraPoint `json:"suite_door,omitempty"`
	WardrobePoint *cameraPoint `json:"wardrobe_point,omitempty"`
}

func (a constraintRead) valid() bool {
	for _, p := range []*cameraPoint{a.JambStart, a.JambEnd, a.ScreenStart, a.ScreenEnd, a.BathDoor, a.WetDoor, a.CabinetPoint, a.SuiteDoor, a.WardrobePoint} {
		if p != nil && !p.valid() {
			return false
		}
	}
	for _, edge := range a.edges() {
		if !oneOf(edge, "", "unknown", "mixed", "solid") {
			return false
		}
	}
	if a.Fixture == "empty" {
		if a.CabinetPoint != nil || a.WardrobePoint != nil || a.WetDoor != nil {
			return false
		}
		for _, fact := range []string{a.Sink, a.Wardrobe, a.GymOrder, a.Laundry, a.WetPartition} {
			if !oneOf(fact, "", "unknown") {
				return false
			}
		}
	}
	return oneOf(a.EntryZone, "", "unknown", "around_end") && oneOf(a.Fixture, "", "unknown", "empty", "cabinet") && oneOf(a.Sink, "", "unknown", "center") &&
		oneOf(a.WetPartition, "", "unknown", "internal") && oneOf(a.Door, "", "unknown", "corridor") &&
		oneOf(a.Wardrobe, "", "unknown", "left") && oneOf(a.BathSide, "", "unknown", "right") &&
		oneOf(a.BathSegment, "", "unknown", "offset") && oneOf(a.GymOrder, "", "unknown", "treadmill_first") &&
		oneOf(a.Screen, "", "unknown") && oneOf(a.Laundry, "", "unknown", "shared_left")
}
func (a constraintRead) edges() [4]string { return [4]string{a.Upper, a.Right, a.Lower, a.Left} }

type resolvedDoor struct {
	Wall         string      `json:"wall"`
	JambStart    cameraPoint `json:"jamb_start"`
	JambEnd      cameraPoint `json:"jamb_end"`
	Face         cameraPoint `json:"face"`
	PlanPosition string      `json:"plan_position"`
	ShotPosition string      `json:"shot_position"`
	Offset       bool        `json:"offset"`
}

type roomReplanReport struct {
	Door         *resolvedDoor        `json:"door,omitempty"`
	BeforeStatus string               `json:"before_status"`
	BeforeIssues []RoomPreflightIssue `json:"before_issues"`
	BeforeCamera *roomCameraResult    `json:"before_camera,omitempty"`
	Actions      []string             `json:"actions"`
	Trials       []viewTrial          `json:"trials,omitempty"`
}

// Only the solver can set these flags. The original wall readings, orders
// and thresholds stay in the input for replay. Mixed means a physical
// partition and an open path along different parts of the same side.
type resolvedLayout struct {
	door     *resolvedDoor
	study    bool
	mixed    [4]bool
	empty    bool
	wet      bool
	corridor bool
	portal   string
	offset   bool
}

func (r preflightRoom) eligible() bool {
	return r.Replan != nil && r.Camera != nil && r.Camera.Blockers != nil && len(r.Camera.Origins) > 0 && len(r.Camera.Targets) > 0 && slices.Contains(paperSides, r.Facing)
}

// One constraint pass, one bounded view search, then a fresh whole-batch
// evaluation. Never issue guidance directly from an individual proposal.
func replanRooms(ctx context.Context, rooms []preflightRoom, before []RoomPreflightReport) ([]RoomPreflightReport, error) {
	traces := make([]*roomReplanReport, len(rooms))
	byID := map[string]int{}
	for i, r := range rooms {
		byID[r.ID] = i
		if r.Replan == nil || before[i].Status == "ready" {
			continue
		}
		traces[i] = &roomReplanReport{BeforeStatus: before[i].Status, BeforeIssues: before[i].Issues, BeforeCamera: before[i].Camera, Actions: []string{}}
	}
	for i, r := range rooms {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if traces[i] == nil || !r.eligible() {
			continue
		}
		for _, n := range r.Plan.Neighbors {
			j, ok := byID[n.ID]
			if !ok || !rooms[j].eligible() {
				continue
			}
			if traces[j] != nil && i < j && resolveSharedDoor(&rooms[i], &rooms[j], n.Wall) {
				traces[i].record("shared_door:" + n.Wall)
				traces[j].record("shared_door:" + rooms[j].resolved.portal)
			}
			if rooms[i].resolveCorridor(rooms[j], n.Wall) {
				traces[i].record("suite_corridor")
			}
		}
		rooms[i].resolveLocal(traces[i])
	}
	interim, err := evaluateRooms(ctx, rooms)
	if err != nil {
		return nil, err
	}
	for i, r := range rooms {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if t := traces[i]; t != nil {
			rooms[i], t.Trials = reframeRoom(r, interim[i])
			if rooms[i].Facing != r.Facing {
				t.record("rotate:" + r.Facing + ">" + rooms[i].Facing)
			}
		}
	}
	after, err := evaluateRooms(ctx, rooms)
	if err != nil {
		return nil, err
	}
	for i := range after {
		if before[i].Status == "ready" && after[i].Status != "ready" {
			return nil, ErrToolResultInvalid
		}
		if traces[i] != nil {
			traces[i].Door = rooms[i].resolved.door
		}
		after[i].Replan = traces[i]
	}
	return after, nil
}
func (t *roomReplanReport) record(action string) { t.Actions = append(t.Actions, action) }
func samePoint(p, q *cameraPoint) bool           { return p != nil && q != nil && *p == *q }
func (r preflightRoom) singlePair(kind, wall string) bool {
	i := findAnchor(r.Plan.Anchors, kind, wall)
	j := findAnchor(r.Shot.Anchors, kind, shotSide(wall, slices.Index(paperSides, r.Facing)))
	return i >= 0 && j >= 0 && r.Plan.Anchors[i].Count == 1 && r.Shot.Anchors[j].Count == 1
}
func (r preflightRoom) hasTarget(kind, wall string) bool {
	return slices.ContainsFunc(r.Camera.Targets, func(t roomCameraTarget) bool { return t.Kind == kind && t.Wall == wall })
}

func (r *preflightRoom) resolveLocal(t *roomReplanReport) {
	a, b := r.Replan.Locate, r.Replan.Confirm
	rotation := slices.Index(paperSides, r.Facing)
	if r.studyEntry() {
		r.resolved.study = true
		t.record("desk_screen")
	}
	if a.Fixture == "empty" && b.Fixture == "empty" && findAnchor(r.Plan.Anchors, "door", "") >= 0 &&
		slices.ContainsFunc(r.Camera.Targets, func(v roomCameraTarget) bool { return v.Kind == "window" && v.Required }) &&
		!slices.ContainsFunc(r.Plan.Anchors, func(v roomAnchor) bool { return !oneOf(v.Kind, "window", "door") }) &&
		!slices.ContainsFunc(r.Shot.Anchors, func(v roomAnchor) bool { return !oneOf(v.Kind, "window", "door") }) {
		r.resolved.empty = true
		t.record("unfurnished")
	}
	if a.Fixture == "cabinet" && b.Fixture == "cabinet" && samePoint(a.CabinetPoint, b.CabinetPoint) && r.addCabinet(*a.CabinetPoint) {
		t.record("cabinet_face:d")
	}
	if a.Sink == "center" && b.Sink == "center" && r.hasTarget("sink", "center") && r.singlePair("table", "center") &&
		findAnchor(r.Shot.Anchors, "sink", "") < 0 && len(r.Shot.Anchors) < 32 {
		i := findAnchor(r.Plan.Anchors, "sink", "center")
		if i >= 0 && r.Plan.Anchors[i].Count == 1 {
			next := r.Shot
			next.Anchors = append(slices.Clone(next.Anchors), roomAnchor{Kind: "sink", Wall: "center", Count: 1})
			if next.valid(*r, shotSides) {
				r.Shot = next
				t.record("table_sink")
			}
		}
	}
	if a.GymOrder == "treadmill_first" && b.GymOrder == "treadmill_first" && r.Plan.Walls[2] == "solid" &&
		!slices.ContainsFunc(r.Orders, func(o roomWallOrder) bool { return o.Wall == "c" }) {
		order := [][]string{{"treadmill"}, {"elliptical"}}
		o := roomWallOrder{Wall: "c", Layout: order, Verify: order}
		if o.confirmed(*r, rotation) {
			r.Orders = append(slices.Clone(r.Orders), o)
			t.record("gym_order:c")
		}
	}
	for i, edge := range a.edges() {
		if edge != "mixed" || b.edges()[i] != edge {
			continue
		}
		wall := paperSides[i]
		p, q := r.Plan.Walls[i], r.Shot.Walls[(i+4-rotation)%4]
		if !oneOf(p, "unknown", "solid", "open") || !oneOf(q, "unknown", "solid", "open") || p == q && p != "unknown" {
			continue
		}
		if r.resolved.portal != wall {
			if slices.ContainsFunc(r.Plan.Neighbors, func(n roomNeighbor) bool { return n.Wall == wall }) {
				continue
			}
			if findAnchor(r.Plan.Anchors, "window", wall) >= 0 {
				continue
			}
			if findAnchor(r.Plan.Anchors, "door", wall) >= 0 {
				if wall != "c" || p != "open" || q != "solid" || !r.singlePair("door", wall) || a.WetPartition != "internal" ||
					b.WetPartition != "internal" || !samePoint(a.WetDoor, b.WetDoor) || !r.wetGap(*a.WetDoor) {
					continue
				}
				r.resolved.wet = true
				t.record("wet_partition")
			} else if p != "unknown" && q != "unknown" {
				continue
			}
		}
		r.resolved.mixed[i] = true
		t.record("mixed:" + wall)
	}
}
