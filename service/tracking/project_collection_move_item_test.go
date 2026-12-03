package tracking

import (
	"context"
	"testing"
)

func TestMoveProjectCollectionItemRetainsCopiedRightsAndPrivateMembership(t *testing.T) {
	ctx := context.Background()
	s, author, work, _, original, version := publishedCollectionFixture(t)
	owner := author
	owner.Actor++
	owner.Owners = []string{"collection-copy-owner"}
	source, err := s.CopyPublishedProjectCollection(ctx, owner, original.ID, version.Version, ProjectCollectionCopyInput{Owner: owner.Owners[0], IdempotencyKey: "move-copy-source"})
	if err != nil {
		t.Fatal(err)
	}
	create := func(parent *string, key string) ProjectCollection {
		t.Helper()
		in := collectionInput(source.Owner, key)
		in.ParentID = parent
		c, err := s.SaveProjectCollection(ctx, owner, "", in)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	target := create(&source.ID, "move-copy-child")
	other := create(nil, "move-unrelated")
	private, err := s.SaveContent(ctx, owner, "", Draft{Title: "草稿", Body: "内部", Owner: source.Owner, Rights: "own"})
	if err != nil {
		t.Fatal(err)
	}
	asset := Asset{ID: "move-pdf-id", Kind: "document", MIME: "application/pdf", URL: "/api/v1/miniprogram/tracking/media/move-pdf-id"}
	if err := s.AddMedia(ctx, owner, asset, source.Owner); err != nil {
		t.Fatal(err)
	}
	doc, err := s.SaveContent(ctx, owner, "", Draft{Title: "内部文档", Body: `{"schema":1,"media_id":"move-pdf-id"}`, BodyFormat: "document_v1", Owner: source.Owner, Rights: "own", MediaIDs: []string{asset.ID}})
	if err != nil {
		t.Fatal(err)
	}
	add, err := s.OrganizeProjectCollections(ctx, owner, ProjectCollectionOrganizeRequest{
		Items: []ProjectCollectionItemInput{{ContentID: private.ID}, {ContentID: doc.ID}},
		Changes: []ProjectCollectionChange{
			{CollectionID: source.ID, ExpectedRevision: source.Revision, Operation: "add"},
			{CollectionID: other.ID, ExpectedRevision: other.Revision, Operation: "add"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	source, other = add.Collections[0], add.Collections[1]
	move := func(item Content, destination ProjectCollection) (ProjectCollectionOrganizeResult, error) {
		t.Helper()
		return s.MoveProjectCollectionItem(ctx, owner, source.ID, ProjectCollectionMoveItemInput{ExpectedRevision: source.Revision, TargetID: destination.ID, TargetRevision: destination.Revision, ContentID: item.ID, ContentVersion: &item.Version})
	}
	if _, err := move(private, other); err == nil {
		t.Fatal("unrelated destination accepted a move")
	}
	store := s.Store
	s.Store = failRuleAuditStore{store}
	if _, err := move(work, target); err == nil {
		t.Fatal("move succeeded without an audit receipt")
	}
	s.Store = store
	// Reusing the same revisions below also checks that both writes rolled back.
	for _, item := range []Content{private, doc, work} {
		result, err := move(item, target)
		if err != nil {
			t.Fatal(err)
		}
		source, target = result.Collections[0], result.Collections[1]
	}
	if len(source.Items) != 0 || len(target.Items) != 3 || target.Items[0].ContentVersion != 0 || target.Items[1].Type != "document" || !target.Items[2].Copied {
		t.Fatalf("source=%+v target=%+v", source.Items, target.Items)
	}
	other, err = s.ProjectCollection(ctx, owner, other.ID)
	if err != nil || len(other.Items) != 2 || other.Items[0].ContentID != private.ID {
		t.Fatalf("unrelated membership=%+v err=%v", other, err)
	}
	p, err := s.PreviewProjectCollection(ctx, owner, target.ID, target.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := s.PublishProjectCollection(ctx, owner, target.ID, target.Revision, p.PreviewToken, "move-publish-target")
	if err != nil || len(published.Items) != 1 || published.Items[0].ContentID != work.ID {
		t.Fatalf("published=%+v err=%v", published.Items, err)
	}
	content, err := s.ReadPublishedProjectCollectionItemContent(ctx, target.ID, published.Version, 0)
	if err != nil || content.Owner != work.Owner {
		t.Fatalf("copied source owner=%s err=%v", content.Owner, err)
	}
}

func TestMoveProjectCollectionItemMovesOnlyTheFixedVersion(t *testing.T) {
	ctx := context.Background()
	s, scope, v1, _, source, _ := publishedCollectionFixture(t)
	v2 := v1
	v2.Version++
	v2.Title = "第二版"
	targetIn := collectionInput(source.Owner, "move-historical-child", v1)
	targetIn.ParentID = &source.ID
	target, err := s.SaveProjectCollection(ctx, scope, "", targetIn)
	if err != nil {
		t.Fatal(err)
	}
	// Historical collections can have two fixed versions of the same work.
	if err = s.transaction(ctx, func(r Repository) error {
		c, err := projectCollectionOwned(r, scope, source.ID)
		if err != nil {
			return err
		}
		source = c
		if err := r.Put(record("content", v2.ID, v2.Owner, s.Now(), v2)); err != nil {
			return err
		}
		if err := r.Insert(record("version", contentKey(v2.ID, v2.Version), v2.Owner, s.Now(), v2)); err != nil {
			return err
		}
		fixed := source.Items[0]
		fixed.ContentVersion, fixed.Title = v2.Version, v2.Title
		source.Items = append(source.Items, fixed)
		return r.Put(projectCollectionRecord(projectCollectionKind, source, s.Now()))
	}); err != nil {
		t.Fatal(err)
	}
	// Both already contain V1. Moving V2 must retain the other version on both sides.
	result, err := s.MoveProjectCollectionItem(ctx, scope, source.ID, ProjectCollectionMoveItemInput{ExpectedRevision: source.Revision, TargetID: target.ID, TargetRevision: target.Revision, ContentID: v2.ID, ContentVersion: &v2.Version})
	if err != nil {
		t.Fatal(err)
	}
	src, dst := result.Collections[0], result.Collections[1]
	if len(src.Items) != 1 || src.Items[0].ContentVersion != 1 || len(dst.Items) != 2 || dst.Items[0].ContentVersion != 1 || dst.Items[1].ContentVersion != 2 {
		t.Fatalf("other versions changed: source=%+v target=%+v", src.Items, dst.Items)
	}
	result, err = s.MoveProjectCollectionItem(ctx, scope, source.ID, ProjectCollectionMoveItemInput{ExpectedRevision: src.Revision, TargetID: target.ID, TargetRevision: dst.Revision, ContentID: v1.ID, ContentVersion: &v1.Version})
	if err != nil || result.AffectedCount != 1 || len(result.Collections[0].Items) != 0 || len(result.Collections[1].Items) != 2 || result.Collections[1].Revision != dst.Revision {
		t.Fatalf("existing version was duplicated or reordered: %+v, %v", result, err)
	}
}

func TestMoveProjectCollectionItemCompetingDestinations(t *testing.T) {
	ctx := context.Background()
	s, scope, note, _, source, published := publishedCollectionFixture(t)
	var children []ProjectCollection
	for _, key := range []string{"competing-move-a", "competing-move-b"} {
		in := collectionInput(source.Owner, key)
		in.ParentID = &source.ID
		c, err := s.SaveProjectCollection(ctx, scope, "", in)
		if err != nil {
			t.Fatal(err)
		}
		children = append(children, c)
	}
	start := make(chan struct{})
	results := make(chan error, len(children))
	for _, child := range children {
		go func() {
			<-start
			_, err := s.MoveProjectCollectionItem(ctx, scope, source.ID, ProjectCollectionMoveItemInput{
				ExpectedRevision: published.Revision, TargetID: child.ID, TargetRevision: child.Revision, ContentID: note.ID, ContentVersion: &note.Version,
			})
			results <- err
		}()
	}
	close(start)
	if first, second := <-results, <-results; (first == nil) == (second == nil) {
		t.Fatalf("expected one winning move, got %v and %v", first, second)
	}
	membership := 0
	for _, child := range children {
		c, err := s.ProjectCollection(ctx, scope, child.ID)
		if err != nil {
			t.Fatal(err)
		}
		membership += len(c.Items)
	}
	updated, err := s.ProjectCollection(ctx, scope, source.ID)
	if err != nil || membership != 1 || len(updated.Items) != 0 || updated.Revision != published.Revision+1 {
		t.Fatalf("concurrent move memberships=%d source=%+v err=%v", membership, updated, err)
	}
}
