package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var ErrTemplateConsultationConflict = errors.New("当前会话已提交其他内容，请重新发起咨询")

type TemplateConsultationCommand struct {
	UserID        int64
	SessionNo     string
	ContactMethod string
	Phone         string
	Request       map[string]any
}

type TemplateConsultationReceipt struct {
	ID            int64  `json:"id"`
	ContactMethod string `json:"contact_method"`
	Replayed      bool   `json:"-"`
}

type TemplateConsultationReader interface {
	TemplateConsultationSource(context.Context, int64, int64) (*Template, *TemplateBudgetReference, error)
}
type TemplateConsultationVerifier func(context.Context, TemplateConsultationReader, any) (map[string]any, string, error)
type templateConsultationLookup struct{ SQLRowQueryer }

// 在同一事务读取客户选中的图片和历史单价。纯看图咨询不依赖预算表。
func (q templateConsultationLookup) TemplateConsultationSource(ctx context.Context, templateID, version int64) (*Template, *TemplateBudgetReference, error) {
	t, err := GetTemplateByID(ctx, q, templateID)
	if err != nil {
		return nil, nil, err
	}
	if t.Status != "published" || t.PublishScope != "square" {
		return nil, nil, sql.ErrNoRows
	}
	if version == 0 {
		return t, nil, nil
	}
	ref, err := readTemplateBudgetReference(ctx, q, templateID, version)
	return t, ref, err
}

// 在现有业务联系授权行锁内校验重试、保存线索、留资快照和咨询凭证。
// 仅首次成功提交校验图片和查电话，重试不能因后续调价、下架或授权变化而重写原始选择。
func (m *CustomerServiceModel) SubmitTemplateConsultation(ctx context.Context, cmd TemplateConsultationCommand, verify TemplateConsultationVerifier) (TemplateConsultationReceipt, error) {
	var receipt TemplateConsultationReceipt
	cmd.SessionNo = strings.TrimSpace(cmd.SessionNo)
	cmd.Phone = strings.TrimSpace(cmd.Phone)
	if cmd.UserID <= 0 || cmd.SessionNo == "" || utf8.RuneCountInString(cmd.SessionNo) > 128 || cmd.Request == nil || verify == nil {
		return receipt, ErrInvalidTemplateBudget
	}
	switch cmd.ContactMethod {
	case "online", "account_phone":
		if cmd.Phone != "" {
			return receipt, ErrInvalidTemplateBudget
		}
	case "provided_phone":
		// 与咨询入口的 isValidPhone 一致：1 开头的 11 位数字。
		if len(cmd.Phone) != 11 || cmd.Phone[0] != '1' || strings.Trim(cmd.Phone, "0123456789") != "" {
			return receipt, ErrInvalidTemplateBudget
		}
	default:
		return receipt, ErrInvalidTemplateBudget
	}
	raw, err := json.Marshal(cmd)
	if err != nil {
		return receipt, ErrInvalidTemplateBudget
	}
	// 比对整份命令，避免把客户填写的号码另存到可见事件中。
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	// 仅本次事务使用读已提交。不同客户回填空事件区间时避免间隙锁互相阻塞新增事件。
	// 同一客户仍由下方授权行排他锁串行处理，历史预算版本不可变。
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return receipt, err
	}
	defer tx.Rollback()
	state, err := lockBusinessContactConsent(tx, cmd.UserID)
	if err != nil {
		return receipt, err
	}
	var previousDigest string
	err = tx.QueryRowContext(ctx, `SELECT e.lead_id,
  COALESCE(JSON_UNQUOTE(JSON_EXTRACT(e.payload,'$._template_command_digest')), ''),
  COALESCE(JSON_UNQUOTE(JSON_EXTRACT(e.payload,'$.contact_method')), '')
  FROM customer_service_events e JOIN customer_leads l ON l.id=e.lead_id AND l.user_id=e.user_id
  WHERE e.user_id=? AND e.session_no=? AND e.source='template_budget' AND e.event_type='lead_submit'
  ORDER BY e.id DESC LIMIT 1`, cmd.UserID, cmd.SessionNo).Scan(&receipt.ID, &previousDigest, &receipt.ContactMethod)
	if err == nil {
		if previousDigest != digest {
			return TemplateConsultationReceipt{}, ErrTemplateConsultationConflict
		}
		receipt.Replayed = true
		return receipt, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return receipt, err
	}
	snap, summary, err := verify(ctx, templateConsultationLookup{tx}, cmd.Request)
	if err != nil {
		return receipt, err
	}
	input := &CustomerLeadCreateInput{
		UserID: cmd.UserID, Source: "template_budget", SessionNo: cmd.SessionNo, DemandSummary: summary,
		ContactMethod: cmd.ContactMethod, Phone: cmd.Phone, PhoneSource: CustomerLeadPhoneSourceUserProvided,
	}
	receipt.ContactMethod = cmd.ContactMethod
	if cmd.ContactMethod == "account_phone" {
		receipt.ContactMethod = "online"
		if validBusinessContactConsent(state) {
			phone, err := accountPhoneOn(tx, cmd.UserID)
			if err != nil {
				return receipt, err
			}
			if phone != "" {
				input.Phone = phone
				input.PhoneSource = CustomerLeadPhoneSourceAccountBound
				input.PhoneConsentRevision = state.Revision
				receipt.ContactMethod = "account_phone"
			}
		}
	}
	id, err := m.createLeadOn(tx, input, receipt.ContactMethod == "account_phone")
	if err != nil {
		return receipt, err
	}
	submit := CustomerServiceEventCreateInput{
		UserID: cmd.UserID, LeadID: id, Source: input.Source, SessionNo: cmd.SessionNo,
		EventType: "lead_submit", DemandSummary: summary, IntentLevel: input.IntentLevel,
		Payload: map[string]any{"template_budget": snap, "contact_method": receipt.ContactMethod, "_template_command_digest": digest},
	}
	if _, err := m.createEventOn(tx, &submit); err != nil {
		return receipt, err
	}
	if _, err := m.createEventOn(tx, &CustomerServiceEventCreateInput{
		UserID: cmd.UserID, LeadID: id, Source: input.Source, SessionNo: cmd.SessionNo, EventType: "consultation_request_submitted",
	}); err != nil {
		return receipt, err
	}
	receipt.ID = id
	return receipt, tx.Commit()
}

