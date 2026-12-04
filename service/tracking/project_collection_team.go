package tracking

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"
)

// TeamProjectCollection shares the collection response shape with the route
// layer: ID, Title, ItemCount and the flattened Folders directory. The type
// alias keeps the management structure reusable without persisting the
// team-only fields (they carry json:"-").
type TeamProjectCollection = ProjectCollection

// teamReadableItem remembers the source owner so a copy can keep the fixed
// reference while the reader only receives display metadata.
type teamReadableItem struct {
	item        ProjectCollectionItem
	sourceOwner string
}

type teamReadableFolder struct {
	items []teamReadableItem
}

// SetProjectCollectionTeamSharing toggles the single first-level switch. A new
// grant is bound to the creator's organization at the moment it is opened; a
// later transfer stops old colleague links without rewriting the collection.
func (s *Service) SetProjectCollectionTeamSharing(ctx context.Context, scope Scope, id string, revision int, enabled bool) (ProjectCollection, error) {
	var out ProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if !validID(id) || revision < 1 {
		return out, fail(400, "合集或修订号无效")
	}
	err := s.transaction(ctx, func(r Repository) error {
		collection, err := projectCollectionOwned(r, scope, id)
		if err != nil {
			return err
		}
		if collection.ParentID != "" {
			return fail(409, "只有一级合集可以开启团队共享")
		}
		if collection.Status != "draft" && collection.Status != "published" {
			return fail(409, "已撤回合集不能共享给团队")
		}
		if collection.Revision != revision {
			return fail(409, "合集已更新，请重新读取")
		}
		organizationID := int64(0)
		if enabled {
			organizationID, err = s.projectCollectionDiscoveryOrganization(ctx, r, scope.Actor)
			if err != nil {
				return err
			}
		}
		sameState := collection.TeamShared == enabled && (!enabled || collection.teamOrganizationID == organizationID)
		if sameState {
			if enabled {
				out = collection
				return nil
			}
			// Same-state false still has to distinguish an ordinary save's
			// default from an explicit decision. A first explicit off, or a
			// latest explicit on, falls through to the single update below.
			lastEnabled, found, err := s.projectCollectionTeamSharingLatest(r, collection.Owner, collection.ID)
			if err != nil {
				return err
			}
			if found && !lastEnabled {
				out = collection
				return nil
			}
		}
		now := s.Now().UTC()
		collection.TeamShared = enabled
		collection.teamOrganizationID = organizationID
		collection.Revision++
		collection.UpdatedAt = now
		out = collection
		if err = r.Put(projectCollectionRecord(projectCollectionKind, collection, now)); err != nil {
			return err
		}
		tree, err := projectCollectionDescendants(r, scope, []string{collection.ID})
		if err != nil {
			return err
		}
		out = summarizeProjectCollection(out, tree)
		return audit(r, collection.Owner, "set_project_collection_team_sharing", scope.Actor, collection.ID, now,
			map[string]any{"revision": collection.Revision, "enabled": enabled})
	})
	return out, err
}

