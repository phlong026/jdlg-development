package route

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"service/model"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/contentimport"
	"service/tracking"
)

type importRouteStore struct {
	contentimport.JobStore
	submitted contentimport.Request
	job       contentimport.Job
	listed    []contentimport.Job
	retries   int
	deletions int
}

func (s *importRouteStore) DeleteHistory(_ context.Context, actor int64, owners []string, id string) error {
	if actor != 11 || id != s.job.ID || len(owners) != 1 || owners[0] != s.job.Owner {
		return contentimport.ErrNotFound
	}
	s.deletions++
	return nil
}

func (s *importRouteStore) Submit(_ context.Context, in contentimport.Request) (contentimport.Job, error) {
	s.submitted = in
	return contentimport.Job{ID: "job-1", Owner: in.Owner, Status: contentimport.Queued}, nil
}
func (s *importRouteStore) Get(_ context.Context, actor int64, id string) (contentimport.Job, error) {
	if actor != 11 || id != s.job.ID {
		return contentimport.Job{}, contentimport.ErrNotFound
	}
	return s.job, nil
}
func (s *importRouteStore) List(_ context.Context, actor int64, owners []string, limit int) ([]contentimport.Job, error) {
	return append([]contentimport.Job{}, s.listed...), nil
}
func (s *importRouteStore) Retry(_ context.Context, actor int64, id string) (contentimport.Job, error) {
	s.retries++
	return s.job, nil
}
func importRoutesFixture(t *testing.T, s *importRouteStore) (*gin.Engine, *tracking.Scope, *tracking.Service) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	scope := &tracking.Scope{Tenant: "test", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	r := gin.New()
	g := r.Group("/imports", func(c *gin.Context) { c.Set("workbench.scope", *scope); c.Next() })
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{Tenant: scope.Tenant, Enabled: true, ContentEnabled: true})
	registerContentImportHandlers(g, s, svc, func(context.Context) importCapabilities {
		return importCapabilities{Enabled: true, Platforms: []importPlatformCapability{{Platform: contentimport.Douyin, Available: true}}}
	})
	return r, scope, svc
}
func callImport(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}
func TestImportRoutesScopeAndStrictBody(t *testing.T) {
	s := &importRouteStore{}
	r, scope, _ := importRoutesFixture(t, s)
	base := `{"source_url":"https://v.douyin.com/demo/","owner_id":"owner-a","rights":"authorized","idempotency_key":"request-123"}`
	w := callImport(r, "POST", "/imports", base)
	if w.Code != 200 || s.submitted.Actor != 11 || s.submitted.Tenant != "test" || s.submitted.Platform != contentimport.Douyin {
		t.Fatalf("submit=%+v %d %s", s.submitted, w.Code, w.Body.String())
	}
	for _, body := range []string{strings.Replace(base, `"owner-a"`, `"owner-b"`, 1), strings.Replace(base, `"rights":"authorized"`, `"rights":"unknown"`, 1), strings.Replace(base, `"source_url"`, `"actor_id":99,"source_url"`, 1)} {
		if w := callImport(r, "POST", "/imports", body); w.Code < 400 {
			t.Fatalf("accepted %s", body)
		}
	}
	scope.Manage = false
	if w := callImport(r, "POST", "/imports", base); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestImportRoutesRevokedOwnerCannotGetOrRetry(t *testing.T) {
	s := &importRouteStore{job: contentimport.Job{ID: "job-1", Owner: "owner-b", Status: contentimport.Failed}}
	r, _, _ := importRoutesFixture(t, s)
	for _, method := range []string{"GET", "POST"} {
		path := "/imports/job-1"
		if method == "POST" {
			path += "/retry"
		}
		w := callImport(r, method, path, `{}`)
		if w.Code != 404 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if s.retries != 0 {
		t.Fatal("retried revoked owner")
	}
}

func TestImportHistoryDeleteUsesCurrentAccountAndKeepsTheDraft(t *testing.T) {
	s := &importRouteStore{job: contentimport.Job{ID: "job-1", Owner: "owner-a", Status: contentimport.Ready, ContentID: "draft-1"}}
	router, scope, _ := importRoutesFixture(t, s)
	path := "/imports/job-1"
	for _, tc := range []struct {
		actor  int64
		owner  string
		manage bool
		code   int
	}{{11, "owner-b", true, 404}, {99, "owner-a", true, 404}, {11, "owner-a", false, 403}, {11, "owner-a", true, 200}, {11, "owner-a", true, 200}} {
		scope.Actor, scope.Owners, scope.Manage = tc.actor, []string{tc.owner}, tc.manage
		rec := callImport(router, "DELETE", path, "")
		if rec.Code != tc.code || tc.code == 200 && !strings.Contains(rec.Body.String(), `"deleted":true`) {
			t.Fatalf("DELETE code=%d want=%d body=%s", rec.Code, tc.code, rec.Body.String())
		}
	}
	if s.deletions != 2 || s.job.ContentID != "draft-1" {
		t.Fatalf("history deletion altered draft or was not idempotent: %+v", s)
	}
}
func TestImportRoutesUnavailableAndNoSnapshotLeak(t *testing.T) {
	s := &importRouteStore{job: contentimport.Job{ID: "job-1", Owner: "owner-a", Status: contentimport.Ready, ContentID: "draft-1", Document: &contentimport.Document{Source: contentimport.Source{Media: []contentimport.RemoteMedia{{URL: "https://signed-secret.example"}}}}, LeaseToken: "lease-secret"}}
	r, _, _ := importRoutesFixture(t, s)
	w := callImport(r, "GET", "/imports/job-1", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Code, w.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	r2 := gin.New()
	registerContentImportHandlers(r2.Group("/imports"), nil, nil, func(context.Context) importCapabilities { return importCapabilities{Enabled: false} })
	if w := callImport(r2, "GET", "/imports/capabilities", ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := callImport(r2, "POST", "/imports", `{}`); w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestDouyinImportedDraftKeepsTitleDescriptionAndTagsThroughEditorRead(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	r, svc := newWorkbenchHandlerFixture(t, &scope)
	ctx := context.Background()
	const galleryMedia = `"images":["https://image.example/one.jpg","https://image.example/two.jpg"]`
	const videoMedia = `"video":["https://video.example/one.mp4"]`
	for _, fixture := range []struct {
		name, kind, route, media, title string
		fullTags                        bool
	}{
		{"gallery", "gallery", "note", galleryMedia, "图文样本标题", false},
		{"gallery/full", "gallery", "note", galleryMedia, "图文样本标题", true},
		{"video", "video", "video", videoMedia, "视频样本标题", false},
		{"video/full", "video", "video", videoMedia, "视频样本标题", true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			const prose = "请选择 #A1 户型，色号 #FFAA00 作为参考。 C# 和 #1 也属于正文。"
			longTopic := strings.Repeat("过", 33)
			description := prose + " #乡居 #未标注 #" + longTopic + " #建筑"
			wantBody := prose + " #未标注 #" + longTopic + " #建筑"
			sourceTags := []string{"#乡居", "庭院 设计", "庭院 设计", longTopic, "三", "四", "五", "六", "七", "八"}
			expectedTags := []string{"乡居", "庭院 设计", "三", "四", "五", "六", "七", "八"}
			if fixture.fullTags {
				sourceTags = append(sourceTags, "九", "十", "建筑")
				expectedTags = append(expectedTags, "九", "十")
			}
			payload, err := json.Marshal(map[string]any{
				"title": fixture.title, "description": description,
				"text": "旧接口不同文本", "aweme_id": "1234567890123456789",
				"tags": sourceTags,
			})
			if err != nil {
				t.Fatal(err)
			}
			providerBody := `{"code":0,"data":` + strings.TrimSuffix(string(payload), "}") + "," + fixture.media + "}}"
			resolver := contentimport.VideoDocumentResolver{Resolver: contentimport.NewDouyidouResolver(contentimport.DouyidouConfig{
				AppID: "test-fixture", AppSecret: "test-fixture",
				HTTPClient: &http.Client{Transport: writingTransport(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(providerBody))}, nil
				})},
			})}
			doc, err := resolver.ResolveDocument(ctx, "https://www.douyin.com/"+fixture.route+"/1234567890123456789")
			if err != nil {
				t.Fatal(err)
			}
			if doc.Source.Text != wantBody || !reflect.DeepEqual(doc.Source.Tags, expectedTags) {
				t.Errorf("import description=%q tags=%v", doc.Source.Text, doc.Source.Tags)
			}
			var assets []tracking.Asset
			for _, media := range doc.Source.Media {
				id := strings.ReplaceAll(fixture.name, "/", "-") + "-asset-" + media.ID
				asset := tracking.Asset{ID: id, Kind: media.Kind, URL: "/api/v1/miniprogram/tracking/media/" + id}
				if err := svc.AddMedia(ctx, scope, asset, "owner-a"); err != nil {
					t.Fatal(err)
				}
				assets = append(assets, asset)
			}
			job := contentimport.Job{ID: strings.ReplaceAll(fixture.name, "/", "-") + "-job", Platform: contentimport.Douyin, Owner: "owner-a", Rights: "authorized"}
			draft, err := importDraft(job, doc, assets)
			if err != nil {
				t.Fatal(err)
			}
			saved, err := svc.SaveImportedDraft(ctx, scope, job.ID, draft, map[string]string{"platform": "douyin"})
			if err != nil {
				t.Fatal(err)
			}
			check := func(stage string, got tracking.Content, expectedBody string) {
				t.Helper()
				var document tracking.ArticleDocument
				if err := json.Unmarshal([]byte(got.Body), &document); err != nil {
					t.Fatal(err)
				}
				if got.Title != fixture.title || got.Presentation != fixture.kind || document.Blocks[0].Text != expectedBody || !reflect.DeepEqual(got.Tags, expectedTags) {
					t.Errorf("%s title=%q presentation=%q body=%q tags=%v", stage, got.Title, got.Presentation, document.Blocks[0].Text, got.Tags)
				}
			}
			read := func(w *httptest.ResponseRecorder) tracking.Content {
				t.Helper()
				var out struct {
					Data tracking.Content
				}
				if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
					t.Fatalf("read status = %d, body = %s, err = %v", w.Code, w.Body.String(), err)
				}
				return out.Data
			}
			path := "/workbench/contents/" + saved.ID
			check("imported draft", saved, wantBody)
			first := read(workbenchRequest(t, r, http.MethodGet, path, nil))
			check("first read", first, wantBody)
			var document tracking.ArticleDocument
			if err := json.Unmarshal([]byte(first.Body), &document); err != nil {
				t.Fatal(err)
			}
			const edit = " 编辑保存附注。"
			document.Blocks[0].Text += edit
			encoded, err := json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			draft.Body, draft.Revision = string(encoded), first.Revision
			check("edited save", read(workbenchRequest(t, r, http.MethodPatch, path, draft)), wantBody+edit)
			check("reopen", read(workbenchRequest(t, r, http.MethodGet, path, nil)), wantBody+edit)
		})
	}
}

