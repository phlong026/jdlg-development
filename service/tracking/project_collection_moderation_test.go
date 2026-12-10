package tracking

import (
	"context"
	"errors"
	"testing"
)

func TestProjectCollectionPublicationModeratesNewPublicText(t *testing.T) {
	for _, chapters := range []bool{false, true} {
		name := "flat"
		if chapters {
			name = "chapters"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, scope := fixture(t)
			probe := &txProbeStore{memoryStore: s.Store.(*memoryStore)}
			s.Store = probe
			work := publishNativeReferenceContent(t, s, scope, "已有不可变标题", "collection-existing-work")
			input := collectionInput(scope.Owners[0], "moderated-collection-root", work)
			input.Title, input.Description = "合集标题", "合集简介"
			root, err := s.SaveProjectCollection(ctx, scope, "", input)
			if err != nil {
				t.Fatal(err)
			}
			child := createCollectionChapter(t, s, scope, root.ID, "章节名", "moderated-collection-child", work)
			var preview ProjectCollectionPreview
			publish := s.PublishProjectCollection
			if chapters {
				preview, err = s.PreviewProjectCollectionChapters(ctx, scope, root.ID, root.Revision, []string{child.ID})
				publish = s.PublishProjectCollectionChapters
			} else {
				preview, err = s.PreviewProjectCollection(ctx, scope, root.ID, root.Revision)
			}
			if err != nil {
				t.Fatal(err)
			}
			wantBody := root.Description
			if chapters {
				wantBody += "\n" + child.Title
			}
			var calls int
			reject := true
			s.ModeratePublication = func(_ context.Context, actor Scope, content Content) error {
				if probe.active.Load() != 0 {
					t.Fatal("collection moderation held tracking transaction")
				}
				calls++
				if actor.Actor != scope.Actor || content.CreatorID != actor.Actor || content.ContentOrigin != ContentOriginWorkbench ||
					content.ID != root.ID || content.Title != root.Title || content.Body != wantBody {
					t.Fatalf("incorrect content sent for moderation: %+v", content)
				}
				if reject {
					return ErrWechatTextRejected
				}
				return nil
			}
			if _, err = publish(ctx, scope, root.ID, root.Revision, "invalid-preview", "moderate-collection-publish"); err == nil || calls != 0 {
				t.Fatalf("invalid preview must fail before moderation; calls=%d err=%v", calls, err)
			}
			if _, err = publish(ctx, scope, root.ID, root.Revision, preview.PreviewToken, "moderate-collection-publish"); !errors.Is(err, ErrWechatTextRejected) {
				t.Fatalf("rejected publication = %v", err)
			}
			if _, err = s.ReadPublishedProjectCollection(ctx, root.ID, 1); err == nil {
				t.Fatal("rejection left a public version")
			}
			reject = false
			for range 2 {
				output, err := publish(ctx, scope, root.ID, root.Revision, preview.PreviewToken, "moderate-collection-publish")
				if err != nil || output.Version != 1 {
					t.Fatalf("publish replay: version=%d err=%v", output.Version, err)
				}
			}
			if calls != 2 {
				t.Fatalf("moderation calls = %d; want rejection and successful publish only", calls)
			}
		})
	}
}

func TestProjectCollectionChapterPublicationRechecksChangedChapterAfterModeration(t *testing.T) {
	ctx := context.Background()
	s, scope := fixture(t)
	work := publishNativeReferenceContent(t, s, scope, "已有标题", "rechecked-collection-work")
	root := createCollectionChapter(t, s, scope, "", "主合集", "rechecked-collection-root", work)
	child := createCollectionChapter(t, s, scope, root.ID, "原章节", "rechecked-collection-child", work)
	preview, err := s.PreviewProjectCollectionChapters(ctx, scope, root.ID, root.Revision, []string{child.ID})
	if err != nil {
		t.Fatal(err)
	}
	s.ModeratePublication = func(context.Context, Scope, Content) error {
		edit := collectionInput(scope.Owners[0], "", work)
		edit.Title, edit.ExpectedRevision = "修改后的未审核章节", child.Revision
		_, err := s.SaveProjectCollection(ctx, scope, child.ID, edit)
		return err
	}
	if _, err = s.PublishProjectCollectionChapters(ctx, scope, root.ID, root.Revision, preview.PreviewToken, "rechecked-collection-publish"); err == nil {
		t.Fatal("published chapters changed during the external moderation call")
	}
	if _, err = s.ReadPublishedProjectCollection(ctx, root.ID, 1); err == nil {
		t.Fatal("changed chapter left a public version")
	}
}
