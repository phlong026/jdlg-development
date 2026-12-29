package tracking

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"service/internal/testmysql"
	"strings"
	"testing"
	"time"
)

func TestReadMetaGroupsPreserveRevocationsAndBudgetMySQL(t *testing.T) {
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
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, row := range [][3]string{{"this", "identity", "s1"}, {"this", "deletion_session", "s1"}, {"other", "identity", "s2"}, {"other", "deletion_session", "s2"}, {"this", "identity", "s3"}} {
		if _, err := db.Exec("INSERT INTO tracking_records(tenant_id,kind,record_id,occurred_at,payload) VALUES(?,?,?,?,JSON_OBJECT('id',?))", row[0], row[1], row[2], time.Now().UTC(), row[2]); err != nil {
			t.Fatal(err)
		}
	}
	store := NewSQLStore(db, 1, 1)
	selects := func() int {
		var key string
		var n int
		if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Com_select'").Scan(&key, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := selects()
	if err := store.ReadTransaction(ctx, "this", func(r Repository) error {
		q := boundedQueryRepository(r).(*queryRepository)
		got, err := loadSessionMeta(q, []string{"s1", "s2", "s1", "s3"}, true, true, false)
		if err != nil {
			return err
		}
		if !got.deleted["s1"] || len(got.deleted) != 1 || len(got.identity) != 2 || got.identity["s3"].ID != "s3" || got.identity["s1"].ID != "s1" || q.budget.rows != 3 || q.budget.bytes == 0 {
			t.Fatalf("meta=%+v budget=%+v", got, q.budget)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := selects() - n; got != 1 {
		t.Errorf("identity and session deletion in %d queries, want one", got)
	}
	for _, budget := range []readBudget{{rows: maxQueryRecords - 1}, {bytes: maxQueryPayloadBytes - 1}} {
		err := store.ReadTransaction(ctx, "this", func(r Repository) error {
			q := boundedQueryRepository(r).(*queryRepository)
			q.budget = budget
			_, err := loadSessionMeta(q, []string{"s1"}, true, true, false)
			if !errors.Is(q.budget.err, ErrQueryTooLarge) {
				t.Errorf("failure not retained: %+v", q.budget)
			}
			return err
		})
		if !errors.Is(err, ErrQueryTooLarge) {
			t.Fatalf("cumulative budget: %v", err)
		}
	}
}

func TestReadMaterialGroupsMatchStandaloneQueriesMySQL(t *testing.T) {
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
	db.SetMaxOpenConns(1)
	store := NewSQLStore(db, 1, 1)
	for _, record := range [][4]string{{"t", "content", "a", "alice"}, {"t", "content", "b", "bob"}, {"t", "content_revoked", "a", "bob"}, {"t", "version", "a:1", "alice"}, {"t", "version", "a:2", "alice"}, {"other", "version", "b:1", "bob"}} {
		if _, err := db.Exec("INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,occurred_at,payload) VALUES(?,?,?,?,?,JSON_OBJECT('id',?))", record[0], record[1], record[2], record[3], time.Now().UTC(), record[2]); err != nil {
			t.Fatal(err)
		}
	}
	groups := []idGroup{{"content", []string{"a", "b"}, []string{"alice"}}, {"content_revoked", []string{"a", "b"}, nil}, {"version", []string{"a:1", "b:1"}, nil}}
	for _, budget := range []readBudget{{}, {rows: maxQueryRecords - 2}, {bytes: maxQueryPayloadBytes - 1}} {
		err := store.ReadTransaction(t.Context(), "t", func(r Repository) error {
			q := boundedQueryRepository(r).(*queryRepository)
			q.budget = budget
			raw := r.(*sqlRepo)
			selects := func() int {
				var k string
				var n int
				if err := raw.tx.QueryRow("SHOW SESSION STATUS LIKE 'Com_select'").Scan(&k, &n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			before := selects()
			actual, err := readIDGroups(q, groups...)
			if err != nil {
				return err
			}
			if n := selects() - before; n != 1 {
				t.Errorf("materials in %d SELECTs", n)
			}
			if q.budget.rows != 3 || raw.budget.rows != 3 || q.budget.bytes != raw.budget.bytes || q.budget.bytes == 0 {
				t.Fatalf("unequal group budgets: %+v %+v", q.budget, raw.budget)
			}
			for i, g := range groups {
				want, err := scopedRecords(r, g.kind, RecordQuery{IDs: g.ids, Owners: g.owners})
				if err != nil {
					return err
				}
				if len(want) != 1 || !reflect.DeepEqual(actual[i], want) {
					t.Errorf("group %s differed: %v %v", g.kind, actual[i], want)
				}
			}
			return nil
		})
		if budget.rows == 0 && budget.bytes == 0 {
			if err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(err, ErrQueryTooLarge) {
			t.Fatalf("material read did not enforce budget: %v", err)
		}
	}
}

func TestReadIDGroupsNeverMixRepeatedKindsMySQL(t *testing.T) {
	db, ctx := mysqlTempRecords(t)
	if _, err := db.ExecContext(ctx, `INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,occurred_at,payload)
 VALUES ('t','content','a','alice',NOW(),'{}'),('t','content','b','bob',NOW(),'{}')`); err != nil {
		t.Fatal(err)
	}
	if err := NewSQLStore(db, 1, 1).ReadTransaction(ctx, "t", func(r Repository) error {
		groups, err := readIDGroups(r, idGroup{"content", []string{"a"}, []string{"alice"}}, idGroup{"content", []string{"b"}, []string{"bob"}})
		if err != nil {
			return err
		}
		if len(groups[0]) != 1 || len(groups[1]) != 1 || groups[0][0].ID != "a" || groups[1][0].ID != "b" {
			t.Fatal("overlapping kind mixed two owner scopes")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSessionGroupsKeepIndexedBatchLookupsMySQL(t *testing.T) {
	db, ctx := mysqlTempRecords(t)
	ids := make([]string, sessionMetaChunk)
	for i := range ids {
		ids[i] = fmt.Sprintf("session-%04d", i)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,occurred_at,payload)
 VALUES ('t','identity','session-0000','alice',NOW(),'{}'),('t','deletion_session','session-0000','bob',NOW(),'{}'),
 ('t','identity','session-0099','alice',NOW(),'{}'),('other','identity','session-0001','alice',NOW(),'{}')`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ size, reads, identities int }{{99, 1, 1}, {100, 2, 2}, {sessionMetaChunk, 2, 2}} {
		if err := NewSQLStore(db, 1, 1).ReadTransaction(ctx, "t", func(r Repository) error {
			tx := r.(*sqlRepo).tx
			selects := func() int {
				var key string
				var n int
				if err := tx.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_select'").Scan(&key, &n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			before := selects()
			q := boundedQueryRepository(r).(*queryRepository)
			got, err := loadSessionMeta(q, ids[:tc.size], true, true, false)
			if err != nil {
				return err
			}
			if reads := selects() - before; reads != tc.reads {
				t.Errorf("%d sessions: %d reads, want %d (keep each JSON_TABLE predicate outside OR)", tc.size, reads, tc.reads)
			}
			if len(got.identity) != tc.identities || len(got.deleted) != 1 || !got.deleted[ids[0]] || got.identity[ids[0]].ID != ids[0] || q.budget.rows != tc.identities+1 || r.(*sqlRepo).budget.rows != q.budget.rows {
				t.Errorf("session scope, deletion or budget lost at %d", tc.size)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
