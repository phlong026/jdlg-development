package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

// Template 模板结构
type Template struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Category       string    `json:"category"`  // villa, urban, family, culture, etc.
	MainTab        string    `json:"main_tab"`  // 一级tab value，可为空
	SubTab         string    `json:"sub_tab"`   // 二级tab value，可为空（如果设置了main_tab但sub_tab为空，表示属于父tab）
	ThirdTab       string    `json:"third_tab"` // 三级tab value，可为空（如果设置了sub_tab但third_tab为空，表示属于二级tab）
	Description    string    `json:"description"`
	InternalPrompt string    `json:"-"`
	MakeSamePrompt *string   `json:"-"`
	ImageWidth     int       `json:"image_width"`
	ImageHeight    int       `json:"image_height"`
	Thumbnail      string    `json:"thumbnail"`      // 缩略图URL
	PreviewURL     string    `json:"preview_url"`    // 预览图URL
	Images         string    `json:"images"`         // 多张图片，JSON数组格式
	Price          int64     `json:"price"`          // 价格（灵石）
	IsFree         bool      `json:"is_free"`        // 是否免费
	IsFeatured     bool      `json:"is_featured"`    // 是否为精选案例
	DownloadCount  int64     `json:"download_count"` // 下载次数
	LikeCount      int64     `json:"like_count"`     // 点赞数
	Status         string    `json:"status"`         // published, draft, archived, pending, rejected
	PublishScope   string    `json:"publish_scope"`
	RejectReason   string    `json:"reject_reason"`
	SourceType     string    `json:"source_type"`
	Creator        string    `json:"creator"`          // 创建者展示名
	CreatorUserID  int64     `json:"creator_user_id"`  // 小程序用户提交时的 user_id，用于「我的方案」
	OriginalTaskID int64     `json:"original_task_id"` // 原始AI任务ID，用于获取提示词和参考图
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`

	// Raw storage is retained for edit CAS; Description may be normalized for display.
	storedDescription *string
}

// RequiresPaidGrant applies only after the caller has checked publication
// and scope. Ownership is derived from the current row, never a client flag.
// A transfer cannot carry an implicit entitlement over to the former author.
func (t *Template) RequiresPaidGrant(viewerID int64) bool {
	return !t.IsFree && t.Price > 0 && (viewerID <= 0 || viewerID != t.CreatorUserID)
}

func (t *Template) MakeSamePromptValue() string {
	if t.MakeSamePrompt == nil {
		return ""
	}
	return strings.TrimSpace(*t.MakeSamePrompt)
}

// MobileMakeSamePrompt returns the template segment used by /ai/draw.
func (t *Template) MobileMakeSamePrompt() (prompt, source string) {
	if prompt := t.MakeSamePromptValue(); prompt != "" {
		return prompt, "override"
	}
	if prompt := strings.TrimSpace(t.InternalPrompt); prompt != "" {
		return prompt, "internal"
	}
	return "", "none"
}

const LegacyTemplatePromptPrefix = "\n\n提示词: "

func SplitTemplateDescriptionPrompt(description string) (publicDescription, prompt string) {
	if strings.TrimSpace(description) == "" {
		return "", ""
	}
	index := strings.Index(description, LegacyTemplatePromptPrefix)
	if index < 0 {
		return strings.TrimSpace(description), ""
	}
	return strings.TrimSpace(description[:index]), strings.TrimSpace(description[index+len(LegacyTemplatePromptPrefix):])
}

func normalizeTemplateRecord(template *Template) {
	if template == nil {
		return
	}
	// Split before trimming: an empty public description starts with the
	// newline-delimited legacy prompt marker. Trimming first would expose it.
	publicDescription, legacyPrompt := SplitTemplateDescriptionPrompt(template.Description)
	template.Description = publicDescription
	template.InternalPrompt = strings.TrimSpace(template.InternalPrompt)
	if template.InternalPrompt == "" {
		template.InternalPrompt = legacyPrompt
	}
}

// IsLegacyCreatorSchema only permits independent lookups for missing
// creator tables or legacy profile flags. Never retry a broken view,
// permission error or failure of the template page itself as a guest.
func IsLegacyCreatorSchema(err error) bool {
	return creatorSchemaFallback(err, true)
}

// CanFallbackFavoriteCreator allows an absent legacy table or flag, but not a
// broken display column on an existing table. A broken view never qualifies.
func CanFallbackFavoriteCreator(err error) bool {
	return creatorSchemaFallback(err, false)
}

func creatorSchemaFallback(err error, allowMissingDisplay bool) bool {
	var dbErr *mysql.MySQLError
	if !errors.As(err, &dbErr) {
		return false
	}
	switch dbErr.Number {
	case 1146:
		return strings.Contains(dbErr.Message, ".user_profiles'") || strings.Contains(dbErr.Message, ".users'")
	case 1054:
		columns := []string{"p.has_password", "p.designer_visible", "p.enterprise_wechat_verified", "p.service_enabled", "u.password"}
		if allowMissingDisplay {
			columns = append(columns, "p.nickname", "p.avatar", "p.service_title", "u.username")
		}
		for _, col := range columns {
			if strings.Contains(dbErr.Message, "'"+col+"'") {
				return true
			}
		}
	}
	return false
}

// Only fixed SQL shapes use this pool. Arguments and results never enter the cache.
type squareStatements struct {
	plans sync.Map // SQL text -> *sql.Stmt, scoped to one model and its database
}

func (s *squareStatements) squareRows(ctx context.Context, db *sql.DB, query string, args ...any) (*sql.Rows, error) {
	stmt, err := s.squareStmt(ctx, db, query)
	if err != nil {
		return nil, err
	}
	return stmt.QueryContext(ctx, args...)
}

// Resolve pool statements before starting a transaction. A connection-limited
// pool may have no free connection for DB.PrepareContext while a Tx is active.
func (s *squareStatements) squareStmt(ctx context.Context, db *sql.DB, query string) (*sql.Stmt, error) {
	if stmt, ok := s.plans.Load(query); ok {
		return stmt.(*sql.Stmt), nil
	}
	candidate, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	current, loaded := s.plans.LoadOrStore(query, candidate)
	if loaded {
		if err := candidate.Close(); err != nil {
			return nil, err
		}
	}
	return current.(*sql.Stmt), nil
}

// CloseSquareStatements releases pool-owned plans at shutdown, before DB.Close.
func (s *squareStatements) CloseSquareStatements() error {
	var result error
	s.plans.Range(func(key, value any) bool {
		s.plans.Delete(key)
		result = errors.Join(result, value.(*sql.Stmt).Close())
		return true
	})
	return result
}

// TemplateModel 模板模型
type TemplateModel struct {
	DB *sql.DB
	squareStatements
	budgetTableAbsent atomic.Bool
	SquareSnapshots   *redis.Client
	squareReads       sync.Map
	squareSlots       chan struct{}
	squareClients     chan struct{}
}

// NewTemplateModel 创建模板模型
func NewTemplateModel(db *sql.DB) *TemplateModel {
	return &TemplateModel{DB: db, squareSlots: make(chan struct{}, 4), squareClients: make(chan struct{}, 64)}
}

// InitTable 初始化templates表
func (m *TemplateModel) InitTable() error {
	schema := `
