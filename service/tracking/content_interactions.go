package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

const (
	contentCommentKind  = "content_comment"
	commentLikeKind     = "comment_like"
	contentLikeKind     = "content_like"
	contentFavoriteKind = "content_favorite"
)

type ContentComment struct {
	ID        string    `json:"comment_id"`
	ParentID  string    `json:"parent_id"`
	IsAuthor  bool      `json:"is_author"`
	Liked     bool      `json:"liked"`
	LikeCount int       `json:"like_count"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
	Mine      bool      `json:"mine"`
	ActorID   int64     `json:"-"`
}

// CommentPage defaults to the flat contract used by readers without reply support.
type CommentPage struct {
	Cursor         string
	Limit          int
	IncludeReplies bool
}

type ContentInteractions struct {
	CommentThreads bool             `json:"-"`
	RequiresLogin  bool             `json:"-"`
	LikeCount      int              `json:"like_count"`
	FavoriteCount  int              `json:"favorite_count"`
	CommentCount   int              `json:"comment_count"`
	Liked          bool             `json:"liked"`
	Favorited      bool             `json:"favorited"`
	Comments       []ContentComment `json:"comments"`
	NextCursor     string           `json:"next_cursor,omitempty"`
}

type contentReaction struct {
	ActorID int64  `json:"actor_id"`
	Target  string `json:"target"`
}

type storedContentComment struct {
	ActorID   int64      `json:"actor_id"`
	Target    string     `json:"target"`
	ParentID  string     `json:"parent_id,omitempty"`
	Text      string     `json:"text"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

func contentInteractionTarget(id string, version int) (string, error) {
	if !validID(id) || version <= 0 {
		return "", fail(404, "内容不可访问")
	}
	return hash(contentKey(id, version)), nil
}

func (s *Service) interactionContent(r Repository, id string, version int) (Content, string, error) {
	var empty Content
	target, err := contentInteractionTarget(id, version)
	if err != nil {
		return empty, "", err
	}
	if err = s.Config.validateRoute(publishedReaderRoute); err != nil {
		return empty, "", err
	}
	master, snapshot, err := s.availablePublishedContent(r, id, version)
	if err != nil {
		return empty, "", err
	}
	if master.ID != id || snapshot.ID != id || snapshot.Version != version || master.Owner == "" || snapshot.Owner != master.Owner {
		return empty, "", fail(404, "内容不可访问")
	}
	return snapshot, target, nil
}

// The resolver checks access and selects the storage target inside the read or write transaction.
type contentInteractionResolver func(Repository) (Content, string, error)

func (s *Service) publishedInteractionResolver(id string, version int) contentInteractionResolver {
	return func(r Repository) (Content, string, error) {
		return s.interactionContent(r, id, version)
	}
}

func reactionID(kind, target string, actor int64) string {
	return hash(fmt.Sprintf("%s:%s:%d", kind, target, actor))
}

func contentInteractionRecord(kind, id, owner, target string, actor int64, at time.Time, payload any) Record {
	row := record(kind, id, owner, at, payload)
	row.Content = target
	row.Visitor = "u:" + strconv.FormatInt(actor, 10)
	return row
}

func duplicateContentReaction(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}

func validateContentReaction(r Repository, kind, key, owner, target string, actor int64) error {
	row, err := r.Get(kind, key)
	if err != nil {
		return err
	}
	_, selected, err := validateReactionRows([]Record{row}, kind, owner, target, actor)
	if err != nil {
		return err
	}
	if !selected {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) setContentReaction(ctx context.Context, resolve contentInteractionResolver, actor int64, kind string, active bool) (int, error) {
	if actor <= 0 {
		return 0, fail(401, "未登录")
	}
	started := time.Now()
	var workStarted time.Time
	count := 0
	err := s.transaction(ctx, func(r Repository) error {
		workStarted = time.Now()
		content, target, err := resolve(r)
		if err != nil {
			return err
		}
		key := reactionID(kind, target, actor)
		row, err := r.Get(kind, key)
		switch {
		case active && errors.Is(err, ErrNotFound):
			reaction := contentReaction{ActorID: actor, Target: target}
			if err = r.Insert(contentInteractionRecord(kind, key, content.Owner, target, actor, s.Now(), reaction)); err != nil {
				// The deterministic key makes repeated writes idempotent. A concurrent
				// request can win after Get and before Insert, so accept only a MySQL
				// duplicate whose committed row still matches this actor and version.
				if !duplicateContentReaction(err) {
					return err
				}
				if err = validateContentReaction(r, kind, key, content.Owner, target, actor); err != nil {
					return err
				}
			}
		case active && err != nil:
			return err
		case active:
			if err = validateContentReaction(r, kind, key, content.Owner, target, actor); err != nil {
				return err
			}
		case !active && errors.Is(err, ErrNotFound):
			// Explicit false is idempotent.
		case !active && err != nil:
			return err
		default:
			if _, selected, validateErr := validateReactionRows([]Record{row}, kind, content.Owner, target, actor); validateErr != nil || !selected {
				if validateErr != nil {
					return validateErr
				}
				return ErrUnavailable
			}
			if err = r.Remove(kind, key); err != nil {
				return err
			}
		}
		rows, err := scopedRecords(r, kind, RecordQuery{Content: target})
		if err != nil {
			return err
		}
		count, _, err = validateReactionRows(rows, kind, content.Owner, target, actor)
		return err
	})
	if elapsed := time.Since(started); elapsed >= 300*time.Millisecond {
		wait := elapsed
		if !workStarted.IsZero() {
			wait = workStarted.Sub(started)
		}
		log.Printf("[content-interactions] slow write kind=%s duration_ms=%d transaction_wait_ms=%d failed=%t",
			kind, elapsed.Milliseconds(), wait.Milliseconds(), err != nil)
	}
	return count, err
}

func (s *Service) SetContentLike(ctx context.Context, id string, version int, actor int64, active bool) (int, error) {
	return s.setContentReaction(ctx, s.publishedInteractionResolver(id, version), actor, contentLikeKind, active)
}

func (s *Service) SetContentFavorite(ctx context.Context, id string, version int, actor int64, active bool) (int, error) {
	return s.setContentReaction(ctx, s.publishedInteractionResolver(id, version), actor, contentFavoriteKind, active)
}

func (s *Service) AddContentComment(ctx context.Context, id string, version int, actor int64, text string) (ContentComment, error) {
	return s.AddContentReply(ctx, id, version, actor, "", text)
}

func (s *Service) AddContentReply(ctx context.Context, id string, version int, actor int64, parentID, text string) (ContentComment, error) {
	return s.addContentComment(ctx, s.publishedInteractionResolver(id, version), actor, parentID, text)
}

func (s *Service) addContentComment(ctx context.Context, resolve contentInteractionResolver, actor int64, parentID, text string) (ContentComment, error) {
	var out ContentComment
	if actor <= 0 {
		return out, fail(401, "未登录")
	}
	text = strings.TrimSpace(text)
	if count := utf8.RuneCountInString(text); count < 1 || count > 500 {
		return out, fail(400, "评论需为1至500个字")
	}
	resolveReply := func(r Repository) (Content, string, string, error) {
		content, target, err := resolve(r)
		if err != nil || parentID == "" {
			return content, target, "", err
		}
		root, err := commentThreadRoot(r, content.Owner, target, parentID)
		return content, target, root, err
	}
	if s.ModerateComment != nil {
		// Run the network check outside the storage transaction. Resolve the
		// target again before saving in case its access changed during review.
		if err := s.readTransaction(ctx, func(r Repository) error {
			_, _, _, err := resolveReply(r)
			return err
		}); err != nil {
			return out, err
		}
		if err := s.ModerateComment(ctx, actor, text); err != nil {
			return out, err
		}
	}
	err := s.transaction(ctx, func(r Repository) error {
		content, target, root, err := resolveReply(r)
		if err != nil {
			return err
		}
		now := s.Now()
		out = ContentComment{ID: opaque(), ParentID: root, Text: text, CreatedAt: now, Mine: true, ActorID: actor, IsAuthor: actor == content.CreatorID}
		stored := storedContentComment{ActorID: actor, Target: target, Text: text, ParentID: root}
		return r.Insert(contentInteractionRecord(contentCommentKind, out.ID, content.Owner, target, actor, now, stored))
	})
	return out, err
}

func (s *Service) DeleteContentComment(ctx context.Context, id string, version int, actor int64, commentID string) error {
	return s.deleteContentComment(ctx, s.publishedInteractionResolver(id, version), actor, commentID)
}

func (s *Service) deleteContentComment(ctx context.Context, resolve contentInteractionResolver, actor int64, commentID string) error {
	if actor <= 0 {
		return fail(401, "未登录")
	}
	return s.transaction(ctx, func(r Repository) error {
		content, target, err := resolve(r)
		if err != nil {
			return err
		}
		row, comment, err := readContentComment(r, content.Owner, target, commentID)
		if err != nil {
			return err
		}
		if comment.ActorID != actor {
			return fail(403, "只能删除自己的评论")
		}
		if comment.DeletedAt != nil {
			return nil
		}
		now := s.Now()
		comment.DeletedAt = &now
		row.Payload = marshal(comment)
		return r.Put(row)
	})
}

func validateReactionRows(rows []Record, kind, owner, target string, actor int64) (count int, selected bool, err error) {
	for _, row := range rows {
		var reaction contentReaction
		if json.Unmarshal(row.Payload, &reaction) != nil || reaction.ActorID <= 0 || reaction.Target != target || row.Kind != kind || row.Content != target || row.Owner != owner || row.Visitor != "u:"+strconv.FormatInt(reaction.ActorID, 10) || row.ID != reactionID(kind, target, reaction.ActorID) {
			return 0, false, ErrUnavailable
		}
		count++
		if actor > 0 && reaction.ActorID == actor {
			selected = true
		}
	}
	return count, selected, nil
}

func (s *Service) ContentInteractions(ctx context.Context, id string, version int, actor int64, page CommentPage) (ContentInteractions, error) {
	return s.contentInteractions(ctx, s.publishedInteractionResolver(id, version), actor, page)
}

func (s *Service) contentInteractions(ctx context.Context, resolve contentInteractionResolver, actor int64, page CommentPage) (ContentInteractions, error) {
	cursor, limit := page.Cursor, page.Limit
	out := ContentInteractions{Comments: []ContentComment{}, CommentThreads: page.IncludeReplies}
	if cursor != "" && !validID(cursor) {
		return out, fail(400, "分页标识无效")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		content, target, err := resolve(r)
		if err != nil {
			return err
		}
		// Carry the same stored origin used by the reader out of this snapshot.
		// Guests must not scan protected comments or their reaction records.
		out.RequiresLogin = ContentRequiresLogin(content)
		if out.RequiresLogin && actor <= 0 {
			return fail(401, "未登录")
		}
		likes, err := scopedRecords(r, contentLikeKind, RecordQuery{Content: target})
		if err != nil {
			return err
		}
		out.LikeCount, out.Liked, err = validateReactionRows(likes, contentLikeKind, content.Owner, target, actor)
		if err != nil {
			return err
		}
		favorites, err := scopedRecords(r, contentFavoriteKind, RecordQuery{Content: target})
		if err != nil {
			return err
		}
		out.FavoriteCount, out.Favorited, err = validateReactionRows(favorites, contentFavoriteKind, content.Owner, target, actor)
		if err != nil {
			return err
		}
		rows, err := scopedRecords(r, contentCommentKind, RecordQuery{Content: target})
		if err != nil {
			return err
		}
		if err := out.pageComments(rows, content, target, actor, cursor, limit); err != nil {
			return err
		}
		if !page.IncludeReplies {
			return nil
		}
		return loadCommentLikes(r, out.Comments, content.Owner, target, actor)
	})
	return out, err
}

func validStoredContentComment(row Record, stored storedContentComment, owner, target string) bool {
	count := utf8.RuneCountInString(stored.Text)
	return (stored.ParentID == "" || validID(stored.ParentID) && stored.ParentID != row.ID) &&
		stored.ActorID > 0 && stored.Target == target && count >= 1 && count <= 500 && stored.Text == strings.TrimSpace(stored.Text) &&
		row.Kind == contentCommentKind && row.Content == target && row.Owner == owner && row.Visitor == "u:"+strconv.FormatInt(stored.ActorID, 10) && validID(row.ID)
}
