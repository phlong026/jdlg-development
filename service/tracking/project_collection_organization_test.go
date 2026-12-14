package tracking

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func collectionParent(id string) *string     { return &id }
func collectionSortOrder(value int64) *int64 { return &value }

func TestProjectCollectionSortOrderCanChangeWithoutMovingMembership(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	draft := collectionInput(scope.Owners[0], "collection-sort-order")
	draft.SortOrder = collectionSortOrder(100)
	collection, err := s.SaveProjectCollection(ctx, scope, "", draft)
	if err != nil || collection.SortOrder != 100 {
		t.Fatalf("create sort order=%d err=%v", collection.SortOrder, err)
	}
	update := collectionInput(scope.Owners[0], "")
	update.ExpectedRevision, update.SortOrder = collection.Revision, collectionSortOrder(250)
	updated, err := s.SaveProjectCollection(ctx, scope, collection.ID, update)
	if err != nil || updated.SortOrder != 250 || updated.ParentID != collection.ParentID || len(updated.Items) != len(collection.Items) {
		t.Fatalf("updated=%#v err=%v", updated, err)
	}
}

func TestProjectCollectionReorderNormalizesRepeatedMovesWithoutCollisions(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	firstInput := collectionInput(scope.Owners[0], "collection-reorder-first")
	firstInput.SortOrder = collectionSortOrder(300)
	first, _ := s.SaveProjectCollection(ctx, scope, "", firstInput)
	middleInput := collectionInput(scope.Owners[0], "collection-reorder-middle")
	middleInput.SortOrder = collectionSortOrder(200)
	middle, _ := s.SaveProjectCollection(ctx, scope, "", middleInput)
	thirdInput := collectionInput(scope.Owners[0], "collection-reorder-third")
	thirdInput.SortOrder = collectionSortOrder(100)
	third, _ := s.SaveProjectCollection(ctx, scope, "", thirdInput)
	for index := 0; index < 12; index++ {
		current, err := s.ProjectCollection(ctx, scope, middle.ID)
		if err != nil {
			t.Fatal(err)
		}
		direction := -1
		if index%2 == 1 {
			direction = 1
		}
		if _, err = s.ReorderProjectCollection(ctx, scope, ProjectCollectionReorder{CollectionID: middle.ID, ExpectedRevision: current.Revision, Direction: direction}); err != nil {
			t.Fatalf("move %d: %v", index, err)
		}
	}
	seen := map[int64]bool{}
	var highest int64
	for _, id := range []string{first.ID, middle.ID, third.ID} {
		collection, err := s.ProjectCollection(ctx, scope, id)
		if err != nil || collection.SortOrder == 0 || seen[collection.SortOrder] {
			t.Fatalf("id=%s order=%d duplicate=%v err=%v", id, collection.SortOrder, seen[collection.SortOrder], err)
		}
		seen[collection.SortOrder] = true
		if collection.SortOrder > highest {
			highest = collection.SortOrder
		}
	}
	s.Now = func() time.Time { return time.Date(2026, 10, 11, 10, 0, 0, int(time.Millisecond), time.UTC) }
	newest, err := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "collection-reorder-newest"))
	if err != nil || newest.SortOrder <= highest {
		t.Fatalf("new collection order=%d highest=%d err=%v", newest.SortOrder, highest, err)
	}
}

func TestProjectCollectionDissolvePromotesChildrenAtomically(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	root, _ := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "collection-dissolve-root"))
	childInput := collectionInput(scope.Owners[0], "collection-dissolve-child")
	childInput.ParentID = collectionParent(root.ID)
	child, _ := s.SaveProjectCollection(ctx, scope, "", childInput)
	s.OnCollectionRevoke = func(context.Context, string) error { return errors.New("injected revoke failure") }
	if _, err := s.DissolveProjectCollection(ctx, scope, root.ID, root.Revision); err == nil {
		t.Fatal("dissolve unexpectedly succeeded")
	}
	stillRoot, err := s.ProjectCollection(ctx, scope, root.ID)
	if err != nil {
		t.Fatalf("root was deleted on rollback: %v", err)
	}
	stillChild, err := s.ProjectCollection(ctx, scope, child.ID)
	if err != nil || stillChild.ParentID != stillRoot.ID {
		t.Fatalf("child moved outside rollback: %#v err=%v", stillChild, err)
	}
	s.OnCollectionRevoke = nil
	if _, err = s.DissolveProjectCollection(ctx, scope, root.ID, stillRoot.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectCollection(ctx, scope, root.ID); err == nil {
		t.Fatal("dissolved root remains accessible")
	}
	promoted, err := s.ProjectCollection(ctx, scope, child.ID)
	if err != nil || promoted.ParentID != "" {
		t.Fatalf("promoted=%#v err=%v", promoted, err)
	}
}

