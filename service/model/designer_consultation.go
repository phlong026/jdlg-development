package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const DesignerConsultationSource = "designer_request"
const designerSessionPrefix = "designer:"

// These identifiers are minted only by the authenticated designer endpoint.
// They must never enter the generic "latest open lead" matching path.
func ReservedDesignerConsultation(source, session string) bool {
	return strings.EqualFold(strings.TrimSpace(source), DesignerConsultationSource) ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(session)), designerSessionPrefix)
}

// CreateDesignerConsultation records a platform request, not an assignment to
// the designer. Neither the applicant's phone nor a contact grant is requested.
func (m *CustomerServiceModel) CreateDesignerConsultation(ctx context.Context, actor, designer int64, name string) (int64, bool, error) {
	if actor <= 0 || designer <= 0 || actor == designer || strings.TrimSpace(name) == "" {
		return 0, false, sql.ErrNoRows
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	// Same lock as generic lead creation and consent changes, including when
	// no previous lead exists. Recheck account status and visibility on write.
	if err := ensureBusinessContactConsentRow(tx, actor); err != nil {
		return 0, false, err
	}
	var active int64
	err = tx.QueryRowContext(ctx, `SELECT u.id FROM users u LEFT JOIN user_profiles p ON p.user_id=u.id
        WHERE u.id=? AND u.user_type='miniprogram' AND COALESCE(u.status,'active')='active'
          AND COALESCE(p.designer_visible,1)=1 FOR UPDATE`, designer).Scan(&active)
	if err != nil {
		return 0, false, err
	}
	session := fmt.Sprintf("%s%d", designerSessionPrefix, designer)
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM customer_leads
        WHERE user_id=? AND source=? AND session_no=? AND status IN ('new','contacted')
        ORDER BY id DESC LIMIT 1 FOR UPDATE`, actor, DesignerConsultationSource, session).Scan(&id)
	if err == nil {
		return id, true, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	input := &CustomerLeadCreateInput{
		UserID: actor, ContactMethod: "online", Source: DesignerConsultationSource, SessionNo: session,
		DemandSummary: fmt.Sprintf("请平台对接设计师 %s（编号 %d）", name, designer),
	}
	id, err = m.saveLeadOn(tx, input, false, 0)
	if err != nil {
		return 0, false, err
	}
	for _, event := range []string{"lead_submit", "consultation_request_submitted"} {
		_, err = m.createEventOn(tx, &CustomerServiceEventCreateInput{
			UserID: actor, LeadID: id, SessionNo: session, EventType: event, Source: DesignerConsultationSource,
			IntentLevel: input.IntentLevel, DemandSummary: input.DemandSummary,
			Payload: map[string]interface{}{"designer_id": designer, "contact_method": "online"},
		})
		if err != nil {
			return 0, false, err
		}
	}
	return id, false, tx.Commit()
}
