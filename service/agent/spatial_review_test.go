package agent

import (
	"encoding/json"
	"fmt"
	"service/model"
	"strings"
	"testing"
)

func spatialFixture(t *testing.T) designGoal {
	_, _, g, _ := designQueryFixture(t)
	g.Items = g.Items[:2]
	g.Document = publishedDesignNo
	g.Quote.Unit = 5
	g.Quote.Code = "1234567890"
	g.Intent.PreserveStructure = true
	return g
}
func TestSpatialReviewRequiresFrozenOfferAndSeparateBudget(t *testing.T) {
	g := spatialFixture(t)
	token, total := g.spatialOffer()
	if len(token) != 32 || total != 1 {
		t.Fatalf("offer %q total %d", token, total)
	}
	cmd := "空间核验 " + token
	for _, s := range []string{cmd, cmd + " 2 10", cmd + " -1 -5", cmd + " 0 5", cmd + " 1 5 extra", cmd + " 1 0.5", "继续"} {
		v := g
		if v.approveSpatial(s, 71, 72, 5) == nil {
			t.Fatal("accepted", s)
		}
	}
	for _, cap := range []int{0, 1} {
		v := g
		if err := v.approveSpatial(fmt.Sprintf("%s %d %d", cmd, cap, cap*5), 71, 72, 5); err != nil || v.Spatial.Limit != cap || v.LastRun != 72 || v.Document != g.Document {
			t.Fatal("valid offer failed", err)
		}
	}
	for _, mut := range []func(*designGoal){func(v *designGoal) { v.LastRun++ }, func(v *designGoal) { v.Document = "doc_" + strings.Repeat("5", 32) }, func(v *designGoal) { v.Items[1].ArtifactID = "art_" + strings.Repeat("b", 32) }, func(v *designGoal) { v.Items[1].RoomBox = nil }} {
		v := spatialFixture(t)
		mut(&v)
		if v.approveSpatial(cmd+" 1 5", 71, 72, 5) == nil {
			t.Fatal("stale selection accepted")
		}
	}
	if g.approveSpatial(cmd+" 1 5", 71, 72, 6) == nil {
		t.Fatal("price drift accepted")
	}
}
func TestSpatialReviewRejectsUnauthenticatedCommand(t *testing.T) {
	in := runServiceInputFixture()
	in.Prompt = "空间核验 " + strings.Repeat("a", 32) + " 1 5"
	if _, _, err := normalizeCreateRun(in); err == nil {
		t.Fatal("requires original conversation")
	}
	in.ConversationID = "conv_" + strings.Repeat("a", 32)
	if _, _, err := normalizeCreateRun(in); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(modelBatchText(in.Prompt), strings.Repeat("a", 32)) {
		t.Fatal("internal token visible")
	}
}
func TestSpatialReviewNeverApprovesAnUnverifiedCandidate(t *testing.T) {
	g := spatialFixture(t)
	a := g.Items[1].ArtifactID
	token, _ := g.spatialOffer()
	if err := g.approveSpatial("空间核验 "+token+" 1 5", 71, 72, 5); err != nil {
		t.Fatal(err)
	}
	initial := SpatialReview{TargetID: g.Items[1].ID, ArtifactID: a, Verdict: SpatialRepair, Issue: "whole_floor", Evidence: "画面是整层，未见独立空间", Correction: "只展示室内", Confidence: .98}
	if err := g.acceptSpatialReview(initial); err != nil {
		t.Fatal(err)
	}
	if g.Spatial.Status != "repairing" || g.Spatial.Checked != 1 {
		t.Fatal("missed repair")
	}
	b := "art_" + strings.Repeat("8", 32)
	if err := g.acceptSpatialImage(b, "tool_1"); err != nil {
		t.Fatal(err)
	}
	if g.Items[1].ArtifactID != a || g.Spatial.Status != "rechecking" {
		t.Fatal("candidate prematurely exposed")
	}
	if g.acceptSpatialReview(initial) == nil {
		t.Fatal("accepted result for stale image")
	}
	initial.ArtifactID = b
	if err := g.acceptSpatialReview(initial); err != nil {
		t.Fatal(err)
	}
	if g.Spatial.Status != "needs_review" || g.Spatial.Attempts != 1 || g.Items[1].ArtifactID != a || g.Document != publishedDesignNo {
		t.Fatal("failed candidate was published or retried")
	}
	state := &model.AgentTaskState{}
	if err := g.store(state); err != nil || !json.Valid(state.Goal) {
		t.Fatal("no durable receipt")
	}
}
