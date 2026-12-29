package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	projectCollectionKind        = "project_collection"
	projectCollectionVersionKind = "project_collection_version"
	// A collection stores fixed references, not copies of each source body.
	MaxProjectCollectionItems = 500
)

type ProjectCollectionItemInput struct {
	ContentID      string `json:"content_id"`
	ContentVersion int    `json:"content_version"`
}

// ProjectCollectionSourcesError identifies only the requested references that
// are no longer available. It never includes metadata from inaccessible sources.
type ProjectCollectionSourcesError struct {
	UnavailableItems []ProjectCollectionItemInput
}

func (e *ProjectCollectionSourcesError) Error() string {
	return fmt.Sprintf("合集中有 %d 个作品已不可访问，请移除失效作品后重试", len(e.UnavailableItems))
}

func (e *ProjectCollectionSourcesError) Unwrap() error {
	return fail(404, e.Error())
}

type ProjectCollectionDraft struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Owner       string `json:"owner_id"`
	// nil keeps the current parent on update; a pointer to "" moves to root.
	ParentID *string `json:"parent_id,omitempty"`
	// nil keeps the current position on update. New collections default to
	// creation time so older records still sort consistently without migration.
	SortOrder *int64                       `json:"sort_order,omitempty"`
	Items     []ProjectCollectionItemInput `json:"items"`
	// CoverItemIndex 指定用第几个条目的封面作为合集封面；nil/越界/该条无封面
	// 一律回退"第一个有封面的条目"（历史行为）。(B12 合集封面自选)
	CoverItemIndex *int `json:"cover_item_index,omitempty"`
	// Collaborators 为只读共享的协作者 actor ID 列表（B10 方案A，特性开关控制）。
	Collaborators    []int64 `json:"collaborators,omitempty"`
	ExpectedRevision int     `json:"expected_revision,omitempty"`
	IdempotencyKey   string  `json:"idempotency_key,omitempty"`
}

type ProjectCollectionItem struct {
	Type           string     `json:"type,omitempty"`
	Presentation   string     `json:"presentation,omitempty"`
	RouteKey       string     `json:"route_key,omitempty"`
	ContentID      string     `json:"content_id,omitempty"`
	ContentVersion int        `json:"content_version,omitempty"`
	Title          string     `json:"title,omitempty"`
	Cover          *Asset     `json:"cover,omitempty"`
	PublishedAt    *time.Time `json:"published_at,omitempty"`
	Available      bool       `json:"available"`
	Copied         bool       `json:"copied,omitempty"`
}

type ProjectCollection struct {
	ID             string                  `json:"collection_id"`
	ParentID       string                  `json:"parent_id,omitempty"`
	SortOrder      int64                   `json:"sort_order,omitempty"`
	Title          string                  `json:"title"`
	Description    string                  `json:"description,omitempty"`
	Owner          string                  `json:"owner_id"`
	Cover          *Asset                  `json:"cover,omitempty"`
	CoverItemIndex *int                    `json:"cover_item_index,omitempty"`
	Items          []ProjectCollectionItem `json:"items"`
	Status         string                  `json:"status"`
	Revision       int                     `json:"revision"`
	Version        int                     `json:"version"`
	// TeamShared is the effective first-level switch for the current
	// organization. Reads derive it from the stored grant, so a later
	// organization transfer turns the old switch off without a write.
	TeamShared   bool  `json:"team_shared"`
	CreatorActor int64 `json:"-"`
	// Team-only directory payload. The management record never persists it.
	ItemCount int                 `json:"-"`
	Folders   []ProjectCollection `json:"-"`
	// teamOrganizationID is the organization the creator belonged to when the
	// switch was turned on. The grant is bound to that organization.
	teamOrganizationID int64
	// Collaborators 只读共享的协作者列表（B10 方案A）。
	Collaborators  []int64                 `json:"collaborators,omitempty"`
	CreatedAt      time.Time               `json:"created_at"`
	UpdatedAt      time.Time               `json:"updated_at"`
	PublishedAt    *time.Time              `json:"published_at,omitempty"`
	AggregateItems []ProjectCollectionItem `json:"aggregate_items,omitempty"`
	DirectCount    int                     `json:"direct_count"`
	ChildCount     int                     `json:"child_count"`
	TotalCount     int                     `json:"total_count"`
	// Readable counts are resolved from current sources for management views.
	// A nil pointer means an older server did not provide the field; zero is a
	// real answer and stays distinguishable on the wire.
	ReadableCount       *int `json:"readable_count,omitempty"`
	DirectReadableCount *int `json:"direct_readable_count,omitempty"`

	// Restoring a draft must never reopen a previously withdrawn public version.
	RevokedThroughVersion int `json:"revoked_through_version,omitempty"`
	referenceOwners       map[string]string
}

