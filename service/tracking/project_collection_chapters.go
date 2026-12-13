package tracking

import (
	"encoding/json"
	"fmt"
)

const (
	projectCollectionChapterLayout = "chapters"
	// Older servers only accept a snapshot in status "published". Gate book
	// snapshots during rollback so old readers cannot skip chapter revocation.
	projectCollectionChapterVersionStatus = "published_chapters"
)

// Chapter positions refer to the same fixed item array used by single-work
// links, media requests and share attribution.
type ProjectCollectionChapter struct {
	Title string `json:"title"`
	Start int    `json:"start"`
	Count int    `json:"count"`
}

type projectCollectionChapterSource struct {
	ID                    string `json:"collection_id"`
	ParentID              string `json:"parent_id,omitempty"`
	Revision              int    `json:"revision"`
	RevokedThroughVersion int    `json:"revoked_through_version,omitempty"`
}

type projectCollectionBook struct {
	Collection ProjectCollection
	Chapters   []ProjectCollectionChapter
	Sources    []projectCollectionChapterSource
	Excluded   int
}

func (book projectCollectionBook) fingerprint() string {
	// Bind the exact ordered preview and the chapter revisions. Rebuilding it
	// in the publication transaction rechecks both folder and work access.
	return hash(string(marshal(struct {
		Chapters   []ProjectCollectionChapter
		Sources    []projectCollectionChapterSource
		Items      []ProjectCollectionItem
		References map[string]string
		Excluded   int
	}{book.Chapters, book.Sources, book.Collection.Items, book.Collection.referenceOwners, book.Excluded})))
}

func (s *Service) projectCollectionChapterBook(r Repository, scope Scope, root ProjectCollection, ids []string) (projectCollectionBook, error) {
	var book projectCollectionBook
	if len(ids) == 0 || len(ids) > MaxProjectCollectionItems {
		return book, fail(400, "请选择要发布的子合集")
	}
	chosen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validID(id) || id == root.ID || chosen[id] {
			return book, fail(400, "章节选择无效")
		}
		chosen[id] = true
	}
	tree, err := projectCollectionDescendants(r, scope, []string{root.ID})
	if err != nil {
		return book, err
	}
	indexes := make([]projectCollectionIndex, 0, len(ids))
	for _, child := range descendantFolderIndexes(root, tree) {
		if chosen[child.ID] && child.Status != "revoked" {
			indexes = append(indexes, child)
		}
	}
	if len(indexes) != len(ids) {
		return book, fail(404, "所选章节不可访问，请重新选择")
	}
	folders, err := projectCollectionFolders(r, scope, root.Owner, indexes)
	if err != nil {
		return book, err
	}
	byID := make(map[string]ProjectCollection, len(folders))
	for _, folder := range folders {
		byID[folder.ID] = folder
	}
	positions := []string{}
	unique := []ProjectCollectionItem{}
	expectedOwners := make(map[string]string)
	for _, id := range ids {
		folder, ok := byID[id]
		if !ok || folder.Status == "revoked" {
			return book, fail(404, "所选章节不可访问，请重新选择")
		}
		start := len(positions)
		for _, item := range folder.Items {
			if item.ContentVersion == 0 || item.Type == "document" {
				book.Excluded++
				continue
			}
			key := contentKey(item.ContentID, item.ContentVersion)
			owner := collectionReferenceOwner(root.Owner, folder.referenceOwners, key)
			if known, exists := expectedOwners[key]; exists && known != owner {
				return book, fail(409, "章节作品归属已变更，请重新选择")
			} else if !exists {
				expectedOwners[key] = owner
				unique = append(unique, item)
			}
			positions = append(positions, key)
			if len(positions) > MaxProjectCollectionItems {
				return book, fail(400, fmt.Sprintf("整册最多发布 %d 项作品，请减少章节", MaxProjectCollectionItems))
			}
		}
		if len(positions) == start {
			return book, fail(400, fmt.Sprintf("「%s」暂无可公开作品，请重新选择", folder.Title))
		}
		book.Chapters = append(book.Chapters, ProjectCollectionChapter{Title: folder.Title, Start: start, Count: len(positions) - start})
		// Only a relationship between two selected chapters belongs to this
		// snapshot. Never recover an unpublished parent from the live directory.
		source := projectCollectionChapterSource{ID: id, Revision: folder.Revision, RevokedThroughVersion: folder.RevokedThroughVersion}
		if chosen[folder.ParentID] {
			source.ParentID = folder.ParentID
		}
		book.Sources = append(book.Sources, source)
	}
	// Resolve unique fixed works in a batch, then expand them back to their
	// real chapter positions. A work can appear in multiple chapters.
	for key, owner := range expectedOwners {
		if owner == root.Owner {
			delete(expectedOwners, key)
		}
	}
	root.Items, root.referenceOwners = unique, expectedOwners
	root.Cover, root.CoverItemIndex = nil, nil
	public, err := s.projectCollectionForPublication(r, scope, root)
	if err != nil {
		return book, err
	}
	byKey := make(map[string]ProjectCollectionItem, len(public.Items))
	for _, item := range public.Items {
		byKey[contentKey(item.ContentID, item.ContentVersion)] = item
	}
	public.Items = make([]ProjectCollectionItem, 0, len(positions))
	for _, key := range positions {
		public.Items = append(public.Items, byKey[key])
	}
	book.Collection = public
	return book, nil
}

func hideWithdrawnProjectCollectionChapters(r Repository, book *publishedProjectCollectionStored, actor int64) error {
	if book.Layout != projectCollectionChapterLayout {
		return nil
	}
	if len(book.Chapters) == 0 || len(book.Chapters) != len(book.ChapterSources) {
		return ErrUnavailable
	}
	ids := make([]string, 0, len(book.ChapterSources))
	next := 0
	for index, section := range book.Chapters {
		source := book.ChapterSources[index]
		if !validID(source.ID) || source.ID == book.ID || section.Start != next || section.Count <= 0 || section.Count > len(book.Items)-next {
			return ErrUnavailable
		}
		ids = append(ids, source.ID)
		next += section.Count
	}
	if next != len(book.Items) {
		return ErrUnavailable
	}
	rows, err := scopedRecords(r, projectCollectionKind, RecordQuery{
		Owners: []string{book.Owner}, IDs: ids, VisitorKeys: []string{projectCollectionActorKey(actor)},
		ExactVisitors: true, CollectionSourceMetadata: true,
	})
	if err != nil {
		return err
	}
	folders := make(map[string]projectCollectionIndex, len(rows))
	for _, row := range rows {
		var folder projectCollectionIndex
		if json.Unmarshal(row.Payload, &folder) != nil || folder.Marker != 1 || folder.ID != row.ID ||
			folder.Owner != book.Owner || folder.CreatorActor != actor {
			return ErrUnavailable
		}
		folders[folder.ID] = folder
	}
	kept := make([]ProjectCollectionChapter, 0, len(book.Chapters))
	keptSources := make([]projectCollectionChapterSource, 0, len(book.Chapters))
	for index, section := range book.Chapters {
		source := book.ChapterSources[index]
		folder, ok := folders[source.ID]
		if !ok || (folder.Status != "draft" && folder.Status != "published") ||
			folder.RevokedThroughVersion > source.RevokedThroughVersion {
			for position := section.Start; position < section.Start+section.Count; position++ {
				book.Items[position] = ProjectCollectionItem{}
			}
			continue
		}
		kept = append(kept, section)
		keptSources = append(keptSources, source)
	}
	book.Chapters, book.ChapterSources = kept, keptSources
	return nil
}