CREATE TABLE IF NOT EXISTS templates (
	id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
	name VARCHAR(255) NOT NULL COMMENT '模板名称',
	category VARCHAR(64) NOT NULL COMMENT '分类：villa（乡村别墅）、urban（城市焕新）、family（亲子）、culture（文创）等',
	main_tab VARCHAR(64) DEFAULT '' COMMENT '一级tab value，可为空',
	sub_tab VARCHAR(64) DEFAULT '' COMMENT '二级tab value，可为空（如果设置了main_tab但sub_tab为空，表示属于父tab）',
	third_tab VARCHAR(64) DEFAULT '' COMMENT '三级tab value，可为空（如果设置了sub_tab但third_tab为空，表示属于二级tab）',
	description TEXT COMMENT '模板描述',
	internal_prompt LONGTEXT COMMENT '模板内部提示词（不对前端公开）',
	make_same_prompt LONGTEXT NULL COMMENT '做同款运营覆盖提示词（不对前端公开）',
	thumbnail VARCHAR(512) COMMENT '缩略图URL',
	preview_url VARCHAR(512) COMMENT '预览图URL',
	images TEXT COMMENT '多张图片，JSON数组格式',
	price BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '价格（灵石）',
	is_free TINYINT(1) NOT NULL DEFAULT 1 COMMENT '是否免费：0-否，1-是',
	download_count BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '下载次数',
	like_count BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '点赞数',
	status VARCHAR(32) NOT NULL DEFAULT 'draft' COMMENT '状态：published（已发布）、draft（草稿）、archived（已归档）',
	publish_scope VARCHAR(32) NOT NULL DEFAULT 'square' COMMENT '发布去向：square（模板广场+主页）、homepage_only（仅主页）',
	reject_reason VARCHAR(500) NOT NULL DEFAULT '' COMMENT '审核拒绝原因',
	source_type VARCHAR(32) NOT NULL DEFAULT 'admin_upload' COMMENT '来源类型：admin_upload、ai_generated、album_upload',
	creator VARCHAR(128) NOT NULL COMMENT '创建者',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
	INDEX idx_category (category),
	INDEX idx_status (status),
	INDEX idx_publish_scope (publish_scope),
	INDEX idx_main_tab (main_tab),
	INDEX idx_public_tab_rank (main_tab, status, publish_scope, like_count DESC, created_at DESC, id DESC),
	INDEX idx_sub_tab (sub_tab),
	INDEX idx_third_tab (third_tab),
	INDEX idx_created_at (created_at),
	INDEX idx_public_download_rank (status, publish_scope, download_count DESC, created_at DESC, id DESC)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
`
	if _, err := m.DB.Exec(schema); err != nil {
		return err
	}
	// 兼容旧表：增加 creator_user_id 用于「我的方案」归属
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN creator_user_id BIGINT NULL DEFAULT NULL COMMENT '小程序用户ID，用于我的方案'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD INDEX idx_creator_user_id (creator_user_id)`)
	// 兼容旧表：增加 is_featured 用于「首页精选案例」
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN is_featured TINYINT(1) NOT NULL DEFAULT 0 COMMENT '是否为精选案例：0-否，1-是'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD INDEX idx_is_featured (is_featured)`)
	// 兼容旧表：增加 main_tab 和 sub_tab 用于「模板广场双重Tab配置」
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN main_tab VARCHAR(64) DEFAULT '' COMMENT '一级tab value，可为空'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN sub_tab VARCHAR(64) DEFAULT '' COMMENT '二级tab value，可为空'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN third_tab VARCHAR(64) DEFAULT '' COMMENT '三级tab value，可为空'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN internal_prompt LONGTEXT COMMENT '模板内部提示词（不对前端公开）'`)
	if _, err := m.DB.Exec(`ALTER TABLE templates ADD COLUMN make_same_prompt LONGTEXT NULL COMMENT '做同款运营覆盖提示词（不对前端公开）'`); err != nil {
		var mysqlErr *mysql.MySQLError
		if !errors.As(err, &mysqlErr) || mysqlErr.Number != 1060 {
			return fmt.Errorf("初始化做同款提示词覆盖列: %w", err)
		}
	}
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN image_width INT NOT NULL DEFAULT 0 COMMENT 'image width'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN image_height INT NOT NULL DEFAULT 0 COMMENT 'image height'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD INDEX idx_main_tab (main_tab)`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD INDEX idx_sub_tab (sub_tab)`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD INDEX idx_third_tab (third_tab)`)
	// 兼容旧表：增加 original_task_id 用于「获取原始任务的提示词和参考图」
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN original_task_id BIGINT NULL DEFAULT NULL COMMENT '原始AI任务ID，用于获取提示词和参考图'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD INDEX idx_original_task_id (original_task_id)`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN publish_scope VARCHAR(32) NOT NULL DEFAULT 'square' COMMENT '发布去向：square（模板广场+主页）、homepage_only（仅主页）'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN reject_reason VARCHAR(500) NOT NULL DEFAULT '' COMMENT '审核拒绝原因'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD COLUMN source_type VARCHAR(32) NOT NULL DEFAULT 'admin_upload' COMMENT '来源类型：admin_upload、ai_generated、album_upload'`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD INDEX idx_publish_scope (publish_scope)`)
	_, _ = m.DB.Exec(`ALTER TABLE templates ADD INDEX idx_source_type (source_type)`)
	return nil
}

