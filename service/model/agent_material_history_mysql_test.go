package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The candidate schema is outside the startup/embedded migration path.
func TestMaterialHistoryPersistentMySQL(t *testing.T) {
	db := agentAttachmentTestDB(t)
	sql, err := os.ReadFile("../schema-review/agent_material_history_v1.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		for _, s := range strings.Split(string(sql), ";") {
			if strings.TrimSpace(s) != "" {
				if _, err := db.ExecContext(ctx, s); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	const own = "conv_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const other = "conv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := db.ExecContext(ctx, "INSERT INTO agent_conversations(conversation_no,user_id,status) VALUES(?,1,'active'),(?,2,'active')", own, other); err != nil {
		t.Fatal(err)
	}
	m := NewMaterialHistoryModel(db)
	if !m.Ready(ctx) {
		t.Fatal("schema unavailable")
	}
	req := func(id, base int) MaterialVersionRecord {
		return MaterialVersionRecord{Version: uint32(base + 1), RequestID: fmt.Sprintf("%032x", id), CommandSHA: fmt.Sprintf("%064x", id), SourceSHA: fmt.Sprintf("%064x", id+256), PDFSHA: fmt.Sprintf("%064x", id+1024), ObjectID: fmt.Sprintf("%032x", id+512), Size: 1024, Manifest: []byte("[{\"slot_id\":\"room-1\"}]")}
	}
	if _, err := m.Get(ctx, 2, own, 1); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatal("cross account", err)
	}
	for id := 1; id <= 7; id++ {
		want := req(id, id-1)
		row, e := m.Reserve(ctx, 1, own, want, 20, 1024*20)
		if e != nil || row.Version != uint32(id) || row.Ready {
			t.Fatalf("reserve version %d %v", id, e)
		}
		if p, e := m.List(ctx, 1, own, 0); e != nil || len(p) != min(id-1, 7) {
			t.Fatalf("pending exposed %v", e)
		}
		if e := m.Publish(ctx, 1, own, row); e != nil {
			t.Fatal(e)
		}
		if e := m.Publish(ctx, 1, own, row); e != nil {
			t.Fatal("concurrent publication must be idempotent", e)
		}
		again, e := m.ByRequest(ctx, 1, own, want.RequestID)
		if e != nil || again == nil || !again.Ready || again.Version != uint32(id) {
			t.Fatal("lost ready replay", e)
		}
	}
	first, e := m.List(ctx, 1, own, 0)
	if e != nil || len(first) != 7 || first[0].Version != 7 || first[6].Version != 1 {
		t.Fatal("did not read real seventh version", first, e)
	}
	page, e := m.List(ctx, 1, own, first[5].Version)
	if e != nil || len(page) != 1 || page[0].Version != 1 {
		t.Fatal("did not preserve older version after page 6", page, e)
	}
	older, e := m.Get(ctx, 1, own, 1)
	if e != nil || older.ObjectID != req(1, 0).ObjectID {
		t.Fatal("prior version changed", e)
	}
	// An older unpublished request loses only when a newer version is READY.
	// A second device retrying its original stored ID still gets that old row.
	stale := req(19, 6)
	if _, err := m.Reserve(ctx, 1, own, stale, 20, 1024*20); !errors.Is(err, ErrMaterialVersionStale) {
		t.Fatal("missing exact stale outcome for a never-reserved request", err)
	}
	if row, err := m.ByRequest(ctx, 1, own, stale.RequestID); err != nil || row != nil {
		t.Fatal("stale classification must not reserve or publish", row, err)
	}
	replayed, err := m.Reserve(ctx, 1, own, req(6, 5), 20, 1024*20)
	if err != nil || !replayed.Ready || replayed.Version != 6 {
		t.Fatal("newer version incorrectly made a committed request stale", replayed, err)
	}
	var wg sync.WaitGroup
	result := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			_, err := m.Reserve(ctx, 1, own, req(20+i, 7), 20, 1024*20)
			result <- err
		})
	}
	wg.Wait()
	close(result)
	winners := 0
	for err := range result {
		if err == nil {
			winners++
		} else if !errors.Is(err, ErrMaterialVersionConflict) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatal("pending reservation CAS", winners)
	}
	if _, err := m.Reserve(ctx, 1, own, req(99, 8), 20, 1024*20); !errors.Is(err, ErrMaterialVersionConflict) {
		t.Fatal("pending boundary", err)
	}
	if _, err := m.Reserve(ctx, 2, own, req(200, 0), 20, 1024*20); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatal("foreign owner reserved", err)
	}
	if _, err := m.Reserve(ctx, 2, other, req(200, 0), 20, 1023); !errors.Is(err, ErrMaterialVersionQuota) {
		t.Fatal("quota", err)
	}

	// A table name/column match without the owner serialization or exact unique
	// keys is not eligible for routes. Do not attempt to repair it at startup.
	for _, change := range []struct{ drop, restore string }{
		{"ALTER TABLE agent_material_version_owner ENGINE=MyISAM", "ALTER TABLE agent_material_version_owner ENGINE=InnoDB"},
		{"ALTER TABLE agent_material_version_owner DROP PRIMARY KEY", "ALTER TABLE agent_material_version_owner ADD PRIMARY KEY(user_id)"},
		{"ALTER TABLE agent_material_versions DROP PRIMARY KEY", "ALTER TABLE agent_material_versions ADD PRIMARY KEY(user_id,conversation_id,version_no)"},
		{"ALTER TABLE agent_material_versions DROP INDEX uk_material_version_request", "ALTER TABLE agent_material_versions ADD UNIQUE INDEX uk_material_version_request(user_id,conversation_id,request_id)"},
		{"ALTER TABLE agent_material_versions DROP INDEX uk_material_version_object", "ALTER TABLE agent_material_versions ADD UNIQUE INDEX uk_material_version_object(object_id)"},
	} {
		if _, err := db.ExecContext(ctx, change.drop); err != nil {
			t.Fatal(err)
		}
		if m.Ready(ctx) {
			t.Fatal("schema let missing invariant through", change.drop)
		}
		if _, err := db.ExecContext(ctx, change.restore); err != nil {
			t.Fatal(err)
		}
		if !m.Ready(ctx) {
			t.Fatal("restored invariant not detected", change.restore)
		}
	}
}
