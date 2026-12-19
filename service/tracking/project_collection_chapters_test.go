package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func createCollectionChapter(t *testing.T, svc *Service, scope Scope, parent, title, key string, works ...Content) ProjectCollection {
	t.Helper()
	input := collectionInput(scope.Owners[0], key, works...)
	input.ParentID, input.Title = &parent, title
	folder, err := svc.SaveProjectCollection(context.Background(), scope, "", input)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func publishCollectionLevel(t *testing.T, svc *Service, scope Scope, folder ProjectCollection, key string) PublishedProjectCollection {
	t.Helper()
	ctx := context.Background()
	preview, err := svc.PreviewProjectCollection(ctx, scope, folder.ID, folder.Revision)
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.PublishProjectCollection(ctx, scope, folder.ID, folder.Revision, preview.PreviewToken, key)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestChapterPublicationKeepsSelectedHierarchySnapshot(t *testing.T) {
	svc, scope := fixture(t)
	ctx := context.Background()
	rootWork := publishNativeReferenceContent(t, svc, scope, "原本级", "book-old-root")
	exterior := publishNativeReferenceContent(t, svc, scope, "立面", "book-exterior")
	living := publishNativeReferenceContent(t, svc, scope, "客厅", "book-living")
	excluded := publishNativeReferenceContent(t, svc, scope, "未选目录", "book-excluded")
	asset := Asset{ID: "book-private-pdf", Kind: "document", MIME: "application/pdf", URL: "/api/v1/miniprogram/tracking/media/book-private-pdf"}
	if err := svc.AddMedia(ctx, scope, asset, scope.Owners[0]); err != nil {
		t.Fatal(err)
	}
	private, err := svc.SaveContent(ctx, scope, "", Draft{Title: "私有预算", Body: `{"schema":1,"media_id":"book-private-pdf"}`,
		BodyFormat: "document_v1", Owner: scope.Owners[0], Rights: "own", MediaIDs: []string{asset.ID}})
	if err != nil {
		t.Fatal(err)
	}
	root := createCollectionChapter(t, svc, scope, "", "乡墅案例精选", "book-root", rootWork)
	first := createCollectionChapter(t, svc, scope, root.ID, "建筑外观", "book-first", exterior, private)
	_ = createCollectionChapter(t, svc, scope, root.ID, "内部资料", "book-sibling", excluded)
	grandchild := createCollectionChapter(t, svc, scope, first.ID, "客厅风格", "book-grandchild", living, exterior)
	legacy := publishCollectionLevel(t, svc, scope, root, "book-legacy-card")

	selection := []string{grandchild.ID, first.ID}
	preview, err := svc.PreviewProjectCollectionChapters(ctx, scope, root.ID, legacy.Revision, selection)
	if err != nil {
		t.Fatal(err)
	}
	wantChapters := []ProjectCollectionChapter{{Title: "客厅风格", Start: 0, Count: 2}, {Title: "建筑外观", Start: 2, Count: 1}}
	if !reflect.DeepEqual(preview.Chapters, wantChapters) || len(preview.Collection.Items) != 3 || preview.ExcludedCount != 1 {
		t.Fatalf("preview chapters=%#v items=%#v", preview.Chapters, preview.Collection.Items)
	}
	if _, err := svc.PublishProjectCollection(ctx, scope, root.ID, legacy.Revision, preview.PreviewToken, "invalid-flat-confirm"); err == nil {
		t.Fatal("chapter preview accepted by the flat publish endpoint")
	}
	book, err := svc.PublishProjectCollectionChapters(ctx, scope, root.ID, legacy.Revision, preview.PreviewToken, "book-publish")
	if err != nil {
		t.Fatal(err)
	}
	if book.Layout != "chapters" || book.Version != legacy.Version+1 || !reflect.DeepEqual(book.Chapters, wantChapters) ||
		book.Items[0].ContentID != living.ID || book.Items[1].ContentID != exterior.ID || book.Items[2].ContentID != exterior.ID {
		t.Fatalf("book=%#v", book)
	}
	if err := svc.readTransaction(ctx, func(r Repository) error {
		stored, err := decode[publishedProjectCollectionStored](r, projectCollectionVersionKind, projectCollectionVersionKey(root.ID, book.Version))
		if err == nil && stored.Status != projectCollectionChapterVersionStatus {
			t.Fatal("a pre-chapter server could serve the book without checking chapter revocation")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	draft, err := svc.ProjectCollection(ctx, scope, root.ID)
	if err != nil || len(draft.Items) != 1 || draft.Items[0].ContentID != rootWork.ID {
		t.Fatalf("book publication changed the current-level draft: %#v %v", draft.Items, err)
	}
	edit := collectionInput(scope.Owners[0], "", excluded, living)
	edit.Title, edit.ExpectedRevision, edit.ParentID = "新风格名称", grandchild.Revision, &root.ID
	if _, err := svc.SaveProjectCollection(ctx, scope, grandchild.ID, edit); err != nil {
		t.Fatal(err)
	}
	read, err := svc.ReadPublishedProjectCollection(ctx, root.ID, book.Version)
	if err != nil || !reflect.DeepEqual(read.Chapters, wantChapters) || read.Items[0].ContentID != living.ID {
		t.Fatalf("saved chapter edits changed the old book: %#v %v", read, err)
	}
	// The published order puts the child before its parent. Moving and renaming
	// it afterwards must not change the directory that another designer copies.
	reader := scope
	reader.Actor++
	reader.Owners = []string{"book-reader"}
	input := ProjectCollectionCopyInput{Owner: reader.Owners[0], IdempotencyKey: "book-copy-draft"}
	copied, err := svc.CopyPublishedProjectCollection(ctx, reader, root.ID, book.Version, input)
	if err != nil || len(copied.Items) != 0 || copied.ChildCount != 1 || copied.TotalCount != 2 {
		t.Fatalf("chapter copy: child=%d direct=%d total=%d err=%v", copied.ChildCount, len(copied.Items), copied.TotalCount, err)
	}
	replay, err := svc.CopyPublishedProjectCollection(ctx, reader, root.ID, book.Version, input)
	if err != nil || replay.ID != copied.ID || replay.ChildCount != 1 || replay.TotalCount != 2 {
		t.Fatalf("chapter replay: %+v err=%v", replay, err)
	}
	mine := copiedCollectionsByTitle(t, svc, reader, 3)
	parent, nested := mine[first.Title], mine[grandchild.Title]
	if parent.ParentID != copied.ID || nested.ParentID != parent.ID || len(parent.Items) != 1 ||
		parent.Items[0].ContentID != exterior.ID || len(nested.Items) != 2 || nested.Items[0].ContentID != living.ID ||
		nested.Items[1].ContentID != exterior.ID || !nested.Items[1].Copied || !nested.Items[1].Available {
		t.Fatalf("copied unexpected chapters or works: %+v", mine)
	}
	old, err := svc.ReadPublishedProjectCollection(ctx, root.ID, legacy.Version)
	if err != nil || old.Layout != "" || len(old.Items) != 1 || old.Items[0].ContentID != rootWork.ID {
		t.Fatalf("historical flat card changed: %#v %v", old, err)
	}
	route, err := svc.OpenPublishedProjectCollectionItem(ctx, root.ID, book.Version, 2)
	path, _ := route["path"].(string)
	if err != nil || !strings.Contains(path, "item_position=2") || !strings.Contains(path, "content_id="+exterior.ID) {
		t.Fatalf("chapter position did not resolve to the root snapshot: %#v %v", route, err)
	}
	if _, err := svc.RevokeProjectCollection(ctx, scope, root.ID, book.Revision, "撤回本册", "book-revoke-root"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReadPublishedProjectCollection(ctx, root.ID, book.Version); !errors.Is(err, ErrProjectCollectionWithdrawn) {
		t.Fatalf("book revocation result: %v", err)
	}
}

func TestChapterPublicationRequiresCurrentAuthorizedSelection(t *testing.T) {
	svc, scope := fixture(t)
	ctx := context.Background()
	work := publishNativeReferenceContent(t, svc, scope, "允许公开", "book-authorized-source")
	root := createCollectionChapter(t, svc, scope, "", "总册", "book-auth-root")
	selected := createCollectionChapter(t, svc, scope, root.ID, "甲章", "book-auth-a", work)
	other := createCollectionChapter(t, svc, scope, "", "我的其他合集", "book-auth-unrelated", work)
	foreign := scope
	foreign.Actor++
	foreignFolder := createCollectionChapter(t, svc, foreign, "", "同归属他人私有目录", "book-auth-foreign", work)
	empty := createCollectionChapter(t, svc, scope, root.ID, "空章", "book-auth-empty")
	for _, ids := range [][]string{nil, {root.ID}, {other.ID}, {foreignFolder.ID}, {selected.ID, selected.ID}, {empty.ID}} {
		if _, err := svc.PreviewProjectCollectionChapters(ctx, scope, root.ID, root.Revision, ids); err == nil {
			t.Fatalf("accepted unavailable chapter selection %v", ids)
		}
	}
	preview, err := svc.PreviewProjectCollectionChapters(ctx, scope, root.ID, root.Revision, []string{selected.ID})
	if err != nil {
		t.Fatal(err)
	}
	edit := collectionInput(scope.Owners[0], "", work)
	edit.Title, edit.ExpectedRevision = "预览后改名", selected.Revision
	if _, err = svc.SaveProjectCollection(ctx, scope, selected.ID, edit); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishProjectCollectionChapters(ctx, scope, root.ID, root.Revision, preview.PreviewToken, "book-auth-stale"); err == nil {
		t.Fatal("accepted a chapter that changed after preview")
	}
	confirmed, err := svc.PreviewProjectCollectionChapters(ctx, scope, root.ID, root.Revision, []string{selected.ID})
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.PublishProjectCollectionChapters(ctx, scope, root.ID, root.Revision, confirmed.PreviewToken, "book-auth-publish")
	if err != nil || published.Version != 1 {
		t.Fatalf("publish empty-root book: %#v %v", published, err)
	}
	retry, err := svc.PublishProjectCollectionChapters(ctx, scope, root.ID, root.Revision, confirmed.PreviewToken, "book-auth-publish")
	if err != nil || retry.Version != published.Version {
		t.Fatalf("idempotent retry=%#v err=%v", retry, err)
	}
	if _, err := svc.PublishProjectCollectionChapters(ctx, scope, root.ID, root.Revision, preview.PreviewToken, "book-auth-publish"); err == nil {
		t.Fatal("a different preview reused an idempotency key")
	}
}

func TestChapterPublicationHidesWithdrawnChapterAfterRestore(t *testing.T) {
	svc, scope := fixture(t)
	ctx := context.Background()
	firstWork := publishNativeReferenceContent(t, svc, scope, "保密旧作品", "book-hide-old-work")
	secondWork := publishNativeReferenceContent(t, svc, scope, "可读作品", "book-keep-work")
	firstWork.Cover = &Asset{ID: "book-cover-hidden", Kind: "image", URL: "/api/v1/miniprogram/tracking/media/book-cover-hidden"}
	secondWork.Cover = &Asset{ID: "book-cover-keep", Kind: "image", URL: "/api/v1/miniprogram/tracking/media/book-cover-keep"}
	if err := svc.Store.Transaction(ctx, svc.Config.Tenant, func(r Repository) error {
		for _, work := range []Content{firstWork, secondWork} {
			if err := r.Put(record("version", contentKey(work.ID, work.Version), work.Owner, svc.Now(), work)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	root := createCollectionChapter(t, svc, scope, "", "章节整册", "book-hide-root")
	first := createCollectionChapter(t, svc, scope, root.ID, "旧章名", "book-hide-first", firstWork)
	second := createCollectionChapter(t, svc, scope, root.ID, "保留章节", "book-hide-second", secondWork)
	firstPublic := publishCollectionLevel(t, svc, scope, first, "book-first-old-card")
	preview, err := svc.PreviewProjectCollectionChapters(ctx, scope, root.ID, root.Revision, []string{first.ID, second.ID})
	if err != nil {
		t.Fatal(err)
	}
	book, err := svc.PublishProjectCollectionChapters(ctx, scope, root.ID, root.Revision, preview.PreviewToken, "book-hide-confirm")
	if err != nil {
		t.Fatal(err)
	}
	checkHidden := func() {
		t.Helper()
		result, err := svc.ReadPublishedProjectCollection(ctx, root.ID, book.Version)
		if err != nil || len(result.Chapters) != 1 || result.Chapters[0].Start != 1 || len(result.Items) != 2 ||
			result.Items[0].Available || result.Items[0].ContentID != "" || !result.Items[1].Available {
			t.Fatalf("revoked chapter remained readable or changed other positions: %#v %v", result, err)
		}
		raw, _ := json.Marshal(result)
		if strings.Contains(string(raw), "旧章名") || strings.Contains(string(raw), firstWork.ID) {
			t.Fatalf("revoked chapter exposed old titles or identifiers: %s", raw)
		}
		if _, err := svc.ReadPublishedProjectCollectionItemContent(ctx, root.ID, book.Version, 0); err == nil {
			t.Fatal("fixed slot of a revoked chapter remained readable")
		}
		if err := svc.readTransaction(ctx, func(r Repository) error {
			material, err := svc.projectCollectionShareMaterial(r, Share{Content: root.ID, Version: book.Version, Owner: root.Owner, Route: projectCollectionReaderRoute})
			if err != nil {
				return err
			}
			if material.Cover == nil || material.Cover.URL != projectCollectionCoverPath(root.ID, book.Version, 1, secondWork.Cover.ID) {
				t.Fatalf("tracking summary did not choose a cover from the surviving chapter: %#v", material.Cover)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	withdrawn, err := svc.RevokeProjectCollection(ctx, scope, first.ID, firstPublic.Revision, "撤回一章", "book-hide-revoke")
	if err != nil {
		t.Fatal(err)
	}
	checkHidden()
	reader := scope
	reader.Actor++
	reader.Owners = []string{"book-survivor"}
	copy, err := svc.CopyPublishedProjectCollection(ctx, reader, root.ID, book.Version, ProjectCollectionCopyInput{
		Owner: reader.Owners[0], IdempotencyKey: "book-copy-survivor",
	})
	if err != nil || copy.ChildCount != 1 || len(copy.Items) != 0 {
		t.Fatalf("copy after withdrawal: %+v err=%v", copy, err)
	}
	survivor := copiedCollectionsByTitle(t, svc, reader, 2)[second.Title]
	if survivor.ParentID != copy.ID || len(survivor.Items) != 1 || survivor.Items[0].ContentID != secondWork.ID {
		t.Fatalf("wrong surviving chapter: %+v", survivor)
	}
	restored, err := svc.RestoreProjectCollection(ctx, scope, first.ID, withdrawn.Revision, "book-chapter-restore")
	if err != nil {
		t.Fatal(err)
	}
	publishCollectionLevel(t, svc, scope, restored, "book-first-new-card")
	checkHidden()
}

func TestCopyLegacyChaptersUsesOnlyPublishedCategories(t *testing.T) {
	s, author, peer, _, _ := collectionTeamFixture(t)
	ctx := t.Context()
	work := publishNativeReferenceContent(t, s, author, "案例", "legacy-tree-work")
	root := createCollectionChapter(t, s, author, "", "历史合集", "legacy-tree-root")
	parent := createCollectionChapter(t, s, author, root.ID, "建筑", "legacy-tree-a", work)
	child := createCollectionChapter(t, s, author, parent.ID, "外立面", "legacy-tree-b", work)
	preview, err := s.PreviewProjectCollectionChapters(ctx, author, root.ID, root.Revision, []string{child.ID, parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	book, err := s.PublishProjectCollectionChapters(ctx, author, root.ID, root.Revision, preview.PreviewToken, "legacy-tree-publish")
	if err != nil {
		t.Fatal(err)
	}
	// Old snapshots recorded the selected chapter IDs and revisions only.
	if err := s.transaction(ctx, func(r Repository) error {
		row, err := r.Get(projectCollectionVersionKind, projectCollectionVersionKey(root.ID, book.Version))
		if err != nil {
			return err
		}
		var stored publishedProjectCollectionStored
		if err := json.Unmarshal(row.Payload, &stored); err != nil {
			return err
		}
		for i, src := range stored.ChapterSources {
			stored.ChapterSources[i] = projectCollectionChapterSource{ID: src.ID, Revision: src.Revision}
		}
		row.Payload = marshal(stored)
		return r.Put(row)
	}); err != nil {
		t.Fatal(err)
	}
	copied, err := s.CopyPublishedProjectCollection(ctx, peer, root.ID, book.Version, ProjectCollectionCopyInput{
		Owner: peer.Owners[0], IdempotencyKey: "legacy-tree-copy",
	})
	if err != nil || copied.ChildCount != 2 || copied.TotalCount != 1 || len(copied.Items) != 0 {
		t.Fatalf("legacy copy: %+v err=%v", copied, err)
	}
	mine := copiedCollectionsByTitle(t, s, peer, 3)
	a, b := mine[parent.Title], mine[child.Title]
	if a.ParentID != copied.ID || b.ParentID != copied.ID || b.SortOrder <= a.SortOrder || len(a.Items) != 1 || len(b.Items) != 1 {
		t.Fatalf("legacy chapters must retain published order and membership: %+v", mine)
	}
}
