package route

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"service/tracking"
)

type teamPublishedRoutePage struct {
	Items []struct {
		CollectionID string `json:"collection_id"`
		Version      int    `json:"version"`
		ItemCount    int    `json:"item_count"`
		EntryKind    string `json:"entry_kind"`
		TeamShared   *bool  `json:"team_shared"`
	} `json:"items"`
	NextCursor     string `json:"next_cursor"`
	Scope          string `json:"scope"`
	OrganizationID string `json:"organization_id"`
}

// include_published is a strict opt-in: every other value keeps the live-only
// team contract, while 1 adds the author's current fixed cards.
func TestTeamProjectCollectionRouteIncludePublishedIsOptIn(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	owner := teamRouteScope(11, "owner-published")
	peer := teamRouteScope(12, "owner-published-peer")
	scope := owner
	router, svc := newProjectCollectionRouteFixture(t, &scope)
	svc.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == owner.Actor || actor == peer.Actor {
			return 4, nil
		}
		return 8, nil
	}
	svc.ResolveCollectionDiscoveryMembers = func(_ context.Context, viewer, member, _ int64, _ int) ([]tracking.ProjectCollectionDiscoveryMember, error) {
		if viewer == peer.Actor && member == owner.Actor {
			return []tracking.ProjectCollectionDiscoveryMember{{MemberID: strconv.FormatInt(member, 10), DisplayName: "作者"}}, nil
		}
		return nil, nil
	}
	ctx := context.Background()
	work := publishCollectionRouteContent(t, svc, owner, "公开作品", "team-route-published-source")
	root, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{
		Title: "已发布合集", Owner: owner.Owners[0], IdempotencyKey: "team-route-published-root",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: work.ID, ContentVersion: work.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.PreviewProjectCollection(ctx, owner, root.ID, root.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.PublishProjectCollection(ctx, owner, root.ID, root.Revision, preview.PreviewToken, "team-route-published-publish")
	if err != nil {
		t.Fatal(err)
	}

	scope = peer
	for _, query := range []string{"", "?include_published=0", "?include_published=true", "?include_published=2"} {
		rec := workbenchRequest(t, router, http.MethodGet, "/workbench/project-collections/team"+query, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("legacy query %q: %d %s", query, rec.Code, rec.Body.String())
		}
		page := projectCollectionRouteData[teamPublishedRoutePage](t, rec.Body.Bytes())
		if len(page.Items) != 0 {
			t.Fatalf("legacy query %q leaked a fixed card: %s", query, rec.Body.String())
		}
	}

	rec := workbenchRequest(t, router, http.MethodGet,
		"/workbench/project-collections/team?include_published=1&member_id="+strconv.FormatInt(owner.Actor, 10), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("include_published: %d %s", rec.Code, rec.Body.String())
	}
	page := projectCollectionRouteData[teamPublishedRoutePage](t, rec.Body.Bytes())
	if len(page.Items) != 1 || page.Scope != "organization" || page.OrganizationID != "4" {
		t.Fatalf("include_published page: %s", rec.Body.String())
	}
	item := page.Items[0]
	if item.CollectionID != root.ID || item.Version != published.Version || item.ItemCount != 1 ||
		item.EntryKind != "published_snapshot" || item.TeamShared != nil {
		t.Fatalf("include_published item: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"team_shared":true`) {
		t.Fatalf("published card claimed the live switch: %s", rec.Body.String())
	}
}
