package tracking

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

type concurrentReactionStore struct {
	Store
	kind string
	key  string
}

type concurrentReactionRepo struct {
	Repository
	kind   string
	key    string
	hidden bool
}

func (s concurrentReactionStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.Store.Transaction(ctx, tenant, func(r Repository) error {
		return fn(&concurrentReactionRepo{Repository: r, kind: s.kind, key: s.key})
	})
}

func (r *concurrentReactionRepo) Get(kind, id string) (Record, error) {
	if !r.hidden && kind == r.kind && id == r.key {
		r.hidden = true
		return Record{}, ErrNotFound
	}
	return r.Repository.Get(kind, id)
}

func (r *concurrentReactionRepo) Insert(row Record) error {
	if row.Kind == r.kind && row.ID == r.key {
		return &mysqlDriver.MySQLError{Number: 1062, Message: "duplicate reaction"}
	}
	return r.Repository.Insert(row)
}

type failingCommentGetStore struct {
	Store
	err error
}

type failingCommentGetRepo struct {
	Repository
	err error
}

func (s failingCommentGetStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.Store.Transaction(ctx, tenant, func(r Repository) error {
		return fn(failingCommentGetRepo{Repository: r, err: s.err})
	})
}

func (r failingCommentGetRepo) Get(kind, id string) (Record, error) {
	if kind == contentCommentKind {
		return Record{}, r.err
	}
	return r.Repository.Get(kind, id)
}

func publishedInteractionFixture(t *testing.T) (*Service, Scope, Content) {
	t.Helper()
	s, scope := fixture(t)
	ctx := context.Background()
	draft, err := s.SaveContent(ctx, scope, "", Draft{Title: "互动笔记", Body: "正文", Rights: "own", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := s.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), "interaction-publish")
	if err != nil {
		t.Fatal(err)
	}
	return s, scope, published["content"].(Content)
}

