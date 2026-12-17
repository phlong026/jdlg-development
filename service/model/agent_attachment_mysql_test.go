package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func agentAttachmentTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("AGENT_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable AGENT_MYSQL_TEST_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid Agent fixture DSN")
	}
	host, _, addrErr := net.SplitHostPort(cfg.Addr)
	if addrErr != nil || cfg.Net != "tcp" || host != "127.0.0.1" || !strings.HasPrefix(cfg.DBName, "jdlg_agent_test") {
		t.Fatal("unsafe Agent fixture DSN")
	}
	adminCfg := cfg.Clone()
	adminCfg.DBName = ""
	admin, err := sql.Open("mysql", adminCfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	schema := "jdlg_agent_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE `"+schema+"` CHARACTER SET utf8mb4"); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if _, err := admin.ExecContext(cleanup, "DROP DATABASE `"+schema+"`"); err != nil {
			t.Errorf("remove Agent test database: %v", err)
		}
		admin.Close()
	})
	cfg.DBName = schema
	cfg.ParseTime = true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// These checked-in schema statements contain no procedural blocks or quoted
	// semicolons. Production still uses the migration command's full parser.
	ddl, err := os.ReadFile("../sql/agent_assistant_v1_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(ddl), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	for _, statement := range strings.Split(strings.Join(lines, "\n"), ";") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE users(id BIGINT UNSIGNED PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO users(id) VALUES(1),(2)"); err != nil {
		t.Fatal(err)
	}
	if err := NewOSSFileModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	return db
}

func agentAttachmentFixture(user int64, size uint64) *AgentAttachmentRecord {
	no := "att_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	return &AgentAttachmentRecord{AgentAttachment: AgentAttachment{AttachmentNo: no, UserID: user, FileName: "设计需求.pdf", MIMEType: "application/pdf", FileSize: size, SHA256: strings.Repeat("a", 64), FileKind: "pdf"}, ObjectKey: fmt.Sprintf("ai_assets/agent/attachments/%d/%s.pdf", user, no)}
}

