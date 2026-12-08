package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
)

// agentDrawInternalReference is a well-formed reference to an internal file of
// the given user and conversation.
func agentDrawInternalReference(userID, conversationID int64, seed byte) AgentInternalObject {
	data := []byte{seed, 1, 2, 3}
	sum := sha256.Sum256(data)
	return AgentInternalObject{ObjectKey: AgentInternalObjectKey(userID, conversationID, hex.EncodeToString(sum[:]), "image/png"),
		Size: int64(len(data)), MIMEType: "image/png", SHA256: hex.EncodeToString(sum[:])}
}

func TestAgentDrawMySQLInternalReferencesAreFrozenWithTheChild(t *testing.T) {
	db := agentDrawTestDB(t, true)
	store := NewAIDrawStore(db)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	first, second := agentDrawInternalReference(1, g.ConversationID, 1), agentDrawInternalReference(1, g.ConversationID, 2)
	g.InternalReferences = []AgentInternalObject{first, second}
	before := agentDrawBalance(t, db, 1)
	task := agentDrawFixtureCreate(t, store, g, 1)
	charged := before - agentDrawBalance(t, db, 1)
	var payload map[string]json.RawMessage
	var frozen []AgentInternalObject
	if err := json.Unmarshal([]byte(task.RequestPayload), &payload); err != nil || json.Unmarshal(payload["agent_reference_objects"], &frozen) != nil || len(frozen) != 2 || frozen[0] != first || frozen[1] != second {
		t.Fatalf("internal references not frozen with the child: %v %+v", err, frozen)
	}
	// Replaying the same request is read-only.
	if again, err := store.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(1)); err != nil || !again.Reused {
		t.Fatalf("replay of the same child: %+v %v", again, err)
	}
	// Any other reference list belongs to another child.
	for i, refs := range [][]AgentInternalObject{{second, first}, {first}, {first, second, agentDrawInternalReference(1, g.ConversationID, 3)}} {
		changed := g
		changed.InternalReferences = refs
		if _, err := store.Create(ctx, agentDrawFixtureInput(changed), agentDrawFreeze(1)); !errors.Is(err, ErrAIDrawConflict) {
			t.Fatalf("changed references %d replayed the child: %v", i, err)
		}
	}
	// A child created without internal references does not gain them on replay.
	plain := agentDrawFixtureStep(t, db, g, 2)
	agentDrawFixtureCreate(t, store, plain, 1)
	gained := plain
	gained.InternalReferences = []AgentInternalObject{first}
	if _, err := store.Create(ctx, agentDrawFixtureInput(gained), agentDrawFreeze(1)); !errors.Is(err, ErrAIDrawConflict) {
		t.Fatalf("a plain child accepted internal references on replay: %v", err)
	}
	// References outside this user's conversation, or more than the provider
	// accepts, are refused before any charge.
	mismatch := agentDrawInternalReference(1, g.ConversationID, 5)
	mismatch.SHA256 = agentDrawInternalReference(1, g.ConversationID, 6).SHA256
	tooMany := make([]AgentInternalObject, 0, 6)
	for seed := byte(10); seed < 16; seed++ {
		tooMany = append(tooMany, agentDrawInternalReference(1, g.ConversationID, seed))
	}
	refused := []struct {
		name string
		refs []AgentInternalObject
	}{
		{"other_conversation", []AgentInternalObject{agentDrawInternalReference(1, g.ConversationID+1, 4)}},
		{"other_user", []AgentInternalObject{agentDrawInternalReference(2, g.ConversationID, 4)}},
		{"digest_mismatch", []AgentInternalObject{mismatch}},
		{"duplicate", []AgentInternalObject{first, first}},
		{"too_many", tooMany},
	}
	for i, tc := range refused {
		bad := agentDrawFixtureStep(t, db, g, 3+i)
		bad.InternalReferences = tc.refs
		if _, err := store.Create(ctx, agentDrawFixtureInput(bad), agentDrawFreeze(1)); !errors.Is(err, ErrAIDrawInvalid) {
			t.Fatalf("%s references charged a child: %v", tc.name, err)
		}
	}
	// Uploads, the chosen source and internal files share the provider's limit.
	crowded := agentDrawFixtureStep(t, db, g, 9)
	crowded.AttachmentIDs = []string{"att_11111111111111111111111111111111", "att_22222222222222222222222222222222", "att_33333333333333333333333333333333", "att_44444444444444444444444444444444"}
	crowded.InternalReferences = []AgentInternalObject{first, second}
	if _, err := store.Create(ctx, agentDrawFixtureInput(crowded), agentDrawFreeze(1)); !errors.Is(err, ErrAIDrawInvalid) {
		t.Fatalf("six references accepted: %v", err)
	}
	if agentDrawBalance(t, db, 1) != before-2*charged || agentDrawCount(t, db, "ai_tasks") != 2 || agentDrawCount(t, db, "stone_records") != 2 {
		t.Fatalf("refused or replayed requests changed billing: balance=%d", agentDrawBalance(t, db, 1))
	}
}

func TestAgentDrawReferencesMySQLOwnedPlanCarriesInternalReferences(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	first, second := agentDrawInternalReference(1, g.ConversationID, 1), agentDrawInternalReference(1, g.ConversationID, 2)
	g.InternalReferences = []AgentInternalObject{first, second}
	task := agentDrawFixtureCreate(t, NewAIDrawStore(db), g, 1)
	if _, err := NewAITaskModel(db).ClaimPendingTasks(10); err != nil {
		t.Fatal(err)
	}
	m := NewAgentDrawReferenceModel(db)
	plan, err := m.OwnedPlan(ctx, 1, task.TaskNo)
	if err != nil || len(plan.InternalReferences) != 2 || plan.InternalReferences[0] != first || plan.InternalReferences[1] != second {
		t.Fatalf("owned plan lost the internal references: %+v %v", plan, err)
	}
	// A stored list that names files of another user or conversation is not
	// served, however it was written.
	replace := func(refs []AgentInternalObject) {
		t.Helper()
		var payload map[string]json.RawMessage
		if json.Unmarshal([]byte(task.RequestPayload), &payload) != nil {
			t.Fatal("fixture payload is not an object")
		}
		payload["agent_reference_objects"], _ = json.Marshal(refs)
		raw, _ := json.Marshal(payload)
		if _, err := db.Exec("UPDATE ai_tasks SET request_payload=? WHERE task_no=?", string(raw), task.TaskNo); err != nil {
			t.Fatal(err)
		}
	}
	six := make([]AgentInternalObject, 0, 6)
	for seed := byte(10); seed < 16; seed++ {
		six = append(six, agentDrawInternalReference(1, g.ConversationID, seed))
	}
	for _, tc := range []struct {
		name string
		refs []AgentInternalObject
	}{
		{"other_conversation", []AgentInternalObject{first, agentDrawInternalReference(1, g.ConversationID+1, 9)}},
		{"other_user", []AgentInternalObject{agentDrawInternalReference(2, g.ConversationID, 9)}},
		{"too_many", six},
	} {
		replace(tc.refs)
		if _, err := m.OwnedPlan(ctx, 1, task.TaskNo); !errors.Is(err, ErrAIDrawInvalid) {
			t.Fatalf("%s references served by the plan: %v", tc.name, err)
		}
	}
}
