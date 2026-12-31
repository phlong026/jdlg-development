package agent

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// Token correlates an answer with a question, not with a draw authorization.
// Only the trusted host may bind an answer to a verified source document.
type RoomClarification struct {
	ID           string   `json:"id"`
	PlanID       string   `json:"plan_id"`
	PageSHA256   string   `json:"page_sha256"`
	PlanRevision int      `json:"plan_revision"`
	Token        string   `json:"token"`
	Kind         string   `json:"kind"`
	Fields       []string `json:"fields"`
	Question     string   `json:"question"`
}

// The host checks the original attachment and both independent observations
// before submission. Digests bind those records for replay, not authentication.
type RoomEvidence struct {
	ID             string              `json:"id"`
	Token          string              `json:"token"`
	DocumentSHA256 string              `json:"document_sha256"`
	Detail         RoomEvidenceReading `json:"detail"`
	Survey2        RoomEvidenceReading `json:"survey2"`
}

type RoomEvidenceReading struct {
	Role              string `json:"role"`
	Token             string `json:"token"`
	DocumentSHA256    string `json:"document_sha256"`
	ObservationSHA256 string `json:"observation_sha256"`
	Enclosure         string `json:"enclosure,omitempty"`
	Support           string `json:"support,omitempty"`
}

// Clarifications returns one stable request per blocked room. A joint plan
// needs a separate delivery decision, not more construction evidence.
func (gate *RoomPreflightGate) Clarifications() []RoomClarification {
	if gate == nil {
		return nil
	}
	var out []RoomClarification
	for _, id := range slices.Sorted(maps.Keys(gate.reports)) {
		if q, ok := gate.clarification(id); ok {
			out = append(out, q)
		}
	}
	return out
}

func (gate *RoomPreflightGate) clarification(id string) (RoomClarification, bool) {
	r, ok := gate.reports[id]
	c := r.Control
	if question := gate.holds[id]; ok && question != "" && (r.Status == "ready" || c != nil && c.Mode == "joint") {
		return RoomClarification{ID: r.ID, PlanID: r.PlanID, PageSHA256: r.PageSHA256, PlanRevision: r.PlanRevision,
			Kind: "scene", Fields: []string{"scene"}, Question: question, Token: gate.reviewKey(r)}, true
	}
	if !ok || r.Status == "ready" || c != nil && c.Mode == "joint" {
		return RoomClarification{}, false
	}
	q := RoomClarification{ID: r.ID, PlanID: r.PlanID, PageSHA256: r.PageSHA256, PlanRevision: r.PlanRevision, Kind: "missing"}
	if r.Status == "conflict" {
		q.Kind = "conflict"
	}
	if c != nil {
		q.Fields = slices.Clone(c.Unresolved)
	}
	if len(q.Fields) == 0 {
		for _, issue := range r.Issues {
			if !slices.Contains(q.Fields, issue.Code) {
				q.Fields = append(q.Fields, issue.Code)
			}
		}
	}
	q.Question = r.ID + "（原图 " + r.PlanID + "）"
	switch {
	case c != nil && c.Mode == "detail" && len(c.Unresolved) > 0:
		q.Question += "请补充本层洗烘区的构造资料。"
		if slices.Contains(q.Fields, "enclosure_type") {
			q.Question += "设备后方的围护是护栏、封窗还是实墙？请提供标注该处的立面图。"
		}
		if slices.Contains(q.Fields, "installation_support") {
			q.Question += "洗烘设备和台面如何支承，独立落地还是固定在墙体上？请提供安装节点图或做法说明。"
		}
	case slices.Contains(q.Fields, "enclosure_disagreement"):
		q.Kind = "conflict"
		q.Question += "围护读数与其他证据不符，请核对本层立面和原图版本，确认设备后方的实际构造。"
	case slices.Contains(q.Fields, "incompatible_support"):
		q.Kind = "conflict"
		q.Question += "安装支承与现有证据不符，请核对本层设备节点和承托位置。"
	case slices.Contains(q.Fields, "partition_disagreement") || slices.Contains(q.Fields, "screen_disagreement"):
		q.Kind = "conflict"
		q.Question += "隔断资料不一致，请提供带端点位置和材质标注的平面与节点详图。"
	case slices.Contains(q.Fields, "no_coverage") || slices.Contains(q.Fields, "reference_outside_crop"):
		q.Question += "现有机位不能核实全部目标，请提供标明隔断、门洞和设备范围的完整平面图。"
	case slices.Contains(q.Fields, "equipment_unverified"):
		q.Question += "请提供本层设备区详图，标明台面范围、洗烘分格和水槽位置。"
	case q.Kind == "conflict":
		q.Question += "图纸信息有冲突，请确认当前采用的平面图版本，并补充该房间带尺寸和门窗标注的详图。"
	default:
		q.Question += "请提供本层带尺寸、墙体、门窗和固定设施标注的完整平面图。"
	}
	// A supplement to another floor must not invalidate this room's open
	// question. The report includes the source page, box, label and revision.
	binding := []any{"room-evidence-v1", gate.userID, gate.conversationID, gate.designVersion, gate.sources, r}
	for _, record := range gate.evidence {
		if record.ID == id {
			binding = append(binding, record)
		}
	}
	key, err := json.Marshal(binding)
	if err != nil {
		return RoomClarification{}, false
	}
	q.Token = bookHash(key)
	return q, true
}

