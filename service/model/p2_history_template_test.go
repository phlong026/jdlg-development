package model

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
)

// Reuse the offline template driver, recording the query before row scanning.
type p2HistoryTemplateQuery struct {
	editConnection
	editConnector
	query string
	args  []driver.NamedValue
	calls int
}

func (q *p2HistoryTemplateQuery) Connect(context.Context) (driver.Conn, error) { return q, nil }
func (q *p2HistoryTemplateQuery) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q.calls++
	q.query = query
	q.args = append([]driver.NamedValue(nil), args...)
	return nil, errP2HistoryTemplateQuery
}

var errP2HistoryTemplateQuery = errors.New("fixture template query failed")

func TestP2HistoryFavoriteTemplateQueryBindsEveryID(t *testing.T) {
	query := &p2HistoryTemplateQuery{}
	db := sql.OpenDB(query)
	defer db.Close()
	m := NewTemplateModel(db)
	ctx := context.Background()
	if rows, err := m.FavoriteTemplates(ctx, nil); err != nil || len(rows) != 0 || query.calls != 0 {
		t.Fatal("empty page must not issue a query")
	}
	ids := []int64{7, 1<<60 + 1, 7}
	rows, err := m.FavoriteTemplates(ctx, ids)
	if !errors.Is(err, errP2HistoryTemplateQuery) || len(rows) != 0 || query.calls != 1 {
		t.Fatalf("database failure must propagate without a retry, calls=%d err=%v", query.calls, err)
	}
	if query.query != templateListSelect+" WHERE id IN (?,?,?)" || len(query.args) != len(ids) {
		t.Fatalf("wrong ID bindings: %s %#v", query.query, query.args)
	}
	for i, arg := range query.args {
		if arg.Ordinal != i+1 || arg.Value != ids[i] {
			t.Fatalf("binding %d lost ID precision, order or duplicates: %#v", i, arg)
		}
	}
}
