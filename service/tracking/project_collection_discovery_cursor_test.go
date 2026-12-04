package tracking

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type projectCollectionCursorCapture struct {
	query string
	args  []driver.NamedValue
}

type projectCollectionCursorConnector struct {
	capture *projectCollectionCursorCapture
}
type projectCollectionCursorDriver struct{}
type projectCollectionCursorConn struct {
	capture *projectCollectionCursorCapture
}
type projectCollectionCursorTx struct{}
type projectCollectionCursorRows struct{}

func (c projectCollectionCursorConnector) Connect(context.Context) (driver.Conn, error) {
	return projectCollectionCursorConn{capture: c.capture}, nil
}
func (projectCollectionCursorConnector) Driver() driver.Driver {
	return projectCollectionCursorDriver{}
}
func (projectCollectionCursorDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use connector")
}
func (projectCollectionCursorConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (projectCollectionCursorConn) Close() error { return nil }
func (projectCollectionCursorConn) Begin() (driver.Tx, error) {
	return projectCollectionCursorTx{}, nil
}
func (projectCollectionCursorConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return projectCollectionCursorTx{}, nil
}
func (projectCollectionCursorTx) Commit() error   { return nil }
func (projectCollectionCursorTx) Rollback() error { return nil }
func (c projectCollectionCursorConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.capture.query = query
	c.capture.args = append([]driver.NamedValue(nil), args...)
	return projectCollectionCursorRows{}, nil
}
func (projectCollectionCursorRows) Columns() []string {
	return []string{"record_id", "owner_id", "occurred_at", "content_id", "title", "description", "version", "published_at", "item_count", "cover_media_id", "curator_id", "author_name", "cover_item_index"}
}
func (projectCollectionCursorRows) Close() error              { return nil }
func (projectCollectionCursorRows) Next([]driver.Value) error { return io.EOF }

func TestProjectCollectionDiscoveryCursorKeepsUTCWallTimeAcrossConnectionLocations(t *testing.T) {
	capture := &projectCollectionCursorCapture{}
	db := sql.OpenDB(projectCollectionCursorConnector{capture: capture})
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	repo := &sqlRepo{ctx: context.Background(), tx: tx, tenant: "tenant"}
	shanghai := time.FixedZone("Asia/Shanghai", 8*60*60)
	before := time.Date(2026, 12, 3, 10, 11, 12, 345678000, shanghai)
	if _, err = repo.discoverProjectCollections(1, 2, 0, RecordQuery{
		Limit: 2, BeforeAt: before, BeforeID: "Version-Z",
	}); err != nil {
		t.Fatal(err)
	}

	if len(capture.args) != 9 {
		t.Fatalf("query args=%#v", capture.args)
	}
	want := "2026-12-03 02:11:12.345678"
	for _, index := range []int{5, 6} {
		got, ok := capture.args[index].Value.(string)
		if !ok || got != want {
			t.Fatalf("cursor arg %d=%#v, want UTC wall time %q", index, capture.args[index].Value, want)
		}
	}
	for _, clause := range []string{
		"BINARY v.record_id<BINARY ?",
		"ORDER BY v.occurred_at DESC,BINARY v.record_id DESC",
	} {
		if !strings.Contains(capture.query, clause) {
			t.Fatalf("query lacks stable bytewise cursor clause %q: %s", clause, capture.query)
		}
	}
}

func TestProjectCollectionDiscoveryAcceptsExistingCursorEncoding(t *testing.T) {
	const existingCursor = "eyJhdCI6IjIwMjYtMTItMDNUMDI6MTE6MTIuMzQ1Njc4WiIsImlkIjoiVmVyc2lvbi1aIn0"
	query, err := nativeReferenceQuery(Scope{}, existingCursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	wantAt := time.Date(2026, 12, 3, 2, 11, 12, 345678000, time.UTC)
	if query.BeforeID != "Version-Z" || !query.BeforeAt.Equal(wantAt) || query.Limit != 2 {
		t.Fatalf("decoded query=%+v", query)
	}
}