func TestProjectCollectionHierarchyAggregatesTwoLevelsWithoutDuplicatingItems(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	first := publishNativeReferenceContent(t, s, scope, "案例甲", "collection-hierarchy-a")
	second := publishNativeReferenceContent(t, s, scope, "案例乙", "collection-hierarchy-b")
	root, err := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "collection-hierarchy-root", first))
	if err != nil {
		t.Fatal(err)
	}
	childInput := collectionInput(scope.Owners[0], "collection-hierarchy-child", first, second)
	childInput.Title, childInput.ParentID = "两层别墅", collectionParent(root.ID)
	child, err := s.SaveProjectCollection(ctx, scope, "", childInput)
	if err != nil {
		t.Fatal(err)
	}

	opened, err := s.ProjectCollection(ctx, scope, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if opened.DirectCount != 1 || opened.ChildCount != 1 || opened.TotalCount != 2 || len(opened.AggregateItems) != 2 {
		t.Fatalf("aggregate=%#v", opened)
	}
	if child.ParentID != root.ID {
		t.Fatalf("parent=%q want %q", child.ParentID, root.ID)
	}
	page, err := s.ProjectCollections(ctx, scope, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("page=%#v", page)
	}
	for _, item := range page.Items {
		if item.ID == root.ID && (item.TotalCount != 2 || item.ChildCount != 1) {
			t.Fatalf("root summary=%#v", item)
		}
		if item.ID == child.ID && (item.DirectCount != 2 || item.TotalCount != 2 || item.ChildCount != 0) {
			t.Fatalf("child summary=%#v", item)
		}
	}
}

func TestDissolvingMiddleCollectionKeepsGrandchildAndWorksInsideOriginalRoot(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	save := func(key, parent string, works ...Content) ProjectCollection {
		t.Helper()
		input := collectionInput(scope.Owners[0], key, works...)
		input.ParentID = collectionParent(parent)
		folder, err := s.SaveProjectCollection(ctx, scope, "", input)
		if err != nil {
			t.Fatal(err)
		}
		return folder
	}
	work := publishNativeReferenceContent(t, s, scope, "立面设计", "middle-dissolve-work")
	root := save("middle-dissolve-root", "")
	middle := save("middle-dissolve-child", root.ID)
	leaf := save("middle-dissolve-leaf", middle.ID, work)
	if _, err := s.DissolveProjectCollection(ctx, scope, middle.ID, middle.Revision); err != nil {
		t.Fatal(err)
	}
	promoted, err := s.ProjectCollection(ctx, scope, leaf.ID)
	if err != nil || promoted.ParentID != root.ID || len(promoted.Items) != 1 || promoted.Items[0].ContentID != work.ID {
		t.Fatalf("promoted folder=%#v err=%v", promoted, err)
	}
	parent, err := s.ProjectCollection(ctx, scope, root.ID)
	if err != nil || parent.ChildCount != 1 || parent.TotalCount != 1 || parent.DirectCount != 0 {
		t.Fatalf("parent counts=%#v err=%v", parent, err)
	}
}

