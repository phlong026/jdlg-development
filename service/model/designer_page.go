package model

import (
	"context"
	"database/sql"
)

// DesignerPageRow holds only the account and certification fields used by a
// directory card. Published includes historical rows that cannot be displayed.
type DesignerPageRow struct {
	User          User
	Profile       *UserProfile
	Certification *CertificationApplication
	Published     int64
	Works         []*Template
}

// DesignerPage loads the current page only. As in GetByID, a legacy NULL
// password cannot supply a card. Never fetch credentials or identity documents.
func (m *UserModel) DesignerPage(ctx context.Context, ids []int64) (map[int64]*DesignerPageRow, error) {
	return DesignerDirectory{Users: m.DB, Templates: m.DB, Certifications: m.DB}.ReadPage(ctx, ids)
}

// DesignerDirectory reads just the display fields. For one database the caller
// can bind every source to the same snapshot. Other stores are read in batches.
type DesignerDirectory struct {
	Users, Templates, Profiles, Certifications SQLProfileQueryer
}

const cardCertificationFields = `ca.status,ca.identity_type,COALESCE(ca.aliyun_passed,0),COALESCE(ca.refund_review,0),COALESCE(ca.refund_resolved_by,0)>0`
const cardCertificationForUser = `SELECT id FROM certification_applications WHERE user_id=u.id ORDER BY ` + CertificationDisplayOrder + ` LIMIT 1`

func (d DesignerDirectory) ReadPage(ctx context.Context, ids []int64) (map[int64]*DesignerPageRow, error) {
	return d.readPage(ctx, ids, false)
}

// ReadPreviewPage serves unfiltered cards. ReadPage still returns every work.
func (d DesignerDirectory) ReadPreviewPage(ctx context.Context, ids []int64) (map[int64]*DesignerPageRow, error) {
	return d.readPage(ctx, ids, true)
}

func designerCardQuery(marks string, joinProfiles, joinCerts, joinWorks bool) string {
	fields := "u.id,u.username,u.user_type"
	var join string
	if joinProfiles {
		fields += ", " + cardProfileColumns
		join += " LEFT JOIN user_profiles p ON p.user_id=u.id"
	}
	if joinCerts {
		fields += ", " + cardCertificationFields
		join += " LEFT JOIN certification_applications ca ON ca.id=(" + cardCertificationForUser + ")"
	}
	if joinWorks {
		fields += ", (SELECT COUNT(*) FROM templates t WHERE t.creator_user_id=u.id AND t.status='published')"
	}
	return "SELECT " + fields + " FROM users u" + join + " WHERE u.password IS NOT NULL AND u.id IN (" + marks + ")"
}

