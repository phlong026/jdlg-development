package tracking

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

func historyCollectionFixture(t *testing.T, count int) (*Service, Scope, ProjectCollection) {
	t.Helper()
	s, scope := fixture(t)
	ctx := t.Context()
	base := publishNativeReferenceContent(t, s, scope, "合集原始笔记", "history-collection-source")
	now := s.Now().UTC()
	coverIndex := 72
	folder := ProjectCollection{ID: "collection-one", Owner: base.Owner, Title: "大合集", Description: "简介", Status: "draft", Revision: 9,
		CoverItemIndex: &coverIndex, Collaborators: []int64{11, 22}, CreatorActor: scope.Actor, CreatedAt: now, UpdatedAt: now}
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		for index := 0; index <= count; index++ {
			item := base
			item.ID = fmt.Sprintf("existing-%d", index)
			item.Cover = &Asset{ID: fmt.Sprintf("cover-%03d", index), Kind: "image", URL: fmt.Sprintf("/api/v1/miniprogram/tracking/media/cover-%03d", index)}
			if index == count {
				item.ID, item.Version = "note-one", 2
			} else {
				folder.Items = append(folder.Items, ProjectCollectionItem{ContentID: item.ID, ContentVersion: item.Version, Title: item.Title, Cover: item.Cover, RouteKey: publishedReaderRoute, Available: true})
			}
			if err := r.Insert(record("content", item.ID, item.Owner, now, item)); err != nil {
				return err
			}
			if err := r.Insert(record("version", contentKey(item.ID, item.Version), item.Owner, now, item)); err != nil {
				return err
			}
		}
		folder.Cover = folder.Items[coverIndex].Cover
		return r.Insert(projectCollectionRecord(projectCollectionKind, folder, now))
	}); err != nil {
		t.Fatal(err)
	}

	return s, scope, folder
}

// da0235f9 originally checked an 80-item client-side PUT. Use the same
// membership delta produced by the current reader in p1-history-reader.test.js.
func TestP1HistoryReaderAppendPreservesAll80ReferencesCoverAndCollaborators(t *testing.T) {
	s, scope, folder := historyCollectionFixture(t, 80)
	ctx := t.Context()
	var input ProjectCollectionOrganizeRequest
	if err := json.Unmarshal([]byte(`{"items":[{"content_id":"note-one","content_version":2}],"changes":[{"collection_id":"collection-one","expected_revision":9,"operation":"add"}]}`), &input); err != nil {
		t.Fatal(err)
	}
	result, err := s.OrganizeProjectCollections(ctx, scope, input)
	if err != nil || result.AffectedCount != 1 || len(result.Collections) != 1 {
		t.Fatalf("append: %v, affected=%d folders=%d", err, result.AffectedCount, len(result.Collections))
	}
	check := func(got ProjectCollection) {
		t.Helper()
		if got.ID != folder.ID || got.Title != folder.Title || got.Description != folder.Description || got.Revision != 10 || len(got.Items) != 81 {
			t.Fatalf("folder=%s revision=%d items=%d", got.ID, got.Revision, len(got.Items))
		}
		for index, want := range folder.Items {
			item := got.Items[index]
			if item.ContentID != want.ContentID || item.ContentVersion != want.ContentVersion || !item.Available {
				t.Fatalf("lost or reordered original item %d: %+v", index, item)
			}
		}
		if last := got.Items[80]; last.ContentID != "note-one" || last.ContentVersion != 2 || !last.Available {
			t.Fatalf("wrong appended version: %+v", last)
		}
		if got.CoverItemIndex == nil || *got.CoverItemIndex != 72 || got.Cover == nil || got.Cover.ID != "cover-072" || !slices.Equal(got.Collaborators, []int64{11, 22}) {
			t.Fatalf("selection lost: index=%v cover=%v collaborators=%v", got.CoverItemIndex, got.Cover, got.Collaborators)
		}
	}
	check(result.Collections[0])
	if _, err = s.OrganizeProjectCollections(ctx, scope, input); trackingErrorStatus(err) != 409 {
		t.Fatalf("stale revision was not rejected: %v", err)
	}
	reopened, err := s.ProjectCollection(ctx, scope, folder.ID)
	if err != nil {
		t.Fatal(err)
	}
	check(reopened)
}

func TestP1HistoryFullCollectionRejectsNewMemberAndKeepsExistingVersion(t *testing.T) {
	s, scope, folder := historyCollectionFixture(t, 500)
	ctx := t.Context()
	input := ProjectCollectionOrganizeRequest{
		Items:   []ProjectCollectionItemInput{{ContentID: "note-one", ContentVersion: 2}},
		Changes: []ProjectCollectionChange{{CollectionID: folder.ID, ExpectedRevision: 9, Operation: "add"}},
	}
	if _, err := s.OrganizeProjectCollections(ctx, scope, input); trackingErrorStatus(err) != 400 {
		t.Fatalf("item 501 should be rejected: %v", err)
	}
	input.Items[0] = ProjectCollectionItemInput{ContentID: "existing-499", ContentVersion: 1}
	result, err := s.OrganizeProjectCollections(ctx, scope, input)
	if err != nil || result.AffectedCount != 0 || len(result.Collections) != 1 || result.Collections[0].Revision != 9 {
		t.Fatalf("same member triggered another write: affected=%d err=%v", result.AffectedCount, err)
	}
	reopened, err := s.ProjectCollection(ctx, scope, folder.ID)
	if err != nil || reopened.Revision != 9 || len(reopened.Items) != 500 {
		t.Fatalf("unchanged collection: revision=%d items=%d err=%v", reopened.Revision, len(reopened.Items), err)
	}
	for index, item := range reopened.Items {
		if item.ContentID != folder.Items[index].ContentID || item.ContentVersion != 1 {
			t.Fatalf("unexpected item %d: %+v", index, item)
		}
	}
}