func TestProjectCollectionHierarchyAllowsThreeLevelsAndRejectsOverflowCyclesAndForeignParents(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	root, err := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "collection-rules-root"))
	if err != nil {
		t.Fatal(err)
	}
	childInput := collectionInput(scope.Owners[0], "collection-rules-child")
	childInput.ParentID = collectionParent(root.ID)
	child, err := s.SaveProjectCollection(ctx, scope, "", childInput)
	if err != nil {
		t.Fatal(err)
	}
	third := collectionInput(scope.Owners[0], "collection-rules-third")
	third.ParentID = collectionParent(child.ID)
	leafWork := publishNativeReferenceContent(t, s, scope, "三级中的案例", "three-level-only-work")
	third.Items = collectionInput(scope.Owners[0], "", leafWork).Items
	grandchild, err := s.SaveProjectCollection(ctx, scope, "", third)
	if err != nil {
		t.Fatalf("create third level: %v", err)
	}
	fourth := collectionInput(scope.Owners[0], "collection-rules-fourth")
	fourth.ParentID = collectionParent(grandchild.ID)
	if _, err := s.SaveProjectCollection(ctx, scope, "", fourth); err == nil {
		t.Fatal("fourth level accepted")
	}
	detail, err := s.ProjectCollection(ctx, scope, root.ID)
	if err != nil || detail.ChildCount != 1 || detail.DirectCount != 0 || detail.TotalCount != 1 || len(detail.AggregateItems) != 1 || detail.AggregateItems[0].ContentID != leafWork.ID {
		t.Fatalf("root did not summarize grandchild: %#v, %v", detail, err)
	}
	page, err := s.ProjectCollections(ctx, scope, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, col := range page.Items {
		if col.TotalCount != 1 {
			t.Fatalf("missing nested count for %s: %d", col.ID, col.TotalCount)
		}
	}
	move := collectionInput(scope.Owners[0], "")
	move.ExpectedRevision, move.ParentID = child.Revision, collectionParent(grandchild.ID)
	if _, err := s.SaveProjectCollection(ctx, scope, child.ID, move); err == nil {
		t.Fatal("cycle accepted")
	}
	other, err := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "another-local-root"))
	if err != nil {
		t.Fatal(err)
	}
	move.ExpectedRevision, move.ParentID = root.Revision, collectionParent(other.ID)
	if _, err := s.SaveProjectCollection(ctx, scope, root.ID, move); err == nil {
		t.Fatal("moving a three-level tree below another folder exceeded the depth limit")
	}
	move.ExpectedRevision, move.ParentID = child.Revision, collectionParent(other.ID)
	if moved, err := s.SaveProjectCollection(ctx, scope, child.ID, move); err != nil || moved.ParentID != other.ID {
		t.Fatalf("move two-level subtree into another root: %v", err)
	}

	otherOwner := scope
	otherOwner.Owners = []string{"owner-b"}
	foreignRoot, err := s.SaveProjectCollection(ctx, otherOwner, "", collectionInput("owner-b", "collection-rules-foreign-root"))
	if err != nil {
		t.Fatal(err)
	}
	cross := collectionInput(scope.Owners[0], "collection-rules-cross")
	cross.ParentID = collectionParent(foreignRoot.ID)
	if _, err = s.SaveProjectCollection(ctx, scope, "", cross); err == nil {
		t.Fatal("cross-owner parent accepted")
	}
	otherActor := scope
	otherActor.Actor++
	actorRoot, err := s.SaveProjectCollection(ctx, otherActor, "", collectionInput(scope.Owners[0], "collection-rules-actor-root"))
	if err != nil {
		t.Fatal(err)
	}
	cross.ParentID = collectionParent(actorRoot.ID)
	if _, err = s.SaveProjectCollection(ctx, scope, "", cross); err == nil {
		t.Fatal("cross-actor parent accepted")
	}

	rootUpdate := collectionInput(scope.Owners[0], "")
	rootUpdate.ExpectedRevision, rootUpdate.ParentID = child.Revision, collectionParent(foreignRoot.ID)
	if _, err = s.SaveProjectCollection(ctx, scope, child.ID, rootUpdate); err == nil {
		t.Fatalf("parent with children moved err=%v", err)
	}
	if _, err = s.DeleteProjectCollectionDraft(ctx, scope, child.ID, child.Revision); err == nil || !strings.Contains(err.Error(), "子合集") {
		t.Fatalf("parent with children deleted err=%v", err)
	}
}

