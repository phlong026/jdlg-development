package tracking

import (
	"context"
	"testing"
)

func TestTeamProjectCollectionListPagesMembersAndRejectsEmptyCopy(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	first := createCollectionChapter(t, s, owner, "", "空目录一", "team-page-first")
	second := createCollectionChapter(t, s, owner, "", "空目录二", "team-page-second")
	for _, root := range []ProjectCollection{first, second} {
		if _, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	cursor := ""
	for pageIndex := 0; pageIndex < 2; pageIndex++ {
		page, err := s.TeamProjectCollections(ctx, peer, cursor, 1, owner.Actor)
		if err != nil || len(page.Items) != 1 || page.Items[0].TeamShared != true {
			t.Fatalf("page %d=%+v err=%v", pageIndex, page, err)
		}
		seen[page.Items[0].ID] = true
		cursor = page.NextCursor
	}
	if !seen[first.ID] || !seen[second.ID] {
		t.Fatalf("paged list missed roots: %+v", seen)
	}
	if page, err := s.TeamProjectCollections(ctx, peer, "", 10, owner.Actor+1000); err != nil || len(page.Items) != 0 {
		t.Fatalf("unknown member filter=%+v err=%v", page, err)
	}
	if _, err := s.CopyTeamProjectCollection(ctx, peer, first.ID, ProjectCollectionCopyInput{Owner: peer.Owners[0], IdempotencyKey: "team-empty-copy"}); err == nil {
		t.Fatal("empty team directory was copied")
	}
}

func TestTeamProjectCollectionCopyKeepsOnlyFixedVersionsAndReplays(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := context.Background()
	source := publishNativeReferenceContent(t, s, owner, "固定作品", "team-copy-fixed")
	root := createCollectionChapter(t, s, owner, "", "可复制合集", "team-copy-root", source)
	draft, err := s.SaveContent(ctx, owner, "", Draft{Title: "仅归档草稿", Body: "草稿正文", BodyFormat: "plain", Owner: root.Owner, Rights: "own"})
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
	input := ProjectCollectionCopyInput{Owner: peer.Owners[0], IdempotencyKey: "team-copy-one"}
	copied, err := s.CopyTeamProjectCollection(ctx, peer, root.ID, input)
	if err != nil || copied.Owner != peer.Owners[0] || len(copied.Items) != 1 || copied.Items[0].ContentID != source.ID || !copied.Items[0].Copied {
		t.Fatalf("copy=%+v err=%v", copied, err)
	}
	replayed, err := s.CopyTeamProjectCollection(ctx, peer, root.ID, input)
	if err != nil || replayed.ID != copied.ID || len(replayed.Items) != 1 {
		t.Fatalf("replay=%+v err=%v", replayed, err)
	}
}
