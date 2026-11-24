package tracking

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestProjectCollectionPrivateAvailabilityAndExplicitCleanupPreserveHistory(t *testing.T) {
	for _, action := range []string{"revoke", "delete"} {
		t.Run(action, func(t *testing.T) {
			s, scope := fixture(t)
			ctx := context.Background()
			first := publishNativeReferenceContent(t, s, scope, "失效作品的历史标题", "availability-first")
			second := publishNativeReferenceContent(t, s, scope, "保留作品", "availability-second")
			first.Cover = &Asset{ID: "availability-first-cover", Kind: "image"}
			second.Cover = &Asset{ID: "availability-second-cover", Kind: "image"}
			if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
				for _, content := range []Content{first, second} {
					if err := r.Put(record("version", contentKey(content.ID, content.Version), content.Owner, s.Now(), content)); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			input := collectionInput(scope.Owners[0], "availability-create", first, second)
			coverIndex := 0
			input.CoverItemIndex = &coverIndex
			draft, err := s.SaveProjectCollection(ctx, scope, "", input)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := s.PreviewProjectCollection(ctx, scope, draft.ID, draft.Revision)
			if err != nil {
				t.Fatal(err)
			}
			published, err := s.PublishProjectCollection(ctx, scope, draft.ID, draft.Revision, preview.PreviewToken, "availability-publish")
			if err != nil {
				t.Fatal(err)
			}
			var before Record
			if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
				var err error
				before, err = r.Get(projectCollectionKind, draft.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if action == "delete" {
				_, err = s.DeleteCreatedContent(ctx, scope, first.ID, first.Revision)
			} else {
				_, err = s.Revoke(ctx, scope, first.ID, first.Revision, "来源撤回", "availability-revoke")
			}
			if err != nil {
				t.Fatal(err)
			}
			managed, err := s.ProjectCollection(ctx, scope, draft.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(managed.Items) != 2 || managed.Items[0].Available || managed.Items[0].ContentID != first.ID || managed.Items[0].ContentVersion != first.Version || managed.Items[0].Title != first.Title || managed.Items[0].Cover != nil || !managed.Items[1].Available {
				t.Fatalf("private availability lost cleanup context: %#v", managed.Items)
			}
			if managed.Cover == nil || managed.Cover.ID != second.Cover.ID || managed.Revision != published.Revision || managed.Version != published.Version {
				t.Fatalf("read changed revision/version or kept invalid cover: %#v", managed)
			}
			if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
				current, err := r.Get(projectCollectionKind, draft.ID)
				if err == nil && (!bytes.Equal(before.Payload, current.Payload) || !before.At.Equal(current.At)) {
					t.Fatal("source deletion or availability read rewrote saved collection")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			foreign := scope
			foreign.Actor++
			if _, err = s.ProjectCollection(ctx, foreign, draft.ID); err == nil {
				t.Fatal("another actor read private cleanup metadata")
			}
			foreign = scope
			foreign.Owners = []string{"other-owner"}
			if _, err = s.ProjectCollection(ctx, foreign, draft.ID); err == nil {
				t.Fatal("revoked owner grant read private cleanup metadata")
			}
			cleanedInput := collectionInput(scope.Owners[0], "", second)
			cleanedInput.ExpectedRevision = managed.Revision
			cleaned, err := s.SaveProjectCollection(ctx, scope, draft.ID, cleanedInput)
			if err != nil || cleaned.Revision != managed.Revision+1 || cleaned.Version != managed.Version || len(cleaned.Items) != 1 || cleaned.Items[0].ContentID != second.ID {
				t.Fatalf("explicit cleanup=%#v err=%v", cleaned, err)
			}
			old, err := s.ReadPublishedProjectCollection(ctx, draft.ID, published.Version)
			if err != nil || len(old.Items) != 2 || old.Items[0].Available || old.Items[0].ContentID != "" || old.Items[0].Title != "" || old.Items[0].Cover != nil || old.Items[1].ContentID != second.ID {
				t.Fatalf("history changed or public cleanup metadata leaked: %#v err=%v", old, err)
			}
			if _, err = s.ReadContent(ctx, second.ID, second.Version); err != nil {
				t.Fatalf("cleanup removed valid source: %v", err)
			}
		})
	}
}

func TestProjectCollectionPrivateAvailabilityKeepsFixedSourceVersion(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	source := publishNativeReferenceContent(t, s, scope, "第一版标题", "availability-fixed-source")
	collection, err := s.SaveProjectCollection(ctx, scope, "", collectionInput(scope.Owners[0], "availability-fixed-create", source))
	if err != nil {
		t.Fatal(err)
	}
	draft, err := s.SaveContent(ctx, scope, source.ID, Draft{Title: "第二版标题", Body: "新正文", BodyFormat: "plain", Owner: source.Owner, Rights: "own", Revision: source.Revision})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.Preview(ctx, scope, source.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Publish(ctx, scope, source.ID, draft.Revision, preview["preview_token"].(string), "availability-fixed-v2"); err != nil {
		t.Fatal(err)
	}
	managed, err := s.ProjectCollection(ctx, scope, collection.ID)
	if err != nil || len(managed.Items) != 1 || !managed.Items[0].Available || managed.Items[0].ContentVersion != 1 || managed.Items[0].Title != source.Title {
		t.Fatalf("availability upgraded a fixed source version: %#v err=%v", managed, err)
	}
}

func TestProjectCollectionSourceRacesReportAllUnavailableReferences(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	first := publishNativeReferenceContent(t, s, scope, "撤回来源", "unavailable-first")
	second := publishNativeReferenceContent(t, s, scope, "删除来源", "unavailable-second")
	valid := publishNativeReferenceContent(t, s, scope, "有效来源", "unavailable-valid")
	input := collectionInput(scope.Owners[0], "unavailable-create", first, valid, second)
	collection, err := s.SaveProjectCollection(ctx, scope, "", input)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.PreviewProjectCollection(ctx, scope, collection.ID, collection.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Revoke(ctx, scope, first.ID, first.Revision, "撤回", "unavailable-revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DeleteCreatedContent(ctx, scope, second.ID, second.Revision); err != nil {
		t.Fatal(err)
	}
	input.ExpectedRevision = collection.Revision
	input.IdempotencyKey = "unavailable-new-create"
	cases := []struct {
		name string
		run  func() error
	}{
		{"create", func() error { _, err := s.SaveProjectCollection(ctx, scope, "", input); return err }},
		{"update", func() error { _, err := s.SaveProjectCollection(ctx, scope, collection.ID, input); return err }},
		{"preview", func() error {
			_, err := s.PreviewProjectCollection(ctx, scope, collection.ID, collection.Revision)
			return err
		}},
		{"publish", func() error {
			_, err := s.PublishProjectCollection(ctx, scope, collection.ID, collection.Revision, preview.PreviewToken, "unavailable-publish")
			return err
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := test.run()
			var missing *ProjectCollectionSourcesError
			var status *Error
			if !errors.As(err, &missing) || !errors.As(err, &status) || status.Status != 404 || len(missing.UnavailableItems) != 2 || missing.UnavailableItems[0] != input.Items[0] || missing.UnavailableItems[1] != input.Items[2] {
				t.Fatalf("unavailable error=%#v status=%#v err=%v", missing, status, err)
			}
		})
	}
	managed, err := s.ProjectCollection(ctx, scope, collection.ID)
	if err != nil || managed.Revision != collection.Revision || managed.Version != 0 || len(managed.Items) != 3 {
		t.Fatalf("failed write mutated collection: %#v err=%v", managed, err)
	}
}

func TestProjectCollectionSourceReadFailureIsNotUnavailableReference(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	source := publishNativeReferenceContent(t, s, scope, "损坏来源", "availability-corrupt-source")
	input := collectionInput(scope.Owners[0], "availability-corrupt-create", source)
	collection, err := s.SaveProjectCollection(ctx, scope, "", input)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		row, err := r.Get("content", source.ID)
		if err != nil {
			return err
		}
		row.Payload = json.RawMessage(`{"broken"`)
		return r.Put(row)
	}); err != nil {
		t.Fatal(err)
	}
	_, readErr := s.ProjectCollection(ctx, scope, collection.ID)
	input.ExpectedRevision = collection.Revision
	_, writeErr := s.SaveProjectCollection(ctx, scope, collection.ID, input)
	for _, err := range []error{readErr, writeErr} {
		var clientError *Error
		var missing *ProjectCollectionSourcesError
		if err == nil || errors.As(err, &clientError) || errors.As(err, &missing) {
			t.Fatalf("storage failure disguised as unavailable reference: %T %v", err, err)
		}
	}
}
