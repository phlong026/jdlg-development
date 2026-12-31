package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// Use the private four-floor replay's real PDF, catalog and repository. No
// drawing grant or evidence rebinding: both passes run as the packet owner.
type roomGateReplay struct {
	owner int64
	dir   string
	edge  int
	plans []RoomDeliveryPlan
}

func TestFullBatchMySQLRoomGateReplay(t *testing.T) {
	root := os.Getenv("JDLG_REPLAY_WORKFLOW")
	if root == "" {
		t.Skip("requires private output from room_workflow")
	}
	dir := filepath.Join(root, "packets")
	files, err := os.ReadDir(dir)
	if !filepath.IsAbs(root) || err != nil || len(files) != 1 || files[0].Type()&os.ModeSymlink != 0 {
		t.Fatal("expected one frozen workflow")
	}
	var packet roomWorkflowPacket
	raw, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
	if err != nil || !strictWorkflowJSON(raw, &packet) || packet.Owner < 1 {
		t.Fatal("invalid packet")
	}
	var plans []RoomDeliveryPlan
	raw, err = os.ReadFile(filepath.Join(root, "plans.json"))
	if err != nil || json.Unmarshal(raw, &plans) != nil || len(plans) == 0 || len(plans) != len(packet.Scene.Rooms) {
		t.Fatal("invalid delivery plans")
	}
	edge, err := strconv.Atoi(os.Getenv("JDLG_REPLAY_SURVEY_EDGE"))
	if err != nil || edge < 1 || edge > readDocumentPageEdge {
		t.Fatal("specify the survey raster long edge in pixels")
	}
	t.Setenv("JDLG_GEOMETRY_REPLAY", "1")
	t.Setenv("JDLG_ROOM_REPLAY", "1")
	for _, scenario := range []string{"current-pages", "survey-pages"} {
		t.Run(scenario, func(t *testing.T) {
			test := &roomGateReplay{packet.Owner, dir, 0, plans}
			if scenario == "survey-pages" {
				test.edge = edge
			}
			replayFourFloors(t, scenario, false, test)
		})
	}
}

func (test *roomGateReplay) verify(t *testing.T, g designGoal) {
	t.Helper()
	if !g.RoomWorkflowRequired || !g.RoomChecks || g.Quote.ApprovedRun != 0 {
		t.Fatal("worker did not require explicit controlled review")
	}
	pages := g.roomPages()
	mismatch := map[string]bool{}
	var expected, actual []string
	held := 0
	for _, p := range test.plans {
		if pages[p.Room.PlanID] != p.Room.PageSHA256 {
			mismatch[p.Room.PlanID] = true
		}
		if p.Question != nil {
			held++
			expected = append(expected, "hold:"+p.Room.ID)
		} else {
			expected = append(expected, p.Targets...)
		}
	}
	full, _, _ := g.fullBatchOffer()
	if len(mismatch) > 0 {
		if test.edge != 0 || g.Note != missingRoomWorkflow || g.Quote.Code != "" || g.batchToken() != "" || full != "" {
			t.Fatalf("unbound pages=%d, requested survey edge=%d, offer=%t", len(mismatch), test.edge, g.Quote.Code != "")
		}
		t.Logf("page hashes differ on %d/%d selected pages; no quote, no draw, no charge", len(mismatch), len(pages))
		return
	}
	for _, item := range g.Items {
		if item.Kind != "room_render" {
			continue
		}
		if item.Question != "" {
			actual = append(actual, "hold:"+item.ID)
			continue
		}
		if item.Structure == nil || item.ViewKey == "" {
			t.Fatal("uncontrolled target")
		}
		actual = append(actual, item.ID)
	}
	slices.Sort(expected)
	slices.Sort(actual)
	if !slices.Equal(actual, expected) || g.Quote.Code == "" || g.batchToken() == "" || held > 0 && full != "" {
		t.Fatalf("controlled offer mismatch: targets=%d expected=%d held=%d note=%q", len(actual), len(expected), held, g.Note)
	}
	t.Logf("matched %d frozen pages, rooms=%d, held=%d, room views=%d, no approval or charge", len(pages), len(test.plans), held, len(actual)-held)
}
