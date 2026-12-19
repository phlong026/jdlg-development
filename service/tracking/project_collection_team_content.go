package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Read the live ancestor chain. A bookmark to a moved folder must stop working
// immediately, even when both roots belong to the same designer.
func (s *Service) teamContentFolder(ctx context.Context, r Repository, scope Scope, rootID, folderID string) (ProjectCollection, int64, error) {
	root, author, err := s.teamProjectCollectionForReader(ctx, r, scope, rootID)
	if err != nil || root.ID == folderID {
		return root, root.teamOrganizationID, err
	}
	var leaf ProjectCollection
	for depth := 1; depth < maxProjectCollectionDepth && folderID != ""; depth++ {
		folder, err := projectCollectionOwned(r, author, folderID)
		if err != nil {
			return ProjectCollection{}, 0, err
		}
		if folder.Owner != root.Owner || (folder.Status != "published" && folder.Status != "draft") {
			break
		}
		if depth == 1 {
			leaf = folder
		}
		if folder.ParentID == root.ID {
			return leaf, root.teamOrganizationID, nil
		}
		folderID = folder.ParentID
	}
	return ProjectCollection{}, 0, fail(404, "团队合集目录不可访问")
}

// A zero-version item points to a private workbench note added by its own
// creator. Fixed references must still resolve to their published snapshot.
func (s *Service) teamNoteSource(r Repository, folder ProjectCollection, item ProjectCollectionItem) (Content, bool, error) {
	var note Content
	if item.ContentVersion == 0 {
		row, err := r.Get("content", item.ContentID)
		if errors.Is(err, ErrNotFound) {
			return note, false, nil
		}
		if err != nil {
			return note, false, err
		}
		if err = json.Unmarshal(row.Payload, &note); err != nil {
			return Content{}, false, err
		}
		if row.Owner != folder.Owner || note.Owner != folder.Owner || note.ID != item.ContentID || note.CreatorID != folder.CreatorActor || (note.Status != "draft" && note.Status != "published") {
			return Content{}, false, nil
		}
	} else {
		if item.RouteKey != publishedReaderRoute || item.ContentVersion < 1 {
			return note, false, nil
		}
		master, snapshot, err := s.availablePublishedContent(r, item.ContentID, item.ContentVersion)
		if err != nil {
			var response *Error
			if errors.As(err, &response) && (response.Status == 404 || response.Status == 410) {
				return note, false, nil
			}
			return note, false, err
		}
		owner := collectionReferenceOwner(folder.Owner, folder.referenceOwners, contentKey(item.ContentID, item.ContentVersion))
		if master.ID != item.ContentID || master.Owner != owner || master.ReadOnly || master.Status == "deleted" || snapshot.Owner != owner || snapshot.ID != item.ContentID || snapshot.Version != item.ContentVersion {
			return note, false, nil
		}
		note = snapshot
	}
	return note, !note.ReadOnly && note.Type != "document" && note.BodyFormat != "document_v1", nil
}

func (s *Service) teamNoteInFolder(ctx context.Context, r Repository, scope Scope, rootID, folderID, contentID string, version int) (Content, int64, error) {
	if !validID(contentID) || version < 0 {
		return Content{}, 0, fail(404, "团队笔记不可访问")
	}
	folder, organization, err := s.teamContentFolder(ctx, r, scope, rootID, folderID)
	if err != nil {
		return Content{}, 0, err
	}
	// The directory exposes the first readable version of each ID in saved order.
	for _, item := range folder.Items {
		if item.ContentID != contentID {
			continue
		}
		note, readable, err := s.teamNoteSource(r, folder, item)
		if err != nil {
			return Content{}, 0, err
		}
		if readable {
			if item.ContentVersion == version {
				return note, organization, nil
			}
			break
		}
	}
	return Content{}, 0, fail(404, "团队笔记不可访问")
}

func teamNoteMediaPath(rootID, folderID, contentID string, version int, mediaID string) string {
	return fmt.Sprintf("/api/v1/miniprogram/workbench/project-collections/%s/team/folders/%s/items/%s/versions/%d/media/%s", rootID, folderID, contentID, version, mediaID)
}

func teamNoteAsset(asset Asset) bool {
	return validID(asset.ID) && (asset.Kind == "image" || asset.Kind == "video") && asset.URL == "/api/v1/miniprogram/tracking/media/"+asset.ID
}