func evidenceDigest(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (gate *RoomPreflightGate) validEvidence(e RoomEvidence, q RoomClarification) bool {
	a, b := e.Detail, e.Survey2
	if q.Kind != "missing" || e.Token != q.Token || !evidenceDigest(e.DocumentSHA256) ||
		a.Role != "detail" || b.Role != "survey2" || a.ObservationSHA256 == b.ObservationSHA256 ||
		a.Enclosure == "" && a.Support == "" || (a.Enclosure == "") != (b.Enclosure == "") || (a.Support == "") != (b.Support == "") ||
		a.Enclosure != "" && !slices.Contains(q.Fields, "enclosure_type") || a.Support != "" && !slices.Contains(q.Fields, "installation_support") {
		return false
	}
	for _, r := range gate.reports {
		if e.DocumentSHA256 == r.PageSHA256 {
			return false
		}
	}
	for _, v := range []RoomEvidenceReading{a, b} {
		if v.Token != q.Token || v.DocumentSHA256 != e.DocumentSHA256 || !evidenceDigest(v.ObservationSHA256) || v.ObservationSHA256 == e.DocumentSHA256 ||
			!oneOf(v.Enclosure, "", "railing", "solid", "glazing") || !oneOf(v.Support, "", "wall", "floor") {
			return false
		}
		for _, old := range gate.evidence {
			if v.ObservationSHA256 == old.Detail.ObservationSHA256 || v.ObservationSHA256 == old.Survey2.ObservationSHA256 {
				return false
			}
		}
	}
	return true
}

// WithEvidence accepts only missing installation facts on an already
// verified equipment band. Other changes require a new preflight snapshot.
// A disagreement keeps both observations and the resulting hold.
func (gate *RoomPreflightGate) WithEvidence(ctx context.Context, e RoomEvidence) (*RoomPreflightGate, error) {
	if gate == nil || ctx == nil {
		return nil, ErrToolResultInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q, ok := gate.clarification(e.ID)
	if !ok || gate.reports[e.ID].Control == nil || gate.reports[e.ID].Control.Mode != "detail" || !gate.validEvidence(e, q) {
		return nil, ErrToolResultInvalid
	}
	var rooms []preflightRoom
	if err := json.Unmarshal(gate.payload, &rooms); err != nil {
		return nil, ErrToolResultInvalid
	}
	i := slices.IndexFunc(rooms, func(r preflightRoom) bool { return r.ID == e.ID })
	if i < 0 || rooms[i].Structure == nil {
		return nil, ErrToolResultInvalid
	}
	s := rooms[i].Structure
	// One original reader may have seen a mark that the other could not
	// confirm. Never erase a conflicting mark from either source.
	fill := func(dst *string, value string) bool {
		if value == "" {
			return true
		}
		if !oneOf(*dst, "", "unknown", value) {
			return false
		}
		*dst = value
		return true
	}
	if !fill(&s.Detail.Enclosure, e.Detail.Enclosure) || !fill(&s.Survey.Enclosure, e.Survey2.Enclosure) ||
		!fill(&s.Detail.Support, e.Detail.Support) || !fill(&s.Survey.Support, e.Survey2.Support) {
		return nil, ErrToolResultInvalid
	}
	raw, err := json.Marshal(rooms)
	if err != nil {
		return nil, err
	}
	next, err := NewRoomPreflightGate(ctx, gate.userID, gate.conversationID, gate.designVersion, gate.sources, raw)
	if err != nil {
		return nil, err
	}
	next.evidence = append(slices.Clone(gate.evidence), e)
	return next, nil
}

// Evidence returns the ordered supplement records for audit and replay on
// the original frozen snapshot. The original gate remains unchanged.
func (gate *RoomPreflightGate) Evidence() []RoomEvidence {
	if gate == nil {
		return nil
	}
	return slices.Clone(gate.evidence)
}
