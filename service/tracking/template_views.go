package tracking

import (
	"context"
	"time"
)

const maxTemplateViewScanRows = 20000
const templateTrackingRoute = "pages/templatesquaredetails/templatesquaredetails"

// The derived table stops the indexed tenant/content/time scan before counting
// views. More than maxTemplateViewScanRows is reported as unavailable because
// a partial count would falsely look like a full 30-day total.
const recentTemplateViewsSQL = `
SELECT /*+ MAX_EXECUTION_TIME(400) */ COUNT(*),
       COUNT(DISTINCT CASE WHEN event_type = 'page_view' AND route_key = ?
                          THEN BINARY NULLIF(view_id, '') END)
FROM (
  SELECT CASE WHEN kind = 'event' THEN JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type')) END AS event_type,
         CASE WHEN kind = 'event' THEN JSON_UNQUOTE(JSON_EXTRACT(payload, '$.route_key')) END AS route_key,
         CASE WHEN kind = 'event' THEN JSON_UNQUOTE(JSON_EXTRACT(payload, '$.page_view_id')) END AS view_id
  FROM tracking_records FORCE INDEX (tracking_content_time)
  WHERE tenant_id = ? AND content_id = ? AND occurred_at >= ? AND occurred_at < ?
  ORDER BY occurred_at DESC
  LIMIT ?
) AS recent_template_activity
`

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
		sql := r.(*sqlRepo)
		var scanned int
		err := sql.tx.QueryRowContext(sql.ctx, recentTemplateViewsSQL,
			templateTrackingRoute, sql.tenant, LegacyID(templateTrackingRoute, templateID),
			at.AddDate(0, 0, -30), at, maxTemplateViewScanRows+1,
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