// Create 创建模板
func (m *TemplateModel) Create(template *Template) error {
	publishScope := strings.TrimSpace(template.PublishScope)
	if publishScope == "" {
		publishScope = "square"
	}
	sourceType := strings.TrimSpace(template.SourceType)
	if sourceType == "" {
		if template.CreatorUserID > 0 {
			sourceType = "ai_generated"
		} else {
			sourceType = "admin_upload"
		}
	}
	rejectReason := strings.TrimSpace(template.RejectReason)
	populateTemplateImageMetadata(template)
	query := `INSERT INTO templates (name, category, main_tab, sub_tab, third_tab, description, internal_prompt, thumbnail, preview_url, images, image_width, image_height, price, is_free, is_featured, status, publish_scope, reject_reason, source_type, creator, creator_user_id, original_task_id)
	          VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	isFreeInt := 0
	if template.IsFree {
		isFreeInt = 1
	}
	isFeaturedInt := 0
	if template.IsFeatured {
		isFeaturedInt = 1
	}
	result, err := m.DB.Exec(query, template.Name, template.Category, template.MainTab, template.SubTab, template.ThirdTab, strings.TrimSpace(template.Description), strings.TrimSpace(template.InternalPrompt),
		template.Thumbnail, template.PreviewURL, template.Images, template.ImageWidth, template.ImageHeight, template.Price,
		isFreeInt, isFeaturedInt, template.Status, publishScope, rejectReason, sourceType, template.Creator, nullableInt64(template.CreatorUserID), nullableInt64(template.OriginalTaskID))
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	template.ID = id
	template.PublishScope = publishScope
	template.RejectReason = rejectReason
	template.SourceType = sourceType
	return nil
}

func nullableInt64(v int64) interface{} {
	if v == 0 {
		return nil
	}
	return v
}

// GetByID 根据ID获取模板
func (m *TemplateModel) GetByID(id int64) (*Template, error) {
	return GetTemplateByID(context.Background(), m.DB, id)
}

// GetTemplateByID preserves the model's read and normalization semantics while
// allowing callers to reuse an existing transaction without another pool borrow.
func GetTemplateByID(ctx context.Context, q SQLRowQueryer, id int64) (*Template, error) {
	query := `SELECT id, name, category, main_tab, sub_tab, third_tab, description, internal_prompt, make_same_prompt, thumbnail, preview_url, images, image_width, image_height, price, is_free, is_featured,
	          download_count, like_count, status, publish_scope, reject_reason, source_type, creator, creator_user_id, original_task_id, created_at, updated_at
	          FROM templates WHERE id = ?`
	template := &Template{}
	var isFreeInt, isFeaturedInt int
	var creatorUserID, originalTaskID sql.NullInt64
	var internalPrompt, makeSamePrompt sql.NullString
	err := q.QueryRowContext(ctx, query, id).Scan(
		&template.ID, &template.Name, &template.Category, &template.MainTab, &template.SubTab, &template.ThirdTab, &template.Description, &internalPrompt, &makeSamePrompt,
		&template.Thumbnail, &template.PreviewURL, &template.Images, &template.ImageWidth, &template.ImageHeight,
		&template.Price, &isFreeInt, &isFeaturedInt, &template.DownloadCount, &template.LikeCount,
		&template.Status, &template.PublishScope, &template.RejectReason, &template.SourceType, &template.Creator, &creatorUserID, &originalTaskID, &template.CreatedAt, &template.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if internalPrompt.Valid {
		template.InternalPrompt = internalPrompt.String
	}
	if makeSamePrompt.Valid {
		template.MakeSamePrompt = &makeSamePrompt.String
	}
	if creatorUserID.Valid {
		template.CreatorUserID = creatorUserID.Int64
	}
	if originalTaskID.Valid {
		template.OriginalTaskID = originalTaskID.Int64
	}
	template.IsFree = isFreeInt == 1
	template.IsFeatured = isFeaturedInt == 1
	storedDescription := template.Description
	template.storedDescription = &storedDescription
	normalizeTemplateRecord(template)
	return template, nil
}

// List 获取模板列表
func (m *TemplateModel) List(category string, status string, limit int, offset int) ([]*Template, error) {
	query := `SELECT id, name, category, main_tab, sub_tab, third_tab, description, thumbnail, preview_url, images, image_width, image_height, price, is_free, is_featured,
	          download_count, like_count, status, publish_scope, reject_reason, source_type, creator, creator_user_id, created_at, updated_at
	          FROM templates WHERE 1=1`
	args := []interface{}{}

	if category != "" {
		query += " AND category = ?"
		args = append(args, category)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}

	query += " ORDER BY created_at DESC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := m.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var templates []*Template
	for rows.Next() {
		template := &Template{}
		var isFreeInt, isFeaturedInt int
		var creatorUserID sql.NullInt64
		err := rows.Scan(
			&template.ID, &template.Name, &template.Category, &template.MainTab, &template.SubTab, &template.ThirdTab, &template.Description,
			&template.Thumbnail, &template.PreviewURL, &template.Images, &template.ImageWidth, &template.ImageHeight,
			&template.Price, &isFreeInt, &isFeaturedInt, &template.DownloadCount, &template.LikeCount,
			&template.Status, &template.PublishScope, &template.RejectReason, &template.SourceType, &template.Creator, &creatorUserID, &template.CreatedAt, &template.UpdatedAt)
		if err != nil {
			continue
		}
		if creatorUserID.Valid {
			template.CreatorUserID = creatorUserID.Int64
		}
		template.IsFree = isFreeInt == 1
		template.IsFeatured = isFeaturedInt == 1
		normalizeTemplateRecord(template)
		templates = append(templates, template)
	}
	return templates, nil
}

// All normalized list queries share one column order. Detail and featured
// queries have different prompt handling and deliberately stay separate.
const templateListColumns = `id, name, category, COALESCE(main_tab,''), COALESCE(sub_tab,''), COALESCE(third_tab,''),
              COALESCE(description,''), COALESCE(thumbnail,''), COALESCE(preview_url,''), COALESCE(images,''), image_width, image_height, price, is_free, is_featured,
	          download_count, like_count, status, publish_scope, reject_reason, source_type, creator, creator_user_id, created_at, updated_at`

const templateListSelect = "SELECT " + templateListColumns + " FROM templates"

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

func (m *TemplateModel) queryTemplateList(query string, args ...any) ([]*Template, error) {
	return m.queryTemplateListContext(context.Background(), query, args...)
}

func (m *TemplateModel) queryTemplateListContext(ctx context.Context, query string, args ...any) ([]*Template, error) {
	rows, err := m.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return scanTemplateList(rows, nil)
}

func scanTemplateList(rows *sql.Rows, total *int64) ([]*Template, error) {
	return scanTemplateRows(rows, total, nil)
}

// A full creator collection includes historical rows the legacy scanner skips.
// Count before scanning so the public total still includes these rows.
func scanTemplateRows(rows *sql.Rows, total, rawCount *int64) ([]*Template, error) {
	defer rows.Close()
	var templates []*Template
	var isFreeInt, isFeaturedInt int
	var creatorUserID sql.NullInt64
	for rows.Next() {
		if rawCount != nil {
			(*rawCount)++
		}
		template := &Template{}
		fields := [...]any{
			&template.ID, &template.Name, &template.Category, &template.MainTab, &template.SubTab, &template.ThirdTab, &template.Description,
			&template.Thumbnail, &template.PreviewURL, &template.Images, &template.ImageWidth, &template.ImageHeight,
			&template.Price, &isFreeInt, &isFeaturedInt, &template.DownloadCount, &template.LikeCount,
			&template.Status, &template.PublishScope, &template.RejectReason, &template.SourceType, &template.Creator, &creatorUserID, &template.CreatedAt, &template.UpdatedAt, total}
		n := len(fields)
		if total == nil {
			n--
		}
		err := rows.Scan(fields[:n]...)
		if err != nil {
			// Preserve the legacy single-row fallback without logging row contents.
			log.Printf("[template] operation=scan_list_row error_type=%T", err)
			continue
		}
		if creatorUserID.Valid {
			template.CreatorUserID = creatorUserID.Int64
		}
		template.IsFree = isFreeInt == 1
		template.IsFeatured = isFeaturedInt == 1
		normalizeTemplateRecord(template)
		templates = append(templates, template)
	}
	return templates, rows.Err()
}

const (
	publicTemplateWhere = " WHERE status = 'published' AND publish_scope = 'square'"
	publicLatestOrder   = " ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?"
	publicHotOrder      = " ORDER BY (download_count + like_count * 2) DESC, created_at DESC, id DESC LIMIT ? OFFSET ?"
)

func publicCategoryPredicate(category string) (string, []any) {
	if category == "" {
		return publicTemplateWhere, nil
	}
	return publicTemplateWhere + " AND category = ?", []any{category}
}

func (m *TemplateModel) ListPublicByCategory(category string, limit int, offset int) ([]*Template, error) {
	where, args := publicCategoryPredicate(category)
	return m.queryTemplateList(templateListSelect+where+publicLatestOrder, append(args, limit, offset)...)
}

// PublishedCategoryPage preserves the public route's aliases. An unrecognized
// category remains a bound value, never an ORDER BY or a statement cache key.
func (m *TemplateModel) PublishedCategoryPage(ctx context.Context, category string, limit, offset int) ([]*Template, int64, error) {
	order := publicLatestOrder
	switch category {
	case "hot":
		category, order = "", publicHotOrder
	case "latest":
		category = ""
	}
	where, args := publicCategoryPredicate(category)
	head := "SELECT "
	if category == "" && order == publicLatestOrder {
		// The rank rebuild can turn a time scan into a table sort. On migrated
		// schemas the visible range is ordered, even with newer private items.
		head = publishedLatestSelect
	}
	return m.publishedPage(ctx, head, where, order, args, limit, offset)
}

// SearchPublished returns only templates that are already public in the
// square. Internal prompts and creator-only drafts never enter this query.
func (m *TemplateModel) SearchPublished(ctx context.Context, query string, limit int) ([]*Template, error) {
	if m == nil || m.DB == nil || limit < 1 || limit > 8 || len(query) == 0 || len(query) > 200 {
		return nil, errors.New("invalid published template search")
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil, errors.New("invalid published template search")
	}
	like := "%" + escapeTemplateSearchLike(needle) + "%"
	rows, err := m.DB.QueryContext(ctx, `SELECT id, name, category, SUBSTRING_INDEX(COALESCE(description,''), ?, 1),
		       COALESCE(thumbnail,''), COALESCE(preview_url,''), is_free, status, publish_scope
		FROM templates WHERE status='published' AND publish_scope='square'
		AND (LOWER(name) LIKE ? ESCAPE '\\' OR LOWER(SUBSTRING_INDEX(COALESCE(description,''), ?, 1)) LIKE ? ESCAPE '\\' OR LOWER(category) LIKE ? ESCAPE '\\')
		ORDER BY is_featured DESC, download_count DESC, created_at DESC, id DESC LIMIT ?`, LegacyTemplatePromptPrefix, like, LegacyTemplatePromptPrefix, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []*Template{}
	for rows.Next() {
		item := &Template{}
		var free int
		if err := rows.Scan(&item.ID, &item.Name, &item.Category, &item.Description, &item.Thumbnail, &item.PreviewURL, &free, &item.Status, &item.PublishScope); err != nil {
			return nil, err
		}
		item.IsFree = free == 1
		normalizeTemplateRecord(item)
		result = append(result, item)
	}
	return result, rows.Err()
}

func escapeTemplateSearchLike(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "%", "\\%")
	return strings.ReplaceAll(value, "_", "\\_")
}

func (m *TemplateModel) CountPublicByCategory(category string) (int64, error) {
	where, args := publicCategoryPredicate(category)
	var count int64
	err := m.DB.QueryRow("SELECT COUNT(*) FROM templates"+where, args...).Scan(&count)
	return count, err
}

// Count 统计模板数量
func (m *TemplateModel) Count(category string, status string) (int64, error) {
	query := "SELECT COUNT(*) FROM templates WHERE 1=1"
	args := []interface{}{}

	if category != "" {
		query += " AND category = ?"
		args = append(args, category)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}

	var count int64
	err := m.DB.QueryRow(query, args...).Scan(&count)
	return count, err
}

// ListByCreatorUserID 获取某用户发布的模板列表（我的方案）
func (m *TemplateModel) ListByCreatorUserID(creatorUserID int64, category string, limit int, offset int, since *time.Time) ([]*Template, error) {
	query := `SELECT id, name, category, main_tab, sub_tab, third_tab, description, thumbnail, preview_url, images, image_width, image_height, price, is_free, is_featured,
	          download_count, like_count, status, publish_scope, reject_reason, source_type, creator, creator_user_id, created_at, updated_at
	          FROM templates`
	where, args := creatorTemplatesWhere(creatorUserID, category, since)
	query += where + " ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := m.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var templates []*Template
	for rows.Next() {
		template := &Template{}
		var isFreeInt, isFeaturedInt int
		var cuid sql.NullInt64
		err := rows.Scan(
			&template.ID, &template.Name, &template.Category, &template.MainTab, &template.SubTab, &template.ThirdTab, &template.Description,
			&template.Thumbnail, &template.PreviewURL, &template.Images, &template.ImageWidth, &template.ImageHeight,
			&template.Price, &isFreeInt, &isFeaturedInt, &template.DownloadCount, &template.LikeCount,
			&template.Status, &template.PublishScope, &template.RejectReason, &template.SourceType, &template.Creator, &cuid, &template.CreatedAt, &template.UpdatedAt)
		if err != nil {
			continue
		}
		if cuid.Valid {
			template.CreatorUserID = cuid.Int64
		}
		template.IsFree = isFreeInt == 1
		template.IsFeatured = isFeaturedInt == 1
		normalizeTemplateRecord(template)
		templates = append(templates, template)
	}
	return templates, nil
}

// CountByCreatorUserID 统计某用户发布的模板数量
func creatorTemplatesWhere(userID int64, category string, since *time.Time) (string, []any) {
	where := " WHERE creator_user_id = ?"
	args := []any{userID}
	if category != "" {
		where += " AND category = ?"
		args = append(args, category)
	}
	if since != nil {
		where += " AND created_at >= ?"
		args = append(args, *since)
	}
	return where, args
}

func (m *TemplateModel) CountByCreatorUserID(creatorUserID int64, category string, since *time.Time) (int64, error) {
	where, args := creatorTemplatesWhere(creatorUserID, category, since)
	query := "SELECT COUNT(*) FROM templates" + where
	var count int64
	err := m.DB.QueryRow(query, args...).Scan(&count)
	return count, err
}

func (m *TemplateModel) SummaryByCreatorUserID(creatorUserID int64) (int64, int64, int64, error) {
	var totalPlans int64
	var totalViews int64
	var totalLikes int64
	err := m.DB.QueryRow(
		`SELECT COUNT(*), COALESCE(SUM(download_count), 0), COALESCE(SUM(like_count), 0) FROM templates WHERE creator_user_id = ?`,
		creatorUserID,
	).Scan(&totalPlans, &totalViews, &totalLikes)
	if err != nil {
		return 0, 0, 0, err
	}
	return totalPlans, totalViews, totalLikes, nil
}

func (m *TemplateModel) AllPublishedByCreator(ctx context.Context, uid int64) ([]*Template, int64, error) {
	rows, err := m.squareRows(ctx, m.DB, templateListSelect+" WHERE creator_user_id = ? AND status = 'published' ORDER BY created_at DESC, id DESC", uid)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	items, err := scanTemplateRows(rows, nil, &total)
	return items, total, err
}

func (m *TemplateModel) ListPublishedByCreatorUserID(creatorUserID int64, category string, limit int, offset int) ([]*Template, error) {
	return m.ListPublishedByCreatorUserIDContext(context.Background(), creatorUserID, category, limit, offset)
}

func (m *TemplateModel) ListPublishedByCreatorUserIDContext(ctx context.Context, creatorUserID int64, category string, limit int, offset int) ([]*Template, error) {
	query := templateListSelect + ` WHERE creator_user_id = ? AND status = 'published'`
	args := []interface{}{creatorUserID}
	if category != "" {
		query += " AND category = ?"
		args = append(args, category)
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	return m.queryTemplateListContext(ctx, query, args...)
}

func (m *TemplateModel) CountPublishedByCreatorUserID(creatorUserID int64, category string) (int64, error) {
	return m.CountPublishedByCreatorUserIDContext(context.Background(), creatorUserID, category)
}

func (m *TemplateModel) CountPublishedByCreatorUserIDContext(ctx context.Context, creatorUserID int64, category string) (int64, error) {
	query := "SELECT COUNT(*) FROM templates WHERE creator_user_id = ? AND status = 'published'"
	args := []interface{}{creatorUserID}
	if category != "" {
		query += " AND category = ?"
		args = append(args, category)
	}
	var count int64
	err := m.DB.QueryRowContext(ctx, query, args...).Scan(&count)
	return count, err
}

func (m *TemplateModel) Update(template *Template) error {
	publishScope := strings.TrimSpace(template.PublishScope)
	if publishScope == "" {
		publishScope = "square"
	}
	rejectReason := strings.TrimSpace(template.RejectReason)
	sourceType := strings.TrimSpace(template.SourceType)
	if sourceType == "" {
		if template.CreatorUserID > 0 {
			sourceType = "ai_generated"
		} else {
			sourceType = "admin_upload"
		}
	}
	isFreeInt := 0
	if template.IsFree {
		isFreeInt = 1
	}
	isFeaturedInt := 0
	if template.IsFeatured {
		isFeaturedInt = 1
	}
	populateTemplateImageMetadata(template)
	query := `UPDATE templates
		SET name = ?, category = ?, main_tab = ?, sub_tab = ?, third_tab = ?, description = ?, internal_prompt = ?, thumbnail = ?, preview_url = ?, images = ?, image_width = ?, image_height = ?,
		    price = ?, is_free = ?, is_featured = ?, status = ?, publish_scope = ?, reject_reason = ?, source_type = ?,
		    creator = ?, creator_user_id = ?, original_task_id = ?
		WHERE id = ?`
	_, err := m.DB.Exec(
		query,
		template.Name,
		template.Category,
		template.MainTab,
		template.SubTab,
		template.ThirdTab,
		strings.TrimSpace(template.Description),
		strings.TrimSpace(template.InternalPrompt),
		template.Thumbnail,
		template.PreviewURL,
		template.Images,
		template.ImageWidth,
		template.ImageHeight,
		template.Price,
		isFreeInt,
		isFeaturedInt,
		template.Status,
		publishScope,
		rejectReason,
		sourceType,
		template.Creator,
		nullableInt64(template.CreatorUserID),
		nullableInt64(template.OriginalTaskID),
		template.ID,
	)
	if err != nil {
		return err
	}
	template.PublishScope = publishScope
	template.RejectReason = rejectReason
	template.SourceType = sourceType
	return nil
}

func (m *TemplateModel) Delete(id int64) error {
	_, err := m.DB.Exec(`DELETE FROM templates WHERE id = ?`, id)
	return err
}

func (m *TemplateModel) BatchDeleteByCreatorUserID(creatorUserID int64, ids []int64) (int64, error) {
	if creatorUserID <= 0 || len(ids) == 0 {
		return 0, nil
	}
	placeholders := make([]string, 0, len(ids))
	args := make([]interface{}, 0, len(ids)+1)
	args = append(args, creatorUserID)
	for _, id := range ids {
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	result, err := m.DB.Exec(
		`DELETE FROM templates WHERE creator_user_id = ? AND id IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (m *TemplateModel) IncrementDownloadCount(id int64) error {
	return m.writeTemplateCounter(id, `UPDATE templates SET download_count = download_count + 1 WHERE id = ?`)
}

const incrementTemplateLikes = `UPDATE templates SET like_count = like_count + 1 WHERE id = ?`
const decrementTemplateLikes = `UPDATE templates SET like_count = CASE WHEN like_count > 0 THEN like_count - 1 ELSE 0 END WHERE id = ?`

func (m *TemplateModel) writeTemplateCounter(id int64, query string) error {
	stmt, err := m.squareStmt(context.Background(), m.DB, query)
	if err != nil {
		return err
	}
	_, err = stmt.Exec(id)
	return err
}

func (m *TemplateModel) IncrementLikeCount(id int64) error {
	return m.writeTemplateCounter(id, incrementTemplateLikes)
}

func (m *TemplateModel) DecrementLikeCount(id int64) error {
	return m.writeTemplateCounter(id, decrementTemplateLikes)
}

// SearchPublishedTemplates 按关键字搜索已发布模板（名称或描述包含关键词）
func (m *TemplateModel) SearchPublishedTemplates(keyword string, limit, offset int) ([]*Template, int64, error) {
	return m.SearchPublishedTemplatesContext(context.Background(), keyword, limit, offset)
}

func (m *TemplateModel) SearchPublishedTemplatesContext(ctx context.Context, keyword string, limit, offset int) ([]*Template, int64, error) {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return []*Template{}, 0, nil
	}
	like := "%" + kw + "%"
	const where = " WHERE status = 'published' AND publish_scope = 'square' AND (name LIKE ? OR description LIKE ?)"
	const order = " ORDER BY download_count DESC, created_at DESC, id DESC LIMIT ? OFFSET ?"
	// Scope equality precedes the download order. This optional MySQL hint
	// affects only the page, not the independent exact count or older schemas.
	return m.publishedPage(ctx, "SELECT /*+ INDEX(templates idx_public_download_rank) */ ", where, order, []any{like, like}, limit, offset)
}

