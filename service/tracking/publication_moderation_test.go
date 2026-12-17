package tracking

import (
	"context"
	"errors"
	"testing"
	"time"
)

func publicationModerationFixture(t *testing.T) (*Service, *txProbeStore, Scope, Content, string) {
	t.Helper()
	s, scope := fixture(t)
	probe := &txProbeStore{memoryStore: s.Store.(*memoryStore)}
	s.Store = probe
	ctx := context.Background()
	draft, err := s.SaveContent(ctx, scope, "", Draft{Title: "庭院方案", Body: "公开正文", Rights: "own", Owner: scope.Owners[0]})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return s, probe, scope, draft, preview["preview_token"].(string)
}

func TestPublishModeratesOnlyAuthorizedCurrentDraftOutsideTransactions(t *testing.T) {
	s, store, scope, draft, preview := publicationModerationFixture(t)
	ctx := context.Background()
	calls := 0
	s.ModeratePublication = func(_ context.Context, actor Scope, content Content) error {
		if store.active.Load() != 0 {
			t.Fatal("moderation called inside a tracking transaction")
		}
		calls++
		if actor.Actor != scope.Actor || content.ID != draft.ID || content.Revision != draft.Revision ||
			content.Title != draft.Title || content.Body != draft.Body || content.Status != "draft" {
			t.Fatalf("incorrect revision sent for moderation: %+v", content)
		}
		return ErrWechatTextRejected
	}

	foreignScope := scope
	foreignScope.Owners = []string{"another-owner"}
	for _, candidate := range []struct {
		scope    Scope
		revision int
		preview  string
	}{
		{foreignScope, draft.Revision, preview},
		{scope, draft.Revision + 1, preview},
		{scope, draft.Revision, "invalid-preview"},
	} {
		if _, err := s.Publish(ctx, candidate.scope, draft.ID, candidate.revision, candidate.preview, "screen-publish-key"); err == nil {
			t.Fatal("invalid publish preflight passed")
		}
	}
	if calls != 0 {
		t.Fatalf("moderation called %d times for invalid preflight", calls)
	}
	if _, err := s.Publish(ctx, scope, draft.ID, draft.Revision, preview, "screen-publish-key"); !errors.Is(err, ErrWechatTextRejected) {
		t.Fatalf("Publish with rejected text = %v", err)
	}
	if _, err := s.ReadManagedContent(ctx, scope, draft.ID, 1); err == nil {
		t.Fatal("rejected content left a readable publication")
	}
	if calls != 1 {
		t.Fatalf("moderation calls = %d, want 1", calls)
	}

	s.ModeratePublication = func(_ context.Context, _ Scope, _ Content) error {
		calls++
		return nil
	}
	if _, err := s.Publish(ctx, scope, draft.ID, draft.Revision, preview, "screen-publish-key"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(ctx, scope, draft.ID, draft.Revision, "invalid-preview", "screen-publish-key"); err != nil {
		t.Fatalf("successful idempotent retry = %v", err)
	}
	if calls != 2 {
		t.Fatalf("moderation calls = %d after the idempotent replay; want 2", calls)
	}
}

func TestPublishRevalidatesDraftAndPreviewAfterModeration(t *testing.T) {
	for _, name := range []string{"draft edited", "preview expired"} {
		t.Run(name, func(t *testing.T) {
			s, store, scope, draft, preview := publicationModerationFixture(t)
			ctx := context.Background()
			s.ModeratePublication = func(context.Context, Scope, Content) error {
				if store.active.Load() != 0 {
					t.Fatal("moderation called inside a tracking transaction")
				}
				if name == "draft edited" {
					_, err := s.SaveContent(ctx, scope, draft.ID, Draft{
						Title: "未经审核的新标题", Body: "新正文", Rights: "own", Owner: draft.Owner, Revision: draft.Revision,
					})
					return err
				}
				later := s.Now().Add(16 * time.Minute)
				s.Now = func() time.Time { return later }
				return nil
			}
			if _, err := s.Publish(ctx, scope, draft.ID, draft.Revision, preview, "screen-publish-key"); err == nil {
				t.Fatal("invalidated publish passed despite intervening change")
			}
			if _, err := s.ReadManagedContent(ctx, scope, draft.ID, 1); err == nil {
				t.Fatal("invalidated content left a readable publication")
			}
		})
	}
}
