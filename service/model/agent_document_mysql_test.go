package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func documentFixture(t *testing.T, seed byte, version int) AgentDocumentInput {
	t.Helper()
	pdf := []byte("%PDF-1.4 document " + string(seed))
	cover := []byte("cover " + string(seed))
	pdfHash, coverHash := sha256.Sum256(pdf), sha256.Sum256(cover)
	return AgentDocumentInput{
		UserID: 1, RunID: 0, ConversationID: 0, // filled by caller from the run
		Title: "黄总私宅 · 设计方案",
		PDF:   AgentStoredObject{ObjectKey: "agent/documents/1/100/" + strconvI(version) + "/" + hex.EncodeToString(pdfHash[:]) + ".pdf", Size: int64(len(pdf)), MIMEType: "application/pdf", SHA256: hex.EncodeToString(pdfHash[:])},
		Cover: AgentStoredObject{ObjectKey: "agent/documents/1/100/" + strconvI(version) + "/" + hex.EncodeToString(coverHash[:]) + ".png", Size: int64(len(cover)), MIMEType: "image/png", SHA256: hex.EncodeToString(coverHash[:])},
	}
}

func strconvI(v int) string { return strconv.Itoa(max(1, v)) }

// documentTestDB adds the tools migration (agent_documents table) to the
// drawing test schema.
func documentTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := agentDrawTestDB(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, statement := range agentMigrationFileStatements(t, "agent_tools_v1_up.sql") {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func documentFixtureRun(t *testing.T, db *sql.DB) (AIDrawAgentGuard, int64) {
	t.Helper()
	g := agentDrawFixtureGuard(t, db, 1)
	return g, g.RunID
}

func TestAgentDocumentMySQLRegisterVersionAndOwnership(t *testing.T) {
	db := documentTestDB(t)
	ctx := context.Background()
	g, runID := documentFixtureRun(t, db)
	m := NewAgentDocumentModel(db)
	input := documentFixture(t, 'a', 1)
	input.RunID, input.ConversationID = runID, g.ConversationID
	input.LeaseOwner = g.LeaseOwner
	doc, err := m.Ensure(ctx, input)
	if err != nil || doc.VersionNo != 1 || doc.UserID != 1 {
		t.Fatalf("register: %+v %v", doc, err)
	}
	// Same identity is a read-only replay: no new version, no new OSS row.
	again, err := m.Ensure(ctx, input)
	if err != nil || again.DocumentNo != doc.DocumentNo || again.VersionNo != 1 {
		t.Fatalf("replay changed document: %+v %v", again, err)
	}
	// ReportLab may emit different bytes after a caller loses the first
	// response. The run identity, not a PDF timestamp/hash, is the retry key.
	lostResponse := documentFixture(t, 'z', 99)
	lostResponse.RunID, lostResponse.ConversationID, lostResponse.LeaseOwner = runID, g.ConversationID, g.LeaseOwner
	recovered, err := m.Ensure(ctx, lostResponse)
	if err != nil || recovered.DocumentNo != doc.DocumentNo || recovered.VersionNo != 1 {
		t.Fatalf("lost response created a second document: %+v %v", recovered, err)
	}
	var count, ossCount int
	db.QueryRow("SELECT COUNT(*) FROM agent_documents").Scan(&count)
	db.QueryRow("SELECT COUNT(*) FROM oss_files WHERE source_type='agent_document'").Scan(&ossCount)
	if count != 1 || ossCount != 2 {
		t.Fatalf("replay created rows: docs=%d oss=%d", count, ossCount)
	}
	// A new Run in the same conversation supersedes; a second tool step on the
	// original Run is instead a replay of its one controlled document.
	var conversationNo string
	if err := db.QueryRow("SELECT conversation_no FROM agent_conversations WHERE id=?", g.ConversationID).Scan(&conversationNo); err != nil {
		t.Fatal(err)
	}
	agentRunFixtureComplete(t, db, runID)
	spec := agentRunFixtureSpec(1)
	spec.Request.RequestedConversationNo = conversationNo
	record := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	const secondOwner = "document-second-run-lease"
	if _, err := db.Exec("UPDATE agent_runs SET status='executing_tool',lease_owner=?,lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 90 SECOND WHERE id=?", secondOwner, record.Run.ID); err != nil {
		t.Fatal(err)
	}
	second := agentDrawFixtureStep(t, db, AIDrawAgentGuard{RunID: record.Run.ID, ConversationID: g.ConversationID, LeaseOwner: secondOwner}, 1)
	next := documentFixture(t, 'b', 2)
	next.RunID, next.ConversationID, next.LeaseOwner = second.RunID, second.ConversationID, second.LeaseOwner
	next.ParentDocumentNo = doc.DocumentNo
	v2, err := m.Ensure(ctx, next)
	if err != nil || v2.VersionNo != 2 || v2.ParentDocumentNo != doc.DocumentNo || v2.DocumentNo == doc.DocumentNo {
		t.Fatalf("second version: %+v %v", v2, err)
	}
	latest, latestRunID := v2, second.RunID
	for version := 3; version <= 7; version++ {
		agentRunFixtureComplete(t, db, latestRunID)
		versionSpec := agentRunFixtureSpec(1)
		versionSpec.Request.RequestedConversationNo = conversationNo
		nextRun := agentRunFixtureCreate(t, NewAgentRunModel(db), versionSpec)
		owner := "document-version-" + strconv.Itoa(version)
		if _, err := db.Exec("UPDATE agent_runs SET status='executing_tool',lease_owner=?,lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 90 SECOND WHERE id=?", owner, nextRun.Run.ID); err != nil {
			t.Fatal(err)
		}
		step := agentDrawFixtureStep(t, db, AIDrawAgentGuard{RunID: nextRun.Run.ID, ConversationID: g.ConversationID, LeaseOwner: owner}, 1)
		input := documentFixture(t, byte('a'+version-1), version)
		input.RunID, input.ConversationID, input.LeaseOwner, input.ParentDocumentNo = step.RunID, step.ConversationID, step.LeaseOwner, latest.DocumentNo
		latest, err = m.Ensure(ctx, input)
		if err != nil || latest.VersionNo != uint32(version) {
			t.Fatalf("version %d: %+v %v", version, latest, err)
		}
		latestRunID = step.RunID
	}
	list, err := m.ListOwned(ctx, 1, g.ConversationID)
	if err != nil || len(list) != 6 || list[0].VersionNo != 7 || list[5].VersionNo != 2 {
		t.Fatalf("version history: %+v %v", list, err)
	}
	// A general report counts in the conversation history but must not
	// appear as a newer version of the architectural booklet.
	if _, err := db.Exec("UPDATE agent_run_steps SET tool_name='build_report' WHERE run_id=? AND tool_name='generate_image'", latestRunID); err != nil {
		t.Fatal(err)
	}
	booklets, err := m.ListOwnedBooklets(ctx, 1, g.ConversationID)
	if err != nil || len(booklets) != 6 || booklets[0].VersionNo != 6 || booklets[5].VersionNo != 1 {
		t.Fatalf("report displaced an older design: %+v %v", booklets, err)
	}
	list, err = m.ListOwned(ctx, 1, g.ConversationID)
	if err != nil || len(list) != 6 || list[0].VersionNo != 7 {
		t.Fatalf("conversation missing ordinary report: %+v %v", list, err)
	}
	old, err := m.FindByRun(ctx, 1, g.ConversationID, runID)
	if err != nil || old.DocumentNo != doc.DocumentNo || old.VersionNo != 1 {
		t.Fatalf("old run receipt: %+v %v", old, err)
	}
	if _, err := m.FindByRun(ctx, 2, g.ConversationID, runID); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("cross-user run receipt: %v", err)
	}
	// A different user/conversation cannot read or write these documents.
	if _, err := m.GetOwned(ctx, 2, g.ConversationID, doc.DocumentNo); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("cross-user read: %v", err)
	}
	if _, err := m.GetOwned(ctx, 1, g.ConversationID+1, doc.DocumentNo); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("cross-conversation read: %v", err)
	}
	foreign := documentFixture(t, 'c', 3)
	foreign.RunID, foreign.ConversationID, foreign.LeaseOwner = runID, g.ConversationID+1, g.LeaseOwner
	if _, err := m.Ensure(ctx, foreign); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("wrote document into a foreign conversation: %v", err)
	}
	// A stale lease is refused.
	stale := documentFixture(t, 'd', 4)
	stale.RunID, stale.ConversationID, stale.LeaseOwner = runID, g.ConversationID, "someone_else"
	if _, err := m.Ensure(ctx, stale); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("stale lease registered a document: %v", err)
	}
}

