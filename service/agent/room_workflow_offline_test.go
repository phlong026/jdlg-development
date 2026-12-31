package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"service/model"
)

// Exercise the worker's real lookup against a single operator-compiled packet.
// This checks the runtime mount and geometry, not the original plan or consent.
func TestOfflineRoomPacket(t *testing.T) {
	if os.Getenv("JDLG_AGENT_OFFLINE_TEST") != "1" {
		t.Skip("requires localdev/agent-offline.sh")
	}
	dir := os.Getenv("AGENT_ROOM_DELIVERY_DIR")
	entries, err := os.ReadDir(dir)
	if err != nil || !filepath.IsAbs(dir) || len(entries) != 1 {
		t.Fatal("one compiled room packet required")
	}
	info, err := entries[0].Info()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		t.Fatal("invalid packet file")
	}
	raw, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	var packet roomWorkflowPacket
	if err != nil || !strictWorkflowJSON(raw, &packet) || len(packet.Scene.Rooms) == 0 {
		t.Fatal("invalid workflow snapshot")
	}
	run := model.AgentRun{UserID: packet.Owner, ConversationID: 1}
	g := designGoal{Version: 1, RoomWorkflowRequired: true, Sources: []string{"att_" + strings.Repeat("a", 32)}, PageAssets: map[string]model.AgentInternalObject{}}
	for _, r := range packet.Scene.Rooms {
		g.Items = append(g.Items, DesignTarget{ID: r.ID, Kind: "room_render"})
		g.PageAssets[r.Page] = model.AgentInternalObject{SHA256: r.PageHash}
	}
	worker := RunProcessor{RequireRoomWorkflow: true, RoomDeliveryDir: dir}
	gate := worker.workflowGate(t.Context(), run, &g)
	if gate == nil || gate.scene == nil || len(gate.reports) != len(g.Items) {
		t.Fatal("indexed packet did not bind")
	}
	quoted, held, views := 0, 0, 0
	for _, p := range gate.deliveryPlans() {
		if p.Question != nil {
			if len(p.Targets) != 0 {
				t.Fatal("unresolved room quoted")
			}
			held++
		} else {
			if len(p.Targets) == 0 {
				t.Fatal("ready room missing shot")
			}
			quoted++
			views += len(p.Targets)
		}
	}
	t.Logf("rooms=%d ready=%d held=%d views=%d", len(g.Items), quoted, held, views)
	delete(g.PageAssets, packet.Scene.Rooms[0].Page)
	if worker.workflowGate(t.Context(), run, &g) != nil {
		t.Fatal("accepted missing source page")
	}
}
