package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The box identifies a room on a page. Never infer a wall, a dimension or
// a connection from it. Only a quarter-turn is supported, not perspective.
type preflightRoom struct {
	Camera       *roomCamera     `json:"camera,omitempty"`
	Shared       []sharedRun     `json:"shared,omitempty"`
	LabelSHA256  string          `json:"label_sha256"`
	PlanRevision int             `json:"plan_revision,omitempty"`
	ID           string          `json:"id"`
	PlanID       string          `json:"plan_id"`
	PageSHA256   string          `json:"page_sha256"`
	Box          analyzePlanBox  `json:"box"`
	Facing       string          `json:"facing"`
	MustShow     []string        `json:"must_show,omitempty"`
	Plan         roomLayout      `json:"plan"`
	Shot         roomLayout      `json:"shot"`
	Orders       []roomWallOrder `json:"orders,omitempty"`
}

type roomLayout struct {
	Walls     []string            `json:"walls"` // clockwise from page top or camera front
	Anchors   []roomAnchor        `json:"anchors"`
	Neighbors []roomNeighbor      `json:"neighbors,omitempty"`
	Chain     *pageDimensionChain `json:"chain,omitempty"` // one bottom span per page, copied independently
}
type roomAnchor struct {
	Kind     string `json:"kind"`
	Wall     string `json:"wall"`
	Count    int    `json:"count"`
	Position string `json:"position,omitempty"` // clockwise along the wall, invariant under rotation
}
type roomNeighbor struct {
	ID   string `json:"id"`
	Wall string `json:"wall"`
}
type pageDimensionChain struct {
	Total int   `json:"total_mm"`
	Parts []int `json:"parts_mm"`
}

type RoomPreflightReport struct {
	Camera       *roomCameraResult `json:"camera,omitempty"`
	orders       []roomWallOrder
	facing       string
	plan         roomLayout
	LabelSHA256  string               `json:"label_sha256"`
	PlanRevision int                  `json:"plan_revision,omitempty"`
	ID           string               `json:"id"`
	PlanID       string               `json:"plan_id"`
	PageSHA256   string               `json:"page_sha256"`
	Box          analyzePlanBox       `json:"box"`
	Status       string               `json:"status"`
	Issues       []RoomPreflightIssue `json:"issues"`
	Guidance     string               `json:"guidance,omitempty"`
}
type RoomPreflightIssue struct {
	Status   string `json:"status"`
	Code     string `json:"code"`
	Subject  string `json:"subject"`
	Expected string `json:"expected,omitempty"`
	Proposed string `json:"proposed,omitempty"`
}

func (r *RoomPreflightReport) flag(status, code, subject, expected, proposed string) {
	if r.Status != "conflict" {
		r.Status = status
	}
	r.Issues = append(r.Issues, RoomPreflightIssue{status, code, subject, expected, proposed})
}

var paperSides = []string{"a", "b", "c", "d"}
var shotSides = []string{"front", "right", "back", "left"}

func shotSide(wall string, rotation int) string {
	if n := slices.Index(paperSides, wall); n >= 0 {
		return shotSides[(n+4-rotation)%4]
	}
	return wall
}

func validPreflightID(id, page string) bool {
	var doc, p, r int
	n, err := fmt.Sscanf(id, "D%dP%dR%d", &doc, &p, &r)
	return err == nil && n == 3 && doc > 0 && p > 0 && p <= 500 && r > 0 && page == fmt.Sprintf("D%dP%d", doc, p) && id == page+"R"+strconv.Itoa(r)
}

