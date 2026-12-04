package tracking

import (
	"context"
	"fmt"
	"testing"
)

func TestTeamProjectCollectionItemContentAndMediaFollowCurrentGrant(t *testing.T) {
	s, owner := fixture(t)
	ctx := context.Background()
	peer, outsider := owner, owner
	peer.Actor, outsider.Actor = 81, 82
	peer.Owners = []string{"peer-owner"}
	s.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == owner.Actor || actor == peer.Actor {
			return 10, nil
		}
		return 20, nil
	}
	s.ResolveCollectionDiscoveryMembers = func(_ context.Context, actor, memberID, afterID int64, limit int) ([]ProjectCollectionDiscoveryMember, error) {
		if actor == peer.Actor && memberID == owner.Actor {
			return []ProjectCollectionDiscoveryMember{{MemberID: fmt.Sprint(owner.Actor)}}, nil
		}
		return nil, nil
	}
	root := createCollectionChapter(t, s, owner, "", "住宅", "team-content-fixture-root")
	child := createCollectionChapter(t, s, owner, root.ID, "一楼", "team-content-fixture-child")
	asset := Asset{ID: "asset-team-content-001", Kind: "image", URL: "/api/v1/miniprogram/tracking/media/asset-team-content-001", MIME: "image/png", Width: 20, Height: 10}
	video := Asset{ID: "asset-team-content-002", Kind: "video", URL: "/api/v1/miniprogram/tracking/media/asset-team-content-002", MIME: "video/mp4", Width: 48, Height: 32}
	for _, a := range []Asset{asset, video} {
		if err := s.AddMedia(ctx, owner, a, owner.Owners[0]); err != nil {
			t.Fatal(err)
		}
	}
	draft, err := s.SaveContent(ctx, owner, "", Draft{Title: "团队笔记", Body: "正文", BodyFormat: "plain", Owner: owner.Owners[0], Rights: "own", CoverID: asset.ID, MediaIDs: []string{asset.ID, video.ID}})
	if err != nil {
		t.Fatal(err)
	}
	published := publishNativeReferenceContent(t, s, owner, "固定版本", "team-content-fixed-original")
	_, err = s.OrganizeProjectCollections(ctx, owner, ProjectCollectionOrganizeRequest{
		Items:   []ProjectCollectionItemInput{{ContentID: draft.ID}, {ContentID: published.ID, ContentVersion: published.Version}},
		Changes: []ProjectCollectionChange{{CollectionID: child.ID, Operation: "add", ExpectedRevision: child.Revision}},
	})
	if err != nil {
		t.Fatal(err)
	}
	read := func(viewer Scope, folder, id string, version int) (Content, error) {
		return s.TeamProjectCollectionItemContent(ctx, viewer, root.ID, folder, id, version)
	}
	deny := func(err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected unavailable team item")
		}
	}
	_, err = read(peer, child.ID, draft.ID, 0)
	deny(err)
	shared, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := read(peer, child.ID, draft.ID, 0)
	if err != nil || got.Body != draft.Body || got.Cover == nil || len(got.Media) != 2 {
		t.Fatalf("team item = %#v, err = %v", got, err)
	}
	for _, a := range append(got.Media, *got.Cover) {
		expected := fmt.Sprintf("/api/v1/miniprogram/workbench/project-collections/%s/team/folders/%s/items/%s/versions/0/media/%s", root.ID, child.ID, draft.ID, a.ID)
		if a.URL != expected {
			t.Fatalf("team asset path = %q, want %q", a.URL, expected)
		}
		source, err := s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, child.ID, draft.ID, 0, a.ID)
		if err != nil || source.ID != a.ID {
			t.Fatalf("authorized team asset = %#v err = %v", source, err)
		}
	}
	for _, check := range []struct {
		scope      Scope
		folder, id string
		version    int
	}{
		{outsider, child.ID, draft.ID, 0}, {peer, root.ID, draft.ID, 0},
		{peer, child.ID, draft.ID, 1}, {peer, child.ID, published.ID, 0},
	} {
		_, err := read(check.scope, check.folder, check.id, check.version)
		deny(err)
	}
	fixed, err := read(peer, child.ID, published.ID, published.Version)
	if err != nil || fixed.Body != published.Body {
		t.Fatalf("fixed snapshot = %#v err = %v", fixed, err)
	}
	_, err = s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, child.ID, published.ID, published.Version, asset.ID)
	deny(err)
	_, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, shared.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, child.ID, draft.ID, 0, asset.ID)
	deny(err)
	_, err = read(peer, child.ID, published.ID, published.Version)
	deny(err)
}
