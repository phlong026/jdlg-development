package route

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"service/tracking"
)

func TestProjectCollectionReaderValidatesSourcesBeforeMatchingDirectory(t *testing.T) {
	t.Run("reader_rows", func(t *testing.T) { testProjectCollectionReaderAuthorization(t, "") })
	t.Run("reader_columns", func(t *testing.T) { testProjectCollectionReaderAuthorization(t, "columns-v1") })
}

func testProjectCollectionReaderAuthorization(t *testing.T, format string) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	ctx := context.Background()
	first := publishCollectionRouteContent(t, svc, scope, "将撤回的作品", "reader-source-a")
	second := publishCollectionRouteContent(t, svc, scope, "第二篇", "reader-source-b")
	draft, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{
		Title: "目录测试", Owner: scope.Owners[0], IdempotencyKey: "reader-create",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: first.ID, ContentVersion: 1}, {ContentID: second.ID, ContentVersion: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.PreviewProjectCollection(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := svc.PublishProjectCollection(ctx, scope, draft.ID, draft.Revision, preview.PreviewToken, "reader-publish")
	if err != nil {
		t.Fatal(err)
	}
	path := "/public/project-collections/" + draft.ID + "/versions/" + strconv.Itoa(pub.Version)
	type directory struct {
		Rows    [][]any `json:"reader_rows"`
		Columns struct {
			Rows [][]any `json:"rows"`
		} `json:"reader_columns"`
		Tag       string `json:"reader_tag"`
		Unchanged bool   `json:"reader_unchanged"`
	}
	read := func(tag string) (*httptest.ResponseRecorder, directory) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path+"?view=reader-v1", nil)
		req.Header.Set("X-Collection-Tag", tag)
		req.Header.Set("X-Collection-Format", format)
		router.ServeHTTP(w, req)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("directory must remain no-store")
		}
		data := projectCollectionRouteData[directory](t, w.Body.Bytes())
		if format == "columns-v1" {
			if data.Rows != nil {
				t.Fatal("unexpected legacy rows")
			}
			data.Rows = data.Columns.Rows
		}
		return w, data
	}
	legacy := workbenchRequest(t, router, http.MethodGet, path, nil)
	if !strings.Contains(legacy.Body.String(), first.ID) || strings.Contains(legacy.Body.String(), "reader_tag") {
		t.Fatal(legacy.Body.String())
	}
	w, before := read("")
	if len(before.Rows) != 2 || before.Rows[0][0] != first.Title || len(before.Tag) != 64 || strings.Contains(w.Body.String(), first.ID) || strings.Contains(w.Body.String(), "route_key") {
		t.Fatal(w.Body.String())
	}
	w, same := read(before.Tag)
	if !same.Unchanged || same.Tag != before.Tag || same.Rows != nil || strings.Contains(w.Body.String(), first.Title) {
		t.Fatal(w.Body.String())
	}
	if _, err = svc.Revoke(ctx, scope, first.ID, first.Revision, "撤回", "reader-revoke-first"); err != nil {
		t.Fatal(err)
	}
	w, after := read(before.Tag)
	if after.Tag == before.Tag || after.Unchanged || len(after.Rows) != 2 || after.Rows[0] != nil || after.Rows[1][0] != second.Title || strings.Contains(w.Body.String(), first.Title) {
		t.Fatal(w.Body.String())
	}
	if _, err = svc.RevokeProjectCollection(ctx, scope, draft.ID, pub.Revision, "撤回", "reader-revoke-book"); err != nil {
		t.Fatal(err)
	}
	w, _ = read(after.Tag)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "project_collection_withdrawn") || strings.Contains(w.Body.String(), second.Title) {
		t.Fatal(w.Body.String())
	}
}

func TestProjectCollectionReaderColumnsPreservePositionsChapterCoverAndTime(t *testing.T) {
	const id = "collection-one"
	a := time.Date(2026, 11, 1, 0, 1, 0, 123456789, time.UTC)
	b := a.Add(-2 * time.Minute)
	base := "/api/v1/miniprogram/tracking/project-collections/" + id + "/versions/2/items/"
	book := tracking.PublishedProjectCollection{
		ID: id, Version: 2, Title: "引号\"和<标点>", Layout: "chapters",
		Chapters: []tracking.ProjectCollectionChapter{{Title: "第一章", Start: 0, Count: 4}},
		Items: []tracking.ProjectCollectionItem{
			{Title: "已撤回的标题", Cover: &tracking.Asset{ID: "withdrawn-media"}, PublishedAt: &a},
			{Title: "视频", Presentation: "video", PublishedAt: &a, Available: true, Cover: &tracking.Asset{ID: "media-one", Width: 320, Height: 480, URL: base + "1/media/media-one/cover"}},
			{Title: "文章", Type: "article", Available: true},
			{Title: "又一条", Presentation: "video", PublishedAt: &b, Available: true, Cover: &tracking.Asset{ID: "media-two", Width: 320, Height: 480, URL: "https://static.jiadilingguang.com/old.jpg"}},
		},
	}
	read := func(format, tag string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/?view=reader-v1", nil)
		c.Request.Header.Set("X-Collection-Format", format)
		c.Request.Header.Set("X-Collection-Tag", tag)
		collectionReaderResponse(c, book)
		return w
	}
	type directory struct {
		Columns struct {
			Rows   [][]any  `json:"rows"`
			Styles [][]any  `json:"styles"`
			Media  []string `json:"media"`
		} `json:"reader_columns"`
		Tag       string                              `json:"reader_tag"`
		Chapters  []tracking.ProjectCollectionChapter `json:"chapters"`
		Title     string                              `json:"title"`
		Unchanged bool                                `json:"reader_unchanged"`
	}
	old := read("unknown", "")
	v1 := projectCollectionRouteData[directory](t, old.Body.Bytes())
	if !strings.Contains(old.Body.String(), "reader_rows") || len(v1.Tag) != 64 {
		t.Fatal(old.Body.String())
	}
	w := read("columns-v1", v1.Tag)
	d := projectCollectionRouteData[directory](t, w.Body.Bytes())
	rows := d.Columns.Rows
	if d.Title != book.Title || d.Tag == v1.Tag || len(d.Tag) != 64 || len(d.Chapters) != 1 || d.Chapters[0] != book.Chapters[0] ||
		len(rows) != 4 || rows[0] != nil || len(d.Columns.Styles) != 2 || len(d.Columns.Media) != 4 || d.Columns.Media[1] != "media-one" ||
		d.Columns.Media[3] != "media-two" || rows[1][1] != rows[3][1] || rows[1][2] != float64(a.UnixMilli()) || rows[2][2] != nil ||
		rows[3][2] != float64(-120000) || rows[3][3] != book.Items[3].Cover.URL || strings.Contains(w.Body.String(), "withdrawn-media") ||
		strings.Contains(w.Body.String(), "已撤回") || strings.Contains(w.Body.String(), "reader_rows") {
		t.Fatal(w.Body.String())
	}
	same := projectCollectionRouteData[directory](t, read("columns-v1", d.Tag).Body.Bytes())
	if !same.Unchanged || same.Tag != d.Tag || same.Columns.Rows != nil {
		t.Fatal(same)
	}
}
