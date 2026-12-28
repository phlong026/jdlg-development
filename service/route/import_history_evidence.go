package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"time"

	"service/contentimport"
	"service/tracking"
)

// Record keys in old installations can use a case-insensitive collation.
// Check the returned bytes as well as the indexed predicate.
type importEvidence struct {
	tx     *sql.Tx
	job    contentimport.Job
	hashes []string
}

func (e *importEvidence) read(ctx context.Context, kind, key, linked string, out any) error {
	var tenant, k, id, owner, content string
	var payload []byte
	var occurred time.Time
	err := e.tx.QueryRowContext(ctx, `SELECT tenant_id,kind,record_id,owner_id,content_id,occurred_at,payload
 FROM tracking_records WHERE tenant_id=? AND kind=? AND record_id=?`, e.job.Tenant, kind, key).Scan(&tenant, &k, &id, &owner, &content, &occurred, &payload)
	if err != nil {
		return err
	}
	if tenant != e.job.Tenant || k != kind || id != key || owner != e.job.Owner ||
		(content != linked && !(kind == "content" && content == "")) || json.Unmarshal(payload, out) != nil {
		return errReview
	}
	e.hashes = append(e.hashes, reviewHash(k, id, owner, content, occurred, payload))
	return nil
}

func (r ImportReconciliation) verifyHistory(ctx context.Context, tx *sql.Tx, j contentimport.Job, scope tracking.Scope, docHash string) (string, error) {
	e := importEvidence{tx: tx, job: j}
	var receipt struct {
		ID        string `json:"content_id"`
		Signature string `json:"signature"`
	}
	key := tracking.ImportedDraftResultKey(j.Actor, j.ID)
	if err := e.read(ctx, "content_import_result", key, r.ContentID, &receipt); err != nil {
		return "", err
	}
	if receipt.ID != r.ContentID || !reviewDigest(receipt.Signature) {
		return "", errReview
	}
	var src struct {
		ID     string            `json:"import_id"`
		Actor  int64             `json:"created_by"`
		Source map[string]string `json:"source"`
	}
	if err := e.read(ctx, "import_provenance", r.ContentID, r.ContentID, &src); err != nil {
		return "", err
	}
	doc := *j.Document
	if src.Actor != r.Actor || src.ID != r.ID || !maps.Equal(src.Source, importProvenance(doc)) {
		return "", errReview
	}
	var c tracking.Content
	if err := e.read(ctx, "content", r.ContentID, r.ContentID, &c); err != nil {
		return "", err
	}
	if c.ID != r.ContentID || c.Owner != r.Owner || c.CreatorID != r.Actor || c.Status != r.ContentStatus || c.Revision != r.Revision || c.Version != *r.Version {
		return "", errReview
	}
	switch c.Status {
	case "published":
		if c.Version < 1 {
			return "", errReview
		}
	case "draft", "deleted":
	default:
		return "", errReview
	}
	// Check the reverse direction, including duplicate links hidden behind a
	// different receipt key. SERIALIZABLE also guards against concurrent inserts.
	var receipts, sources int
	err := tx.QueryRowContext(ctx, `SELECT
 (SELECT COUNT(*) FROM tracking_records WHERE tenant_id=? AND kind='content_import_result' AND (content_id=? OR payload->>'$.content_id'=?)),
 (SELECT COUNT(*) FROM tracking_records WHERE tenant_id=? AND kind='import_provenance' AND (content_id=? OR payload->>'$.import_id'=?))`, j.Tenant, c.ID, c.ID, j.Tenant, c.ID, j.ID).Scan(&receipts, &sources)
	if err != nil {
		return "", err
	}
	if receipts != 1 || sources != 1 {
		return "", errReview
	}

	// Reconstruct the signed draft from the original resolution and deterministic
	// media IDs. The author may have edited, published or deleted it since then.
	assets, err := e.media(ctx, doc, c)
	if err != nil {
		return "", err
	}
	in, err := importDraft(j, doc, assets)
	if err != nil {
		return "", err
	}
	svc := tracking.New(nil, tracking.Config{Tenant: j.Tenant})
	signed, err := svc.ImportedDraftSignature(scope, in, src.Source)
	if err != nil || signed != receipt.Signature {
		return "", errReview
	}
	// Bind the case file, fee evidence and each original field, including the
	// expired lease. Only status can change on close, and a reversal may have
	// different reviewers. Neither change may invalidate the evidence itself.
	r.Action, r.Operator, r.Reviewer = "", 0, 0
	digest := reviewHash("import-snapshot-v1", r, j.URL, j.Rights, j.TargetMPAppID, j.ErrorCode, j.LeaseToken, j.LeaseUntil, j.CreatedAt, j.UpdatedAt, docHash, e.hashes)
	if !reviewDigest(digest) {
		return "", errReview
	}
	return digest, nil
}

func (e *importEvidence) media(ctx context.Context, doc contentimport.Document, c tracking.Content) ([]tracking.Asset, error) {
	verified := map[string]tracking.Asset{}
	load := func(id, kind string) (tracking.Asset, error) {
		a, ok := verified[id]
		if !ok {
			if err := e.read(ctx, "media", id, "", &a); err != nil {
				return a, err
			}
			verified[id] = a
		}
		if id == "" || a.ID != id || a.Kind != kind || !validImportedMedia(a) {
			return a, errReview
		}
		return a, nil
	}
	assets := make([]tracking.Asset, len(doc.Source.Media))
	for i, m := range doc.Source.Media {
		id, err := importedMediaID(e.job, i, m)
		if err != nil {
			return nil, err
		}
		if assets[i], err = load(id, m.Kind); err != nil {
			return nil, err
		}
	}
	for _, a := range c.Media {
		if _, err := load(a.ID, a.Kind); err != nil {
			return nil, err
		}
	}
	if c.Cover != nil {
		if _, err := load(c.Cover.ID, "image"); err != nil {
			return nil, err
		}
	}
	return assets, nil
}
