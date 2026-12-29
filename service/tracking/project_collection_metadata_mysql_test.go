package tracking

import (
	"errors"
	"os"
	"strings"
	"testing"

	"service/internal/testmysql"
)

// Exercise MySQL's JSON projection, both budgets and source authorization
// together. A draft update must never replace the chosen published snapshot.
func TestProjectCollectionSourceProjectionMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	schema, err := os.ReadFile("../sql/share_tracking_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range strings.Split(string(schema), ";") {
		if strings.Contains(stmt, "CREATE TABLE") {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	s, scope := fixture(t)
	store := NewSQLStore(db, 1, 1)
	const id = "fixed-source"
	const owner = "owner-a"
	put := func(tenant, kind, key string, data any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `REPLACE INTO tracking_records(tenant_id,kind,record_id,owner_id,occurred_at,payload)
			VALUES(?,?,?,?,?,?)`, tenant, kind, key, owner, s.Now(), string(marshal(data))); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := Content{ID: id, Owner: owner, Version: 1, Status: "published", Type: "article", Title: "公开版本", Cover: &Asset{ID: "cover", Width: 320, Height: 480},
		BodyFormat: "article_v2", Body: `{"schema":1,"blocks":[{"kind":"image"},{"kind":"image"}]}`}
	master := snapshot
	master.Status, master.Title, master.Version, master.Body = "draft", "未公开", 2, strings.Repeat("a", 8192)
	key := contentKey(id, 1)
	put(scope.Tenant, "version", key, snapshot)
	put(scope.Tenant, "content", id, master)
	put("other", "content_revoked", id, struct{}{})
	read := func(budget readBudget, want int) error {
		t.Helper()
		return store.ReadTransaction(t.Context(), scope.Tenant, func(r Repository) error {
			q := boundedQueryRepository(r).(*queryRepository)
			q.budget = budget
			items, owners, err := s.projectCollectionSources(q, scope, []NativeReferenceTarget{{ContentID: id, ContentVersion: 1}})
			if err != nil {
				return err
			}
			raw := r.(*sqlRepo).budget
			if raw.rows != q.budget.rows || raw.bytes != q.budget.bytes || raw.rows < 2 || raw.bytes >= 1024 {
				t.Fatalf("unexpected budgets: sql=%+v wrapper=%+v", raw, q.budget)
			}
			got := items[key]
			if len(items) != want || len(owners) != want || want == 1 && (owners[key] != owner || got.Title != snapshot.Title || got.Cover == nil || got.Cover.ID != "cover" || got.Presentation != "gallery") {
				t.Fatalf("fixed version/authorization mismatch: items=%v owners=%v", items, owners)
			}
			return nil
		})
	}
	if err = read(readBudget{}, 1); err != nil {
		t.Fatal(err)
	}
	for _, budget := range []readBudget{{rows: maxQueryRecords - 1}, {bytes: maxQueryPayloadBytes - 1}} {
		if err = read(budget, 1); !errors.Is(err, ErrQueryTooLarge) {
			t.Fatalf("budget bypass: %v", err)
		}
	}
	for _, mutate := range []func(*Content){
		func(c *Content) { c.ReadOnly = true },
		func(c *Content) { c.Status = "revoked" },
		func(c *Content) { c.Status = "deleted" },
		func(c *Content) { c.Version = 0 },
	} {
		blocked := master
		mutate(&blocked)
		put(scope.Tenant, "content", id, blocked)
		if err = read(readBudget{}, 0); err != nil {
			t.Fatal(err)
		}
	}
	bad := master
	bad.Owner = "mismatched"
	put(scope.Tenant, "content", id, bad)
	if err = read(readBudget{}, 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("owner mismatch: %v", err)
	}
	put(scope.Tenant, "content", id, master)
	put(scope.Tenant, "content_revoked", id, struct{}{})
	if err = read(readBudget{}, 0); err != nil {
		t.Fatal(err)
	}
}