func TestDouyinUntitledImportPersistsAndKeepsSourceTitleMissing(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	ctx := context.Background()
	for _, fixture := range []struct{ kind, path, media string }{
		{"gallery", "note", `"images":["https://image.example/fixture.jpg"]`},
		{"video", "video", `"video":["https://video.example/fixture.mp4"]`},
	} {
		t.Run(fixture.kind, func(t *testing.T) {
			store := &importRouteStore{}
			r, scope, svc := importRoutesFixture(t, store)
			const description = "缺少标题时仍要保留的原文"
			providerBody := `{"code":0,"data":{"aweme_id":"1234567890123456789","description":"` + description + `",` + fixture.media + `}}`
			resolver := contentimport.VideoDocumentResolver{Resolver: contentimport.NewDouyidouResolver(contentimport.DouyidouConfig{
				AppID: "test-fixture", AppSecret: "test-fixture",
				HTTPClient: &http.Client{Transport: writingTransport(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(providerBody))}, nil
				})},
			})}
			doc, err := resolver.ResolveDocument(ctx, "https://www.douyin.com/"+fixture.path+"/1234567890123456789")
			if err != nil {
				t.Fatalf("untitled document must resolve: %v", err)
			}
			asset := tracking.Asset{ID: "media-fixture", Kind: doc.Source.Media[0].Kind, URL: "/api/v1/miniprogram/tracking/media/media-fixture"}
			if err := svc.AddMedia(ctx, *scope, asset, "owner-a"); err != nil {
				t.Fatal(err)
			}
			job := contentimport.Job{ID: "untitled-fixture", Platform: contentimport.Douyin, Owner: "owner-a", Rights: "authorized"}
			draft, err := importDraft(job, doc, []tracking.Asset{asset})
			if err != nil {
				t.Fatal(err)
			}
			provenance := map[string]string{"platform": "douyin"}
			saved, err := svc.SaveImportedDraft(ctx, *scope, job.ID, draft, provenance)
			if err != nil {
				t.Fatalf("untitled import must persist: %v", err)
			}
			if saved.Title != "" || saved.Presentation != fixture.kind || saved.Status != "draft" || len(saved.Media) != 1 || !strings.Contains(saved.Body, description) {
				t.Fatalf("saved draft = %+v", saved)
			}
			if _, err := svc.SaveContent(ctx, *scope, "", draft); err == nil {
				t.Fatal("blank title was accepted through ordinary draft creation")
			}
			if _, err := svc.Preview(ctx, *scope, saved.ID, saved.Revision); err == nil {
				t.Fatal("blank title was accepted for publication preview")
			}

			job.Status, job.ContentID, job.URL = contentimport.Ready, saved.ID, doc.Source.SourceURL
			store.job, store.listed = job, []contentimport.Job{job}
			verifyHistory := func() {
				t.Helper()
				for _, path := range []string{"/imports", "/imports/" + job.ID} {
					w := callImport(r, http.MethodGet, path, "")
					if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"result_title_missing":true`) || strings.Contains(w.Body.String(), `"result_title":`) || !strings.Contains(w.Body.String(), job.URL) {
						t.Errorf("history = %d %s", w.Code, w.Body.String())
					}
				}
			}
			verifyHistory()
			replayed, err := svc.SaveImportedDraft(ctx, *scope, job.ID, draft, provenance)
			if err != nil || replayed.ID != saved.ID {
				t.Fatalf("untitled replay = %s, %v", replayed.ID, err)
			}
			draft.Title, draft.Revision = "用户补填的标题", saved.Revision
			updated, err := svc.SaveContent(ctx, *scope, saved.ID, draft)
			if err != nil || updated.Title != draft.Title || updated.Body != saved.Body {
				t.Fatalf("owner's filled draft = %+v, %v", updated, err)
			}
			verifyHistory()
		})
	}
}

func TestRecentImportTitlesReadSavedResultAndLegacyDraft(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	ctx := context.Background()
	store := &importRouteStore{}
	r, scope, svc := importRoutesFixture(t, store)
	original := tracking.Draft{Title: "导入时的视频标题", Body: "视频描述", Rights: "own", Owner: "owner-a"}
	saved, err := svc.SaveImportedDraft(ctx, *scope, "job-0001", original, nil)
	if err != nil {
		t.Fatal(err)
	}
	edited := original
	edited.Title, edited.Revision = "编辑后的标题", saved.Revision
	if _, err := svc.SaveContent(ctx, *scope, saved.ID, edited); err != nil {
		t.Fatal(err)
	}
	legacy := original
	legacy.Title = "旧草稿原有标题"
	old, err := svc.SaveContent(ctx, *scope, "", legacy)
	if err != nil {
		t.Fatal(err)
	}
	store.job = contentimport.Job{ID: "job-0001", Owner: "owner-a", Platform: contentimport.Douyin, Status: contentimport.Ready, ContentID: saved.ID}
	store.listed = []contentimport.Job{
		store.job,
		{ID: "legacy-job", Owner: "owner-a", Platform: contentimport.Douyin, Status: contentimport.Ready, ContentID: old.ID},
		{ID: "missing-job", Owner: "owner-a", Platform: contentimport.Douyin, Status: contentimport.Ready, ContentID: "missing-draft"},
		{ID: "foreign-owner", Owner: "owner-b", Platform: contentimport.Douyin, Status: contentimport.Ready, ContentID: saved.ID},
	}
	for _, entry := range []string{"/imports", "/imports", "/imports/job-0001"} {
		w := callImport(r, http.MethodGet, entry, "")
		var out struct {
			Data json.RawMessage
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("recent imports status = %d, body = %s, err = %v", w.Code, w.Body.String(), err)
		}
		if entry == "/imports/job-0001" {
			var job struct {
				ResultTitle string `json:"result_title"`
			}
			if err := json.Unmarshal(out.Data, &job); err != nil || job.ResultTitle != original.Title {
				t.Errorf("detail = %s, err = %v", out.Data, err)
			}
			continue
		}
		var list struct {
			Items []struct {
				ResultTitle string `json:"result_title"`
			}
		}
		if err := json.Unmarshal(out.Data, &list); err != nil || len(list.Items) != 4 {
			t.Fatalf("list = %s, err = %v", out.Data, err)
		}
		want := []string{original.Title, legacy.Title, "", ""}
		for i, item := range list.Items {
			if item.ResultTitle != want[i] {
				t.Errorf("row %d title = %q, want %q", i, item.ResultTitle, want[i])
			}
		}
	}
}

type importTitleReadFailure struct {
	tracking.Store
	fail bool
}

func (s *importTitleReadFailure) ReadTransaction(ctx context.Context, tenant string, fn func(tracking.Repository) error) error {
	if s.fail {
		return errors.New("result titles unavailable")
	}
	reader, ok := s.Store.(tracking.ReadStore)
	if !ok {
		return errors.New("fixture store cannot read")
	}
	return reader.ReadTransaction(ctx, tenant, fn)
}

// 标题只是导入历史的附加信息：读不到时列表与详情照常返回（不带标题）。
// 否则一次读库故障会让整页导入历史打不开，轮询中的任务也永远停在导入中。
func TestImportRoutesKeepServingWhenResultTitlesCannotBeRead(t *testing.T) {
	store := &importRouteStore{}
	r, _, svc := importRoutesFixture(t, store)
	store.job = contentimport.Job{ID: "job-0001", Owner: "owner-a", Platform: contentimport.Douyin, Status: contentimport.Ready, ContentID: "content-0001"}
	store.listed = []contentimport.Job{store.job}
	svc.Store = &importTitleReadFailure{Store: svc.Store, fail: true}
	for _, entry := range []string{"/imports", "/imports/job-0001"} {
		w := callImport(r, http.MethodGet, entry, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "job-0001") || strings.Contains(w.Body.String(), "result_title") {
			t.Fatalf("%s while titles are unreadable = %d %s", entry, w.Code, w.Body.String())
		}
	}
}

func TestImportCookieMustBeProtectedServerFile(t *testing.T) {
	root := t.TempDir()
	path := root + "/cookie"
	if err := os.WriteFile(path, []byte("session=test-only"), 0600); err != nil {
		t.Fatal(err)
	}
	if value, err := importCookieFile(path); err != nil || value != "session=test-only" {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := importCookieFile(path); err == nil {
		t.Fatal("public cookie accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	link := root + "/link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := importCookieFile(link); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := importCookieFile("relative/path"); err == nil {
		t.Fatal("relative cookie accepted")
	}
}
func TestWechatArticleImportSelectsDajialaOnlyWithAPIKey(t *testing.T) {
	fetcher := contentimport.NewHTTPFetcher()
	capture := contentimport.NewCaptureWorker(contentimport.CaptureWorkerConfig{})
	t.Setenv("DAJIALA_VERIFYCODE", "test-only-verifycode")
	t.Setenv("DAJIALA_API_KEY", "  ")

	fallback, configured := wechatArticleImportResolver(fetcher, capture)
	legacy, ok := fallback.(*contentimport.ArticleResolver)
	if !ok || configured || legacy.Fetcher != fetcher || legacy.VideoCapture != capture {
		t.Fatalf("missing API key should preserve the existing article resolver, got %T configured=%v", fallback, configured)
	}

	t.Setenv("DAJIALA_API_KEY", "  test-only-api-key  ")
	resolver, configured := wechatArticleImportResolver(fetcher, capture)
	if _, ok := resolver.(*contentimport.DajialaArticleResolver); !ok || !configured {
		t.Fatalf("configured API key should select the Dajiala resolver, got %T configured=%v", resolver, configured)
	}
}

func TestImportRoutesRequireSignedMiniAccount(t *testing.T) {
	t.Setenv("CONTENT_IMPORT_ENABLED", "false")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{Tenant: "test"})
	stop := registerContentImports(context.Background(), r.Group("/api/v1"), svc, &model.UserModel{}, nil)
	defer stop()
	for _, path := range []string{"/capabilities", "", "/job-1", "/job-1/retry"} {
		method := "GET"
		if path == "" || strings.HasSuffix(path, "retry") {
			method = "POST"
		}
		w := callImport(r, method, "/api/v1/miniprogram/workbench/imports"+path+"?actor_id=11", `{}`)
		if w.Code != 401 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if w := callImport(r, "DELETE", "/api/v1/miniprogram/workbench/imports/job-1?actor_id=11", ""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
}
