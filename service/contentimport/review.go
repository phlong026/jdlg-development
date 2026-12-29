package contentimport

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"
)

// ReviewJob reads an existing task on the caller's transaction. The ordinary
// public projection deliberately omits evidence required for reconciliation.
func (s *SQLStore) ReviewJob(ctx context.Context, tx *sql.Tx, id string, lock bool) (Job, bool, string, error) {
	if tx == nil || !storeIDPattern.MatchString(id) || len(id) > 64 {
		return Job{}, false, "", errInvalidRequest
	}
	q := jobSelect + " WHERE tenant_id=? AND import_id=?"
	if lock {
		q += " FOR UPDATE"
	}
	row, raw, err := scanStoredJob(tx.QueryRowContext(ctx, q, s.tenant, id))
	if err != nil {
		return Job{}, false, "", err
	}
	j := row.Job
	req, hash, err := s.validateRequest(Request{Tenant: j.Tenant, Actor: j.Actor, Owner: j.Owner, Key: j.Key, Platform: j.Platform, URL: j.URL, Rights: j.Rights, TargetMPAppID: j.TargetMPAppID})
	if err != nil || j.ID != id || req.URL != j.URL || hash != row.semanticsHash || !j.RequestSent || j.ContentID != "" ||
		j.CreatedAt.IsZero() || j.UpdatedAt.Before(j.CreatedAt) || j.LeaseUntil.After(time.Now()) ||
		row.decodeSnapshot(raw) != nil || row.Document == nil || row.Document.Source.Platform != j.Platform || validateDocument(*row.Document) != nil {
		return Job{}, false, "", ErrConflict
	}
	source := row.Document.Source
	if unverifiedGallery(j.Platform, source) {
		return Job{}, false, "", ErrConflict
	}
	// Only WeChat articles support cross-platform downloads, and articles
	// are outside this reconciliation. Never visit the upstream URL.
	for _, media := range source.Media {
		if _, err := allowedImportURL(j.Platform, media.URL, false); err != nil || media.DownloadPlatform != "" {
			return Job{}, false, "", ErrConflict
		}
	}
	sum := sha256.Sum256(raw)
	return row.Job, row.historyHidden, hex.EncodeToString(sum[:]), nil
}
