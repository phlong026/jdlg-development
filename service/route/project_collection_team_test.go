package route

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"service/tracking"
)

// 团队目录响应只包含阅读字段；管理字段或归属不应被顺手带出。
type teamRouteTree struct {
	CollectionID string `json:"collection_id"`
	Title        string `json:"title"`
	ItemCount    int    `json:"item_count"`
	Folders      []struct {
		CollectionID string                           `json:"collection_id"`
		ParentID     string                           `json:"parent_id"`
		Title        string                           `json:"title"`
		Items        []tracking.ProjectCollectionItem `json:"items"`
	} `json:"folders"`
}

type teamRouteSwitch struct {
	Revision   int  `json:"revision"`
	TeamShared bool `json:"team_shared"`
}

func teamRouteScope(actor int64, owner string) tracking.Scope {
	return tracking.Scope{Tenant: "workbench", Actor: actor, Owners: []string{owner}, Manage: true}
}

func TestTeamProjectCollectionRoutesInheritDirectoryAndRevalidateContent(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	mediaDir := t.TempDir()
	t.Setenv("TRACKING_MEDIA_DIR", mediaDir)
	owner := teamRouteScope(11, "owner-a")
	peer := teamRouteScope(12, "owner-b")
	outsider := teamRouteScope(19, "owner-c")
	// 路由夹具在每次请求时读取同一份 scope，切换账号只需替换其身份。
	scope := owner
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	svc.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == owner.Actor || actor == peer.Actor {
			return 7, nil
		}
		return 9, nil
	}
	svc.ResolveCollectionDiscoveryMembers = func(_ context.Context, viewer, member, _ int64, _ int) ([]tracking.ProjectCollectionDiscoveryMember, error) {
		if viewer == peer.Actor && member == owner.Actor {
			return []tracking.ProjectCollectionDiscoveryMember{{MemberID: strconv.FormatInt(member, 10), DisplayName: "作者"}}, nil
		}
		return nil, nil
	}
	ctx := context.Background()

	imageID, videoID := strings.Repeat("t", 32), strings.Repeat("v", 32)
	picture := image.NewGray(image.Rect(0, 0, 640, 480))
	rand.New(rand.NewSource(29)).Read(picture.Pix)
	var imageBytes bytes.Buffer
	if err := jpeg.Encode(&imageBytes, picture, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	for id, data := range map[string][]byte{imageID: imageBytes.Bytes(), videoID: []byte("0123456789abcdef")} {
		if err := os.WriteFile(filepath.Join(mediaDir, id), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, asset := range []tracking.Asset{
		{ID: imageID, Kind: "image", MIME: "image/jpeg", Width: 640, Height: 480, URL: "/api/v1/miniprogram/tracking/media/" + imageID},
		{ID: videoID, Kind: "video", MIME: "video/mp4", Width: 1280, Height: 720, URL: "/api/v1/miniprogram/tracking/media/" + videoID},
	} {
		if err := svc.AddMedia(ctx, owner, asset, "owner-a"); err != nil {
			t.Fatal(err)
		}
	}
	draft, err := svc.SaveContent(ctx, owner, "", tracking.Draft{
		Title: "团队图文", Body: "团队正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a",
		CoverID: imageID, MediaIDs: []string{imageID, videoID},
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, owner, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(ctx, owner, draft.ID, draft.Revision, preview["preview_token"].(string), "team-route-source-publish")
	if err != nil {
		t.Fatal(err)
	}
	source := published["content"].(tracking.Content)
	root, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{
		Title: "团队母合集", Owner: "owner-a", IdempotencyKey: "team-route-root",
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{
		Title: "子目录", Owner: "owner-a", IdempotencyKey: "team-route-child", ParentID: &root.ID,
		Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: source.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{
		Title: "空目录", Owner: "owner-a", IdempotencyKey: "team-route-empty", ParentID: &child.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	switchPath := "/workbench/project-collections/" + root.ID + "/team-sharing"
	contentPath := "/workbench/project-collections/" + root.ID + "/team/folders/" + child.ID +
		"/items/" + source.ID + "/versions/" + strconv.Itoa(source.Version)
	mediaPath := contentPath + "/media/" + imageID

	if missing := workbenchRequest(t, router, http.MethodPost, switchPath, map[string]any{"expected_revision": root.Revision}); missing.Code != http.StatusBadRequest {
		t.Fatalf("missing enabled: %d %s", missing.Code, missing.Body.String())
	}
	if wrongType := workbenchRequest(t, router, http.MethodPost, switchPath, map[string]any{"expected_revision": root.Revision, "enabled": "true"}); wrongType.Code != http.StatusBadRequest {
		t.Fatalf("non-boolean enabled: %d %s", wrongType.Code, wrongType.Body.String())
	}
	if invited := workbenchRequest(t, router, http.MethodPost, switchPath, map[string]any{"expected_revision": root.Revision, "enabled": true}); invited.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", invited.Code, invited.Body.String())
	}
	scope = peer
	if foreign := workbenchRequest(t, router, http.MethodPost, switchPath, map[string]any{"expected_revision": root.Revision, "enabled": false}); foreign.Code < 400 {
		t.Fatalf("peer toggled owner switch: %d %s", foreign.Code, foreign.Body.String())
	}
	scope = owner
	if nested := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/"+child.ID+"/team-sharing", map[string]any{"expected_revision": child.Revision, "enabled": true}); nested.Code < 400 {
		t.Fatalf("child switch accepted: %d %s", nested.Code, nested.Body.String())
	}

	scope = peer
	if treeRec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+root.ID+"/team", nil); treeRec.Code != http.StatusOK {
		t.Fatalf("tree: %d %s", treeRec.Code, treeRec.Body.String())
	} else {
		tree := projectCollectionRouteData[teamRouteTree](t, treeRec.Body.Bytes())
		if tree.CollectionID != root.ID || tree.Title != "团队母合集" || tree.ItemCount != 1 || len(tree.Folders) != 3 {
			t.Fatalf("tree shape: %#v", tree)
		}
		seen := map[string]bool{}
		for _, folder := range tree.Folders {
			seen[folder.CollectionID] = true
			switch folder.CollectionID {
			case root.ID:
				if folder.ParentID != "" || len(folder.Items) != 0 {
					t.Fatalf("root folder: %#v", folder)
				}
			case child.ID:
				if folder.ParentID != root.ID || len(folder.Items) != 1 || folder.Items[0].ContentID != source.ID {
					t.Fatalf("child folder: %#v", folder)
				}
			case empty.ID:
				if folder.ParentID != child.ID || folder.Items == nil || len(folder.Items) != 0 {
					t.Fatalf("empty folder: %#v", folder)
				}
			default:
				t.Fatalf("unknown folder: %#v", folder)
			}
		}
		if !seen[root.ID] || !seen[child.ID] || !seen[empty.ID] {
			t.Fatalf("missing folder: %#v", tree)
		}
		if body := treeRec.Body.String(); strings.Contains(body, "owner_id") || strings.Contains(body, "revision") || strings.Contains(body, "status") {
			t.Fatalf("management fields leaked: %s", body)
		}
	}

	listRec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/team?limit=10&member_id="+strconv.FormatInt(owner.Actor, 10), nil)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), root.ID) || !strings.Contains(listRec.Body.String(), `"team_shared":true`) {
		t.Fatalf("team list: %d %s", listRec.Code, listRec.Body.String())
	}
	for _, query := range []string{"member_id=", "member_id=0", "member_id=-1", "member_id=x", "member_id=12&member_id=13"} {
		if rec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/team?"+query, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("member filter %q: %d %s", query, rec.Code, rec.Body.String())
		}
	}

	contentRec := workbenchRequest(t, router, http.MethodGet, contentPath+"/content", nil)
	if contentRec.Code != http.StatusOK || !strings.Contains(contentRec.Body.String(), "团队正文") || !strings.Contains(contentRec.Body.String(), "/team/folders/"+child.ID) {
		t.Fatalf("content: %d %s", contentRec.Code, contentRec.Body.String())
	}
	if negative := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+root.ID+"/team/folders/"+child.ID+"/items/"+source.ID+"/versions/-1/content", nil); negative.Code != http.StatusNotFound {
		t.Fatalf("negative version: %d %s", negative.Code, negative.Body.String())
	}
	if rootFolder := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+root.ID+"/team/folders/"+root.ID+"/items/"+source.ID+"/versions/"+strconv.Itoa(source.Version)+"/content", nil); rootFolder.Code != http.StatusNotFound {
		t.Fatalf("item outside folder: %d %s", rootFolder.Code, rootFolder.Body.String())
	}

	previewImage := workbenchRequest(t, router, http.MethodGet, mediaPath+"?variant=preview", nil)
	if previewImage.Code != http.StatusOK || !strings.HasPrefix(previewImage.Header().Get("Content-Type"), "image/") ||
		!strings.Contains(previewImage.Header().Get("Cache-Control"), "no-store") || previewImage.Body.Len() == 0 {
		t.Fatalf("preview media: %d %q %q bytes=%d", previewImage.Code, previewImage.Header().Get("Content-Type"), previewImage.Header().Get("Cache-Control"), previewImage.Body.Len())
	}
	head := workbenchRequest(t, router, http.MethodHead, mediaPath, nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 || !strings.Contains(head.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("head media: %d %q bytes=%d", head.Code, head.Header().Get("Cache-Control"), head.Body.Len())
	}
	original := workbenchRequest(t, router, http.MethodGet, mediaPath, nil)
	if original.Code != http.StatusOK || original.Body.Len() != imageBytes.Len() || !strings.Contains(original.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("original media: %d bytes=%d cache=%q", original.Code, original.Body.Len(), original.Header().Get("Cache-Control"))
	}
	if video := workbenchRequest(t, router, http.MethodGet, contentPath+"/media/"+videoID, nil); video.Code != http.StatusOK || video.Body.Len() == 0 {
		t.Fatalf("video media: %d bytes=%d", video.Code, video.Body.Len())
	}

	copyBody := map[string]any{"owner_id": peer.Owners[0], "idempotency_key": "team-route-copy"}
	copiedRec := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/"+root.ID+"/team/copy", copyBody)
	if copiedRec.Code != http.StatusOK {
		t.Fatalf("copy: %d %s", copiedRec.Code, copiedRec.Body.String())
	}
	copied := projectCollectionRouteData[tracking.ProjectCollection](t, copiedRec.Body.Bytes())
	if copied.ID == "" || copied.Owner != peer.Owners[0] || copied.ChildCount != 1 || copied.TotalCount != 1 || copied.DirectCount != 0 || len(copied.Items) != 0 {
		t.Fatalf("copied collection: %#v", copied)
	}
	replayed := workbenchRequest(t, router, http.MethodPost, "/workbench/project-collections/"+root.ID+"/team/copy", copyBody)
	if replayed.Code != http.StatusOK || !strings.Contains(replayed.Body.String(), copied.ID) {
		t.Fatalf("copy replay: %d %s", replayed.Code, replayed.Body.String())
	}

	scope = outsider
	if outsiderTree := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+root.ID+"/team", nil); outsiderTree.Code != http.StatusNotFound {
		t.Fatalf("outsider tree: %d %s", outsiderTree.Code, outsiderTree.Body.String())
	}
	scope = owner
	sharedRec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+root.ID, nil)
	if sharedRec.Code != http.StatusOK {
		t.Fatalf("owner detail: %d %s", sharedRec.Code, sharedRec.Body.String())
	}
	switched := projectCollectionRouteData[teamRouteSwitch](t, sharedRec.Body.Bytes())
	if !switched.TeamShared {
		t.Fatalf("team switch missing from owner detail: %s", sharedRec.Body.String())
	}
	disabled := workbenchRequest(t, router, http.MethodPost, switchPath, map[string]any{"expected_revision": switched.Revision, "enabled": false})
	if disabled.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", disabled.Code, disabled.Body.String())
	}
	scope = peer
	if treeRec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+root.ID+"/team", nil); treeRec.Code != http.StatusNotFound {
		t.Fatalf("old team directory survived disable: %d %s", treeRec.Code, treeRec.Body.String())
	}
	if contentRec := workbenchRequest(t, router, http.MethodGet, contentPath+"/content", nil); contentRec.Code != http.StatusNotFound {
		t.Fatalf("old team content survived disable: %d %s", contentRec.Code, contentRec.Body.String())
	}
	if mediaRec := workbenchRequest(t, router, http.MethodGet, mediaPath, nil); mediaRec.Code != http.StatusNotFound {
		t.Fatalf("old team media survived disable: %d %s", mediaRec.Code, mediaRec.Body.String())
	}
}

func TestTeamProjectCollectionDirectoryRejectsChildAsRoot(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	owner := teamRouteScope(31, "owner-d")
	scope := owner
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	ctx := context.Background()
	svc.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 4, nil }
	svc.ResolveCollectionDiscoveryMembers = func(context.Context, int64, int64, int64, int) ([]tracking.ProjectCollectionDiscoveryMember, error) {
		return []tracking.ProjectCollectionDiscoveryMember{{MemberID: "31"}}, nil
	}
	root, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{Title: "母", Owner: "owner-d", IdempotencyKey: "team-child-root-parent"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{Title: "子", Owner: "owner-d", IdempotencyKey: "team-child-root-child", ParentID: &root.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true); err != nil {
		t.Fatal(err)
	}
	if rec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+root.ID+"/team", nil); rec.Code != http.StatusOK {
		t.Fatalf("root tree: %d %s", rec.Code, rec.Body.String())
	}
	if rec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+child.ID+"/team", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("child used as standalone root: %d %s", rec.Code, rec.Body.String())
	}
}