func TestProjectCollectionUpdatePreservesOmittedParentAndCanExplicitlyMoveToRoot(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	root, _ := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "collection-parent-root"))
	childInput := collectionInput(scope.Owners[0], "collection-parent-child")
	childInput.ParentID = collectionParent(root.ID)
	child, err := s.SaveProjectCollection(ctx, scope, "", childInput)
	if err != nil {
		t.Fatal(err)
	}
	legacyUpdate := collectionInput(scope.Owners[0], "")
	legacyUpdate.Title, legacyUpdate.ExpectedRevision = "旧客户端更新", child.Revision
	child, err = s.SaveProjectCollection(ctx, scope, child.ID, legacyUpdate)
	if err != nil || child.ParentID != root.ID {
		t.Fatalf("child=%#v err=%v", child, err)
	}
	moveRoot := legacyUpdate
	moveRoot.ExpectedRevision, moveRoot.ParentID = child.Revision, collectionParent("")
	child, err = s.SaveProjectCollection(ctx, scope, child.ID, moveRoot)
	if err != nil || child.ParentID != "" {
		t.Fatalf("child=%#v err=%v", child, err)
	}
}

func TestOrganizeProjectCollectionsIsAtomicSupportsDraftsAndNeverPublishesThem(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	published := publishNativeReferenceContent(t, s, scope, "公开案例", "collection-organize-published")
	draft, err := s.SaveContent(ctx, scope, "", Draft{Title: "私有完整笔记", Body: "private", BodyFormat: "plain", Rights: "own", Owner: scope.Owners[0]})
	if err != nil {
		t.Fatal(err)
	}
	first, _ := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "collection-organize-first"))
	second, _ := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "collection-organize-second"))
	request := ProjectCollectionOrganizeRequest{
		Items:   []ProjectCollectionItemInput{{ContentID: published.ID, ContentVersion: published.Version}, {ContentID: draft.ID, ContentVersion: 0}},
		Changes: []ProjectCollectionChange{{CollectionID: first.ID, ExpectedRevision: first.Revision, Operation: "add"}, {CollectionID: second.ID, ExpectedRevision: second.Revision, Operation: "add"}},
	}
	organized, err := s.OrganizeProjectCollections(ctx, scope, request)
	if err != nil || organized.AffectedCount != 2 || len(organized.Collections) != 2 {
		t.Fatalf("organized=%#v err=%v", organized, err)
	}
	first, second = organized.Collections[0], organized.Collections[1]
	if len(first.Items) != 2 || len(second.Items) != 2 {
		t.Fatalf("first=%#v second=%#v", first, second)
	}
	opened, err := s.ProjectCollection(ctx, scope, first.ID)
	if err != nil || len(opened.Items) != 2 || !opened.Items[1].Available || opened.Items[1].Title != draft.Title {
		t.Fatalf("organized draft was not readable: %#v err=%v", opened, err)
	}
	update := ProjectCollectionDraft{
		Title: "重命名后的合集", Owner: first.Owner, ExpectedRevision: first.Revision,
		Items: []ProjectCollectionItemInput{{ContentID: draft.ID, ContentVersion: 0}, {ContentID: published.ID, ContentVersion: published.Version}},
	}
	first, err = s.SaveProjectCollection(ctx, scope, first.ID, update)
	if err != nil || len(first.Items) != 2 || first.Items[0].ContentID != draft.ID {
		t.Fatalf("existing organized draft blocked a later save: %#v err=%v", first, err)
	}

	stale := request
	stale.Items = []ProjectCollectionItemInput{{ContentID: published.ID, ContentVersion: published.Version}}
	stale.Changes = []ProjectCollectionChange{{CollectionID: first.ID, ExpectedRevision: first.Revision, Operation: "remove"}, {CollectionID: second.ID, ExpectedRevision: second.Revision - 1, Operation: "remove"}}
	if _, err = s.OrganizeProjectCollections(ctx, scope, stale); err == nil {
		t.Fatal("stale batch accepted")
	}
	kept, _ := s.ProjectCollection(ctx, scope, first.ID)
	if len(kept.Items) != 2 {
		t.Fatalf("partial batch committed: %#v", kept.Items)
	}

	preview, err := s.PreviewProjectCollection(ctx, scope, first.ID, first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	public, err := s.PublishProjectCollection(ctx, scope, first.ID, first.Revision, preview.PreviewToken, "collection-organize-publish")
	if err != nil || len(public.Items) != 1 || public.Items[0].ContentID != published.ID {
		t.Fatalf("public=%#v err=%v", public, err)
	}
	if _, err = s.ReadContent(ctx, published.ID, published.Version); err != nil {
		t.Fatalf("source removed: %v", err)
	}
}