// teamProjectCollectionForReader resolves one shared first-level root for a
// colleague. Every read rechecks the creator's current organization and the
// viewer's membership, so closing the switch, transferring accounts or moving
// the folder invalidates old links immediately.
func (s *Service) teamProjectCollectionForReader(ctx context.Context, r Repository, scope Scope, rootID string) (ProjectCollection, Scope, error) {
	var empty ProjectCollection
	// The reader is the single gate for the directory, version-zero bodies and
	// media. Feature and workbench permission checks must run here too, so a
	// content/media URL cannot bypass what the directory enforces.
	if err := s.projectCollectionAccess(scope); err != nil {
		return empty, Scope{}, err
	}
	if !validID(rootID) {
		return empty, Scope{}, fail(404, "团队合集不可访问")
	}
	stored, err := decode[projectCollectionStored](r, projectCollectionKind, rootID)
	if errors.Is(err, ErrNotFound) {
		return empty, Scope{}, fail(404, "团队合集不可访问")
	}
	if err != nil {
		return empty, Scope{}, err
	}
	root := stored.ProjectCollection
	root.CreatorActor = stored.CreatorActor
	root.referenceOwners = stored.ReferenceOwners
	root.teamOrganizationID = stored.TeamOrganizationID
	if root.ID != rootID || root.Owner == "" || root.ParentID != "" || root.CreatorActor <= 0 ||
		!root.TeamShared || stored.TeamOrganizationID <= 0 ||
		(root.Status != "draft" && root.Status != "published") {
		return empty, Scope{}, fail(404, "团队合集不可访问")
	}
	creatorOrganization, err := s.projectCollectionDiscoveryOrganization(ctx, r, root.CreatorActor)
	if err != nil {
		if projectCollectionDiscoveryIneligible(err) {
			return empty, Scope{}, fail(404, "团队合集不可访问")
		}
		return empty, Scope{}, err
	}
	if creatorOrganization != stored.TeamOrganizationID {
		return empty, Scope{}, fail(404, "团队合集不可访问")
	}
	viewerOrganization, err := s.projectCollectionDiscoveryOrganization(ctx, r, scope.Actor)
	if err != nil {
		if projectCollectionDiscoveryIneligible(err) {
			return empty, Scope{}, fail(404, "团队合集不可访问")
		}
		return empty, Scope{}, err
	}
	if viewerOrganization != creatorOrganization {
		return empty, Scope{}, fail(404, "团队合集不可访问")
	}
	if scope.Actor != root.CreatorActor {
		member, err := s.projectCollectionDiscoveryMember(ctx, r, scope.Actor, viewerOrganization, root.CreatorActor)
		if err != nil {
			return empty, Scope{}, err
		}
		if member == nil {
			return empty, Scope{}, fail(404, "团队合集不可访问")
		}
	}
	root.TeamShared = true
	author := Scope{Tenant: scope.Tenant, Actor: root.CreatorActor, Owners: []string{root.Owner}, View: true, Manage: true}
	return root, author, nil
}

// TeamProjectCollections lists the live colleague directories of the current
// organization. It never depends on a public version: a brand-new draft root
// with version zero is listed and can be opened.
func (s *Service) TeamProjectCollections(ctx context.Context, scope Scope, cursor string, limit int, memberID int64) (ProjectCollectionDiscoveryPage, error) {
	out := ProjectCollectionDiscoveryPage{Items: []DiscoveredProjectCollection{}, Scope: "organization"}
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	if memberID < 0 {
		return out, fail(400, "成员标识无效")
	}
	query, err := nativeReferenceQuery(Scope{}, cursor, limit)
	if err != nil {
		return out, err
	}
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		organizationID, err := s.projectCollectionDiscoveryOrganization(ctx, r, scope.Actor)
		if err != nil {
			return err
		}
		out.OrganizationID = strconv.FormatInt(organizationID, 10)
		if memberID > 0 {
			out.SelectedMember, err = s.projectCollectionDiscoveryMember(ctx, r, scope.Actor, organizationID, memberID)
			if err != nil {
				return err
			}
		}
		// Eligibility and keyset paging are resolved on the original store. The
		// SQL implementation filters organization, active author, shared root,
		// revocation and limit+1 before any page is expanded.
		roots, err := s.teamProjectCollectionRootsForPage(ctx, r, scope.Actor, organizationID, memberID, query)
		if err != nil {
			return err
		}
		pageSize := query.Limit - 1
		if pageSize < 1 {
			pageSize = 1
		}
		page := roots
		if len(page) > pageSize {
			out.NextCursor = nativeReferenceCursor(page[pageSize-1].cursor)
			page = page[:pageSize]
		}
		rootValues := make([]ProjectCollection, 0, len(page))
		for _, root := range page {
			rootValues = append(rootValues, root.root)
		}
		trees, err := s.teamProjectCollectionTrees(ctx, r, rootValues)
		if err != nil {
			return err
		}
		for _, root := range page {
			tree := trees[root.root.ID]
			out.Items = append(out.Items, DiscoveredProjectCollection{
				CuratorID:   root.root.CreatorActor,
				CuratorName: root.authorName,
				ID:          root.root.ID,
				Title:       root.root.Title,
				Version:     root.root.Version,
				PublishedAt: root.root.UpdatedAt,
				ItemCount:   tree.ItemCount,
				AuthorID:    strconv.FormatInt(root.root.CreatorActor, 10),
				AuthorName:  root.authorName,
				TeamShared:  true,
			})
		}
		return nil
	})
	return out, err
}

