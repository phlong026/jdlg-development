package agent

import (
	"fmt"
	"slices"
	"strings"
)

// RoomVisualAssessment separates observable geometry from original page
// dimensions and shot compliance. Evidence is bound to the parent receipt.
type RoomVisualAssessment struct {
	Grade      string       `json:"grade"`
	Score      int          `json:"score"`
	Coverage   int          `json:"coverage"`
	Facing     string       `json:"facing"`
	Framing    string       `json:"framing"`
	Dimensions string       `json:"dimensions"`
	Located    bool         `json:"located,omitempty"`
	Origin     *cameraPoint `json:"origin,omitempty"`
	Walls      string       `json:"walls,omitempty"`
	Covered    uint32       `json:"covered,omitempty"`
	Shared     string       `json:"shared,omitempty"`
	Notes      []string     `json:"notes,omitempty"`
}

// The field weights are product policy, not a probability estimate. Unknown
// fields lower coverage, not agreement. A non-applicable field costs neither.
// An unobserved mandatory instance cannot be hidden by averaging the fields.
type roomScore struct {
	total, known, correct int
	missing, severe       bool
	warnings, conflicts   []string
}

func (s *roomScore) add(label, value string, weight int, critical bool) {
	if value == "not_applicable" {
		return
	}
	s.total += weight
	switch value {
	case "match":
		s.correct += weight
	case "conflict":
		s.severe = s.severe || critical
		s.conflicts = append(s.conflicts, label)
	default:
		s.missing = s.missing || critical
		s.warnings = append(s.warnings, label)
		return
	}
	s.known += weight
}

func (s roomScore) grade(a *RoomVisualAssessment) {
	if s.known > 0 {
		a.Score = 100 * s.correct / s.known
	}
	if s.total > 0 {
		a.Coverage = 100 * s.known / s.total
	}
	switch {
	case s.severe:
		a.Grade = "D"
	case s.missing || a.Coverage < 80 || a.Score < 80:
		a.Grade = "C"
	case len(s.conflicts) > 0 || a.Score < 90:
		a.Grade = "B"
	default:
		a.Grade = "A"
	}
}

// Translate an observed installation wall into page coordinates, including
// mismatches. Recording the expected wall here would conceal a moved object.
func observedWalls(o structureObservation, v roomViewEstimate) string {
	walls := make([]byte, len(o.Observations))
	rot := slices.Index(paperSides, v.Facing)
	for i, p := range o.Observations {
		walls[i] = '?'
		if p.Visibility == "not_visible" {
			walls[i] = '-'
			continue
		}
		if v.Seen&(1<<i) == 0 || rot < 0 {
			continue
		}
		if p.Wall == "center" {
			walls[i] = 'm'
		} else if w := slices.Index(shotSides, p.Wall); w >= 0 {
			walls[i] = paperSides[(rot+w)%4][0]
		}
	}
	return string(walls)
}

const (
	openingInventory uint8 = 1 << iota
	fixedInventory
)

func inventoryGroup(kind string) uint8 {
	switch kind {
	case "door", "window", "opening":
		return openingInventory
	case "bed", "desk", "table", "chair", "sofa", "bench", "treadmill", "elliptical":
		return 0
	default:
		return fixedInventory
	}
}

func trackedRoomInventory(anchors []roomAnchor, targets []cameraObservation) uint8 {
	var available, incomplete uint8
	for _, a := range anchors {
		group := inventoryGroup(a.Kind)
		available |= group
		n := 0
		for _, t := range targets {
			if t.Wall == a.Wall && t.Kind == a.Kind {
				n++
			}
		}
		if n != a.Count {
			incomplete |= group
		}
	}
	return available &^ incomplete
}

// A closed plan may establish that every tracked opening is out of shot.
// A missing or partial inventory must not turn an unknown into a match.
func outsideView(view *structureView, v roomViewEstimate, group uint8) bool {
	if view.Inventory&group == 0 {
		return false
	}
	if v.Facing != view.Camera.Facing || len(v.Framing) > 0 || len(v.Pending) > 0 {
		return false
	}
	found := false
	for i, p := range view.Camera.Targets {
		if inventoryGroup(p.Kind) != group {
			continue
		}
		found = true
		if p.Visibility == "visible" || p.Visibility == "incidental" || v.Seen&(1<<i) != 0 {
			return false
		}
	}
	return found
}

