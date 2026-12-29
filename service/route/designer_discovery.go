package route

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
)

type publicDesignerFilters struct {
	Keyword   string
	MainTab   string
	Specialty string
	Region    string
	Sort      string
}

var designerPlaceholderNames = []string{"待完善", "未填写", "微信用户", "新用户", "匿名用户", "匿名设计师", "设计师"}

func usableDesignerNameSQL(field string) string {
	value := "TRIM(COALESCE(" + field + ", ''))"
	quoted := make([]string, 0, len(designerPlaceholderNames))
	for _, name := range designerPlaceholderNames {
		quoted = append(quoted, "'"+name+"'")
	}
	return "(" + value + " <> '' AND LOWER(SUBSTR(" + value + ", 1, 3)) <> 'wx_' AND " + value + " NOT IN (" + strings.Join(quoted, ", ") + "))"
}

func designerPublicDisplayName(username, nickname string) string {
	for _, raw := range []string{nickname, username} {
		name := strings.TrimSpace(raw)
		if name == "" || strings.HasPrefix(strings.ToLower(name), "wx_") {
			continue
		}
		placeholder := false
		for _, value := range designerPlaceholderNames {
			if name == value {
				placeholder = true
				break
			}
		}
		if !placeholder {
			return name
		}
	}
	// 旧收藏或分享直达尚未完善的主页时，也不对外暴露内部微信账号名。
	return "设计师"
}

func buildPublicDesignerWhere(filters publicDesignerFilters) (string, []interface{}) {
	return designerWhere(filters, false)
}

func designerWhere(filters publicDesignerFilters, joinedPublications bool) (string, []interface{}) {
	published := `EXISTS (SELECT 1 FROM templates tp WHERE tp.creator_user_id = u.id AND tp.status = 'published')`
	if joinedPublications {
		published = "pub.creator_user_id IS NOT NULL"
	}
	// 身份选项和认证申请不代表已准备好公开名片。无作品者须有真实头像及设计师资料。
	conditions := []string{
		"u.user_type = 'miniprogram'",
		"COALESCE(up.designer_visible, 1) = 1",
		"(" + usableDesignerNameSQL("up.nickname") + " OR " + usableDesignerNameSQL("u.username") + ")",
		"(" + published + `
			OR ((LOWER(TRIM(COALESCE(up.avatar, ''))) LIKE 'https://%' OR LOWER(TRIM(COALESCE(up.avatar, ''))) LIKE 'http://%')
				AND INSTR(LOWER(up.avatar), '/assets/images/default-avatar') = 0
				AND INSTR(LOWER(up.avatar), '/assets/images/home.jpg') = 0
				AND (TRIM(COALESCE(up.service_title, '')) NOT IN ('', '待完善', '未填写', '设计师', '室内设计师')
					OR TRIM(COALESCE(up.designer_bio, '')) NOT IN ('', '待完善', '未填写', '暂无简介', '设计师', '室内设计师', '个人信息：设计师', '个人信息：室内设计师')
					OR TRIM(COALESCE(up.specialty_styles, '')) NOT IN ('', '待完善', '未填写', '专业领域：待完善', '专业领域：未填写'))))`,
	}
	args := make([]interface{}, 0)
	if keyword := strings.TrimSpace(filters.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		conditions = append(conditions, `(u.username LIKE ? OR COALESCE(up.nickname, '') LIKE ? OR COALESCE(up.service_title, '') LIKE ? OR COALESCE(up.designer_bio, '') LIKE ? OR COALESCE(up.specialty_styles, '') LIKE ? OR EXISTS (SELECT 1 FROM templates tx WHERE tx.creator_user_id = u.id AND tx.status = 'published' AND (tx.name LIKE ? OR tx.description LIKE ?)))`)
		args = append(args, like, like, like, like, like, like, like)
	}
	if mainTab := normalizeDesignerCategoryValue(filters.MainTab); mainTab != "" && mainTab != "all" {
		if condition, categoryArgs := buildDesignerCategoryMatchCondition("t", mainTab); condition != "" {
			conditions = append(conditions, `EXISTS (SELECT 1 FROM templates t WHERE t.creator_user_id = u.id AND t.status = 'published' AND `+condition+`)`)
			args = append(args, categoryArgs...)
		}
	}
	// 按设计师实际填写的专业领域筛选，不从作品分类或名字猜测擅长方向。
	if specialty := strings.TrimSpace(filters.Specialty); specialty != "" {
		conditions = append(conditions, "LOCATE(?, COALESCE(up.specialty_styles, '')) > 0")
		args = append(args, specialty)
	}
	if region := strings.Join(strings.Fields(filters.Region), " "); region != "" {
		conditions = append(conditions, "LOCATE(?, COALESCE(up.designer_region, '')) = 1")
		args = append(args, region)
	}
	return strings.Join(conditions, " AND "), args
}