func TestAddProjectCollectionItemsKeepsOneMembershipPerContent(t *testing.T) {
	current := []ProjectCollectionItem{{ContentID: "content-versioned", ContentVersion: 1, Title: "第一版"}}
	items, changed, err := addProjectCollectionItems(current, []ProjectCollectionItem{{ContentID: "content-versioned", ContentVersion: 2, Title: "第二版"}})
	if err != nil || len(items) != 1 || items[0].ContentVersion != 2 || items[0].Title != "第二版" || !changed["content-versioned"] {
		t.Fatalf("items=%#v changed=%#v err=%v", items, changed, err)
	}
}

func TestOrganizeProjectCollectionsRemovesOnlySelectedCopyGrants(t *testing.T) {
	s, author, first, second, _, _ := publishedCollectionFixture(t)
	ctx := context.Background()
	source, err := s.SaveProjectCollection(ctx, author, "", collectionInput(first.Owner, "remove-copy-pair-source", first, second))
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.PreviewProjectCollection(ctx, author, source.ID, source.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := s.PublishProjectCollection(ctx, author, source.ID, source.Revision, preview.PreviewToken, "remove-copy-pair-publish")
	if err != nil {
		t.Fatal(err)
	}
	editor := author
	editor.Actor++
	editor.Owners = []string{first.Owner, "copy-owner"}
	copied, err := s.CopyPublishedProjectCollection(ctx, editor, source.ID, published.Version, ProjectCollectionCopyInput{Owner: "copy-owner", IdempotencyKey: "remove-copy-pair"})
	if err != nil {
		t.Fatal(err)
	}
	input := ProjectCollectionOrganizeRequest{
		Items:   []ProjectCollectionItemInput{{ContentID: first.ID, ContentVersion: first.Version}},
		Changes: []ProjectCollectionChange{{CollectionID: copied.ID, ExpectedRevision: copied.Revision, Operation: "remove"}},
	}
	otherActor := editor
	otherActor.Actor++
	lostAccess := editor
	lostAccess.Owners = []string{first.Owner}
	for _, denied := range []Scope{otherActor, lostAccess} {
		_, err := s.OrganizeProjectCollections(ctx, denied, input)
		requireQueryError(t, err, 404)
	}
	removed, err := s.OrganizeProjectCollections(ctx, editor, input)
	if err != nil || removed.AffectedCount != 1 {
		t.Fatalf("remove result=%+v err=%v", removed, err)
	}
	copied, err = s.ProjectCollection(ctx, editor, copied.ID)
	if err != nil || len(copied.Items) != 1 || copied.Items[0].ContentID != second.ID || !copied.Items[0].Available {
		t.Fatalf("surviving copied work=%+v err=%v", copied, err)
	}
	if len(copied.referenceOwners) != 1 || copied.referenceOwners[contentKey(second.ID, second.Version)] != second.Owner {
		t.Errorf("wrong remaining copy grants: %+v", copied.referenceOwners)
	}
	input.Changes[0].ExpectedRevision, input.Changes[0].Operation = copied.Revision, "add"
	if _, err := s.OrganizeProjectCollections(ctx, editor, input); err == nil {
		t.Fatal("ordinary addition reintroduced a removed cross-owner reference")
	}
	original, err := s.ReadPublishedProjectCollection(ctx, source.ID, published.Version)
	if err != nil || len(original.Items) != 2 {
		t.Fatalf("original publication lost a work: %+v, %v", original, err)
	}
}

func TestSaveProjectCollectionRejectsTwoVersionsOfSameContent(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	v1 := publishNativeReferenceContent(t, s, scope, "第一版", "collection-duplicate-version-source")
	v2 := v1
	v2.Version, v2.Revision, v2.Title = 2, v1.Revision+1, "第二版"
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		if err := r.Put(record("content", v2.ID, v2.Owner, s.Now(), v2)); err != nil {
			return err
		}
		return r.Insert(record("version", contentKey(v2.ID, v2.Version), v2.Owner, s.Now(), v2))
	}); err != nil {
		t.Fatal(err)
	}
	in := collectionInput(scope.Owners[0], "collection-duplicate-version-save")
	in.Items = []ProjectCollectionItemInput{{ContentID: v1.ID, ContentVersion: 1}, {ContentID: v1.ID, ContentVersion: 2}}
	if _, err := s.SaveProjectCollection(ctx, scope, "", in); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("two versions of one content were accepted: %v", err)
	}
}