// TeamProjectCollection returns the live directory for one shared root,
// including empty folders and every readable note in saved order.
func (s *Service) TeamProjectCollection(ctx context.Context, scope Scope, rootID string) (TeamProjectCollection, error) {
	var out TeamProjectCollection
	if err := s.projectCollectionAccess(scope); err != nil {
		return out, err
	}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		root, _, err := s.teamProjectCollectionForReader(ctx, r, scope, rootID)
		if err != nil {
			return err
		}
		trees, err := s.teamProjectCollectionTrees(ctx, r, []ProjectCollection{root})
		if err != nil {
			return err
		}
		out = trees[root.ID]
		return nil
	})
	return out, err
}

// teamProjectCollectionTrees loads the whole directory for a page of roots in
// batches: descendants and folder rows per creator, then fixed sources per
// source owner and live version-zero notes per owner. Items are deduplicated by
// content ID inside each folder, keeping the first still-readable version.
func (s *Service) teamProjectCollectionTrees(ctx context.Context, r Repository, roots []ProjectCollection) (map[string]TeamProjectCollection, error) {
	out := make(map[string]TeamProjectCollection, len(roots))
	if len(roots) == 0 {
		return out, nil
	}
	type groupKey struct {
		owner string
		actor int64
	}
	groups := map[groupKey][]ProjectCollection{}
	var order []groupKey
	for _, root := range roots {
		key := groupKey{owner: root.Owner, actor: root.CreatorActor}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], root)
	}
	folderByID := map[string]ProjectCollection{}
	rootByFolder := map[string]string{}
	children := map[string][]ProjectCollection{}
	for _, key := range order {
		members := groups[key]
		author := Scope{Actor: key.actor, Owners: []string{key.owner}}
		rootIDs := make([]string, 0, len(members))
		for _, root := range members {
			rootIDs = append(rootIDs, root.ID)
		}
		descendants, err := projectCollectionDescendants(r, author, rootIDs)
		if err != nil {
			return nil, err
		}
		indexRoot := map[string]string{}
		indexes := make([]projectCollectionIndex, 0)
		for _, root := range members {
			for _, index := range descendantFolderIndexes(root, descendants) {
				if indexRoot[index.ID] != "" {
					continue
				}
				indexRoot[index.ID] = root.ID
				indexes = append(indexes, index)
			}
		}
		folders, err := projectCollectionFolders(r, author, key.owner, indexes)
		if err != nil {
			return nil, err
		}
		for _, folder := range folders {
			rootID := indexRoot[folder.ID]
			if rootID == "" || (folder.Status != "draft" && folder.Status != "published") {
				continue
			}
			folderByID[folder.ID] = folder
			rootByFolder[folder.ID] = rootID
			children[folder.ParentID] = append(children[folder.ParentID], folder)
		}
		for _, root := range members {
			folderByID[root.ID] = root
			rootByFolder[root.ID] = root.ID
		}
	}
	allFolders := make([]ProjectCollection, 0, len(folderByID))
	for _, folder := range folderByID {
		allFolders = append(allFolders, folder)
	}
	readable, err := s.teamReadableFolders(ctx, r, allFolders, rootByFolder)
	if err != nil {
		return nil, err
	}
	for _, root := range roots {
		seen := map[string]bool{}
		folders := make([]ProjectCollection, 0)
		for _, folder := range teamTraversal(root.ID, folderByID, children) {
			read := readable[folder.ID]
			items := make([]ProjectCollectionItem, 0, len(read.items))
			for _, value := range read.items {
				items = append(items, value.item)
				seen[value.item.ContentID] = true
			}
			folder.Items = items
			folder.TeamShared = false
			folder.ItemCount = 0
			folder.Folders = nil
			folders = append(folders, folder)
		}
		out[root.ID] = TeamProjectCollection{ID: root.ID, Title: root.Title, ItemCount: len(seen), Folders: folders, TeamShared: true}
	}
	return out, nil
}

func sortTeamFolders(folders []ProjectCollection) {
	sort.SliceStable(folders, func(i, j int) bool {
		left, right := folders[i].SortOrder, folders[j].SortOrder
		if left == 0 {
			left = folders[i].CreatedAt.UnixMilli() * 1000
		}
		if right == 0 {
			right = folders[j].CreatedAt.UnixMilli() * 1000
		}
		if left == right {
			return folders[i].ID < folders[j].ID
		}
		return left > right
	})
}

// teamTraversal returns the root first and then each nested folder in saved
// sibling order, including empty directories.
func teamTraversal(rootID string, folderByID map[string]ProjectCollection, children map[string][]ProjectCollection) []ProjectCollection {
	queue := []string{rootID}
	out := make([]ProjectCollection, 0)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		folder, ok := folderByID[id]
		if !ok {
			continue
		}
		out = append(out, folder)
		kids := append([]ProjectCollection(nil), children[id]...)
		sortTeamFolders(kids)
		for _, kid := range kids {
			queue = append(queue, kid.ID)
		}
	}
	return out
}

