package tracking

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func seedTeamCopyLimitRoot(t *testing.T, s *Service, owner Scope, count int) ProjectCollection {
	t.Helper()
	ctx := context.Background()
	now := s.Now()
	root := ProjectCollection{
		ID: fmt.Sprintf("copy-limit-root-%d", count), Title: "复制上限合集", Owner: owner.Owners[0],
		Status: "draft", Revision: 1, TeamShared: true, teamOrganizationID: 4,
		CreatorActor: owner.Actor, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		for index := 0; index < count; index++ {
			id := fmt.Sprintf("copy-limit-source-%d-%04d", count, index)
			source := Content{
				ID: id, Version: 1, Revision: 1, Title: "固定作品", Type: "article", Status: "published",
				Owner: owner.Owners[0], Body: "正文", BodyFormat: "plain", PublishedAt: &now,
			}
			if err := r.Put(record("content", id, owner.Owners[0], now, source)); err != nil {
				return err
			}
			if err := r.Put(record("version", contentKey(id, source.Version), owner.Owners[0], now, source)); err != nil {
				return err
			}
			root.Items = append(root.Items, ProjectCollectionItem{
				Type: "article", RouteKey: publishedReaderRoute, ContentID: id, ContentVersion: source.Version,
				Title: source.Title, Available: true,
			})
		}
		return r.Insert(projectCollectionRecord(projectCollectionKind, root, now))
	}); err != nil {
		t.Fatal(err)
	}
	return root
}

func countTrackingKind(t *testing.T, s *Service, kind string) int {
	t.Helper()
	count := 0
	if err := s.Store.Transaction(context.Background(), s.Config.Tenant, func(r Repository) error {
		rows, err := r.List(kind)
		count = len(rows)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestCopyTeamProjectCollectionEnforcesItemLimitAtomically(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	allowed := seedTeamCopyLimitRoot(t, s, owner, MaxProjectCollectionItems)
	copied, err := s.CopyTeamProjectCollection(ctx, peer, allowed.ID, ProjectCollectionCopyInput{
		Owner: peer.Owners[0], IdempotencyKey: "team-copy-limit-500",
	})
	if err != nil || len(copied.Items) != MaxProjectCollectionItems {
		t.Fatalf("copy at limit=%d err=%v", len(copied.Items), err)
	}

	tooLarge := seedTeamCopyLimitRoot(t, s, owner, MaxProjectCollectionItems+1)
	collectionsBefore := countTrackingKind(t, s, projectCollectionKind)
	requestsBefore := countTrackingKind(t, s, "project_collection_copy")
	_, err = s.CopyTeamProjectCollection(ctx, peer, tooLarge.ID, ProjectCollectionCopyInput{
		Owner: peer.Owners[0], IdempotencyKey: "team-copy-limit-501",
	})
	var clientError *Error
	if err == nil || !errors.As(err, &clientError) || clientError.Status != 400 {
		t.Fatalf("copy over limit err=%v", err)
	}
	if collectionsAfter := countTrackingKind(t, s, projectCollectionKind); collectionsAfter != collectionsBefore {
		t.Fatalf("rejected copy created a draft: before=%d after=%d", collectionsBefore, collectionsAfter)
	}
	if requestsAfter := countTrackingKind(t, s, "project_collection_copy"); requestsAfter != requestsBefore {
		t.Fatalf("rejected copy created an idempotency record: before=%d after=%d", requestsBefore, requestsAfter)
	}
	if _, err = s.CopyTeamProjectCollection(ctx, peer, tooLarge.ID, ProjectCollectionCopyInput{
		Owner: peer.Owners[0], IdempotencyKey: "team-copy-limit-501",
	}); err == nil {
		t.Fatal("rejected copy was accepted on retry")
	}
}