const designerApprovedSQL = "EXISTS (SELECT 1 FROM certification_applications ca WHERE ca.user_id = u.id AND ca.status = 'approved' AND ca.aliyun_passed = 1 AND ca.refund_review = 0)"

func publicDesignerOrderBy(value string) string {
	switch value {
	case "popular":
		return "COALESCE((SELECT SUM(ts.like_count) FROM templates ts WHERE ts.creator_user_id = u.id AND ts.status = 'published'), 0) DESC, u.id DESC"
	case "latest":
		return "(SELECT MAX(ts.created_at) FROM templates ts WHERE ts.creator_user_id = u.id AND ts.status = 'published') DESC, u.id DESC"
	default:
		return `EXISTS (SELECT 1 FROM templates ts WHERE ts.creator_user_id = u.id AND ts.status = 'published') DESC,
			` + designerApprovedSQL + ` DESC,
			COALESCE((SELECT SUM(ts.like_count) FROM templates ts WHERE ts.creator_user_id = u.id AND ts.status = 'published'), 0) DESC,
			(SELECT MAX(ts.created_at) FROM templates ts WHERE ts.creator_user_id = u.id AND ts.status = 'published') DESC, u.id DESC`
	}
}

func listPublicDesignerUserIDsWithFilters(userDBModel *model.UserModel, filters publicDesignerFilters, limit, offset int) ([]int64, int64, error) {
	if userDBModel == nil || userDBModel.DB == nil {
		return nil, 0, errors.New("服务不可用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return queryDesignerIDs(ctx, userDBModel.DB, filters, limit, offset)
}

type directoryReader interface {
	model.SQLRowQueryer
	model.SQLProfileQueryer
}

// The handler owns a read-only snapshot and can count matches as part of
// its ordered ID read. An empty page still needs a separate exact count.
// Standalone ID readers retain the original count-first contract.
type designerIDSelection struct {
	query, count string
	args         []any
	window       bool
}

func selectDesignerIDs(filters publicDesignerFilters, snapshot bool) designerIDSelection {
	const users = " FROM users u LEFT JOIN user_profiles up ON up.user_id = u.id"
	where, args := buildPublicDesignerWhere(filters)
	from := users + " WHERE " + where
	pageFrom, order := from, publicDesignerOrderBy(filters.Sort)
	allLatest := filters.Sort == "latest" && len(args) == 0
	if allLatest {
		predicate, _ := designerWhere(filters, true)
		pageFrom = users + ` LEFT JOIN (
    SELECT creator_user_id, MAX(created_at) AS recent
    FROM templates WHERE status='published'
    GROUP BY creator_user_id
) pub ON pub.creator_user_id=u.id WHERE ` + predicate
		order = "pub.recent DESC, u.id DESC"
	} else if snapshot && len(args) == 0 && filters.Sort != "popular" {
		// Use the same published set for admission, the existence flag,
		// total likes and last activity. A zero-like publication still
		// outranks a complete profile with no published work.
		predicate, _ := designerWhere(filters, true)
		pageFrom = users + ` LEFT JOIN (
    SELECT /*+ INDEX(templates idx_creator_user_id) */ creator_user_id, SUM(like_count) AS likes, MAX(created_at) AS recent
    FROM templates WHERE status='published' AND creator_user_id IS NOT NULL
    GROUP BY creator_user_id
) pub ON pub.creator_user_id=u.id WHERE ` + predicate
		order = "pub.creator_user_id IS NOT NULL DESC, " + designerApprovedSQL +
			" DESC, COALESCE(pub.likes, 0) DESC, pub.recent DESC, u.id DESC"
	}
	columns := "u.id"
	window := snapshot || allLatest
	if window {
		columns += ", COUNT(*) OVER ()"
	}
	return designerIDSelection{
		query:  "SELECT " + columns + pageFrom + " ORDER BY " + order + " LIMIT ? OFFSET ?",
		count:  "SELECT COUNT(*)" + from,
		args:   args,
		window: window,
	}
}

func queryDesignerIDs(ctx context.Context, db directoryReader, filters publicDesignerFilters, limit, offset int) ([]int64, int64, error) {
	return selectDesignerIDs(filters, false).read(ctx, db, limit, offset)
}

func (sel designerIDSelection) read(ctx context.Context, db directoryReader, limit, offset int) ([]int64, int64, error) {
	var userID, total int64
	count := func() error {
		if err := db.QueryRowContext(ctx, sel.count, sel.args...).Scan(&total); err != nil {
			return fmt.Errorf("count public designers: %w", err)
		}
		return nil
	}
	dest := []any{&userID}
	if sel.window {
		dest = append(dest, &total)
	} else if err := count(); err != nil {
		return nil, 0, err
	}
	queryArgs := append(sel.args, limit, offset)
	rows, err := db.QueryContext(ctx, sel.query, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list public designers: %w", err)
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, 0, fmt.Errorf("scan public designer: %w", err)
		}
		ids = append(ids, userID)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("read public designers: %w", err)
	}
	if sel.window && len(ids) == 0 {
		if err := count(); err != nil {
			return nil, 0, err
		}
	}
	return ids, total, nil
}

func designerPageOffset(page, size int) int {
	if page-1 > math.MaxInt/size {
		return math.MaxInt
	}
	return (page - 1) * size
}

func (sel designerIDSelection) begin(ctx context.Context, users *model.UserModel, templates *model.TemplateModel,
	profiles *model.UserProfileModel, certs *model.CertificationApplicationModel, pageSize int) (*model.DesignerSnapshot, error) {
	// A missing optional model is valid. A disconnected model would turn
	// into a non-nil query interface and panic on the first card read.
	if (templates != nil && templates.DB == nil) || (profiles != nil && profiles.DB == nil) || (certs != nil && certs.DB == nil) {
		return nil, errors.New("服务不可用")
	}
	snapshot := &model.DesignerSnapshot{}
	if users != nil && users.DB != nil && profiles != nil && certs != nil && templates != nil &&
		users.DB == templates.DB && users.DB == profiles.DB && users.DB == certs.DB {
		snapshot.PreparePage(ctx, templates, sel.query, pageSize)
	}
	tx, err := beginDesignerSnapshot(ctx, users)
	if err != nil {
		return nil, err
	}
	snapshot.Tx = tx
	return snapshot, nil
}

func publicDesignerSpecialtyOptions(values []string) []string {
	seen := make(map[string]bool)
	options := make([]string, 0)
	for _, raw := range values {
		raw = strings.TrimSpace(raw)
		raw = strings.TrimPrefix(strings.TrimPrefix(raw, "专业领域："), "专业领域:")
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return strings.ContainsRune(",，;；、/\n\r", r)
		}) {
			value := strings.TrimSpace(part)
			if value == "" || value == "待完善" || value == "未填写" || seen[value] {
				continue
			}
			seen[value] = true
			options = append(options, value)
		}
	}
	sort.Strings(options)
	return options
}

