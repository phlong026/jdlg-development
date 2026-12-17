package route

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"service/tracking"
)

func TestMiniprogramArticleLayoutNegotiation(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	ctx := t.Context()
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	public := router.Group("/public")
	policy := completeTestContentIdentityPolicy()
	policy.verify = func(context.Context, int64) error { return nil }
	registerPublicContentReadHandler(public, svc, nil, policy)
	registerPublicProjectCollectionHandlers(public, svc, nil, completeTestContentIdentityPolicy())

	bgID, videoID := strings.Repeat("b", 32), strings.Repeat("v", 32)
	for _, asset := range []tracking.Asset{
		{ID: bgID, Kind: "image", MIME: "image/png", Width: 960, Height: 640, URL: "/api/v1/miniprogram/tracking/media/" + bgID},
		{ID: videoID, Kind: "video", MIME: "video/mp4", Width: 960, Height: 640, URL: "/api/v1/miniprogram/tracking/media/" + videoID},
	} {
		if err := svc.AddMedia(ctx, scope, asset, "owner-a"); err != nil {
			t.Fatal(err)
		}
	}
	body, err := json.Marshal(tracking.ArticleDocument{
		Schema: 1, Presentation: "article",
		LayoutHTML: `<section data-background-media-id="` + bgID + `" style="background-position:20% 30%"><p>视频前</p></section><jd-video data-media-id="` + videoID + `"></jd-video><p>视频后</p>`,
		Blocks: []tracking.ArticleBlock{
			{Kind: "paragraph", Text: "视频前"},
			{Kind: "video", MediaID: videoID},
			{Kind: "paragraph", Text: "视频后"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	input := tracking.Draft{Title: "原排版测试", Body: string(body), BodyFormat: "article_v2", Rights: "own", Owner: "owner-a", MediaIDs: []string{bgID, videoID}}
	draft, err := svc.SaveContent(ctx, scope, "", input)
	if err != nil {
		t.Fatal(err)
	}
	path := "/workbench/contents/" + draft.ID
	capability := "backgrounds-v1"
	header := "X-JDLG-Article-Layout"
	request := func(t *testing.T, method, path, layout string, body any) *httptest.ResponseRecorder {
		t.Helper()
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(string(encoded)))
		req.Header.Set("Content-Type", "application/json")
		if layout != "" {
			req.Header.Set(header, layout)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		return out
	}
	checkLegacy := func(t *testing.T, content tracking.Content) {
		t.Helper()
		var article tracking.ArticleDocument
		if err := json.Unmarshal([]byte(content.Body), &article); err != nil {
			t.Fatal(err)
		}
		layout := article.LayoutHTML
		background := strings.Index(layout, `<img data-media-id="`+bgID+`"`)
		first := strings.Index(layout, "视频前")
		video := strings.Index(layout, `<jd-video data-media-id="`+videoID+`"`)
		last := strings.Index(layout, "视频后")
		if background < 0 || background >= first || first >= video || video >= last ||
			strings.Contains(layout, "data-background-media-id") || strings.Contains(layout, "background-position:") {
			t.Fatalf("旧版正文的位置或标签有误: %s", layout)
		}
		if len(content.Media) != 2 || content.Media[0].ID != bgID || content.Media[1].ID != videoID {
			t.Fatalf("旧版素材丢失或重排: %#v", content.Media)
		}
	}
	checkCanonical := func(t *testing.T, content tracking.Content) {
		t.Helper()
		if content.Body != draft.Body {
			t.Fatalf("原排版发生改动: %s", content.Body)
		}
	}
	read := func(t *testing.T, path, layout string) tracking.Content {
		t.Helper()
		out := request(t, http.MethodGet, path, layout, nil)
		if out.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, out.Code, out.Body.String())
		}
		if !strings.Contains(out.Header().Get("Vary"), header) {
			t.Fatalf("GET %s 缺少能力缓存区分: %q", path, out.Header().Get("Vary"))
		}
		return projectCollectionRouteData[tracking.Content](t, out.Body.Bytes())
	}
	t.Run("草稿详情和保存回包", func(t *testing.T) {
		legacy := read(t, path, "")
		checkLegacy(t, legacy)
		checkLegacy(t, read(t, path, "BG-v1"))
		checkCanonical(t, read(t, path, capability))
		input.Body, input.Revision, input.Title = legacy.Body, legacy.Revision, "旧版更新标题"
		out := request(t, http.MethodPatch, path, "", input)
		if out.Code != http.StatusOK {
			t.Fatalf("PATCH %s: %d %s", path, out.Code, out.Body.String())
		}
		saved := projectCollectionRouteData[tracking.Content](t, out.Body.Bytes())
		checkLegacy(t, saved)
		if saved.Title != input.Title || saved.Revision != draft.Revision+1 {
			t.Fatalf("旧版标题更新未保存: %#v", saved)
		}
		checkCanonical(t, read(t, path, capability))
		draft.Revision = saved.Revision

		changed := input
		changed.Revision = draft.Revision
		changed.Body = strings.ReplaceAll(input.Body, "视频前", "变更正文")
		out = request(t, http.MethodPatch, path, "", changed)
		if out.Code != http.StatusConflict {
			t.Fatalf("旧版提交改动后的投影获得 %d，预期保护原排版: %s", out.Code, out.Body.String())
		}
		checkCanonical(t, read(t, path, capability))
	})
	t.Run("工作台列表中的正文", func(t *testing.T) {
		out := request(t, http.MethodGet, "/workbench/contents", "", nil)
		if out.Code != http.StatusOK {
			t.Fatalf("workbench list: %d %s", out.Code, out.Body.String())
		}
		list := projectCollectionRouteData[struct {
			Items []tracking.Content `json:"items"`
		}](t, out.Body.Bytes())
		if len(list.Items) != 1 {
			t.Fatalf("unexpected workbench list: %#v", list.Items)
		}
		checkLegacy(t, list.Items[0])
	})
	t.Run("草稿预览", func(t *testing.T) {
		for _, layout := range []string{"", capability} {
			out := request(t, http.MethodPost, path+"/preview", layout, map[string]int{"expected_revision": draft.Revision})
			if out.Code != http.StatusOK {
				t.Fatalf("preview %d %s", out.Code, out.Body.String())
			}
			preview := projectCollectionRouteData[struct {
				Content tracking.Content `json:"content"`
				Token   string           `json:"preview_token"`
			}](t, out.Body.Bytes())
			if preview.Token == "" {
				t.Fatal("预览票据丢失")
			}
			if layout == "" {
				checkLegacy(t, preview.Content)
			} else {
				checkCanonical(t, preview.Content)
			}
		}
	})
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	publishInput := map[string]any{
		"expected_revision": draft.Revision, "preview_token": preview["preview_token"], "idempotency_key": "layout-compat-publish",
	}
	publish := func(layout string) tracking.Content {
		t.Helper()
		out := request(t, http.MethodPost, path+"/publish", layout, publishInput)
		if out.Code != http.StatusOK {
			t.Fatalf("publish %d %s", out.Code, out.Body.String())
		}
		return projectCollectionRouteData[struct {
			Content tracking.Content `json:"content"`
		}](t, out.Body.Bytes()).Content
	}
	fixed := publish("")
	checkLegacy(t, fixed)
	checkLegacy(t, publish(""))
	checkCanonical(t, publish(capability))
	canonical, err := svc.ReadContent(ctx, fixed.ID, fixed.Version)
	if err != nil {
		t.Fatal(err)
	}
	checkCanonical(t, canonical)

	collection, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{
		Title: "原排版合集", Owner: "owner-a", IdempotencyKey: "layout-compat-collection",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: fixed.ID, ContentVersion: fixed.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectionPreview, err := svc.PreviewProjectCollection(ctx, scope, collection.ID, collection.Revision)
	if err != nil {
		t.Fatal(err)
	}
	collectionVersion, err := svc.PublishProjectCollection(ctx, scope, collection.ID, collection.Revision, collectionPreview.PreviewToken, "layout-compat-collection-publish")
	if err != nil {
		t.Fatal(err)
	}
	versionSuffix := "/versions/" + strconv.Itoa(fixed.Version)
	t.Run("已发布独立和合集阅读", func(t *testing.T) {
		for _, path := range []string{
			path + versionSuffix,
			"/public/contents/" + fixed.ID + versionSuffix,
			"/public/project-collections/" + collection.ID + "/versions/" + strconv.Itoa(collectionVersion.Version) + "/items/0/content",
		} {
			checkLegacy(t, read(t, path, ""))
			checkCanonical(t, read(t, path, capability))
		}
	})
}
