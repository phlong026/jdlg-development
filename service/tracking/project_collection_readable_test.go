package tracking

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestProjectCollectionReadableCountsFollowCurrentSources(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	works := make([]Content, 0, 5)
	for i := 0; i < 5; i++ {
		works = append(works, publishNativeReferenceContent(t, s, scope, fmt.Sprintf("可读作品%d", i), fmt.Sprintf("readable-source-%d", i)))
	}
	root := createCollectionChapter(t, s, scope, "", "母合集", "readable-root", works[0], works[1])
	child := createCollectionChapter(t, s, scope, root.ID, "子合集", "readable-child", works[2], works[3], works[4])

	update := collectionInput(root.Owner, "", works[0], works[1])
	update.ExpectedRevision = root.Revision
	saved, err := s.SaveProjectCollection(ctx, scope, root.ID, update)
	if err != nil || saved.ReadableCount == nil || *saved.ReadableCount != 5 ||
		saved.DirectReadableCount == nil || *saved.DirectReadableCount != 2 {
		t.Fatalf("save readable counts=%#v err=%v", saved, err)
	}
	detail, err := s.ProjectCollection(ctx, scope, root.ID)
	if err != nil || detail.ReadableCount == nil || *detail.ReadableCount != 5 ||
		detail.DirectReadableCount == nil || *detail.DirectReadableCount != 2 {
		t.Fatalf("detail readable counts=%#v err=%v", detail, err)
	}
	childDetail, err := s.ProjectCollection(ctx, scope, child.ID)
	if err != nil || childDetail.ReadableCount == nil || *childDetail.ReadableCount != 3 {
		t.Fatalf("child readable counts=%#v err=%v", childDetail, err)
	}
	findListed := func(id string) ProjectCollection {
		t.Helper()
		page, err := s.ProjectCollections(ctx, scope, "", 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.ID == id {
				return item
			}
		}
		t.Fatalf("collection %s missing from list", id)
		return ProjectCollection{}
	}
	listed := findListed(root.ID)
	if listed.ReadableCount == nil || *listed.ReadableCount != 5 || listed.DirectReadableCount == nil || *listed.DirectReadableCount != 2 {
		t.Fatalf("listed readable counts=%#v", listed)
	}

	if _, err = s.DeleteCreatedContent(ctx, scope, works[0].ID, works[0].Revision); err != nil {
		t.Fatal(err)
	}
	detail, err = s.ProjectCollection(ctx, scope, root.ID)
	if err != nil || detail.ReadableCount == nil || *detail.ReadableCount != 4 ||
		detail.DirectReadableCount == nil || *detail.DirectReadableCount != 1 {
		t.Fatalf("detail after delete=%#v err=%v", detail, err)
	}
	if len(detail.Items) != 2 || detail.Items[0].Available || detail.Items[0].ContentID != works[0].ID {
		t.Fatalf("deleted direct item should stay for cleanup but be unavailable: %#v", detail.Items)
	}
	// Reference/index counts keep the archived position for explicit cleanup.
	if detail.DirectCount != 2 || detail.TotalCount != 5 {
		t.Fatalf("archived counts changed: direct=%d total=%d", detail.DirectCount, detail.TotalCount)
	}
	listed = findListed(root.ID)
	if listed.ReadableCount == nil || *listed.ReadableCount != 4 || listed.DirectReadableCount == nil || *listed.DirectReadableCount != 1 {
		t.Fatalf("listed readable counts after delete=%#v", listed)
	}
	if listed.TotalCount != 5 || len(listed.Items) != 2 || listed.Items[0].Available {
		t.Fatalf("list must keep cleanup context but not report readability: %#v", listed)
	}
	childDetail, err = s.ProjectCollection(ctx, scope, child.ID)
	if err != nil || childDetail.ReadableCount == nil || *childDetail.ReadableCount != 3 {
		t.Fatalf("child readable counts after delete=%#v err=%v", childDetail, err)
	}

	empty := createCollectionChapter(t, s, scope, "", "空合集", "readable-empty")
	if empty.ReadableCount == nil || *empty.ReadableCount != 0 || empty.DirectReadableCount == nil || *empty.DirectReadableCount != 0 {
		t.Fatalf("empty create did not expose zero: %#v", empty)
	}
	emptyDetail, err := s.ProjectCollection(ctx, scope, empty.ID)
	if err != nil || emptyDetail.ReadableCount == nil || *emptyDetail.ReadableCount != 0 {
		t.Fatalf("empty detail=%#v err=%v", emptyDetail, err)
	}
	emptyListed := findListed(empty.ID)
	if emptyListed.ReadableCount == nil || *emptyListed.ReadableCount != 0 {
		t.Fatalf("empty listed=%#v", emptyListed)
	}

	// A nil pointer means an older server never provided the field; zero is a
	// real answer and must remain visible in JSON.
	legacyJSON, err := json.Marshal(ProjectCollection{ID: "legacy-reader-count"})
	if err != nil || strings.Contains(string(legacyJSON), "readable_count") {
		t.Fatalf("legacy JSON=%s err=%v", legacyJSON, err)
	}
	zeroJSON, err := json.Marshal(ProjectCollection{ReadableCount: readableCountPointer(0)})
	if err != nil || !strings.Contains(string(zeroJSON), `"readable_count":0`) {
		t.Fatalf("zero JSON=%s err=%v", zeroJSON, err)
	}
}