// teamReadableFolders resolves item metadata in batches and keeps only notes a
// colleague may open now. Private documents and unavailable fixed versions are
// omitted, so their titles and identifiers never reach the team response.
func (s *Service) teamReadableFolders(ctx context.Context, r Repository, folders []ProjectCollection, rootByFolder map[string]string) (map[string]teamReadableFolder, error) {
	out := make(map[string]teamReadableFolder, len(folders))
	if len(folders) == 0 {
		return out, nil
	}
	privateByOwner := map[string][]string{}
	seenPrivate := map[string]map[string]bool{}
	fixedTargets := map[string][]NativeReferenceTarget{}
	seenFixed := map[string]bool{}
	for _, folder := range folders {
		for _, saved := range folder.Items {
			if !validID(saved.ContentID) || saved.ContentVersion < 0 {
				continue
			}
			if saved.ContentVersion == 0 {
				seen := seenPrivate[folder.Owner]
				if seen == nil {
					seen = map[string]bool{}
					seenPrivate[folder.Owner] = seen
				}
				if !seen[saved.ContentID] {
					seen[saved.ContentID] = true
					privateByOwner[folder.Owner] = append(privateByOwner[folder.Owner], saved.ContentID)
				}
				continue
			}
			if saved.RouteKey != publishedReaderRoute {
				continue
			}
			owner := collectionReferenceOwner(folder.Owner, folder.referenceOwners, contentKey(saved.ContentID, saved.ContentVersion))
			if owner == "" {
				continue
			}
			key := owner + "\x00" + contentKey(saved.ContentID, saved.ContentVersion)
			if seenFixed[key] {
				continue
			}
			seenFixed[key] = true
			fixedTargets[owner] = append(fixedTargets[owner], NativeReferenceTarget{ContentID: saved.ContentID, ContentVersion: saved.ContentVersion})
		}
	}
	private := map[string]Content{}
	for owner, ids := range privateByOwner {
		rows, err := scopedRecords(r, "content", RecordQuery{Owners: []string{owner}, IDs: ids, CollectionSourceMetadata: true})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			var note Content
			if json.Unmarshal(row.Payload, &note) != nil || note.ID != row.ID || note.Owner != row.Owner {
				return nil, ErrUnavailable
			}
			private[owner+"\x00"+note.ID] = note
		}
	}
	fixed, err := s.teamResolveFixedSources(r, fixedTargets)
	if err != nil {
		return nil, err
	}
	for _, folder := range folders {
		rootID := rootByFolder[folder.ID]
		if rootID == "" {
			continue
		}
		seen := map[string]bool{}
		result := teamReadableFolder{}
		for _, saved := range folder.Items {
			if !validID(saved.ContentID) || saved.ContentVersion < 0 || seen[saved.ContentID] {
				continue
			}
			if saved.ContentVersion == 0 {
				note, ok := private[folder.Owner+"\x00"+saved.ContentID]
				if !ok || note.CreatorID != folder.CreatorActor || note.Owner != folder.Owner || note.ReadOnly ||
					(note.Status != "draft" && note.Status != "published") || note.Type == "document" || note.BodyFormat == "document_v1" {
					continue
				}
				presentation := note.Presentation
				if presentation == "" {
					presentation = ContentPresentation(note)
				}
				item := ProjectCollectionItem{
					Type: note.Type, Presentation: presentation, RouteKey: publishedReaderRoute,
					ContentID: note.ID, ContentVersion: 0, Title: note.Title, PublishedAt: note.PublishedAt, Available: true,
				}
				if note.Cover != nil && teamNoteAsset(*note.Cover) {
					cover := *note.Cover
					cover.URL = teamNoteMediaPath(rootID, folder.ID, note.ID, 0, cover.ID)
					item.Cover = &cover
				}
				seen[saved.ContentID] = true
				result.items = append(result.items, teamReadableItem{item: item, sourceOwner: folder.Owner})
				continue
			}
			if saved.RouteKey != publishedReaderRoute {
				continue
			}
			sourceOwner := collectionReferenceOwner(folder.Owner, folder.referenceOwners, contentKey(saved.ContentID, saved.ContentVersion))
			source, ok := fixed[sourceOwner+"\x00"+contentKey(saved.ContentID, saved.ContentVersion)]
			if !ok || source.ContentID != saved.ContentID || source.ContentVersion != saved.ContentVersion || source.Type == "document" || source.BodyFormat == "document_v1" {
				continue
			}
			item := ProjectCollectionItem{
				Type: source.Type, Presentation: source.Presentation, RouteKey: source.RouteKey,
				ContentID: source.ContentID, ContentVersion: source.ContentVersion, Title: source.Title,
				PublishedAt: source.PublishedAt, Available: true, Copied: sourceOwner != folder.Owner,
			}
			if source.Cover != nil && teamNoteAsset(*source.Cover) {
				cover := *source.Cover
				cover.URL = teamNoteMediaPath(rootID, folder.ID, source.ContentID, source.ContentVersion, cover.ID)
				item.Cover = &cover
			}
			seen[saved.ContentID] = true
			result.items = append(result.items, teamReadableItem{item: item, sourceOwner: sourceOwner})
		}
		out[folder.ID] = result
	}
	return out, nil
}