type TemplateConsultationPage struct {
	List         []*CustomerServiceEvent `json:"list"`
	NextBeforeID int64                   `json:"next_before_id"`
}

// 历史仅按原客户、原线索和留资事件读取，后续来源和预算变化不覆盖旧快照。
func (m *CustomerServiceModel) ListTemplateConsultations(ctx context.Context, leadID, beforeID int64) (*TemplateConsultationPage, error) {
	var userID int64
	err := m.DB.QueryRowContext(ctx, "SELECT user_id FROM customer_leads WHERE id=?", leadID).Scan(&userID)
	if err != nil {
		return nil, err
	}
	const pageSize = 20
	query := `SELECT id, user_id, lead_id, session_no, event_type, source, source_task_no,
   intent_level, COALESCE(demand_summary, ''), COALESCE(CAST(payload AS CHAR), ''), created_at
   FROM customer_service_events WHERE lead_id=? AND user_id=? AND source='template_budget' AND event_type='lead_submit'`
	args := []any{leadID, userID}
	if beforeID > 0 {
		query += " AND id<?"
		args = append(args, beforeID)
	}
	query += " ORDER BY id DESC LIMIT ?"
	rows, err := m.DB.QueryContext(ctx, query, append(args, pageSize+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events, err := scanCustomerServiceEvents(rows)
	if err != nil {
		return nil, err
	}
	page := &TemplateConsultationPage{List: events}
	if len(events) > pageSize {
		page.List = events[:pageSize]
		page.NextBeforeID = page.List[pageSize-1].ID
	}
	return page, nil
}
