package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"service/model"
)

// Use the private four-floor replay's real PDF, catalog and repository. No
// evidence rebinding. All scenarios run as the packet owner in the test DB.
type roomGateReplay struct {
	owner       int64
	dir         string
	edge        int
	plans       []RoomDeliveryPlan
	workerPages map[int][]byte
	documents   map[string]string
	execute     bool
}

func loadGateReplay(t *testing.T, root string) *roomGateReplay {
	t.Helper()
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
	return &roomGateReplay{owner: packet.Owner, dir: dir, plans: plans, documents: packet.Scene.Documents}
}

// This particular replay has one PDF. Load only its selected, byte-exact
// worker pages. The unused alternative stays on the original PDF path.
func replayWorkerPages(dir string, plans []RoomDeliveryPlan) (map[int][]byte, error) {
	info, err := os.Lstat(dir)
	if err != nil || !filepath.IsAbs(dir) || !info.IsDir() || len(plans) == 0 {
		return nil, fmt.Errorf("missing worker pages")
	}
	pages := map[int][]byte{}
	for _, p := range plans {
		id := p.Room.PlanID
		n, err := strconv.Atoi(strings.TrimPrefix(id, "D1P"))
		if err != nil || n < 1 || id != "D1P"+strconv.Itoa(n) {
			return nil, fmt.Errorf("unexpected page key")
		}
		if _, exists := pages[n]; !exists {
			path := filepath.Join(dir, id+".png")
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > model.AgentInternalMaxBytes {
				return nil, fmt.Errorf("missing worker page %s", id)
			}
			pages[n], err = os.ReadFile(path)
			if err != nil {
				return nil, err
			}
		}
		if hashOf(pages[n]) != p.Room.PageSHA256 {
			return nil, fmt.Errorf("changed worker page %s", id)
		}
	}
	return pages, nil
}

func TestFullBatchMySQLRoomGateReplay(t *testing.T) {
	root := os.Getenv("JDLG_REPLAY_WORKFLOW")
	if root == "" {
		t.Skip("requires private output from room_workflow")
	}
	edge, err := strconv.Atoi(os.Getenv("JDLG_REPLAY_SURVEY_EDGE"))
	if err != nil || edge < 1 || edge > readDocumentPageEdge {
		t.Fatal("specify the survey raster long edge in pixels")
	}
	t.Setenv("JDLG_GEOMETRY_REPLAY", "1")
	t.Setenv("JDLG_ROOM_REPLAY", "1")
	survey := loadGateReplay(t, root)
	run := func(name string, test *roomGateReplay) {
		t.Run(name, func(t *testing.T) {
			if test.owner != survey.owner {
				t.Fatal("workflow owner changed")
			}
			replayFourFloors(t, name, false, test)
		})
	}
	if current := os.Getenv("JDLG_REPLAY_CURRENT_WORKFLOW"); current != "" {
		run("legacy-packet", survey)
		test := loadGateReplay(t, current)
		test.execute = true
		run("current-pages", test)
	} else {
		run("current-pages", survey)
	}
	survey.edge = edge
	run("survey-pages", survey)
	dir, pages := os.Getenv("JDLG_REPLAY_WORKER_WORKFLOW"), os.Getenv("JDLG_REPLAY_WORKER_PAGES")
	if dir != "" || pages != "" {
		test := loadGateReplay(t, dir)
		test.workerPages, err = replayWorkerPages(pages, test.plans)
		if err != nil {
			t.Fatal(err)
		}
		test.execute = true
		run("worker-pages", test)
	}
}

