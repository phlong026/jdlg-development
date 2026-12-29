package tracking

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	workbenchCreatedAt  = "created_at"
	workbenchPageViews  = "workbench_page_views"
	workbenchCollection = "collection"
)

// WorkbenchContents exposes content metadata and, when requested, aggregate
// view totals for the authorized catalog. Tracking analytics retain their
// separate visitor permission.
func (s *Service) WorkbenchContents(ctx context.Context, scope Scope, f Filter) (List, error) {
	out := List{Items: []Content{}, UnassignedOnly: f.UnassignedOnly, TagID: f.TagID}
	if err := s.authorized(scope); err != nil {
		return out, err
	}
	if !scope.Manage || hasVisitorFilter(f) || f.Visitor != "" {
		return out, fail(403, "无内容工作台查询权限")
	}
	classified := f.UnassignedOnly || f.TagID != ""
	if classified {
		if err := s.projectCollectionAccess(scope); err != nil {
			return out, err
		}
		if f.TagID != "" && !validID(f.TagID) {
			return out, fail(400, "标签标识无效")
		}
	}
	// 工具和模板访问快照供客户跟踪使用。旧排序会转到 Contents，也要在分页前排除。
	f.excludeToolAndTemplateSnapshots = true
	order := f.Sort
	switch order {
	case "", workbenchCreatedAt:
		order = workbenchCreatedAt
	case "page_views":
		order = workbenchPageViews
		f.Start, f.End = time.Time{}, time.Time{}
	case workbenchCollection:
		if err := s.projectCollectionAccess(scope); err != nil {
			return out, err
		}
	case "last_visit", "shares", "visible_ms":
		scope.View = false
		if !classified {
			return s.Contents(ctx, scope, f, "")
		}
	default:
		return out, fail(400, "排序无效")
	}
	f.Sort, f.Search, f.Intent = "", "", ""
	f, err := s.Normalize(f)
	if err != nil {
		return out, err
	}
	f.Sort = order
	out.Snapshot = Snapshot{f.AsOf, MetricVersion}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		var sources map[catalogSourceKey]catalogRecordKey
		if (classified || f.WorkbenchCards) && f.Content == "" {
			sources = make(map[catalogSourceKey]catalogRecordKey)
		}
		catalog, err := readCatalog(r, scope, f, f.Content, sources)
		if err != nil {
			return err
		}
		selected, revision := matchingCatalog(catalog, f.ContentSearch)
		items := make([]Content, 0, len(selected))
		for _, item := range catalog {
			if selected[item.ID] {
				items = append(items, item)
			}
		}
		if f.UnassignedOnly || order == workbenchCollection {
			if err = addWorkbenchCollectionGroups(r, scope, f, items); err != nil {
				return err
			}
		}
		if classified {
			var membershipRevision string
			items, membershipRevision, err = filterWorkbenchClassification(r, scope, f, items)
			if err != nil {
				return err
			}
			revision = joinedQueryRevision(revision, membershipRevision)
		}
		switch order {
		case workbenchPageViews:
			err = s.addWorkbenchPageViews(r, scope, f, items)
		case workbenchCollection:
			if !f.UnassignedOnly {
				revision = joinedQueryRevision(revision, workbenchCollectionRevision(items))
			}
		}
		if err != nil {
			return err
		}
		if err = checkProfileRevision(f, revision); err != nil {
			return err
		}
		sort.Slice(items, func(i, j int) bool {
			return compareContentOrder(f, contentOrder(items[i], order), contentOrder(items[j], order)) < 0
		})
		size := f.Limit
		if f.Limit == 20 && f.WorkbenchPages > 1 && f.WorkbenchPages <= 5 {
			size *= f.WorkbenchPages
		}
		page, cursor, err := paginateContentWindow(f, items, size)
		if err != nil {
			return err
		}
		if sources != nil {
			if err = hydrateWorkbenchPage(r, permittedOwners(scope, f.Owner), page, sources); err != nil {
				return err
			}
		}
		out.Items, out.Cursor = page, withProfileRevision(cursor, revision)
		out.ProfileRevision = revision
		out.FirstCursor = withProfileRevision(firstContentCursor(f), revision)
		return nil
	})
	return out, err
}

type workbenchContentKey struct{ owner, id string }

// Hydrate only the records selected by the sorted page, under the same
// transaction and owner predicate as the candidate scan. Legacy catalog
// record IDs may differ from the content ID returned to callers.
func hydrateWorkbenchPage(r Repository, owners []string, page []Content, sources map[catalogSourceKey]catalogRecordKey) error {
	positions := make(map[catalogRecordKey]int, len(page))
	idsByKind := make(map[string][]string)
	for i, item := range page {
		key, ok := sources[catalogSourceKey{item.Owner, item.ID, item.ReadOnly}]
		if !ok {
			return ErrUnavailable
		}
		positions[key] = i
		idsByKind[key.kind] = append(idsByKind[key.kind], key.id)
	}
	for kind, ids := range idsByKind {
		rows, err := scopedRecords(r, kind, RecordQuery{Owners: owners, IDs: ids})
		if err != nil {
			return err
		}
		if len(rows) != len(ids) {
			return ErrUnavailable
		}
		for _, row := range rows {
			i, ok := positions[catalogRecordKey{kind, row.ID}]
			if !ok {
				return ErrUnavailable
			}
			summary := page[i]
			var full Content
			if json.Unmarshal(row.Payload, &full) != nil || full.ID != summary.ID || full.Owner != summary.Owner || row.Owner != summary.Owner ||
				full.ReadOnly != summary.ReadOnly || full.Status != summary.Status || full.Status == "deleted" {
				return ErrUnavailable
			}
			full.CreatedAt, full.Presentation = summary.CreatedAt, ContentPresentation(full)
			full.CollectionID, full.CollectionTitle = summary.CollectionID, summary.CollectionTitle
			full.PageViews, full.VisibleMS, full.LastVisit = summary.PageViews, summary.VisibleMS, summary.LastVisit
			full.Identified, full.Anonymous, full.Shares = summary.Identified, summary.Anonymous, summary.Shares
			page[i] = full
		}
	}
	return nil
}

