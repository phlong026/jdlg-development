package tracking

import (
	"context"
	"fmt"
	"testing"
)

// Large tenants must not turn one unrelated page into a 422. The in-memory
// fallback lists the original store, filters by the bound organization before
// calling membership hooks, and only then expands the single page.
func TestTeamProjectCollectionListIgnoresUnrelatedVolume(t *testing.T) {
	s, owner, peer, outsider, _ := collectionTeamFixture(t)
	ctx := context.Background()
	own := createCollectionChapter(t, s, owner, "", "本组织共享", "team-volume-root")
	own, err := s.SetProjectCollectionTeamSharing(ctx, owner, own.ID, own.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	now := s.Now()
	if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		for index := 0; index < 30000; index++ {
			other := ProjectCollection{
				ID: fmt.Sprintf("unrelated-team-root-%05d", index), Title: "其他组织合集", Owner: "owner-other",
				Status: "draft", Revision: 1, TeamShared: true, teamOrganizationID: 8,
				CreatorActor: outsider.Actor, CreatedAt: now, UpdatedAt: now,
			}
			if err := r.Insert(projectCollectionRecord(projectCollectionKind, other, now)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	page, err := s.TeamProjectCollections(ctx, peer, "", 1, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != own.ID {
		t.Fatalf("limited page=%+v err=%v", page, err)
	}
}