func (test *roomGateReplay) verify(t *testing.T, g designGoal, split *replayPlanPages) {
	t.Helper()
	if !g.RoomWorkflowRequired || !g.RoomChecks || g.Quote.ApprovedRun != 0 {
		t.Fatal("worker did not require explicit controlled review")
	}
	pages := g.roomPages()
	mismatch := map[string]bool{}
	var expected, actual []string
	floors := map[string]bool{}
	frames := map[string]*structureView{}
	held := 0
	for _, p := range test.plans {
		if pages[p.Room.PlanID] != p.Room.PageSHA256 {
			mismatch[p.Room.PlanID] = true
		}
		if p.Question != nil {
			if len(p.Targets) != 0 {
				t.Fatal("held room should not have a billable frame")
			}
			held++
			expected = append(expected, "hold:"+p.Room.ID)
		} else {
			if p.Room.Control == nil || len(p.Targets) == 0 || len(p.Targets) != len(p.Room.Control.Views) {
				t.Fatal("incomplete frame schedule")
			}
			for i, id := range p.Targets {
				if id != p.Room.targetID(i) || frames[id] != nil {
					t.Fatal("duplicate or misplaced frame")
				}
				frames[id] = p.Room.Control.Views[i].snapshot()
			}
			expected = append(expected, p.Targets...)
		}
	}
	full, _, _ := g.fullBatchOffer()
	if len(mismatch) > 0 {
		if test.execute || test.edge != 0 || g.Note != missingRoomWorkflow || g.Quote.Code != "" || g.batchToken() != "" || full != "" {
			t.Fatalf("unbound pages=%d, requested survey edge=%d, offer=%t", len(mismatch), test.edge, g.Quote.Code != "")
		}
		t.Logf("page hashes differ on %d/%d selected pages; no quote, no draw, no charge", len(mismatch), len(pages))
		return
	}
	for _, item := range g.Items {
		if item.Kind != "room_render" {
			if item.Kind != "color_plan" || floors[item.ID] || pages[item.ID] == "" || item.Question != "" {
				t.Fatal("invalid floor or charge")
			}
			floors[item.ID] = true
			continue
		}
		if item.Question != "" {
			row, ok := designQueryItem(&g, item)
			if !ok || row.Status != "unavailable" || row.Question != item.Question ||
				g.acceptsBatch(mobileBatchPrefix+g.batchToken()+" "+item.ID, g.LastRun) {
				t.Fatal("unverified room selectable or missing from mobile review")
			}
			actual = append(actual, "hold:"+item.ID)
			continue
		}
		if item.Structure == nil || item.ViewKey == "" || !reflect.DeepEqual(item.Structure, frames[item.ID]) || item.Page < 1 || item.Page > len(split.pages) {
			t.Fatal("uncontrolled target or wrong camera", item.ID)
		}
		page, reference := split.pages[item.Page-1], item.Structure.Reference
		if reference.Width != int(page.Width) || reference.Height != int(page.Height) {
			t.Fatal("camera control does not match worker pixels", item.ID)
		}
		actual = append(actual, item.ID)
	}
	slices.Sort(expected)
	slices.Sort(actual)
	price := len(pages) + len(expected) - held
	if len(floors) != len(pages) || len(test.workerPages) > 0 && len(test.workerPages) != len(pages) || g.Quote.Unit != 20 ||
		!strings.Contains(g.statusText(), fmt.Sprintf("剩余 %d 张，每张 20 灵石，预计还需 %d 灵石", price, 20*price)) ||
		!slices.Equal(actual, expected) || g.Quote.Code == "" || g.batchToken() == "" || held > 0 && full != "" {
		t.Fatalf("controlled offer mismatch: targets=%d expected=%d held=%d note=%q", len(actual), len(expected), held, g.Note)
	}
	t.Logf("matched %d frozen pages, rooms=%d, held=%d, room views=%d, no approval or charge", len(pages), len(test.plans), held, len(actual)-held)
}

func TestRoomWorkflowReplayRequiresExactWorkerInputs(t *testing.T) {
	raw := []byte("original worker bytes")
	dir := t.TempDir()
	page := filepath.Join(dir, "D1P2.png")
	if err := os.WriteFile(page, raw, 0600); err != nil {
		t.Fatal(err)
	}
	plans := []RoomDeliveryPlan{{Room: RoomPreflightReport{PlanID: "D1P2", PageSHA256: hashOf(raw)}}}
	got, err := replayWorkerPages(dir, plans)
	if err != nil || len(got) != 1 || string(got[2]) != string(raw) {
		t.Fatal("did not preserve worker bytes", err)
	}
	for _, id := range []string{"D1P1", "D2P2", "D1P02", "../D1P2"} {
		plans[0].Room.PlanID = id
		if _, err := replayWorkerPages(dir, plans); err == nil {
			t.Fatalf("missing or wrong worker page %q", id)
		}
	}
	plans[0].Room.PlanID = "D1P2"
	plans[0].Room.PageSHA256 = hashOf([]byte("other worker bytes"))
	if _, err := replayWorkerPages(dir, plans); err == nil {
		t.Fatal("different worker bytes matched")
	}
}
