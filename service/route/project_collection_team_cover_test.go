package route

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"service/tracking"
)

func TestTeamProjectCollectionCoverUsesCurrentGrantAndExactVersion(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	owner, peer, outsider := teamRouteScope(11, "owner-a"), teamRouteScope(12, "owner-b"), teamRouteScope(19, "owner-c")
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
			return []tracking.ProjectCollectionDiscoveryMember{{MemberID: strconv.FormatInt(member, 10)}}, nil
		}
		return nil, nil
	}
	sources := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = sources, cache
	addImage := func(letter string, shade byte) string {
		t.Helper()
		id := strings.Repeat(letter, 32)
		asset := tracking.Asset{ID: id, Kind: "image", MIME: "image/jpeg", URL: "/api/v1/miniprogram/tracking/media/" + id}
		if err := svc.AddMedia(t.Context(), owner, asset, owner.Owners[0]); err != nil {
			t.Fatal(err)
		}
		img := image.NewGray(image.Rect(0, 0, 640, 500))
		for i := range img.Pix {
			img.Pix[i] = shade
		}
		var original bytes.Buffer
		if err := jpeg.Encode(&original, img, nil); err != nil {
			t.Fatal(err)
		}
		if err := sources.Put(t.Context(), owner.Tenant, id, original.Bytes(), asset.MIME); err != nil {
			t.Fatal(err)
		}
		return id
	}
	selected, bodyImage := addImage("c", 32), addImage("f", 224)
	input := tracking.Draft{
		Title: "团队笔记", Body: "团队正文", BodyFormat: "plain", Rights: "own", Owner: owner.Owners[0],
		CoverID: selected, MediaIDs: []string{bodyImage},
	}
	draft, err := svc.SaveContent(t.Context(), owner, "", input)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(t.Context(), owner, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(t.Context(), owner, draft.ID, draft.Revision, preview["preview_token"].(string), "team-cover-publish")
	if err != nil {
		t.Fatal(err)
	}
	fixed := published["content"].(tracking.Content)
	draft, err = svc.SaveContent(t.Context(), owner, "", input)
	if err != nil {
		t.Fatal(err)
	}
	root, err := svc.SaveProjectCollection(t.Context(), owner, "", tracking.ProjectCollectionDraft{
		Title: "团队合集", Owner: owner.Owners[0], IdempotencyKey: "team-cover-root",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: fixed.ID, ContentVersion: fixed.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	organized, err := svc.OrganizeProjectCollections(t.Context(), owner, tracking.ProjectCollectionOrganizeRequest{
		Items:   []tracking.ProjectCollectionItemInput{{ContentID: draft.ID}},
		Changes: []tracking.ProjectCollectionChange{{CollectionID: root.ID, ExpectedRevision: root.Revision, Operation: "add"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	root, err = svc.SetProjectCollectionTeamSharing(t.Context(), owner, root.ID, organized.Collections[0].Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	itemPath := "/workbench/project-collections/" + root.ID + "/team/folders/" + root.ID + "/items/"
	coverPath := func(id string, version int) string {
		return itemPath + id + "/versions/" + strconv.Itoa(version) + "/cover"
	}
	read := func(path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		out := workbenchRequest(t, router, http.MethodGet, path, nil)
		if out.Code != status || out.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("cover %s = %d, want %d, cache = %q", path, out.Code, status, out.Header().Get("Cache-Control"))
		}
		return out
	}
	checkPicture := func(out *httptest.ResponseRecorder, shade uint8) {
		t.Helper()
		img, err := jpeg.Decode(out.Body)
		if err != nil || img.Bounds().Size() != image.Pt(480, 480) || out.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("expected bounded JPEG, got %v", err)
		}
		r, _, _, _ := img.At(200, 200).RGBA()
		if delta := int(r>>8) - int(shade); delta > 3 || delta < -3 {
			t.Fatalf("cover shade = %d, want %d", r>>8, shade)
		}
	}
	scope = peer
	draftPath, fixedPath := coverPath(draft.ID, 0), coverPath(fixed.ID, fixed.Version)
	checkPicture(read(draftPath, http.StatusOK), 32)
	checkPicture(read(fixedPath, http.StatusOK), 32)
	read(coverPath(fixed.ID, 0), http.StatusNotFound)
	read(coverPath(draft.ID, -1), http.StatusNotFound)
	read(coverPath(fixed.ID, fixed.Version+1), http.StatusNotFound)

	input.CoverID, input.Revision = "", draft.Revision
	if _, err = svc.SaveContent(t.Context(), owner, draft.ID, input); err != nil {
		t.Fatal(err)
	}
	checkPicture(read(draftPath, http.StatusOK), 224)
	checkPicture(read(fixedPath, http.StatusOK), 32)
	reads := sources.gets + cache.gets
	scope = outsider
	read(draftPath, http.StatusNotFound)
	if _, err = svc.SetProjectCollectionTeamSharing(t.Context(), owner, root.ID, root.Revision, false); err != nil {
		t.Fatal(err)
	}
	scope = peer
	read(draftPath, http.StatusNotFound)
	read(fixedPath, http.StatusNotFound)
	if sources.gets+cache.gets != reads {
		t.Fatal("access denial touched private storage")
	}
}
