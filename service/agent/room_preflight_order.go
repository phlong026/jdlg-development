package agent

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// The two readers report clockwise groups along one straight wall. A
// shared laundry footprint does not identify the vertical installation.
type roomWallOrder struct {
	Wall   string     `json:"wall"`
	Layout [][]string `json:"layout"`
	Verify [][]string `json:"verify"`
}

func validOrderGroups(groups [][]string) bool {
	if len(groups) == 0 || len(groups) > 32 {
		return false
	}
	seen := map[string]bool{}
	for _, g := range groups {
		if len(g) != 1 && !slices.Equal(g, []string{"washer", "dryer"}) {
			return false
		}
		for _, k := range g {
			if !roomBriefObject(k) || seen[k] {
				return false
			}
			seen[k] = true
		}
	}
	return len(seen) >= 2
}

func (r preflightRoom) validOrders() bool {
	seen := map[string]bool{}
	for _, o := range r.Orders {
		if seen[o.Wall] || !slices.Contains(paperSides, o.Wall) || !validOrderGroups(o.Layout) || !validOrderGroups(o.Verify) {
			return false
		}
		seen[o.Wall] = true
	}
	return true
}

// Rotation preserves clockwise order. Each observation must cover the
// entire wall once and be compatible with both sets of coarse positions.
// A door still has to agree on its own segment, even on a shared wall.
func (o roomWallOrder) confirmed(r preflightRoom, rotation int) bool {
	if !reflect.DeepEqual(o.Layout, o.Verify) {
		return false
	}
	side := shotSide(o.Wall, rotation)
	positions := func(anchors []roomAnchor, wall string) map[string]int {
		m := map[string]int{}
		for _, a := range anchors {
			if a.Wall != wall {
				continue
			}
			rank := slices.Index([]string{"start", "middle", "end"}, a.Position)
			if rank < 0 || a.Count != 1 {
				return nil
			}
			m[a.Kind] = rank
		}
		return m
	}
	plan, shot := positions(r.Plan.Anchors, o.Wall), positions(r.Shot.Anchors, side)
	prevPlan, prevShot := -1, -1
	for _, g := range o.Layout {
		for j, k := range g {
			p, okP := plan[k]
			s, okS := shot[k]
			if !okP || !okS || p < prevPlan || s < prevShot || p-s > 1 || s-p > 1 ||
				(j > 0 && (p != prevPlan || s != prevShot)) || (k == "door" && p != s) {
				return false
			}
			prevPlan, prevShot = p, s
			delete(plan, k)
			delete(shot, k)
		}
	}
	return len(plan) == 0 && len(shot) == 0
}

// Keep absolute positions only when both original readings support them.
// Swapping a stale brief back in would reintroduce an unverified third.
func (r *preflightRoom) applyOrders(v *RoomPreflightReport, rotation int) map[string]bool {
	if len(r.Orders) == 0 {
		return nil
	}
	confirmed := map[string]bool{}
	r.Plan.Anchors = slices.Clone(r.Plan.Anchors)
	r.Shot.Anchors = slices.Clone(r.Shot.Anchors)
	for _, o := range r.Orders {
		// Appliances against a railing do not prove a continuous wall.
		if edge := r.Plan.Walls[slices.Index(paperSides, o.Wall)]; edge != "solid" {
			v.flag("review", "order_boundary", o.Wall, "solid", edge)
			continue
		}
		if !o.confirmed(*r, rotation) {
			v.flag("review", "order_unconfirmed", o.Wall, "", "")
			continue
		}
		confirmed[o.Wall] = true
		side := shotSide(o.Wall, rotation)
		for i, a := range r.Plan.Anchors {
			if a.Wall != o.Wall {
				continue
			}
			j := findAnchor(r.Shot.Anchors, a.Kind, side)
			if a.Position != r.Shot.Anchors[j].Position {
				r.Plan.Anchors[i].Position = "unknown"
				r.Shot.Anchors[j].Position = "unknown"
			}
		}
	}
	v.plan = r.Plan
	v.orders = r.Orders
	return confirmed
}

func (o roomWallOrder) guidance(side, label string) string {
	direction := map[string]string{"front": "从左到右", "right": "从前到后", "back": "从右到左", "left": "从后到前"}
	names := []string{}
	for _, g := range o.Layout {
		name := roomObjectLabels[g[0]]
		if len(g) == 2 {
			name = "洗衣机与烘干机共用机位"
		}
		names = append(names, name)
	}
	if len(names) == 1 {
		return fmt.Sprintf("%s，%s。", label, names[0])
	}
	return fmt.Sprintf("%s依次为%s。", label+direction[side], strings.Join(names, "、"))
}

// Reject incompatible relations from an earlier trusted brief. Stacked items
// share one footprint. Separate groups on the same wall cannot be stacked.
func (r RoomPreflightReport) orderAllows(rel roomBriefRelation) bool {
	if !oneOf(rel.Kind, "stacked", "opposite", "adjacent") {
		return true
	}
	for _, o := range r.orders {
		group := func(kind string) int {
			return slices.IndexFunc(o.Layout, func(g []string) bool { return slices.Contains(g, kind) })
		}
		a, b := group(rel.First), group(rel.Second)
		if a < 0 && b < 0 {
			continue
		}
		switch rel.Kind {
		case "stacked":
			if a != b || r.singleWall(rel.First) != o.Wall || r.singleWall(rel.Second) != o.Wall {
				return false
			}
		case "opposite":
			if a >= 0 && b >= 0 {
				return false
			}
		case "adjacent":
			if a >= 0 && b >= 0 && a != b-1 && a != b+1 {
				return false
			}
		}
	}
	return true
}