// GetHotTemplates 获取热门模板（按下载量或点赞数）
func (m *TemplateModel) GetHotTemplates(limit int) ([]*Template, error) {
	return m.ListHotTemplates(limit, 0)
}

func (m *TemplateModel) ListHotTemplates(limit, offset int) ([]*Template, error) {
	return m.queryTemplateList(templateListSelect+publicTemplateWhere+publicHotOrder, limit, offset)
}

// A blank legacy sub-tab matches the selected tab. Use exactly the same
// predicate for the content and the total, including an out-of-range page.
func templateTabPredicate(mainTab, subTab, thirdTab, status string) (string, []any) {
	query := ` WHERE 1=1`
	args := []interface{}{}

	if mainTab != "" {
		query += " AND main_tab = ?"
		args = append(args, mainTab)
	}
	if subTab != "" {
		query += " AND (sub_tab = ? OR TRIM(COALESCE(sub_tab, '')) = '')"
		args = append(args, subTab)
	}
	if thirdTab != "" {
		query += " AND (third_tab = ? OR TRIM(COALESCE(third_tab, '')) = '')"
		args = append(args, thirdTab)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}
	query += " AND publish_scope = 'square'"

	return query, args
}

const publishedLatestSelect = "SELECT /*+ INDEX(templates idx_public_latest) */ "
const publishedTabSelect = "SELECT /*+ INDEX(templates idx_public_tab_rank) */ "
const templateTabOrder = " ORDER BY like_count DESC, created_at DESC, id DESC LIMIT ? OFFSET ?"