func TestProjectCollectionPreservesExistingFixedVersionsAcrossEditingAndPublication(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	v1 := publishNativeReferenceContent(t, s, scope, "历史第一版", "collection-legacy-version-source")
	v2, v3 := v1, v1
	v2.Version, v2.Revision, v2.Title = 2, v1.Revision+1, "历史第二版"
	v3.Version, v3.Revision, v3.Title = 3, v1.Revision+2, "新版本"
	other := publishNativeReferenceContent(t, s, scope, "新增独立作品", "collection-legacy-other-source")
	now := s.Now().UTC()
	coverIndex := 1
	legacy := ProjectCollection{
		ID: "legacy-multi-version-collection", Title: "旧合集", Owner: v1.Owner,
		CreatorActor: scope.Actor, Status: "published", Version: 1, Revision: 2,
		CreatedAt: now, UpdatedAt: now, PublishedAt: &now, CoverItemIndex: &coverIndex,
		Items: []ProjectCollectionItem{
			{ContentID: v1.ID, ContentVersion: v1.Version, RouteKey: publishedReaderRoute, Title: v1.Title, Available: true},
			{ContentID: v2.ID, ContentVersion: v2.Version, RouteKey: publishedReaderRoute, Title: v2.Title, Available: true},
		},
	}
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		if err := r.Put(record("content", v3.ID, v3.Owner, now, v3)); err != nil {
			return err
		}
		for _, version := range []Content{v2, v3} {
			if err := r.Insert(record("version", contentKey(version.ID, version.Version), version.Owner, now, version)); err != nil {
				return err
			}
		}
		if err := r.Insert(projectCollectionRecord(projectCollectionKind, legacy, now)); err != nil {
			return err
		}
		oldVersion := PublishedProjectCollection{ID: legacy.ID, Title: legacy.Title, Items: legacy.Items, Status: "published", Version: 1, Revision: legacy.Revision, PublishedAt: now}
		row := record(projectCollectionVersionKind, projectCollectionVersionKey(legacy.ID, 1), legacy.Owner, now, publishedProjectCollectionStored{PublishedProjectCollection: oldVersion, Owner: legacy.Owner})
		row.Content = legacy.ID
		return r.Insert(row)
	}); err != nil {
		t.Fatal(err)
	}

	updated := collectionInput(v1.Owner, "", v1, v2)
	updated.Title, updated.ExpectedRevision, updated.CoverItemIndex = "重命名旧合集", legacy.Revision, &coverIndex
	saved, err := s.SaveProjectCollection(ctx, scope, legacy.ID, updated)
	if err != nil || len(saved.Items) != 2 || saved.Items[0].ContentVersion != 1 || saved.Items[1].ContentVersion != 2 {
		t.Fatalf("saving old versions: %#v err=%v", saved, err)
	}

	for _, versions := range [][]Content{{v1, v3}, {v3, v1}, {v1, v1}} {
		bad := collectionInput(v1.Owner, "", versions...)
		bad.ExpectedRevision = saved.Revision
		if _, err := s.SaveProjectCollection(ctx, scope, legacy.ID, bad); err == nil || !strings.Contains(err.Error(), "重复") {
			t.Fatalf("accepted newly introduced or repeated fixed version: %v", err)
		}
	}

	organize := ProjectCollectionOrganizeRequest{
		Items:   []ProjectCollectionItemInput{{ContentID: v1.ID, ContentVersion: 1}},
		Changes: []ProjectCollectionChange{{CollectionID: legacy.ID, ExpectedRevision: saved.Revision, Operation: "add"}},
	}
	alreadyIncluded, err := s.OrganizeProjectCollections(ctx, scope, organize)
	if err != nil || alreadyIncluded.AffectedCount != 0 || alreadyIncluded.Collections[0].Items[1].ContentVersion != 2 {
		t.Fatalf("existing member should stay unchanged: %#v err=%v", alreadyIncluded, err)
	}
	organize.Items[0].ContentVersion = 3
	if _, err := s.OrganizeProjectCollections(ctx, scope, organize); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("batch organization introduced another fixed version: %v", err)
	}
	organize.Items[0] = ProjectCollectionItemInput{ContentID: other.ID, ContentVersion: other.Version}
	organized, err := s.OrganizeProjectCollections(ctx, scope, organize)
	if err != nil || organized.AffectedCount != 1 || organized.Collections[0].CoverItemIndex == nil || *organized.Collections[0].CoverItemIndex != 1 {
		t.Fatalf("organizing an unrelated note changed the selected cover: %#v err=%v", organized, err)
	}

	saved = organized.Collections[0]
	preview, err := s.PreviewProjectCollection(ctx, scope, legacy.ID, saved.Revision)
	if err != nil || len(preview.Collection.Items) != 3 || preview.Collection.Items[1].ContentVersion != 2 {
		t.Fatalf("previewing old versions: %#v err=%v", preview, err)
	}
	newVersion, err := s.PublishProjectCollection(ctx, scope, legacy.ID, saved.Revision, preview.PreviewToken, "collection-legacy-republish")
	if err != nil || newVersion.Version != 2 || len(newVersion.Items) != 3 {
		t.Fatalf("republishing old versions: %#v err=%v", newVersion, err)
	}
	for version, expectedCount := range map[int]int{1: 2, 2: 3} {
		copied, err := s.CopyPublishedProjectCollection(ctx, scope, legacy.ID, version, ProjectCollectionCopyInput{
			Owner: v1.Owner, IdempotencyKey: fmt.Sprintf("copy-legacy-versions-%d", version),
		})
		if err != nil || len(copied.Items) != expectedCount || copied.Items[0].ContentVersion != 1 || copied.Items[1].ContentVersion != 2 {
			t.Fatalf("copied legacy version %d: %+v err=%v", version, copied.Items, err)
		}
		for position, want := range []int{1, 2} {
			item, err := s.OpenPublishedProjectCollectionItem(ctx, legacy.ID, version, position)
			path, _ := item["path"].(string)
			if err != nil || item["route_key"] != publishedReaderRoute || !strings.Contains(path, fmt.Sprintf("content_id=%s&content_version=%d", v1.ID, want)) {
				t.Fatalf("collection version %d position %d: %#v err=%v", version, position, item, err)
			}
		}
	}
}

