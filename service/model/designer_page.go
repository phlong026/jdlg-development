package model

import (
	"context"
	"database/sql"
)

// DesignerPageRow holds only the account and certification fields used by a
// directory card. Published includes historical rows that cannot be displayed.
type DesignerPageRow struct {
	User          User
	Certification *CertificationApplication
	Published     int64
	Works         []*Template
}

// DesignerPage loads the current page only. As in GetByID, a legacy NULL
// password cannot supply a card. Never fetch credentials or identity documents.
func (m *UserModel) DesignerPage(ctx context.Context, ids []int64) (map[int64]*DesignerPageRow, error) {
	page := make(map[int64]*DesignerPageRow, len(ids))
	if len(ids) == 0 {
		return page, nil
	}
	marks := sqlPlaceholders(len(ids))
	args := int64SQLArgs(ids)
	rows, err := m.DB.QueryContext(ctx, `
 SELECT u.id,u.username,u.user_type,ca.status,ca.identity_type,COALESCE(ca.aliyun_passed,0),COALESCE(ca.refund_review,0),COALESCE(ca.refund_resolved_by,0)>0,
   (SELECT COUNT(*) FROM templates t WHERE t.creator_user_id=u.id AND t.status='published')
 FROM users u LEFT JOIN certification_applications ca ON ca.id=(
   SELECT id FROM certification_applications WHERE user_id=u.id ORDER BY `+CertificationDisplayOrder+` LIMIT 1
 ) WHERE u.password IS NOT NULL AND u.id IN (`+marks+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		row := &DesignerPageRow{}
		var status, identity sql.NullString
		var verified, held, resolved bool
		if err := rows.Scan(&row.User.ID, &row.User.Username, &row.User.UserType, &status, &identity, &verified, &held, &resolved, &row.Published); err != nil {
			return nil, err
		}
		if status.Valid {
			row.Certification = &CertificationApplication{Status: status.String, IdentityType: identity.String, AliyunPassed: verified, RefundReview: held, RefundResolved: resolved}
		}
		page[row.User.ID] = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	tm := NewTemplateModel(m.DB)
	works, err := tm.queryTemplateListContext(ctx, templateListSelect+`
 WHERE creator_user_id IN (`+marks+`) AND status='published'
 ORDER BY creator_user_id, created_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	for _, work := range works {
		if row := page[work.CreatorUserID]; row != nil {
			row.Works = append(row.Works, work)
		}
	}
	for _, row := range page {
		if row.Published == 0 {
			row.Published = int64(len(row.Works))
		}
	}
	return page, nil
}
