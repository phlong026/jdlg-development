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

// Verify the persisted structure via the workbench list, including each folder's
// own items. A correct aggregate on the root alone would also pass a flat copy.
func copiedCollectionsByTitle(t *testing.T, s *Service, peer Scope, count int) map[string]ProjectCollection {
	t.Helper()
	page, err := s.ProjectCollections(t.Context(), peer, "", 50)
	if err != nil || len(page.Items) != count || page.NextCursor != "" {
		t.Fatalf("copied folders=%d want=%d err=%v", len(page.Items), count, err)
	}
	result := make(map[string]ProjectCollection, count)
	for _, folder := range page.Items {
		if folder.Owner != peer.Owners[0] || folder.CreatorActor != peer.Actor || folder.Status != "draft" ||
			folder.Version != 0 || folder.Revision != 1 || folder.TeamShared || len(folder.Collaborators) != 0 {
			t.Fatalf("unexpected copy state: %+v", folder)
		}
		result[folder.Title] = folder
	}
	return result
}

func TestCopyTeamProjectCollectionPreservesFoldersAndMemberships(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := t.Context()
	shared := publishNativeReferenceContent(t, s, owner, "共用作品", "tree-copy-shared")
	exterior := publishNativeReferenceContent(t, s, owner, "外观", "tree-copy-exterior")
	living := publishNativeReferenceContent(t, s, owner, "客厅", "tree-copy-living")
	root := createCollectionChapter(t, s, owner, "", "案例", "tree-copy-root", shared)
	child := createCollectionChapter(t, s, owner, root.ID, "现代", "tree-copy-child", exterior, shared)
	grandchild := createCollectionChapter(t, s, owner, child.ID, "室内", "tree-copy-grandchild", living, shared)
	empty := createCollectionChapter(t, s, owner, root.ID, "空目录", "tree-copy-empty")
	hidden := createCollectionChapter(t, s, owner, root.ID, "已撤回", "tree-copy-hidden", shared)
	createCollectionChapter(t, s, owner, hidden.ID, "不可见下级", "tree-copy-hidden-child", living)
	published := publishCollectionLevel(t, s, owner, hidden, "tree-copy-hidden-publish")
	if _, err := s.RevokeProjectCollection(ctx, owner, hidden.ID, published.Revision, "撤回", "tree-copy-revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true); err != nil {
		t.Fatal(err)
	}
	original, err := s.TeamProjectCollection(ctx, peer, root.ID)
	if err != nil || len(original.Folders) != 4 {
		t.Fatalf("original folders=%d err=%v", len(original.Folders), err)
	}
	input := ProjectCollectionCopyInput{Owner: peer.Owners[0], IdempotencyKey: "tree-copy-request"}
	copied, err := s.CopyTeamProjectCollection(ctx, peer, root.ID, input)
	if err != nil || copied.ID == root.ID || copied.ChildCount != 2 || copied.DirectCount != 1 || copied.TotalCount != 3 ||
		len(copied.Items) != 1 || copied.Items[0].ContentID != shared.ID {
		t.Fatalf("copy child=%d direct=%d total=%d err=%v", copied.ChildCount, len(copied.Items), copied.TotalCount, err)
	}
	retry, err := s.CopyTeamProjectCollection(ctx, peer, root.ID, input)
	if err != nil || retry.ID != copied.ID || retry.ChildCount != 2 || retry.TotalCount != 3 {
		t.Fatalf("retry=%+v err=%v", retry, err)
	}
	mine := copiedCollectionsByTitle(t, s, peer, 4)
	a, b, c, d := mine[root.Title], mine[child.Title], mine[grandchild.Title], mine[empty.Title]
	if a.ID != copied.ID || a.ParentID != "" || b.ParentID != a.ID || c.ParentID != b.ID || d.ParentID != a.ID ||
		b.ID == child.ID || c.ID == grandchild.ID || d.ID == empty.ID || len(d.Items) != 0 || b.ChildCount != 1 {
		t.Fatalf("copy hierarchy: %+v", mine)
	}
	if mine[original.Folders[1].Title].SortOrder <= mine[original.Folders[2].Title].SortOrder {
		t.Fatal("sibling order was lost")
	}
	for _, pair := range []struct {
		folder ProjectCollection
		first  Content
	}{{b, exterior}, {c, living}} {
		items := pair.folder.Items
		if len(items) != 2 || items[0].ContentID != pair.first.ID || items[1].ContentID != shared.ID ||
			!items[0].Available || !items[0].Copied || !items[1].Available || !items[1].Copied {
			t.Fatalf("items of %s: %+v", pair.folder.Title, items)
		}
	}
	if _, err := s.PreviewProjectCollection(ctx, peer, c.ID, c.Revision); err != nil {
		t.Fatalf("copied child lost source grants: %v", err)
	}
	if _, err := s.ProjectCollection(ctx, owner, c.ID); err == nil {
		t.Fatal("original author can manage copied child")
	}
}

func TestCopyTeamProjectCollectionPreservesEmptySubtreeAndRollsBackTogether(t *testing.T) {
	s, owner, peer, _, _ := collectionTeamFixture(t)
	ctx := t.Context()
	root := createCollectionChapter(t, s, owner, "", "目录模板", "empty-tree-root")
	child := createCollectionChapter(t, s, owner, root.ID, "未填分类", "empty-tree-child")
	createCollectionChapter(t, s, owner, child.ID, "空子类", "empty-tree-grandchild")
	if _, err := s.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true); err != nil {
		t.Fatal(err)
	}
	input := ProjectCollectionCopyInput{Owner: peer.Owners[0], IdempotencyKey: "empty-tree-request"}
	store := s.Store.(*memoryStore)
	s.Store = creationFailStore{base: store, kind: "project_collection_copy"}
	if _, err := s.CopyTeamProjectCollection(ctx, peer, root.ID, input); err == nil || err.Error() != "receipt write failed" {
		t.Fatalf("expected receipt failure after folder inserts, got %v", err)
	}
	s.Store = store
	copiedCollectionsByTitle(t, s, peer, 0)
	copy, err := s.CopyTeamProjectCollection(ctx, peer, root.ID, input)
	if err != nil || copy.ChildCount != 1 || copy.TotalCount != 0 {
		t.Fatalf("copy empty tree: %+v err=%v", copy, err)
	}
	mine := copiedCollectionsByTitle(t, s, peer, 3)
	if mine["未填分类"].ParentID != copy.ID || mine["空子类"].ParentID != mine["未填分类"].ID {
		t.Fatal("empty hierarchy lost")
	}
}