func TestProjectCollectionRetryUsesLegacyRootCreationFingerprint(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	note := publishNativeReferenceContent(t, s, scope, "案例", "collection-old-idempotency-source")
	in := collectionInput(note.Owner, "collection-old-idempotency-key", note)
	coverIndex := 0
	in.CoverItemIndex = &coverIndex
	now := s.Now().UTC()
	legacy := ProjectCollection{ID: "legacy-idempotent-collection", Title: in.Title, Owner: in.Owner, CreatorActor: scope.Actor, Status: "draft", Revision: 1, CreatedAt: now, UpdatedAt: now}
	// Match the JSON field order and content of the deployed pre-hierarchy request.
	legacyJSON := fmt.Sprintf(`{"title":%q,"description":%q,"owner_id":%q,"items":[{"content_id":%q,"content_version":%d}],"cover_item_index":0}`, in.Title, in.Description, in.Owner, note.ID, note.Version)
	requestID := hash(fmt.Sprintf("project-collection:create:%d:%s", scope.Actor, in.IdempotencyKey))
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		if err := r.Insert(projectCollectionRecord(projectCollectionKind, legacy, now)); err != nil {
			return err
		}
		return r.Insert(record("project_collection_create", requestID, in.Owner, now, projectCollectionCreateRequest{CollectionID: legacy.ID, Fingerprint: hash(legacyJSON)}))
	}); err != nil {
		t.Fatal(err)
	}
	for _, parent := range []*string{nil, collectionParent(" ")} {
		in.ParentID = parent
		out, err := s.SaveProjectCollection(ctx, scope, "", in)
		if err != nil || out.ID != legacy.ID || out.Revision != 1 {
			t.Fatalf("old root create did not replay: %#v err=%v", out, err)
		}
	}
}