func (m *TemplateModel) ListByMainTabAndSubTab(main, sub, third, status string, limit, offset int) ([]*Template, error) {
	where, args := templateTabPredicate(main, sub, third, status)
	return m.queryTemplateList(templateListSelect+where+templateTabOrder, append(args, limit, offset)...)
}

func (m *TemplateModel) CountByMainTabAndSubTab(main, sub, third, status string) (int64, error) {
	where, args := templateTabPredicate(main, sub, third, status)
	var count int64
	err := m.DB.QueryRow("SELECT COUNT(*) FROM templates"+where, args...).Scan(&count)
	return count, err
}

func (m *TemplateModel) PublishedTabPage(ctx context.Context, main, sub, third string, limit, offset int) ([]*Template, int64, error) {
	where, args := templateTabPredicate(main, sub, third, "published")
	head := "SELECT "
	if main != "" && sub == "" && third == "" {
		// The optimizer can still prefer sorting all wide rows for small
		// tables. Unlike FORCE INDEX this hint is optional on older schemas.
		head = publishedTabSelect
	}
	return m.publishedPage(ctx, head, where, templateTabOrder, args, limit, offset)
}

// Read the rows and the exact, unpaginated total from the same statement.
// Only package-owned predicates and sort clauses enter the statement cache.
func (m *TemplateModel) publishedPage(ctx context.Context, head, where, order string, args []any, limit, offset int) ([]*Template, int64, error) {
	// A hint on the outer SELECT does not cover a scalar subquery. Let the
	// tab or latest count read the exact same covering range. Search and
	// subcategory counts still have their own access plans.
	countHead := "SELECT "
	if head == publishedTabSelect || head == publishedLatestSelect {
		countHead = head
	}
	countSQL := countHead + "COUNT(*) FROM templates" + where
	query := head + templateListColumns + ", (" + countSQL + ") FROM templates" + where + order
	all := append(append(args, args...), limit, offset)
	rows, err := m.squareRows(ctx, m.DB, query, all...)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	items, err := scanTemplateList(rows, &total)
	// All rows may have failed the legacy scanner. Report the SQL total
	// independently of the number of cards that can be displayed.
	if err == nil && len(items) == 0 {
		err = m.DB.QueryRowContext(ctx, countSQL, args...).Scan(&total)
	}
	return items, total, err
}

