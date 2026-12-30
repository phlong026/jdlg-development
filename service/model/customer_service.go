package model

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

const (
	CustomerLeadStatusNew       = "new"
	CustomerLeadStatusContacted = "contacted"
	CustomerLeadStatusConverted = "converted"
	CustomerLeadStatusInvalid   = "invalid"

	CustomerIntentLevelLow    = "low"
	CustomerIntentLevelMedium = "medium"
	CustomerIntentLevelHigh   = "high"

	CustomerLeadTypeSales           = "sales"
	CustomerLeadTypePartner         = "partner"
	CustomerLeadTypeIdentityPending = "identity_pending"

	CustomerLeadPhoneSourceNone          = "none"
	CustomerLeadPhoneSourceOnlineOnly    = "online_only"
	CustomerLeadPhoneSourceUserProvided  = "user_provided"
	CustomerLeadPhoneSourceAccountBound  = "account_bound"
	CustomerLeadPhoneSourceLegacyUnknown = "legacy_unknown"
)

// PartnerIdentityTypes must stay aligned with tracking.BSideIdentities; route
// tests cover that cross-package contract.
var PartnerIdentityTypes = []string{"设计师", "施工队", "建材商", "机构用户"}

func IsPartnerIdentity(identityType string) bool {
	identityType = strings.TrimSpace(identityType)
	for _, item := range PartnerIdentityTypes {
		if item == identityType {
			return true
		}
	}
	return false
}

func CustomerLeadTypeOf(identityType string) string {
	identityType = strings.TrimSpace(identityType)
	switch {
	case IsPartnerIdentity(identityType):
		return CustomerLeadTypePartner
	case identityType == "":
		return CustomerLeadTypeIdentityPending
	case identityType == "乡墅业主":
		return CustomerLeadTypeSales
	default:
		return CustomerLeadTypeIdentityPending
	}
}

var ErrInvalidCustomerLeadID = errors.New("invalid customer lead id")

// isIdempotentAlterSkip 判断增量 ALTER 是否因目标已存在而失败（1060 列已存在 / 1061 索引已存在）。
// 这类"失败"是幂等升级的预期结果，静默跳过；其它错误仍需记录日志排查。
func isIdempotentAlterSkip(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && (mysqlErr.Number == 1060 || mysqlErr.Number == 1061)
}

