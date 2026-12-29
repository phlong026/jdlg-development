package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

const importResultKind = "content_import_result"

// ImportedDraftResultKey identifies the actor-scoped receipt within one tenant.
func ImportedDraftResultKey(actor int64, importID string) string {
	return hash("content-import:" + strconv.FormatInt(actor, 10) + ":" + importID)
}

// ImportedDraftSignature reconstructs the original receipt without reading or
// rewriting a potentially edited content record.
func (s *Service) ImportedDraftSignature(scope Scope, in Draft, provenance map[string]string) (string, error) {
	_, signature, err := s.importedDraftInput(scope, in, provenance)
	return signature, err
}

func (s *Service) importedDraftInput(scope Scope, in Draft, provenance map[string]string) (Draft, string, error) {
	in.ContentOrigin = ContentOriginWorkbench
	// Only the verified import path may save a complete social draft while the
	// source provides no title. Editors can open it and supply their own title.
	allowUntitledImport := provenance["platform"] == "douyin" && in.BodyFormat == "article_v2"
	normalized, err := s.validateDraftFields(scope, in, allowUntitledImport)
	if err != nil {
		return Draft{}, "", err
	}
	return normalized, hash(string(marshal(normalized)) + ":" + string(marshal(provenance))), nil
}

// SaveImportedDraft makes task completion replayable after a worker restart.
// It shares the normal content/media authorization and never publishes.
func (s *Service) SaveImportedDraft(ctx context.Context, scope Scope, importID string, in Draft, provenance map[string]string) (Content, error) {
	var out Content
	if !validID(importID) {
		return out, fail(400, "导入任务标识无效")
	}
	normalized, signature, err := s.importedDraftInput(scope, in, provenance)
	if err != nil {
		return out, err
	}
	key := ImportedDraftResultKey(scope.Actor, importID)
	readExisting := func(r Repository, old map[string]string) (Content, error) {
		if old["signature"] != signature {
			return Content{}, fail(409, "导入任务输入已经变化")
		}
		content, e := decode[Content](r, "content", old["content_id"])
		if e != nil {
			return Content{}, e
		}
		if content.ID == "" || content.ID != old["content_id"] || content.Owner != normalized.Owner || !scope.Allows(content.Owner) {
			return Content{}, fail(404, "素材不可访问")
		}
		if content.Status == "deleted" {
			return Content{}, fail(409, "导入草稿已删除，请新建导入任务")
		}
		return content, nil
	}
	err = s.transaction(ctx, func(r Repository) error {
		old, e := decode[map[string]string](r, importResultKind, key)
		if e == nil {
			out, e = readExisting(r, old)
			return e
		}
		if !errors.Is(e, ErrNotFound) {
			return e
		}
		saved, e := s.saveContentIn(r, scope, "", normalized, s.Now())
		if e != nil {
			return e
		}
		row := record(importResultKind, key, saved.Owner, s.Now(), map[string]string{"content_id": saved.ID, "signature": signature, "result_title": saved.Title})
		row.Content = saved.ID
		if e = r.Insert(row); e != nil {
			return e
		}
		metadata := map[string]any{"import_id": importID, "created_by": scope.Actor, "source": provenance}
		row = record("import_provenance", saved.ID, saved.Owner, s.Now(), metadata)
		row.Content = saved.ID
		if e = r.Insert(row); e != nil {
			return e
		}
		out = saved
		return nil
	})
	// Only a transaction that reached its final return has a candidate ID.
	// On lost COMMIT acknowledgement verify the durable actor-bound record, the
	// same input signature, original ownership and the live draft in one snapshot.
	if err != nil && out.ID != "" {
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var persisted Content
		readErr := s.readTransaction(check, func(r Repository) error {
			old, readErr := decode[map[string]string](r, importResultKind, key)
			if readErr != nil {
				return readErr
			}
			persisted, readErr = readExisting(r, old)
			return readErr
		})
		if readErr == nil && persisted.ID == out.ID {
			return persisted, nil
		}
		return Content{}, err
	}
	return out, err
}

type ImportedDraftRef struct {
	ImportID, ContentID, Owner string
}

// ImportedDraftTitles returns only titles for the current actor's import list.
// Legacy results lack a title snapshot, so read their stored drafts in one batch.
// An existing key with an empty value records an explicitly untitled source.
func (s *Service) ImportedDraftTitles(ctx context.Context, scope Scope, refs []ImportedDraftRef) (map[string]string, error) {
	if err := s.authorized(scope); err != nil {
		return nil, err
	}
	if !scope.Manage || len(refs) > 50 {
		return nil, fail(403, "无导入结果访问权限")
	}
	keys := make([]string, 0, len(refs))
	byKey := make(map[string]ImportedDraftRef, len(refs))
	for _, ref := range refs {
		if !validID(ref.ImportID) || !validID(ref.ContentID) || !scope.Allows(ref.Owner) {
			continue
		}
		key := ImportedDraftResultKey(scope.Actor, ref.ImportID)
		keys = append(keys, key)
		byKey[key] = ref
	}
	titles := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return titles, nil
	}
	err := s.readTransaction(ctx, func(r Repository) error {
		rows, err := scopedRecords(r, importResultKind, RecordQuery{IDs: keys, Owners: scope.Owners})
		if err != nil {
			return err
		}
		for _, row := range rows {
			var result map[string]string
			ref := byKey[row.ID]
			if err := json.Unmarshal(row.Payload, &result); err != nil {
				return err
			}
			if title, exists := result["result_title"]; exists && ref.ContentID == result["content_id"] && ref.Owner == row.Owner {
				titles[ref.ImportID] = title
			}
		}

		ids := make([]string, 0, len(keys))
		for _, ref := range byKey {
			if _, exists := titles[ref.ImportID]; !exists {
				ids = append(ids, ref.ContentID)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		rows, err = scopedRecords(r, "content", RecordQuery{IDs: ids, Owners: scope.Owners, CollectionSourceMetadata: true})
		if err != nil {
			return err
		}
		legacy := make(map[string]Content, len(rows))
		for _, row := range rows {
			var content Content
			if err := json.Unmarshal(row.Payload, &content); err != nil {
				return err
			}
			if content.Status != "deleted" && content.Owner == row.Owner {
				legacy[row.ID] = content
			}
		}
		for _, ref := range byKey {
			if _, exists := titles[ref.ImportID]; exists {
				continue
			}
			if content := legacy[ref.ContentID]; content.Owner == ref.Owner && strings.TrimSpace(content.Title) != "" {
				titles[ref.ImportID] = content.Title
			}
		}
		return nil
	})
	return titles, err
}