// projectCollectionTeamSharingLatest returns the most recent explicit switch
// choice for one collection. The setter uses it to tell a repeated explicit
// off from the default false persisted by an ordinary save.
func (s *Service) projectCollectionTeamSharingLatest(r Repository, owner, id string) (bool, bool, error) {
	if indexed, ok := repositoryRoot(r).(interface {
		projectCollectionTeamSharingLatest(owner, id string) (bool, bool, error)
	}); ok {
		return indexed.projectCollectionTeamSharingLatest(owner, id)
	}
	rows, err := r.List("audit")
	if err != nil {
		return false, false, err
	}
	type latest struct {
		at       time.Time
		revision int
		id       string
		enabled  bool
	}
	var best latest
	found := false
	for _, row := range rows {
		if row.Owner != owner {
			continue
		}
		var event struct {
			Action string `json:"action"`
			Target string `json:"target"`
			Detail struct {
				Revision int   `json:"revision"`
				Enabled  *bool `json:"enabled"`
			} `json:"detail"`
		}
		if json.Unmarshal(row.Payload, &event) != nil {
			return false, false, ErrUnavailable
		}
		if event.Action != "set_project_collection_team_sharing" || event.Target != id || event.Detail.Enabled == nil {
			continue
		}
		if !found || row.At.After(best.at) {
			best = latest{at: row.At, revision: event.Detail.Revision, id: row.ID, enabled: *event.Detail.Enabled}
			found = true
			continue
		}
		if row.At.Equal(best.at) && (event.Detail.Revision > best.revision ||
			(event.Detail.Revision == best.revision && row.ID > best.id)) {
			best = latest{at: row.At, revision: event.Detail.Revision, id: row.ID, enabled: *event.Detail.Enabled}
		}
	}
	return best.enabled, found, nil
}

func (r *sqlRepo) projectCollectionTeamSharingLatest(owner, id string) (bool, bool, error) {
	const statement = `SELECT payload FROM tracking_records
	 WHERE tenant_id=? AND kind='audit' AND owner_id=?
	  AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.action'))='set_project_collection_team_sharing'
	  AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.target'))=?
	 ORDER BY occurred_at DESC,
	  CAST(JSON_UNQUOTE(JSON_EXTRACT(payload,'$.detail.revision')) AS SIGNED) DESC,
	  record_id DESC
	 LIMIT 1`
	var payload []byte
	err := r.tx.QueryRowContext(r.ctx, statement, r.tenant, owner, id).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if err = r.budget.consume(Record{Payload: payload}); err != nil {
		return false, false, err
	}
	var event struct {
		Detail struct {
			Enabled *bool `json:"enabled"`
		} `json:"detail"`
	}
	if json.Unmarshal(payload, &event) != nil || event.Detail.Enabled == nil {
		return false, false, ErrUnavailable
	}
	return *event.Detail.Enabled, true, nil
}

func (s *Service) teamResolveFixedSources(r Repository, targets map[string][]NativeReferenceTarget) (map[string]NativeReferenceTarget, error) {
	out := map[string]NativeReferenceTarget{}
	for owner, values := range targets {
		items, _, err := s.nativeReferenceSourcesWithMetadata(r, Scope{Owners: []string{owner}}, values, true)
		if err != nil {
			return nil, err
		}
		for key, item := range items {
			out[owner+"\x00"+key] = item
		}
	}
	return out, nil
}
