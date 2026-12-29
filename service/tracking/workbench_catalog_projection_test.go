package tracking

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func TestClassifiedWorkbenchPagesLongNotesWithinCatalogReadBudget(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	body := strings.Repeat("x", 90000)
	for i := 0; i < 400; i++ {
		id := fmt.Sprintf("long-note-%03d", i)
		note := Content{ID: id, Owner: "one", Title: "院落设计", Type: "note", Status: "draft", Body: body, BodyFormat: "plain"}
		if err := rows.Put(record("content", id, note.Owner, at, note)); err != nil {
			t.Fatal(err)
		}
	}
	f := Filter{Owner: "one", UnassignedOnly: true, AsOf: at, Limit: 20}
	for pageIndex := 0; pageIndex < 2; pageIndex++ {
		page, err := s.WorkbenchContents(context.Background(), scope, f)
		if err != nil {
			t.Fatalf("large catalog page %d: %v", pageIndex+1, err)
		}
		items := page.Items.([]Content)
		if len(items) != 20 || page.Cursor == "" {
			t.Fatalf("got %d works, cursor=%q", len(items), page.Cursor)
		}
		for i, item := range items {
			if item.ID != fmt.Sprintf("long-note-%03d", pageIndex*20+i) || item.Body != body {
				t.Fatalf("incomplete returned page at %s (body %d)", item.ID, len(item.Body))
			}
		}
		f.Cursor = page.Cursor
	}
}

func TestClassifiedWorkbenchUsesNarrowSQLThenReturnsOriginalPage(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	created := at.Add(-2 * time.Hour)
	gallery := Content{
		ID: "managed-gallery", Owner: "one", Title: "案例花园", Type: "article", Status: "published", Version: 3, Revision: 5,
		CreatedAt: &created, ProjectID: "garden-project", BodyFormat: "article_v2", Presentation: "article",
		Body:  `{"schema":1,"blocks":[{"kind":"paragraph","text":"客户完整说明"},{"kind":"image","media_id":"garden-image"}]}`,
		Media: []Asset{{ID: "garden-image", Kind: "image", URL: "/test-media"}}, Tags: []string{"庭院"},
		CreatorID: 73, Rights: "own", Pinned: true, Route: publishedReaderRoute,
	}
	rows.Put(record("content", gallery.ID, gallery.Owner, at.Add(time.Minute), persistedContent(gallery)))
	for i, classification := range []string{"video", "other-project", "readonly", "legacy"} {
		work := gallery
		work.ID, work.Title = fmt.Sprintf("other-work-%d", i), "案例其他"
		switch classification {
		case "video":
			work.Body = `{"schema":1,"blocks":[{"kind":"video","media_id":"clip"}]}`
		case "other-project":
			work.ProjectID = "other-project"
		case "readonly":
			work.ReadOnly = true
		case "legacy":
			work.ID, work.ReadOnly = "legacy:protected", true
			rows.Put(record("legacy_catalog", hash("one:"+work.ID), work.Owner, at, work))
			continue
		}
		rows.Put(record("content", work.ID, work.Owner, at, work))
	}
	catalogVisit(rows, "gallery-view", gallery.Owner, "u:3", "gallery-session", gallery.ID, gallery.Version, at.Add(-time.Minute), 0)
	indexed := &indexedTestStore{rows: rows, t: t}
	s.Store = indexed
	ctx := context.Background()
	f := Filter{Owner: "one", Sort: "page_views", TypeFilter: "图文", ProjectID: gallery.ProjectID, ContentSearch: "案例", AsOf: at, Limit: 1}
	ordinary, err := s.WorkbenchContents(ctx, scope, f)
	if err != nil {
		t.Fatal(err)
	}
	expected := ordinary.Items.([]Content)[0]
	if expected.ID != gallery.ID || expected.Presentation != "gallery" || expected.PageViews != 1 || expected.CreatorID != gallery.CreatorID {
		t.Fatalf("unexpected ordinary article/photo compatibility baseline: %+v", expected)
	}
	indexed.calls = nil
	f.UnassignedOnly = true
	page, err := s.WorkbenchContents(ctx, scope, f)
	if err != nil {
		t.Fatal(err)
	}
	if got := page.Items.([]Content); !reflect.DeepEqual(got, []Content{expected}) || page.Cursor != "" {
		t.Fatalf("classified page=%+v, expected full work=%+v", got, expected)
	}
	var fullIDs []string
	projected := map[string]bool{}
	for _, call := range indexed.calls {
		if call.kind != "content" && call.kind != "legacy_catalog" {
			continue
		}
		query, _ := buildScopedQuery(scope.Tenant, call.kind, call.query, maxQueryRecords)
		if !strings.Contains(query, "r.owner_id IN (?)") {
			t.Fatalf("missing scoped read: %s", query)
		}
		if len(call.query.IDs) == 0 {
			if strings.Contains(query, "THEN r.payload") || !strings.Contains(query, "OCTET_LENGTH(JSON_OBJECT(") || !strings.Contains(query, "'$.project_id'") || !strings.Contains(query, "'$.created_at'") {
				t.Fatalf("broad %s SQL can transfer bodies or lacks required metadata: %s", call.kind, query)
			}
			projected[call.kind] = true
		} else if strings.Contains(query, "THEN r.payload") {
			fullIDs = append(fullIDs, call.query.IDs...)
		}
	}
	if !projected["content"] || !projected["legacy_catalog"] || !slices.Equal(fullIDs, []string{gallery.ID}) {
		t.Fatalf("candidate projections=%v, full record IDs=%v", projected, fullIDs)
	}
}

