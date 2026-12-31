package agent

import (
	"slices"
	"strings"
)

// A joint result supplements the per-image verdict. It cannot approve a
// missing delivery, override a visual defect or authorize another drawing.
type roomJointResult struct {
	Status string   `json:"status"`
	Notes  []string `json:"notes,omitempty"`
}

func (r *roomJointResult) flag(status, note string) {
	if r.Status != "conflict" {
		r.Status = status
	}
	if !slices.Contains(r.Notes, note) {
		r.Notes = append(r.Notes, note)
	}
}

type jointEvidence struct {
	roomJointResult
	// The complete directed run is the identity. A shared name, ID, crop
	// overlap or matching fixture coordinates alone never connects two rooms.
	runs map[sharedRun]byte
}

// The planned sequence assigns each point an identity, even for several
// instances of one kind. Facing and projected sides can change by camera.
func sameJointTargets(a, b *structureView) bool {
	return a.Inventory == b.Inventory && slices.Equal(a.Origins, b.Origins) && a.DimensionStatus == b.DimensionStatus && a.FloorAtRailing == b.FloorAtRailing &&
		a.Reference.Width == b.Reference.Width && a.Reference.Height == b.Reference.Height &&
		slices.Equal(a.Reference.Blockers, b.Reference.Blockers) && slices.Equal(a.Polygon, b.Polygon) &&
		slices.Equal(a.Shared, b.Shared) && slices.Equal(a.MustShow, b.MustShow) &&
		slices.EqualFunc(a.Camera.Targets, b.Camera.Targets, func(x, y cameraObservation) bool {
			return x.roomCameraTarget == y.roomCameraTarget
		})
}

func inspectJointFrames(frames []DesignTarget, copies map[string]int) jointEvidence {
	e := jointEvidence{roomJointResult: roomJointResult{Status: "pass"}}
	first := frames[0]
	view := first.Structure
	group := designGoal{Items: frames}
	if view == nil || first.Source == "" || len(frames) != max(1, first.ViewCount) || !group.validViews() ||
		len(view.Camera.Targets) == 0 || len(view.Camera.Targets) > 32 ||
		!(preflightRoom{ID: first.roomID(), PlanID: first.pageKey(), Shared: view.Shared}).validShared() {
		e.flag("review", "分镜或共享构件清单不完整")
		return e
	}
	for i, t := range frames {
		if t.Page != first.Page || t.Room != first.Room || t.Structure == nil || !sameJointTargets(view, t.Structure) {
			e.flag("review", "各镜头的图页或目标清单不一致")
			return e
		}
		for _, earlier := range frames[:i] {
			if samePlannedCamera(t.Structure, earlier.Structure) {
				e.flag("review", "分镜清单重复使用同一机位和朝向")
				return e
			}
		}
	}

	e.runs = make(map[sharedRun]byte, len(view.Shared))
	for _, run := range view.Shared {
		if run.Width != view.Reference.Width || run.Height != view.Reference.Height {
			e.flag("review", "共享构件与图页尺寸不匹配")
			e.runs = nil
			return e
		}
		e.runs[run] = '?'
	}
	targets := view.Camera.Targets
	var covered uint32
	walls := make([]byte, len(targets))
	for _, t := range frames {
		check := t.currentInspection()
		if check == nil || copies[t.ArtifactID] != 1 || check.Visual == nil || check.Confidence < .8 || check.Confidence > 1 {
			e.flag("review", "缺少独立且与当前图片绑定的复核证据")
			continue
		}
		if (view.DimensionStatus != "" || check.ImageSHA256 != "" || check.RoomBinding != "") &&
			(copies[check.ImageSHA256] != 1 || !check.boundToRoom(t)) {
			e.flag("review", "分镜图片重复或版本与复核记录不一致")
			continue
		}
		v := check.Visual
		if len(v.Walls) != len(targets) || v.Covered>>len(targets) != 0 || len(v.Shared) != len(view.Shared) ||
			v.Covered != 0 && !slices.Contains(paperSides, v.Facing) {
			e.flag("review", "复核记录与分镜目标不匹配")
			continue
		}
		for i, target := range targets {
			wall := v.Walls[i]
			if !strings.ContainsRune("abcdm", rune(wall)) {
				if wall != '-' && wall != '?' || v.Covered&(1<<i) != 0 {
					e.flag("review", "目标墙位证据不完整")
				}
				continue
			}
			if walls[i] != 0 && walls[i] != wall {
				e.flag("conflict", roomObjectLabels[target.Kind]+"在不同镜头中的实际墙位不一致")
			}
			walls[i] = wall
			if v.Covered&(1<<i) != 0 {
				if target.Wall != string(wall) && !(target.Wall == "center" && wall == 'm') {
					e.flag("review", "目标覆盖记录与实际墙位不一致")
					continue
				}
				covered |= 1 << i
			}
		}
		for i, run := range view.Shared {
			// A second view can supply an unseen end, but never cancel an
			// observed interruption of the same run.
			switch v.Shared[i] {
			case 'n':
				e.runs[run] = 'n'
			case 'y':
				if e.runs[run] != 'n' {
					e.runs[run] = 'y'
				}
			case '?', '-':
			default:
				e.flag("review", "共享构件读数无效")
			}
		}
	}
	if first.ViewCount > 0 {
		kinds := map[string]bool{}
		for i, target := range targets {
			if covered&(1<<i) != 0 {
				kinds[target.Kind] = true
			} else if target.Required {
				e.flag("review", "分镜未覆盖全部必看目标")
			}
		}
		for _, kind := range view.MustShow {
			if !kinds[kind] {
				e.flag("review", "分镜未核实必看设施"+roomObjectLabels[kind])
			}
		}
	}
	return e
}

