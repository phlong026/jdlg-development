package tracking

import (
	"context"
	"encoding/json"
	"errors"
)

const (
	ContentOriginWorkbench = "workbench"
	ContentOriginPlatform  = "platform"
)

// ContentRequiresLogin derives public access policy exclusively from a
// server-owned persisted origin. Account IDs, owners and client query strings
// are deliberately not used as provenance.
func ContentRequiresLogin(content Content) bool {
	return content.ContentOrigin == ContentOriginWorkbench
}

type publicMediaLoginReader interface {
	PublicMediaRequiresLogin(id, owner string) (bool, error)
}

type legacyWorkbenchContentReader interface {
	LegacyWorkbenchContent(id, owner string) (bool, error)
}

func contentRequiresLoginIn(r Repository, content Content) (bool, error) {
	if ContentRequiresLogin(content) {
		return true, nil
	}
	// A non-empty origin is an explicit modern decision. Only historical rows
	// with no origin consult the legacy audit fact.
	if content.ContentOrigin != "" {
		return false, nil
	}
	// Look for the indexed lookup under the bounded wrapper: read transactions
	// hand out a wrapped repository, and asserting on the wrapper always falls
	// through to reading every audit row.
	if indexed, ok := repositoryRoot(r).(legacyWorkbenchContentReader); ok {
		return indexed.LegacyWorkbenchContent(content.ID, content.Owner)
	}
	rows, err := r.List("audit")
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.Owner != content.Owner {
			continue
		}
		var fact struct {
			Action string `json:"action"`
			Target string `json:"target"`
		}
		if json.Unmarshal(row.Payload, &fact) != nil {
			return false, ErrUnavailable
		}
		if fact.Action == "save_content" && fact.Target == content.ID {
			return true, nil
		}
	}
	return false, nil
}

const legacyWorkbenchContentSQL = `SELECT EXISTS (
 SELECT 1 FROM tracking_records a
 WHERE a.tenant_id=? AND a.kind='audit' AND a.owner_id=?
  AND JSON_UNQUOTE(JSON_EXTRACT(a.payload,'$.action'))='save_content'
  AND JSON_UNQUOTE(JSON_EXTRACT(a.payload,'$.target'))=?
)`

func (r *sqlRepo) LegacyWorkbenchContent(id, owner string) (bool, error) {
	if r.budget.err != nil {
		return false, r.budget.err
	}
	var exists bool
	err := r.tx.QueryRowContext(r.ctx, legacyWorkbenchContentSQL, r.tenant, owner, id).Scan(&exists)
	if err != nil {
		return false, err
	}
	if err = r.budget.consume(Record{Payload: []byte("false")}); err != nil {
		return false, err
	}
	return exists, nil
}

// PublicMediaRequiresLogin applies the same provenance policy to a bare media
// URL, where the caller has no content/version parameters. The media access
// check remains separate; this method only returns the additional identity bit.
func (s *Service) PublicMediaRequiresLogin(ctx context.Context, id string) (bool, error) {
	var required bool
	if !s.Config.ContentEnabled {
		return false, fail(404, "媒体不可访问")
	}
	err := s.readTransaction(ctx, func(r Repository) error {
		media, err := r.Get("media", id)
		if err != nil {
			return fail(404, "媒体不可访问")
		}
		if indexed, ok := repositoryRoot(r).(publicMediaLoginReader); ok {
			required, err = indexed.PublicMediaRequiresLogin(id, media.Owner)
			return err
		}
		required, err = publicMediaLoginFromRecords(r, id, media.Owner)
		return err
	})
	return required, err
}

func publicMediaLoginFromRecords(r Repository, id, owner string) (bool, error) {
	versions, err := r.List("version")
	if err != nil {
		return false, err
	}
	protected := false
	for _, row := range versions {
		if row.Owner != owner {
			continue
		}
		var version Content
		if json.Unmarshal(row.Payload, &version) != nil {
			return false, ErrUnavailable
		}
		if version.Owner != owner || version.Status != "published" || version.Type == "document" {
			continue
		}
		references := version.Cover != nil && version.Cover.ID == id
		for _, asset := range version.Media {
			references = references || asset.ID == id
		}
		if !references {
			continue
		}
		current, err := r.Get("content", version.ID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		var master Content
		if json.Unmarshal(current.Payload, &master) != nil {
			return false, ErrUnavailable
		}
		if current.Owner != owner || master.Owner != owner || master.ID != version.ID || master.Status == "revoked" {
			continue
		}
		if _, err = r.Get("content_revoked", version.ID); err == nil {
			continue
		} else if !errors.Is(err, ErrNotFound) {
			return false, err
		}
		masterRequired, err := contentRequiresLoginIn(r, master)
		if err != nil {
			return false, err
		}
		if !masterRequired && !ContentRequiresLogin(version) {
			// A shared byte remains public while any active publication by the
			// same owner is itself public. A workbench copy must not retroactively
			// change the platform publication's media contract.
			return false, nil
		}
		protected = true
	}
	return protected, nil
}

// Visit the owner's versions before looking up each current master by key.
// Keep the binary comparison because the indexed equality can fold case.
const publicMediaRequiresLoginSQL = `SELECT COALESCE(MIN(CASE WHEN
  JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.content_origin'))='workbench'
  OR JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.content_origin'))='workbench'
  OR (COALESCE(JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.content_origin')),'')=''
   AND EXISTS (SELECT 1 FROM tracking_records a
    WHERE a.tenant_id=m.tenant_id AND a.kind='audit' AND a.owner_id=m.owner_id
     AND JSON_UNQUOTE(JSON_EXTRACT(a.payload,'$.action'))='save_content'
     AND BINARY JSON_UNQUOTE(JSON_EXTRACT(a.payload,'$.target'))=BINARY m.record_id))
 THEN 1 ELSE 0 END),0)
 FROM tracking_records v
 STRAIGHT_JOIN tracking_records m ON m.tenant_id=v.tenant_id AND m.kind='content'
  AND m.record_id=JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.content_id'))
  AND BINARY m.record_id=BINARY JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.content_id'))
  AND m.owner_id=v.owner_id
 WHERE v.tenant_id=? AND v.kind='version' AND v.owner_id=?
  AND BINARY JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.owner_id'))=BINARY v.owner_id
  AND BINARY JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.owner_id'))=BINARY m.owner_id
  AND BINARY JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.content_id'))=BINARY m.record_id
  AND JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.status'))='published'
  AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.type')),'')<>'document'
  AND JSON_UNQUOTE(JSON_EXTRACT(m.payload,'$.status'))<>'revoked'
  AND (JSON_CONTAINS(JSON_EXTRACT(v.payload,'$.media'), ?, '$')
	 OR BINARY JSON_UNQUOTE(JSON_EXTRACT(v.payload,'$.cover.media_id'))=BINARY ?)
  AND NOT EXISTS (SELECT 1 FROM tracking_records revoked
   WHERE revoked.tenant_id=v.tenant_id AND revoked.kind='content_revoked'
    AND revoked.record_id=m.record_id)
`

func (r *sqlRepo) PublicMediaRequiresLogin(id, owner string) (bool, error) {
	if r.budget.err != nil {
		return false, r.budget.err
	}
	var required bool
	err := r.tx.QueryRowContext(r.ctx, publicMediaRequiresLoginSQL, r.tenant, owner, string(marshal(map[string]string{"media_id": id})), id).Scan(&required)
	if err != nil {
		return false, err
	}
	if err = r.budget.consume(Record{Payload: []byte("false")}); err != nil {
		return false, err
	}
	return required, nil
}