func (l roomLayout) valid(room preflightRoom, sides []string) bool {
	if len(l.Walls) != 4 || l.Anchors == nil || len(l.Anchors) > 32 || len(l.Neighbors) > 12 {
		return false
	}
	for _, w := range l.Walls {
		if !oneOf(w, "solid", "open", "void", "railing", "unknown") {
			return false
		}
	}
	openings := 0
	seen := map[[2]string]bool{}
	for _, a := range l.Anchors {
		key := [2]string{a.Kind, a.Wall}
		if seen[key] || !roomBriefObject(a.Kind) || a.Count < 1 || a.Count > 16 || (oneOf(a.Kind, "door", "window") && a.Count > 8) ||
			(!slices.Contains(sides, a.Wall) && !oneOf(a.Wall, "unknown", "center")) ||
			(a.Wall == "center" && (oneOf(a.Kind, "door", "window") || a.Position != "")) ||
			!oneOf(a.Position, "", "start", "middle", "end", "unknown") {
			return false
		}
		if oneOf(a.Kind, "door", "window") {
			openings++
		}
		seen[key] = true
	}
	if openings > 12 || len(l.Anchors)-openings > 16 {
		return false
	}
	ids := map[string]bool{}
	for _, link := range l.Neighbors {
		if ids[link.ID] || link.ID == room.ID || !validPreflightID(link.ID, room.PlanID) || !slices.Contains(sides, link.Wall) {
			return false
		}
		ids[link.ID] = true
	}
	if c := l.Chain; c != nil {
		if c.Total < 1 || c.Total > 1000000 || len(c.Parts) < 2 || len(c.Parts) > 32 {
			return false
		}
		for _, v := range c.Parts {
			if v < 1 || v > 1000000 {
				return false
			}
		}
	}
	return true
}

func (r preflightRoom) valid() bool {
	b := r.Box
	if !validPreflightID(r.ID, r.PlanID) || validProposalRoomBox(&b) == nil || b.X+b.Width > 1.000001 || b.Y+b.Height > 1.000001 ||
		r.PlanRevision < 0 ||
		(!slices.Contains(paperSides, r.Facing) && r.Facing != "unknown") || len(r.MustShow) > 8 {
		return false
	}
	for _, hash := range []string{r.PageSHA256, r.LabelSHA256} {
		if len(hash) != 64 || hash != strings.ToLower(hash) {
			return false
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return false
		}
	}
	for i, k := range r.MustShow {
		if !roomBriefObject(k) || slices.Contains(r.MustShow[:i], k) {
			return false
		}
	}
	return r.Plan.valid(r, paperSides) && r.Shot.valid(r, shotSides) && r.validOrders() &&
		r.validShared() && (r.Camera == nil || r.Camera.valid(r))
}

