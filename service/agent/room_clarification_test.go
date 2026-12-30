package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func clarificationFixture(t *testing.T) *RoomPreflightGate {
	t.Helper()
	var r preflightRoom
	if err := json.Unmarshal([]byte(preflightExample), &r); err != nil {
		t.Fatal(err)
	}
	r.Box = analyzePlanBox{Width: .8, Height: .8}
	r.Facing = "a"
	r.Plan = roomLayout{Walls: []string{"railing", "solid", "open", "solid"}, Anchors: []roomAnchor{{"washer", "a", 1, "start"}, {"dryer", "a", 1, "start"}, {"sink", "a", 1, "end"}}}
	r.Shot = roomLayout{Walls: r.Plan.Walls, Anchors: []roomAnchor{{"washer", "front", 1, "start"}, {"dryer", "front", 1, "start"}, {"sink", "front", 1, "end"}}}
	order := [][]string{{"washer", "dryer"}, {"sink"}}
	r.Orders = []roomWallOrder{{Wall: "a", Layout: order, Verify: order}}
	r.Camera = &roomCamera{Polygon: []cameraPoint{{10, 10}, {140, 10}, {140, 140}, {10, 140}}, Origins: []cameraPoint{{75, 120}}, Blockers: &[][2]cameraPoint{}, FOV: 90, Targets: []roomCameraTarget{{"washer", "a", cameraPoint{40, 25}, true}, {"dryer", "a", cameraPoint{40, 25}, false}, {"sink", "a", cameraPoint{110, 25}, true}}}
	facts := structureReading{Band: &pageRect{10, 10, 140, 45}, Split: 70, Pair: "shared", SinkSide: "right", Enclosure: "unknown"}
	r.Structure = &structureInput{Width: 200, Height: 200, Detail: facts, Survey: facts}
	other := r
	other.ID, other.PlanID, other.PageSHA256 = "D1P2R1", "D1P2", bookHash([]byte("next page"))
	data := mustJSON(t, []preflightRoom{other, r})
	g, err := NewRoomPreflightGate(context.Background(), 42, 8, 102, []string{"att_" + strings.Repeat("c", 32)}, data)
	if err != nil {
		t.Fatal(err)
	}
	clear(data) // The caller's input buffer can be reused immediately.
	return g
}

func clarificationAnswer(q RoomClarification, enclosure, support string) RoomEvidence {
	doc := bookHash([]byte("supplement " + q.ID))
	read := func(role string) RoomEvidenceReading {
		return RoomEvidenceReading{Role: role, Token: q.Token, DocumentSHA256: doc, ObservationSHA256: bookHash([]byte(role + q.Token)), Enclosure: enclosure, Support: support}
	}
	return RoomEvidence{ID: q.ID, Token: q.Token, DocumentSHA256: doc, Detail: read("detail"), Survey2: read("survey2")}
}

