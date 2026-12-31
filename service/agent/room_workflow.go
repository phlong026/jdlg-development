package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"service/model"
)

const missingRoomWorkflow = "房间结构资料待补。请提供所选楼层带房间范围、门窗、隔断及固定设施标注的原图，核对三维机位后回复「继续」。"

// The operator's read-only evidence store is separate from conversation data.
// A packet carries no task, quote, answer token, user text or artifact grants.
type roomWorkflowPacket struct {
	Owner   int64             `json:"owner"`
	Payload json.RawMessage   `json:"payload"`
	Scene   roomSceneEvidence `json:"scene"`
}
type roomSceneEvidence struct {
	Documents   map[string]string `json:"documents,omitempty"`
	Version     string            `json:"version"`
	Digest      string            `json:"scene_sha256"`
	PayloadHash string            `json:"payload_sha256"`
	Rooms       []roomSceneRow    `json:"rooms"`
}
type roomSceneRow struct {
	Details  []roomSceneDetail `json:"details,omitempty"`
	Poses    []roomScenePose   `json:"poses,omitempty"`
	ID       string            `json:"id"`
	Page     string            `json:"plan_id"`
	PageHash string            `json:"page_sha256"`
	Frames   int               `json:"frames"`
	Blockers []string          `json:"blockers"`
}

func (g *designGoal) usesRoomGate() bool {
	return g.Intent.Workflow == "design_document" || g.RoomWorkflowRequired && g.Intent.Workflow == "room_render"
}

// An old file can coexist with a new indexed proposal in the same chat.
// Explicit injection and invalid snapshots stay scoped to this conversation.
func (p *RunProcessor) canResolveWorkflow() bool {
	return p.RoomDeliveryDir != "" && (p.RoomPreflight == nil || p.RoomPreflight.fromFile)
}

func (g *designGoal) roomPages() map[string]string {
	pages := map[string]string{}
	for _, t := range g.Items {
		if t.Kind == "room_render" {
			pages[t.pageKey()] = g.PageAssets[t.pageKey()].SHA256
		}
	}
	return pages
}
func workflowFilename(owner int64, pages map[string]string) string {
	b, _ := json.Marshal(pages)
	return fmt.Sprintf("rooms-%d-%s.json", owner, bookHash(b))
}

// Reject aliases, missing fields, duplicate keys, unknown grants and null scalars.
// RawMessage is validated again as typed preflight data, never as a verdict.
func strictWorkflowJSON(data []byte, dst any) bool {
	if len(data) > 1<<20 || !utf8.Valid(data) || !json.Valid(data) {
		return false
	}
	nodes := 0
	raw, err := responsesJSONValue(json.NewDecoder(bytes.NewReader(data)), 0, &nodes)
	if err != nil || json.Unmarshal(data, dst) != nil {
		return false
	}
	b, err := json.Marshal(dst)
	var canonical any
	return err == nil && json.Unmarshal(b, &canonical) == nil && reflect.DeepEqual(raw, canonical)
}

// Legacy manifests bind the original page. Recompiled surveys also pin the
// source PDF, so changing a document cannot silently reuse equal page images.
func (scene roomSceneEvidence) validDocuments() bool {
	if scene.Version == "scene-gate-v1" {
		return scene.Documents == nil
	}
	if scene.Version != "scene-gate-v2" || len(scene.Documents) == 0 {
		return false
	}
	used := map[string]bool{}
	for _, row := range scene.Rooms {
		key, _, ok := strings.Cut(row.Page, "P")
		if !ok || !evidenceDigest(scene.Documents[key]) {
			return false
		}
		used[key] = true
	}
	return len(used) == len(scene.Documents)
}

func (gate *RoomPreflightGate) bindScene(scene roomSceneEvidence) error {
	payload, err := json.Marshal(json.RawMessage(gate.payload))
	if err != nil || !scene.validDocuments() || !evidenceDigest(scene.Digest) || scene.PayloadHash != bookHash(payload) || len(scene.Rooms) != len(gate.reports) {
		return ErrToolResultInvalid
	}
	holds := map[string]string{}
	seen := map[string]bool{}
	for _, row := range scene.Rooms {
		r, ok := gate.reports[row.ID]
		if len(row.Details) > 0 && scene.Version != "scene-gate-v2" {
			return ErrToolResultInvalid
		}
		if !ok || seen[row.ID] || r.Control == nil || r.PlanID != row.Page || row.PageHash != r.PageSHA256 || row.Blockers == nil || row.Frames < 0 || len(row.Blockers) > 32 || row.Frames > 128 {
			return ErrToolResultInvalid
		}
		seen[row.ID] = true
		switch {
		case slices.Contains(row.Blockers, "unresolved_edges"):
			var sides []string
			for _, edge := range []struct{ key, label string }{
				{"edge_top", "上侧"}, {"edge_right", "右侧"}, {"edge_bottom", "下侧"}, {"edge_left", "左侧"},
			} {
				if slices.Contains(row.Blockers, edge.key) {
					sides = append(sides, edge.label)
				}
			}
			location := "待核边界"
			if len(sides) > 0 {
				location = "图纸" + strings.Join(sides, "、") + "的边界"
			}
			holds[row.ID] = "请用本层立面或节点图标明" + location + "是实墙、门窗、栏杆还是开放分区。"
			if slices.Contains(row.Blockers, "possible_corner") {
				holds[row.ID] += "请补转角窗详图，标出转角柱位置和窗台高度。"
			}
		case slices.Contains(row.Blockers, "camera_coverage") || slices.Contains(row.Blockers, "panel_obscured") || slices.Contains(row.Blockers, "ambiguous_partition"):
			holds[row.ID] = "请补充隔断的高度、材质、门洞与可通行范围，确认能否看到被遮挡的设施。"
		case len(row.Blockers) > 0:
			holds[row.ID] = "三维预检仍有疑点，请核实墙体、门窗和固定设施位置并复核机位。"
		case row.Frames == 0 || row.Frames != len(row.Poses):
			holds[row.ID] = "三维机位数与原分镜不一致，请按新分镜核对覆盖范围后重新确认报价。"
		case len(r.Control.Views) > 0 && len(r.Control.Views[0].MustShow) == 0 && !slices.ContainsFunc(r.Control.Views[0].Camera.Targets, func(t cameraObservation) bool { return t.Required }):
			holds[row.ID] = "请标注本房间至少一个必须入镜的门窗或固定设施，以便成图后核实。"
		case !r.useScenePoses(row.Poses, row.Details...):
			holds[row.ID] = "原图与三维机位、遮挡或必看构件未对齐，请重新核对分镜和门洞范围。"
			if len(row.Details) > 0 {
				holds[row.ID] = "补充构造与图纸或机位未对齐，请核对墙线、隔断材质、尺寸和开口范围。"
			}
		default:
			gate.reports[row.ID] = r
		}
	}
	gate.scene, gate.holds = &scene, holds
	return nil
}