// Evaluate a complete snapshot, not yesterday's accumulated verdicts. A
// replacement image invalidates both ends until its receipt is available.
func jointRoomReviews(items []DesignTarget) map[string]roomJointResult {
	rooms := map[string][]DesignTarget{}
	copies := roomEvidenceCopies(items)
	for _, t := range items {
		if t.Kind == "room_render" {
			rooms[t.roomID()] = append(rooms[t.roomID()], t)
		}
	}
	evidence := map[string]jointEvidence{}
	for id, frames := range rooms {
		if slices.ContainsFunc(frames, func(t DesignTarget) bool {
			return t.Structure != nil && (t.ViewCount > 0 || len(t.Structure.Shared) != 0) ||
				t.Inspection != nil && t.Inspection.Visual != nil && (t.ViewCount > 0 || t.Inspection.Visual.Shared != "")
		}) {
			evidence[id] = inspectJointFrames(frames, copies)
		}
	}
	out := map[string]roomJointResult{}
	for id, e := range evidence {
		first := rooms[id][0]
		if first.Structure != nil {
			for _, run := range first.Structure.Shared {
				peer := run.FromRoom
				if id == peer {
					peer = run.ToRoom
				}
				a, b := e.runs[run], evidence[peer].runs[run]
				label := sharedLabels[run.Kind]
				switch {
				case a == 0 || b == 0 || len(rooms[peer]) == 0 || first.Source != rooms[peer][0].Source || first.Page != rooms[peer][0].Page:
					e.flag("review", "缺少同一图页和范围内的共享"+label+"证据")
				case a == 'n' || b == 'n':
					e.flag("conflict", "跨房间"+label+"出现中断")
				case a != 'y' || b != 'y':
					e.flag("review", "共享"+label+"两端尚未全部核实")
				}
			}
		}
		out[id] = e.roomJointResult
	}
	return out
}

func (r roomJointResult) blocked() bool { return r.Status != "" && r.Status != "pass" }

// Evaluate complete evidence once, after the last single-image decision.
// Keep the single-frame receipts intact. Group defects do not authorize edits.
func (g *designGoal) addJointIssues() {
	s := g.Spatial
	// A single-frame defect already blocks the room. Marking its passing
	// siblings as separate defects would outlive a successful correction.
	reported := map[string]bool{}
	for _, issue := range s.Issues {
		room, _, _ := strings.Cut(issue.TargetID, "V")
		reported[room] = true
	}
	acceptance := roomAcceptances(g.Items)
	for _, t := range g.Items {
		result := acceptance[t.roomID()]
		if !result.blocked() || reported[t.roomID()] {
			continue
		}
		// Preserve existing per-shot failures and their issue details.
		if r := t.currentInspection(); r != nil && r.Verdict == SpatialPass {
			s.Issues = append(s.Issues, spatialIssue{TargetID: t.ID, Label: t.Label, Status: "uncertain", Reason: "房间验收待确认。" + result.Notes[0]})
			reported[t.roomID()] = true
		}
	}
}

func blockedJointReview(items []DesignTarget) bool {
	for _, result := range roomAcceptances(items) {
		if result.blocked() {
			return true
		}
	}
	return false
}