func (r *SpatialReview) assessVisual(t DesignTarget, obs structureObservation, hasStyle bool, enclosure, support, shared string) bool {
	var o spatialObservation
	view := t.Structure
	// Keep all source, image, evidence, confidence and style gates. No visual
	// grade is published when the upstream observation is malformed or stale.
	invalid := !decodeDesignOutput(obs.Spatial, spatialVisionSchema, &o) || o.TargetID != t.ID ||
		!spatialEvidenceOK(o.PlanEvidence) || !spatialEvidenceOK(o.RenderEvidence) ||
		o.Confidence < 0 || o.Confidence > 1 || !hasStyle && o.StyleCheck != "not_requested" ||
		o.Openings != "conflict" && o.OpeningIssue != "none" || o.Orientation == "not_applicable" ||
		o.Proportions == "not_applicable" || o.Layout == "not_applicable" || o.Openings == "not_applicable" ||
		!oneOf(view.DimensionStatus, "checked", "unverified", "conflict") || len(shared) != len(view.Shared)
	if invalid || o.Confidence < .8 || o.Quality != "clear" || o.View != "room" || o.Subject != "match" ||
		hasStyle && o.StyleCheck != "match" {
		if r.Verdict != SpatialReviewNeeded {
			r.Verdict, r.Issue, r.Box, r.Correction, r.AspectRatio = SpatialReviewNeeded, "uncertain", nil, "", ""
			r.Evidence = "无法完成逐镜结构复核，需人工核对。"
		}
		return !invalid
	}
	v := inferRoomView(*view, obs)
	a := &RoomVisualAssessment{Facing: v.Facing, Framing: "match", Dimensions: view.DimensionStatus, Located: v.Located, Walls: observedWalls(obs, v), Covered: v.Covered, Shared: shared}
	if v.Located {
		a.Origin = &v.Origin
	}
	if v.Facing == "unknown" {
		a.Framing = "uncertain"
	} else if len(v.Framing) > 0 || v.RequiredMiss {
		a.Framing = "different"
	}
	score := roomScore{}
	if o.Orientation == "conflict" {
		o.Layout = "conflict"
		score.conflicts = append(score.conflicts, "观察方向")
	}
	if o.Orientation != "match" && o.Orientation != "conflict" {
		score.missing = true
		score.warnings = append(score.warnings, "观察方向")
	}
	// Only explicit out-of-frame evidence may be exempt. Never suppress a
	// positive observation of a misplaced fixture or missing opening.
	if o.Openings == "not_visible" && outsideView(view, v, openingInventory) {
		o.Openings = "not_applicable"
	}
	if o.FixedFeatures == "not_applicable" && slices.ContainsFunc(view.Camera.Targets, func(p cameraObservation) bool {
		return inventoryGroup(p.Kind) == fixedInventory && p.Visibility == "visible"
	}) {
		o.FixedFeatures = "uncertain"
	}
	if o.FixedFeatures == "not_visible" && outsideView(view, v, fixedInventory) {
		o.FixedFeatures = "not_applicable"
	}
	if len(v.Conflicts) > 0 {
		score.conflicts = append(score.conflicts, v.Conflicts...)
		o.Layout = "conflict"
	}
	partition := "not_applicable"
	if len(view.Reference.Blockers) > 0 {
		partition = "uncertain"
		if obs.Partition == "preserved" {
			partition = "match"
		}
	} else if obs.Partition != "none" {
		partition = "uncertain"
	}
	if obs.Partition == "broken" {
		partition = "conflict"
	}
	if view.FloorAtRailing {
		for _, p := range []struct{ title, value, want string }{{"围护类型", enclosure, "railing"}, {"设备支承", support, "floor"}} {
			if p.value == "unknown" {
				score.warnings = append(score.warnings, p.title)
				score.missing = true
				if partition != "conflict" {
					partition = "uncertain"
				}
			} else if p.value != p.want {
				score.conflicts = append(score.conflicts, p.title)
				partition = "conflict"
			}
		}
	}
	if strings.Contains(shared, "n") {
		o.FixedFeatures = "conflict"
		score.conflicts = append(score.conflicts, "共享构件中断")
	}
	score.add("布局", o.Layout, 20, true)
	score.add("门窗", o.Openings, 20, true)
	score.add("固定设施", o.FixedFeatures, 20, true)
	score.add("动线", o.Circulation, 15, false)
	score.add("比例", o.Proportions, 10, false)
	score.add("隔断与构造", partition, 10, true)
	score.add("家具分区", o.Furniture, 5, false)
	// The coverage ceiling uses the instances expected in this shot, not the
	// number of objects in the entire room. Another view covers its own scope.
	expected, observed := 0, 0
	for i, p := range view.Camera.Targets {
		if p.Visibility != "visible" {
			continue
		}
		expected++
		if v.Seen&(1<<i) != 0 {
			observed++
		}
		if p.Required && v.Covered&(1<<i) == 0 {
			score.missing = true
			score.warnings = append(score.warnings, fmt.Sprintf("%s%d未核实", roomObjectLabels[p.Kind], i+1))
		}
	}
	if len(v.Pending) > 0 || v.Covered == 0 || expected == 0 {
		score.missing = true
	}
	score.warnings = append(score.warnings, v.Pending...)
	if o.Dimensions == "conflict" || view.DimensionStatus == "conflict" {
		score.missing = true
		score.warnings = append(score.warnings, "尺寸依据有矛盾")
	}
	if o.Circulation == "conflict" {
		score.severe = true
	}
	score.grade(a)
	if expected > 0 {
		a.Coverage = min(a.Coverage, observed*100/expected)
		if a.Coverage < 80 && a.Grade != "D" {
			a.Grade = "C"
		}
	}
	a.Notes = append(slices.Clone(score.conflicts), score.warnings...)
	a.Notes = append(a.Notes, v.Framing...)
	a.Notes = a.Notes[:min(len(a.Notes), 6)]
	r.Visual = a
	// A single previously eligible, bounded repair keeps its old limits.
	// No new conflict grants permission to draw or repair anything.
	if r.Verdict == SpatialRepair && len(v.Pending)+len(v.Conflicts)+len(v.Framing) == 0 && len(score.conflicts) == 1 && !score.missing && o.Dimensions != "conflict" && len(shared) == 0 {
		return true
	}
	r.Conflicts, r.Unverified = score.conflicts, nil
	r.Box, r.Correction, r.AspectRatio = nil, "", ""
	r.Evidence = fmt.Sprintf("视觉%s级，一致性%d分，证据覆盖%d%%。", a.Grade, a.Score, a.Coverage)
	if len(a.Notes) > 0 {
		r.Evidence += strings.Join(a.Notes[:min(3, len(a.Notes))], "、") + "。"
	}
	r.Evidence += strings.TrimSpace(o.RenderEvidence)
	if a.Grade == "A" && a.Framing == "match" && o.Box == (analyzePlanBox{}) {
		r.Verdict, r.Issue = SpatialPass, "none"
	} else {
		r.Verdict, r.Issue = SpatialReviewNeeded, "uncertain"
		r.Unverified = append(slices.Clone(score.warnings), v.Framing...)
	}
	return true
}