func TestClassifiedWorkbenchHydratesTheChosenLegacyCatalogRecord(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	scope.Owners = []string{"one", "two"}
	for i, owner := range []string{"one", "two", "outside"} {
		// Older rows can omit read_only, use the source ID in their JSON, and
		// have a separate per-owner catalog key. Maintain the existing winner.
		c := Content{ID: "old-import", Owner: owner, Status: "published", Type: "article", Title: "老作品", Body: owner}
		rows.Put(record("legacy_catalog", "stored-key-"+owner, owner, at.Add(time.Duration(i-3)*time.Hour), c))
	}
	for _, tt := range []struct{ filter, want string }{{"", "two"}, {"one", "one"}, {"two", "two"}} {
		page, err := s.WorkbenchContents(context.Background(), scope, Filter{Owner: tt.filter, AsOf: at, UnassignedOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		items := page.Items.([]Content)
		if len(items) != 1 || items[0].ID != "old-import" || items[0].Owner != tt.want || items[0].Body != tt.want {
			t.Fatalf("filter %q returned wrong legacy owner or payload: %+v", tt.filter, items)
		}
	}
}

func TestClassifiedWorkbenchCatalogWithMySQL(t *testing.T) {
	dsn := os.Getenv("JDLG_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set JDLG_TEST_MYSQL_DSN to a disposable loopback MySQL database")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil || config.Net != "tcp" || config.DBName == "" {
		t.Fatal("MySQL fixture requires a TCP DSN and explicit schema")
	}
	host, _, err := net.SplitHostPort(config.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("MySQL fixture requires a loopback address")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, scope := fixture(t)
	scope.Tenant = fmt.Sprintf("catalog-index-%d", time.Now().UnixNano())
	s.Config.Tenant, s.Store = scope.Tenant, NewSQLStore(db, 1, 1)
	for _, table := range []string{"tracking_tenant_lock", "tracking_records"} {
		defer func() {
			if _, err := db.Exec("DELETE FROM "+table+" WHERE tenant_id=?", scope.Tenant); err != nil {
				t.Errorf("clean up local catalog fixture: %v", err)
			}
		}()
	}
	ctx := context.Background()
	at := s.Now().UTC()
	owner := scope.Owners[0]
	body := strings.Repeat("x", 90000)
	gallery := Content{ID: "gallery", Owner: owner, Title: "测试案例", Type: "article", Status: "published", BodyFormat: "article_v2", ProjectID: "test-project", CreatedAt: &at,
		Presentation: "article", Body: `{"schema":1,"blocks":[{"kind":"image"},{"kind":"image"},{"kind":"paragraph","text":"完整正文"}]}`,
		Media: []Asset{{ID: "test-media", Kind: "image"}}, CreatorID: scope.Actor}
	err = s.Store.Transaction(ctx, scope.Tenant, func(r Repository) error {
		for i := 0; i < 400; i++ {
			note := Content{ID: fmt.Sprintf("long-note-%03d", i), Owner: owner, Type: "note", Status: "draft", Title: "长稿", Body: body, BodyFormat: "plain"}
			if err := r.Insert(record("content", note.ID, owner, at, note)); err != nil {
				return err
			}
		}
		if err := r.Insert(record("content", gallery.ID, owner, at, persistedContent(gallery))); err != nil {
			return err
		}
		for _, variant := range []string{"styled", "foreign", "legacy"} {
			work := gallery
			work.ID = variant
			kind, key := "content", work.ID
			switch variant {
			case "styled":
				work.Body = `{"schema":1,"blocks":[{"kind":"image","style":{"align":"center"}}]}`
			case "foreign":
				work.Owner = "other-team"
			case "legacy":
				kind, key, work.ReadOnly = "legacy_catalog", hash(owner+":"+work.ID), true
			}
			if err := r.Insert(record(kind, key, work.Owner, at, work)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f := Filter{Owner: owner, AsOf: at, UnassignedOnly: true, Limit: 20}
	page, err := s.WorkbenchContents(ctx, scope, f)
	if err != nil || len(page.Items.([]Content)) != 20 || page.Cursor == "" {
		t.Fatalf("failed to page a 36MB catalog: %v", err)
	}
	// Ordinary first loads and deep refreshes must be bounded too, without
	// requiring an unassigned or tag filter to opt into the compact scan.
	for _, size := range []int{1, 4} {
		window := Filter{Owner: owner, AsOf: at, Limit: 20, WorkbenchCards: true, WorkbenchPages: size}
		p, err := s.WorkbenchContents(ctx, scope, window)
		if err != nil || len(p.Items.([]Content)) != 20*size || p.Cursor == "" {
			t.Fatalf("ordinary cards in a 36MB catalog, pages=%d: %v", size, err)
		}
	}
	f.TypeFilter, f.ProjectID, f.ContentSearch = "gallery", gallery.ProjectID, gallery.Title
	page, err = s.WorkbenchContents(ctx, scope, f)
	if err != nil {
		t.Fatal(err)
	}
	got := page.Items.([]Content)
	if len(got) != 1 || got[0].ID != gallery.ID || got[0].Presentation != "gallery" || got[0].Body != gallery.Body || got[0].CreatorID != scope.Actor || !reflect.DeepEqual(got[0].Media, gallery.Media) {
		t.Fatalf("wrong authorized gallery page: %+v", got)
	}
}

func TestWorkbenchCardsHydrateOnlyVisibleRowsAndKeepLegacySource(t *testing.T) {
	s, rows, scope, at := reviewFixture()
	for i := 0; i < 43; i++ {
		catalogSeed(rows, fmt.Sprintf("native-%03d", i), "案例", "one", 1, at.Add(-time.Duration(i+1)*time.Minute))
	}
	legacy := Content{ID: "legacy:read-only", Title: "老案例", Type: "article", Status: "published", Owner: "one", ReadOnly: true, Body: "原文"}
	rows.Put(record("legacy_catalog", "legacy-physical-key", legacy.Owner, at, legacy))
	catalogSeed(rows, "hidden", "案例", "other", 1, at)
	indexed := &indexedTestStore{rows: rows, t: t}
	s.Store = indexed
	for _, order := range []string{"created_at", "page_views", "collection"} {
		f := Filter{AsOf: at, Sort: order, Limit: 20, ContentSearch: "案例"}
		ctx := context.Background()
		expected, err := s.WorkbenchContents(ctx, scope, f)
		if err != nil {
			t.Fatal(err)
		}
		indexed.calls = nil
		f.WorkbenchCards = true
		got, err := s.WorkbenchContents(ctx, scope, f)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, expected) || got.Cursor == "" || got.ProfileRevision == "" {
			t.Fatalf("%s changed cursor, scope, or payload", order)
		}
		var fullIDs []string
		for _, call := range indexed.calls {
			if call.kind != "content" && call.kind != "legacy_catalog" {
				continue
			}
			if len(call.query.IDs) == 0 && call.query.CatalogMetadata == fullCatalog {
				t.Fatalf("broad body scan for %s, %s", order, call.kind)
			}
			fullIDs = append(fullIDs, call.query.IDs...)
		}
		if len(fullIDs) != 20 || !slices.Contains(fullIDs, "legacy-physical-key") || slices.Contains(fullIDs, "hidden") {
			t.Fatalf("unexpected hydration for %s: %v", order, fullIDs)
		}
		f.Cursor = got.Cursor
		next, err := s.WorkbenchContents(ctx, scope, f)
		if err != nil || len(next.Items.([]Content)) != 20 {
			t.Fatalf("continuation failed: %v", err)
		}
	}
}