// CheckRoomPreflight consumes trusted, frozen inputs, never a model's verdict.
// Malformed batches have no partial outputs. A ready report concerns topology
// only, and cannot authorize a draw or attest to real-world measurements.
func CheckRoomPreflight(ctx context.Context, payload []byte) ([]RoomPreflightReport, error) {
	if ctx == nil || len(payload) > 1<<20 || !utf8.Valid(payload) || !json.Valid(payload) {
		return nil, ErrToolResultInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var rooms []preflightRoom
	nodes := 0
	raw, err := responsesJSONValue(json.NewDecoder(bytes.NewReader(payload)), 0, &nodes)
	if err != nil || json.Unmarshal(payload, &rooms) != nil || len(rooms) < 1 || len(rooms) > 128 {
		return nil, ErrToolResultInvalid
	}
	// encoding/json alone permits case aliases, null scalars, and absent
	// coordinates. Require the same field set and values after typed decoding.
	encoded, err := json.Marshal(rooms)
	var canonical any
	if err != nil || json.Unmarshal(encoded, &canonical) != nil || !reflect.DeepEqual(raw, canonical) {
		return nil, ErrToolResultInvalid
	}
	byID := map[string]preflightRoom{}
	pages := map[string]string{}
	measurements := map[string]preflightRoom{}
	for i, r := range rooms {
		_, duplicate := byID[r.ID]
		sha := pages[r.PlanID]
		if duplicate || r.PlanRevision != rooms[0].PlanRevision || !r.valid() || (sha != "" && sha != r.PageSHA256) {
			return nil, fmt.Errorf("%w: preflight room %d", ErrToolResultInvalid, i+1)
		}
		pages[r.PlanID] = r.PageSHA256
		byID[r.ID] = r
		if r.Plan.Chain != nil || r.Shot.Chain != nil {
			if _, exists := measurements[r.PlanID]; exists {
				return nil, ErrToolResultInvalid
			}
			measurements[r.PlanID] = r
		}
	}
	reports := make([]RoomPreflightReport, 0, len(rooms))
	for _, r := range rooms {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v := RoomPreflightReport{facing: r.Facing, plan: r.Plan, LabelSHA256: r.LabelSHA256, PlanRevision: r.PlanRevision, ID: r.ID, PlanID: r.PlanID, PageSHA256: r.PageSHA256, Box: r.Box, Status: "ready", Issues: []RoomPreflightIssue{}}
		if m, ok := measurements[r.PlanID]; ok {
			v.checkMeasurements(m.Plan.Chain, m.Shot.Chain)
		}
		rotation := slices.Index(paperSides, r.Facing)
		if rotation < 0 {
			v.flag("review", "camera_unknown", "facing", "", "")
		} else {
			confirmed := r.applyOrders(&v, rotation)
			v.checkLayout(r, rotation, confirmed)
			v.checkNeighbors(r, rotation, byID)
			if r.Camera != nil {
				v.checkCamera(r)
			}
		}
		v.checkShared(r, byID)
		if v.Status == "ready" {
			v.Guidance = r.guidance() + r.sharedGuidance()
			if v.Camera != nil {
				v.Guidance += v.Camera.guidance()
			}
		}
		reports = append(reports, v)
	}
	return reports, nil
}

func (v *RoomPreflightReport) checkMeasurements(a, b *pageDimensionChain) {
	if !reflect.DeepEqual(a, b) {
		v.flag("review", "dimension_disagreement", v.PlanID, "", "")
		return
	}
	sum := 0
	for _, n := range a.Parts {
		sum += n
	}
	if sum != a.Total {
		v.flag("conflict", "dimension_sum", v.PlanID, strconv.Itoa(a.Total), strconv.Itoa(sum))
	}
}

func (v *RoomPreflightReport) checkLayout(r preflightRoom, rotation int, confirmed map[string]bool) {
	for i, observed := range r.Shot.Walls {
		expected := r.Plan.Walls[(i+rotation)%4]
		if expected == "unknown" || observed == "unknown" {
			v.flag("review", "wall_unknown", shotSides[i], expected, observed)
		} else if expected != observed {
			v.flag("conflict", "wall_type", shotSides[i], expected, observed)
		}
	}
	access := slices.Contains(r.Plan.Walls, "open")
	fixture, visibleFixture := false, false
	occupied := map[[2]string]string{}
	visible := map[string]bool{}
	remaining := slices.Clone(r.Shot.Anchors)
	// Match exact wall identities first, then pair only unmatched instances.
	// Two windows on opposite walls must not compete for one observation.
	plan := slices.Clone(r.Plan.Anchors)
	slices.SortStableFunc(plan, func(a, b roomAnchor) int {
		score := func(a roomAnchor) int {
			if findAnchor(r.Shot.Anchors, a.Kind, shotSide(a.Wall, rotation)) >= 0 {
				return 0
			}
			return 1
		}
		return score(a) - score(b)
	})
	for _, a := range plan {
		expected := shotSide(a.Wall, rotation)
		if a.Kind == "door" {
			access = true
		}
		if !oneOf(a.Kind, "door", "window") {
			fixture = true
			if expected != "back" && expected != "unknown" {
				visibleFixture = true
			}
			if !confirmed[a.Wall] && !oneOf(a.Position, "", "unknown") {
				key := [2]string{a.Wall, a.Position}
				if other := occupied[key]; other != "" {
					v.flag("review", "order_unknown", other+"/"+a.Kind, expected, a.Position)
				}
				occupied[key] = a.Kind
			}
		}
		if expected != "back" && expected != "unknown" {
			visible[a.Kind] = true
		}
		if oneOf(a.Kind, "door", "window") && expected != "unknown" {
			if w := r.Plan.Walls[slices.Index(paperSides, a.Wall)]; w != "unknown" && w != "solid" {
				v.flag("conflict", "opening_boundary", a.Kind, "solid", w)
			}
		}
		j := findAnchor(remaining, a.Kind, expected)
		if j < 0 {
			j = findAnchor(remaining, a.Kind, "")
		}
		if j < 0 {
			v.flag("conflict", "anchor_missing", a.Kind, expected, "")
			continue
		}
		s := remaining[j]
		remaining = slices.Delete(remaining, j, j+1)
		if expected == "unknown" || s.Wall == "unknown" {
			v.flag("review", "anchor_unknown", a.Kind, expected, s.Wall)
		} else if expected != s.Wall {
			v.flag("conflict", "anchor_side", a.Kind, expected, s.Wall)
		}
		if a.Count != s.Count {
			v.flag("conflict", "anchor_count", a.Kind, strconv.Itoa(a.Count), strconv.Itoa(s.Count))
		}
		shared := slices.Contains(paperSides, a.Wall) && slices.ContainsFunc(plan, func(b roomAnchor) bool { return a.Wall == b.Wall && b.Kind != a.Kind })
		if !confirmed[a.Wall] && (shared || a.Position != "" || s.Position != "") {
			if oneOf(a.Position, "", "unknown") || oneOf(s.Position, "", "unknown") {
				v.flag("review", "position_unknown", a.Kind, a.Position, s.Position)
			} else if a.Position != s.Position {
				// A small shift across an estimated third is not a proven reversal.
				if a.Position == "middle" || s.Position == "middle" {
					v.flag("review", "position_estimate", a.Kind, a.Position, s.Position)
				} else {
					v.flag("conflict", "anchor_position", a.Kind, a.Position, s.Position)
				}
			}
		}
	}
	for _, s := range remaining {
		v.flag("conflict", "anchor_extra", s.Kind, "", s.Wall)
	}
	if !access {
		v.flag("review", "access_unknown", "door", "", "")
	}
	if !fixture {
		v.flag("review", "fixture_unknown", "anchors", "", "")
	} else if !visibleFixture {
		v.flag("review", "camera_away", "anchors", "visible", "")
	}
	for _, k := range r.MustShow {
		if !visible[k] {
			v.flag("conflict", "camera_missing", k, "visible", "")
		}
	}
}

func findAnchor(anchors []roomAnchor, kind, wall string) int {
	return slices.IndexFunc(anchors, func(a roomAnchor) bool { return a.Kind == kind && (wall == "" || wall == a.Wall) })
}

func neighborWall(l roomLayout, id string) string {
	for _, a := range l.Neighbors {
		if a.ID == id {
			return a.Wall
		}
	}
	return ""
}

// Check each end in its own frame. A wall can extend past a neighboring
// room, so its door count need not equal the other wall's total.
func (r preflightRoom) confirmsPassage(wall string) bool {
	rotation := slices.Index(paperSides, r.Facing)
	if rotation < 0 {
		return false
	}
	side := shotSide(wall, rotation)
	edge := r.Plan.Walls[slices.Index(paperSides, wall)]
	if edge != r.Shot.Walls[slices.Index(shotSides, side)] {
		return false
	}
	count := 0
	for _, link := range r.Plan.Neighbors {
		if link.Wall == wall {
			if neighborWall(r.Shot, link.ID) != side {
				return false
			}
			count++
		}
	}
	for _, link := range r.Shot.Neighbors {
		if link.Wall == side && neighborWall(r.Plan, link.ID) != wall {
			return false
		}
	}
	i, j := findAnchor(r.Plan.Anchors, "door", wall), findAnchor(r.Shot.Anchors, "door", side)
	if edge == "open" {
		return i < 0 && j < 0
	}
	if edge != "solid" || i < 0 || j < 0 {
		return false
	}
	a, b := r.Plan.Anchors[i], r.Shot.Anchors[j]
	if a.Count != b.Count || a.Position != b.Position || a.Position == "unknown" {
		return false
	}
	return count <= a.Count
}

func (v *RoomPreflightReport) checkNeighbors(r preflightRoom, rotation int, byID map[string]preflightRoom) {
	for _, n := range r.Plan.Neighbors {
		want := shotSide(n.Wall, rotation)
		if got := neighborWall(r.Shot, n.ID); got != want {
			v.flag("conflict", "neighbor_side", n.ID, want, got)
		}
		other, ok := byID[n.ID]
		back := neighborWall(other.Plan, r.ID)
		i := slices.Index(paperSides, n.Wall)
		opposite := (i + 2) % 4
		if !ok || back == "" {
			v.flag("review", "neighbor_unknown", n.ID, paperSides[opposite], "")
			continue
		}
		if back != paperSides[opposite] {
			v.flag("conflict", "neighbor_orientation", n.ID, paperSides[opposite], back)
			continue
		}
		otherFacing := slices.Index(paperSides, other.Facing)
		if otherFacing < 0 || neighborWall(other.Shot, r.ID) != shotSide(back, otherFacing) {
			v.flag("review", "neighbor_reverse", n.ID, "", "")
		}
		a, b := r.Plan.Walls[i], other.Plan.Walls[opposite]
		if a == "unknown" || b == "unknown" {
			v.flag("review", "neighbor_unknown", n.ID, a, b)
		} else if a != b {
			v.flag("conflict", "neighbor_boundary", n.ID, a, b)
		} else if !r.confirmsPassage(n.Wall) || !other.confirmsPassage(back) {
			v.flag("review", "neighbor_passage", n.ID, "door/open", a)
		}
	}
	for _, n := range r.Shot.Neighbors {
		if neighborWall(r.Plan, n.ID) == "" {
			v.flag("conflict", "neighbor_extra", n.ID, "", n.Wall)
		}
	}
}

func (r preflightRoom) guidance() string {
	sides := map[string]string{"front": "正前", "right": "右侧", "back": "身后", "left": "左侧", "center": "中间"}
	walls := map[string]string{"solid": "实体分隔", "open": "敞开相连", "void": "室内挑空", "railing": "室外护栏"}
	pos := map[string]map[string]string{
		"front": {"start": "偏左", "middle": "中段", "end": "偏右"},
		"right": {"start": "靠前", "middle": "中段", "end": "靠后"},
		"back":  {"start": "偏右", "middle": "中段", "end": "偏左"},
		"left":  {"start": "靠后", "middle": "中段", "end": "靠前"},
	}
	var b strings.Builder
	fmt.Fprintf(&b, "从房内面向图纸%s方。按镜头方位保留边界及设施，身后物品不得移至画面前方。", []string{"上", "右", "下", "左"}[slices.Index(paperSides, r.Facing)])
	for i, w := range r.Shot.Walls {
		fmt.Fprintf(&b, "%s%s。", sides[shotSides[i]], walls[w])
	}
	for _, s := range r.Shot.Anchors {
		fmt.Fprintf(&b, "%s%s%s×%d。", sides[s.Wall], pos[s.Wall][s.Position], roomObjectLabels[s.Kind], s.Count)
	}
	for _, o := range r.Orders {
		side := shotSide(o.Wall, slices.Index(paperSides, r.Facing))
		b.WriteString(o.guidance(side, sides[side]))
	}
	for _, n := range r.Shot.Neighbors {
		fmt.Fprintf(&b, "%s通向%s。", sides[n.Wall], n.ID)
	}
	for _, k := range r.MustShow {
		fmt.Fprintf(&b, "需看见%s。", roomObjectLabels[k])
	}
	return b.String() + "不得镜像、增删、换墙或推断尺寸。"
}