func TestContentInteractionsAreIdempotentAndActorScoped(t *testing.T) {
	s, _, content := publishedInteractionFixture(t)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		if _, err := s.SetContentLike(ctx, content.ID, content.Version, 11, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetContentFavorite(ctx, content.ID, content.Version, 11, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetContentLike(ctx, content.ID, content.Version, 12, true); err != nil {
		t.Fatal(err)
	}

	got, err := s.ContentInteractions(ctx, content.ID, content.Version, 11, CommentPage{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if got.LikeCount != 2 || got.FavoriteCount != 1 || !got.Liked || !got.Favorited {
		t.Fatalf("unexpected interactions: %#v", got)
	}
	anonymous, err := s.ContentInteractions(ctx, content.ID, content.Version, 0, CommentPage{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if anonymous.Liked || anonymous.Favorited {
		t.Fatalf("anonymous viewer inherited account state: %#v", anonymous)
	}
	if _, err := s.SetContentLike(ctx, content.ID, content.Version, 11, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetContentLike(ctx, content.ID, content.Version, 11, false); err != nil {
		t.Fatal(err)
	}
	got, err = s.ContentInteractions(ctx, content.ID, content.Version, 11, CommentPage{Limit: 20})
	if err != nil || got.LikeCount != 1 || got.Liked {
		t.Fatalf("idempotent removal failed: %#v %v", got, err)
	}
}

func TestConcurrentContentReactionWritesRemainIdempotent(t *testing.T) {
	s, _, content := publishedInteractionFixture(t)
	ctx := context.Background()
	const requests = 12
	var wg sync.WaitGroup
	errs := make(chan error, requests)
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.SetContentLike(ctx, content.ID, content.Version, 11, true)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ContentInteractions(ctx, content.ID, content.Version, 11, CommentPage{Limit: 20})
	if err != nil || got.LikeCount != 1 || !got.Liked {
		t.Fatalf("concurrent reaction result = %#v, %v", got, err)
	}
}

func TestContentReactionAcceptsOnlyMatchingDuplicateWinner(t *testing.T) {
	s, _, content := publishedInteractionFixture(t)
	ctx := context.Background()
	target, err := contentInteractionTarget(content.ID, content.Version)
	if err != nil {
		t.Fatal(err)
	}
	key := reactionID(contentLikeKind, target, 11)
	if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		reaction := contentReaction{ActorID: 11, Target: target}
		return r.Insert(contentInteractionRecord(contentLikeKind, key, content.Owner, target, 11, s.Now(), reaction))
	}); err != nil {
		t.Fatal(err)
	}
	s.Store = concurrentReactionStore{Store: s.Store, kind: contentLikeKind, key: key}
	count, err := s.SetContentLike(ctx, content.ID, content.Version, 11, true)
	if err != nil || count != 1 {
		t.Fatalf("duplicate winner result = %d, %v", count, err)
	}
}

func TestContentReactionRejectsOtherDatabaseErrorsAndMismatchedDuplicateWinner(t *testing.T) {
	if duplicateContentReaction(errors.New("storage unavailable")) || duplicateContentReaction(&mysqlDriver.MySQLError{Number: 1061, Message: "duplicate index name"}) {
		t.Fatal("non-1062 database error was treated as an idempotent reaction")
	}
	s, _, content := publishedInteractionFixture(t)
	ctx := context.Background()
	target, err := contentInteractionTarget(content.ID, content.Version)
	if err != nil {
		t.Fatal(err)
	}
	key := reactionID(contentLikeKind, target, 11)
	if err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		mismatched := contentReaction{ActorID: 12, Target: target}
		return r.Insert(contentInteractionRecord(contentLikeKind, key, content.Owner, target, 12, s.Now(), mismatched))
	}); err != nil {
		t.Fatal(err)
	}
	s.Store = concurrentReactionStore{Store: s.Store, kind: contentLikeKind, key: key}
	if _, err = s.SetContentLike(ctx, content.ID, content.Version, 11, true); err == nil {
		t.Fatal("mismatched duplicate winner was accepted")
	}
}

func TestContentCommentsValidatePaginateAndSoftDelete(t *testing.T) {
	s, _, content := publishedInteractionFixture(t)
	ctx := context.Background()
	now := s.Now()
	s.Now = func() time.Time { return now }

	if _, err := s.AddContentComment(ctx, content.ID, content.Version, 11, " \n "); err == nil {
		t.Fatal("blank comment accepted")
	}
	tooLong := make([]rune, 501)
	for i := range tooLong {
		tooLong[i] = '好'
	}
	if _, err := s.AddContentComment(ctx, content.ID, content.Version, 11, string(tooLong)); err == nil {
		t.Fatal("overlong comment accepted")
	}

	comments := make([]ContentComment, 0, 3)
	for i, text := range []string{"第一条", "第二条", "第三条"} {
		now = now.Add(time.Second)
		comment, err := s.AddContentComment(ctx, content.ID, content.Version, int64(11+i%2), text)
		if err != nil {
			t.Fatal(err)
		}
		comments = append(comments, comment)
	}
	first, err := s.ContentInteractions(ctx, content.ID, content.Version, 11, CommentPage{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if first.CommentCount != 3 || len(first.Comments) != 2 || first.Comments[0].Text != "第三条" || first.NextCursor == "" {
		t.Fatalf("first page = %#v", first)
	}
	second, err := s.ContentInteractions(ctx, content.ID, content.Version, 11, CommentPage{Cursor: first.NextCursor, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Comments) != 1 || second.Comments[0].Text != "第一条" || second.NextCursor != "" {
		t.Fatalf("second page = %#v", second)
	}

	if err := s.DeleteContentComment(ctx, content.ID, content.Version, 12, comments[0].ID); err == nil {
		t.Fatal("another account deleted comment")
	}
	if err := s.DeleteContentComment(ctx, content.ID, content.Version, 11, comments[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteContentComment(ctx, content.ID, content.Version, 11, comments[0].ID); err != nil {
		t.Fatal("repeated delete must be idempotent:", err)
	}
	got, err := s.ContentInteractions(ctx, content.ID, content.Version, 11, CommentPage{Limit: 20})
	if err != nil || got.CommentCount != 2 || len(got.Comments) != 2 {
		t.Fatalf("deleted comment remained visible: %#v %v", got, err)
	}
}

func TestContentInteractionsRejectUnpublishedForeignVersionAndRevokedContent(t *testing.T) {
	s, scope, content := publishedInteractionFixture(t)
	ctx := context.Background()

	if _, err := s.SetContentLike(ctx, content.ID, content.Version+1, 11, true); err == nil {
		t.Fatal("nonexistent version accepted")
	}
	if _, err := s.SetContentFavorite(ctx, content.ID, content.Version, 0, true); err == nil {
		t.Fatal("anonymous write accepted")
	}
	if _, err := s.AddContentComment(ctx, content.ID, content.Version, 0, "匿名评论"); err == nil {
		t.Fatal("anonymous comment accepted")
	}
	if _, err := s.Revoke(ctx, scope, content.ID, content.Revision, "撤回互动测试", "interaction-revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ContentInteractions(ctx, content.ID, content.Version, 11, CommentPage{Limit: 20}); err == nil {
		t.Fatal("revoked content interactions remained readable")
	}
	if _, err := s.SetContentLike(ctx, content.ID, content.Version, 11, true); err == nil {
		t.Fatal("revoked content accepted a write")
	}
}

func TestContentInteractionIndexFitsSchemaForMaximumContentID(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	id := strings.Repeat("a", 128)
	now := s.Now()
	content := Content{ID: id, Version: 1, Revision: 1, Title: "最长内容标识", Status: "published", Owner: "owner-a", PublishedAt: &now}
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		if err := r.Put(record("content", id, content.Owner, now, content)); err != nil {
			return err
		}
		return r.Put(record("version", contentKey(id, 1), content.Owner, now, content))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetContentLike(ctx, id, 1, 11, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		rows, err := scopedRecords(r, contentLikeKind, RecordQuery{})
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].Content != hash(contentKey(id, 1)) || len(rows[0].Content) != 64 {
			t.Fatalf("interaction index must be a fixed hash: %#v", rows)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteContentCommentPropagatesStorageFailure(t *testing.T) {
	s, _, content := publishedInteractionFixture(t)
	ctx := context.Background()
	comment, err := s.AddContentComment(ctx, content.ID, content.Version, 11, "保留真实存储错误")
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("comment storage unavailable")
	s.Store = failingCommentGetStore{Store: s.Store, err: want}
	if err = s.DeleteContentComment(ctx, content.ID, content.Version, 11, comment.ID); !errors.Is(err, want) {
		t.Fatalf("delete error = %v, want storage failure", err)
	}
}

func TestContentInteractionsAreIsolatedByPublishedVersion(t *testing.T) {
	s, scope, first := publishedInteractionFixture(t)
	ctx := context.Background()
	revised, err := s.SaveContent(ctx, scope, first.ID, Draft{Title: "互动笔记 V2", Body: "第二版", Rights: "own", Owner: "owner-a", Revision: first.Revision})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.Preview(ctx, scope, revised.ID, revised.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := s.Publish(ctx, scope, revised.ID, revised.Revision, preview["preview_token"].(string), "interaction-publish-v2")
	if err != nil {
		t.Fatal(err)
	}
	second := published["content"].(Content)
	if second.Version == first.Version {
		t.Fatal("second publish did not create a fixed version")
	}
	if _, err = s.SetContentLike(ctx, first.ID, first.Version, 11, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetContentFavorite(ctx, second.ID, second.Version, 12, true); err != nil {
		t.Fatal(err)
	}
	firstComment, err := s.AddContentComment(ctx, first.ID, first.Version, 11, "第一版评论")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetContentCommentLike(ctx, second.ID, second.Version, 12, firstComment.ID, true); trackingErrorStatus(err) != 404 {
		t.Fatalf("cross-version comment like: %v", err)
	}
	if _, err = s.AddContentReply(ctx, second.ID, second.Version, 12, firstComment.ID, "跨版本回复"); trackingErrorStatus(err) != 404 {
		t.Fatalf("cross-version comment reply: %v", err)
	}
	if _, err = s.AddContentComment(ctx, second.ID, second.Version, 12, "第二版评论"); err != nil {
		t.Fatal(err)
	}
	v1, err := s.ContentInteractions(ctx, first.ID, first.Version, 11, CommentPage{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ContentInteractions(ctx, second.ID, second.Version, 12, CommentPage{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if v1.LikeCount != 1 || v1.FavoriteCount != 0 || len(v1.Comments) != 1 || v1.Comments[0].Text != "第一版评论" {
		t.Fatalf("v1 interactions mixed: %#v", v1)
	}
	if v2.LikeCount != 0 || v2.FavoriteCount != 1 || len(v2.Comments) != 1 || v2.Comments[0].Text != "第二版评论" {
		t.Fatalf("v2 interactions mixed: %#v", v2)
	}
}

func TestContentReplyPaginationLikesAndDeletion(t *testing.T) {
	s, author, c := publishedInteractionFixture(t)
	ctx := t.Context()
	now := s.Now()
	s.Now = func() time.Time { return now }
	add := func(actor int64, parent, text string) ContentComment {
		t.Helper()
		now = now.Add(time.Second)
		comment, err := s.AddContentReply(ctx, c.ID, c.Version, actor, parent, text)
		if err != nil || !comment.Mine || comment.IsAuthor != (actor == author.Actor) {
			t.Fatalf("add %s: %+v %v", text, comment, err)
		}
		return comment
	}
	page := func(actor int64, after string, limit int) ContentInteractions {
		t.Helper()
		got, err := s.ContentInteractions(ctx, c.ID, c.Version, actor, CommentPage{Cursor: after, Limit: limit, IncludeReplies: true})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	older := add(10, "", "老评论")
	question := add(11, "", "有台阶吗")
	answer := add(author.Actor, question.ID, "留了缓坡")
	thanks := add(11, answer.ID, "谢谢")
	if thanks.ParentID != question.ID || answer.ParentID != question.ID {
		t.Fatalf("reply nesting must be one level: %+v %+v", answer, thanks)
	}
	for _, action := range []struct {
		actor  int64
		active bool
		want   int
	}{{11, true, 1}, {11, true, 1}, {12, true, 2}, {12, false, 1}, {12, false, 1}} {
		count, err := s.SetContentCommentLike(ctx, c.ID, c.Version, action.actor, answer.ID, action.active)
		if err != nil || count != action.want {
			t.Fatalf("comment like %+v: %d %v", action, count, err)
		}
	}
	first := page(11, "", 2)
	if first.CommentCount != 4 || first.LikeCount != 0 || first.Liked || len(first.Comments) != 2 ||
		first.Comments[0].ID != question.ID || first.Comments[0].Liked || first.Comments[1].ID != answer.ID ||
		first.NextCursor != answer.ID || !first.Comments[1].Liked || !first.Comments[1].IsAuthor || first.Comments[1].Mine {
		t.Fatalf("first page: %+v", first)
	}
	second := page(11, first.NextCursor, 2)
	if len(second.Comments) != 2 || second.Comments[0].ID != thanks.ID || second.Comments[1].ID != older.ID || second.NextCursor != "" {
		t.Fatalf("second page: %+v", second)
	}
	guest := page(0, "", 2)
	if guest.Comments[1].Liked || guest.Comments[1].LikeCount != 1 || guest.Comments[0].Mine {
		t.Fatalf("guest inherited viewer state: %+v", guest)
	}
	if err := s.DeleteContentComment(ctx, c.ID, c.Version, 11, question.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetContentCommentLike(ctx, c.ID, c.Version, 11, question.ID, true); trackingErrorStatus(err) != 404 {
		t.Fatalf("like on deleted comment: %v", err)
	}
	if _, err := s.AddContentReply(ctx, c.ID, c.Version, 11, question.ID, "旧的回复目标"); trackingErrorStatus(err) != 404 {
		t.Fatalf("reply to deleted comment: %v", err)
	}
	remaining := page(11, question.ID, 10)
	if remaining.CommentCount != 3 || len(remaining.Comments) != 3 || remaining.Comments[0].ID != answer.ID || remaining.Comments[0].ParentID != "" || !remaining.Comments[0].Liked {
		t.Fatalf("deleting the parent hid replies or invalidated the cursor: %+v", remaining)
	}
	newReply := add(11, answer.ID, "缓坡的尺寸呢")
	if newReply.ParentID != answer.ID || page(11, "", 10).Comments[1].ID != newReply.ID {
		t.Fatal("the surviving comment cannot receive replies")
	}
}

func TestContentCommentLikesUseOneScopedQueryPerPage(t *testing.T) {
	store := &indexedTestStore{rows: reviewStore{}, t: t}
	repo := indexedTestRepo{store}
	page := []ContentComment{{ID: "comment-001"}, {ID: "comment-002"}}
	for _, id := range []string{"comment-001", "comment-002", "off-page-003"} {
		key := commentLikeTarget("note-target", id)
		row := contentInteractionRecord(commentLikeKind, reactionID(commentLikeKind, key, 12), "owner-a", key, 12, time.Now(), contentReaction{ActorID: 12, Target: key})
		if err := repo.Insert(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := loadCommentLikes(repo, page, "owner-a", "note-target", 12); err != nil {
		t.Fatal(err)
	}
	if len(store.calls) != 1 || store.calls[0].kind != commentLikeKind || len(store.calls[0].query.ContentIDs) != 2 ||
		page[0].LikeCount != 1 || !page[0].Liked || page[1].LikeCount != 1 || !page[1].Liked {
		t.Fatalf("expected one batched lookup for visible comments only: calls=%+v page=%+v", store.calls, page)
	}
}

func TestContentReplyChecksParentBeforeAndAfterModeration(t *testing.T) {
	s, _, c := publishedInteractionFixture(t)
	ctx := t.Context()
	parent, err := s.AddContentComment(ctx, c.ID, c.Version, 11, "提问")
	if err != nil {
		t.Fatal(err)
	}
	reviews := 0
	s.ModerateComment = func(ctx context.Context, actor int64, text string) error {
		reviews++
		if actor != 12 || text != "回复" {
			t.Fatalf("unexpected moderation: %d %q", actor, text)
		}
		return s.DeleteContentComment(ctx, c.ID, c.Version, 11, parent.ID)
	}
	for _, id := range []string{"missing-comment", parent.ID} {
		if _, err := s.AddContentReply(ctx, c.ID, c.Version, 12, id, " 回复 "); trackingErrorStatus(err) != 404 {
			t.Fatalf("reply accepted without a live parent: %v", err)
		}
	}
	got, err := s.ContentInteractions(ctx, c.ID, c.Version, 12, CommentPage{Limit: 20, IncludeReplies: true})
	if err != nil || reviews != 1 || got.CommentCount != 0 {
		t.Fatalf("unexpected review count %d, comments %+v, err %v", reviews, got, err)
	}
}

type interactionReadCounter struct {
	Repository
	reads map[string]int
}

func (r interactionReadCounter) Get(kind, id string) (Record, error) {
	r.reads[kind]++
	return r.Repository.Get(kind, id)
}

func TestContentInteractionChecksEachContentRecordOnce(t *testing.T) {
	s, _, content := publishedInteractionFixture(t)
	ctx := context.Background()
	err := s.transaction(ctx, func(r Repository) error {
		counted := interactionReadCounter{Repository: r, reads: make(map[string]int)}
		if _, _, err := s.interactionContent(counted, content.ID, content.Version); err != nil {
			return err
		}
		for _, kind := range []string{"content_revoked", "content", "version"} {
			if got := counted.reads[kind]; got != 1 {
				t.Errorf("%s read %d times, want 1", kind, got)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestModeratedCommentRevalidatesTargetBeforeWriting(t *testing.T) {
	svc, scope, content := publishedInteractionFixture(t)
	moderated := false
	svc.ModerateComment = func(ctx context.Context, actor int64, text string) error {
		moderated = true
		if actor != 11 || text != "正常评论" {
			t.Fatalf("unexpected moderation input %d %q", actor, text)
		}
		// Simulate access changing while WeChat evaluates the text.
		_, err := svc.Revoke(ctx, scope, content.ID, content.Revision, "审核期间撤回", "moderated-comment-revoke")
		return err
	}
	_, err := svc.AddContentComment(t.Context(), content.ID, content.Version, 11, " 正常评论 ")
	if !moderated || err == nil {
		t.Fatalf("comment written after revocation: moderated=%v err=%v", moderated, err)
	}
	if err := svc.readTransaction(t.Context(), func(r Repository) error {
		rows, err := scopedRecords(r, contentCommentKind, RecordQuery{})
		if err != nil {
			return err
		}
		if len(rows) != 0 {
			t.Fatalf("unexpected persisted comments: %d", len(rows))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
