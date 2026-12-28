package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// FavoriteTemplates reads just one page, using the list scanner to strip
// legacy prompts. The caller rechecks square visibility on each returned row.
func (m *TemplateModel) FavoriteTemplates(ctx context.Context, ids []int64) ([]*Template, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	query := templateListSelect + " WHERE id IN (" + sqlPlaceholders(len(ids)) + ")"
	args := int64SQLArgs(ids)
	// The MySQL page route caps a page at 50 references. Other drivers may
	// implement only direct queries. Never retain unbounded caller-supplied shapes.
	if _, native := m.DB.Driver().(*mysql.MySQLDriver); native && len(ids) <= 50 {
		rows, err := m.squareRows(ctx, m.DB, query, args...)
		if err != nil {
			return nil, err
		}
		return scanTemplateList(rows, nil)
	}
	return m.queryTemplateListContext(ctx, query, args...)
}

// A missing profile is distinct from a missing account. Start from the
// requested IDs and retain both left joins, including legacy flag guards.
type SquareCreator struct {
	Profile  UserProfile
	Fallback string
}

func (m *UserProfileModel) SquareCreators(ctx context.Context, ids []int64) (map[int64]SquareCreator, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := m.squareRows(ctx, m.DB, `SELECT j.id, COALESCE(p.nickname,''), COALESCE(p.avatar,''), COALESCE(p.service_title,''), u.username
 FROM JSON_TABLE(?, '$[*]' COLUMNS (id BIGINT PATH '$' ERROR ON ERROR)) j
 LEFT JOIN user_profiles p ON p.user_id=j.id AND p.service_enabled IN (0,1)
 AND p.has_password IN (0,1) AND p.enterprise_wechat_verified IN (0,1) AND p.designer_visible IN (0,1)
 LEFT JOIN users u ON u.id=j.id AND u.password IS NOT NULL`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int64]SquareCreator, len(ids))
	var c SquareCreator
	var username sql.NullString
	for rows.Next() {
		p := &c.Profile
		if err := rows.Scan(&p.UserID, &p.Nickname, &p.Avatar, &p.ServiceTitle, &username); err != nil {
			return nil, err
		}
		c.Fallback = strings.TrimSpace(username.String)
		result[p.UserID] = c
	}
	return result, rows.Err()
}