func TestProjectCollectionIdempotencyIncludesNormalizedParent(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	root, err := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "collection-parent-fingerprint-root"))
	if err != nil {
		t.Fatal(err)
	}
	in := collectionInput(scope.Owners[0], "collection-parent-fingerprint-child")
	created, err := s.SaveProjectCollection(ctx, scope, "", in)
	if err != nil || created.ParentID != "" {
		t.Fatalf("created=%#v err=%v", created, err)
	}
	in.ParentID = collectionParent("  " + root.ID + "  ")
	if _, err = s.SaveProjectCollection(ctx, scope, "", in); err == nil || !strings.Contains(err.Error(), "幂等") {
		t.Fatalf("same idempotency key with a different parent was accepted: %v", err)
	}
}

func TestProjectCollectionsPagesLargeCollectionPayloadsWithoutActorWideScan(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	created := s.Now().UTC().Add(-time.Hour)
	items := make([]ProjectCollectionItem, MaxProjectCollectionItems)
	for index := range items {
		items[index] = ProjectCollectionItem{ContentID: fmt.Sprintf("large-list-item-%04d", index), ContentVersion: 1, Title: strings.Repeat("x", 2048), Available: true}
	}
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		for index := 0; index < 40; index++ {
			collection := ProjectCollection{
				ID: fmt.Sprintf("large-list-collection-%03d", index), Title: "大合集", Owner: scope.Owners[0], Items: items,
				Status: "draft", Revision: 1, CreatorActor: scope.Actor, CreatedAt: created.Add(time.Duration(index) * time.Second), UpdatedAt: created.Add(time.Duration(index) * time.Second),
			}
			if err := r.Insert(projectCollectionRecord(projectCollectionKind, collection, collection.CreatedAt)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	page, err := s.ProjectCollections(ctx, scope, "", 20)
	if err != nil || len(page.Items) != 20 || page.NextCursor == "" {
		t.Fatalf("large collection page count=%d cursor=%q err=%v", len(page.Items), page.NextCursor, err)
	}
}

func TestProjectCollectionHierarchyQueryProjectsOnlyIndexedCountFields(t *testing.T) {
	query, _ := buildScopedQuery("tenant", projectCollectionKind, RecordQuery{
		Owners: []string{"owner-a"}, Sessions: []string{"root-collection"},
		VisitorKeys: []string{projectCollectionActorKey(7)}, ExactVisitors: true,
		CollectionSourceMetadata: true,
	}, 20)
	for _, fragment := range []string{"'__collection_index',1", "'$.parent_id'", "'$.items[*].content_id'", "r.session_id IN (?)", "LIMIT ?"} {
		if !strings.Contains(query, fragment) {
			t.Fatalf("hierarchy query lost bounded projection %q: %s", fragment, query)
		}
	}
	if strings.Contains(query, "THEN r.payload") {
		t.Fatalf("hierarchy query can transfer full collection payloads: %s", query)
	}
}

func TestProjectCollectionDragAcrossSiblings(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	var rows []ProjectCollection
	for i := 0; i < 4; i++ {
		in := collectionInput(scope.Owners[0], fmt.Sprintf("drag-collection-%d", i))
		in.SortOrder = collectionSortOrder(int64(400 - i))
		row, err := s.SaveProjectCollection(ctx, scope, "", in)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	moved, err := s.ReorderProjectCollection(ctx, scope, ProjectCollectionReorder{CollectionID: rows[0].ID, ExpectedRevision: rows[0].Revision, TargetID: rows[3].ID, Direction: 1})
	if err != nil {
		t.Fatal(err)
	}
	prior, _ := s.ProjectCollection(ctx, scope, rows[3].ID)
	if moved.ID != rows[0].ID || moved.SortOrder >= prior.SortOrder {
		t.Fatalf("unexpected moved collection %#v", moved)
	}
}