func listPublicDesignerSpecialties(userDBModel *model.UserModel) ([]string, error) {
	if userDBModel == nil || userDBModel.DB == nil {
		return nil, errors.New("服务不可用")
	}
	return queryDesignerSpecialties(context.Background(), userDBModel.DB)
}

func queryDesignerSpecialties(parent context.Context, db model.SQLProfileQueryer) ([]string, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	// 选项来自全体公开设计师，避免当前分页或当前筛选造成可选方向丢失。
	where, args := buildPublicDesignerWhere(publicDesignerFilters{})
	query := "SELECT DISTINCT COALESCE(up.specialty_styles, '') FROM users u LEFT JOIN user_profiles up ON up.user_id = u.id WHERE " + where
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list public designer specialties: %w", err)
	}
	defer rows.Close()
	values := make([]string, 0)
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, fmt.Errorf("scan public designer specialty: %w", err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read public designer specialties: %w", err)
	}
	return publicDesignerSpecialtyOptions(values), nil
}

// 先在全部公开作品中排序，再截取预览，避免只排序最新的两张作品。
func designerWorkPreviews(value interface{}, mainTab string, latest bool) []gin.H {
	works, _ := value.([]gin.H)
	selected := make([]gin.H, 0, len(works))
	category := normalizeDesignerCategoryValue(mainTab)
	for _, work := range works {
		if category == "" || category == "all" || designerWorkMatchesCategory(work, category) {
			selected = append(selected, work)
		}
	}
	sort.SliceStable(selected, func(i, j int) bool {
		a, b := selected[i], selected[j]
		if !latest {
			al, _ := a["likes"].(int64)
			bl, _ := b["likes"].(int64)
			if al != bl {
				return al > bl
			}
		}
		at, _ := a["created_at"].(time.Time)
		bt, _ := b["created_at"].(time.Time)
		if !at.Equal(bt) {
			return at.After(bt)
		}
		ai, _ := a["id"].(int64)
		bi, _ := b["id"].(int64)
		return ai > bi
	})
	if len(selected) > 2 {
		// Do not retain all discarded maps through the backing array.
		return []gin.H{selected[0], selected[1]}
	}
	return selected
}

