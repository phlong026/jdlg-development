package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// RoomAcceptance is recomputed from the current delivery, never saved as an
// approval. Verified counts independent passing shots. Covered counts required
// physical instances, plus any must-show kind without an explicit instance.
type RoomAcceptance struct {
	Status   string   `json:"status"`
	Notes    []string `json:"notes,omitempty"`
	Required int      `json:"required"`
	Covered  int      `json:"covered"`
	Views    int      `json:"views"`
	Verified int      `json:"verified"`
}

func (a RoomAcceptance) blocked() bool { return a.Status != "" && a.Status != "pass" }

func (a *RoomAcceptance) flag(status, note string) {
	if status == "conflict" || a.Status != "conflict" {
		a.Status = status
	}
	if !slices.Contains(a.Notes, note) {
		if status == "conflict" {
			a.Notes = append([]string{note}, a.Notes...)
		} else {
			a.Notes = append(a.Notes, note)
		}
	}
}

// The worker takes the digest from the owned file, never from the model.
// The replay host has already validated its digest and answer frame together.
// Bind the complete frozen projection, including obligations and shared runs.
func roomBinding(t DesignTarget, digest string) string {
	if t.Structure == nil || !evidenceDigest(digest) {
		return ""
	}
	raw, err := json.Marshal([]any{"room-acceptance-v1", t.ID, t.Source, t.Page, t.Room, t.RoomBox, t.Label, t.Question,
		t.InputHash, t.ViewKey, t.ViewIndex, t.ViewCount, t.Revision, t.ArtifactID, t.Structure, digest})
	if err != nil {
		return ""
	}
	return bookHash(raw)[:32]
}

func (v *SpatialReview) bindRoomImage(t DesignTarget, digest string) {
	if t.Kind == "room_render" && t.Structure != nil {
		v.ImageSHA256, v.RoomBinding = digest, roomBinding(t, digest)
	}
}

func (v *SpatialReview) boundToRoom(t DesignTarget) bool {
	return v.RoomBinding != "" && v.RoomBinding == roomBinding(t, v.ImageSHA256)
}

// Artifact numbers and file digests have disjoint formats. Both must be
// unique in this delivery for a photograph to identify one camera.
func roomEvidenceCopies(items []DesignTarget) map[string]int {
	copies := map[string]int{}
	for _, t := range items {
		copies[t.ArtifactID]++
		if r := t.currentInspection(); r != nil && r.ImageSHA256 != "" {
			copies[r.ImageSHA256]++
		}
	}
	return copies
}

func (t DesignTarget) controlledRoom() bool {
	return t.Kind == "room_render" && (t.Structure != nil || t.ViewCount != 0 || t.ViewIndex != 0 || t.ViewKey != "" || t.Question != "" ||
		t.Inspection != nil && (t.Inspection.Visual != nil || t.Inspection.RoomBinding != ""))
}

// A different artifact number is not a correction if it points at the
// original bytes. Check before queuing publication and again on recovery.
func (g *designGoal) freshRoomCandidate(t DesignTarget, r *SpatialReview) bool {
	if !t.controlledRoom() {
		return true
	}
	if r == nil {
		return false
	}
	t.ArtifactID = r.ArtifactID
	g.advanceCandidateVersion(&t)
	if !r.boundToRoom(t) {
		return false
	}
	matched := false
	for _, original := range g.Items {
		old := original.currentInspection()
		if original.ID == t.ID {
			// A pre-upgrade receipt without a source digest cannot establish
			// that the candidate differs from the published original.
			if matched || old == nil || !old.boundToRoom(original) {
				return false
			}
			matched = true
		}
		if old != nil && old.ImageSHA256 == r.ImageSHA256 {
			return false
		}
	}
	if !matched {
		return false
	}
	for _, issue := range g.Spatial.Issues {
		if issue.TargetID != t.ID && issue.Inspection != nil && issue.Inspection.ImageSHA256 == r.ImageSHA256 {
			return false
		}
	}
	return true
}

