package route

import (
	"context"
	"database/sql"
	"service/model"
	"service/tracking"
	"strings"
	"time"
)

func makeTrackingProfileResolver(db *sql.DB) tracking.VisitorProfileResolver {
	return func(ctx context.Context, ids []int64) (map[int64]tracking.VisitorProfile, error) {
		q := tracking.SourceReadDB(ctx, db)
		if q == nil {
			return nil, tracking.ErrUnavailable
		}
		profiles, err := model.GetUserProfilePresentations(ctx, q, ids)
		if err != nil {
			return nil, err
		}
		out := make(map[int64]tracking.VisitorProfile, len(profiles))
		for id, p := range profiles {
			out[id] = tracking.VisitorProfile{Nickname: p.Nickname, AvatarURL: sanitizePublicImageURL(p.Avatar), IdentityType: p.IdentityType}
		}
		return out, nil
	}
}

// Only verify issuers of cards already visible on the returned page. A content
// grant, a job title or a share of my work does not establish a shared seat.
func makeTrackingColleagueResolver(db *sql.DB) func(context.Context, int64, []int64) (map[int64]bool, error) {
	return func(ctx context.Context, actor int64, ids []int64) (map[int64]bool, error) {
		result := map[int64]bool{}
		if len(ids) == 0 {
			return result, nil
		}
		if db == nil || len(ids) > 100 {
			return nil, tracking.ErrUnavailable
		}
		now := time.Now().UnixMilli()
		args := []any{actor, now, now}
		for _, id := range ids {
			args = append(args, id)
		}
		rows, err := tracking.SourceReadDB(ctx, db).QueryContext(ctx, `SELECT other.user_id FROM workbench_organization_members me
        JOIN workbench_organizations org ON org.id=me.organization_id
        JOIN workbench_organization_members other ON other.organization_id=me.organization_id
        JOIN users u ON u.id=other.user_id
        WHERE me.user_id=? AND me.enabled=TRUE AND other.enabled=TRUE AND org.enabled=TRUE
        AND org.starts_at_ms<=? AND org.expires_at_ms>? AND u.user_type='miniprogram'
        AND COALESCE(u.status,'active')='active' AND COALESCE(u.merge_status,'normal')<>'merged_source'
        AND other.user_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")", args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			result[id] = true
		}
		return result, rows.Err()
	}
}