func (s *Service) addWorkbenchPageViews(r Repository, scope Scope, f Filter, items []Content) error {
	if len(items) == 0 {
		return nil
	}
	counts := make(map[workbenchContentKey]int, len(items))
	owners := make(map[string]bool)
	ids := make(map[string]bool, len(items))
	for _, item := range items {
		counts[workbenchContentKey{item.Owner, item.ID}] = 0
		owners[item.Owner] = true
		ids[item.ID] = true
	}
	// Retained projections and raw events share the same validity rules as the
	// existing tracking totals, including deleted sessions and test events.
	selectedOwners := make([]string, 0, len(owners))
	for _, owner := range scope.Owners {
		if owners[owner] {
			selectedOwners = append(selectedOwners, owner)
		}
	}
	scope.Owners = selectedOwners
	facts, err := s.readFacts(r, scope, f, factSelection{Summaries: true, ContentIDs: slices.Sorted(maps.Keys(ids))})
	if err != nil {
		return err
	}
	for _, fact := range facts {
		key := workbenchContentKey{fact.Owner, fact.Content}
		if _, present := counts[key]; present && fact.Count {
			counts[key]++
		}
	}
	for i, item := range items {
		items[i].PageViews = counts[workbenchContentKey{item.Owner, item.ID}]
	}
	return nil
}

func filterWorkbenchClassification(r Repository, scope Scope, f Filter, items []Content) ([]Content, string, error) {
	filtered := items[:0]
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.ReadOnly || item.Status == "revoked" || strings.HasPrefix(item.ID, "legacy:") || (f.UnassignedOnly && item.CollectionID != "") {
			continue
		}
		ids = append(ids, item.ID)
		filtered = append(filtered, item)
	}
	if len(ids) > 0 && f.TagID != "" {
		active, err := activeContentTagSet(r, scope)
		if err != nil {
			return nil, "", err
		}
		if !active[f.TagID] {
			return []Content{}, hash("inactive-tag"), nil
		}
		assignments, err := contentTagAssignmentsIn(r, scope, ids, map[string]bool{f.TagID: true})
		if err != nil {
			return nil, "", err
		}
		count := 0
		for i, assignment := range assignments.Items {
			if len(assignment.TagIDs) > 0 {
				filtered[count] = filtered[i]
				ids[count] = ids[i]
				count++
			}
		}
		filtered, ids = filtered[:count], ids[:count]
	}
	// Mutable memberships can change between requests with the same creation snapshot.
	sort.Strings(ids)
	return filtered, hash(string(marshal(ids))), nil
}

// A copied folder can reference another owner's work. Match catalog candidates
// by their global content ID across the folders the actor can currently manage.
func addWorkbenchCollectionGroups(r Repository, scope Scope, f Filter, items []Content) error {
	if len(items) == 0 {
		return nil
	}
	type group struct {
		id, title string
		createdAt time.Time
	}
	byContent := make(map[string]group, len(items))
	for _, item := range items {
		byContent[item.ID] = group{}
	}
	rows, err := scopedRecords(r, projectCollectionKind, RecordQuery{
		Owners: scope.Owners, VisitorKeys: []string{projectCollectionActorKey(scope.Actor)},
		ExactVisitors: true, CollectionSourceMetadata: true,
	})
	if err != nil {
		return err
	}
	for _, row := range rows {
		var index projectCollectionIndex
		if json.Unmarshal(row.Payload, &index) != nil || index.Marker != 1 || index.Owner != row.Owner || index.ID != row.ID || index.CreatorActor != scope.Actor || !scope.Allows(row.Owner) {
			return ErrUnavailable
		}
		if index.Status != "draft" && index.Status != "published" {
			continue
		}
		// New folders stay outside an existing grouped snapshot. The unassigned
		// list tracks current filing, so newly filed works invalidate its cursor.
		if !f.UnassignedOnly && index.CreatedAt.After(f.AsOf) {
			continue
		}
		for _, id := range index.ContentIDs {
			current, present := byContent[id]
			if present && (current.id == "" || index.CreatedAt.After(current.createdAt) || index.CreatedAt.Equal(current.createdAt) && index.ID < current.id) {
				byContent[id] = group{index.ID, index.Title, index.CreatedAt}
			}
		}
	}
	for i, item := range items {
		chosen := byContent[item.ID]
		items[i].CollectionID, items[i].CollectionTitle = chosen.id, chosen.title
	}
	return nil
}

func workbenchCollectionRevision(items []Content) string {
	// The mutable collection membership cannot be reconstructed at an old
	// snapshot. Reject a continued cursor when its visible grouping changed.
	groups := make([]string, 0, len(items))
	for _, item := range items {
		if item.CollectionID != "" {
			groups = append(groups, item.Owner+"\x00"+item.ID+"\x00"+item.CollectionID+"\x00"+item.CollectionTitle)
		}
	}
	sort.Strings(groups)
	return hash(string(marshal(groups)))
}