func agentAttachmentRowCount(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var count int
	if table != "oss_files" && table != "agent_attachments" {
		t.Fatal("invalid test table")
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAgentAttachmentMySQLReservationAtomicAndOwned(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentAttachmentModel(db)
	ctx := context.Background()
	if _, err := db.Exec("INSERT INTO agent_conversations(conversation_no,user_id,status) VALUES('own',1,'active'),('other',2,'active'),('archived',1,'archived')"); err != nil {
		t.Fatal(err)
	}
	for _, conv := range []string{"other", "archived", "missing"} {
		if err := m.Reserve(ctx, 1, conv, agentAttachmentFixture(1, 100), 1000); !errors.Is(err, ErrAgentAttachmentNotFound) {
			t.Fatalf("conversation %q: %v", conv, err)
		}
	}
	if agentAttachmentRowCount(t, db, "oss_files") != 0 || agentAttachmentRowCount(t, db, "agent_attachments") != 0 {
		t.Fatal("unauthorized conversation created metadata")
	}
	a := agentAttachmentFixture(1, 100)
	if err := m.Reserve(ctx, 1, "own", a, 1000); err != nil {
		t.Fatal(err)
	}
	got, err := m.GetOwned(ctx, 1, a.AttachmentNo)
	if err != nil || got.ParseStatus != "uploading" || got.ConversationID == nil || got.RunID != nil || got.DeletedAt != nil || got.OpenAIFileID != "" {
		t.Fatalf("reserved nullable metadata: %+v %v", got, err)
	}
	if _, err := m.GetOwned(ctx, 2, a.AttachmentNo); !errors.Is(err, ErrAgentAttachmentNotFound) {
		t.Fatalf("other user's file readable: %v", err)
	}
	var url, source string
	var owner int64
	if err := db.QueryRow("SELECT file_url,source_type,source_id FROM oss_files WHERE id=?", a.OSSFileID).Scan(&url, &source, &owner); err != nil || url != "" || source != "agent_input" || owner != 1 {
		t.Fatalf("private OSS metadata: url=%q source=%s owner=%d err=%v", url, source, owner, err)
	}
	duplicate := agentAttachmentFixture(1, 100)
	duplicate.AttachmentNo = a.AttachmentNo
	if err := m.Reserve(ctx, 1, "", duplicate, 1000); err == nil {
		t.Fatal("duplicate attachment number accepted")
	}
	if agentAttachmentRowCount(t, db, "oss_files") != 1 || agentAttachmentRowCount(t, db, "agent_attachments") != 1 {
		t.Fatal("failed attachment insert left orphan OSS metadata")
	}
}

func TestAgentAttachmentMySQLQuotaSerializesConcurrentReservations(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentAttachmentModel(db)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := make(chan struct{})
	results := make(chan error, 20)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; results <- m.Reserve(ctx, 1, "", agentAttachmentFixture(1, 1), 3) }()
	}
	close(start)
	wg.Wait()
	close(results)
	accepted, rejected := 0, 0
	for err := range results {
		if err == nil {
			accepted++
		} else if errors.Is(err, ErrAgentAttachmentQuota) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if accepted != 3 || rejected != 17 || agentAttachmentRowCount(t, db, "oss_files") != 3 || agentAttachmentRowCount(t, db, "agent_attachments") != 3 {
		t.Fatalf("quota oversubscribed: accepted=%d rejected=%d", accepted, rejected)
	}
}

func TestAgentAttachmentMySQLFailedDeletionRetainsQuota(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentAttachmentModel(db)
	ctx := context.Background()
	a := agentAttachmentFixture(1, 60)
	if err := m.Reserve(ctx, 1, "", a, 100); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkReady(ctx, 1, a.AttachmentNo); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BeginDelete(ctx, 1, a.AttachmentNo, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Reserve(ctx, 1, "", agentAttachmentFixture(1, 41), 100); !errors.Is(err, ErrAgentAttachmentQuota) {
		t.Fatalf("unconfirmed COS deletion freed quota: %v", err)
	}
	if err := m.FinishDelete(ctx, 1, a.AttachmentNo); err != nil {
		t.Fatal(err)
	}
	if err := m.Reserve(ctx, 1, "", agentAttachmentFixture(1, 41), 100); err != nil {
		t.Fatalf("confirmed deletion did not free quota: %v", err)
	}
}

func TestAgentAttachmentMySQLExpiryAndReferenceProtection(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentAttachmentModel(db)
	ctx := context.Background()
	reserve := func(ready bool, hours int, referenced bool) *AgentAttachmentRecord {
		t.Helper()
		a := agentAttachmentFixture(1, 1)
		if err := m.Reserve(ctx, 1, "", a, 100); err != nil {
			t.Fatal(err)
		}
		if ready {
			if err := m.MarkReady(ctx, 1, a.AttachmentNo); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec("UPDATE agent_attachments SET created_at=CURRENT_TIMESTAMP(3)-INTERVAL ? HOUR WHERE id=?", hours, a.ID); err != nil {
			t.Fatal(err)
		}
		if referenced {
			if _, err := db.Exec("UPDATE agent_attachments SET run_id=77 WHERE id=?", a.ID); err != nil {
				t.Fatal(err)
			}
		}
		return a
	}
	staleUpload := reserve(false, 2, false)
	staleReady := reserve(true, 25, false)
	recent := reserve(true, 23, false)
	referenced := reserve(true, 25, true)
	uploading := reserve(false, 0, false)
	deleting := reserve(true, 0, false)
	if _, err := m.BeginDelete(ctx, 1, deleting.AttachmentNo, false); err != nil {
		t.Fatal(err)
	}
	items, err := m.CleanupCandidates(ctx, 100)
	if err != nil || len(items) != 3 {
		t.Fatalf("expiry candidates: %d %v", len(items), err)
	}
	bounded, err := m.CleanupCandidates(ctx, 1)
	if err != nil || len(bounded) != 1 {
		t.Fatalf("unbounded cleanup: %d %v", len(bounded), err)
	}
	for _, a := range []*AgentAttachmentRecord{recent, uploading, referenced} {
		if _, err := m.BeginDelete(ctx, 1, a.AttachmentNo, true); !errors.Is(err, ErrAgentAttachmentConflict) {
			t.Fatalf("nonexpired/referenced file accepted: %s %v", a.AttachmentNo, err)
		}
	}
	if _, err := m.BeginDelete(ctx, 2, staleReady.AttachmentNo, false); !errors.Is(err, ErrAgentAttachmentNotFound) {
		t.Fatalf("other user's delete: %v", err)
	}
	if _, err := m.BeginDelete(ctx, 1, staleUpload.AttachmentNo, true); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkReady(ctx, 1, staleUpload.AttachmentNo); !errors.Is(err, ErrAgentAttachmentConflict) {
		t.Fatalf("late upload resurrected deleted attachment: %v", err)
	}
	// A file selected by cleanup may be bound before cleanup obtains its row
	// lock. Rechecking run_id inside BeginDelete must protect that new Run.
	if _, err := db.Exec("UPDATE agent_attachments SET run_id=88 WHERE id=?", staleReady.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BeginDelete(ctx, 1, staleReady.AttachmentNo, true); !errors.Is(err, ErrAgentAttachmentConflict) {
		t.Fatalf("stale candidate deleted a newly referenced file: %v", err)
	}
	got, err := m.GetOwned(ctx, 1, staleReady.AttachmentNo)
	if err != nil || got.DeletedAt != nil || got.ParseStatus != "ready" {
		t.Fatalf("referenced file mutated: %+v %v", got, err)
	}
}

func TestAgentAttachmentMySQLMissingSchemaFailsBeforeReservation(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentAttachmentModel(db)
	if _, err := db.Exec("DROP TABLE agent_attachments"); err != nil {
		t.Fatal(err)
	}
	if err := m.Reserve(context.Background(), 1, "", agentAttachmentFixture(1, 1), 100); err == nil {
		t.Fatal("missing schema accepted")
	}
	if agentAttachmentRowCount(t, db, "oss_files") != 0 {
		t.Fatal("missing schema left OSS reservation")
	}
}

func TestAgentAttachmentMySQLPendingPDFReferenceRequiresUnboundOwnedSource(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentAttachmentModel(db)
	ctx := context.Background()
	pdf := agentAttachmentFixture(1, 100)
	if err := m.Reserve(ctx, 1, "", pdf, 2000); err != nil {
		t.Fatal(err)
	}
	reserve := func(uid int64) error {
		img := agentAttachmentFixture(uid, 10)
		img.FileKind, img.MIMEType = "image", "image/png"
		img.PendingPDFID = pdf.ID
		return m.Reserve(ctx, uid, "", img, 2000)
	}
	if err := reserve(1); !errors.Is(err, ErrAgentAttachmentConflict) {
		t.Fatalf("uploading: %v", err)
	}
	if err := m.MarkReady(ctx, 1, pdf.AttachmentNo); err != nil {
		t.Fatal(err)
	}
	if err := reserve(2); !errors.Is(err, ErrAgentAttachmentConflict) {
		t.Fatalf("not owner: %v", err)
	}
	if err := reserve(1); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BeginDelete(ctx, 1, pdf.AttachmentNo, false); err != nil {
		t.Fatal(err)
	}
	if err := reserve(1); !errors.Is(err, ErrAgentAttachmentConflict) {
		t.Fatalf("deleted during render: %v", err)
	}
	if agentAttachmentRowCount(t, db, "oss_files") != 2 || agentAttachmentRowCount(t, db, "agent_attachments") != 2 {
		t.Fatal("unexpected attachment admitted")
	}
}