// Do not let a stale or repeated image verify a neighbour's shared endpoint.
// Only the local copy loses the receipt. Legacy unplanned rooms keep their
// existing review path, and a missing projection cannot turn into a pass.
func roomAcceptances(items []DesignTarget) map[string]RoomAcceptance {
	out := map[string]RoomAcceptance{}
	for _, t := range items {
		if t.controlledRoom() {
			out[t.roomID()] = RoomAcceptance{Status: "pass"}
		}
	}
	if len(out) == 0 {
		return out
	}
	copies := roomEvidenceCopies(items)
	checked := slices.Clone(items)
	rooms := map[string][]DesignTarget{}
	for i, t := range items {
		id := t.roomID()
		a, ok := out[id]
		if !ok || t.Kind != "room_render" {
			continue
		}
		if !a.usableFrame(t, copies) {
			checked[i].Inspection = nil
		}
		rooms[id] = append(rooms[id], checked[i])
		out[id] = a
	}
	joint := jointRoomReviews(checked)
	for id, frames := range rooms {
		a := out[id]
		a.checkViews(frames)
		if result := joint[id]; result.blocked() {
			for _, note := range result.Notes {
				a.flag(result.Status, note)
			}
		}
		out[id] = a
	}
	// When just one room lost the shared inventory, the counterpart still
	// declares the obligation. Neither end can claim a completed check.
	for id, frames := range rooms {
		for _, t := range frames {
			if t.Structure == nil {
				continue
			}
			for _, run := range t.Structure.Shared {
				peer := run.ToRoom
				if id == peer {
					peer = run.FromRoom
				}
				other := rooms[peer]
				if len(other) != 0 && (other[0].Structure == nil || !slices.Contains(other[0].Structure.Shared, run)) {
					a := out[peer]
					a.flag("review", "相邻房间的共享构件清单不一致，请核对两端")
					out[peer] = a
				}
			}
		}
	}
	return out
}

// A conflicting observation remains a warning when a question is open or
// an image is repeated, but that image cannot verify a second camera.
func (a *RoomAcceptance) usableFrame(t DesignTarget, copies map[string]int) bool {
	if t.Question != "" {
		a.flag("review", "请先补充房间构造资料并核对镜头方案")
	}
	r := t.currentInspection()
	switch {
	case t.Structure == nil || t.ViewKey == "" || t.Revision < 0 || !t.validView() || t.Source == "" ||
		validProposalRoomBox(t.RoomBox) == nil || len(t.Structure.Camera.Targets) == 0 || len(t.Structure.Camera.Targets) > 32:
		a.flag("review", "镜头或构件清单不完整，请核对原图版本")
	case r == nil || !runArtifactID.MatchString(t.ArtifactID):
		a.flag("review", "缺少当前图片的复核记录")
	case !r.boundToRoom(t):
		a.flag("review", "图片、镜头或图纸版本与复核记录无法对应，请重新核对")
	default:
		v := r.Visual
		if v != nil && r.Confidence >= .8 && r.Confidence <= 1 && (len(r.Conflicts) != 0 || r.Verdict == SpatialRepair || v.Grade == "D" || strings.Contains(v.Shared, "n")) {
			a.flag("conflict", "成图与原图存在明确差异，请核对单镜复核标出的项目")
		}
		if copies[t.ArtifactID] == 1 && copies[r.ImageSHA256] == 1 {
			return t.Question == ""
		}
		a.flag("review", "同一张图片被重复使用，请分别核对各机位的独立成图")
	}
	return false
}

