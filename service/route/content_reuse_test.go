package route

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"service/tracking"
)

func TestWorkbenchReuseShareCreatesOneEditableDraft(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("SHARE_WEB_ENABLED", "true")
	t.Setenv("PUBLIC_SHARE_ORIGIN", "https://www.jiadilingguang.com")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	token := createWorkbenchShare(t, svc, scope)
	share, err := svc.ResolveShareRecord(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	source, err := svc.ReadManagedContent(context.Background(), scope, share.Content, share.Version)
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"source_url": "看看这篇作品 https://www.jiadilingguang.com/share/s/" + token, "owner_id": "owner-a", "rights": "own", "idempotency_key": "reuse-share-once"}
	var copiedID string
	for i := 0; i < 2; i++ {
		response := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", input)
		if response.Code != http.StatusOK {
			t.Fatalf("copy %d: %d %s", i, response.Code, response.Body.String())
		}
		var result struct {
			Data tracking.Content `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		var body tracking.ArticleDocument
		if err := json.Unmarshal([]byte(result.Data.Body), &body); err != nil {
			t.Fatal(err)
		}
		if result.Data.ID == source.ID || result.Data.Status != "draft" || result.Data.Version != 0 || result.Data.BodyFormat != "article_v2" || len(body.Blocks) != 1 || body.Blocks[0].Text != source.Body || result.Data.Title != source.Title {
			t.Fatalf("not an independent complete draft: %#v", result.Data)
		}
		if copiedID != "" && result.Data.ID != copiedID {
			t.Fatal("retry created another copy")
		}
		copiedID = result.Data.ID
	}
	input["rights"] = "authorized"
	if response := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", input); response.Code != http.StatusConflict {
		t.Fatalf("same key with changed rights: %d %s", response.Code, response.Body.String())
	}
	unchanged, err := svc.ReadContent(context.Background(), source.ID, source.Version)
	if err != nil || unchanged.Body != source.Body || unchanged.Status != "published" {
		t.Fatalf("source changed: %#v %v", unchanged, err)
	}
}

func TestWorkbenchReuseRejectsNativeUnknownForeignAndRevokedSources(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("SHARE_WEB_ENABLED", "true")
	t.Setenv("PUBLIC_SHARE_ORIGIN", "https://www.jiadilingguang.com")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	token := createWorkbenchShare(t, svc, scope)
	validLink := "https://www.jiadilingguang.com/share/s/" + token
	for _, tc := range []struct {
		name, link string
		status     int
		message    string
	}{
		{"native", "#小程序://甲第灵光/upYS35rKSnsY3ct", http.StatusUnprocessableEntity, "微信中打开"},
		{"foreign host", "https://example.com/share/s/" + token, http.StatusBadRequest, "本站"},
		{"userinfo", "https://www.jiadilingguang.com@example.com/share/s/" + token, http.StatusBadRequest, "本站"},
		{"unknown", "https://www.jiadilingguang.com/share/s/unknown-share-token", http.StatusNotFound, ""},
		{"ambiguous", validLink + " " + validLink, http.StatusBadRequest, "一条"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", map[string]any{"source_url": tc.link, "owner_id": "owner-a", "rights": "own", "idempotency_key": "reuse-rejected-link"})
			if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.message) {
				t.Fatalf("%d %s", response.Code, response.Body.String())
			}
		})
	}
	input := map[string]any{"source_url": validLink, "owner_id": "owner-b", "rights": "authorized", "idempotency_key": "reuse-foreign-source"}
	scope.Owners = []string{"owner-b"}
	if response := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", input); response.Code != http.StatusNotFound {
		t.Fatalf("foreign copy = %d %s", response.Code, response.Body.String())
	}
	scope.Owners = []string{"owner-a"}
	input["owner_id"] = "owner-a"
	share, _ := svc.ResolveShareRecord(context.Background(), token)
	content, _ := svc.ReadContent(context.Background(), share.Content, share.Version)
	if _, err := svc.Revoke(context.Background(), scope, content.ID, content.Revision, "owner withdrawal", "reuse-revoke-test"); err != nil {
		t.Fatal(err)
	}
	if response := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", input); response.Code != http.StatusNotFound {
		t.Fatalf("revoked copy = %d %s", response.Code, response.Body.String())
	}
}

func TestWorkbenchReuseRemainsBehindWorkbenchGate(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "false")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newWorkbenchHandlerFixture(t, &scope)
	response := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", map[string]any{})
	if response.Code != http.StatusForbidden {
		t.Fatalf("disabled = %d %s", response.Code, response.Body.String())
	}
}

func TestWorkbenchReusePreservesStructuredBodyMediaAndSource(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("SHARE_WEB_ENABLED", "true")
	t.Setenv("PUBLIC_SHARE_ORIGIN", "https://www.jiadilingguang.com")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a", "owner-b"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	ctx := context.Background()
	asset := tracking.Asset{ID: "reuse-image-one", Kind: "image", URL: "/api/v1/miniprogram/tracking/media/reuse-image-one", MIME: "image/jpeg", Width: 1200, Height: 900}
	if err := svc.AddMedia(ctx, scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	cover := asset
	cover.ID, cover.URL = "reuse-cover-one", "/api/v1/miniprogram/tracking/media/reuse-cover-one"
	if err := svc.AddMedia(ctx, scope, cover, "owner-a"); err != nil {
		t.Fatal(err)
	}
	mediaIDs := []string{asset.ID}
	blocks := []tracking.ArticleBlock{{Kind: "image", MediaID: asset.ID}}
	// A full fifty-image body plus an independent cover must remain copyable
	// without counting the separate cover against the fifty body-asset limit.
	for i := 1; i < 50; i++ {
		next := asset
		next.ID = fmt.Sprintf("reuse-image-%03d", i)
		next.URL = "/api/v1/miniprogram/tracking/media/" + next.ID
		if err := svc.AddMedia(ctx, scope, next, "owner-a"); err != nil {
			t.Fatal(err)
		}
		mediaIDs = append(mediaIDs, next.ID)
		blocks = append(blocks, tracking.ArticleBlock{Kind: "image", MediaID: next.ID})
	}
	blocks = append(blocks, tracking.ArticleBlock{Kind: "paragraph", Text: "第一段🙂\n\n最后一段完整保留。"})
	body, _ := json.Marshal(tracking.ArticleDocument{Schema: 1, Presentation: "gallery", Blocks: blocks})
	source, err := svc.SaveContent(ctx, scope, "", tracking.Draft{Title: "图文来源", Body: string(body), BodyFormat: "article_v2", Rights: "authorized", Owner: "owner-a", CoverID: cover.ID, MediaIDs: mediaIDs, Tags: []string{"设计"}, SourceURL: "https://example.com/original", SourceNote: "原作者授权"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, scope, source.ID, source.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Publish(ctx, scope, source.ID, source.Revision, preview["preview_token"].(string), "publish-reuse-gallery"); err != nil {
		t.Fatal(err)
	}
	entry, err := svc.Enter(ctx, tracking.EntryInput{Route: trackingReaderRoute, Content: source.ID, Version: 1, Client: "reuse-gallery-client", Consent: "v1"}, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	share, err := svc.CreateShare(ctx, tracking.ShareInput{Route: entry.Route, Content: entry.Content, Version: entry.Version, Channel: "app_message", Key: "share-reuse-gallery"}, entry.Token, scope.Actor)
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"source_url": "https://www.jiadilingguang.com/share/s/" + share["share_token"].(string), "owner_id": "owner-a", "rights": "authorized", "idempotency_key": "copy-reuse-gallery"}
	recorder := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", input)
	if recorder.Code != http.StatusOK {
		t.Fatalf("%d %s", recorder.Code, recorder.Body.String())
	}
	var result struct {
		Data tracking.Content `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	copy := result.Data
	if copy.Body != source.Body || copy.BodyFormat != source.BodyFormat || len(copy.Media) != len(source.Media) || copy.Media[0].ID != source.Media[0].ID || copy.Cover == nil || copy.Cover.ID != cover.ID || copy.SourceURL != source.SourceURL || copy.SourceNote != source.SourceNote || len(copy.Tags) != 1 || copy.Tags[0] != "设计" {
		t.Fatalf("copy lost source fields: %#v", copy)
	}
	for i, media := range source.Media {
		if copy.Media[i].ID != media.ID {
			t.Fatal("media order or reference changed")
		}
	}
	input["owner_id"] = "owner-b"
	if recorder := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", input); recorder.Code != http.StatusForbidden {
		t.Fatalf("cross-owner copy: %d %s", recorder.Code, recorder.Body.String())
	}
	input["owner_id"], input["idempotency_key"] = "owner-a", ""
	if recorder := workbenchRequest(t, router, http.MethodPost, "/workbench/reuse-content", input); recorder.Code != http.StatusBadRequest {
		t.Fatalf("missing idempotency key: %d", recorder.Code)
	}
}
