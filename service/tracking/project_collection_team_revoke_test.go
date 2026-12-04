package tracking

import (
	"context"
	"encoding/json"
	"testing"
)

func teamSharedSourceWithMedia(t *testing.T, s *Service, owner Scope, key string) Content {
	t.Helper()
	ctx := context.Background()
	asset := Asset{ID: key + "-media-001", Kind: "image", MIME: "image/png", Width: 20, Height: 10,
		URL: "/api/v1/miniprogram/tracking/media/" + key + "-media-001"}
	if err := s.AddMedia(ctx, owner, asset, owner.Owners[0]); err != nil {
		t.Fatal(err)
	}
	draft, err := s.SaveContent(ctx, owner, "", Draft{Title: "共享图文", Body: "共享正文", BodyFormat: "plain",
		Owner: owner.Owners[0], Rights: "own", CoverID: asset.ID, MediaIDs: []string{asset.ID}})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.Preview(ctx, owner, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := s.Publish(ctx, owner, draft.ID, draft.Revision, preview["preview_token"].(string), key+"-publish")
	if err != nil {
		t.Fatal(err)
	}
	return published["content"].(Content)
}

func TestTeamSharingClosesOnRevokeRestoreAndDissolve(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	source := teamSharedSourceWithMedia(t, s, owner, "team-revoke")
	root := createCollectionChapter(t, s, owner, "", "共享合集", "team-revoke-root", source)
	root, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, root.ID, source.ID, source.Version, source.Cover.ID); err != nil {
		t.Fatal(err)
	}

	snapshot := publishCollectionLevel(t, s, owner, root, "team-revoke-snapshot")
	revoked, err := s.RevokeProjectCollection(ctx, owner, root.ID, snapshot.Revision, "撤回合集", "team-revoke-collection")
	if err != nil || revoked.TeamShared {
		t.Fatalf("revoked=%+v err=%v", revoked, err)
	}
	if got, err := s.ProjectCollection(ctx, owner, root.ID); err != nil || got.TeamShared {
		t.Fatalf("revoked detail=%+v err=%v", got, err)
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("revoked collection kept team directory")
	}
	if _, err = s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, root.ID, source.ID, source.Version, source.Cover.ID); err == nil {
		t.Fatal("revoked collection kept team media")
	}

	restored, err := s.RestoreProjectCollection(ctx, owner, root.ID, revoked.Revision, "team-restore-collection")
	if err != nil || restored.TeamShared || restored.Status != "draft" {
		t.Fatalf("restored=%+v err=%v", restored, err)
	}
	if _, err = s.ReadPublishedProjectCollection(ctx, root.ID, snapshot.Version); err == nil {
		t.Fatal("restored draft reopened the withdrawn public version")
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("restored draft resurrected team directory")
	}
	if _, err = s.TeamProjectCollectionItemContent(ctx, peer, root.ID, root.ID, source.ID, source.Version); err == nil {
		t.Fatal("restored draft resurrected team content")
	}
	if _, err = s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, root.ID, source.ID, source.Version, source.Cover.ID); err == nil {
		t.Fatal("restored draft resurrected team media")
	}

	restored, err = s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, restored.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, root.ID, source.ID, source.Version, source.Cover.ID); err != nil {
		t.Fatal(err)
	}
	disabled, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, restored.Revision, false)
	if err != nil || disabled.TeamShared {
		t.Fatalf("disabled=%+v err=%v", disabled, err)
	}
	if _, err = s.TeamProjectCollectionItemMedia(ctx, peer, root.ID, root.ID, source.ID, source.Version, source.Cover.ID); err == nil {
		t.Fatal("switch off left old team media readable")
	}
	if _, err = s.DissolveProjectCollection(ctx, owner, root.ID, disabled.Revision); err != nil {
		t.Fatal(err)
	}
	var stored projectCollectionStored
	if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		row, err := r.Get(projectCollectionKind, root.ID)
		if err != nil {
			return err
		}
		return json.Unmarshal(row.Payload, &stored)
	}); err != nil {
		t.Fatal(err)
	}
	if stored.TeamShared || stored.TeamOrganizationID != 0 {
		t.Fatalf("dissolved collection kept team grant: %+v", stored)
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("dissolved collection kept team directory")
	}
}

func TestRestoreLegacyRevokedCollectionClosesTeamGrant(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	source := teamSharedSourceWithMedia(t, s, owner, "team-legacy")
	root := createCollectionChapter(t, s, owner, "", "遗留共享合集", "team-legacy-root", source)
	root, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := publishCollectionLevel(t, s, owner, root, "team-legacy-snapshot")
	revoked, err := s.RevokeProjectCollection(ctx, owner, root.ID, snapshot.Revision, "撤回合集", "team-legacy-revoke")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a record written before revoke learned to clear the grant.
	revoked.TeamShared = true
	revoked.teamOrganizationID = 4
	if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		return r.Put(projectCollectionRecord(projectCollectionKind, revoked, s.Now()))
	}); err != nil {
		t.Fatal(err)
	}
	restored, err := s.RestoreProjectCollection(ctx, owner, root.ID, revoked.Revision, "team-legacy-restore")
	if err != nil || restored.TeamShared {
		t.Fatalf("legacy restore=%+v err=%v", restored, err)
	}
	if _, err = s.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("legacy restore reopened team directory")
	}
	var stored projectCollectionStored
	if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		row, err := r.Get(projectCollectionKind, root.ID)
		if err != nil {
			return err
		}
		return json.Unmarshal(row.Payload, &stored)
	}); err != nil {
		t.Fatal(err)
	}
	if stored.TeamShared || stored.TeamOrganizationID != 0 {
		t.Fatalf("legacy restore kept team grant: %+v", stored)
	}
}