func (d DesignerDirectory) readPage(ctx context.Context, ids []int64, previews bool) (map[int64]*DesignerPageRow, error) {
	page := make(map[int64]*DesignerPageRow, len(ids))
	if len(ids) == 0 {
		return page, nil
	}
	marks := sqlPlaceholders(len(ids))
	args := int64SQLArgs(ids)
	joinProfiles := d.Profiles == d.Users
	joinCerts := d.Certifications == d.Users
	joinWorks := d.Templates == d.Users
	rows, err := d.Users.QueryContext(ctx, designerCardQuery(marks, joinProfiles, joinCerts, joinWorks), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		row := &DesignerPageRow{}
		targets := []any{&row.User.ID, &row.User.Username, &row.User.UserType}
		if joinProfiles {
			row.Profile = &UserProfile{}
			targets = append(targets, row.Profile.cardColumns()...)
		}
		var cert cardCertification
		if joinCerts {
			targets = append(targets, cert.dest()...)
		}
		if joinWorks {
			targets = append(targets, &row.Published)
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		if row.Profile != nil && row.Profile.UserID == 0 {
			row.Profile = nil
		}
		row.Certification = cert.value()
		page[row.User.ID] = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if d.Profiles != nil && !joinProfiles {
		profiles, err := loadCardProfiles(ctx, d.Profiles, ids, "")
		if err != nil {
			return nil, err
		}
		for id, row := range page {
			row.Profile = profiles[id]
		}
	}
	if d.Certifications != nil && !joinCerts {
		// Only include the most recent effective credential for each account.
		query := "SELECT u.id," + cardCertificationFields + " FROM (SELECT DISTINCT user_id AS id FROM certification_applications WHERE user_id IN (" + marks + ")) u JOIN certification_applications ca ON ca.id=(" + cardCertificationForUser + ")"
		rows, err := d.Certifications.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var cert cardCertification
			if err := rows.Scan(append([]any{&id}, cert.dest()...)...); err != nil {
				return nil, err
			}
			if row := page[id]; row != nil {
				row.Certification = cert.value()
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if d.Templates == nil {
		return page, nil
	}
	if !joinWorks {
		counts, err := d.Templates.QueryContext(ctx, "SELECT creator_user_id,COUNT(*) FROM templates WHERE creator_user_id IN ("+marks+") AND status='published' GROUP BY creator_user_id", args...)
		if err != nil {
			return nil, err
		}
		defer counts.Close()
		for counts.Next() {
			var id, n int64
			if err := counts.Scan(&id, &n); err != nil {
				return nil, err
			}
			if row := page[id]; row != nil {
				row.Published = n
			}
		}
		if err := counts.Err(); err != nil {
			return nil, err
		}
	}
	var published int64
	for _, row := range page {
		published += row.Published
	}
	// Independent stores need the original single work read. On a shared
	// snapshot, only pay for two window sorts when at most four candidates
	// per designer will cut the number of full rows by more than half.
	const maxCandidatesPerDesigner = 4
	rank := previews && joinWorks && published > 2*maxCandidatesPerDesigner*int64(len(page))
	works, err := d.cardWorks(ctx, marks, args, rank)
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

func designerWorksQuery(marks string, rank bool) string {
	where := " WHERE creator_user_id IN (" + marks + ") AND status='published'"
	order := " ORDER BY creator_user_id, created_at DESC, id DESC"
	if rank {
		return "SELECT " + templateListColumns + `, chosen.n
FROM templates JOIN (
    SELECT preview_id, COUNT(*) OVER () AS n
    FROM (
        SELECT id AS preview_id,
            ROW_NUMBER() OVER (PARTITION BY creator_user_id ORDER BY created_at DESC, id DESC) AS recent,
            ROW_NUMBER() OVER (PARTITION BY creator_user_id ORDER BY like_count DESC, created_at DESC, id DESC) AS popular
        FROM templates` + where + `
    ) ranked
    WHERE recent <= 2 OR popular <= 2
) chosen ON chosen.preview_id=templates.id` + order
	}
	return templateListSelect + where + order
}

// Rank only the narrow keys; large images and descriptions are fetched for
// the union of the newest and most-liked works, without duplicate IDs.
func (d DesignerDirectory) cardWorks(ctx context.Context, marks string, args []any, rank bool) ([]*Template, error) {
	if rank {
		query := designerWorksQuery(marks, true)
		rows, err := d.Templates.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		var count int64
		works, err := scanTemplateList(rows, &count)
		if err != nil {
			return nil, err
		}
		if count > 0 && count == int64(len(works)) {
			return works, nil
		}
		// Legacy scan errors skip individual rows. A skipped candidate can
		// promote any lower-ranked work, so retry the full catalog in this snapshot.
	}
	rows, err := d.Templates.QueryContext(ctx, designerWorksQuery(marks, false), args...)
	if err != nil {
		return nil, err
	}
	return scanTemplateList(rows, nil)
}

type cardCertification struct {
	status, identity         sql.NullString
	verified, held, resolved bool
}

func (c *cardCertification) dest() []any {
	return []any{&c.status, &c.identity, &c.verified, &c.held, &c.resolved}
}
func (c *cardCertification) value() *CertificationApplication {
	if !c.status.Valid {
		return nil
	}
	return &CertificationApplication{Status: c.status.String, IdentityType: c.identity.String, AliyunPassed: c.verified, RefundReview: c.held, RefundResolved: c.resolved}
}

// DesignerSnapshot binds pool-owned statements to this request's read view.
// Only SQL shapes, never IDs, filters or result rows, are reusable.
type DesignerSnapshot struct {
	*sql.Tx
	plans map[string]designerPlan
}

type designerPlan struct {
	stmt *sql.Stmt
	err  error
}

// PreparePage runs before BeginTx so a single-connection pool cannot deadlock.
// Only complete, same-store pages use these plans. A short page still uses
// the ordinary transaction query with its actual placeholder count.
func (s *DesignerSnapshot) PreparePage(ctx context.Context, m *TemplateModel, listSQL string, pageSize int) {
	marks := sqlPlaceholders(pageSize)
	s.plans = make(map[string]designerPlan, 4)
	for _, query := range []string{
		listSQL,
		designerCardQuery(marks, true, true, true),
		designerWorksQuery(marks, false),
		designerWorksQuery(marks, true),
	} {
		stmt, err := m.squareStmt(ctx, m.DB, query)
		// Defer the error to the matching read. An empty page never needs
		// card or work columns, but a failed required read must fail the page.
		s.plans[query] = designerPlan{stmt, err}
	}
}

func (s *DesignerSnapshot) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if plan, ok := s.plans[query]; ok {
		if plan.err != nil {
			return nil, plan.err
		}
		return s.StmtContext(ctx, plan.stmt).QueryContext(ctx, args...)
	}
	return s.Tx.QueryContext(ctx, query, args...)
}