func TestRoomClarificationResumesOnlyConfirmedRoom(t *testing.T) {
	g := clarificationFixture(t)
	ctx := context.Background()
	questions := g.Clarifications()
	if len(questions) != 2 || questions[0].ID != "D1P1R1" || questions[0].Token == questions[1].Token {
		t.Fatal(questions)
	}
	q := questions[0]
	if q.Kind != "missing" || len(q.Fields) != 2 || !strings.Contains(q.Question, "围护") || !strings.Contains(q.Question, "支承") || !strings.Contains(q.Question, q.ID) {
		t.Fatal(q)
	}
	e := clarificationAnswer(q, "railing", "")
	next, err := g.WithEvidence(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	left := next.Clarifications()
	if len(left) != 2 || !slices.Equal(left[0].Fields, []string{"installation_support"}) || strings.Contains(left[0].Question, "围护") || left[0].Token == q.Token || left[1].Token != questions[1].Token {
		t.Fatal(left)
	}
	if bad, err := next.WithEvidence(ctx, e); bad != nil || err == nil {
		t.Fatal("stale answer accepted")
	}
	if bad, err := next.WithEvidence(ctx, clarificationAnswer(left[0], "solid", "floor")); bad != nil || err == nil {
		t.Fatal("confirmed value overwritten")
	}
	done, err := next.WithEvidence(ctx, clarificationAnswer(left[0], "", "floor"))
	if err != nil {
		t.Fatal(err)
	}
	if len(done.Clarifications()) != 1 || done.reports[q.ID].Status != "ready" || done.reports[q.ID].Control.Mode != "single" || done.reports[questions[1].ID].Status == "ready" || g.reports[q.ID].Status == "ready" || len(g.Clarifications()[0].Fields) != 2 {
		t.Fatal("incorrect batch state")
	}
	if len(done.Evidence()) != 2 || len(next.Evidence()) != 1 || len(g.Evidence()) != 0 {
		t.Fatal("missing audit trail")
	}
	history := done.Evidence()
	history[0].Token = ""
	if done.Evidence()[0] != e {
		t.Fatal("mutable audit record")
	}
}

func TestRoomClarificationRejectsMixedAndUnboundEvidence(t *testing.T) {
	g := clarificationFixture(t)
	q := g.Clarifications()[0]
	e := clarificationAnswer(q, "railing", "floor")
	for name, mutate := range map[string]func(*RoomEvidence){
		"cross-room":         func(v *RoomEvidence) { v.ID = "D1P2R1" },
		"other question":     func(v *RoomEvidence) { v.Detail.Token = g.Clarifications()[1].Token },
		"stale":              func(v *RoomEvidence) { v.Token = "other" },
		"missing":            func(v *RoomEvidence) { v.Survey2 = RoomEvidenceReading{} },
		"duplicate role":     func(v *RoomEvidence) { v.Detail.Role = "survey2" },
		"copied observation": func(v *RoomEvidence) { v.Detail.ObservationSHA256 = v.Survey2.ObservationSHA256 },
		"wrong document":     func(v *RoomEvidence) { v.Survey2.DocumentSHA256 = q.PageSHA256 },
		"original page": func(v *RoomEvidence) {
			v.DocumentSHA256 = q.PageSHA256
			v.Detail.DocumentSHA256 = q.PageSHA256
			v.Survey2.DocumentSHA256 = q.PageSHA256
		},
		"missing digest": func(v *RoomEvidence) { v.Detail.ObservationSHA256 = "" },
		"unilateral":     func(v *RoomEvidence) { v.Detail.Support = "" },
		"empty":          func(v *RoomEvidence) { *v = clarificationAnswer(q, "", "") },
		"arbitrary text": func(v *RoomEvidence) { v.Survey2.Support = "同上" },
	} {
		t.Run(name, func(t *testing.T) {
			value := e
			mutate(&value)
			if next, err := g.WithEvidence(context.Background(), value); next != nil || err == nil {
				t.Fatal("accepted invalid evidence")
			}
		})
	}
	for _, key := range []string{"conversation", "version", "source", "plan_revision"} {
		t.Run(key, func(t *testing.T) {
			copy := clarificationFixture(t)
			switch key {
			case "conversation":
				copy.conversationID++
			case "version":
				copy.designVersion++
			case "source":
				copy.sources[0] = "att_" + strings.Repeat("e", 32)
			case "plan_revision":
				r := copy.reports[q.ID]
				r.PlanRevision++
				copy.reports[q.ID] = r
			}
			if next, err := copy.WithEvidence(context.Background(), e); next != nil || err == nil {
				t.Fatal("wrong scope accepted")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if next, err := g.WithEvidence(ctx, e); next != nil || err != context.Canceled {
		t.Fatal("cancelled job", err)
	}
}

func TestRoomClarificationDoesNotResolveDisagreement(t *testing.T) {
	g := clarificationFixture(t)
	q := g.Clarifications()[0]
	for _, facts := range [][2]string{{"railing", "wall"}, {"solid", "floor"}, {"glazing", "floor"}} {
		e := clarificationAnswer(q, "railing", "floor")
		e.Survey2.Enclosure, e.Survey2.Support = facts[0], facts[1]
		next, err := g.WithEvidence(context.Background(), e)
		if err != nil || next.reports[q.ID].Control.Mode != "hold" || next.Clarifications()[0].Kind != "conflict" {
			t.Fatal(facts, err)
		}
		if retry, err := next.WithEvidence(context.Background(), clarificationAnswer(next.Clarifications()[0], "railing", "floor")); retry != nil || err == nil {
			t.Fatal("disagreement overwritten")
		}
	}
}

func TestRoomClarificationPreservesEarlierObservations(t *testing.T) {
	ctx := context.Background()
	g := clarificationFixture(t)
	first := g.Clarifications()[0]
	partial := clarificationAnswer(first, "", "floor")
	g, err := g.WithEvidence(ctx, partial)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range g.Clarifications() {
		if q.ID == first.ID && (strings.Contains(q.Question, "支承") || !slices.Equal(q.Fields, []string{"enclosure_type"})) {
			t.Fatal(q)
		}
		e := clarificationAnswer(q, "railing", "")
		e.Survey2.ObservationSHA256 = partial.Detail.ObservationSHA256
		if next, err := g.WithEvidence(ctx, e); err == nil || next != nil {
			t.Fatal("replayed reading", q)
		}
	}

	// A detail result with one original observation still lacks consensus.
	// A supplemental pair cannot replace that original contrary observation.
	var rooms []preflightRoom
	if err := json.Unmarshal(g.payload, &rooms); err != nil {
		t.Fatal(err)
	}
	rooms[1].Structure.Detail.Enclosure = "solid"
	blocked, err := NewRoomPreflightGate(ctx, g.userID, g.conversationID, g.designVersion, g.sources, mustJSON(t, rooms))
	if err != nil {
		t.Fatal(err)
	}
	q := blocked.Clarifications()[0]
	if next, err := blocked.WithEvidence(ctx, clarificationAnswer(q, "railing", "")); err == nil || next != nil {
		t.Fatal("prior observation overwritten")
	}
}

func TestRoomClarificationBindsEarlierSupplement(t *testing.T) {
	g := clarificationFixture(t)
	ctx := context.Background()
	a := clarificationAnswer(g.Clarifications()[0], "railing", "")
	b := a
	b.DocumentSHA256 = bookHash([]byte("different observed revision"))
	b.Detail.DocumentSHA256, b.Survey2.DocumentSHA256 = b.DocumentSHA256, b.DocumentSHA256
	b.Detail.ObservationSHA256, b.Survey2.ObservationSHA256 = bookHash([]byte("detail revision")), bookHash([]byte("survey revision"))
	first, err := g.WithEvidence(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	revised, err := g.WithEvidence(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if next, err := revised.WithEvidence(ctx, clarificationAnswer(first.Clarifications()[0], "", "floor")); err == nil || next != nil {
		t.Fatal("carried an observation between different supplement histories")
	}
}