// GetLatestTemplates 获取最新模板
func (m *TemplateModel) GetLatestTemplates(limit int) ([]*Template, error) {
	return m.ListPublicByCategory("", limit, 0)
}

// GetFeaturedTemplates 获取精选案例列表
func (m *TemplateModel) GetFeaturedTemplates(limit int) ([]*Template, error) {
	query := `SELECT id, name, category, main_tab, sub_tab, third_tab, description, thumbnail, preview_url, images, image_width, image_height, price, is_free, is_featured,
	          download_count, like_count, status, publish_scope, reject_reason, source_type, creator, creator_user_id, created_at, updated_at
	          FROM templates WHERE status = 'published' AND publish_scope = 'square' AND is_featured = 1
	          ORDER BY created_at DESC
	          LIMIT ?`
	rows, err := m.DB.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var templates []*Template
	for rows.Next() {
		template := &Template{}
		var isFreeInt, isFeaturedInt int
		var creatorUserID sql.NullInt64
		err := rows.Scan(
			&template.ID, &template.Name, &template.Category, &template.MainTab, &template.SubTab, &template.ThirdTab, &template.Description,
			&template.Thumbnail, &template.PreviewURL, &template.Images, &template.ImageWidth, &template.ImageHeight,
			&template.Price, &isFreeInt, &isFeaturedInt, &template.DownloadCount, &template.LikeCount,
			&template.Status, &template.PublishScope, &template.RejectReason, &template.SourceType, &template.Creator, &creatorUserID, &template.CreatedAt, &template.UpdatedAt)
		if err != nil {
			continue
		}
		if creatorUserID.Valid {
			template.CreatorUserID = creatorUserID.Int64
		}
		template.IsFree = isFreeInt == 1
		template.IsFeatured = isFeaturedInt == 1
		templates = append(templates, template)
	}
	return templates, nil
}