func (s *Service) TeamProjectCollectionItemContent(ctx context.Context, scope Scope, rootID, folderID, contentID string, version int) (Content, error) {
	var out Content
	err := s.readTransaction(ctx, func(r Repository) error {
		note, _, err := s.teamNoteInFolder(ctx, r, scope, rootID, folderID, contentID, version)
		if err != nil {
			return err
		}
		out = Content{ID: note.ID, CreatorID: note.CreatorID, Version: version, Title: note.Title, Type: note.Type, Presentation: ContentPresentation(note), Body: note.Body, BodyFormat: note.BodyFormat, PublishedAt: note.PublishedAt, RequiresLogin: true, Media: []Asset{}}
		rewrite := func(a Asset) Asset {
			a.URL = teamNoteMediaPath(rootID, folderID, contentID, version, a.ID)
			return a
		}
		if note.Cover != nil && teamNoteAsset(*note.Cover) {
			cover := rewrite(*note.Cover)
			out.Cover = &cover
		}
		for _, a := range note.Media {
			if teamNoteAsset(a) {
				out.Media = append(out.Media, rewrite(a))
			}
		}
		return nil
	})
	return out, err
}

// TeamProjectCollectionItemCoverSource provides server-only inputs for thumbnail
// rendering. The original asset paths must not be sent to the reader.
func (s *Service) TeamProjectCollectionItemCoverSource(ctx context.Context, scope Scope, rootID, folderID, contentID string, version int) (Content, error) {
	var out Content
	err := s.readTransaction(ctx, func(r Repository) error {
		note, _, err := s.teamNoteInFolder(ctx, r, scope, rootID, folderID, contentID, version)
		if err != nil {
			return err
		}
		out = Content{ID: note.ID, Version: version, Revision: note.Revision, Owner: note.Owner}
		ids := make([]string, 0, len(note.Media)+1)
		if note.Cover != nil && teamNoteAsset(*note.Cover) {
			ids = append(ids, note.Cover.ID)
		}
		for _, asset := range note.Media {
			if teamNoteAsset(asset) {
				ids = append(ids, asset.ID)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		rows, err := scopedRecords(r, "media", RecordQuery{Owners: []string{note.Owner}, IDs: ids})
		if err != nil {
			return err
		}
		stored := make(map[string]Asset, len(rows))
		for _, row := range rows {
			var asset Asset
			if err := json.Unmarshal(row.Payload, &asset); err != nil {
				return err
			}
			if row.Owner == note.Owner {
				stored[row.ID] = asset
			}
		}
		if note.Cover != nil && teamNoteAsset(*note.Cover) && stored[note.Cover.ID] == *note.Cover {
			out.Cover = note.Cover
		}
		for _, asset := range note.Media {
			if teamNoteAsset(asset) && stored[asset.ID] == asset {
				out.Media = append(out.Media, asset)
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) TeamProjectCollectionItemMedia(ctx context.Context, scope Scope, rootID, folderID, contentID string, version int, mediaID string) (Asset, error) {
	var out Asset
	if !validID(mediaID) {
		return out, fail(404, "团队笔记媒体不可访问")
	}
	err := s.readTransaction(ctx, func(r Repository) error {
		note, _, err := s.teamNoteInFolder(ctx, r, scope, rootID, folderID, contentID, version)
		if err != nil {
			return err
		}
		assets := note.Media
		if note.Cover != nil && note.Cover.ID == mediaID {
			assets = []Asset{*note.Cover}
		}
		for _, a := range assets {
			if a.ID != mediaID || !teamNoteAsset(a) {
				continue
			}
			row, err := r.Get("media", mediaID)
			if errors.Is(err, ErrNotFound) {
				break
			}
			if err != nil {
				return err
			}
			var stored Asset
			if err := json.Unmarshal(row.Payload, &stored); err != nil {
				return err
			}
			if row.Owner != note.Owner || a != stored {
				break
			}
			// Never hand the generic private storage path back through the team
			// boundary; the route streams the bytes by ID.
			stored.URL = teamNoteMediaPath(rootID, folderID, contentID, version, mediaID)
			out = stored
			return nil
		}
		return fail(404, "团队笔记媒体不可访问")
	})
	return out, err
}
