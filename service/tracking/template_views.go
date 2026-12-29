package tracking

import (
	"context"
	"database/sql"
	"time"
)

const maxTemplateViewScanRows = 20000

// Check the raw row budget in the covering index. Reading a payload to decide
// whether we can afford to read payloads can exhaust the query time limit.
const templateViewWindow = `
FROM tracking_records FORCE INDEX (tracking_content_time)
WHERE tenant_id = ? AND content_id = ? AND occurred_at >= ? AND occurred_at < ?
`

const templateViewOverflowSQL = `SELECT /*+ MAX_EXECUTION_TIME(400) */ 1` + templateViewWindow + `LIMIT 1 OFFSET ?`

// Both statements run in the same repeatable-read snapshot. Once the probe
// passes, the entire range is bounded without materializing a sorted table.
const recentTemplateViewsSQL = `
SELECT /*+ MAX_EXECUTION_TIME(400) */ COUNT(*),
       COUNT(DISTINCT CASE WHEN kind = 'event'
                              AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type')) = 'page_view'
                              AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.route_key')) = ?
                          THEN BINARY NULLIF(JSON_UNQUOTE(JSON_EXTRACT(payload, '$.page_view_id')), '') END)
` + templateViewWindow

// RecentTemplateViews uses only page views accepted by the existing consent
// entry and event pipeline. It exposes a count and never individual records.
func (s *Service) RecentTemplateViews(ctx context.Context, templateID int64, at time.Time) (int64, error) {
	if !s.Config.Enabled || s.Config.Tenant == "" || s.Config.ConsentVersion == "" || templateID <= 0 {
		return 0, ErrUnavailable
	}
	store, ok := s.Store.(*SQLStore)
	if !ok {
		return 0, ErrUnavailable
	}
	at = at.UTC()
	var count int64
	// The query has its own strict row limit and no raw records leave SQL.
	// Use the tracking store's read-only transaction and connection budget.
	err := store.ReadTransaction(ctx, s.Config.Tenant, func(r Repository) error {
		repo := r.(*sqlRepo)
		ctx, cancel := context.WithTimeout(repo.ctx, 400*time.Millisecond)
		defer cancel()
		content := LegacyID(templateTrackingRoute, templateID)
		start := at.AddDate(0, 0, -30)
		var scanned int
		err := repo.tx.QueryRowContext(ctx, templateViewOverflowSQL,
			repo.tenant, content, start, at, maxTemplateViewScanRows,
		).Scan(&scanned)
		if err == nil {
			return ErrUnavailable
		}
		if err != sql.ErrNoRows {
			return err
		}
		err = repo.tx.QueryRowContext(ctx, recentTemplateViewsSQL,
			templateTrackingRoute, repo.tenant, content, start, at,
		).Scan(&scanned, &count)
		if err != nil {
			return err
		}
		if scanned > maxTemplateViewScanRows {
			return ErrUnavailable
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}