// SetFeatured 设置模板为精选案例
func (m *TemplateModel) SetFeatured(id int64, isFeatured bool) error {
	isFeaturedInt := 0
	if isFeatured {
		isFeaturedInt = 1
	}
	query := "UPDATE templates SET is_featured = ? WHERE id = ?"
	_, err := m.DB.Exec(query, isFeaturedInt, id)
	return err
}

func (m *TemplateModel) ListWithoutImageMetadata(limit int, offset int) ([]*Template, error) {
	query := `SELECT id, name, category, main_tab, sub_tab, third_tab, description, thumbnail, preview_url, images, image_width, image_height, price, is_free, is_featured,
	          download_count, like_count, status, publish_scope, reject_reason, source_type, creator, creator_user_id, created_at, updated_at
	          FROM templates
	          WHERE (image_width <= 0 OR image_height <= 0)
	            AND (
	              TRIM(COALESCE(thumbnail, '')) <> ''
	              OR TRIM(COALESCE(preview_url, '')) <> ''
	              OR TRIM(COALESCE(images, '')) <> ''
	            )
	          ORDER BY id ASC
	          LIMIT ? OFFSET ?`
	rows, err := m.DB.Query(query, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	templates := make([]*Template, 0)
	for rows.Next() {
		template := &Template{}
		var isFreeInt, isFeaturedInt int
		var creatorUserID sql.NullInt64
		if err := rows.Scan(
			&template.ID, &template.Name, &template.Category, &template.MainTab, &template.SubTab, &template.ThirdTab, &template.Description,
			&template.Thumbnail, &template.PreviewURL, &template.Images, &template.ImageWidth, &template.ImageHeight,
			&template.Price, &isFreeInt, &isFeaturedInt, &template.DownloadCount, &template.LikeCount,
			&template.Status, &template.PublishScope, &template.RejectReason, &template.SourceType, &template.Creator, &creatorUserID, &template.CreatedAt, &template.UpdatedAt,
		); err != nil {
			continue
		}
		if creatorUserID.Valid {
			template.CreatorUserID = creatorUserID.Int64
		}
		template.IsFree = isFreeInt == 1
		template.IsFeatured = isFeaturedInt == 1
		normalizeTemplateRecord(template)
		templates = append(templates, template)
	}
	return templates, nil
}

func (m *TemplateModel) UpdateImageMetadataByID(id int64, width int, height int) error {
	_, err := m.DB.Exec(`UPDATE templates SET image_width = ?, image_height = ? WHERE id = ?`, width, height, id)
	return err
}

func (m *TemplateModel) UpdateImageAssetsByID(id int64, thumbnail string, previewURL string, images string) error {
	_, err := m.DB.Exec(`UPDATE templates SET thumbnail = ?, preview_url = ?, images = ? WHERE id = ?`, strings.TrimSpace(thumbnail), strings.TrimSpace(previewURL), strings.TrimSpace(images), id)
	return err
}
