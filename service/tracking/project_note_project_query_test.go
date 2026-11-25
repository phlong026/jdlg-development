package tracking

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

func projectQueryRecord(s *Service, scope Scope, index int) Record {
	at := s.Now().Add(time.Duration(index) * time.Second)
	project := ProjectNoteProject{ID: fmt.Sprintf("project-query-%06d", index), Name: fmt.Sprintf("项目 %06d", index), Owner: scope.Owners[0],
		DesignerID: scope.Actor, Status: ProjectNoteProjectStatusInitial, Revision: 1, CreatedAt: at, UpdatedAt: at}
	return projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, at, project, projectNoteActorKey(scope.Actor), "", project.ID, "")
}

func storeProjectQueryRecords(t *testing.T, s *Service, rows []Record) {
	t.Helper()
	if err := s.Store.Transaction(context.Background(), s.Config.Tenant, func(r Repository) error {
		for _, row := range rows {
			if err := r.Put(row); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestProjectNoteProjectQueryReachesBeyondFiveHundredAndCountsWholeScope(t *testing.T) {
	s, scope, other := projectNoteFixture(t)
	rows := []Record{}
	for i := 1; i <= 501; i++ {
		rows = append(rows, projectQueryRecord(s, scope, i))
	}
	for i := 502; i <= 521; i++ {
		rows = append(rows, projectQueryRecord(s, other, i))
	}
	foreign := scope
	foreign.Owners = []string{"unrelated-owner"}
	rows = append(rows, projectQueryRecord(s, foreign, 522))
	storeProjectQueryRecords(t, s, rows)
	seen, cursor, pages := map[string]bool{}, "", 0
	for {
		page, err := s.ProjectNoteListProjects(context.Background(), scope, 30, cursor, "")
		if err != nil {
			t.Fatal(err)
		}
		if page.TotalCount != 501 || len(page.Items) > 30 {
			t.Fatalf("page = %#v", page)
		}
		for _, item := range page.Items {
			if seen[item.ID] {
				t.Fatalf("duplicate across pages: %s", item.ID)
			}
			seen[item.ID] = true
		}
		pages++
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
		if pages > 20 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) != 501 || pages != 17 || !seen["project-query-000001"] {
		t.Fatalf("pagination lost projects: %d items across %d pages", len(seen), pages)
	}
	for _, limit := range []int{0, 1000} {
		page, err := s.ProjectNoteListProjects(context.Background(), scope, limit, "", "")
		want := 30
		if limit > 100 {
			want = 100
		}
		if err != nil || len(page.Items) != want || page.TotalCount != 501 {
			t.Fatalf("limit %d = %d, total %d, %v", limit, len(page.Items), page.TotalCount, err)
		}
	}
	matched, err := s.ProjectNoteListProjectsQuery(context.Background(), scope, ProjectNoteProjectQuery{Search: "000001"})
	if err != nil || len(matched.Items) != 1 || matched.Items[0].ID != "project-query-000001" || matched.TotalCount != 1 {
		t.Fatalf("search did not reach the 501st project: %#v %v", matched, err)
	}
}

func TestProjectNoteProjectQueryFiltersNameLocationStyleAndStatusBeforePaging(t *testing.T) {
	s, scope, _ := projectNoteFixture(t)
	rows := []Record{}
	for i := 10; i < 100; i++ {
		rows = append(rows, projectQueryRecord(s, scope, i))
	}
	for i, field := range []string{"name", "location", "style"} {
		row := projectQueryRecord(s, scope, i+1)
		var data map[string]any
		if err := json.Unmarshal(row.Payload, &data); err != nil {
			t.Fatal(err)
		}
		data[field], data["status"] = "区域 Needle_100%", "revising"
		row.Payload = marshal(data)
		rows = append(rows, row)
	}
	storeProjectQueryRecords(t, s, rows)
	input := ProjectNoteProjectQuery{Limit: 2, Search: "  NEEDLE_100%  ", Status: "revising"}
	first, err := s.ProjectNoteListProjectsQuery(context.Background(), scope, input)
	if err != nil || len(first.Items) != 2 || first.TotalCount != 3 || first.NextCursor == "" {
		t.Fatalf("sparse first page = %#v %v", first, err)
	}
	input.Cursor = first.NextCursor
	second, err := s.ProjectNoteListProjectsQuery(context.Background(), scope, input)
	if err != nil || len(second.Items) != 1 || second.TotalCount != 3 || second.NextCursor != "" {
		t.Fatalf("second page = %#v %v", second, err)
	}
	initial, err := s.ProjectNoteListProjectsQuery(context.Background(), scope, ProjectNoteProjectQuery{Search: "needle_100%", Status: "initial"})
	if err != nil || len(initial.Items) != 0 || initial.TotalCount != 0 {
		t.Fatalf("status filter leaked rows: %#v %v", initial, err)
	}
}

func TestProjectNoteProjectQueryNormalizesLegacyEmptyAndNullStatus(t *testing.T) {
	s, scope, _ := projectNoteFixture(t)
	rows := []Record{}
	for i, status := range []any{"", nil, "initial", "missing", "confirmed", "archived"} {
		row := projectQueryRecord(s, scope, i+1)
		var data map[string]any
		json.Unmarshal(row.Payload, &data)
		data["status"], data["location"], data["style"] = status, nil, nil
		if status == "missing" {
			delete(data, "status")
		}
		row.Payload = marshal(data)
		rows = append(rows, row)
	}
	storeProjectQueryRecords(t, s, rows)
	page, err := s.ProjectNoteListProjectsQuery(context.Background(), scope, ProjectNoteProjectQuery{Status: "initial"})
	if err != nil || page.TotalCount != 4 || len(page.Items) != 4 {
		t.Fatalf("legacy initial = %#v %v", page, err)
	}
	for _, project := range page.Items {
		if project.Status != "initial" {
			t.Fatalf("legacy status not normalized: %#v", project)
		}
	}
	page, err = s.ProjectNoteListProjectsQuery(context.Background(), scope, ProjectNoteProjectQuery{Search: "null"})
	if err != nil || page.TotalCount != 0 {
		t.Fatalf("JSON null became searchable text: %#v %v", page, err)
	}
}

func TestProjectNoteProjectQueryCursorBindsSearchStatusActorTenantAndOwners(t *testing.T) {
	s, scope, _ := projectNoteFixture(t)
	scope.Owners = []string{"owner-a", "owner-b"}
	storeProjectQueryRecords(t, s, []Record{projectQueryRecord(s, scope, 1), projectQueryRecord(s, scope, 2), projectQueryRecord(s, scope, 3)})
	query := ProjectNoteProjectQuery{Limit: 1, Search: "项目", Status: "initial"}
	first, err := s.ProjectNoteListProjectsQuery(context.Background(), scope, query)
	if err != nil || first.NextCursor == "" {
		t.Fatalf("first = %#v %v", first, err)
	}
	query.Cursor = first.NextCursor
	for _, dimension := range []string{"search", "status", "actor", "owners", "tenant"} {
		t.Run(dimension, func(t *testing.T) {
			input, changed, service := query, scope, *s
			switch dimension {
			case "search":
				input.Search = "另一个"
			case "status":
				input.Status = "revising"
			case "actor":
				changed.Actor++
			case "owners":
				changed.Owners = []string{"owner-a"}
			case "tenant":
				changed.Tenant, service.Config.Tenant = "another-tenant", "another-tenant"
			}
			_, err := service.ProjectNoteListProjectsQuery(context.Background(), changed, input)
			requireCreationStatus(t, err, 400)
		})
	}
	scope.Owners = []string{"owner-b", "owner-a", "owner-b"}
	query.Search = " 项目 "
	second, err := s.ProjectNoteListProjectsQuery(context.Background(), scope, query)
	if err != nil || len(second.Items) != 1 || first.Items[0].ID == second.Items[0].ID {
		t.Fatalf("equivalent query rejected: %#v %v", second, err)
	}
	for _, raw := range []string{"bad", strings.Repeat("a", 2049), base64.RawURLEncoding.EncodeToString(marshal(projectNoteCursor{At: s.Now(), ID: "legacy-project"}))} {
		query.Cursor = raw
		_, err = s.ProjectNoteListProjectsQuery(context.Background(), scope, query)
		requireCreationStatus(t, err, 400)
	}
}

func TestProjectNoteProjectQueryRejectsInvalidSearchAndStatus(t *testing.T) {
	for _, input := range []ProjectNoteProjectQuery{{Search: strings.Repeat("中", 101)}, {Search: strings.Repeat("😀", 51)}, {Search: string([]byte{0xff})}, {Status: "unknown"}} {
		_, err := normalizeProjectNoteProjectQuery(input)
		requireCreationStatus(t, err, 400)
	}
	for _, search := range []string{strings.Repeat("中", 100), strings.Repeat("😀", 50), "  STUDIO  ", "100%_\\"} {
		got, err := normalizeProjectNoteProjectQuery(ProjectNoteProjectQuery{Search: search})
		if err != nil || got.Search != strings.ToLower(strings.TrimSpace(search)) {
			t.Fatalf("legal search rejected: %q %v", search, err)
		}
	}
}

type projectPageCountSQLState struct {
	query string
	args  []driver.NamedValue
	count int64
	err   error
}
type projectPageCountConnector struct{ state *projectPageCountSQLState }

func (c projectPageCountConnector) Connect(context.Context) (driver.Conn, error) {
	return projectPageCountConn{c.state}, nil
}
func (projectPageCountConnector) Driver() driver.Driver { return scopedSQLDriver{} }

type projectPageCountConn struct{ state *projectPageCountSQLState }

func (projectPageCountConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (projectPageCountConn) Close() error                        { return nil }
func (projectPageCountConn) Begin() (driver.Tx, error)           { return mediaReproTx{}, nil }
func (c projectPageCountConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.query, c.state.args = query, append([]driver.NamedValue{}, args...)
	if c.state.err != nil {
		return nil, c.state.err
	}
	return &projectPageCountRows{count: c.state.count}, nil
}

type projectPageCountRows struct {
	count int64
	done  bool
}

func (*projectPageCountRows) Columns() []string { return []string{"count"} }
func (*projectPageCountRows) Close() error      { return nil }
func (r *projectPageCountRows) Next(values []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done, values[0] = true, r.count
	return nil
}

func TestProjectNoteProjectQuerySQLFiltersBeforeLimitAndCountsWithoutPayloadScan(t *testing.T) {
	query := RecordQuery{Owners: []string{"owner-a", "owner-b"}, VisitorKeys: []string{"u:7"}, ExactVisitors: true,
		ProjectSearch: "needle_100%", ProjectStatus: "initial", Descending: true, Limit: 31}
	listSQL, args := buildScopedQuery("tenant-one", projectNoteProjectKind, query, 10000)
	for _, clause := range []string{"r.tenant_id=? AND r.kind=?", "r.owner_id IN (?,?)", "r.visitor_key IN (?)", "$.name", "$.location", "$.style", "$.status", "BINARY LOWER(?)", "'initial'"} {
		if !strings.Contains(listSQL, clause) || strings.Index(listSQL, clause) > strings.Index(listSQL, " ORDER BY ") {
			t.Fatalf("missing pre-pagination predicate %q: %s", clause, listSQL)
		}
	}
	if strings.Contains(listSQL, "needle_100%") || args[len(args)-1] != 31 {
		t.Fatalf("search was interpolated or page unbounded: %s %#v", listSQL, args)
	}
	state := &projectPageCountSQLState{count: 50001}
	db := sql.OpenDB(projectPageCountConnector{state})
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	r := &sqlRepo{ctx: context.Background(), tx: tx, tenant: "tenant-one"}
	count, err := countProjectNoteProjects(boundedQueryRepository(r), query.Owners, 7, query.ProjectSearch, query.ProjectStatus)
	if err != nil || count != 50001 || r.budget.rows != 0 {
		t.Fatalf("SQL aggregate lost capability or materialized records: %d %v budget=%d", count, err, r.budget.rows)
	}
	if !strings.HasPrefix(state.query, "SELECT COUNT(*) FROM tracking_records") || strings.Contains(state.query, " LIMIT ") || strings.Contains(state.query, " ORDER BY ") {
		t.Fatalf("unbounded payload read or page count used: %s", state.query)
	}
	for _, predicate := range []string{"r.tenant_id=?", "r.kind='note_project'", "r.owner_id IN (?,?)", "r.visitor_key=?"} {
		if !strings.Contains(state.query, predicate) {
			t.Fatalf("aggregate lost scope: %s", state.query)
		}
	}
	values := []any{}
	for _, arg := range state.args {
		values = append(values, arg.Value)
	}
	if !reflect.DeepEqual(values, []any{"tenant-one", "owner-a", "owner-b", "u:7", "needle_100%", "needle_100%", "needle_100%", "initial"}) {
		t.Fatalf("aggregate bindings = %#v", values)
	}
	filters, _ := projectNoteProjectPredicates(query.ProjectSearch, query.ProjectStatus)
	for _, predicate := range filters {
		if !strings.Contains(listSQL, predicate) || !strings.Contains(state.query, predicate) {
			t.Fatalf("list and count filters drifted: %s", predicate)
		}
	}
	state.err = errors.New("database count unavailable")
	_, err = countProjectNoteProjects(boundedQueryRepository(r), query.Owners, 7, "", "")
	if !errors.Is(err, state.err) {
		t.Fatalf("aggregate failure became a made-up count: %v", err)
	}
}

func TestProjectNoteProjectQueryMemoryCounterFailsInsteadOfTruncatingTotal(t *testing.T) {
	s, scope, _ := projectNoteFixture(t)
	rows := make([]Record, maxQueryRecords+1)
	for i := range rows {
		rows[i] = projectQueryRecord(s, scope, i+1)
	}
	storeProjectQueryRecords(t, s, rows)
	err := s.readQueryTransaction(context.Background(), func(r Repository) error {
		_, err := countProjectNoteProjects(r, scope.Owners, scope.Actor, "", "")
		return err
	})
	if !errors.Is(err, ErrQueryTooLarge) {
		t.Fatalf("oversized memory total was silently capped: %v", err)
	}
}
