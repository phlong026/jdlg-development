package tracking

import "encoding/json"

// Readable counts describe current sources, not saved references. They are
// computed on management reads and never persisted (see projectCollectionRecord).
type projectCollectionReadableCount struct {
	direct int
	total  int
}

type projectCollectionBatchResult struct {
	collection ProjectCollection
	count      projectCollectionReadableCount
}

func readableCountPointer(count int) *int { return &count }

func applyProjectCollectionReadableCount(collection *ProjectCollection, count projectCollectionReadableCount) {
	collection.DirectReadableCount = readableCountPointer(count.direct)
	collection.ReadableCount = readableCountPointer(count.total)
}

// projectCollectionBatch resolves a page of management collections in one pass:
// descendants and folder rows per creator, then fixed sources per source owner
// and live version-zero notes per owner. It returns current availability for
// every listed folder plus direct/subtree readable counts, so the list never
// asks per item and never reports a deleted source as readable.
func (s *Service) projectCollectionBatch(r Repository, roots []ProjectCollection) (map[string]projectCollectionBatchResult, error) {
	out := make(map[string]projectCollectionBatchResult, len(roots))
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
	folderByID := make(map[string]ProjectCollection, len(roots))
	children := map[string][]ProjectCollection{}
	for _, root := range roots {
		folderByID[root.ID] = root
	}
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
		indexRoot := make(map[string]string)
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
			// A revoked/deleted subdirectory is not part of a readable subtree.
			if rootID == "" || (folder.Status != "draft" && folder.Status != "published") {
				continue
			}
			canonical, exists := folderByID[folder.ID]
			if !exists {
				canonical = folder
				folderByID[folder.ID] = folder
			}
			children[folder.ParentID] = append(children[folder.ParentID], canonical)
		}
	}
	foldersByRoot := make(map[string][]ProjectCollection, len(roots))
	unique := make(map[string]ProjectCollection, len(folderByID))
	for _, root := range roots {
		walked := teamTraversal(root.ID, folderByID, children)
		foldersByRoot[root.ID] = walked
		for _, folder := range walked {
			unique[folder.ID] = folder
		}
	}
	allFolders := make([]ProjectCollection, 0, len(unique))
	for _, folder := range unique {
		allFolders = append(allFolders, folder)
	}
	items, readable, err := s.projectCollectionBatchItems(r, allFolders)
	if err != nil {
		return nil, err
	}
	for _, root := range roots {
		collection := root
		collection.Items = items[root.ID]
		if collection.Items == nil {
			collection.Items = []ProjectCollectionItem{}
		}
		collection.Cover = projectCollectionSavedCover(collection.Items, collection.CoverItemIndex, collection.Cover)
		direct := len(readable[root.ID])
		seen := map[string]bool{}
		for _, folder := range foldersByRoot[root.ID] {
			for id := range readable[folder.ID] {
				seen[id] = true
			}
		}
		out[root.ID] = projectCollectionBatchResult{
			collection: collection,
			count:      projectCollectionReadableCount{direct: direct, total: len(seen)},
		}
	}
	return out, nil
}

// projectCollectionBatchItems resolves every stored item once. Fixed sources
// are grouped by their reference owner and version-zero notes by folder owner,
// so the batch performs a bounded number of reads rather than one per item.
func (s *Service) projectCollectionBatchItems(r Repository, folders []ProjectCollection) (map[string][]ProjectCollectionItem, map[string]map[string]bool, error) {
	privateByOwner := map[string][]string{}
	seenPrivate := map[string]map[string]bool{}
	fixedTargets := map[string][]NativeReferenceTarget{}
	seenFixed := map[string]bool{}
	for _, folder := range folders {
		for _, saved := range folder.Items {
			if saved.ContentVersion == 0 {
				if !validID(saved.ContentID) {
					continue
				}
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
			if saved.ContentVersion < 0 || !validID(saved.ContentID) {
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
			return nil, nil, err
		}
		for _, row := range rows {
			var note Content
			if json.Unmarshal(row.Payload, &note) != nil || note.ID != row.ID || note.Owner != row.Owner {
				return nil, nil, ErrUnavailable
			}
			private[owner+"\x00"+note.ID] = note
		}
	}
	fixed, err := s.teamResolveFixedSources(r, fixedTargets)
	if err != nil {
		return nil, nil, err
	}
	items := make(map[string][]ProjectCollectionItem, len(folders))
	readable := make(map[string]map[string]bool, len(folders))
	for _, folder := range folders {
		list := make([]ProjectCollectionItem, 0, len(folder.Items))
		ids := map[string]bool{}
		for _, saved := range folder.Items {
			if saved.ContentVersion == 0 {
				note, ok := private[folder.Owner+"\x00"+saved.ContentID]
				if ok && note.CreatorID == folder.CreatorActor && note.Owner == folder.Owner && !note.ReadOnly &&
					(note.Status == "draft" || note.Status == "published") {
					presentation := note.Presentation
					if presentation == "" {
						presentation = ContentPresentation(note)
					}
					list = append(list, ProjectCollectionItem{
						Type: note.Type, Presentation: presentation, RouteKey: note.Route,
						ContentID: note.ID, Title: note.Title, Cover: note.Cover, Available: true,
					})
					if note.Type != "document" && note.BodyFormat != "document_v1" {
						ids[note.ID] = true
					}
					continue
				}
				title := "笔记已不可用"
				if saved.Type == "document" {
					title = "文档已不可用"
				}
				list = append(list, ProjectCollectionItem{ContentID: saved.ContentID, Type: saved.Type, Title: title})
				continue
			}
			sourceOwner := collectionReferenceOwner(folder.Owner, folder.referenceOwners, contentKey(saved.ContentID, saved.ContentVersion))
			source, ok := fixed[sourceOwner+"\x00"+contentKey(saved.ContentID, saved.ContentVersion)]
			if !ok || source.ContentID != saved.ContentID || source.ContentVersion != saved.ContentVersion {
				saved.Available, saved.Cover = false, nil
				list = append(list, saved)
				continue
			}
			list = append(list, ProjectCollectionItem{
				Type: source.Type, Presentation: source.Presentation, RouteKey: source.RouteKey,
				ContentID: source.ContentID, ContentVersion: source.ContentVersion, Title: source.Title,
				Cover: source.Cover, PublishedAt: source.PublishedAt, Available: true, Copied: sourceOwner != folder.Owner,
			})
			if source.Type != "document" && source.BodyFormat != "document_v1" {
				ids[source.ContentID] = true
			}
		}
		items[folder.ID] = list
		readable[folder.ID] = ids
	}
	return items, readable, nil
}
