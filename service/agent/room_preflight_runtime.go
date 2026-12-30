package agent

import (
	"context"
	"math"
	"slices"

	"service/model"
)

// RoomPreflightGate is a read-only server binding for one conversation.
// No payload, guidance or capability comes from the model's tool arguments.
type RoomPreflightGate struct {
	payload                               []byte
	evidence                              []RoomEvidence
	userID, conversationID, designVersion int64
	sources                               []string
	reports                               map[string]RoomPreflightReport
}

// NewRoomPreflightGate validates an operator-supplied snapshot once, outside
// task transactions. Missing or inconclusive rooms in this scope stay blocked.
func NewRoomPreflightGate(ctx context.Context, userID, conversationID, designVersion int64, sources []string, payload []byte) (*RoomPreflightGate, error) {
	if userID <= 0 || conversationID <= 0 || designVersion <= 0 || len(sources) == 0 || len(sources) > ResponsesMaxAttachments {
		return nil, ErrToolResultInvalid
	}
	for i, id := range sources {
		if !runAttachmentID.MatchString(id) || slices.Contains(sources[:i], id) {
			return nil, ErrToolResultInvalid
		}
	}
	reports, err := CheckRoomPreflight(ctx, payload)
	if err != nil {
		return nil, err
	}
	gate := &RoomPreflightGate{payload: slices.Clone(payload), userID: userID, conversationID: conversationID, designVersion: designVersion,
		sources: slices.Clone(sources), reports: make(map[string]RoomPreflightReport, len(reports))}
	for _, r := range reports {
		if _, duplicate := gate.reports[r.ID]; duplicate {
			return nil, ErrToolResultInvalid
		}
		gate.reports[r.ID] = r
	}
	return gate, nil
}

// The boolean means this room requires preflight. An empty required guide
// cannot start a new child. A prior child still goes through normal reconciliation.
func (gate *RoomPreflightGate) guidance(run model.AgentRun, s *model.AgentTaskState, g *designGoal, t DesignTarget) (string, bool) {
	return gate.checkRoom(run, s, g, t, false)
}

// Only the first durable claim may save a previously absent brief.
func (gate *RoomPreflightGate) checkRoom(run model.AgentRun, s *model.AgentTaskState, g *designGoal, t DesignTarget, firstClaim bool) (string, bool) {
	if g.Intent.Workflow != "design_document" || t.Kind != "room_render" {
		return "", false
	}
	if gate == nil || gate.conversationID != run.ConversationID {
		return "", t.ViewKey != "" || t.Structure != nil || t.ViewCount != 0 || t.Question != ""
	}
	r, ok := gate.sourceReport(run, s, g, t)
	if !ok || !g.validViews() {
		return "", true
	}
	if r.Control != nil && !g.Intent.PreserveStructure {
		return "", true
	}
	r, ok = gate.forTarget(r, t)
	if !ok {
		return "", true
	}
	ref := g.PageAssets[t.pageKey()]
	if g.RoomChecks || len(s.Counters) > 0 {
		snapshot, compatible := r.briefSnapshot(s, t, ref, g.RoomChecks)
		if !compatible {
			return "", true
		}
		if firstClaim && snapshot != nil {
			s.Counters = snapshot
		}
	}
	return "镜头与设施方位以下列核对结果为准，忽略前文与之冲突的建议。" + r.Guidance, true
}

// A normalized coordinate may round by one representable value on its
// trip through stored percentages. Never accept a rounded or shifted box.
func samePreflightBox(a, b analyzePlanBox) bool {
	same := func(x, y float64) bool { return math.Nextafter(x, y) == y }
	return same(a.X, b.X) && same(a.Y, b.Y) && same(a.Width, b.Width) && same(a.Height, b.Height)
}

func (gate *RoomPreflightGate) permitsBatch(run model.AgentRun, s *model.AgentTaskState, g *designGoal) bool {
	if !g.allowsDrawing(run.ID) {
		return true
	}
	for _, t := range g.Items {
		if t.ArtifactID != "" || t.ExecutionID != "" || !containsDesignID(g.BatchTargets, t.ID) {
			continue
		}
		if guide, required := gate.guidance(run, s, g, t); required && guide == "" {
			return false
		}
	}
	return true
}

// Previously accepted child tasks may settle after their evidence changed.
// Do not let a later chapter describe a room using a conflicting old brief.
func (x *runProcessorExecution) roomWritingGuide(s *model.AgentTaskState, title string) string {
	g := x.design
	if g.RoomChecks && x.p != nil {
		for _, t := range g.Items {
			if title == t.ID+" "+t.Label {
				if guide, required := x.p.RoomPreflight.guidance(x.lease.claim.Run, s, g, t); required && guide == "" {
					return "该房间原图约束待核，不得按房名推断家具与设备。"
				}
				break
			}
		}
	}
	return g.roomWritingGuide(s, title)
}