func designerCard(designerUserID int64, profile gin.H, works []gin.H, mainTab string) gin.H {
	representativeWork := pickRepresentativeDesignerWork(works, mainTab)
	// The public directory must not disclose private refund or identity issues.
	certStatus := profile["cert_status"]
	switch certStatus {
	case model.CertificationRefundReview, model.CertificationRefundResolved, model.CertificationVerificationRequired:
		certStatus = ""
	}
	item := gin.H{
		"designer_user_id": designerUserID,
		"designer_name":    profile["name"],
		"designer_avatar":  profile["avatar"],
		"designer_title":   profile["title"],
		"experience_text":  profile["experience_text"],
		"specialties_text": profile["specialties_text"],
		"designer_region":  profile["designer_region"],
		"cert_status":      certStatus,
		"designer_visible": profile["designer_visible"],
		"work_previews": gin.H{
			"popular": designerWorkPreviews(works, mainTab, false),
			"latest":  designerWorkPreviews(works, mainTab, true),
		},
	}
	if representativeWork != nil {
		item["representative_work"] = representativeWork
	} else {
		item["representative_work"] = gin.H{
			"id":    int64(0),
			"title": "暂未上传代表作品",
			"likes": int64(0),
			"views": int64(0),
		}
	}
	return item
}

// Use the same read view for admission, totals, options, credentials and works.
// Only connections to this database participate. Independent stores remain
// authoritative for their fields and a failed read must fail the entire page.
func beginDesignerSnapshot(ctx context.Context, users *model.UserModel) (*sql.Tx, error) {
	if users == nil || users.DB == nil {
		return nil, errors.New("服务不可用")
	}
	return users.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
}

func designerSources(db model.SQLProfileQueryer, users *model.UserModel, templates *model.TemplateModel, profiles *model.UserProfileModel, certs *model.CertificationApplicationModel) model.DesignerDirectory {
	bind := func(source *sql.DB) model.SQLProfileQueryer {
		if source == users.DB {
			return db
		}
		return source
	}
	d := model.DesignerDirectory{Users: db}
	if templates != nil {
		d.Templates = bind(templates.DB)
	}
	if profiles != nil {
		d.Profiles = bind(profiles.DB)
	}
	if certs != nil {
		d.Certifications = bind(certs.DB)
	}
	return d
}

func readDesignerCards(ctx context.Context, ids []int64, mainTab string, sources model.DesignerDirectory) ([]gin.H, error) {
	// Category matching also recognizes normalized legacy aliases. Keep the
	// full scanner for filtered cards so SQL collation cannot change the match.
	read := sources.ReadPage
	if tab := normalizeDesignerCategoryValue(mainTab); tab == "" || tab == "all" {
		read = sources.ReadPreviewPage
	}
	page, err := read(ctx, ids)
	if err != nil {
		return nil, err
	}
	list := make([]gin.H, 0, len(ids))
	for _, id := range ids {
		row := page[id]
		if row == nil || !isDesignerPublicVisible(&row.User, row.Profile, row.Published) {
			continue
		}
		profile := designerProfileFields(&row.User, row.Profile, row.Certification)
		works := designerWorks(&row.User, row.Profile, directoryPreviewCandidates(row.Works, mainTab))
		list = append(list, designerCard(id, profile, works, mainTab))
	}
	return list, nil
}

// The query orders each creator's entire published catalog by time and ID
// descending. Keep that order for like ties. Only build media and tags for
// the union of the latest two and the most liked two, never a truncated page.
func directoryPreviewCandidates(works []*model.Template, mainTab string) []*model.Template {
	if len(works) <= 4 {
		return works
	}
	category := normalizeDesignerCategoryValue(mainTab)
	selected := make([]*model.Template, 0, 4)
	var first, second *model.Template
	for _, w := range works {
		if category != "" && category != "all" && !designerWorkMatchesCategory(gin.H{"main_tab": w.MainTab, "category": w.Category, "sub_tab": w.SubTab}, category) {
			continue
		}
		if len(selected) < 2 {
			selected = append(selected, w)
		}
		if first == nil || w.LikeCount > first.LikeCount {
			first, second = w, first
		} else if second == nil || w.LikeCount > second.LikeCount {
			second = w
		}
	}
	if len(selected) == 0 {
		return works[:1]
	} // Representative fallback when the category is empty.
	if len(selected) == 2 {
		for _, w := range []*model.Template{first, second} {
			if w != selected[0] && w != selected[1] {
				selected = append(selected, w)
			}
		}
	}
	return selected
}
