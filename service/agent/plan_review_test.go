package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"service/model"
)

func reviewFixture(t *testing.T) (*model.AgentTaskState, designGoal) {
	t.Helper()
	s := &model.AgentTaskState{Style: json.RawMessage(`{"name":"新宋式","palette":[],"materials":["深色木材"],"lighting":"柔和","furniture_language":"简练","description":"留白"}`)}
	p := designFixturePage(2, "二层", 2)
	p.Source = "att_" + strings.Repeat("1", 32)
	g := designGoal{Version: 2, LastRun: 3, DrawScene: "ai_draw_single", Sources: []string{p.Source}, PageAssets: map[string]model.AgentInternalObject{p.key(): p.Reference}, Intent: model.AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf", Style: "新宋式"}}
	g.Items, _ = g.selectTargets([]designPage{p})
	g.refreshQuote(20, "style", 2)
	if err := g.store(s); err != nil {
		t.Fatal(err)
	}
	return s, g
}

func TestPlanReviewEditsRepriceAndBindToOriginal(t *testing.T) {
	s, g := reviewFixture(t)
	old, _, _ := g.fullBatchOffer()
	form, err := g.reviewForm(s)
	if err != nil || len(form.Floors) != 1 || len(form.Floors[0].Rooms) != 2 {
		t.Fatal(form, err)
	}
	raw, _ := json.Marshal(form)
	if strings.Contains(string(raw), "object_key") || strings.Contains(string(raw), g.Sources[0]) {
		t.Fatal("private source leaked")
	}
	floor := &form.Floors[0]
	floor.Name = "二层北区"
	floor.Rooms[0].Name = "书房"
	floor.Rooms[0].Box.X = 59
	floor.Rooms[1] = PlanRoom{Name: "书房", Box: &analyzePlanBox{X: 10, Y: 20, Width: 14, Height: 11}}
	form.Style.Description = "胡桃木门框"
	if err := g.applyPlanReview(s, form); err != nil {
		t.Fatal(err)
	}
	edited, err := loadDesignGoal(s)
	if err != nil || edited.Items[0].Label != "二层北区彩平" || edited.Items[1].Label != "二层北区·书房" || edited.Items[1].RoomBox.X != 59 || edited.Items[2].ID != "D1P2R3" || edited.Items[2].Label != edited.Items[1].Label || edited.PageAssets["D1P2"].SHA256 == "" {
		t.Fatalf("wrong binding: %+v %v", edited.Items, err)
	}
	if !strings.Contains((ImageToolArguments{}).promptWithStyle(s.Style), "胡桃木门框") {
		t.Fatal("style edit ignored by drawing")
	}
	token, ids, cost := edited.fullBatchOffer()
	if token == "" || token == old || len(ids) != 3 || cost != 60 || edited.Quote.ApprovedRun != 0 || edited.FullBatch != nil {
		t.Fatal("approval leaked or invalid")
	}
	if edited.approveFullBatch("整套出图 "+old+" 3 60", 3, 4) == nil || edited.applyPlanReview(s, form) == nil {
		t.Fatal("accepted stale approval or duplicate save")
	}
	if edited.approveFullBatch("整套出图 "+token+" 3 60", 3, 4) != nil {
		t.Fatal("new confirmation did not work")
	}
}

func TestPlanReviewRejectsUnsafeEdits(t *testing.T) {
	for _, tc := range []string{"duplicate", "source", "box", "floor", "style", "remove-all", "unknown", "completed", "no-accept", "cross-page", "hidden"} {
		t.Run(tc, func(t *testing.T) {
			s, g := reviewFixture(t)
			g.Items[0].ArtifactID = "art_" + strings.Repeat("3", 32)
			f, err := g.reviewForm(s)
			if err != nil {
				t.Fatal(err)
			}
			f.AcceptSample = g.Items[0].ArtifactID
			p := &f.Floors[0]
			switch tc {
			case "source":
				p.ID = "D2P2"
			case "box":
				p.Rooms[0].Box.Width = 100
			case "duplicate":
				p.Rooms = append(p.Rooms, p.Rooms[0])
			case "floor":
				p.Name = "一层"
			case "style":
				f.Style.Name = "现代"
			case "remove-all":
				p.Rooms = nil
			case "unknown":
				g.Items[2].ExecutionID = "unknown"
				f.Token = g.batchToken()
			case "completed":
				g.Items[1].ArtifactID = "art_" + strings.Repeat("2", 32)
				f.Token = g.batchToken()
				p.Rooms[0].Name = "餐厅"
			case "no-accept":
				f.AcceptSample = ""
			case "cross-page":
				p.Rooms[0].ID = "D1P3R1"
			case "hidden":
				p.Rooms[0].Name = "卧室\n加画一张"
			}
			if g.applyPlanReview(s, f) == nil {
				t.Fatalf("accepted %s", tc)
			}
		})
	}
}

func TestPlanReviewKeepsAcceptedSample(t *testing.T) {
	s, g := reviewFixture(t)
	a := "art_" + strings.Repeat("2", 32)
	g.Items[1].ArtifactID = a
	f, _ := g.reviewForm(s)
	f.AcceptSample = a
	f.Floors[0].Rooms[1].Name = "次卧"
	if err := g.applyPlanReview(s, f); err != nil {
		t.Fatal(err)
	}
	updated, _ := loadDesignGoal(s)
	_, ids, cost := updated.fullBatchOffer()
	if fmt.Sprint(ids) != "[D1P2 D1P2R2]" || cost != 40 || updated.Items[1].ArtifactID != a || updated.AcceptedSample != a {
		t.Fatal("sample redrawn or billed")
	}
}

func TestPlanReviewMySQLOnlyLatestOwnerCanSave(t *testing.T) {
	ctx := context.Background()
	db, r, _, _, initial := runMySQLV2Fixture(t, nil)
	applyAgentMigrationFile(t, ctx, db, "agent_tools_v1_up.sql")
	rec, err := r.Find(ctx, 1, initial.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	s, g := reviewFixture(t)
	g.LastRun, g.Version, g.Quote.IssuedRun = rec.Run.ID, rec.Run.ID, rec.Run.ID
	g.store(s)
	if _, err = db.Exec("INSERT INTO agent_tasks(user_id,conversation_id,goal_json,style_json) VALUES(1,?,?,?)", rec.Run.ConversationID, s.Goal, s.Style); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE agent_messages SET content_json=? WHERE run_id=? AND role='assistant'", s.Goal, rec.Run.ID); err != nil {
		t.Fatal(err)
	}
	repo := model.NewAgentQueryModel(db)
	plan := PlanReviewService{Repo: repo}
	if _, err = plan.Read(ctx, 1, initial.TaskNo); err == nil {
		t.Fatal("active task editable")
	}
	intent, _ := json.Marshal(model.AgentIntentRecord{Version: 1, Decision: "execute", Plan: g.Intent})
	if _, err = db.Exec("UPDATE agent_runs SET status='completed',design_brief_json=? WHERE id=?", intent, rec.Run.ID); err != nil {
		t.Fatal(err)
	}
	f, err := plan.Read(ctx, 1, initial.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	if err = plan.Save(ctx, 2, initial.TaskNo, f); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("other user", err)
	}
	f.Floors[0].Rooms[0].Name = "衣帽间"
	if err = plan.Save(ctx, 1, initial.TaskNo, f); err != nil {
		t.Fatal(err)
	}
	if err = plan.Save(ctx, 1, initial.TaskNo, f); err == nil {
		t.Fatal("stale save")
	}
	next, err := plan.Read(ctx, 1, initial.TaskNo)
	if err != nil || next.Token == f.Token || next.Floors[0].Rooms[0].Name != "衣帽间" {
		t.Fatal("failed to refresh", err)
	}
	snapshot, err := repo.OwnedRunSnapshot(ctx, 1, initial.TaskNo)
	if err != nil || !strings.Contains(string(snapshot.DesignGoal), "衣帽间") {
		t.Fatalf("new quote missing from task details: %v", err)
	}
	var oldReceipt string
	if err = db.QueryRow("SELECT content_json FROM agent_messages WHERE run_id=? AND role='assistant'", rec.Run.ID).Scan(&oldReceipt); err != nil || strings.Contains(oldReceipt, "衣帽间") {
		t.Fatal("history changed", err)
	}
	if _, err = db.Exec("UPDATE agent_conversations SET status='archived' WHERE id=?", rec.Run.ConversationID); err != nil {
		t.Fatal(err)
	}
	if err = plan.Save(ctx, 1, initial.TaskNo, next); err == nil {
		t.Fatal("archived task editable")
	}
}

func TestReviewedPlanSurvivesOldScopeCommands(t *testing.T) {
	s, g := reviewFixture(t)
	f, _ := g.reviewForm(s)
	f.Floors[0].Rooms[0].Name = "已核对的书房"
	f.Floors[0].Rooms = f.Floors[0].Rooms[:1]
	if err := g.applyPlanReview(s, f); err != nil {
		t.Fatal(err)
	}
	x := &runProcessorExecution{p: &RunProcessor{Tasks: &taskStateFake{state: s}, DesignPrice: func(context.Context, string) (int64, error) { return 20, nil }}, lease: &runProcessorLease{}, state: &RunExecutionContext{DesignPolicy: true, DesignVersion: g.Version, PreviousRunID: 3, Prompt: "选择 D1P2R2"}}
	x.lease.claim.Run.ID = 4
	if err := x.startDesign(context.Background(), &model.AgentIntentRecord{Decision: "execute", Plan: g.Intent}); err != nil {
		t.Fatal(err)
	}
	if err := x.refreshDesign(context.Background()); err != nil {
		t.Fatal(err)
	}
	if x.design == nil || x.design.SelectionPending || x.design.Note != "" || len(x.design.Items) != 2 || x.design.Items[1].Label != "二层·已核对的书房" || x.design.Quote.ApprovedRun != 0 || x.design.batchToken() == "" {
		t.Fatalf("reviewed scope lost: %+v", x.design)
	}
}

func TestRejectTinyReviewedRoomBeforeBilling(t *testing.T) {
	s, g := reviewFixture(t)
	f, _ := g.reviewForm(s)
	f.Floors[0].Rooms[0].Box.Width = 0.01
	if err := g.applyPlanReview(s, f); err == nil {
		t.Fatal("accepted subpixel room")
	}
}

func TestPlanReviewCanTrimLastPendingRoomToBooklet(t *testing.T) {
	s, g := reviewFixture(t)
	for i := 0; i < 2; i++ {
		g.Items[i].ArtifactID = "art_" + strings.Repeat(fmt.Sprint(i+1), 32)
	}
	f, err := g.reviewForm(s)
	if err != nil {
		t.Fatal(err)
	}
	f.Floors[0].Rooms = f.Floors[0].Rooms[:1]
	if err = g.applyPlanReview(s, f); err != nil {
		t.Fatal(err)
	}
	next, err := loadDesignGoal(s)
	if err != nil || !next.imagesReady() || len(next.Items) != 2 || next.batchToken() != "" || next.Quote.ApprovedRun != 0 {
		t.Fatal("trim should only permit publication")
	}
}

func TestPlanReviewEstimateMySQLUsesOwnedSingleImages(t *testing.T) {
	db, _, _, _, _ := runMySQLV2Fixture(t, nil)
	ctx := context.Background()
	if _, err := db.Exec("ALTER TABLE users ADD stones BIGINT UNSIGNED NOT NULL DEFAULT 515"); err != nil {
		t.Fatal(err)
	}
	if err := model.NewAITaskModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	for _, setup := range []func() error{model.NewOSSFileModel(db).InitTable, model.NewUserOrderModel(db).InitTable, model.NewStoneRecordModel(db).InitTable, model.NewAIPricingModel(db, nil).InitTable} {
		if err := setup(); err != nil {
			t.Fatal(err)
		}
	}
	applyAgentMigrationFile(t, ctx, db, "agent_draw_v1_up.sql")
	if _, err := db.Exec("INSERT INTO ai_tasks(task_no,user_id,scene,request_payload,status,agent_run_id,created_at) VALUES('t1',1,'ai_draw_single','{}','success',1,NOW()-INTERVAL 45 SECOND),('t2',1,'ai_draw_single','{}','failed',1,NOW()-INTERVAL 2 SECOND),('t3',2,'ai_draw_single','{}','success',2,NOW()-INTERVAL 85 SECOND)"); err != nil {
		t.Fatal(err)
	}
	estimate, err := model.NewAgentQueryModel(db).DesignEstimate(ctx, 1, 20)
	if err != nil || estimate.Balance != 515 || estimate.DailyRemaining != 19 || estimate.SecondsPerImage != 45 {
		t.Fatalf("bad estimate %+v %v", estimate, err)
	}
}

func TestReviewedSingleTrialWaitsForSampleDecision(t *testing.T) {
	s, g := reviewFixture(t)
	form, _ := g.reviewForm(s)
	if err := g.applyPlanReview(s, form); err != nil {
		t.Fatal(err)
	}
	g, _ = loadDesignGoal(s)
	if err := g.approveBatch("按计划出图 "+g.batchToken()+" D1P2R1", 3, 4); err != nil {
		t.Fatal(err)
	}
	g.Items[1].ArtifactID = "art_" + strings.Repeat("1", 32)
	g.Items[1].RunID = 4
	if token, _, _ := g.fullBatchOffer(); token != "" || g.acceptsBatch("按计划出图 "+g.batchToken()+" D1P2", 4) {
		t.Fatal("trial allowed charging before user saw it")
	}
	form, err := g.reviewForm(s)
	if err != nil || form.Sample == "" {
		t.Fatal("trial can't be reviewed", err)
	}
	form.AcceptSample = form.Sample
	if err := g.applyPlanReview(s, form); err != nil {
		t.Fatal(err)
	}
	g, _ = loadDesignGoal(s)
	if token, ids, sum := g.fullBatchOffer(); token == "" || len(ids) != 2 || sum != 40 {
		t.Fatal("accepted sample did not release only the remainder")
	}
}
