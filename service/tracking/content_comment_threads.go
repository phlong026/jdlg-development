package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
)

func readContentComment(r Repository, owner, target, id string) (Record, storedContentComment, error) {
	var comment storedContentComment
	if !validID(id) {
		return Record{}, comment, fail(404, "评论不存在")
	}
	row, err := r.Get(contentCommentKind, id)
	if errors.Is(err, ErrNotFound) {
		return Record{}, comment, fail(404, "评论不存在")
	}
	if err != nil {
		return Record{}, comment, err
	}
	if row.ID != id || json.Unmarshal(row.Payload, &comment) != nil || !validStoredContentComment(row, comment, owner, target) {
		return Record{}, comment, fail(404, "评论不存在")
	}
	return row, comment, nil
}

// A reply to another reply stays in the same conversation. If its original
// root was removed, the surviving reply can start its own conversation.
func commentThreadRoot(r Repository, owner, target, id string) (string, error) {
	_, comment, err := readContentComment(r, owner, target, id)
	if err != nil {
		return "", err
	}
	if comment.DeletedAt != nil {
		return "", fail(404, "评论不存在")
	}
	if comment.ParentID != "" {
		_, parent, err := readContentComment(r, owner, target, comment.ParentID)
		if err != nil {
			return "", err
		}
		if parent.DeletedAt == nil {
			return comment.ParentID, nil
		}
	}
	return id, nil
}

func commentLikeTarget(target, commentID string) string {
	return hash(target + "\x00" + commentID)
}

func (s *Service) SetContentCommentLike(ctx context.Context, id string, version int, actor int64, commentID string, active bool) (int, error) {
	return s.setCommentLike(ctx, s.publishedInteractionResolver(id, version), actor, commentID, active)
}

func (s *Service) setCommentLike(ctx context.Context, resolve contentInteractionResolver, actor int64, commentID string, active bool) (int, error) {
	resolveComment := func(r Repository) (Content, string, error) {
		content, target, err := resolve(r)
		if err != nil {
			return Content{}, "", err
		}
		_, comment, err := readContentComment(r, content.Owner, target, commentID)
		if err != nil {
			return Content{}, "", err
		}
		if comment.DeletedAt != nil {
			return Content{}, "", fail(404, "评论不存在")
		}
		return content, commentLikeTarget(target, commentID), nil
	}
	return s.setContentReaction(ctx, resolveComment, actor, commentLikeKind, active)
}

func loadCommentLikes(r Repository, page []ContentComment, owner, target string, actor int64) error {
	if len(page) == 0 {
		return nil
	}
	targets := make([]string, len(page))
	for i, comment := range page {
		targets[i] = commentLikeTarget(target, comment.ID)
	}
	sort.Strings(targets)
	rows, err := scopedRecords(r, commentLikeKind, RecordQuery{Owners: []string{owner}, ContentIDs: targets})
	if err != nil {
		return err
	}
	byTarget := make(map[string][]Record, len(page))
	for _, row := range rows {
		byTarget[row.Content] = append(byTarget[row.Content], row)
	}
	for i := range page {
		key := commentLikeTarget(target, page[i].ID)
		count, liked, err := validateReactionRows(byTarget[key], commentLikeKind, owner, key, actor)
		if err != nil {
			return err
		}
		page[i].LikeCount, page[i].Liked = count, liked
	}
	return nil
}

// Preserve the old newest-first order for top-level comments. Traverse each
// conversation oldest reply first. Tombstones keep cursors stable across
// deletion, but neither the deleted text nor its author is projected.
func (out *ContentInteractions) pageComments(rows []Record, content Content, target string, actor int64, cursor string, limit int) error {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].At.Equal(rows[j].At) {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].At.Before(rows[j].At)
	})
	comments := make(map[string]storedContentComment, len(rows))
	replies := make(map[string][]int)
	var stack []int
	for i, row := range rows {
		var stored storedContentComment
		if json.Unmarshal(row.Payload, &stored) != nil || !validStoredContentComment(row, stored, content.Owner, target) {
			return ErrUnavailable
		}
		// Filter by the stored parent before counting, pagination and orphan handling.
		// Deleting a parent must never promote its replies on a flat reader.
		if !out.CommentThreads && stored.ParentID != "" {
			continue
		}
		comments[row.ID] = stored
		if stored.DeletedAt == nil {
			out.CommentCount++
		}
		if stored.ParentID == "" {
			stack = append(stack, i)
		} else {
			replies[stored.ParentID] = append(replies[stored.ParentID], i)
		}
	}
	pastCursor := cursor == ""
	for len(stack) > 0 {
		row := rows[stack[len(stack)-1]]
		stack = stack[:len(stack)-1]
		children := replies[row.ID]
		for i := len(children) - 1; i >= 0; i-- {
			stack = append(stack, children[i])
		}
		if !pastCursor {
			pastCursor = row.ID == cursor
			continue
		}
		comment := comments[row.ID]
		if comment.DeletedAt != nil {
			continue
		}
		if len(out.Comments) == limit {
			out.NextCursor = out.Comments[limit-1].ID
			break
		}
		if comments[comment.ParentID].DeletedAt != nil {
			comment.ParentID = ""
		}
		out.Comments = append(out.Comments, ContentComment{
			ID: row.ID, Text: comment.Text, CreatedAt: row.At, ActorID: comment.ActorID,
			ParentID: comment.ParentID, Mine: comment.ActorID == actor, IsAuthor: comment.ActorID == content.CreatorID,
		})
	}
	if !pastCursor {
		return fail(400, "分页标识无效")
	}
	return nil
}