func TestAgentDocumentMySQLRejectsUnsafeInput(t *testing.T) {
	db := documentTestDB(t)
	ctx := context.Background()
	g, runID := documentFixtureRun(t, db)
	m := NewAgentDocumentModel(db)
	for name, mutate := range map[string]func(*AgentDocumentInput){
		"no_title":     func(in *AgentDocumentInput) { in.Title = "" },
		"bad_pdf_key":  func(in *AgentDocumentInput) { in.PDF.ObjectKey = "../secret.pdf" },
		"bad_pdf_hash": func(in *AgentDocumentInput) { in.PDF.SHA256 = strings.Repeat("0", 64) },
		"bad_cover":    func(in *AgentDocumentInput) { in.Cover.MIMEType = "application/pdf" },
		"oversize_pdf": func(in *AgentDocumentInput) { in.PDF.Size = 1 << 30 },
	} {
		input := documentFixture(t, 'a', 1)
		input.RunID, input.ConversationID, input.LeaseOwner = runID, g.ConversationID, g.LeaseOwner
		mutate(&input)
		if _, err := m.Ensure(ctx, input); !errors.Is(err, ErrAgentDocumentInvalid) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
	var count int
	db.QueryRow("SELECT COUNT(*) FROM agent_documents").Scan(&count)
	if count != 0 {
		t.Fatalf("invalid input created %d documents", count)
	}
}

func TestAgentDocumentMySQLSpatialRevisionStaysPrivateUntilTerminalReceipt(t *testing.T) {
	db := documentTestDB(t)
	ctx := context.Background()
	runs := NewAgentRunModel(db)
	docs := NewAgentDocumentModel(db)
	guard, parentRunID := documentFixtureRun(t, db)
	parentInput := documentFixture(t, 'p', 1)
	parentInput.RunID, parentInput.ConversationID, parentInput.LeaseOwner = parentRunID, guard.ConversationID, guard.LeaseOwner
	parent, err := docs.Ensure(ctx, parentInput)
	if err != nil {
		t.Fatal(err)
	}
	agentRunFixtureComplete(t, db, parentRunID)

	var conversationNo string
	if err := db.QueryRow("SELECT conversation_no FROM agent_conversations WHERE id=?", guard.ConversationID).Scan(&conversationNo); err != nil {
		t.Fatal(err)
	}
	spec := agentRunFixtureSpec(1)
	spec.Request.RequestedConversationNo = conversationNo
	record := agentRunFixtureCreate(t, runs, spec)
	const owner = "spatial-document-revision-owner"
	prompt := "空间核验 " + strings.Repeat("a", 32) + " 1 20"
	if _, err := db.Exec("UPDATE agent_runs SET user_prompt=?,status='executing_tool',lease_owner=?,lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 90 SECOND WHERE id=?", prompt, owner, record.Run.ID); err != nil {
		t.Fatal(err)
	}
	step := agentDrawFixtureStep(t, db, AIDrawAgentGuard{RunID: record.Run.ID, ConversationID: guard.ConversationID, LeaseOwner: owner}, 1)
	childInput := documentFixture(t, 'c', 2)
	childInput.RunID, childInput.ConversationID, childInput.LeaseOwner = step.RunID, step.ConversationID, step.LeaseOwner
	childInput.ParentDocumentNo = parent.DocumentNo
	child, err := docs.Ensure(ctx, childInput)
	if err != nil || child.ParentDocumentNo != parent.DocumentNo {
		t.Fatalf("create pending child: %+v %v", child, err)
	}

	// The worker can recover the durable publication by Run, but no user read
	// surface exposes it before the task receipt confirms the version switch.
	recovered, err := docs.FindAnyByRun(ctx, 1, guard.ConversationID, step.RunID)
	if err != nil || recovered.DocumentNo != child.DocumentNo {
		t.Fatalf("pending receipt unavailable to worker: %+v %v", recovered, err)
	}
	if _, err := docs.FindByRun(ctx, 1, guard.ConversationID, step.RunID); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("pending child visible through public Run lookup: %v", err)
	}
	if _, err := docs.GetOwned(ctx, 1, guard.ConversationID, child.DocumentNo); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("pending child visible by conversation: %v", err)
	}
	if _, err := docs.GetOwnedByUser(ctx, 1, child.DocumentNo); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("pending child downloadable: %v", err)
	}
	list, err := docs.ListOwned(ctx, 1, guard.ConversationID)
	if err != nil || len(list) != 1 || list[0].DocumentNo != parent.DocumentNo {
		t.Fatalf("pending child displaced old version: %+v %v", list, err)
	}
	progress, err := NewAgentQueryModel(db).ListOwnedConversations(ctx, 1, "", 10)
	if err != nil || len(progress.Items) != 1 || progress.Items[0].HasDocument {
		t.Fatalf("pending child leaked through task-center progress: %+v %v", progress, err)
	}

	// Retry bytes may differ, but the immutable parent and purpose may not.
	retry := documentFixture(t, 'z', 99)
	retry.RunID, retry.ConversationID, retry.LeaseOwner, retry.ParentDocumentNo = step.RunID, step.ConversationID, step.LeaseOwner, parent.DocumentNo
	if same, err := docs.Ensure(ctx, retry); err != nil || same.DocumentNo != child.DocumentNo {
		t.Fatalf("same publication retry did not recover: %+v %v", same, err)
	}
	wrongParent := retry
	wrongParent.ParentDocumentNo = "doc_" + strings.Repeat("0", 32)
	if _, err := docs.Ensure(ctx, wrongParent); !errors.Is(err, ErrAgentDocumentConflict) {
		t.Fatalf("same Run reused for another parent: %v", err)
	}
	wrongTitle := retry
	wrongTitle.Title = "其他用途文档"
	if _, err := docs.Ensure(ctx, wrongTitle); !errors.Is(err, ErrAgentDocumentConflict) {
		t.Fatalf("same Run reused for another purpose: %v", err)
	}

	if _, err := runs.Checkpoint(ctx, step.RunID, owner, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, Stage: "finalize_result"}); err != nil {
		t.Fatal(err)
	}
	if _, err := docs.GetOwned(ctx, 1, guard.ConversationID, child.DocumentNo); !errors.Is(err, ErrAgentDocumentNotFound) {
		t.Fatalf("nonterminal task exposed child: %v", err)
	}
	receipt := json.RawMessage(`{"design_version":` + strconv.FormatInt(parentRunID, 10) + `,"last_run":` + strconv.FormatInt(step.RunID, 10) + `,"document_no":"` + child.DocumentNo + `","spatial_review":{"status":"completed"}}`)
	if _, err := runs.Checkpoint(ctx, step.RunID, owner, AgentRunCheckpoint{Status: AgentRunStatusCompleted, Stage: "finalize_result", DesignReceipt: receipt}); err != nil {
		t.Fatal(err)
	}
	visible, err := docs.GetOwned(ctx, 1, guard.ConversationID, child.DocumentNo)
	if err != nil || visible.DocumentNo != child.DocumentNo {
		t.Fatalf("confirmed child remained private: %+v %v", visible, err)
	}
	list, err = docs.ListOwned(ctx, 1, guard.ConversationID)
	if err != nil || len(list) != 2 || list[0].DocumentNo != child.DocumentNo || list[1].DocumentNo != parent.DocumentNo {
		t.Fatalf("confirmed revision history: %+v %v", list, err)
	}
	progress, err = NewAgentQueryModel(db).ListOwnedConversations(ctx, 1, "", 10)
	if err != nil || len(progress.Items) != 1 || !progress.Items[0].HasDocument {
		t.Fatalf("confirmed child missing from task-center progress: %+v %v", progress, err)
	}
}

func TestAgentDocumentSpatialRevisionRunContract(t *testing.T) {
	tests := []struct {
		name   string
		prompt string
		parent sql.NullInt64
		want   bool
	}{
		{"approved review", "空间核验 " + strings.Repeat("a", 32) + " 3 60", sql.NullInt64{}, true},
		{"continue review", "继续核验空间", sql.NullInt64{Int64: 7, Valid: true}, true},
		{"republish", "重新编排方案册", sql.NullInt64{Int64: 7, Valid: true}, true},
		{"typed continuation", "重新编排方案册", sql.NullInt64{}, false},
		{"malformed token", "空间核验 " + strings.Repeat("g", 32) + " 1 20", sql.NullInt64{}, false},
		{"ordinary document", "生成方案册", sql.NullInt64{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := agentDocumentSpatialRevisionRun(tt.prompt, tt.parent); got != tt.want {
				t.Fatalf("agentDocumentSpatialRevisionRun()=%v want %v", got, tt.want)
			}
		})
	}
}
