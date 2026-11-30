package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	contentTagKind           = "content_tag"
	contentTagAssignmentKind = "content_tag_assignment"
	contentTagCreateKind     = "content_tag_create"
	MaxContentTags           = 100
	MaxContentTagsPerNote    = 20
	MaxContentTagBatch       = 100
)

type ContentTag struct {
	ID        string    `json:"tag_id"`
	Name      string    `json:"name"`
	Revision  int       `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Status    string    `json:"-"`
}

type ContentTagPage struct {
	Items   []ContentTag `json:"items"`
	MaxTags int          `json:"max_tags"`
}

type ContentTagDeletion struct {
	TagID     string    `json:"tag_id"`
	Revision  int       `json:"revision"`
	Status    string    `json:"status"`
	DeletedAt time.Time `json:"deleted_at"`
}

type ContentTagAssignment struct {
	ContentID string   `json:"content_id"`
	TagIDs    []string `json:"tag_ids"`
}

type ContentTagAssignments struct {
	Items []ContentTagAssignment `json:"items"`
}

type contentTagStored struct {
	ContentTag
	Status string `json:"status,omitempty"`
	Actor  int64  `json:"actor"`
}

type contentTagCreateRequest struct {
	TagID string `json:"tag_id"`
	Name  string `json:"name"`
}

type contentTagAssignmentStored struct {
	ContentID string   `json:"content_id"`
	TagIDs    []string `json:"tag_ids"`
	Actor     int64    `json:"actor"`
}

func contentTagActorKey(actor int64) string { return actorVisitorKey(actor) }

func contentTagAccess(s *Service, scope Scope) error {
	return s.publishedMaterialAccess(scope)
}

func normalizeContentTagName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if len([]rune(name)) == 0 || len([]rune(name)) > 20 {
		return "", fail(400, "标签名称需为 1 至 20 个字")
	}
	return name, nil
}

func uniqueContentTagIDs(ids []string, limit int, label string) ([]string, error) {
	if len(ids) == 0 || len(ids) > limit {
		return nil, fail(400, fmt.Sprintf("%s数量需为 1 至 %d 个", label, limit))
	}
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if !validID(id) {
			return nil, fail(400, label+"标识无效")
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func contentTagRecord(tag ContentTag, actor int64, owner string, at time.Time) Record {
	row := record(contentTagKind, tag.ID, owner, at, contentTagStored{ContentTag: tag, Status: tag.Status, Actor: actor})
	row.Visitor = contentTagActorKey(actor)
	return row
}

func contentTagAssignmentID(actor int64, contentID string) string {
	return hash(fmt.Sprintf("content-tag-assignment:%d:%s", actor, contentID))
}

func contentTagAssignmentRecord(assignment contentTagAssignmentStored, owner string, at time.Time) Record {
	row := record(contentTagAssignmentKind, contentTagAssignmentID(assignment.Actor, assignment.ContentID), owner, at, assignment)
	row.Visitor = contentTagActorKey(assignment.Actor)
	row.Content = assignment.ContentID
	return row
}

func contentTagsIn(r Repository, scope Scope) ([]ContentTag, error) {
	rows, err := scopedRecords(r, contentTagKind, RecordQuery{VisitorKeys: []string{contentTagActorKey(scope.Actor)}, ExactVisitors: true})
	if err != nil {
		return nil, err
	}
	tags := make([]ContentTag, 0, len(rows))
	for _, row := range rows {
		var stored contentTagStored
		if json.Unmarshal(row.Payload, &stored) != nil || stored.Actor != scope.Actor || row.Visitor != contentTagActorKey(scope.Actor) {
			return nil, ErrUnavailable
		}
		stored.ContentTag.Status = stored.Status
		if stored.Status != "deleted" {
			tags = append(tags, stored.ContentTag)
		}
	}
	if len(tags) > MaxContentTags {
		return nil, ErrQueryTooLarge
	}
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Name == tags[j].Name {
			return tags[i].ID < tags[j].ID
		}
		return tags[i].Name < tags[j].Name
	})
	return tags, nil
}

func contentTagOwned(r Repository, scope Scope, id string) (ContentTag, error) {
	var out ContentTag
	if !validID(id) {
		return out, fail(404, "标签不可访问")
	}
	row, err := r.Get(contentTagKind, id)
	if err != nil {
		return out, fail(404, "标签不可访问")
	}
	var stored contentTagStored
	if json.Unmarshal(row.Payload, &stored) != nil {
		return out, ErrUnavailable
	}
	stored.ContentTag.Status = stored.Status
	if stored.Actor != scope.Actor || row.Visitor != contentTagActorKey(scope.Actor) || stored.Status == "deleted" {
		return out, fail(404, "标签不可访问")
	}
	return stored.ContentTag, nil
}

func (s *Service) ContentTags(ctx context.Context, scope Scope) (ContentTagPage, error) {
	out := ContentTagPage{Items: []ContentTag{}, MaxTags: MaxContentTags}
	if err := contentTagAccess(s, scope); err != nil {
		return out, err
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		var err error
		out.Items, err = contentTagsIn(r, scope)
		return err
	})
	return out, err
}

func (s *Service) SaveContentTag(ctx context.Context, scope Scope, id, name, idempotencyKey string, expectedRevision int) (ContentTag, error) {
	var out ContentTag
	if err := contentTagAccess(s, scope); err != nil {
		return out, err
	}
	name, err := normalizeContentTagName(name)
	if err != nil {
		return out, err
	}
	if id == "" && !validID(idempotencyKey) {
		return out, fail(400, "缺少幂等标识")
	}
	err = s.transaction(ctx, func(r Repository) error {
		now := s.Now().UTC()
		if id == "" {
			requestID := hash(fmt.Sprintf("content-tag:create:%d:%s", scope.Actor, idempotencyKey))
			if request, requestErr := decode[contentTagCreateRequest](r, contentTagCreateKind, requestID); requestErr == nil {
				if request.Name != name {
					return fail(409, "标签幂等参数冲突")
				}
				var ownedErr error
				out, ownedErr = contentTagOwned(r, scope, request.TagID)
				return ownedErr
			} else if !errors.Is(requestErr, ErrNotFound) {
				return requestErr
			}
			tags, listErr := contentTagsIn(r, scope)
			if listErr != nil {
				return listErr
			}
			for _, tag := range tags {
				if tag.Name == name {
					out = tag
					request := record(contentTagCreateKind, requestID, scope.Owners[0], now, contentTagCreateRequest{TagID: out.ID, Name: name})
					request.Visitor = contentTagActorKey(scope.Actor)
					return r.Insert(request)
				}
			}
			if len(tags) >= MaxContentTags {
				return fail(400, "标签最多 100 个")
			}
			out = ContentTag{ID: opaque(), Name: name, Revision: 1, CreatedAt: now, UpdatedAt: now}
			owner := scope.Owners[0]
			if putErr := r.Insert(contentTagRecord(out, scope.Actor, owner, now)); putErr != nil {
				return putErr
			}
			request := record(contentTagCreateKind, requestID, owner, now, contentTagCreateRequest{TagID: out.ID, Name: name})
			request.Visitor = contentTagActorKey(scope.Actor)
			return r.Insert(request)
		}

		existing, ownedErr := contentTagOwned(r, scope, id)
		if ownedErr != nil {
			return ownedErr
		}
		if existing.Revision != expectedRevision {
			return fail(409, "标签已更新，请重新读取")
		}
		tags, listErr := contentTagsIn(r, scope)
		if listErr != nil {
			return listErr
		}
		for _, tag := range tags {
			if tag.ID != existing.ID && tag.Name == name {
				return fail(409, "标签名称已存在")
			}
		}
		row, getErr := r.Get(contentTagKind, id)
		if getErr != nil {
			return getErr
		}
		existing.Name, existing.Revision, existing.UpdatedAt = name, existing.Revision+1, now
		out = existing
		return r.Put(contentTagRecord(out, scope.Actor, row.Owner, now))
	})
	return out, err
}

func (s *Service) DeleteContentTag(ctx context.Context, scope Scope, id string, expectedRevision int) (ContentTagDeletion, error) {
	var out ContentTagDeletion
	if err := contentTagAccess(s, scope); err != nil {
		return out, err
	}
	err := s.transaction(ctx, func(r Repository) error {
		tag, err := contentTagOwned(r, scope, id)
		if err != nil {
			return err
		}
		if tag.Revision != expectedRevision {
			return fail(409, "标签已更新，请重新读取")
		}
		row, err := r.Get(contentTagKind, id)
		if err != nil {
			return err
		}
		now := s.Now().UTC()
		tag.Status, tag.Revision, tag.UpdatedAt = "deleted", tag.Revision+1, now
		if err = r.Put(contentTagRecord(tag, scope.Actor, row.Owner, now)); err != nil {
			return err
		}
		out = ContentTagDeletion{TagID: tag.ID, Revision: tag.Revision, Status: "deleted", DeletedAt: now}
		return nil
	})
	return out, err
}

func contentTagContents(r Repository, scope Scope, ids []string) (map[string]Content, error) {
	rows, err := scopedRecords(r, "content", RecordQuery{Owners: scope.Owners, IDs: ids})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Content, len(rows))
	for _, row := range rows {
		var stored storedContent
		if json.Unmarshal(row.Payload, &stored) != nil {
			return nil, ErrUnavailable
		}
		content := Content(stored.contentJSON)
		content.CreatorID = stored.CreatorID
		if content.ID != row.ID || !scope.Allows(content.Owner) || content.ReadOnly || content.Status == "deleted" || content.Status == "revoked" {
			continue
		}
		out[content.ID] = content
	}
	if len(out) != len(ids) {
		return nil, fail(404, "部分笔记不可访问")
	}
	return out, nil
}

func contentTagAssignmentsIn(r Repository, scope Scope, contentIDs []string, active map[string]bool) (ContentTagAssignments, error) {
	out := ContentTagAssignments{Items: make([]ContentTagAssignment, 0, len(contentIDs))}
	queryIDs := append([]string(nil), contentIDs...)
	sort.Strings(queryIDs)
	rows, err := scopedRecords(r, contentTagAssignmentKind, RecordQuery{Owners: scope.Owners, VisitorKeys: []string{contentTagActorKey(scope.Actor)}, ExactVisitors: true, ContentIDs: queryIDs})
	if err != nil {
		return out, err
	}
	byContent := map[string][]string{}
	for _, row := range rows {
		var stored contentTagAssignmentStored
		if json.Unmarshal(row.Payload, &stored) != nil || stored.Actor != scope.Actor || stored.ContentID != row.Content || row.Visitor != contentTagActorKey(scope.Actor) {
			return out, ErrUnavailable
		}
		for _, tagID := range stored.TagIDs {
			if active[tagID] {
				byContent[stored.ContentID] = append(byContent[stored.ContentID], tagID)
			}
		}
		sort.Strings(byContent[stored.ContentID])
	}
	for _, contentID := range contentIDs {
		tagIDs := byContent[contentID]
		if tagIDs == nil {
			tagIDs = []string{}
		}
		out.Items = append(out.Items, ContentTagAssignment{ContentID: contentID, TagIDs: tagIDs})
	}
	return out, nil
}

func activeContentTagSet(r Repository, scope Scope) (map[string]bool, error) {
	tags, err := contentTagsIn(r, scope)
	if err != nil {
		return nil, err
	}
	active := make(map[string]bool, len(tags))
	for _, tag := range tags {
		active[tag.ID] = true
	}
	return active, nil
}

func (s *Service) ContentTagAssignments(ctx context.Context, scope Scope, contentIDs []string) (ContentTagAssignments, error) {
	out := ContentTagAssignments{Items: []ContentTagAssignment{}}
	if err := contentTagAccess(s, scope); err != nil {
		return out, err
	}
	ids, err := uniqueContentTagIDs(contentIDs, MaxContentTagBatch, "笔记")
	if err != nil {
		return out, err
	}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		if _, accessErr := contentTagContents(r, scope, ids); accessErr != nil {
			return accessErr
		}
		active, activeErr := activeContentTagSet(r, scope)
		if activeErr != nil {
			return activeErr
		}
		out, activeErr = contentTagAssignmentsIn(r, scope, ids, active)
		return activeErr
	})
	return out, err
}

func (s *Service) BatchContentTags(ctx context.Context, scope Scope, contentIDs, tagIDs []string, operation string) (ContentTagAssignments, error) {
	out := ContentTagAssignments{Items: []ContentTagAssignment{}}
	if err := contentTagAccess(s, scope); err != nil {
		return out, err
	}
	contents, err := uniqueContentTagIDs(contentIDs, MaxContentTagBatch, "笔记")
	if err != nil {
		return out, err
	}
	tags, err := uniqueContentTagIDs(tagIDs, MaxContentTagsPerNote, "标签")
	if err != nil {
		return out, err
	}
	if operation != "add" && operation != "remove" {
		return out, fail(400, "标签操作无效")
	}
	err = s.transaction(ctx, func(r Repository) error {
		contentMap, accessErr := contentTagContents(r, scope, contents)
		if accessErr != nil {
			return accessErr
		}
		active, activeErr := activeContentTagSet(r, scope)
		if activeErr != nil {
			return activeErr
		}
		for _, tagID := range tags {
			if !active[tagID] {
				return fail(404, "部分标签不可访问")
			}
		}
		current, currentErr := contentTagAssignmentsIn(r, scope, contents, active)
		if currentErr != nil {
			return currentErr
		}
		changes := map[string]bool{}
		for _, tagID := range tags {
			changes[tagID] = true
		}
		now := s.Now().UTC()
		for _, item := range current.Items {
			set := map[string]bool{}
			for _, tagID := range item.TagIDs {
				set[tagID] = true
			}
			for tagID := range changes {
				if operation == "add" {
					set[tagID] = true
				} else {
					delete(set, tagID)
				}
			}
			if len(set) > MaxContentTagsPerNote {
				return fail(400, "每篇笔记最多 20 个标签")
			}
			next := make([]string, 0, len(set))
			for tagID := range set {
				next = append(next, tagID)
			}
			sort.Strings(next)
			assignment := contentTagAssignmentStored{ContentID: item.ContentID, TagIDs: next, Actor: scope.Actor}
			if putErr := r.Put(contentTagAssignmentRecord(assignment, contentMap[item.ContentID].Owner, now)); putErr != nil {
				return putErr
			}
		}
		out, currentErr = contentTagAssignmentsIn(r, scope, contents, active)
		return currentErr
	})
	return out, err
}