func (a *RoomAcceptance) checkViews(frames []DesignTarget) {
	first := frames[0]
	a.Views = max(1, first.ViewCount)
	if len(frames) != a.Views {
		a.flag("review", "分镜数量与已确认的机位清单不一致")
	}
	var covered uint32
	for i, t := range frames {
		r := t.currentInspection()
		if r == nil {
			continue
		}
		v := r.Visual
		if v == nil || !(r.Confidence >= .8 && r.Confidence <= 1) {
			a.flag("review", "成图缺少可信的逐项视觉证据，请核对当前图片")
			continue
		}
		c := t.Structure.Camera
		if len(v.Walls) != len(c.Targets) || v.Covered>>len(c.Targets) != 0 || v.Dimensions != t.Structure.DimensionStatus ||
			v.Located != (v.Origin != nil) || len(v.Shared) != len(t.Structure.Shared) {
			a.flag("review", "复核记录与本镜构件或尺寸依据不一致")
			continue
		}
		if v.Framing != "match" || v.Facing != c.Facing || v.Located && *v.Origin != c.Origin {
			a.flag("review", "实际视角与规划机位未能对齐，请核对拍摄方向和可见范围")
			continue
		}
		if repeatsCamera(frames[:i], t) {
			a.flag("review", "多镜头缺少独立机位证据，请核对各镜头拍摄位置及朝向")
			continue
		}
		seen := uint32(0)
		complete := true
		for j, p := range c.Targets {
			bit := uint32(1) << j
			if p.Visibility != "visible" {
				continue
			}
			if v.Covered&bit == 0 || v.Walls[j] == '?' || v.Walls[j] == '-' {
				complete = false
				continue
			}
			if p.Wall != string(v.Walls[j]) && !(p.Wall == "center" && v.Walls[j] == 'm') {
				a.flag("conflict", fmt.Sprintf("%s%d的安装墙位与原图不一致", roomObjectLabels[p.Kind], j+1))
				complete = false
				continue
			}
			seen |= bit
		}
		covered |= seen
		if complete && seen != 0 && strongSpatialPass(r, t.ID, t.ArtifactID) {
			a.Verified++
		} else if a.Status != "conflict" {
			a.flag("review", "单镜复核证据不足，请核对未入镜或被遮挡的构件")
		}
	}
	if first.Structure == nil {
		return
	}
	requiredKinds, seenKinds := map[string]bool{}, map[string]bool{}
	for i, p := range first.Structure.Camera.Targets {
		seen := covered&(1<<i) != 0
		if seen {
			seenKinds[p.Kind] = true
		}
		if p.Required {
			requiredKinds[p.Kind] = true
			a.Required++
			if seen {
				a.Covered++
			} else {
				a.flag("review", fmt.Sprintf("请核对必看构件%s%d，现有镜头无法确认", roomObjectLabels[p.Kind], i+1))
			}
		}
	}
	for _, kind := range first.Structure.MustShow {
		if !requiredKinds[kind] {
			requiredKinds[kind] = true
			a.Required++
			if seenKinds[kind] {
				a.Covered++
			} else {
				a.flag("review", "请补充能核实"+roomObjectLabels[kind]+"的可见证据")
			}
		}
	}
	if a.Required == 0 {
		a.flag("review", "缺少必看构件清单，请先确认需要核对的门窗或设施")
	}
}

// Adjacent cardinal directions can describe the same diagonal at ±45°.
func cameraHeading(facing string, yawMilli int) int {
	return (slices.Index(paperSides, facing)*90000 + yawMilli + 360000) % 360000
}

func samePlannedCamera(a, b *structureView) bool {
	return a.Camera.Origin == b.Camera.Origin &&
		cameraHeading(a.Camera.Facing, a.Reference.YawMilli) == cameraHeading(b.Camera.Facing, b.Reference.YawMilli)
}

func repeatsCamera(earlier []DesignTarget, t DesignTarget) bool {
	v := t.Inspection.Visual
	for _, other := range earlier {
		if other.Structure == nil {
			continue
		}
		if samePlannedCamera(t.Structure, other.Structure) {
			return true // a crop or zoom is not a second viewpoint
		}
		if r := other.currentInspection(); r != nil && r.Visual != nil && v.Facing == r.Visual.Facing {
			prior := r.Visual
			distinctOrigins := v.Origin != nil && prior.Origin != nil && *v.Origin != *prior.Origin
			if !distinctOrigins && v.Covered == prior.Covered && v.Walls == prior.Walls {
				return true
			}
		}
	}
	return false
}
