package tracking

import (
	"context"
	"testing"
)

func TestTeamProjectCollectionReadPathsRequireWorkbenchAccess(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	source := teamSharedSourceWithMedia(t, s, owner, "team-access")
	root := createCollectionChapter(t, s, owner, "", "权限合集", "team-access-root", source)
	asset := Asset{ID: "team-access-draft-media-001", Kind: "image", MIME: "image/png",
		URL: "/api/v1/miniprogram/tracking/media/team-access-draft-media-001"}
	if err := s.AddMedia(ctx, owner, asset, owner.Owners[0]); err != nil {
		t.Fatal(err)
	}
	draft, err := s.SaveContent(ctx, owner, "", Draft{Title: "归档草稿", Body: "草稿正文", BodyFormat: "plain",
		Owner: root.Owner, Rights: "own", CoverID: asset.ID, MediaIDs: []string{asset.ID}})
	if err != nil {
		t.Fatal(err)
	}
	organized, err := s.OrganizeProjectCollections(ctx, owner, ProjectCollectionOrganizeRequest{
		Items:   []ProjectCollectionItemInput{{ContentID: draft.ID}},
		Changes: []ProjectCollectionChange{{CollectionID: root.ID, ExpectedRevision: root.Revision, Operation: "add"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	root = organized.Collections[0]
	root, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.TeamProjectCollectionItemContent(ctx, peer, root.ID, root.ID, draft.ID, 0); err != nil {
		t.Fatalf("baseline version-zero content: %v", err)
	}
	if _, err = s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, root.ID, draft.ID, 0, asset.ID); err != nil {
		t.Fatalf("baseline version-zero media: %v", err)
	}

	checks := func(name string, scope Scope) []struct {
		name string
		run  func() error
	} {
		return []struct {
			name string
			run  func() error
		}{
			{name + " tree", func() error { _, err := s.TeamProjectCollection(ctx, scope, root.ID); return err }},
			{name + " list", func() error { _, err := s.TeamProjectCollections(ctx, scope, "", 10, 0); return err }},
			{name + " draft content", func() error {
				_, err := s.TeamProjectCollectionItemContent(ctx, scope, root.ID, root.ID, draft.ID, 0)
				return err
			}},
			{name + " draft media", func() error {
				_, err := s.TeamProjectCollectionItemMedia(ctx, scope, root.ID, root.ID, draft.ID, 0, asset.ID)
				return err
			}},
		}
	}
	noManage := peer
	noManage.Manage = false
	for _, check := range checks("no manage", noManage) {
		if check.run() == nil {
			t.Fatalf("%s accepted without workbench permission", check.name)
		}
	}
	s.Config.ContentEnabled = false
	for _, check := range checks("content disabled", peer) {
		if check.run() == nil {
			t.Fatalf("%s accepted while content is disabled", check.name)
		}
	}
}
