package route

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"service/model"
	"service/tracking"
)

func TestProjectCollectionDiscoveryRejectsInvalidMemberFilters(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	viewer := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, _ := newProjectCollectionRouteFixture(t, &viewer)
	for _, query := range []string{"member_id=", "member_id=0", "member_id=-1", "member_id=x", "member_id=9223372036854775808", "member_id=12&member_id=13"} {
		r := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/discover?"+query, nil)
		if r.Code != http.StatusBadRequest {
			t.Errorf("filter %q: status=%d, want 400", query, r.Code)
		}
	}
}

func TestProjectCollectionDiscoveryRouteListsOrganizationPeersAcrossContentOwners(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	viewer := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newProjectCollectionRouteFixtureWithProfiles(t, &viewer, func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		if len(ids) != 1 || (ids[0] != 12 && ids[0] != 11) {
			t.Fatalf("wrong curator identities: %v", ids)
		}
		return map[int64]model.UserProfilePresentation{12: {Nickname: "庭院设计师"}, 11: {Nickname: "施工整理人"}}, nil
	})
	author := tracking.Scope{Tenant: viewer.Tenant, Actor: 12, Owners: []string{"owner-b"}, Manage: true}
	svc.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == viewer.Actor {
			return 7, nil
		}
		return 0, nil
	}
	svc.ResolveCollectionDiscoveryMembers = func(_ context.Context, actor, memberID, afterID int64, _ int) ([]tracking.ProjectCollectionDiscoveryMember, error) {
		if actor == viewer.Actor && afterID < author.Actor && (memberID == 0 || memberID == author.Actor) {
			return []tracking.ProjectCollectionDiscoveryMember{{MemberID: "12", DisplayName: "林设计师"}}, nil
		}
		return nil, nil
	}
	source := publishCollectionRouteContent(t, svc, author, "公开作品", "discovery-route-publish-source")
	ctx := context.Background()
	source.Cover = &tracking.Asset{ID: "discovery-route-cover-000000001", Kind: "image", MIME: "image/jpeg"}
	// Seed the stored record with its server-only creator as well as the test cover.
	payload, err := json.Marshal(struct {
		tracking.Content
		CreatorID int64 `json:"creator_id"`
	}{source, source.CreatorID})
	if err != nil {
		t.Fatal(err)
	}
	at := svc.Now()
	if err := svc.Store.Transaction(ctx, author.Tenant, func(repo tracking.Repository) error {
		for _, row := range []tracking.Record{
			{Kind: "content", ID: source.ID, Owner: source.Owner, At: at, Payload: payload},
			{Kind: "version", ID: source.ID + ":" + strconv.Itoa(source.Version), Owner: source.Owner, At: at, Payload: payload},
		} {
			if err := repo.Put(row); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	coverIndex := 0
	draft, err := svc.SaveProjectCollection(ctx, author, "", tracking.ProjectCollectionDraft{
		Title: "他人公开合集", Owner: author.Owners[0], IdempotencyKey: "discovery-route-create-collection",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: source.Version}}, CoverItemIndex: &coverIndex,
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.PreviewProjectCollection(ctx, author, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.PublishProjectCollection(ctx, author, draft.ID, draft.Revision, preview.PreviewToken, "discovery-route-publish-collection")
	if err != nil {
		t.Fatal(err)
	}

	const endpoint = "/workbench/project-collections/discover"
	r := workbenchRequest(t, router, http.MethodGet, endpoint+"?limit=1&owner=unrelated-owner", nil)
	if r.Code != http.StatusOK {
		t.Fatalf("discovery status=%d body=%s", r.Code, r.Body.String())
	}
	for _, endpoint := range []string{endpoint, "/public/project-collections/" + draft.ID + "/versions/1"} {
		response := workbenchRequest(t, router, http.MethodGet, endpoint, nil)
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"curator_name":"庭院设计师"`) || strings.Contains(response.Body.String(), `"creator_actor"`) {
			t.Fatalf("missing public credit or exposed private identity at %s: %s", endpoint, response.Body.String())
		}
	}
	page := projectCollectionRouteData[tracking.ProjectCollectionDiscoveryPage](t, r.Body.Bytes())
	if page.Scope != "organization" || page.OrganizationID != "7" || len(page.Items) != 1 || page.Items[0].ID != draft.ID || page.Items[0].ItemCount != 1 || page.NextCursor != "" {
		t.Fatalf("wrong visible collections: %#v", page)
	}
	if page.Items[0].AuthorID != "12" || page.Items[0].AuthorName != "林设计师" {
		t.Fatalf("wrong publisher: %#v", page.Items[0])
	}
	if page.Items[0].Cover == nil ||
		page.Items[0].Cover.URL != "/api/v1/miniprogram/tracking/project-collections/"+draft.ID+"/versions/"+strconv.Itoa(published.Version)+"/items/0/media/"+source.Cover.ID+"/cover" {
		t.Fatalf("missing bounded discovery cover: %#v", page.Items[0].Cover)
	}
	for _, tc := range []struct {
		member string
		want   int
	}{{"12", 1}, {"11", 0}, {"99", 0}} {
		r = workbenchRequest(t, router, http.MethodGet, endpoint+"?organization_id=9&member_id="+tc.member, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("member %s: %d %s", tc.member, r.Code, r.Body.String())
		}
		p := projectCollectionRouteData[tracking.ProjectCollectionDiscoveryPage](t, r.Body.Bytes())
		if p.OrganizationID != "7" || len(p.Items) != tc.want || (p.SelectedMember != nil) != (tc.member == "12") {
			t.Fatalf("member %s: %d %s", tc.member, r.Code, r.Body.String())
		}
	}
	r = workbenchRequest(t, router, http.MethodGet, endpoint+"/members?organization_id=9", nil)
	if r.Code != http.StatusOK {
		t.Fatalf("member choices: %d %s", r.Code, r.Body.String())
	}
	members := projectCollectionRouteData[tracking.ProjectCollectionDiscoveryMembersPage](t, r.Body.Bytes())
	if members.OrganizationID != "7" || len(members.Items) != 1 || members.Items[0].MemberID != "12" || members.Items[0].DisplayName != "林设计师" || members.NextCursor != "" {
		t.Fatalf("wrong member choices: %#v", members)
	}
	r = workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/"+draft.ID, nil)
	if r.Code != http.StatusNotFound {
		t.Fatalf("discovery granted access to the other author's private management page: %d %s", r.Code, r.Body.String())
	}
	copied, err := svc.CopyPublishedProjectCollection(ctx, viewer, draft.ID, published.Version, tracking.ProjectCollectionCopyInput{
		Owner: viewer.Owners[0], IdempotencyKey: "copy-organizer-test-001",
	})
	if err != nil {
		t.Fatal(err)
	}
	copyPreview, err := svc.PreviewProjectCollection(ctx, viewer, copied.ID, copied.Revision)
	if err != nil {
		t.Fatal(err)
	}
	copyVersion, err := svc.PublishProjectCollection(ctx, viewer, copied.ID, copied.Revision, copyPreview.PreviewToken, "publish-organizer-copy")
	if err != nil {
		t.Fatal(err)
	}
	directoryPath := "/public/project-collections/" + copied.ID + "/versions/" + strconv.Itoa(copyVersion.Version)
	directory := workbenchRequest(t, router, http.MethodGet, directoryPath, nil)
	if directory.Code != http.StatusOK || projectCollectionRouteData[tracking.PublishedProjectCollection](t, directory.Body.Bytes()).CuratorName != "施工整理人" {
		t.Fatalf("copy lost independent curator: %s", directory.Body.String())
	}
	article := workbenchRequest(t, router, http.MethodGet, directoryPath+"/items/0/content", nil)
	originalAuthor := projectCollectionRouteData[tracking.Content](t, article.Body.Bytes()).Author
	if article.Code != http.StatusOK || originalAuthor == nil || originalAuthor.DisplayName != "庭院设计师" {
		t.Fatalf("copy changed original work author: %s", article.Body.String())
	}
	viewer.Manage = false
	for _, path := range []string{endpoint, endpoint + "/members"} {
		r = workbenchRequest(t, router, http.MethodGet, path, nil)
		if r.Code != http.StatusForbidden {
			t.Fatalf("workspace permission for %s: %d %s", path, r.Code, r.Body.String())
		}
	}
}