type ProjectCollectionPage struct {
	Items      []ProjectCollection `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
	MaxItems   int                 `json:"max_items"`
}

type ProjectCollectionPreview struct {
	Collection    ProjectCollection          `json:"collection"`
	PreviewToken  string                     `json:"preview_token"`
	ExpiresAt     time.Time                  `json:"expires_at"`
	Layout        string                     `json:"layout,omitempty"`
	Chapters      []ProjectCollectionChapter `json:"chapters,omitempty"`
	ExcludedCount int                        `json:"excluded_count,omitempty"`
}

type PublishedProjectCollection struct {
	CuratorID      int64                      `json:"-"`
	CuratorName    string                     `json:"curator_name,omitempty"`
	ID             string                     `json:"collection_id"`
	Title          string                     `json:"title"`
	Description    string                     `json:"description,omitempty"`
	Cover          *Asset                     `json:"cover,omitempty"`
	CoverItemIndex *int                       `json:"cover_item_index,omitempty"`
	Items          []ProjectCollectionItem    `json:"items"`
	Layout         string                     `json:"layout,omitempty"`
	Chapters       []ProjectCollectionChapter `json:"chapters,omitempty"`
	Status         string                     `json:"status"`
	Revision       int                        `json:"revision"`
	Version        int                        `json:"version"`
	PublishedAt    time.Time                  `json:"published_at"`
	Owner          string                     `json:"-"`
}

type ProjectCollectionDeletion struct {
	CollectionID string    `json:"collection_id"`
	Revision     int       `json:"revision"`
	Status       string    `json:"status"`
	DeletedAt    time.Time `json:"deleted_at"`
}

type ProjectCollectionReorder struct {
	TargetID         string `json:"target_id,omitempty"`
	CollectionID     string `json:"collection_id"`
	ExpectedRevision int    `json:"expected_revision"`
	Direction        int    `json:"direction"`
}

type projectCollectionCreateRequest struct {
	CollectionID string `json:"collection_id"`
	Fingerprint  string `json:"fingerprint"`
}

type projectCollectionStored struct {
	ProjectCollection
	CreatorActor       int64             `json:"creator_actor"`
	ReferenceOwners    map[string]string `json:"reference_owners,omitempty"`
	TeamOrganizationID int64             `json:"team_organization_id,omitempty"`
}

// Folder counts and workbench grouping share this projection. Detail reads
// load the full folder only when they need the saved item metadata.
type projectCollectionIndex struct {
	Marker                int64     `json:"__collection_index,omitempty"`
	ID                    string    `json:"collection_id"`
	ParentID              string    `json:"parent_id,omitempty"`
	Owner                 string    `json:"owner_id"`
	Status                string    `json:"status"`
	Title                 string    `json:"title"`
	CreatedAt             time.Time `json:"created_at"`
	CreatorActor          int64     `json:"creator_actor"`
	RevokedThroughVersion int       `json:"revoked_through_version,omitempty"`
	ContentIDs            []string  `json:"content_ids"`
}

type projectCollectionPublication struct {
	CollectionID     string `json:"collection_id"`
	Revision         int    `json:"revision"`
	Version          int    `json:"version"`
	PreviewTokenHash string `json:"preview_token_hash,omitempty"`
}

type projectCollectionPreviewRecord struct {
	CollectionID   string    `json:"collection_id"`
	Revision       int       `json:"revision"`
	Actor          int64     `json:"actor"`
	Expires        time.Time `json:"expires_at"`
	ChapterIDs     []string  `json:"chapter_ids,omitempty"`
	ChapterPreview string    `json:"chapter_preview,omitempty"`
}

type publishedProjectCollectionStored struct {
	PublishedProjectCollection
	Owner           string                           `json:"owner_id"`
	ReferenceOwners map[string]string                `json:"reference_owners,omitempty"`
	ChapterSources  []projectCollectionChapterSource `json:"chapter_sources,omitempty"`
}

type projectCollectionRevocation struct {
	ProjectCollection
	RequestedRevision int    `json:"requested_revision"`
	ReasonHash        string `json:"reason_hash"`
}

func projectCollectionVersionKey(id string, version int) string {
	return fmt.Sprintf("%s:%d", id, version)
}

func projectCollectionActorKey(actor int64) string { return actorVisitorKey(actor) }

func projectCollectionIndexesByParents(r Repository, scope Scope, parentIDs []string) ([]projectCollectionIndex, error) {
	if len(parentIDs) == 0 {
		return []projectCollectionIndex{}, nil
	}
	rows, err := scopedRecords(r, projectCollectionKind, RecordQuery{
		Owners: scope.Owners, Sessions: parentIDs, VisitorKeys: []string{projectCollectionActorKey(scope.Actor)},
		ExactVisitors: true, CollectionSourceMetadata: true,
	})
	if err != nil {
		return nil, err
	}
	indexes := make([]projectCollectionIndex, 0, len(rows))
	for _, row := range rows {
		var index projectCollectionIndex
		if json.Unmarshal(row.Payload, &index) != nil || index.Marker != 1 || index.ID != row.ID || index.ParentID != row.Session || index.Owner != row.Owner || index.CreatorActor != scope.Actor {
			return nil, ErrUnavailable
		}
		if index.Status == "deleted" {
			continue
		}
		indexes = append(indexes, index)
	}
	return indexes, nil
}

func projectCollectionHasChildren(r Repository, scope Scope, id string) (bool, error) {
	children, err := projectCollectionIndexesByParents(r, scope, []string{id})
	return len(children) > 0, err
}

const maxProjectCollectionDepth = 3

// Read one generation per query, also when a list page contains overlapping subtrees.
func projectCollectionDescendants(r Repository, scope Scope, parents []string) (map[string][]projectCollectionIndex, error) {
	byParent := make(map[string][]projectCollectionIndex)
	queried := make(map[string]bool)
	for level := 1; level < maxProjectCollectionDepth && len(parents) > 0; level++ {
		for _, id := range parents {
			queried[id] = true
		}
		levelRows, err := projectCollectionIndexesByParents(r, scope, parents)
		if err != nil {
			return nil, err
		}
		parents = nil
		for _, child := range levelRows {
			byParent[child.ParentID] = append(byParent[child.ParentID], child)
			if !queried[child.ID] {
				parents = append(parents, child.ID)
			}
		}
	}
	return byParent, nil
}

func projectCollectionFolders(r Repository, scope Scope, owner string, indexes []projectCollectionIndex) ([]ProjectCollection, error) {
	ids := make([]string, 0, len(indexes))
	expected := make(map[string]string, len(indexes))
	for _, index := range indexes {
		if index.Owner == owner {
			ids = append(ids, index.ID)
			expected[index.ID] = index.ParentID
		}
	}
	rows, err := scopedRecords(r, projectCollectionKind, RecordQuery{Owners: []string{owner}, IDs: ids, VisitorKeys: []string{projectCollectionActorKey(scope.Actor)}, ExactVisitors: true})
	if err != nil {
		return nil, err
	}
	folders := make([]ProjectCollection, 0, len(rows))
	for _, row := range rows {
		var stored projectCollectionStored
		if json.Unmarshal(row.Payload, &stored) != nil || stored.ID != row.ID || stored.Owner != owner || stored.CreatorActor != scope.Actor || stored.ParentID != expected[row.ID] {
			return nil, ErrUnavailable
		}
		if stored.Status != "deleted" {
			stored.ProjectCollection.CreatorActor = stored.CreatorActor
			stored.ProjectCollection.referenceOwners = stored.ReferenceOwners
			stored.ProjectCollection.teamOrganizationID = stored.TeamOrganizationID
			folders = append(folders, stored.ProjectCollection)
		}
	}
	sort.Slice(folders, func(i, j int) bool {
		if folders[i].CreatedAt.Equal(folders[j].CreatedAt) {
			return folders[i].ID < folders[j].ID
		}
		return folders[i].CreatedAt.Before(folders[j].CreatedAt)
	})
	return folders, nil
}

func descendantFolderIndexes(folder ProjectCollection, byParent map[string][]projectCollectionIndex) []projectCollectionIndex {
	var direct, deeper []projectCollectionIndex
	for _, child := range byParent[folder.ID] {
		if child.Owner == folder.Owner {
			direct = append(direct, child)
			for _, grandchild := range byParent[child.ID] {
				if grandchild.Owner == folder.Owner {
					deeper = append(deeper, grandchild)
				}
			}
		}
	}
	return append(direct, deeper...)
}

func projectCollectionSiblings(r Repository, scope Scope, collection ProjectCollection) ([]ProjectCollection, error) {
	rows, err := scopedRecords(r, projectCollectionKind, RecordQuery{Owners: scope.Owners, VisitorKeys: []string{projectCollectionActorKey(scope.Actor)}, ExactVisitors: true})
	if err != nil {
		return nil, err
	}
	siblings := make([]ProjectCollection, 0, len(rows))
	for _, row := range rows {
		var stored projectCollectionStored
		if json.Unmarshal(row.Payload, &stored) != nil || stored.ID != row.ID || stored.Owner != row.Owner || stored.CreatorActor != scope.Actor {
			return nil, ErrUnavailable
		}
		if stored.Status == "deleted" || stored.ParentID != collection.ParentID || stored.Owner != collection.Owner {
			continue
		}
		stored.ProjectCollection.CreatorActor = stored.CreatorActor
		stored.ProjectCollection.referenceOwners = stored.ReferenceOwners
		stored.ProjectCollection.teamOrganizationID = stored.TeamOrganizationID
		siblings = append(siblings, stored.ProjectCollection)
	}
	sort.Slice(siblings, func(i, j int) bool {
		left, right := siblings[i].SortOrder, siblings[j].SortOrder
		if left == 0 {
			left = siblings[i].CreatedAt.UnixMilli() * 1000
		}
		if right == 0 {
			right = siblings[j].CreatedAt.UnixMilli() * 1000
		}
		if left == right {
			return siblings[i].ID < siblings[j].ID
		}
		return left > right
	})
	return siblings, nil
}

func validateProjectCollectionParent(r Repository, scope Scope, current ProjectCollection, owner, parentID string) error {
	if parentID == "" || current.ID != "" && current.ParentID == parentID {
		return nil
	}
	depth := 1
	for id := parentID; id != ""; {
		if id == current.ID {
			return fail(400, "合集不能移入自己或自己的子合集")
		}
		parent, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		if parent.Owner != owner || id == parentID && parent.Status == "revoked" {
			return fail(404, "目标合集不可访问")
		}
		depth++
		if depth > maxProjectCollectionDepth {
			return fail(400, "合集最多支持三级目录")
		}
		id = parent.ParentID
	}
	if current.ID != "" {
		// The deepest existing descendant must still fit after moving this folder.
		parents := []string{current.ID}
		for len(parents) > 0 {
			children, err := projectCollectionIndexesByParents(r, scope, parents)
			if err != nil {
				return err
			}
			if len(children) > 0 && depth >= maxProjectCollectionDepth {
				return fail(409, "移入后子合集将超过三级目录")
			}
			parents = nil
			for _, child := range children {
				parents = append(parents, child.ID)
			}
			depth++
		}
	}
	return nil
}

func summarizeProjectCollection(collection ProjectCollection, byParent map[string][]projectCollectionIndex) ProjectCollection {
	collection.DirectCount = len(collection.Items)
	collection.ChildCount = 0
	seen := make(map[string]bool, len(collection.Items))
	for _, item := range collection.Items {
		seen[item.ContentID] = true
	}
	for _, child := range descendantFolderIndexes(collection, byParent) {
		if child.ParentID == collection.ID {
			collection.ChildCount++
		}
		for _, contentID := range child.ContentIDs {
			seen[contentID] = true
		}
	}
	collection.TotalCount = len(seen)
	return collection
}

func projectCollectionRecord(kind string, collection ProjectCollection, at time.Time) Record {
	// Readable counts are a response projection of current sources. Never persist
	// them: a stored count would outlive the source it described.
	collection.ReadableCount = nil
	collection.DirectReadableCount = nil
	row := record(kind, collection.ID, collection.Owner, at, projectCollectionStored{ProjectCollection: collection, CreatorActor: collection.CreatorActor, ReferenceOwners: collection.referenceOwners, TeamOrganizationID: collection.teamOrganizationID})
	row.Visitor = projectCollectionActorKey(collection.CreatorActor)
	row.Session = collection.ParentID
	row.Content = collection.ID
	return row
}

// teamOrganization returns the creator's currently valid organization. A
// missing or expired membership is the only non-error answer: management reads
// keep working without one. Database and server failures must surface so a
// shared collection is never reported as unshared.
func (s *Service) teamOrganization(ctx context.Context, r Repository, actor int64) (int64, error) {
	organizationID, err := s.projectCollectionDiscoveryOrganization(ctx, r, actor)
	if err != nil {
		if projectCollectionDiscoveryIneligible(err) {
			return 0, nil
		}
		return 0, err
	}
	return organizationID, nil
}

// projectCollectionDiscoveryIneligible identifies the precise "no valid
// organization" answers. Only those missing-identity semantics may degrade to
// an unshared view or a hidden team link; database and server failures must
// still reach the caller.
func projectCollectionDiscoveryIneligible(err error) bool {
	var known *Error
	return errors.As(err, &known) && (known.Status == 403 || known.Status == 404)
}

// applyTeamOrganization returns the effective switch for the current
// organization without mutating the stored grant.
func applyTeamOrganization(collection *ProjectCollection, organizationID int64) {
	collection.TeamShared = collection.TeamShared && organizationID > 0 && collection.teamOrganizationID == organizationID
}

func projectCollectionFingerprint(in ProjectCollectionDraft) string {
	parentID := ""
	if in.ParentID != nil {
		parentID = strings.TrimSpace(*in.ParentID)
	}
	return hash(string(marshal(struct {
		Title          string                       `json:"title"`
		Description    string                       `json:"description"`
		Owner          string                       `json:"owner_id"`
		ParentID       string                       `json:"parent_id,omitempty"`
		SortOrder      *int64                       `json:"sort_order,omitempty"`
		Items          []ProjectCollectionItemInput `json:"items"`
		CoverItemIndex *int                         `json:"cover_item_index,omitempty"`
	}{strings.TrimSpace(in.Title), strings.TrimSpace(in.Description), in.Owner, parentID, in.SortOrder, in.Items, in.CoverItemIndex})))
}

func (s *Service) projectCollectionAccess(scope Scope) error {
	return s.publishedMaterialAccess(scope)
}

func (s *Service) projectCollectionItems(r Repository, scope Scope, owner string, input []ProjectCollectionItemInput, original []ProjectCollectionItem, referenceOwners map[string]string) ([]ProjectCollectionItem, error) {
	if len(input) > MaxProjectCollectionItems {
		return nil, fail(400, fmt.Sprintf("每个合集最多 %d 个作品，请移除部分作品后重试", MaxProjectCollectionItems))
	}
	originalRefs := make(map[ProjectCollectionItemInput]bool, len(original))
	for _, item := range original {
		originalRefs[ProjectCollectionItemInput{ContentID: item.ContentID, ContentVersion: item.ContentVersion}] = true
	}
	targets := make([]NativeReferenceTarget, 0, len(input))
	var documentIDs, allowedPrivateIDs []string
	seenRefs := make(map[ProjectCollectionItemInput]bool, len(input))
	seenContent := make(map[string]bool, len(input))
	for _, item := range input {
		if !validID(item.ContentID) || item.ContentVersion < 0 {
			return nil, fail(400, "合集作品版本无效")
		}
		// Older collections could include distinct fixed versions of one work.
		// Keep those exact references while still revalidating access below.
		originalRef := originalRefs[item]
		priorOriginal, sameContent := seenContent[item.ContentID]
		if seenRefs[item] || (sameContent && (!priorOriginal || !originalRef)) {
			return nil, fail(400, "合集中不能重复添加同一作品")
		}
		seenRefs[item] = true
		seenContent[item.ContentID] = originalRef
		if item.ContentVersion > 0 {
			targets = append(targets, NativeReferenceTarget{ContentID: item.ContentID, ContentVersion: item.ContentVersion})
		} else {
			documentIDs = append(documentIDs, item.ContentID)
			if originalRef {
				allowedPrivateIDs = append(allowedPrivateIDs, item.ContentID)
			}
		}
	}
	resolved, owners, err := s.projectCollectionSources(r, collectionReferenceScope(owner, referenceOwners), targets)
	if err != nil {
		return nil, err
	}
	documents, err := projectCollectionDocuments(r, owner, documentIDs)
	if err != nil {
		return nil, err
	}
	if len(allowedPrivateIDs) > 0 {
		privateItems, err := projectCollectionPrivateItems(r, scope, owner, allowedPrivateIDs, false)
		if err != nil {
			return nil, err
		}
		for id, item := range privateItems {
			documents[id] = item
		}
	}
	items := make([]ProjectCollectionItem, 0, len(input))
	unavailable := make([]ProjectCollectionItemInput, 0)
	for _, target := range input {
		if target.ContentVersion == 0 {
			item, ok := documents[target.ContentID]
			if !ok {
				unavailable = append(unavailable, target)
				continue
			}
			items = append(items, item)
			continue
		}
		key := contentKey(target.ContentID, target.ContentVersion)
		item, ok := resolved[key]
		expectedOwner := collectionReferenceOwner(owner, referenceOwners, key)
		if !ok || owners[key] != expectedOwner || (expectedOwner != owner && !originalRefs[target]) {
			unavailable = append(unavailable, ProjectCollectionItemInput{ContentID: target.ContentID, ContentVersion: target.ContentVersion})
			continue
		}
		items = append(items, ProjectCollectionItem{
			Type: item.Type, Presentation: item.Presentation,
			RouteKey: item.RouteKey, ContentID: item.ContentID, ContentVersion: item.ContentVersion,
			Title: item.Title, Cover: item.Cover, PublishedAt: item.PublishedAt, Available: true, Copied: expectedOwner != owner,
		})
	}
	if len(unavailable) > 0 {
		return nil, &ProjectCollectionSourcesError{UnavailableItems: unavailable}
	}
	return items, nil
}

// Owner documents use version zero in a management collection even after a
// share-card version is published. Publication continues to filter them from
// the collection manifest, while the document's own card remains public.
func projectCollectionDocuments(r Repository, owner string, ids []string) (map[string]ProjectCollectionItem, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := scopedRecords(r, "content", RecordQuery{Owners: []string{owner}, IDs: ids})
	if err != nil {
		return nil, err
	}
	items := make(map[string]ProjectCollectionItem, len(rows))
	for _, row := range rows {
		var doc Content
		if json.Unmarshal(row.Payload, &doc) != nil || doc.ID != row.ID || doc.Owner != row.Owner {
			return nil, ErrUnavailable
		}
		if doc.Owner == owner && doc.Type == "document" && doc.BodyFormat == "document_v1" && (doc.Status == "draft" || doc.Status == "published") && !doc.ReadOnly {
			items[doc.ID] = ProjectCollectionItem{ContentID: doc.ID, Type: "document", Title: doc.Title, Available: true}
		}
	}
	return items, nil
}

func projectCollectionPrivateItems(r Repository, scope Scope, owner string, ids []string, draftOnly bool) (map[string]ProjectCollectionItem, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := scopedRecords(r, "content", RecordQuery{Owners: []string{owner}, IDs: ids})
	if err != nil {
		return nil, err
	}
	items := make(map[string]ProjectCollectionItem, len(rows))
	for _, row := range rows {
		var content Content
		if json.Unmarshal(row.Payload, &content) != nil || content.ID != row.ID || content.Owner != row.Owner {
			return nil, ErrUnavailable
		}
		if content.Owner != owner || content.CreatorID != scope.Actor || content.ReadOnly || content.Status == "deleted" || content.Status == "revoked" || draftOnly && content.Status != "draft" {
			continue
		}
		items[content.ID] = ProjectCollectionItem{
			Type: content.Type, Presentation: ContentPresentation(content), RouteKey: content.Route,
			ContentID: content.ID, Title: content.Title, Cover: content.Cover, Available: true,
		}
	}
	return items, nil
}

// Public positions are derived after removing private documents, so a chosen
// cover still points to the same work in the public version.
func (s *Service) projectCollectionForPublication(r Repository, scope Scope, collection ProjectCollection) (ProjectCollection, error) {
	input := make([]ProjectCollectionItemInput, 0, len(collection.Items))
	var preferred *int
	for index, item := range collection.Items {
		if item.ContentVersion == 0 || item.Type == "document" {
			continue
		}
		if collection.CoverItemIndex != nil && *collection.CoverItemIndex == index {
			position := len(input)
			preferred = &position
		}
		input = append(input, ProjectCollectionItemInput{ContentID: item.ContentID, ContentVersion: item.ContentVersion})
	}
	if len(input) == 0 {
		return ProjectCollection{}, fail(400, "请先添加可公开发布的作品")
	}
	items, err := s.projectCollectionItems(r, scope, collection.Owner, input, collection.Items, collection.referenceOwners)
	if err != nil {
		return ProjectCollection{}, err
	}
	collection.Items, collection.CoverItemIndex = items, preferred
	collection.Cover = projectCollectionSavedCover(items, preferred, collection.Cover)
	return collection, nil
}

// Resolve the complete manifest in the same transaction without reading source
// bodies. Authorization, revocation and immutable-version checks stay unchanged.
func (s *Service) projectCollectionSources(r Repository, scope Scope, targets []NativeReferenceTarget) (map[string]NativeReferenceTarget, map[string]string, error) {
	return s.nativeReferenceSourcesWithMetadata(r, scope, targets, true)
}

// Private editing reads keep the actor-owned snapshot labels so stale entries
// can be removed deliberately. Reads must not rewrite the saved draft or any
// published manifest, nor expose this metadata through the public reader.
func (s *Service) projectCollectionAvailability(r Repository, scope Scope, collection ProjectCollection) (ProjectCollection, error) {
	targets := make([]NativeReferenceTarget, 0, len(collection.Items))
	var documentIDs []string
	for _, item := range collection.Items {
		if item.ContentVersion == 0 {
			documentIDs = append(documentIDs, item.ContentID)
		} else {
			targets = append(targets, NativeReferenceTarget{ContentID: item.ContentID, ContentVersion: item.ContentVersion})
		}
	}
	documents, err := projectCollectionPrivateItems(r, scope, collection.Owner, documentIDs, false)
	if err != nil {
		return ProjectCollection{}, err
	}
	resolved, owners, err := s.projectCollectionSources(r, collectionReferenceScope(collection.Owner, collection.referenceOwners), targets)
	if err != nil {
		return ProjectCollection{}, err
	}
	items := make([]ProjectCollectionItem, len(collection.Items))
	for index, item := range collection.Items {
		if item.ContentVersion == 0 {
			document, ok := documents[item.ContentID]
			if !ok {
				title := "笔记已不可用"
				if item.Type == "document" {
					title = "文档已不可用"
				}
				document = ProjectCollectionItem{ContentID: item.ContentID, Type: item.Type, Title: title}
			}
			items[index] = document
			continue
		}
		key := contentKey(item.ContentID, item.ContentVersion)
		source, ok := resolved[key]
		expectedOwner := collectionReferenceOwner(collection.Owner, collection.referenceOwners, key)
		item.Available = ok && owners[key] == expectedOwner
		if item.Available {
			item = ProjectCollectionItem{
				Type: source.Type, Presentation: source.Presentation,
				RouteKey: source.RouteKey, ContentID: source.ContentID, ContentVersion: source.ContentVersion,
				Title: source.Title, Cover: source.Cover, PublishedAt: source.PublishedAt, Available: true, Copied: expectedOwner != collection.Owner,
			}
		} else {
			item.Cover = nil
		}
		items[index] = item
	}
	collection.Cover = projectCollectionSavedCover(items, collection.CoverItemIndex, collection.Cover)
	collection.Items = items
	return collection, nil
}

func projectCollectionCover(items []ProjectCollectionItem, preferred *int) *Asset {
	if preferred != nil {
		if index := *preferred; index >= 0 && index < len(items) && items[index].Cover != nil {
			cover := *items[index].Cover
			return &cover
		}
	}
	for _, item := range items {
		if item.Cover != nil {
			cover := *item.Cover
			return &cover
		}
	}
	return nil
}

// 旧记录只有封面媒体ID；重解析来源时按原封面寻找位置，避免升级后重置存量封面。
func projectCollectionSavedCover(items []ProjectCollectionItem, preferred *int, saved *Asset) *Asset {
	if preferred == nil && saved != nil {
		for index, item := range items {
			if item.Cover != nil && item.Cover.ID == saved.ID {
				preferred = &index
				break
			}
		}
	}
	return projectCollectionCover(items, preferred)
}

func projectCollectionOwned(r Repository, scope Scope, id string) (ProjectCollection, error) {
	var collection ProjectCollection
	if !validID(id) {
		return collection, fail(404, "合集不可访问")
	}
	stored, err := decode[projectCollectionStored](r, projectCollectionKind, id)
	if errors.Is(err, ErrNotFound) {
		return ProjectCollection{}, fail(404, "合集不可访问")
	}
	if err != nil {
		return ProjectCollection{}, err
	}
	collection = stored.ProjectCollection
	collection.CreatorActor = stored.CreatorActor
	collection.referenceOwners = stored.ReferenceOwners
	collection.teamOrganizationID = stored.TeamOrganizationID
	if collection.ID != id || collection.CreatorActor != scope.Actor || !scope.Allows(collection.Owner) || collection.Status == "deleted" {
		return ProjectCollection{}, fail(404, "合集不可访问")
	}
	return collection, nil
}

// SaveProjectCollection creates or updates one actor-owned collection. Source
// metadata is server-derived from public content versions or private catalog documents.
func (s *Service) SaveProjectCollection(ctx context.Context, scope Scope, id string, in ProjectCollectionDraft) (ProjectCollection, error) {
	var out ProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	in.Title, in.Description = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description)
	if !trim(in.Title, 80) || len([]rune(in.Description)) > 500 || !scope.Allows(in.Owner) {
		return out, fail(400, "合集名称、简介或归属无效")
	}
	// B10: 协作者上限 20，去重。
	if len(in.Collaborators) > 20 {
		return out, fail(400, "合集协作者最多 20 人")
	}
	seenCollab := map[int64]bool{}
	collabs := make([]int64, 0, len(in.Collaborators))
	for _, id := range in.Collaborators {
		if id > 0 && !seenCollab[id] {
			seenCollab[id] = true
			collabs = append(collabs, id)
		}
	}
	in.Collaborators = collabs
	if id == "" && !validID(in.IdempotencyKey) {
		return out, fail(400, "缺少幂等标识")
	}
	err := s.transaction(ctx, func(r Repository) error {
		now := s.Now().UTC()
		if id == "" {
			parentID := ""
			if in.ParentID != nil {
				parentID = strings.TrimSpace(*in.ParentID)
			}
			if err := validateProjectCollectionParent(r, scope, ProjectCollection{}, in.Owner, parentID); err != nil {
				return err
			}
			requestID := hash(fmt.Sprintf("project-collection:create:%d:%s", scope.Actor, in.IdempotencyKey))
			fingerprint := projectCollectionFingerprint(in)
			request, err := decode[projectCollectionCreateRequest](r, "project_collection_create", requestID)
			if err == nil {
				if request.Fingerprint != fingerprint {
					return fail(409, "合集幂等参数冲突")
				}
				existing, err := projectCollectionOwned(r, scope, request.CollectionID)
				if err != nil {
					var unavailable *Error
					if errors.As(err, &unavailable) && unavailable.Status == 404 {
						return fail(409, "原合集已不可用，请使用新的请求标识")
					}
					return err
				}
				tree, err := projectCollectionDescendants(r, scope, []string{existing.ID})
				if err != nil {
					return err
				}
				batch, err := s.projectCollectionBatch(r, []ProjectCollection{existing})
				if err != nil {
					return err
				}
				result, ok := batch[existing.ID]
				if !ok {
					return ErrUnavailable
				}
				resolved := summarizeProjectCollection(result.collection, tree)
				applyProjectCollectionReadableCount(&resolved, result.count)
				if resolved.TeamShared {
					organizationID, err := s.teamOrganization(ctx, r, scope.Actor)
					if err != nil {
						return err
					}
					applyTeamOrganization(&resolved, organizationID)
				}
				out = resolved
				return nil
			}
			if !errors.Is(err, ErrNotFound) {
				return err
			}
			items, err := s.projectCollectionItems(r, scope, in.Owner, in.Items, nil, nil)
			if err != nil {
				return err
			}
			sortOrder := now.UnixMilli() * 1000
			if in.SortOrder != nil {
				sortOrder = *in.SortOrder
			}
			out = ProjectCollection{ID: opaque(), ParentID: parentID, SortOrder: sortOrder, Title: in.Title, Description: in.Description, Owner: in.Owner, Cover: projectCollectionCover(items, in.CoverItemIndex), CoverItemIndex: in.CoverItemIndex, Items: items, Status: "draft", Revision: 1, CreatorActor: scope.Actor, Collaborators: in.Collaborators, CreatedAt: now, UpdatedAt: now}
			out = summarizeProjectCollection(out, nil)
			batch, err := s.projectCollectionBatch(r, []ProjectCollection{out})
			if err != nil {
				return err
			}
			result, ok := batch[out.ID]
			if !ok {
				return ErrUnavailable
			}
			applyProjectCollectionReadableCount(&out, result.count)
			if err = r.Insert(projectCollectionRecord(projectCollectionKind, out, now)); err != nil {
				return err
			}
			requestRow := record("project_collection_create", requestID, in.Owner, now, projectCollectionCreateRequest{CollectionID: out.ID, Fingerprint: fingerprint})
			requestRow.Visitor = projectCollectionActorKey(scope.Actor)
			if err = r.Insert(requestRow); err != nil {
				return err
			}
			return audit(r, out.Owner, "create_project_collection", scope.Actor, out.ID, now, map[string]any{"revision": out.Revision})
		}

		existing, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		if existing.Status == "revoked" {
			return fail(409, "已撤回合集不能继续编辑")
		}
		if existing.Revision != in.ExpectedRevision {
			return fail(409, "合集已更新，请重新读取")
		}
		if existing.Owner != in.Owner {
			return fail(409, "合集归属变更需单独授权迁移")
		}
		parentID := existing.ParentID
		if in.ParentID != nil {
			parentID = strings.TrimSpace(*in.ParentID)
		}
		if err = validateProjectCollectionParent(r, scope, existing, existing.Owner, parentID); err != nil {
			return err
		}
		items, err := s.projectCollectionItems(r, scope, in.Owner, in.Items, existing.Items, existing.referenceOwners)
		if err != nil {
			return err
		}
		// The team switch belongs to a first-level directory. Moving the
		// folder away must not leave an old grant to be restored later.
		if existing.ParentID != parentID {
			existing.TeamShared = false
			existing.teamOrganizationID = 0
		}
		existing.Title, existing.Description, existing.ParentID = in.Title, in.Description, parentID
		if in.SortOrder != nil {
			existing.SortOrder = *in.SortOrder
		}
		existing.Items, existing.Cover = items, projectCollectionCover(items, in.CoverItemIndex)
		existing.referenceOwners = retainedReferenceOwners(items, existing.referenceOwners)
		existing.CoverItemIndex = in.CoverItemIndex
		existing.Revision++
		existing.UpdatedAt = now
		out = existing
		if err = r.Put(projectCollectionRecord(projectCollectionKind, out, now)); err != nil {
			return err
		}
		tree, err := projectCollectionDescendants(r, scope, []string{out.ID})
		if err != nil {
			return err
		}
		out = summarizeProjectCollection(out, tree)
		batch, err := s.projectCollectionBatch(r, []ProjectCollection{out})
		if err != nil {
			return err
		}
		result, ok := batch[out.ID]
		if !ok {
			return ErrUnavailable
		}
		applyProjectCollectionReadableCount(&out, result.count)
		if out.TeamShared {
			organizationID, err := s.teamOrganization(ctx, r, scope.Actor)
			if err != nil {
				return err
			}
			applyTeamOrganization(&out, organizationID)
		}
		return audit(r, out.Owner, "save_project_collection", scope.Actor, out.ID, now, map[string]any{"revision": out.Revision})
	})
	return out, err
}

func (s *Service) ProjectCollectionCandidates(ctx context.Context, scope Scope, cursor string, limit int, search ...string) (NativeReferenceCandidatePage, error) {
	query := ""
	if len(search) > 0 {
		query = search[0]
	}
	return s.searchNativeReferenceCandidates(ctx, scope, cursor, limit, query, true)
}

func (s *Service) ProjectCollection(ctx context.Context, scope Scope, id string) (ProjectCollection, error) {
	var out ProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		var err error
		out, err = projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		out, err = s.projectCollectionAvailability(r, scope, out)
		if err != nil {
			return err
		}
		tree, err := projectCollectionDescendants(r, scope, []string{out.ID})
		if err != nil {
			return err
		}
		folders, err := projectCollectionFolders(r, scope, out.Owner, descendantFolderIndexes(out, tree))
		if err != nil {
			return err
		}
		seen := make(map[string]bool)
		for _, item := range out.Items {
			if !seen[item.ContentID] {
				out.AggregateItems = append(out.AggregateItems, item)
				seen[item.ContentID] = true
			}
		}
		// Resolve each descendant note once and keep its originating authorization.
		nested := ProjectCollection{Owner: out.Owner, referenceOwners: make(map[string]string)}
		for _, folder := range folders {
			for _, item := range folder.Items {
				if seen[item.ContentID] {
					continue
				}
				seen[item.ContentID] = true
				nested.Items = append(nested.Items, item)
				key := contentKey(item.ContentID, item.ContentVersion)
				if sourceOwner := folder.referenceOwners[key]; sourceOwner != "" {
					nested.referenceOwners[key] = sourceOwner
				}
			}
		}
		if len(nested.Items) > 0 {
			nested, err = s.projectCollectionAvailability(r, scope, nested)
			if err != nil {
				return err
			}
			out.AggregateItems = append(out.AggregateItems, nested.Items...)
		}
		out = summarizeProjectCollection(out, tree)
		// Counts come from the same batched resolver as the management list and
		// the colleague directory, so a note that is unreadable in one folder but
		// readable in another is still counted once.
		batch, err := s.projectCollectionBatch(r, []ProjectCollection{out})
		if err != nil {
			return err
		}
		result, ok := batch[out.ID]
		if !ok {
			return ErrUnavailable
		}
		applyProjectCollectionReadableCount(&out, result.count)
		if out.TeamShared {
			organizationID, err := s.teamOrganization(ctx, r, scope.Actor)
			if err != nil {
				return err
			}
			applyTeamOrganization(&out, organizationID)
		}
		return nil
	})
	return out, err
}

func (s *Service) ProjectCollections(ctx context.Context, scope Scope, cursor string, limit int) (ProjectCollectionPage, error) {
	out := ProjectCollectionPage{Items: []ProjectCollection{}, MaxItems: MaxProjectCollectionItems}
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	query, err := nativeReferenceQuery(scope, cursor, limit)
	if err != nil {
		return out, err
	}
	query.VisitorKeys = []string{projectCollectionActorKey(scope.Actor)}
	query.ExactVisitors = true
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		rows, err := pageRecords(r, projectCollectionKind, query)
		if err != nil {
			return err
		}
		if len(rows) == query.Limit {
			out.NextCursor = nativeReferenceCursor(rows[len(rows)-2])
			rows = rows[:len(rows)-1]
		}
		collections := make([]ProjectCollection, 0, len(rows))
		parentIDs := make([]string, 0, len(rows))
		for _, row := range rows {
			var stored projectCollectionStored
			if json.Unmarshal(row.Payload, &stored) != nil || stored.CreatorActor != scope.Actor || stored.Owner != row.Owner {
				return ErrUnavailable
			}
			collection := stored.ProjectCollection
			collection.CreatorActor = stored.CreatorActor
			collection.referenceOwners = stored.ReferenceOwners
			collection.teamOrganizationID = stored.TeamOrganizationID
			if collection.Status != "deleted" {
				collections = append(collections, collection)
				parentIDs = append(parentIDs, collection.ID)
			}
		}
		children, err := projectCollectionDescendants(r, scope, parentIDs)
		if err != nil {
			return err
		}
		// Resolve current source availability and readable counts for every
		// listed folder in one batch. Saved references stay in place for explicit
		// cleanup, but a deleted or revoked work must not be reported as readable.
		batch, err := s.projectCollectionBatch(r, collections)
		if err != nil {
			return err
		}
		organizationID, organizationResolved := int64(0), false
		for index := range collections {
			result, ok := batch[collections[index].ID]
			if !ok {
				return ErrUnavailable
			}
			collections[index] = summarizeProjectCollection(result.collection, children)
			applyProjectCollectionReadableCount(&collections[index], result.count)
			if collections[index].TeamShared {
				if !organizationResolved {
					organizationID, err = s.teamOrganization(ctx, r, scope.Actor)
					if err != nil {
						return err
					}
					organizationResolved = true
				}
				applyTeamOrganization(&collections[index], organizationID)
			}
			out.Items = append(out.Items, collections[index])
		}
		return nil
	})
	return out, err
}

func (s *Service) PreviewProjectCollection(ctx context.Context, scope Scope, id string, revision int) (ProjectCollectionPreview, error) {
	return s.previewProjectCollection(ctx, scope, id, revision, nil)
}

func (s *Service) PreviewProjectCollectionChapters(ctx context.Context, scope Scope, id string, revision int, chapterIDs []string) (ProjectCollectionPreview, error) {
	if len(chapterIDs) == 0 {
		return ProjectCollectionPreview{}, fail(400, "请选择要发布的子合集")
	}
	return s.previewProjectCollection(ctx, scope, id, revision, chapterIDs)
}

func (s *Service) previewProjectCollection(ctx context.Context, scope Scope, id string, revision int, chapterIDs []string) (ProjectCollectionPreview, error) {
	var out ProjectCollectionPreview
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	err := s.transaction(ctx, func(r Repository) error {
		collection, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		if collection.Status == "revoked" || collection.Revision != revision {
			return fail(409, "合集已更新或不可发布")
		}
		now := s.Now().UTC()
		expires := now.Add(15 * time.Minute)
		token := opaque()
		preview := projectCollectionPreviewRecord{CollectionID: id, Revision: revision, Actor: scope.Actor, Expires: expires}
		if len(chapterIDs) > 0 {
			book, err := s.projectCollectionChapterBook(r, scope, collection, chapterIDs)
			if err != nil {
				return err
			}
			preview.ChapterIDs, preview.ChapterPreview = chapterIDs, book.fingerprint()
			out.Layout, out.Chapters, out.ExcludedCount = projectCollectionChapterLayout, book.Chapters, book.Excluded
			collection = book.Collection
		} else {
			if len(collection.Items) == 0 {
				return fail(400, "请添加至少一个作品后预览发布")
			}
			collection, err = s.projectCollectionForPublication(r, scope, collection)
			if err != nil {
				return err
			}
		}
		if err = r.Insert(record("project_collection_preview", hash(token), collection.Owner, now, preview)); err != nil {
			return err
		}
		out.Collection, out.PreviewToken, out.ExpiresAt = collection, token, expires
		return nil
	})
	return out, err
}

func (s *Service) PublishProjectCollection(ctx context.Context, scope Scope, id string, revision int, previewToken, idempotencyKey string) (PublishedProjectCollection, error) {
	return s.publishProjectCollection(ctx, scope, id, revision, previewToken, idempotencyKey, false)
}

func (s *Service) PublishProjectCollectionChapters(ctx context.Context, scope Scope, id string, revision int, previewToken, idempotencyKey string) (PublishedProjectCollection, error) {
	return s.publishProjectCollection(ctx, scope, id, revision, previewToken, idempotencyKey, true)
}

func (s *Service) publishProjectCollection(ctx context.Context, scope Scope, id string, revision int, previewToken, idempotencyKey string, chapters bool) (PublishedProjectCollection, error) {
	var out PublishedProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if !validID(idempotencyKey) {
		return out, fail(400, "缺少幂等标识")
	}
	requestID := hash(fmt.Sprintf("project-collection:publish:%d:%s:%s", scope.Actor, id, idempotencyKey))
	tokenHash := hash(previewToken)
	type publicationPlan struct {
		collection ProjectCollection
		public     ProjectCollection
		book       projectCollectionBook
		replayed   bool
	}
	prepare := func(r Repository, plan *publicationPlan) error {
		if requestRow, err := r.Get("project_collection_publication", requestID); err == nil {
			var request projectCollectionPublication
			if json.Unmarshal(requestRow.Payload, &request) != nil {
				return ErrUnavailable
			}
			if request.CollectionID != id || request.Revision != revision ||
				(request.PreviewTokenHash != "" && request.PreviewTokenHash != tokenHash) {
				return fail(409, "发布幂等参数冲突")
			}
			if !scope.Allows(requestRow.Owner) {
				return fail(404, "合集不可访问")
			}
			stored, err := decode[publishedProjectCollectionStored](r, projectCollectionVersionKind, projectCollectionVersionKey(id, request.Version))
			if err != nil {
				return err
			}
			if stored.Owner != requestRow.Owner {
				return ErrUnavailable
			}
			if (stored.Layout == projectCollectionChapterLayout) != chapters {
				return fail(409, "发布幂等参数冲突")
			}
			out = stored.PublishedProjectCollection
			out.Owner = stored.Owner
			plan.replayed = true
			if chapters {
				out.Status = "published"
			}
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		collection, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		if collection.Status == "revoked" || collection.Revision != revision {
			return fail(409, "合集草稿已更新")
		}
		if !chapters && len(collection.Items) == 0 {
			return fail(400, "请添加至少一个作品后发布")
		}
		preview, err := decode[projectCollectionPreviewRecord](r, "project_collection_preview", tokenHash)
		if errors.Is(err, ErrNotFound) {
			return fail(409, "请先预览当前合集")
		}
		if err != nil {
			return err
		}
		if preview.CollectionID != id || preview.Revision != revision || preview.Actor != scope.Actor ||
			!s.Now().Before(preview.Expires) || (len(preview.ChapterIDs) > 0) != chapters {
			return fail(409, "请先预览当前合集")
		}
		var public ProjectCollection
		var book projectCollectionBook
		if chapters {
			book, err = s.projectCollectionChapterBook(r, scope, collection, preview.ChapterIDs)
			if err != nil {
				return err
			}
			if book.fingerprint() != preview.ChapterPreview {
				return fail(409, "章节内容已更新，请重新预览整册")
			}
			public = book.Collection
		} else {
			public, err = s.projectCollectionForPublication(r, scope, collection)
			if err != nil {
				return err
			}
			position := 0
			for i, item := range collection.Items {
				if item.ContentVersion > 0 && item.Type != "document" {
					collection.Items[i] = public.Items[position]
					position++
				}
			}
			collection.Cover = public.Cover
		}
		*plan = publicationPlan{collection: collection, public: public, book: book}
		return nil
	}
	if s.ModeratePublication != nil {
		var plan publicationPlan
		err := s.readTransaction(ctx, func(r Repository) error { return prepare(r, &plan) })
		if err != nil || plan.replayed {
			return out, err
		}
		// Only collection-owned text is new. Work titles and bodies belong to
		// their already published versions and are only referenced here.
		lines := []string{plan.collection.Description}
		for _, chapter := range plan.book.Chapters {
			lines = append(lines, chapter.Title)
		}
		metadata := Content{
			ID: id, Title: plan.collection.Title, Body: strings.Join(lines, "\n"), CreatorID: scope.Actor,
			ContentOrigin: ContentOriginWorkbench,
		}
		if err = s.ModeratePublication(ctx, scope, metadata); err != nil {
			return out, err
		}
	}
	err := s.transaction(ctx, func(r Repository) error {
		var plan publicationPlan
		// Rebuild against the pinned chapter fingerprint and draft revision.
		if err := prepare(r, &plan); err != nil || plan.replayed {
			return err
		}
		collection, public, book := plan.collection, plan.public, plan.book
		now := s.Now().UTC()
		collection.Status = "published"
		collection.Version++
		collection.Revision++
		collection.UpdatedAt, collection.PublishedAt = now, &now
		out = PublishedProjectCollection{ID: collection.ID, Title: collection.Title, Description: collection.Description, Cover: public.Cover, CoverItemIndex: public.CoverItemIndex, Items: public.Items, Status: "published", Revision: collection.Revision, Version: collection.Version, PublishedAt: now, Owner: collection.Owner}
		request := projectCollectionPublication{CollectionID: id, Revision: revision, Version: collection.Version}
		if chapters {
			out.Layout, out.Chapters = projectCollectionChapterLayout, book.Chapters
			request.PreviewTokenHash = tokenHash
		}
		snapshot := publishedProjectCollectionStored{
			PublishedProjectCollection: out, Owner: collection.Owner, ReferenceOwners: retainedReferenceOwners(public.Items, public.referenceOwners),
			ChapterSources: book.Sources,
		}
		if chapters {
			snapshot.Status = projectCollectionChapterVersionStatus
		}
		versionRow := record(projectCollectionVersionKind, projectCollectionVersionKey(collection.ID, collection.Version), collection.Owner, now, snapshot)
		versionRow.Content = collection.ID
		if err := r.Insert(versionRow); err != nil {
			return err
		}
		if err := r.Put(projectCollectionRecord(projectCollectionKind, collection, now)); err != nil {
			return err
		}
		requestRow := record("project_collection_publication", requestID, collection.Owner, now, request)
		requestRow.Content = collection.ID
		requestRow.Visitor = projectCollectionActorKey(scope.Actor)
		if err := r.Insert(requestRow); err != nil {
			return err
		}
		return audit(r, collection.Owner, "publish_project_collection", scope.Actor, collection.ID, now, map[string]any{"version": collection.Version})
	})
	return out, err
}

// ReadPublishedProjectCollection returns the immutable manifest, but every item
// is checked against current public authorization. Unavailable items retain
// their position without exposing their former title or identifiers.
func (s *Service) ReadPublishedProjectCollection(ctx context.Context, id string, version int) (PublishedProjectCollection, error) {
	var out PublishedProjectCollection
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		published, err := s.projectCollectionVersion(r, id, version)
		if err != nil {
			return err
		}
		out = published.PublishedProjectCollection
		out.Owner = published.Owner
		targets := make([]NativeReferenceTarget, 0, len(out.Items))
		for _, item := range out.Items {
			if item.ContentID != "" {
				targets = append(targets, NativeReferenceTarget{ContentID: item.ContentID, ContentVersion: item.ContentVersion})
			}
		}
		available, owners, err := s.projectCollectionSources(r, collectionReferenceScope(out.Owner, published.ReferenceOwners), targets)
		if err != nil {
			return err
		}
		items := make([]ProjectCollectionItem, 0, len(out.Items))
		for position, target := range out.Items {
			key := contentKey(target.ContentID, target.ContentVersion)
			item, ok := available[key]
			if !ok || owners[key] != collectionReferenceOwner(out.Owner, published.ReferenceOwners, key) {
				items = append(items, ProjectCollectionItem{Available: false})
				continue
			}
			cover := item.Cover
			if cover != nil {
				copy := *cover
				if copy.URL == "/api/v1/miniprogram/tracking/media/"+copy.ID {
					copy.URL = projectCollectionCoverPath(id, version, position, copy.ID)
				}
				cover = &copy
			}
			items = append(items, ProjectCollectionItem{Type: item.Type, Presentation: item.Presentation, RouteKey: item.RouteKey, ContentID: item.ContentID, ContentVersion: item.ContentVersion, Title: item.Title, Cover: cover, PublishedAt: item.PublishedAt, Available: true})
		}
		out.Items = items
		out.Cover = projectCollectionSavedCover(items, out.CoverItemIndex, out.Cover)
		return nil
	})
	return out, err
}

// ErrProjectCollectionItemUnavailable means the published collection was
// readable, but the requested position cannot be opened.
var ErrProjectCollectionItemUnavailable = fail(404, "合集作品不可访问")

// OpenPublishedProjectCollectionItem resolves one directory position only
// after the collection and that fixed source version pass their current checks.
// It deliberately returns no share token: directory navigation preserves the
// original collection share through EntryInput instead of minting a child share.
func (s *Service) OpenPublishedProjectCollectionItem(ctx context.Context, id string, version, position int) (map[string]any, error) {
	collection, err := s.ReadPublishedProjectCollection(ctx, id, version)
	if err != nil {
		return nil, err
	}
	if position < 0 || position >= len(collection.Items) {
		return nil, ErrProjectCollectionItemUnavailable
	}
	item := collection.Items[position]
	if !item.Available || item.RouteKey != publishedReaderRoute || !validID(item.ContentID) || item.ContentVersion < 1 {
		return nil, ErrProjectCollectionItemUnavailable
	}
	content, err := s.ReadPublishedProjectCollectionItemContent(ctx, id, version, position)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"content_id": {item.ContentID}, "content_version": {strconv.Itoa(item.ContentVersion)},
		"collection_id": {id}, "collection_version": {strconv.Itoa(version)}, "item_position": {strconv.Itoa(position)},
	}
	return map[string]any{
		"route_key":      item.RouteKey,
		"path":           "/" + item.RouteKey + "?" + query.Encode(),
		"requires_login": ContentRequiresLogin(content),
	}, nil
}

func projectCollectionMediaPath(id string, version, position int, mediaID string) string {
	return fmt.Sprintf("/api/v1/miniprogram/tracking/project-collections/%s/versions/%d/items/%d/media/%s", id, version, position, mediaID)
}

func projectCollectionCoverPath(id string, version, position int, mediaID string) string {
	return projectCollectionMediaPath(id, version, position, mediaID) + "/cover"
}

func (s *Service) projectCollectionItemContent(r Repository, id string, version, position int) (Content, error) {
	var out Content
	collection, err := s.projectCollectionVersion(r, id, version)
	if err != nil || position < 0 || position >= len(collection.Items) {
		if err != nil {
			return out, err
		}
		return out, fail(404, "合集作品不可访问")
	}
	item := collection.Items[position]
	if item.RouteKey != publishedReaderRoute {
		return out, fail(404, "合集作品不可访问")
	}
	// The position came from the already-validated directory. Reuse the
	// snapshot returned by the source access check on this same transaction.
	if err = s.Config.validateRoute(item.RouteKey); err != nil {
		return out, err
	}
	master, out, err := s.availablePublishedContent(r, item.ContentID, item.ContentVersion)
	if err != nil {
		var known *Error
		if errors.As(err, &known) && (known.Status == 404 || known.Status == 410) {
			return Content{}, fail(404, "合集作品不可访问")
		}
		return Content{}, err
	}
	expectedOwner := collectionReferenceOwner(collection.Owner, collection.ReferenceOwners, contentKey(item.ContentID, item.ContentVersion))
	if out.ID != item.ContentID || out.Version != item.ContentVersion || out.Owner != expectedOwner || !collectionMaster(master).allows(out) {
		return Content{}, fail(404, "合集作品不可访问")
	}
	return out, nil
}

// ReadPublishedProjectCollectionItemContent returns the real fixed content
// while replacing internal media URLs with collection-bound, revalidated URLs.
func (s *Service) ReadPublishedProjectCollectionItemContent(ctx context.Context, id string, version, position int) (Content, error) {
	var out Content
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		content, err := s.projectCollectionItemContent(r, id, version, position)
		if err != nil {
			return err
		}
		rewrite := func(asset *Asset) {
			if asset != nil && asset.URL == "/api/v1/miniprogram/tracking/media/"+asset.ID {
				asset.URL = projectCollectionMediaPath(id, version, position, asset.ID)
			}
		}
		if content.Cover != nil {
			cover := *content.Cover
			content.Cover = &cover
			rewrite(content.Cover)
		}
		content.Media = append([]Asset(nil), content.Media...)
		for index := range content.Media {
			rewrite(&content.Media[index])
		}
		out = content
		return nil
	})
	return out, err
}

// ReadPublishedProjectCollectionItemMedia authorizes one stored asset through
// the same current collection and fixed item checks used for the content body.
func (s *Service) ReadPublishedProjectCollectionItemMedia(ctx context.Context, id string, version, position int, mediaID string) (Asset, error) {
	return s.readCollectionMedia(ctx, id, version, position, "", 0, mediaID)
}

// ReadBoundProjectCollectionItemMedia also pins the exact work and version from
// ticket issuance. Check them in the same transaction as the asset and revocation.
func (s *Service) ReadBoundProjectCollectionItemMedia(ctx context.Context, id string, version, position int, contentID string, contentVersion int, mediaID string) (Asset, error) {
	if !validID(contentID) || contentVersion < 1 {
		return Asset{}, fail(404, "合集媒体不可访问")
	}
	return s.readCollectionMedia(ctx, id, version, position, contentID, contentVersion, mediaID)
}

func (s *Service) readCollectionMedia(ctx context.Context, id string, version, position int, contentID string, contentVersion int, mediaID string) (Asset, error) {
	var out Asset
	if !validID(mediaID) {
		return out, fail(404, "合集媒体不可访问")
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		content, err := s.projectCollectionItemContent(r, id, version, position)
		if err != nil {
			return err
		}
		if contentID != "" && (content.ID != contentID || content.Version != contentVersion || !ContentRequiresLogin(content)) {
			return fail(404, "合集媒体不可访问")
		}
		assets := append([]Asset(nil), content.Media...)
		if content.Cover != nil {
			assets = append(assets, *content.Cover)
		}
		for _, asset := range assets {
			if asset.ID != mediaID || asset.URL != "/api/v1/miniprogram/tracking/media/"+mediaID {
				continue
			}
			stored, err := decode[Asset](r, "media", mediaID)
			if err != nil || stored != asset {
				if err != nil && !errors.Is(err, ErrNotFound) {
					return err
				}
				return fail(404, "合集媒体不可访问")
			}
			out = stored
			return nil
		}
		return fail(404, "合集媒体不可访问")
	})
	return out, err
}

func (s *Service) RevokeProjectCollection(ctx context.Context, scope Scope, id string, revision int, reason, idempotencyKey string) (ProjectCollection, error) {
	var out ProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if !trim(reason, 500) || !validID(idempotencyKey) {
		return out, fail(400, "撤回原因或幂等标识无效")
	}
	err := s.transaction(ctx, func(r Repository) error {
		requestID := hash(fmt.Sprintf("project-collection:revoke:%d:%s:%s", scope.Actor, id, idempotencyKey))
		if requestRow, err := r.Get("project_collection_revocation", requestID); err == nil {
			var done projectCollectionRevocation
			if json.Unmarshal(requestRow.Payload, &done) != nil {
				return ErrUnavailable
			}
			if done.ID != id || done.RequestedRevision != revision || done.ReasonHash != hash(reason) {
				return fail(409, "撤回幂等参数冲突")
			}
			if !scope.Allows(requestRow.Owner) || done.Owner != requestRow.Owner {
				return fail(404, "合集不可访问")
			}
			out = done.ProjectCollection
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		collection, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		if collection.Revision != revision {
			return fail(409, "合集已更新")
		}
		if collection.Version < 1 || collection.Status != "published" {
			return fail(409, "未发布合集请直接删除草稿")
		}
		now := s.Now().UTC()
		collection.Status = "revoked"
		// A withdrawn collection must not keep a team grant that could be
		// resurrected by a later restore. Reopening requires the author's switch.
		collection.TeamShared = false
		collection.teamOrganizationID = 0
		collection.Revision++
		collection.UpdatedAt = now
		out = collection
		if err = r.Put(projectCollectionRecord(projectCollectionKind, collection, now)); err != nil {
			return err
		}
		if err = r.Insert(record("project_collection_revocation", requestID, collection.Owner, now, projectCollectionRevocation{ProjectCollection: collection, RequestedRevision: revision, ReasonHash: hash(reason)})); err != nil {
			return err
		}
		return audit(r, collection.Owner, "revoke_project_collection", scope.Actor, collection.ID, now, map[string]string{"reason_hash": hash(reason)})
	})
	return out, err
}

func (s *Service) DeleteProjectCollectionDraft(ctx context.Context, scope Scope, id string, revision int) (ProjectCollectionDeletion, error) {
	var out ProjectCollectionDeletion
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	err := s.transaction(ctx, func(r Repository) error {
		collection, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		hasChildren, err := projectCollectionHasChildren(r, scope, id)
		if err != nil {
			return err
		}
		if hasChildren {
			return fail(409, "请先移动或删除该主合集下的子合集")
		}
		if collection.Revision != revision {
			return fail(409, "合集已更新，请重新读取")
		}
		if collection.Version != 0 || collection.Status != "draft" {
			return fail(409, "只能删除未发布合集草稿")
		}
		now := s.Now().UTC()
		collection.Status = "deleted"
		collection.TeamShared = false
		collection.teamOrganizationID = 0
		collection.Revision++
		collection.UpdatedAt = now
		if err = r.Put(projectCollectionRecord(projectCollectionKind, collection, now)); err != nil {
			return err
		}
		if s.OnCollectionRevoke != nil {
			if err = s.OnCollectionRevoke(sourceReadContext(ctx, r), id); err != nil {
				return err
			}
		}
		out = ProjectCollectionDeletion{CollectionID: id, Revision: collection.Revision, Status: collection.Status, DeletedAt: now}
		return audit(r, collection.Owner, "delete_project_collection_draft", scope.Actor, id, now, map[string]any{"revision": collection.Revision})
	})
	return out, err
}

// DeleteProjectCollection soft-deletes any actor-owned collection lifecycle
// state. Immutable manifests and source works remain stored for audit, while
// current-master validation makes every old public URL unavailable.
func (s *Service) DeleteProjectCollection(ctx context.Context, scope Scope, id string, revision int) (ProjectCollectionDeletion, error) {
	var out ProjectCollectionDeletion
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	err := s.transaction(ctx, func(r Repository) error {
		collection, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		hasChildren, err := projectCollectionHasChildren(r, scope, id)
		if err != nil {
			return err
		}
		if hasChildren {
			return fail(409, "请先移动或删除该主合集下的子合集")
		}
		if collection.Revision != revision {
			return fail(409, "合集已更新，请重新读取")
		}
		now := s.Now().UTC()
		collection.Status = "deleted"
		collection.TeamShared = false
		collection.teamOrganizationID = 0
		collection.Revision++
		collection.UpdatedAt = now
		if err = r.Put(projectCollectionRecord(projectCollectionKind, collection, now)); err != nil {
			return err
		}
		if s.OnCollectionRevoke != nil {
			if err = s.OnCollectionRevoke(sourceReadContext(ctx, r), id); err != nil {
				return err
			}
		}
		out = ProjectCollectionDeletion{CollectionID: id, Revision: collection.Revision, Status: collection.Status, DeletedAt: now}
		return audit(r, collection.Owner, "delete_project_collection", scope.Actor, id, now, map[string]any{"revision": collection.Revision, "last_version": collection.Version})
	})
	return out, err
}

// ReorderProjectCollection normalizes all siblings in one transaction. This
// avoids sort-order collisions after repeated up/down moves.
func (s *Service) ReorderProjectCollection(ctx context.Context, scope Scope, in ProjectCollectionReorder) (ProjectCollection, error) {
	var out ProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if !validID(in.CollectionID) || in.ExpectedRevision < 1 || (in.Direction != -1 && in.Direction != 1) {
		return out, fail(400, "合集排序参数无效")
	}
	err := s.transaction(ctx, func(r Repository) error {
		collection, err := projectCollectionOwned(r, scope, in.CollectionID)
		if err != nil {
			return err
		}
		if collection.Revision != in.ExpectedRevision {
			return fail(409, "合集已更新，请重新读取")
		}
		siblings, err := projectCollectionSiblings(r, scope, collection)
		if err != nil {
			return err
		}
		position := -1
		for index := range siblings {
			if siblings[index].ID == collection.ID {
				position = index
				break
			}
		}
		if position < 0 {
			return fail(409, "合集顺序已变更")
		}
		target := position + in.Direction
		if in.TargetID != "" {
			target = -1
			for i, row := range siblings {
				if row.ID == in.TargetID && row.ID != collection.ID {
					target = i
					if position < i {
						target--
					}
					if in.Direction > 0 {
						target++
					}
					break
				}
			}
		}
		if target < 0 || target >= len(siblings) {
			return fail(409, "合集位置已变更，请刷新后重试")
		}
		if target == position {
			out = siblings[position]
			return nil
		}
		moving := siblings[position]
		if position < target {
			copy(siblings[position:target], siblings[position+1:target+1])
		} else {
			copy(siblings[target+1:position+1], siblings[target:position])
		}
		siblings[target] = moving
		out = moving
		now := s.Now().UTC()
		base := now.UnixMilli() * 1000
		for index := range siblings {
			sortOrder := base - int64(index)
			if siblings[index].SortOrder == sortOrder {
				continue
			}
			siblings[index].SortOrder = sortOrder
			siblings[index].Revision++
			siblings[index].UpdatedAt = now
			if err = r.Put(projectCollectionRecord(projectCollectionKind, siblings[index], now)); err != nil {
				return err
			}
			if siblings[index].ID == collection.ID {
				out = siblings[index]
			}
		}
		return audit(r, collection.Owner, "reorder_project_collection", scope.Actor, collection.ID, now, map[string]any{"direction": in.Direction, "revision": out.Revision})
	})
	return out, err
}

// DissolveProjectCollection promotes direct children and deletes the shell in
// one transaction. Source notes and immutable published manifests are kept.
func (s *Service) DissolveProjectCollection(ctx context.Context, scope Scope, id string, revision int) (ProjectCollectionDeletion, error) {
	var out ProjectCollectionDeletion
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	err := s.transaction(ctx, func(r Repository) error {
		collection, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		if collection.Revision != revision {
			return fail(409, "合集已更新，请重新读取")
		}
		indexes, err := projectCollectionIndexesByParents(r, scope, []string{id})
		if err != nil {
			return err
		}
		children, err := projectCollectionFolders(r, scope, collection.Owner, indexes)
		if err != nil {
			return err
		}
		now := s.Now().UTC()
		for index := range children {
			children[index].ParentID = collection.ParentID
			// A promoted child never inherits the dissolved root's switch.
			children[index].TeamShared = false
			children[index].teamOrganizationID = 0
			children[index].Revision++
			children[index].UpdatedAt = now
			if err = r.Put(projectCollectionRecord(projectCollectionKind, children[index], now)); err != nil {
				return err
			}
		}
		collection.Status = "deleted"
		collection.TeamShared = false
		collection.teamOrganizationID = 0
		collection.Revision++
		collection.UpdatedAt = now
		if err = r.Put(projectCollectionRecord(projectCollectionKind, collection, now)); err != nil {
			return err
		}
		if s.OnCollectionRevoke != nil {
			if err = s.OnCollectionRevoke(sourceReadContext(ctx, r), id); err != nil {
				return err
			}
		}
		out = ProjectCollectionDeletion{CollectionID: id, Revision: collection.Revision, Status: collection.Status, DeletedAt: now}
		return audit(r, collection.Owner, "dissolve_project_collection", scope.Actor, id, now, map[string]any{"revision": collection.Revision, "promoted_children": len(children)})
	})
	return out, err
}