// Compile an operator-verified scene into a reusable packet. Tokens bound
// to another conversation must never be transported through this entry point.
func PrepareRoomWorkflow(ctx context.Context, data []byte) ([]byte, error) {
	var req struct {
		Delivery json.RawMessage   `json:"delivery"`
		Scene    roomSceneEvidence `json:"scene"`
	}
	if !strictWorkflowJSON(data, &req) {
		return nil, ErrToolResultInvalid
	}
	gate, err := loadDelivery(ctx, req.Delivery)
	if err != nil || len(gate.evidence) != 0 || gate.scene != nil || gate.bindScene(req.Scene) != nil {
		return nil, ErrToolResultInvalid
	}
	pages := map[string]string{}
	for _, r := range gate.reports {
		pages[r.PlanID] = r.PageSHA256
	}
	return json.Marshal(struct {
		Filename string             `json:"filename"`
		Packet   roomWorkflowPacket `json:"packet"`
		Plans    []RoomDeliveryPlan `json:"plans"`
	}{workflowFilename(gate.userID, pages), roomWorkflowPacket{gate.userID, gate.payload, req.Scene}, gate.deliveryPlans()})
}

func (p *RunProcessor) workflowGate(ctx context.Context, run model.AgentRun, g *designGoal) *RoomPreflightGate {
	if !g.RoomWorkflowRequired || !p.canResolveWorkflow() {
		return p.RoomPreflight
	}
	if gate := p.RoomPreflight; gate != nil && gate.scene != nil && gate.designVersion == g.Version {
		// A free plan edit advances the plan revision without starting a new
		// design. Every report in a validated packet shares the same revision.
		for _, report := range gate.reports {
			if report.PlanRevision == g.PlanRevision {
				return gate
			}
			break
		}
	}
	pages := g.roomPages()
	if len(pages) == 0 || !filepath.IsAbs(p.RoomDeliveryDir) {
		return nil
	}
	for _, sha := range pages {
		if !evidenceDigest(sha) {
			return nil
		}
	}
	file := filepath.Join(p.RoomDeliveryDir, workflowFilename(run.UserID, pages))
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		return nil
	}
	invalid := &RoomPreflightGate{userID: run.UserID, conversationID: run.ConversationID}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return invalid
	}
	f, err := os.Open(file)
	if err != nil {
		return invalid
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	var packet roomWorkflowPacket
	if err != nil || !strictWorkflowJSON(b, &packet) || packet.Owner != run.UserID {
		return invalid
	}
	ctx, cancel := context.WithTimeout(ctx, runTaskStateTimeout)
	defer cancel()
	gate, err := NewRoomPreflightGate(ctx, run.UserID, run.ConversationID, g.Version, g.Sources, packet.Payload)
	if err != nil || gate.bindScene(packet.Scene) != nil {
		return invalid
	}
	found := map[string]string{}
	for _, r := range gate.reports {
		found[r.PlanID] = r.PageSHA256
	}
	if !maps.Equal(pages, found) {
		return invalid
	}
	return gate
}

// Scope the computed gate to a single worker claim, never the shared processor.
func (x *runProcessorExecution) resolveWorkflow(ctx context.Context, g *designGoal) {
	if !g.RoomWorkflowRequired || !x.p.canResolveWorkflow() || len(g.roomPages()) == 0 {
		return
	}
	scoped := *x.p
	scoped.RoomPreflight = x.p.workflowGate(ctx, x.lease.claim.Run, g)
	x.p = &scoped
}

func (g *designGoal) haltWorkflow(note string) {
	if !g.RoomWorkflowRequired || !strings.HasPrefix(note, "房间结构") {
		return
	}
	// A withdrawn packet may leave a paid child in flight. Preserve its
	// identity and price for settlement, but never revive the old approval.
	g.Quote.ApprovedRun = 0
	g.FullBatch = nil
	g.BatchRun, g.BatchTargets, g.OrderedBatch = 0, nil, false
}
