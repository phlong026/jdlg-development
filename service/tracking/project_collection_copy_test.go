package tracking

import (
	"context"
	"testing"
)

func TestCopyPublishedProjectCollectionKeepsPublicSourcesAndIndependentIdentity(t *testing.T) {
	s, author, first, _, original, published := publishedCollectionFixture(t)
	ctx := context.Background()
	reader := author
	reader.Actor++
	reader.Owners = []string{"copy-owner"}
	input := ProjectCollectionCopyInput{Owner: reader.Owners[0], IdempotencyKey: "request-copy-001"}
	copied, err := s.CopyPublishedProjectCollection(ctx, reader, original.ID, published.Version, input)
	if err != nil || copied.ID == original.ID || copied.Owner != input.Owner || copied.Status != "draft" || copied.Version != 0 || len(copied.Items) != len(published.Items) {
		t.Fatalf("copied=%#v err=%v", copied, err)
	}
	retried, err := s.CopyPublishedProjectCollection(ctx, reader, original.ID, published.Version, input)
	if err != nil || retried.ID != copied.ID {
		t.Fatalf("retry=%#v err=%v", retried, err)
	}
	input.IdempotencyKey = "request-copy-002"
	if _, err = s.CopyPublishedProjectCollection(ctx, reader, copied.ID, 1, input); err == nil {
		t.Fatal("unpublished draft was copyable")
	}
	if _, err = s.ProjectCollection(ctx, author, copied.ID); err == nil {
		t.Fatal("source owner accessed the copied draft")
	}
	loaded, err := s.ProjectCollection(ctx, reader, copied.ID)
	if err != nil || !loaded.Items[0].Available || !loaded.Items[0].Copied || loaded.Items[0].ContentID != first.ID {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	update := collectionInput(input.Owner, "", first)
	update.Title = "我的合集"
	update.ExpectedRevision = copied.Revision
	updated, err := s.SaveProjectCollection(ctx, reader, copied.ID, update)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.PreviewProjectCollection(ctx, reader, copied.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	release, err := s.PublishProjectCollection(ctx, reader, copied.ID, updated.Revision, preview.PreviewToken, "publish-copy-001")
	if err != nil || release.ID != copied.ID || release.Owner != input.Owner || release.Title != "我的合集" {
		t.Fatalf("release=%#v err=%v", release, err)
	}
	directory, err := s.ReadPublishedProjectCollection(ctx, release.ID, release.Version)
	if err != nil || !directory.Items[0].Available {
		t.Fatalf("directory=%#v err=%v", directory, err)
	}
	child, err := s.ReadPublishedProjectCollectionItemContent(ctx, release.ID, release.Version, 0)
	if err != nil || child.Owner != first.Owner || child.ID != first.ID {
		t.Fatalf("child=%#v err=%v", child, err)
	}
	entry, err := s.Enter(ctx, EntryInput{
		Route: projectCollectionReaderRoute, Content: release.ID, Version: release.Version,
		Client: "copy-share-client", Consent: s.Config.ConsentVersion,
	}, reader.Actor)
	if err != nil {
		t.Fatal(err)
	}
	share, err := s.CreateShare(ctx, ShareInput{
		Route: projectCollectionReaderRoute, Content: release.ID, Version: release.Version,
		Channel: "app_message", Key: "copy-share-key-001",
	}, entry.Token, reader.Actor)
	if err != nil {
		t.Fatal(err)
	}
	customer := reader.Actor + 1
	for index, page := range []EntryInput{
		{Route: projectCollectionReaderRoute, Content: release.ID, Version: release.Version},
		{Route: publishedReaderRoute, Content: first.ID, Version: first.Version, CollectionID: release.ID, CollectionVersion: release.Version},
	} {
		page.ShareToken, page.Client, page.Consent = share["share_token"].(string), "copy-recipient", s.Config.ConsentVersion
		recipient, err := s.Enter(ctx, page, customer)
		if err != nil || recipient.Owner != reader.Owners[0] || recipient.CollectionID != page.CollectionID || recipient.Share != share["share_id"] {
			t.Fatalf("route=%s recipient=%#v err=%v", page.Route, recipient, err)
		}
		event := ev(s, recipient, "visit-"+page.Content, "page_view", s.Now())
		event.View = "view-" + page.Content
		if got := accept(t, s, recipient, event); len(got) != 1 || got[0].Status != "accepted" {
			t.Fatalf("route=%s events=%+v", page.Route, got)
		}

		list, err := s.MyVisitors(ctx, reader, reader.Actor, Filter{})
		if err != nil {
			t.Fatal(err)
		}
		customers := myVisitorItems(t, list)
		if len(customers) != 1 || customers[0].Visitor.Key != actorVisitorKey(customer) || customers[0].Views != index+1 {
			t.Fatalf("copy sharer customers after %s=%+v", page.Route, customers)
		}
	}
	for _, want := range []struct {
		scope Scope
		views int
	}{{reader, 2}, {author, 0}} {
		feed, err := s.MyVisitFeed(ctx, want.scope, want.scope.Actor, Filter{})
		if err != nil {
			t.Fatal(err)
		}
		if visits := myVisitFeedItems(t, feed); len(visits) != want.views {
			t.Fatalf("actor=%d visits=%+v want %d", want.scope.Actor, visits, want.views)
		}
	}
	authorCustomers, err := s.MyVisitors(ctx, author, author.Actor, Filter{})
	if err != nil || len(myVisitorItems(t, authorCustomers)) != 0 {
		t.Fatalf("source author customers=%+v err=%v", authorCustomers.Items, err)
	}
	if _, err = s.SaveProjectCollection(ctx, reader, "", collectionInput(input.Owner, "forged-cross-owner", first)); err == nil {
		t.Fatal("arbitrary add or creation gained cross-owner access")
	}
	unchanged, err := s.ReadPublishedProjectCollection(ctx, original.ID, published.Version)
	if err != nil || unchanged.Title != published.Title || len(unchanged.Items) != len(published.Items) {
		t.Fatalf("original=%#v err=%v", unchanged, err)
	}
}
