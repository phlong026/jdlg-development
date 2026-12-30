package agent

import (
	"encoding/json"
	"slices"

	"service/model"
)

// Consume each trusted observation once. The plan uses drawing coordinates,
// not shot-relative left/right. Never turn an unverified wall into a match.
func (r RoomPreflightReport) matchesBrief(b roomBrief) bool {
	remaining := make(map[[2]string]roomAnchor, len(r.plan.Anchors))
	for _, a := range r.plan.Anchors {
		remaining[[2]string{a.Kind, a.Wall}] = a
	}
	match := func(f roomBriefFeature) bool {
		key := [2]string{f.Kind, f.Wall}
		a, ok := remaining[key]
		if !ok || a.Count < f.Count || a.Position != "" && a.Position != f.Position {
			return false
		}
		a.Count -= f.Count
		if a.Count == 0 {
			delete(remaining, key)
		} else {
			remaining[key] = a
		}
		return true
	}
	if b.Evidence.Openings.trusted() {
		for _, f := range b.Openings {
			if !match(roomBriefFeature(f)) {
				return false
			}
		}
	}
	if b.Evidence.FixedFeatures.trusted() {
		for _, f := range b.FixedFeatures {
			if !match(f) {
				return false
			}
		}
	}
	if len(remaining) != 0 {
		return false
	}
	if b.Evidence.Relations.trusted() {
		for _, relation := range b.Relations {
			if !r.orderAllows(relation) {
				return false
			}
			if !oneOf(relation.Kind, "same_wall", "different_wall") {
				continue
			}
			first, second := r.singleWall(relation.First), r.singleWall(relation.Second)
			same := first == second
			if r.Replan != nil && r.Replan.Door != nil && r.Replan.Door.Offset && (relation.First == "door" || relation.Second == "door") && relation.First != relation.Second {
				same = false
			}
			if !slices.Contains(paperSides, first) || !slices.Contains(paperSides, second) || same != (relation.Kind == "same_wall") {
				return false
			}
		}
	}
	if b.Evidence.Camera.trusted() {
		if k := b.Camera.LooksToward; roomBriefObject(k) && (!oneOf(r.singleWall(k), r.facing, "center") || r.Camera != nil && !r.Camera.visible(k)) {
			return false
		}
		for _, k := range b.Camera.MustShow {
			w := r.singleWall(k)
			if w == "" || shotSide(w, slices.Index(paperSides, r.facing)) == "back" || r.Camera != nil && !r.Camera.visible(k) {
				return false
			}
		}
	}
	return true
}

// An old relation refers only to a kind, never to a particular instance.
func (r RoomPreflightReport) singleWall(kind string) string {
	wall := ""
	for _, a := range r.plan.Anchors {
		if a.Kind == kind {
			if wall != "" {
				return ""
			}
			wall = a.Wall
		}
	}
	return wall
}

// Materialize only the plan anchors the server verified. No image model is
// needed, and dimensions, wall counts and camera estimates are not inferred.
func (r RoomPreflightReport) planBrief(t DesignTarget, ref model.AgentInternalObject) roomBrief {
	unknown := roomBriefGroupEvidence{Visibility: "not_visible", Confidence: "low", Basis: "预检未核实此项"}
	verified := roomBriefGroupEvidence{Visibility: "clear", Confidence: "high", Basis: "已绑定原图的预检锚点"}
	b := roomBrief{
		Binding: roomBriefBinding{Version: 1, TargetID: t.ID, Label: t.Label, Source: t.Source, Page: t.Page,
			Room: t.Room, SourceSHA256: ref.SHA256, RoomBox: *t.RoomBox},
		LayoutType: "uncertain", Camera: roomBriefCamera{Origin: "uncertain", LooksToward: "uncertain"},
		Evidence: roomBriefEvidence{Layout: unknown, Openings: unknown, FixedFeatures: unknown, Relations: unknown, Dimensions: unknown, Camera: unknown},
	}
	for _, a := range r.plan.Anchors {
		if a.Position == "" {
			a.Position = "unknown"
		}
		f := roomBriefFeature{Kind: a.Kind, Wall: a.Wall, Position: a.Position, Count: a.Count}
		if a.Kind == "door" || a.Kind == "window" {
			b.Openings = append(b.Openings, roomBriefOpening(f))
			b.Evidence.Openings = verified
		} else {
			b.FixedFeatures = append(b.FixedFeatures, f)
			b.Evidence.FixedFeatures = verified
		}
	}
	return b
}

// Return a proposed snapshot without mutating the task. Only a first claim
// commits it, under the same lock as the target. Keep same-page evidence.
func (r RoomPreflightReport) briefSnapshot(s *model.AgentTaskState, t DesignTarget, ref model.AgentInternalObject, needed bool) (json.RawMessage, bool) {
	root, envelope, ok := roomBriefCounters(s.Counters)
	if !ok {
		return nil, false
	}
	if b, found := envelope.Items[t.ID]; found {
		if roomBriefBound(b, t, ref) {
			return nil, b.valid() && r.matchesBrief(b)
		}
		// Room numbers restart for a new source. Retire only an unrelated
		// cached entry, never evidence belonging to an in-flight operation.
		if t.ExecutionID != "" || t.ArtifactID != "" || b.Binding.Version != 1 || b.Binding.TargetID != t.ID ||
			(b.Binding.Source == t.Source && b.Binding.Page == t.Page && b.Binding.SourceSHA256 == ref.SHA256) {
			return nil, false
		}
		delete(envelope.Items, t.ID)
	}
	if !needed {
		return nil, true
	}
	// Restoring a claim must never invent the evidence that was present
	// when its charge was accepted. Reconcile the child without a new draw.
	if t.ExecutionID != "" || t.ArtifactID != "" {
		return nil, false
	}
	b := r.planBrief(t, ref)
	if !b.valid() || b.guidance() == "" || len(envelope.Items) >= model.MaxAgentQueryDesignItems {
		return nil, false
	}
	envelope.Items[t.ID] = b
	raw, err := json.Marshal(envelope)
	if err != nil {
		return nil, false
	}
	root["room_briefs"] = raw
	result, err := json.Marshal(root)
	return result, err == nil && len(result) <= model.AgentTaskSectionMaxBytes
}