type CustomerLead struct {
	ID                      int64      `json:"id"`
	UserID                  int64      `json:"user_id"`
	Name                    string     `json:"name"`
	Phone                   string     `json:"phone"`
	PhoneSource             string     `json:"phone_source"`
	PhoneConsentRevision    int64      `json:"-"`
	Wechat                  string     `json:"wechat"`
	EnterpriseWechatContact string     `json:"enterprise_wechat_contact"`
	DemandSummary           string     `json:"demand_summary"`
	HouseFloors             string     `json:"house_floors"`
	HouseStyle              string     `json:"house_style"`
	LandWidth               string     `json:"land_width"`
	LandDepth               string     `json:"land_depth"`
	RoomRequirement         string     `json:"room_requirement"`
	Source                  string     `json:"source"`
	SessionNo               string     `json:"session_no"`
	SourceTaskNo            string     `json:"source_task_no"`
	IntentLevel             string     `json:"intent_level"`
	Status                  string     `json:"status"`
	AssignedTo              string     `json:"assigned_to"`
	NextFollowupAt          *time.Time `json:"next_followup_at"`
	Remark                  string     `json:"remark"`
	IdentityType            string     `json:"identity_type"`
	LeadType                string     `json:"lead_type"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
	// 最近一次留资时间（仅列表返回）：再次留资只更新旧线索，created_at 不变，
	// 列表靠它把再次留资的客户排到前面。
	LastSubmittedAt *time.Time `json:"last_submitted_at,omitempty"`
	// 小程序线索同步到客户档案后的 CRM 客户 ID，用于「去客户档案跟进」直达详情。
	// 尚未同步或未启用客户管理时为空，前端回退到客户列表。
	CustomerID string `json:"customer_id,omitempty"`
	// SubmissionCount 仅在 dedupe=user 的列表返回：同一小程序用户的
	// customer_leads 记录条数，不代表 lead_submit 动作次数。
	SubmissionCount int `json:"submission_count,omitempty"`
}

type CustomerLeadCreateInput struct {
	UserID                  int64
	Name                    string
	Phone                   string
	PhoneSource             string
	ContactMethod           string `json:"-"`
	PhoneConsentRevision    int64
	Wechat                  string
	EnterpriseWechatContact string
	DemandSummary           string
	HouseFloors             string
	HouseStyle              string
	LandWidth               string
	LandDepth               string
	RoomRequirement         string
	Source                  string
	SessionNo               string
	SourceTaskNo            string
	IntentLevel             string
	Status                  string
	Remark                  string
}

type CustomerLeadListParams struct {
	Keyword     string
	UserID      int64
	Status      string
	IntentLevel string
	Source      string
	Queue       string
	AssignedTo  string
	LeadType    string
	Limit       int
	Offset      int
	// Dedupe=user 时按小程序用户合并：每个 user_id 只返回最近一条线索，
	// 并带 customer_leads 记录数 submission_count；未登录用户（user_id=0）仍一条一行。
	Dedupe string
}

type CustomerLeadOverview struct {
	TotalCount      int64 `json:"total_count"`
	NewCount        int64 `json:"new_count"`
	ContactedCount  int64 `json:"contacted_count"`
	HighIntentCount int64 `json:"high_intent_count"`
	ConvertedCount  int64 `json:"converted_count"`
	TodayNewCount   int64 `json:"today_new_count"`
	TodoCount       int64 `json:"todo_count"`
	OverdueCount    int64 `json:"overdue_count"`
	// 以下三项与队列列表使用同一段 SQL 条件，保证 Tab 角标 = 点进去看到的条数
	HighTodoCount        int64 `json:"high_todo_count"`
	UnassignedCount      int64 `json:"unassigned_count"`
	InvalidCount         int64 `json:"invalid_count"`
	PartnerTodoCount     int64 `json:"partner_todo_count"`
	PartnerCount         int64 `json:"partner_count"`
	IdentityPendingCount int64 `json:"identity_pending_count"`
}

// 队列的 SQL 条件：ListLeads（列表）与 Overview（数量）共用，避免两边口径漂移。
const (
	leadSalesCond      = `identity_type = '乡墅业主'`
	leadPartnerCond    = `identity_type IN ('设计师', '施工队', '建材商', '机构用户')`
	leadOpenCond       = `status IN ('new', 'contacted')`
	leadQueueTodoCond  = leadSalesCond + ` AND ` + leadOpenCond
	leadQueueTodayCond = leadSalesCond + ` AND created_at >= CURDATE()`
	leadQueueHighCond  = leadQueueTodoCond + ` AND intent_level = 'high'`
	// COALESCE 防御历史行的 NULL：assigned_to='' 对 NULL 不成立，会让未分配数虚低。
	leadQueueUnassignedCond = leadQueueTodoCond + ` AND COALESCE(assigned_to, '') = ''`
	// 超时口径：已排期且到期立即算；从未排期的给 48 小时宽限——新线索落地
	// 瞬间不再是"超时"，否则超时队列与待处理恒等，天天 100% 报警即失去意义。
	leadQueueOverdueCond      = leadQueueTodoCond + ` AND ((next_followup_at IS NOT NULL AND next_followup_at <= NOW()) OR (next_followup_at IS NULL AND updated_at <= DATE_SUB(NOW(), INTERVAL 48 HOUR)))`
	leadQueuePartnerCond      = leadPartnerCond + ` AND ` + leadOpenCond
	leadQueueIdentityPendCond = `identity_type = '' AND ` + leadOpenCond
)

type CustomerFunnelMetric struct {
	Key            string  `json:"key"`
	Label          string  `json:"label"`
	Count          int64   `json:"count"`
	ConversionRate float64 `json:"conversion_rate"`
	// 只在"进入客服"层有值：其中匿名会话数（匿名用户无账号，按次计入 Count）
	AnonymousSessions int64 `json:"anonymous_sessions,omitempty"`
}

type CustomerServiceEventCreateInput struct {
	UserID        int64
	LeadID        int64
	SessionNo     string
	EventType     string
	Source        string
	SourceTaskNo  string
	IntentLevel   string
	DemandSummary string
	Payload       map[string]interface{}
}

type CustomerServiceEvent struct {
	ID            int64                  `json:"id"`
	UserID        int64                  `json:"user_id"`
	LeadID        int64                  `json:"lead_id"`
	SessionNo     string                 `json:"session_no"`
	EventType     string                 `json:"event_type"`
	Source        string                 `json:"source"`
	SourceTaskNo  string                 `json:"source_task_no"`
	IntentLevel   string                 `json:"intent_level"`
	DemandSummary string                 `json:"demand_summary"`
	Payload       map[string]interface{} `json:"payload"`
	CreatedAt     time.Time              `json:"created_at"`
}

type CustomerLeadFollowup struct {
	ID             int64      `json:"id"`
	LeadID         int64      `json:"lead_id"`
	Status         string     `json:"status"`
	Remark         string     `json:"remark"`
	AssignedTo     string     `json:"assigned_to"`
	NextFollowupAt *time.Time `json:"next_followup_at"`
	OperatorID     int64      `json:"operator_id"`
	OperatorName   string     `json:"operator_name"`
	CreatedAt      time.Time  `json:"created_at"`
}

type CustomerLeadFollowupCreateInput struct {
	LeadID         int64
	Status         string
	Remark         string
	AssignedTo     string
	NextFollowupAt *time.Time
	OperatorID     int64
	OperatorName   string
}

type CustomerLeadActionInput struct {
	Status         string
	Remark         string
	AssignedTo     string
	NextFollowupAt *time.Time
}

type CustomerIntentAnalysis struct {
	Level   string   `json:"level"`
	Score   int      `json:"score"`
	Reasons []string `json:"reasons"`
}

type CustomerServiceModel struct {
	DB *sql.DB
}

func NewCustomerServiceModel(db *sql.DB) *CustomerServiceModel {
	return &CustomerServiceModel{DB: db}
}

func NormalizeCustomerLeadStatus(status string) string {
	switch strings.TrimSpace(status) {
	case CustomerLeadStatusNew, CustomerLeadStatusContacted, CustomerLeadStatusConverted, CustomerLeadStatusInvalid:
		return strings.TrimSpace(status)
	default:
		return CustomerLeadStatusNew
	}
}

func NormalizeCustomerIntentLevel(level string) string {
	switch strings.TrimSpace(level) {
	case CustomerIntentLevelLow, CustomerIntentLevelMedium, CustomerIntentLevelHigh:
		return strings.TrimSpace(level)
	default:
		return CustomerIntentLevelMedium
	}
}

// CustomerLeadVisiblePhoneSQL is shared by management reads and CRM export so
// a revoked or stale account-phone authorization cannot leak through another
// query. Legacy rows remain stored but hidden until their provenance is known.
func CustomerLeadVisiblePhoneSQL(alias string) string {
	switch alias {
	case "customer_leads", "l", "base", "t":
	default:
		panic("unsupported customer lead SQL alias")
	}
	return `CASE
		WHEN ` + alias + `.phone_source = 'user_provided' THEN ` + alias + `.phone
		WHEN ` + alias + `.phone_source = 'account_bound' AND EXISTS (
			SELECT 1 FROM business_contact_consents bc
			WHERE bc.user_id = ` + alias + `.user_id
			  AND bc.accepted = 1
			  AND bc.purpose = 'use_bound_phone_for_business_contact'
			  AND bc.consent_version = 'phone_contact_v1'
			  AND bc.revision = ` + alias + `.phone_consent_revision
		) THEN ` + alias + `.phone
		ELSE '' END`
}

// CustomerLeadExportablePhoneSQL deliberately excludes account-bound phones.
// A remote CRM cannot participate in the local consent-row transaction or
// prove that a later withdrawal cleared its copy, so only a number explicitly
// entered in the lead request may cross that boundary.
func CustomerLeadExportablePhoneSQL(alias string) string {
	switch alias {
	case "customer_leads", "l":
	default:
		panic("unsupported customer lead export SQL alias")
	}
	return `CASE WHEN ` + alias + `.phone_source = 'user_provided' THEN ` + alias + `.phone ELSE '' END`
}

func containsAnyText(text string, keywords ...string) bool {
	normalized := strings.ToLower(strings.TrimSpace(text))
	if normalized == "" {
		return false
	}
	for _, keyword := range keywords {
		if strings.Contains(normalized, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

func appendUniqueReason(reasons []string, reason string) []string {
	for _, item := range reasons {
		if item == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func defaultText(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}

func (m *CustomerServiceModel) InitTable() error {
	if _, err := m.DB.Exec(`
CREATE TABLE IF NOT EXISTS customer_leads (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  name VARCHAR(64) NOT NULL DEFAULT '',
  phone VARCHAR(32) NOT NULL DEFAULT '',
  phone_source VARCHAR(32) NOT NULL DEFAULT 'legacy_unknown',
  phone_consent_revision BIGINT UNSIGNED NOT NULL DEFAULT 0,
  wechat VARCHAR(128) NOT NULL DEFAULT '',
  enterprise_wechat_contact VARCHAR(128) NOT NULL DEFAULT '',
  demand_summary TEXT,
  house_floors VARCHAR(64) NOT NULL DEFAULT '',
  house_style VARCHAR(64) NOT NULL DEFAULT '',
  land_width VARCHAR(64) NOT NULL DEFAULT '',
  land_depth VARCHAR(64) NOT NULL DEFAULT '',
  room_requirement VARCHAR(255) NOT NULL DEFAULT '',
  source VARCHAR(64) NOT NULL DEFAULT '',
  session_no VARCHAR(128) NOT NULL DEFAULT '',
  source_task_no VARCHAR(128) NOT NULL DEFAULT '',
  intent_level VARCHAR(32) NOT NULL DEFAULT 'medium',
  status VARCHAR(32) NOT NULL DEFAULT 'new',
  assigned_to VARCHAR(64) NOT NULL DEFAULT '',
  next_followup_at DATETIME NULL,
  remark TEXT,
  identity_type VARCHAR(32) NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  INDEX idx_user_id (user_id),
  INDEX idx_status (status),
  INDEX idx_intent_level (intent_level),
  INDEX idx_source_task_no (source_task_no),
  INDEX idx_session_no (session_no),
  INDEX idx_created_at (created_at),
  INDEX idx_identity_type (identity_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`); err != nil {
		return err
	}
	// 兼容旧库的增量列；列/索引已存在（1060/1061）是幂等升级的预期结果，跳过不记录，
	// 只有真正的结构错误才打日志，避免每次启动刷重复错误淹没排障
	for _, alter := range []string{
		`ALTER TABLE customer_leads ADD COLUMN session_no VARCHAR(128) NOT NULL DEFAULT ''`,
		`ALTER TABLE customer_leads ADD INDEX idx_session_no (session_no)`,
		`ALTER TABLE customer_leads ADD COLUMN next_followup_at DATETIME NULL`,
		`ALTER TABLE customer_leads ADD INDEX idx_next_followup_at (next_followup_at)`,
		`ALTER TABLE customer_leads ADD COLUMN phone_source VARCHAR(32) NOT NULL DEFAULT 'legacy_unknown'`,
		`ALTER TABLE customer_leads ADD COLUMN phone_consent_revision BIGINT UNSIGNED NOT NULL DEFAULT 0`,
	} {
		if _, err := m.DB.Exec(alter); err != nil && !isIdempotentAlterSkip(err) {
			log.Printf("customer_leads 增量结构检查: %v", err)
		}
	}
	if _, err := m.DB.Exec(`
CREATE TABLE IF NOT EXISTS customer_lead_followups (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  lead_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  status VARCHAR(32) NOT NULL DEFAULT 'new',
  remark TEXT,
  assigned_to VARCHAR(64) NOT NULL DEFAULT '',
  next_followup_at DATETIME NULL,
  operator_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  operator_name VARCHAR(64) NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_lead_id (lead_id),
  INDEX idx_next_followup_at (next_followup_at),
  INDEX idx_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`); err != nil {
		return err
	}
	for _, alter := range []string{
		`ALTER TABLE customer_lead_followups ADD COLUMN assigned_to VARCHAR(64) NOT NULL DEFAULT ''`,
		`ALTER TABLE customer_lead_followups ADD COLUMN next_followup_at DATETIME NULL`,
		`ALTER TABLE customer_lead_followups ADD INDEX idx_next_followup_at (next_followup_at)`,
	} {
		if _, err := m.DB.Exec(alter); err != nil && !isIdempotentAlterSkip(err) {
			log.Printf("customer_lead_followups 增量结构检查: %v", err)
		}
	}

	if _, err := m.DB.Exec(`
CREATE TABLE IF NOT EXISTS customer_service_events (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  user_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  lead_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  session_no VARCHAR(128) NOT NULL DEFAULT '',
  event_type VARCHAR(64) NOT NULL DEFAULT '',
  source VARCHAR(64) NOT NULL DEFAULT '',
  source_task_no VARCHAR(128) NOT NULL DEFAULT '',
  intent_level VARCHAR(32) NOT NULL DEFAULT 'medium',
  demand_summary TEXT,
  payload JSON NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  INDEX idx_user_id (user_id),
  INDEX idx_lead_id (lead_id),
  INDEX idx_event_type (event_type),
  INDEX idx_source_task_no (source_task_no),
  INDEX idx_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`); err != nil {
		return err
	}

	if _, err := m.DB.Exec(`
CREATE TABLE IF NOT EXISTS business_contact_consents (
  user_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
  accepted TINYINT(1) NOT NULL DEFAULT 0,
  revision BIGINT UNSIGNED NOT NULL DEFAULT 0,
  purpose VARCHAR(64) NOT NULL DEFAULT 'use_bound_phone_for_business_contact',
  consent_version VARCHAR(32) NOT NULL DEFAULT 'phone_contact_v1',
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`); err != nil {
		return err
	}

	return nil
}

func (m *CustomerServiceModel) CreateLead(input *CustomerLeadCreateInput) (int64, error) {
	if input == nil || input.UserID <= 0 {
		return m.createLeadOn(m.DB, input, false)
	}
	tx, err := m.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// Serialize first-time inserts and updates with consent changes and intent
	// conversion, including online requests that never read an account phone.
	if err := ensureBusinessContactConsentRow(tx, input.UserID); err != nil {
		return 0, err
	}
	id, err := m.createLeadOn(tx, input, false)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func normalizeCustomerLeadPhoneMetadata(input *CustomerLeadCreateInput, allowAccountBound bool) {
	if input == nil {
		return
	}
	// Only the consent-locked path can supply the account number. An
	// unavailable account callback becomes the same durable online preference.
	verifiedAccountPhone := allowAccountBound && input.PhoneSource == CustomerLeadPhoneSourceAccountBound &&
		input.PhoneConsentRevision > 0 && strings.TrimSpace(input.Phone) != ""
	if input.ContactMethod == "online" || (input.ContactMethod == "account_phone" && !verifiedAccountPhone) {
		input.Phone = ""
		input.PhoneSource = CustomerLeadPhoneSourceOnlineOnly
		input.PhoneConsentRevision = 0
		return
	}
	if strings.TrimSpace(input.Phone) == "" {
		input.PhoneSource = CustomerLeadPhoneSourceNone
		input.PhoneConsentRevision = 0
		return
	}
	switch strings.TrimSpace(input.PhoneSource) {
	case CustomerLeadPhoneSourceAccountBound:
		if !allowAccountBound {
			input.PhoneSource = CustomerLeadPhoneSourceUserProvided
		}
	case CustomerLeadPhoneSourceUserProvided:
	default:
		// Every new server-side caller that supplies a phone must deliberately use
		// the account-bound transaction below. The ordinary path therefore means
		// the user supplied the number in this request. Legacy database rows keep
		// their migration default and are never upgraded by this fallback.
		input.PhoneSource = CustomerLeadPhoneSourceUserProvided
	}
	if input.PhoneSource != CustomerLeadPhoneSourceAccountBound {
		input.PhoneConsentRevision = 0
	}
}

func (m *CustomerServiceModel) createLeadOn(db customerLeadDB, input *CustomerLeadCreateInput, allowAccountBound bool) (int64, error) {
	if input == nil {
		return 0, errors.New("customer lead input is nil")
	}
	id, err := m.findExistingLeadIDOn(db, input.UserID, input.SessionNo, input.SourceTaskNo)
	if err != nil {
		return 0, err
	}
	return m.saveLeadOn(db, input, allowAccountBound, id)
}

func (m *CustomerServiceModel) saveLeadOn(db customerLeadDB, input *CustomerLeadCreateInput, allowAccountBound bool, existingID int64) (int64, error) {
	if input.ContactMethod == "provided_phone" && strings.TrimSpace(input.Phone) == "" {
		return 0, errors.New("customer callback number is missing")
	}
	normalizeCustomerLeadPhoneMetadata(input, allowAccountBound)
	input.IntentLevel = m.AnalyzeLeadIntentFromInput(input).Level
	identityType, err := m.lookupIdentityTypeOn(db, input.UserID)
	if err != nil {
		return 0, err
	}
	if existingID > 0 {
		if err := m.updateExistingLeadOn(db, existingID, input, identityType); err != nil {
			return 0, err
		}
		return existingID, m.backfillLeadIDForEventsOn(db, existingID, input.UserID, input.SessionNo, input.SourceTaskNo)
	}
	result, err := db.Exec(`
		INSERT INTO customer_leads (
			user_id, name, phone, phone_source, phone_consent_revision, wechat, enterprise_wechat_contact, demand_summary,
			house_floors, house_style, land_width, land_depth, room_requirement,
			source, session_no, source_task_no, intent_level, status, assigned_to, remark,
			identity_type, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, NOW(), NOW())
	`,
		input.UserID,
		strings.TrimSpace(input.Name),
		strings.TrimSpace(input.Phone),
		strings.TrimSpace(input.PhoneSource),
		input.PhoneConsentRevision,
		strings.TrimSpace(input.Wechat),
		strings.TrimSpace(input.EnterpriseWechatContact),
		strings.TrimSpace(input.DemandSummary),
		strings.TrimSpace(input.HouseFloors),
		strings.TrimSpace(input.HouseStyle),
		strings.TrimSpace(input.LandWidth),
		strings.TrimSpace(input.LandDepth),
		strings.TrimSpace(input.RoomRequirement),
		strings.TrimSpace(input.Source),
		strings.TrimSpace(input.SessionNo),
		strings.TrimSpace(input.SourceTaskNo),
		NormalizeCustomerIntentLevel(input.IntentLevel),
		NormalizeCustomerLeadStatus(input.Status),
		strings.TrimSpace(input.Remark),
		identityType,
	)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, m.backfillLeadIDForEventsOn(db, id, input.UserID, input.SessionNo, input.SourceTaskNo)
}

func (m *CustomerServiceModel) lookupIdentityTypeOn(db customerLeadDB, userID int64) (string, error) {
	if userID <= 0 {
		return "", nil
	}
	var identityType string
	if err := db.QueryRow(`SELECT COALESCE(identity_type, '') FROM user_profiles WHERE user_id = ?`, userID).Scan(&identityType); err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", fmt.Errorf("读取线索账号身份 user=%d: %w", userID, err)
	}
	identityType = strings.TrimSpace(identityType)
	if identityType != "" && identityType != "乡墅业主" && !IsPartnerIdentity(identityType) {
		return "", fmt.Errorf("线索账号身份不可识别 user=%d identity=%q", userID, identityType)
	}
	return identityType, nil
}

func (m *CustomerServiceModel) AnalyzeLeadIntentFromInput(input *CustomerLeadCreateInput) CustomerIntentAnalysis {
	if input == nil {
		return CustomerIntentAnalysis{Level: CustomerIntentLevelMedium, Reasons: []string{"默认中意向"}}
	}
	score := 0
	reasons := make([]string, 0)
	text := strings.Join([]string{
		input.DemandSummary,
		input.RoomRequirement,
		input.Remark,
		input.Source,
	}, " ")

	if strings.TrimSpace(input.Phone) != "" || strings.TrimSpace(input.Wechat) != "" || strings.TrimSpace(input.EnterpriseWechatContact) != "" {
		score += 35
		reasons = appendUniqueReason(reasons, "已留下联系方式")
	}
	if strings.TrimSpace(input.SourceTaskNo) != "" {
		score += 20
		reasons = appendUniqueReason(reasons, "已关联生成方案")
	}
	if strings.TrimSpace(input.HouseFloors) != "" || strings.TrimSpace(input.LandWidth) != "" || strings.TrimSpace(input.LandDepth) != "" || strings.TrimSpace(input.RoomRequirement) != "" {
		score += 20
		reasons = appendUniqueReason(reasons, "建房需求较明确")
	}
	if containsAnyText(text, "造价", "预算", "多少钱", "价格", "施工", "落地", "施工图", "深化") {
		score += 25
		reasons = appendUniqueReason(reasons, "出现高意向关键词")
	}
	if containsCustomerLeadContactIntent(text) {
		score += 25
		reasons = appendUniqueReason(reasons, "表达明确对接或联系意向")
	}
	if containsAnyText(input.Remark, "handoff_human", "添加微信", "咨询建房顾问", "精准测算造价") {
		score += 20
		reasons = appendUniqueReason(reasons, "触发转人工或强转化动作")
	}

	level := CustomerIntentLevelLow
	if score >= 60 {
		level = CustomerIntentLevelHigh
	} else if score >= 25 {
		level = CustomerIntentLevelMedium
	}
	if normalized := NormalizeCustomerIntentLevel(input.IntentLevel); normalized == CustomerIntentLevelHigh && level != CustomerIntentLevelHigh {
		level = CustomerIntentLevelHigh
		reasons = appendUniqueReason(reasons, "前端判定高意向")
	} else if normalized == CustomerIntentLevelMedium && level == CustomerIntentLevelLow {
		level = CustomerIntentLevelMedium
		reasons = appendUniqueReason(reasons, "前端判定中意向")
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "信息较少，暂按低意向处理")
	}
	return CustomerIntentAnalysis{Level: level, Score: score, Reasons: reasons}
}

func containsCustomerLeadContactIntent(text string) bool {
	return containsAnyText(text,
		"联系我",
		"加微信",
		"留电话",
		"打电话",
		"电话联系",
		"微信联系",
		"加我",
		"对接",
		"转人工",
		"人工客服",
		"找设计师",
		"设计师联系",
		"咨询建房顾问",
		"添加微信",
	)
}

func (m *CustomerServiceModel) findExistingLeadID(userID int64, sessionNo, sourceTaskNo string) (int64, error) {
	return m.findExistingLeadIDOn(m.DB, userID, sessionNo, sourceTaskNo)
}

func (m *CustomerServiceModel) findExistingLeadIDOn(db customerLeadDB, userID int64, sessionNo, sourceTaskNo string) (int64, error) {
	if userID <= 0 {
		return 0, nil
	}
	if strings.TrimSpace(sessionNo) != "" || strings.TrimSpace(sourceTaskNo) != "" {
		id, err := m.findEventLeadIDOn(db, userID, sessionNo, sourceTaskNo)
		if err != nil || id != 0 {
			return id, err
		}
	}
	return m.findLatestOpenLeadIDOn(db, userID)
}

// A new conversation may be recorded before its lead is created. Leave its
// events unassigned so CreateLead can backfill the matching session or task.
func (m *CustomerServiceModel) findEventLeadIDOn(db customerLeadDB, userID int64, sessionNo, sourceTaskNo string) (int64, error) {
	trimmedSessionNo := strings.TrimSpace(sessionNo)
	trimmedTaskNo := strings.TrimSpace(sourceTaskNo)
	if userID <= 0 {
		return 0, nil
	}
	if trimmedSessionNo == "" && trimmedTaskNo == "" {
		return m.findLatestOpenLeadIDOn(db, userID)
	}
	where := []string{"user_id = ?", "COALESCE(source,'') <> ?"}
	args := []interface{}{userID, DesignerConsultationSource}
	if trimmedTaskNo != "" {
		where = append(where, "source_task_no = ?")
		args = append(args, trimmedTaskNo)
	} else {
		where = append(where, "session_no = ?")
		args = append(args, trimmedSessionNo)
	}
	var id int64
	err := db.QueryRow(`
		SELECT id FROM customer_leads
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY id DESC
		LIMIT 1
	`, args...).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

func (m *CustomerServiceModel) findLatestOpenLeadID(userID int64) (int64, error) {
	return m.findLatestOpenLeadIDOn(m.DB, userID)
}

func (m *CustomerServiceModel) findLatestOpenLeadIDOn(db customerLeadDB, userID int64) (int64, error) {
	var id int64
	err := db.QueryRow(`
		SELECT id FROM customer_leads
		WHERE user_id = ?
		  AND COALESCE(source,'') <> ? AND status IN ('new', 'contacted')
		ORDER BY updated_at DESC, id DESC
		LIMIT 1
	`, userID, DesignerConsultationSource).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// FindLatestOpenLeadID exposes the dedupe lookup for management-side lead
// conversion: callers convert a tracking visitor, not a fresh form submit, and
// must attach evidence to the existing open lead instead of creating a second one.
func (m *CustomerServiceModel) FindLatestOpenLeadID(userID int64) (int64, error) {
	return m.findLatestOpenLeadID(userID)
}

// HasLeadUsers reports which accounts have ever produced a lead row, for
// channel reporting only. Any status counts: a converted or invalid history is
// still a realized sales touch, not a prospect waiting to be surfaced.
func (m *CustomerServiceModel) HasLeadUsers(userIDs []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(userIDs) == 0 || m.DB == nil {
		return out, nil
	}
	if len(userIDs) > 200 {
		return nil, fmt.Errorf("lead user batch exceeds read bound")
	}
	unique := map[int64]bool{}
	args := make([]interface{}, 0, len(userIDs))
	placeholders := make([]string, 0, len(userIDs))
	for _, id := range userIDs {
		if id <= 0 || unique[id] {
			continue
		}
		unique[id] = true
		args = append(args, id)
		placeholders = append(placeholders, "?")
	}
	if len(args) == 0 {
		return out, nil
	}
	rows, err := m.DB.Query(`SELECT DISTINCT user_id FROM customer_leads WHERE user_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (m *CustomerServiceModel) updateExistingLead(id int64, input *CustomerLeadCreateInput) error {
	identityType, err := m.lookupIdentityTypeOn(m.DB, input.UserID)
	if err != nil {
		return err
	}
	return m.updateExistingLeadOn(m.DB, id, input, identityType)
}

func (m *CustomerServiceModel) updateExistingLeadOn(db customerLeadDB, id int64, input *CustomerLeadCreateInput, identityType string) error {
	if err := updateLeadPhoneOn(db, id, input); err != nil {
		return err
	}
	_, err := db.Exec(`
		UPDATE customer_leads
		SET name = IF(? = '', name, ?),
		    wechat = IF(? = '', wechat, ?),
		    enterprise_wechat_contact = IF(? = '', enterprise_wechat_contact, ?),
		    demand_summary = IF(? = '', demand_summary, ?),
		    house_floors = IF(? = '', house_floors, ?),
		    house_style = IF(? = '', house_style, ?),
		    land_width = IF(? = '', land_width, ?),
		    land_depth = IF(? = '', land_depth, ?),
		    room_requirement = IF(? = '', room_requirement, ?),
		    source = IF(? = '', source, ?),
		    session_no = IF(? = '', session_no, ?),
		    source_task_no = IF(? = '', source_task_no, ?),
		    intent_level = ?,
		    status = CASE WHEN status IN ('contacted', 'converted', 'invalid') THEN status ELSE ? END,
		    remark = IF(? = '', remark, ?),
		    identity_type = IF(? = '', identity_type, ?),
		    updated_at = NOW()
		WHERE id = ?
	`,
		strings.TrimSpace(input.Name), strings.TrimSpace(input.Name),
		strings.TrimSpace(input.Wechat), strings.TrimSpace(input.Wechat),
		strings.TrimSpace(input.EnterpriseWechatContact), strings.TrimSpace(input.EnterpriseWechatContact),
		strings.TrimSpace(input.DemandSummary), strings.TrimSpace(input.DemandSummary),
		strings.TrimSpace(input.HouseFloors), strings.TrimSpace(input.HouseFloors),
		strings.TrimSpace(input.HouseStyle), strings.TrimSpace(input.HouseStyle),
		strings.TrimSpace(input.LandWidth), strings.TrimSpace(input.LandWidth),
		strings.TrimSpace(input.LandDepth), strings.TrimSpace(input.LandDepth),
		strings.TrimSpace(input.RoomRequirement), strings.TrimSpace(input.RoomRequirement),
		strings.TrimSpace(input.Source), strings.TrimSpace(input.Source),
		strings.TrimSpace(input.SessionNo), strings.TrimSpace(input.SessionNo),
		strings.TrimSpace(input.SourceTaskNo), strings.TrimSpace(input.SourceTaskNo),
		NormalizeCustomerIntentLevel(input.IntentLevel),
		NormalizeCustomerLeadStatus(input.Status),
		strings.TrimSpace(input.Remark), strings.TrimSpace(input.Remark),
		identityType, identityType,
		id,
	)
	return err
}

const mayEnrichAccountPhoneSQL = `phone_source <> 'online_only' AND (phone = '' OR phone_source IN ('none', 'account_bound', 'legacy_unknown'))`

func updateLeadPhoneOn(db customerLeadDB, id int64, input *CustomerLeadCreateInput) error {
	phone := strings.TrimSpace(input.Phone)
	explicit := input.ContactMethod == "online" || input.ContactMethod == "provided_phone" || input.ContactMethod == "account_phone"
	if !explicit && phone == "" {
		return nil
	}
	query := `UPDATE customer_leads SET phone = ?, phone_source = ?, phone_consent_revision = ? WHERE id = ?`
	if !explicit {
		// Ordinary drafts and sales conversion may enrich an older open lead.
		// Only another deliberate consultation can reopen phone follow-up.
		if input.PhoneSource == CustomerLeadPhoneSourceUserProvided {
			// An autosave can repeat a previously typed number after the customer
			// selected a different callback. Preserve the selected number and its
			// export restrictions until the next explicit request.
			query += ` AND phone_source <> 'online_only' AND (phone = '' OR phone_source IN ('none', 'legacy_unknown'))`
		} else {
			query += ` AND ` + mayEnrichAccountPhoneSQL
		}
	}
	_, err := db.Exec(query, phone, input.PhoneSource, input.PhoneConsentRevision, id)
	return err
}

var ErrCustomerEventLeadUnavailable = errors.New("customer event lead is unavailable")

func (m *CustomerServiceModel) CreateEvent(input *CustomerServiceEventCreateInput) (int64, error) {
	if input == nil {
		return 0, errors.New("customer service event input is nil")
	}
	if input.LeadID < 0 {
		return 0, ErrCustomerEventLeadUnavailable
	}
	if input.UserID <= 0 || input.LeadID > 0 {
		return m.createEventOn(m.DB, input)
	}
	// CreateLead uses the same per-customer lock: either it backfills this
	// event or this transaction sees the lead it just created.
	tx, err := m.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := ensureBusinessContactConsentRow(tx, input.UserID); err != nil {
		return 0, err
	}
	id, err := m.createEventOn(tx, input)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func (m *CustomerServiceModel) createEventOn(db customerLeadDB, input *CustomerServiceEventCreateInput) (int64, error) {
	leadID := input.LeadID
	if leadID <= 0 {
		if existingID, err := m.findEventLeadIDOn(db, input.UserID, input.SessionNo, input.SourceTaskNo); err != nil {
			return 0, err
		} else if existingID > 0 {
			leadID = existingID
		}
	}
	payload, err := marshalCustomerServicePayload(input.Payload)
	if err != nil {
		return 0, err
	}
	result, err := db.Exec(`
		INSERT INTO customer_service_events (
			user_id, lead_id, session_no, event_type, source, source_task_no,
			intent_level, demand_summary, payload, created_at
		) SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, NOW() FROM DUAL
		  WHERE ? = 0 OR EXISTS (SELECT 1 FROM customer_leads WHERE id = ? AND user_id = ? AND user_id > 0)
		`,
		input.UserID,
		leadID,
		strings.TrimSpace(input.SessionNo),
		strings.TrimSpace(input.EventType),
		strings.TrimSpace(input.Source),
		strings.TrimSpace(input.SourceTaskNo),
		NormalizeCustomerIntentLevel(input.IntentLevel),
		strings.TrimSpace(input.DemandSummary),
		payload, leadID, leadID, input.UserID,
	)
	if err != nil {
		return 0, fmt.Errorf("insert customer service event: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, ErrCustomerEventLeadUnavailable
	}
	return result.LastInsertId()
}

func (m *CustomerServiceModel) backfillLeadIDForEvents(leadID int64, userID int64, sessionNo, sourceTaskNo string) error {
	return m.backfillLeadIDForEventsOn(m.DB, leadID, userID, sessionNo, sourceTaskNo)
}

func (m *CustomerServiceModel) backfillLeadIDForEventsOn(db customerLeadDB, leadID int64, userID int64, sessionNo, sourceTaskNo string) error {
	if leadID <= 0 || userID <= 0 {
		return nil
	}
	trimmedSessionNo := strings.TrimSpace(sessionNo)
	trimmedTaskNo := strings.TrimSpace(sourceTaskNo)
	where := []string{"user_id = ?", "lead_id = 0"}
	args := []interface{}{userID}
	if trimmedTaskNo != "" {
		where = append(where, "source_task_no = ?")
		args = append(args, trimmedTaskNo)
	} else if trimmedSessionNo != "" {
		where = append(where, "session_no = ?")
		args = append(args, trimmedSessionNo)
	} else {
		return nil
	}
	args = append([]interface{}{leadID}, args...)
	_, err := db.Exec(`
		UPDATE customer_service_events
		SET lead_id = ?
		WHERE `+strings.Join(where, " AND "), args...)
	return err
}

func (m *CustomerServiceModel) ListLeads(params CustomerLeadListParams) ([]*CustomerLead, int64, error) {
	limit := params.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	offset := params.Offset
	if offset < 0 {
		offset = 0
	}

	where := []string{"1=1"}
	args := make([]interface{}, 0)
	if keyword := strings.TrimSpace(params.Keyword); keyword != "" {
		likeKeyword := "%" + keyword + "%"
		where = append(where, `(name LIKE ? OR `+CustomerLeadVisiblePhoneSQL("customer_leads")+` LIKE ? OR wechat LIKE ? OR enterprise_wechat_contact LIKE ? OR demand_summary LIKE ? OR source_task_no LIKE ?)`)
		args = append(args, likeKeyword, likeKeyword, likeKeyword, likeKeyword, likeKeyword, likeKeyword)
	}
	if params.UserID > 0 {
		where = append(where, `user_id = ?`)
		args = append(args, params.UserID)
	}
	if status := strings.TrimSpace(params.Status); status != "" && status != "all" {
		where = append(where, `status = ?`)
		args = append(args, NormalizeCustomerLeadStatus(status))
	}
	if level := strings.TrimSpace(params.IntentLevel); level != "" && level != "all" {
		where = append(where, `intent_level = ?`)
		args = append(args, NormalizeCustomerIntentLevel(level))
	}
	if source := strings.TrimSpace(params.Source); source != "" && source != "all" {
		where = append(where, `source = ?`)
		args = append(args, source)
	}
	if assignedTo := strings.TrimSpace(params.AssignedTo); assignedTo != "" && assignedTo != "all" {
		if assignedTo == "unassigned" {
			where = append(where, `assigned_to = ''`)
		} else {
			where = append(where, `assigned_to = ?`)
			args = append(args, assignedTo)
		}
	}
	switch strings.TrimSpace(params.LeadType) {
	case CustomerLeadTypeSales:
		where = append(where, leadSalesCond)
	case CustomerLeadTypePartner:
		where = append(where, leadPartnerCond)
	case CustomerLeadTypeIdentityPending:
		where = append(where, `identity_type = ''`)
	}
	switch strings.TrimSpace(params.Queue) {
	case "todo":
		where = append(where, leadQueueTodoCond)
	case "today":
		where = append(where, leadQueueTodayCond)
	case "high":
		where = append(where, leadQueueHighCond)
	case "overdue":
		where = append(where, leadQueueOverdueCond)
	case "unassigned":
		where = append(where, leadQueueUnassignedCond)
	case "partner":
		where = append(where, leadQueuePartnerCond)
	case "identity_pending":
		where = append(where, leadQueueIdentityPendCond)
	}

	whereSQL := strings.Join(where, " AND ")
	groupByUser := strings.EqualFold(strings.TrimSpace(params.Dedupe), "user")
	var total int64
	countSQL := `SELECT COUNT(*) FROM customer_leads WHERE ` + whereSQL
	if groupByUser {
		countSQL = `SELECT COUNT(DISTINCT CASE WHEN user_id > 0 THEN CONCAT('u', user_id) ELSE CONCAT('l', id) END) FROM customer_leads WHERE ` + whereSQL
	}
	if err := m.DB.QueryRow(countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := `
		SELECT id, user_id, name, phone, phone_source, phone_consent_revision, wechat, enterprise_wechat_contact,
		       COALESCE(demand_summary, ''), house_floors, house_style, land_width, land_depth,
		       room_requirement, source, session_no, source_task_no, intent_level, status, assigned_to, next_followup_at,
		       COALESCE(remark, ''), identity_type, created_at, updated_at,
		       COALESCE((SELECT MAX(e.created_at) FROM customer_service_events e
		                 WHERE e.lead_id = customer_leads.id AND e.user_id = customer_leads.user_id AND e.event_type = 'lead_submit'), created_at) AS last_submitted_at
		FROM customer_leads
		WHERE ` + whereSQL + `
		ORDER BY CASE status WHEN 'new' THEN 1 WHEN 'contacted' THEN 2 WHEN 'converted' THEN 3 WHEN 'invalid' THEN 4 ELSE 99 END, FIELD(intent_level, 'high', 'medium', 'low'), last_submitted_at DESC
		LIMIT ? OFFSET ?`
	if groupByUser {
		// 同一小程序用户只保留最近一条线索；user_id=0 的匿名线索仍一条一行。
		// 先算 last_submitted_at，再用窗口函数挑每组最新一条并计数。
		query = `
		SELECT id, user_id, name, phone, phone_source, phone_consent_revision, wechat, enterprise_wechat_contact,
		       COALESCE(demand_summary, ''), house_floors, house_style, land_width, land_depth,
		       room_requirement, source, session_no, source_task_no, intent_level, status, assigned_to, next_followup_at,
		       COALESCE(remark, ''), identity_type, created_at, updated_at, last_submitted_at, submission_count
		FROM (
		    SELECT base.*,
		           ROW_NUMBER() OVER (
		               PARTITION BY CASE WHEN base.user_id > 0 THEN CONCAT('u', base.user_id) ELSE CONCAT('l', base.id) END
		               ORDER BY base.last_submitted_at DESC, base.id DESC
		           ) AS rn,
		           COUNT(*) OVER (
		               PARTITION BY CASE WHEN base.user_id > 0 THEN CONCAT('u', base.user_id) ELSE CONCAT('l', base.id) END
		           ) AS submission_count
		    FROM (
		        SELECT customer_leads.*,
		               COALESCE((SELECT MAX(e.created_at) FROM customer_service_events e
		                         WHERE e.lead_id = customer_leads.id AND e.user_id = customer_leads.user_id AND e.event_type = 'lead_submit'), created_at) AS last_submitted_at
		        FROM customer_leads
		        WHERE ` + whereSQL + `
		    ) base
		) t
		WHERE rn = 1
		ORDER BY CASE status WHEN 'new' THEN 1 WHEN 'contacted' THEN 2 WHEN 'converted' THEN 3 WHEN 'invalid' THEN 4 ELSE 99 END, FIELD(intent_level, 'high', 'medium', 'low'), last_submitted_at DESC
		LIMIT ? OFFSET ?`
	}
	queryArgs := append(append([]interface{}{}, args...), limit, offset)
	rows, err := m.DB.Query(query, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	list := make([]*CustomerLead, 0, limit)
	for rows.Next() {
		item := &CustomerLead{}
		var nextFollowupAt, lastSubmittedAt sql.NullTime
		dest := []interface{}{
			&item.ID,
			&item.UserID,
			&item.Name,
			&item.Phone,
			&item.PhoneSource,
			&item.PhoneConsentRevision,
			&item.Wechat,
			&item.EnterpriseWechatContact,
			&item.DemandSummary,
			&item.HouseFloors,
			&item.HouseStyle,
			&item.LandWidth,
			&item.LandDepth,
			&item.RoomRequirement,
			&item.Source,
			&item.SessionNo,
			&item.SourceTaskNo,
			&item.IntentLevel,
			&item.Status,
			&item.AssignedTo,
			&nextFollowupAt,
			&item.Remark,
			&item.IdentityType,
			&item.CreatedAt,
			&item.UpdatedAt,
			&lastSubmittedAt,
		}
		if groupByUser {
			dest = append(dest, &item.SubmissionCount)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, 0, err
		}
		if nextFollowupAt.Valid {
			item.NextFollowupAt = &nextFollowupAt.Time
		}
		if lastSubmittedAt.Valid {
			item.LastSubmittedAt = &lastSubmittedAt.Time
		}
		item.LeadType = CustomerLeadTypeOf(item.IdentityType)
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	rows.Close()
	m.applyLeadPhoneVisibility(list)
	m.attachLeadCustomerIDs(list)
	return list, total, nil
}

// customerLeadDB 是 *sql.DB 与 *sql.Tx 共有的最小写事务接口，
// 用于把"更新线索 + 写跟进"放进同一事务。
type customerLeadDB interface {
	Exec(query string, args ...interface{}) (sql.Result, error)
	QueryRow(query string, args ...interface{}) *sql.Row
}

func (m *CustomerServiceModel) GetLead(id int64) (*CustomerLead, error) {
	item, err := scanCustomerLeadRow(m.DB.QueryRow(`
		SELECT id, user_id, name, phone, phone_source, phone_consent_revision, wechat, enterprise_wechat_contact,
		       COALESCE(demand_summary, ''), house_floors, house_style, land_width, land_depth,
		       room_requirement, source, session_no, source_task_no, intent_level, status, assigned_to, next_followup_at,
		       COALESCE(remark, ''), identity_type, created_at, updated_at
		FROM customer_leads
		WHERE id = ?
	`, id))
	if err != nil {
		return nil, err
	}
	m.applyLeadPhoneVisibility([]*CustomerLead{item})
	m.attachLeadCustomerIDs([]*CustomerLead{item})
	return item, nil
}

func (m *CustomerServiceModel) applyLeadPhoneVisibility(list []*CustomerLead) {
	if m == nil || m.DB == nil || len(list) == 0 {
		return
	}
	userIDs := make([]int64, 0, len(list))
	seen := map[int64]bool{}
	for _, item := range list {
		if item == nil || item.PhoneSource != CustomerLeadPhoneSourceAccountBound || item.UserID <= 0 || seen[item.UserID] {
			continue
		}
		seen[item.UserID] = true
		userIDs = append(userIDs, item.UserID)
	}
	states := map[int64]businessContactConsentState{}
	if len(userIDs) > 0 {
		placeholders := make([]string, len(userIDs))
		args := make([]interface{}, len(userIDs))
		for i, userID := range userIDs {
			placeholders[i] = "?"
			args[i] = userID
		}
		rows, err := m.DB.Query(`
			SELECT user_id, accepted, revision, purpose, consent_version
			FROM business_contact_consents
			WHERE user_id IN (`+strings.Join(placeholders, ",")+`)
		`, args...)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var userID int64
				var state businessContactConsentState
				if rows.Scan(&userID, &state.Accepted, &state.Revision, &state.Purpose, &state.Version) == nil {
					states[userID] = state
				}
			}
		}
	}
	for _, item := range list {
		if item == nil || strings.TrimSpace(item.Phone) == "" {
			continue
		}
		if customerLeadPhoneVisible(item, states[item.UserID]) {
			continue
		}
		// Preserve the durable value for audit/migration, but do not expose an
		// unknown, revoked or stale account-derived phone to CRM callers.
		item.Phone = ""
	}
}

func customerLeadPhoneVisible(item *CustomerLead, state businessContactConsentState) bool {
	if item == nil || strings.TrimSpace(item.Phone) == "" {
		return false
	}
	if item.PhoneSource == CustomerLeadPhoneSourceUserProvided {
		return true
	}
	return item.PhoneSource == CustomerLeadPhoneSourceAccountBound &&
		validBusinessContactConsent(state) &&
		state.Revision == item.PhoneConsentRevision
}

func redactLeadPhoneOn(db customerLeadDB, item *CustomerLead) {
	if item == nil || strings.TrimSpace(item.Phone) == "" || item.PhoneSource == CustomerLeadPhoneSourceUserProvided {
		return
	}
	var state businessContactConsentState
	if item.PhoneSource == CustomerLeadPhoneSourceAccountBound && item.UserID > 0 {
		_ = db.QueryRow(`
			SELECT accepted, revision, purpose, consent_version
			FROM business_contact_consents
			WHERE user_id = ?
		`, item.UserID).Scan(&state.Accepted, &state.Revision, &state.Purpose, &state.Version)
	}
	if !customerLeadPhoneVisible(item, state) {
		item.Phone = ""
	}
}

// attachLeadCustomerIDs 补上「线索 → 客户档案」的客户 ID。
// 交付表只在启用客户管理并完成同步后才有数据；表不存在或未同步时保持为空，
// 不阻断线索列表本身，前端会回退到客户列表。
func (m *CustomerServiceModel) attachLeadCustomerIDs(list []*CustomerLead) {
	if m == nil || m.DB == nil || len(list) == 0 {
		return
	}
	placeholders := make([]string, 0, len(list))
	args := make([]interface{}, 0, len(list))
	for _, item := range list {
		if item == nil || item.ID <= 0 {
			continue
		}
		placeholders = append(placeholders, "?")
		args = append(args, item.ID)
	}
	if len(args) == 0 {
		return
	}
	rows, err := m.DB.Query(`SELECT lead_id, customer_id FROM customer_lead_crm_delivery WHERE lead_id IN (`+strings.Join(placeholders, ",")+`) AND customer_id <> ''`, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	byLead := make(map[int64]string, len(args))
	for rows.Next() {
		var leadID int64
		var customerID string
		if rows.Scan(&leadID, &customerID) == nil {
			byLead[leadID] = customerID
		}
	}
	for _, item := range list {
		if item != nil {
			item.CustomerID = byLead[item.ID]
		}
	}
}

func scanCustomerLeadRow(row *sql.Row) (*CustomerLead, error) {
	item := &CustomerLead{}
	var nextFollowupAt sql.NullTime
	err := row.Scan(
		&item.ID,
		&item.UserID,
		&item.Name,
		&item.Phone,
		&item.PhoneSource,
		&item.PhoneConsentRevision,
		&item.Wechat,
		&item.EnterpriseWechatContact,
		&item.DemandSummary,
		&item.HouseFloors,
		&item.HouseStyle,
		&item.LandWidth,
		&item.LandDepth,
		&item.RoomRequirement,
		&item.Source,
		&item.SessionNo,
		&item.SourceTaskNo,
		&item.IntentLevel,
		&item.Status,
		&item.AssignedTo,
		&nextFollowupAt,
		&item.Remark,
		&item.IdentityType,
		&item.CreatedAt,
		&item.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if nextFollowupAt.Valid {
		item.NextFollowupAt = &nextFollowupAt.Time
	}
	item.LeadType = CustomerLeadTypeOf(item.IdentityType)
	return item, nil
}

func (m *CustomerServiceModel) ListEventsForLead(lead *CustomerLead, limit int) ([]*CustomerServiceEvent, error) {
	if lead == nil || lead.ID <= 0 {
		return []*CustomerServiceEvent{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	query := `
		SELECT id, user_id, lead_id, session_no, event_type, source, source_task_no,
		       intent_level, COALESCE(demand_summary, ''), COALESCE(CAST(payload AS CHAR), ''), created_at
		FROM customer_service_events
		WHERE lead_id = ? AND user_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ?`
	args := []interface{}{lead.ID, lead.UserID, limit}
	rows, err := m.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events, err := scanCustomerServiceEvents(rows)
	if err != nil {
		return nil, err
	}
	// 复用旧线索时先取最近的事件，时间线仍按从早到晚展示。
	slices.Reverse(events)
	return events, nil
}

func scanCustomerServiceEvents(rows *sql.Rows) ([]*CustomerServiceEvent, error) {
	events := make([]*CustomerServiceEvent, 0)
	for rows.Next() {
		item := &CustomerServiceEvent{}
		var payloadRaw string
		if err := rows.Scan(
			&item.ID,
			&item.UserID,
			&item.LeadID,
			&item.SessionNo,
			&item.EventType,
			&item.Source,
			&item.SourceTaskNo,
			&item.IntentLevel,
			&item.DemandSummary,
			&payloadRaw,
			&item.CreatedAt,
		); err != nil {
			return nil, err
		}
		item.Payload = unmarshalCustomerServicePayload(payloadRaw)
		events = append(events, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func (m *CustomerServiceModel) CreateFollowup(input *CustomerLeadFollowupCreateInput) (int64, error) {
	return m.createFollowupOn(m.DB, input)
}

func (m *CustomerServiceModel) createFollowupOn(db customerLeadDB, input *CustomerLeadFollowupCreateInput) (int64, error) {
	if input == nil || input.LeadID <= 0 {
		return 0, ErrInvalidCustomerLeadID
	}
	status := NormalizeCustomerLeadStatus(input.Status)
	remark := strings.TrimSpace(input.Remark)
	if remark != "" {
		result, err := db.Exec(`
			INSERT INTO customer_lead_followups (lead_id, status, remark, assigned_to, next_followup_at, operator_id, operator_name, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, NOW())
		`, input.LeadID, status, remark, strings.TrimSpace(input.AssignedTo), input.NextFollowupAt, input.OperatorID, strings.TrimSpace(input.OperatorName))
		if err != nil {
			return 0, err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return 0, err
		}
		return id, nil
	}
	return 0, nil
}

func (m *CustomerServiceModel) ListFollowups(leadID int64) ([]*CustomerLeadFollowup, error) {
	if leadID <= 0 {
		return []*CustomerLeadFollowup{}, nil
	}
	rows, err := m.DB.Query(`
		SELECT id, lead_id, status, COALESCE(remark, ''), assigned_to, next_followup_at, operator_id, operator_name, created_at
		FROM customer_lead_followups
		WHERE lead_id = ?
		ORDER BY created_at DESC, id DESC
	`, leadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]*CustomerLeadFollowup, 0)
	for rows.Next() {
		item := &CustomerLeadFollowup{}
		var nextFollowupAt sql.NullTime
		if err := rows.Scan(
			&item.ID,
			&item.LeadID,
			&item.Status,
			&item.Remark,
			&item.AssignedTo,
			&nextFollowupAt,
			&item.OperatorID,
			&item.OperatorName,
			&item.CreatedAt,
		); err != nil {
			return nil, err
		}
		if nextFollowupAt.Valid {
			item.NextFollowupAt = &nextFollowupAt.Time
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

func (m *CustomerServiceModel) BuildLeadSummary(lead *CustomerLead, events []*CustomerServiceEvent, followups []*CustomerLeadFollowup) string {
	if lead == nil {
		return "暂无客户摘要。"
	}
	parts := make([]string, 0)
	name := strings.TrimSpace(lead.Name)
	if name == "" {
		if lead.UserID > 0 {
			name = "用户" + strconv.FormatInt(lead.UserID, 10)
		} else {
			name = "匿名用户"
		}
	}
	parts = append(parts, name+"来自"+defaultText(lead.Source, "未知来源"))
	if strings.TrimSpace(lead.SourceTaskNo) != "" {
		parts = append(parts, "已关联任务号 "+strings.TrimSpace(lead.SourceTaskNo))
	}
	demand := strings.TrimSpace(lead.DemandSummary)
	if demand != "" {
		parts = append(parts, "需求："+demand)
	}
	buildingParts := []string{}
	if strings.TrimSpace(lead.HouseFloors) != "" {
		buildingParts = append(buildingParts, lead.HouseFloors)
	}
	if strings.TrimSpace(lead.HouseStyle) != "" {
		buildingParts = append(buildingParts, lead.HouseStyle)
	}
	if strings.TrimSpace(lead.LandWidth) != "" || strings.TrimSpace(lead.LandDepth) != "" {
		buildingParts = append(buildingParts, "宅基地"+strings.TrimSpace(lead.LandWidth)+"x"+strings.TrimSpace(lead.LandDepth))
	}
	if strings.TrimSpace(lead.RoomRequirement) != "" {
		buildingParts = append(buildingParts, lead.RoomRequirement)
	}
	if len(buildingParts) > 0 {
		parts = append(parts, "建房信息："+strings.Join(buildingParts, "，"))
	}
	contactParts := []string{}
	if strings.TrimSpace(lead.Phone) != "" {
		contactParts = append(contactParts, "电话")
	}
	if strings.TrimSpace(lead.Wechat) != "" {
		contactParts = append(contactParts, "微信")
	}
	if strings.TrimSpace(lead.EnterpriseWechatContact) != "" {
		contactParts = append(contactParts, "企微")
	}
	if len(contactParts) > 0 {
		parts = append(parts, "已留"+strings.Join(contactParts, "/"))
	}
	if len(events) > 0 {
		parts = append(parts, "累计客服事件 "+strconv.Itoa(len(events))+" 条，最近事件为 "+defaultText(events[len(events)-1].EventType, "未知事件"))
	}
	if len(followups) > 0 {
		parts = append(parts, "最近跟进："+strings.TrimSpace(followups[0].Remark))
	}
	return strings.Join(parts, "；") + "。"
}

func (m *CustomerServiceModel) Overview() (*CustomerLeadOverview, error) {
	overview := &CustomerLeadOverview{}
	query := `
		SELECT
			COUNT(*) AS total_count,
			COALESCE(SUM(CASE WHEN status = 'new' AND ` + leadSalesCond + ` THEN 1 ELSE 0 END), 0) AS new_count,
			COALESCE(SUM(CASE WHEN status = 'contacted' AND ` + leadSalesCond + ` THEN 1 ELSE 0 END), 0) AS contacted_count,
			COALESCE(SUM(CASE WHEN intent_level = 'high' AND ` + leadSalesCond + ` THEN 1 ELSE 0 END), 0) AS high_intent_count,
			COALESCE(SUM(CASE WHEN status = 'converted' AND ` + leadSalesCond + ` THEN 1 ELSE 0 END), 0) AS converted_count,
			COALESCE(SUM(CASE WHEN ` + leadQueueTodayCond + ` THEN 1 ELSE 0 END), 0) AS today_new_count,
			COALESCE(SUM(CASE WHEN ` + leadQueueTodoCond + ` THEN 1 ELSE 0 END), 0) AS todo_count,
			COALESCE(SUM(CASE WHEN ` + leadQueueOverdueCond + ` THEN 1 ELSE 0 END), 0) AS overdue_count,
			COALESCE(SUM(CASE WHEN ` + leadQueueHighCond + ` THEN 1 ELSE 0 END), 0) AS high_todo_count,
			COALESCE(SUM(CASE WHEN ` + leadQueueUnassignedCond + ` THEN 1 ELSE 0 END), 0) AS unassigned_count,
			COALESCE(SUM(CASE WHEN status = 'invalid' AND ` + leadSalesCond + ` THEN 1 ELSE 0 END), 0) AS invalid_count,
			COALESCE(SUM(CASE WHEN ` + leadQueuePartnerCond + ` THEN 1 ELSE 0 END), 0) AS partner_todo_count,
			COALESCE(SUM(CASE WHEN ` + leadPartnerCond + ` THEN 1 ELSE 0 END), 0) AS partner_count,
			COALESCE(SUM(CASE WHEN ` + leadQueueIdentityPendCond + ` THEN 1 ELSE 0 END), 0) AS identity_pending_count
		FROM customer_leads`
	if err := m.DB.QueryRow(query).Scan(
		&overview.TotalCount,
		&overview.NewCount,
		&overview.ContactedCount,
		&overview.HighIntentCount,
		&overview.ConvertedCount,
		&overview.TodayNewCount,
		&overview.TodoCount,
		&overview.OverdueCount,
		&overview.HighTodoCount,
		&overview.UnassignedCount,
		&overview.InvalidCount,
		&overview.PartnerTodoCount,
		&overview.PartnerCount,
		&overview.IdentityPendingCount,
	); err != nil {
		return nil, err
	}
	return overview, nil
}

// customerFunnelStepKeys 是漏斗各层的事件类型，顺序即展示顺序。
var customerFunnelStepKeys = []string{
	"welcome_shown",
	"structured_requirement_collected",
	"generate_click",
	"human_handoff_triggered",
	"lead_submit",
}

var customerFunnelStepLabels = map[string]string{
	"welcome_shown":                    "进入客服",
	"structured_requirement_collected": "完成需求采集",
	"generate_click":                   "点击生成方案",
	"human_handoff_triggered":          "转人工承接",
	"lead_submit":                      "提交线索",
	"converted":                        "已成交",
}

// customerFunnelCounts 是漏斗 SQL 的原始结果。
// 进入客服拆成登录人数与匿名会话数：匿名用户没有账号，只能按会话计。
type customerFunnelCounts struct {
	EnteredUsers      int64
	AnonymousSessions int64
	Steps             map[string]int64
	Converted         int64
}

// buildCustomerFunnel 把原始计数组装成漏斗：每层都是"人"，转化率相对第一层。
func buildCustomerFunnel(counts customerFunnelCounts) []CustomerFunnelMetric {
	base := counts.EnteredUsers + counts.AnonymousSessions
	rateOf := func(count int64) float64 {
		if base <= 0 {
			return 0
		}
		return float64(count) * 100 / float64(base)
	}
	metrics := make([]CustomerFunnelMetric, 0, len(customerFunnelStepKeys)+1)
	for index, key := range customerFunnelStepKeys {
		metric := CustomerFunnelMetric{Key: key, Label: customerFunnelStepLabels[key], Count: counts.Steps[key]}
		if index == 0 {
			metric.Count = base
			metric.AnonymousSessions = counts.AnonymousSessions
		}
		metric.ConversionRate = rateOf(metric.Count)
		metrics = append(metrics, metric)
	}
	return append(metrics, CustomerFunnelMetric{
		Key:            "converted",
		Label:          customerFunnelStepLabels["converted"],
		Count:          counts.Converted,
		ConversionRate: rateOf(counts.Converted),
	})
}

// FunnelMetrics computes the service funnel inside an optional [start,end)
// window (zero values mean all time). Every layer counts people:
//   - 进入客服: logged-in accounts + anonymous sessions (no account to dedupe);
//   - later layers require login, so they dedupe by account;
//   - 提交线索 counts accounts with a lead_submit event in the window. A repeat
//     submission updates the account's open lead instead of inserting one, so
//     counting customer_leads by created_at showed 0 for returning customers.
func (m *CustomerServiceModel) FunnelMetrics(start, end time.Time) ([]CustomerFunnelMetric, error) {
	timeCond, timeArgs := "", []interface{}{}
	if !start.IsZero() {
		timeCond = " AND created_at >= ?"
		timeArgs = append(timeArgs, start)
	}
	if !end.IsZero() {
		timeCond += " AND created_at < ?"
		timeArgs = append(timeArgs, end)
	}
	counts := customerFunnelCounts{Steps: map[string]int64{}}
	if err := m.DB.QueryRow(`
		SELECT COUNT(DISTINCT CASE WHEN user_id > 0 THEN user_id END),
		       COUNT(DISTINCT CASE WHEN user_id = 0 THEN session_no END)
		FROM customer_service_events
		WHERE event_type = 'welcome_shown'`+timeCond, timeArgs...).Scan(&counts.EnteredUsers, &counts.AnonymousSessions); err != nil {
		return nil, fmt.Errorf("count funnel entries: %w", err)
	}

	rows, err := m.DB.Query(`
		SELECT event_type, COUNT(DISTINCT user_id) AS count
		FROM customer_service_events
		WHERE event_type IN ('structured_requirement_collected', 'generate_click', 'human_handoff_triggered') AND user_id > 0`+timeCond+`
		GROUP BY event_type
	`, timeArgs...)
	if err != nil {
		return nil, fmt.Errorf("count funnel steps: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var count int64
		if err := rows.Scan(&key, &count); err != nil {
			return nil, fmt.Errorf("scan funnel step: %w", err)
		}
		counts.Steps[key] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate funnel steps: %w", err)
	}

	var submitCount int64
	submitTimeCond := strings.ReplaceAll(timeCond, "created_at", "e.created_at")
	if err := m.DB.QueryRow(`SELECT COUNT(DISTINCT e.user_id) FROM customer_service_events e JOIN customer_leads l ON l.id = e.lead_id AND l.user_id = e.user_id WHERE e.event_type = 'lead_submit' AND e.user_id > 0 AND l.`+leadSalesCond+submitTimeCond, timeArgs...).Scan(&submitCount); err != nil {
		return nil, fmt.Errorf("count funnel submissions: %w", err)
	}
	counts.Steps["lead_submit"] = submitCount

	if err := m.DB.QueryRow(`SELECT COUNT(DISTINCT user_id) FROM customer_leads WHERE status = 'converted' AND user_id > 0 AND `+leadSalesCond+timeCond, timeArgs...).Scan(&counts.Converted); err != nil {
		return nil, fmt.Errorf("count funnel conversions: %w", err)
	}
	return buildCustomerFunnel(counts), nil
}

func (m *CustomerServiceModel) UpdateLeadStatus(id int64, status string, remark string) error {
	return m.ApplyLeadAction(id, CustomerLeadActionInput{Status: status, Remark: remark})
}

func (m *CustomerServiceModel) ApplyLeadAction(id int64, input CustomerLeadActionInput) error {
	return m.applyLeadActionOn(m.DB, id, input)
}

func (m *CustomerServiceModel) applyLeadActionOn(db customerLeadDB, id int64, input CustomerLeadActionInput) error {
	lead, err := scanCustomerLeadRow(db.QueryRow(`
		SELECT id, user_id, name, phone, phone_source, phone_consent_revision, wechat, enterprise_wechat_contact,
		       COALESCE(demand_summary, ''), house_floors, house_style, land_width, land_depth,
		       room_requirement, source, session_no, source_task_no, intent_level, status, assigned_to, next_followup_at,
		       COALESCE(remark, ''), identity_type, created_at, updated_at
		FROM customer_leads
		WHERE id = ?
	`, id))
	if err != nil {
		return err
	}
	redactLeadPhoneOn(db, lead)
	status := NormalizeCustomerLeadStatus(input.Status)
	analysis := m.AnalyzeLeadIntentFromInput(&CustomerLeadCreateInput{
		UserID:                  lead.UserID,
		Name:                    lead.Name,
		Phone:                   lead.Phone,
		Wechat:                  lead.Wechat,
		EnterpriseWechatContact: lead.EnterpriseWechatContact,
		DemandSummary:           lead.DemandSummary,
		HouseFloors:             lead.HouseFloors,
		HouseStyle:              lead.HouseStyle,
		LandWidth:               lead.LandWidth,
		LandDepth:               lead.LandDepth,
		RoomRequirement:         lead.RoomRequirement,
		Source:                  lead.Source,
		SessionNo:               lead.SessionNo,
		SourceTaskNo:            lead.SourceTaskNo,
		IntentLevel:             lead.IntentLevel,
		Status:                  status,
		Remark:                  input.Remark,
	})
	assignedTo := strings.TrimSpace(input.AssignedTo)
	if assignedTo == "" {
		assignedTo = lead.AssignedTo
	}
	result, err := db.Exec(`
		UPDATE customer_leads
		SET status = ?,
		    intent_level = ?,
		    assigned_to = ?,
		    next_followup_at = ?,
		    remark = ?,
		    updated_at = NOW()
		WHERE id = ?
	`, status, analysis.Level, assignedTo, input.NextFollowupAt, strings.TrimSpace(input.Remark), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (m *CustomerServiceModel) BatchApplyLeadAction(ids []int64, input CustomerLeadActionInput) (int, error) {
	updated := 0
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if err := m.ApplyLeadAction(id, input); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

// ApplyLeadActionWithFollowup 在同一事务内更新线索状态并写入跟进记录，
// 避免"状态已改但跟进记录缺失"的不一致。
func (m *CustomerServiceModel) ApplyLeadActionWithFollowup(id int64, action CustomerLeadActionInput, followup *CustomerLeadFollowupCreateInput) (int64, error) {
	tx, err := m.DB.Begin()
	if err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := m.applyLeadActionOn(tx, id, action); err != nil {
		return 0, err
	}
	var followupID int64
	if followup != nil {
		followup.LeadID = id
		followupID, err = m.createFollowupOn(tx, followup)
		if err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	committed = true
	return followupID, nil
}

// BatchApplyLeadActionWithFollowups 在单个事务内批量更新线索并逐条写跟进，
// 任一条失败整体回滚，保证不会出现部分状态更新。
func (m *CustomerServiceModel) BatchApplyLeadActionWithFollowups(ids []int64, input CustomerLeadActionInput, operatorID int64, operatorName string) (int, error) {
	tx, err := m.DB.Begin()
	if err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	updated := 0
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if err := m.applyLeadActionOn(tx, id, input); err != nil {
			return 0, err
		}
		if _, err := m.createFollowupOn(tx, &CustomerLeadFollowupCreateInput{
			LeadID:         id,
			Status:         input.Status,
			Remark:         input.Remark,
			AssignedTo:     input.AssignedTo,
			NextFollowupAt: input.NextFollowupAt,
			OperatorID:     operatorID,
			OperatorName:   operatorName,
		}); err != nil {
			return 0, err
		}
		updated++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	committed = true
	return updated, nil
}

func marshalCustomerServicePayload(payload map[string]interface{}) (interface{}, error) {
	if len(payload) == 0 {
		return nil, nil
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return string(data), nil
}

func unmarshalCustomerServicePayload(raw string) map[string]interface{} {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil
	}
	// 仅供服务端核对重试，时间线与咨询历史不下发内部请求摘要。
	delete(payload, "_template_command_digest")
	return payload
}
