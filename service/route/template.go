package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"time"

	"service/component"
	"service/config"
	"service/function"
	"service/model"

	"github.com/gin-gonic/gin"
)

const promptPrefix = "\n\n提示词: "
const maxPublicTemplatePageSize = 500

const (
	cosRawHost = "jiadilingguangcos-1393500756.cos.ap-chongqing.myqcloud.com"
	cosCDNHost = "static.jiadilingguang.com"
)

// normalizeCosImageURL 将 COS 原始域名替换为 CDN 域名，确保小程序合法域名可用
func normalizeCosImageURL(url string) string {
	cleanURL := strings.TrimSpace(url)
	if cleanURL == "" {
		return cleanURL
	}
	cdnHost := cosCDNHost
	if cfg := config.Get(); cfg != nil {
		if domain := strings.TrimSpace(cfg.COS.Domain); domain != "" {
			if parsed, err := neturl.Parse(domain); err == nil && parsed.Host != "" {
				cdnHost = parsed.Host
			} else {
				domain = strings.TrimPrefix(domain, "https://")
				domain = strings.TrimPrefix(domain, "http://")
				cdnHost = strings.Trim(domain, "/")
			}
		}
	}
	if cdnHost == "" || cdnHost == cosRawHost {
		return cleanURL
	}
	return strings.ReplaceAll(cleanURL, "://"+cosRawHost, "://"+cdnHost)
}

func collectTemplateDisplayImageURLs(template *model.Template) []string {
	if template == nil {
		return nil
	}
	urls := make([]string, 0, 4)
	appendURL := func(raw string) {
		url := strings.TrimSpace(raw)
		if url == "" {
			return
		}
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			return
		}
		for _, existing := range urls {
			if existing == url {
				return
			}
		}
		urls = append(urls, url)
	}
	appendURL(template.PreviewURL)
	appendURL(template.Thumbnail)
	if strings.TrimSpace(template.Images) != "" {
		var images []interface{}
		if err := json.Unmarshal([]byte(template.Images), &images); err == nil {
			for _, item := range images {
				switch value := item.(type) {
				case string:
					appendURL(value)
				case map[string]interface{}:
					if image, ok := value["image"].(string); ok {
						appendURL(image)
					}
					if url, ok := value["url"].(string); ok {
						appendURL(url)
					}
					if previewURL, ok := value["preview_url"].(string); ok {
						appendURL(previewURL)
					}
				}
			}
		}
	}
	return urls
}

func resolveTemplateDisplayImageURL(template *model.Template, imageIndex int) string {
	urls := collectTemplateDisplayImageURLs(template)
	if len(urls) == 0 {
		return ""
	}
	if imageIndex < 0 || imageIndex >= len(urls) {
		imageIndex = 0
	}
	return strings.TrimSpace(urls[imageIndex])
}

type templateGenerateBalanceError struct {
	Required int64
	Current  int64
}

func (e *templateGenerateBalanceError) Error() string {
	return "insufficient balance"
}

func buildTemplateGeneratePayload(template *model.Template, taskModel originalTaskLookup) (string, map[string]interface{}, error) {
	if template == nil {
		return "", nil, fmt.Errorf("template not found")
	}
	imageURLs := collectTemplateDisplayImageURLs(template)
	if len(imageURLs) == 0 {
		return "", nil, fmt.Errorf("template has no usable reference images")
	}

	payload := make(map[string]interface{})
	scene := ""
	if template.OriginalTaskID > 0 && taskModel != nil {
		task, err := taskModel.GetByID(template.OriginalTaskID)
		if err == nil && task != nil {
			scene = strings.TrimSpace(task.Scene)
			if strings.TrimSpace(task.RequestPayload) != "" {
				_ = json.Unmarshal([]byte(task.RequestPayload), &payload)
			}
		}
	}
	if payload == nil {
		payload = make(map[string]interface{})
	}
	if scene != "ai_draw_single" && scene != "ai_draw_multi" {
		if len(imageURLs) > 1 {
			scene = "ai_draw_multi"
		} else {
			scene = "ai_draw_single"
		}
	}

	prompt := template.MakeSamePromptValue()
	if prompt == "" {
		prompt = strings.TrimSpace(getStringFromPayload(payload, "prompt"))
	}
	if prompt == "" {
		prompt = strings.TrimSpace(template.InternalPrompt)
	}
	if prompt == "" {
		return "", nil, fmt.Errorf("template has no hidden prompt configured")
	}

	payload["prompt"] = prompt
	payload["user_prompt"] = ""
	payload["template_id"] = template.ID
	payload["hide_prompt_in_response"] = true
	payload["generate_count"] = 1
	payload["images"] = imageURLs
	payload["reference_image_urls"] = imageURLs
	payload["ordered_image_urls"] = imageURLs
	payload["original_image_urls"] = []string{}
	payload["reference_image_url"] = imageURLs[0]
	if len(imageURLs) == 1 {
		payload["image_url"] = imageURLs[0]
	} else {
		delete(payload, "image_url")
	}

	return scene, payload, nil
}

func createTemplateGenerateTask(userID int64, scene string, payload map[string]interface{}, userModel *model.UserRedisModel, pricingModel *model.AIPricingModel, taskModel *model.AITaskModel, stoneRecordModel *model.StoneRecordModel, userOrderModel *model.UserOrderModel, aiToolModel *model.AIToolModel) (*model.AITask, int64, error) {
	pricing, err := pricingModel.GetByScene(scene)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid generation scene: %w", err)
	}

	generateCount := int64(1)
	if pricingConfig := parsePricingExtraConfig(pricing); pricingConfig != nil {
		if configGenerateCount, ok := getPricingIntOption(pricingConfig, "generate_count", "default_generate_count"); ok && configGenerateCount > 0 {
			generateCount = configGenerateCount
		}
	}
	if payloadGenerateCount := getInt64FromPayload(payload, "generate_count"); payloadGenerateCount > 0 {
		generateCount = payloadGenerateCount
	}
	if generateCount > 3 {
		generateCount = 3
	}
	payload["generate_count"] = generateCount

	if strings.HasPrefix(scene, "ai_draw") {
		payload["prompt"] = component.BuildAIDrawPrompt(payload)
	}

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to marshal generation payload: %w", err)
	}

	totalStones := pricing.Stones * generateCount
	currentStones, err := userModel.GetStones(userID)
	if err != nil {
		return nil, 0, err
	}
	if currentStones < totalStones {
		return nil, 0, &templateGenerateBalanceError{Required: totalStones, Current: currentStones}
	}
	if err := userModel.DeductStones(userID, totalStones); err != nil {
		return nil, 0, err
	}

	tx, err := taskModel.DB.Begin()
	if err != nil {
		_ = userModel.AddStones(userID, totalStones)
		return nil, 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	consumeTitle := fmt.Sprintf("template-generate-%s-%d", scene, generateCount)
	if stoneRecordModel != nil {
		if err := stoneRecordModel.CreateWithTx(tx, userID, "consume", totalStones, consumeTitle, ""); err != nil {
			_ = userModel.AddStones(userID, totalStones)
			return nil, 0, err
		}
	}
	if userOrderModel != nil {
		orderNo := model.GenerateOrderNo("ORD")
		if err := userOrderModel.CreateWithTx(tx, userID, orderNo, "consume", -totalStones, "success", consumeTitle, ""); err != nil {
			_ = userModel.AddStones(userID, totalStones)
			return nil, 0, err
		}
	}

	task := &model.AITask{
		TaskNo:         function.GenerateTaskNo(),
		UserID:         userID,
		Scene:          scene,
		RequestPayload: string(payloadJSON),
		Status:         "pending",
		StonesUsed:     totalStones,
	}
	if toolID := getInt64FromPayload(payload, "tool_id"); toolID > 0 {
		task.ToolID = sql.NullInt64{Int64: toolID, Valid: true}
	}
	if err := taskModel.CreateWithTx(tx, task); err != nil {
		_ = userModel.AddStones(userID, totalStones)
		return nil, 0, err
	}
	if task.ToolID.Valid && aiToolModel != nil {
		if err := aiToolModel.IncrementUsageCountWithTx(tx, task.ToolID.Int64); err != nil {
			_ = userModel.AddStones(userID, totalStones)
			return nil, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		_ = userModel.AddStones(userID, totalStones)
		return nil, 0, err
	}
	committed = true

	return task, totalStones, nil
}

func defaultTemplateSquareMainTabs() []gin.H {
	return []gin.H{
		{"label": "场景", "value": "scene"},
		{"label": "风格", "value": "style"},
		{"label": "灵感", "value": "inspiration"},
	}
}

func defaultTemplateSquareSubTabs() []gin.H {
	return []gin.H{
		{"label": "乡墅外观", "value": "villa_exterior", "parent": "scene"},
		{"label": "室内空间", "value": "interior_space", "parent": "scene"},
		{"label": "花园庭院", "value": "garden_courtyard", "parent": "scene"},
		{"label": "改造翻新", "value": "renovation", "parent": "scene"},
		{"label": "商业空间", "value": "commercial_space", "parent": "scene"},
		{"label": "设计辅助", "value": "design_assist", "parent": "scene"},
		{"label": "新闽派", "value": "new_minnan", "parent": "style"},
		{"label": "新中式", "value": "new_chinese", "parent": "style"},
		{"label": "现代风格", "value": "modern", "parent": "style"},
		{"label": "经典欧式", "value": "classic_european", "parent": "style"},
		{"label": "地域特色", "value": "regional", "parent": "style"},
		{"label": "乡建趋势", "value": "rural_trend", "parent": "inspiration"},
		{"label": "生活方式", "value": "lifestyle", "parent": "inspiration"},
		{"label": "地域文化", "value": "regional_culture", "parent": "inspiration"},
		{"label": "功能创新", "value": "function_innovation", "parent": "inspiration"},
		{"label": "案例精选", "value": "selected_cases", "parent": "inspiration"},
	}
}

// splitDescriptionPrompt 从 description 中拆出「描述」和「提示词」（description 格式为 "描述\n\n提示词: xxx"）
func splitDescriptionPrompt(description string) (descWithoutPrompt, prompt string) {
	if description == "" {
		return "", ""
	}
	idx := strings.Index(description, promptPrefix)
	if idx < 0 {
		return description, ""
	}
	return strings.TrimSpace(description[:idx]), strings.TrimSpace(description[idx+len(promptPrefix):])
}

// Historical imports may also carry the generated account name in creator.
// Keep real signatures and the anonymous label used by existing clients.
func publicTemplateCreator(name string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "wx_") {
		return "匿名设计师"
	}
	return name
}

func buildTemplateCreatorInfo(creatorUserID int64, userProfileModel *model.UserProfileModel, userDBModel *model.UserModel) *gin.H {
	if creatorUserID <= 0 {
		return nil
	}

	var profile *model.UserProfile
	if userProfileModel != nil {
		var err error
		profile, err = userProfileModel.GetByUserID(creatorUserID)
		if err != nil && err != sql.ErrNoRows {
			log.Printf("[template] operation=creator_profile error_type=%T", err)
		}
	}
	creatorInfo := templateCreatorInfo(creatorUserID, profile)
	if creatorInfo["name"] == "匿名设计师" && userDBModel != nil {
		if user, err := userDBModel.GetByID(creatorUserID); err == nil && user != nil && strings.TrimSpace(user.Username) != "" {
			creatorInfo["name"] = publicTemplateCreator(strings.TrimSpace(user.Username))
		}
	}

	return &creatorInfo
}

func templateCreatorInfo(creatorUserID int64, profile *model.UserProfile) gin.H {
	c := projectTemplateCreator(creatorUserID, profile)
	return gin.H{"user_id": c.UserID, "name": c.Name, "avatar": c.Avatar, "title": c.Title}
}

// Keep the same JSON order as the legacy map. The same creator can appear
// hundreds of times on one search page, so avoid sorting its fields per card.
type pageCreator struct {
	Avatar string `json:"avatar"`
	Name   string `json:"name"`
	Title  string `json:"title"`
	UserID int64  `json:"user_id"`
}

func projectTemplateCreator(creatorUserID int64, profile *model.UserProfile) *pageCreator {
	creatorInfo := &pageCreator{UserID: creatorUserID, Name: "匿名设计师", Title: "设计师"}
	if profile != nil {
		if strings.TrimSpace(profile.Nickname) != "" {
			creatorInfo.Name = publicTemplateCreator(strings.TrimSpace(profile.Nickname))
		}
		creatorInfo.Avatar = sanitizePublicImageURL(profile.Avatar)
		if strings.TrimSpace(profile.ServiceTitle) != "" {
			creatorInfo.Title = strings.TrimSpace(profile.ServiceTitle)
		}
	}
	return creatorInfo
}

// This map belongs to one page of one request. Never reuse a creator profile
// across users, requests or changes to a profile.
func templatePageCreators(ctx context.Context, items []*model.Template, profiles *model.UserProfileModel, users *model.UserModel) (map[int64]*pageCreator, error) {
	var readErr error
	creators := make(map[int64]*pageCreator, len(items))
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		id := item.CreatorUserID
		if _, seen := creators[id]; id > 0 && !seen {
			ids = append(ids, id)
			creators[id] = nil
		}
	}
	if len(ids) == 0 {
		return creators, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if profiles != nil && users != nil && profiles.DB == users.DB {
		rows, err := profiles.SquareCreators(ctx, ids)
		if err == nil {
			for id, row := range rows {
				info := projectTemplateCreator(id, &row.Profile)
				if info.Name == "匿名设计师" && row.Fallback != "" {
					info.Name = publicTemplateCreator(row.Fallback)
				}
				creators[id] = info
			}
			return creators, nil
		}
		// Older installations may lack a table. Preserve the independent
		// lookups and their existing errors rather than losing both sources.
		log.Printf("[template] operation=square_creators error_type=%T", err)
		if !model.IsLegacyCreatorSchema(err) {
			return nil, err
		}
	}
	var byID map[int64]*model.UserProfile
	if profiles != nil {
		var err error
		byID, err = profiles.ProfilesByUserID(ctx, ids)
		if err != nil {
			readErr = err
			log.Printf("[template] operation=creator_profiles error_type=%T", err)
			if !model.IsLegacyCreatorSchema(err) {
				return nil, err
			}
		}
	}
	var missing []int64
	for _, id := range ids {
		info := projectTemplateCreator(id, byID[id])
		creators[id] = info
		if info.Name == "匿名设计师" {
			missing = append(missing, id)
		}
	}
	if users != nil && len(missing) > 0 {
		names, err := users.TemplateCreatorNames(ctx, missing)
		if err != nil {
			readErr = err
			log.Printf("[template] operation=creator_names error_type=%T", err)
			if !model.IsLegacyCreatorSchema(err) {
				return nil, err
			}
		}
		for id, name := range names {
			if name != "" {
				creators[id].Name = publicTemplateCreator(name)
			}
		}
	}
	return creators, readErr
}

func isPublicSquareTemplate(template *model.Template) bool {
	return template.IsPublicSquare()
}

// templateToResponse 组装模板详情响应，保证返回 name、description、thumbnail、preview_url、images 等字段；
// 永不返回提示词：description 已由模型层拆分（提示词存 internal_prompt，json:"-" 不序列化）
type originalTaskLookup interface {
	GetByID(id int64) (*model.AITask, error)
}

func templateHasUsableOriginalTask(template *model.Template, taskLookup originalTaskLookup) bool {
	if template == nil || template.OriginalTaskID <= 0 || taskLookup == nil {
		return false
	}
	task, err := taskLookup.GetByID(template.OriginalTaskID)
	return err == nil && task != nil
}

// A page can contain hundreds of URLs. Reuse only the configured origin and
// object root during this projection. Parse and validate every asset separately.
type templatePreviewPolicy struct {
	host, prefix string
}

func publicTemplateDerivedImageURL(rawURL, variant string) string {
	var policy templatePreviewPolicy
	return policy.derivedURL(rawURL, variant)
}

func (p *templatePreviewPolicy) derivedURL(rawURL, variant string) string {
	if variant != "list_thumb" && variant != "detail_preview" {
		return ""
	}
	cleanURL := normalizeCosImageURL(rawURL)
	parsed, err := neturl.Parse(cleanURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery || parsed.Opaque != "" {
		return ""
	}
	if p.host == "" {
		assetOrigin, err := neturl.Parse(normalizeCosImageURL("https://" + cosRawHost + "/"))
		if err != nil || assetOrigin.Host == "" {
			return ""
		}
		p.host = assetOrigin.Host
		p.prefix = "/" + strings.Trim(function.ResolveCOSObjectKey(config.Get(), "derived_images/templates"), "/") + "/"
	}
	if !strings.EqualFold(parsed.Host, p.host) {
		return ""
	}
	// Server-generated variants use a literal ASCII path. Reject encoded or
	// non-canonical paths so dot segments and escaped separators cannot be used
	// to make an arbitrary asset look like a derivative.
	if parsed.RawPath != "" || parsed.EscapedPath() != parsed.Path {
		return ""
	}
	// Match the uploader's configured object root while retaining legacy
	// unprefixed derivatives. Never normalize the caller-supplied URL path.
	relativePath := strings.TrimPrefix(parsed.Path, p.prefix)
	if relativePath == parsed.Path {
		relativePath = strings.TrimPrefix(parsed.Path, "/derived_images/templates/")
	}
	if relativePath == parsed.Path {
		return ""
	}
	parts := strings.Split(relativePath, "/")
	if len(parts) != 2 || !isTemplateDerivativeNamespace(parts[0]) || !isTemplateDerivativeFilename(parts[1], variant) {
		return ""
	}
	return cleanURL
}

func isTemplateDerivativeNamespace(namespace string) bool {
	if namespace == "" || namespace == "." || namespace == ".." {
		return false
	}
	for _, ch := range namespace {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			continue
		}
		return false
	}
	return true
}

func isTemplateDerivativeFilename(filename, variant string) bool {
	suffix := "_" + variant + ".jpg"
	if len(filename) != 40+len(suffix) || !strings.HasSuffix(filename, suffix) {
		return false
	}
	for _, ch := range filename[:40] {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func templateMediaFields(template *model.Template, paidLocked bool) (thumbnail, previewURL, images string) {
	var policy templatePreviewPolicy
	return policy.fields(template, paidLocked)
}

func (p *templatePreviewPolicy) fields(template *model.Template, paidLocked bool) (thumbnail, previewURL, images string) {
	if paidLocked {
		// Historical caller-supplied URLs fail closed until derivatives exist.
		return p.derivedURL(template.Thumbnail, "list_thumb"), p.derivedURL(template.PreviewURL, "detail_preview"), "[]"
	}
	return normalizeCosImageURL(template.Thumbnail), normalizeCosImageURL(template.PreviewURL), normalizeCosImageURL(template.Images)
}

func publicTemplateMediaFields(template *model.Template) (thumbnail, previewURL, images string) {
	return templateMediaFields(template, !template.IsFree && template.Price > 0)
}

// Older clients and homepage-only work previews still use image for the detail image.
func designerWorkImages(template *model.Template) (thumbnail, detail string) {
	thumbnail, detail, _ = publicTemplateMediaFields(template)
	if detail == "" {
		detail = thumbnail
	}
	if detail == "" && (template.IsFree || template.Price <= 0) {
		detail = normalizeCosImageURL(firstTemplateOriginalImageURL(template))
	}
	if publicTemplateDerivedImageURL(thumbnail, "list_thumb") != "" {
		return thumbnail, detail
	}
	// A legacy cover may be full resolution. Resize an already-public COS URL
	// on demand; never expose an unapproved paid original or change a signed URL.
	source := thumbnail
	if source == "" {
		source = detail
	}
	parsed, err := neturl.Parse(source)
	origin, originErr := neturl.Parse(normalizeCosImageURL("https://" + cosRawHost + "/"))
	if err == nil && originErr == nil && parsed.Scheme == "https" && strings.EqualFold(parsed.Host, origin.Host) && parsed.User == nil && parsed.RawQuery == "" && !parsed.ForceQuery && parsed.Fragment == "" {
		parsed.RawQuery = "imageView2/2/w/480/format/jpg/q/74"
		return parsed.String(), detail
	}
	return thumbnail, detail
}

func featuredTemplateResponse(template *model.Template, creatorInfo *gin.H) gin.H {
	thumbnail, previewURL, _ := publicTemplateMediaFields(template)
	return gin.H{
		"id":              template.ID,
		"name":            template.Name,
		"description":     template.Description,
		"thumbnail":       thumbnail,
		"preview_url":     previewURL,
		"image_width":     template.ImageWidth,
		"image_height":    template.ImageHeight,
		"price":           template.Price,
		"is_free":         template.IsFree,
		"download_count":  template.DownloadCount,
		"like_count":      template.LikeCount,
		"creator":         publicTemplateCreator(template.Creator),
		"creator_user_id": template.CreatorUserID,
		"creator_info":    creatorInfo,
	}
}

func templateToResponse(template *model.Template, paidLocked bool, creatorInfo *gin.H, taskLookup originalTaskLookup) gin.H {
	thumbnail, previewURL, images := templateMediaFields(template, paidLocked)
	resp := gin.H{
		"id":                   template.ID,
		"name":                 template.Name,
		"category":             template.Category,
		"main_tab":             template.MainTab,
		"sub_tab":              template.SubTab,
		"third_tab":            template.ThirdTab,
		"description":          template.Description,
		"thumbnail":            thumbnail,
		"preview_url":          previewURL,
		"images":               images,
		"image_width":          template.ImageWidth,
		"image_height":         template.ImageHeight,
		"price":                template.Price,
		"is_free":              template.IsFree,
		"download_count":       template.DownloadCount,
		"like_count":           template.LikeCount,
		"status":               template.Status,
		"publish_scope":        template.PublishScope,
		"reject_reason":        template.RejectReason,
		"source_type":          template.SourceType,
		"creator":              publicTemplateCreator(template.Creator),
		"creator_user_id":      template.CreatorUserID,
		"created_at":           template.CreatedAt,
		"updated_at":           template.UpdatedAt,
		"has_original_task":    templateHasUsableOriginalTask(template, taskLookup),
		"has_make_same_prompt": template.MakeSamePromptValue() != "",
	}
	resp["unlocked"] = !paidLocked
	// 添加创建者用户信息
	if creatorInfo != nil {
		resp["creator_info"] = creatorInfo
	}
	return resp
}

func resolveTemplateDownloadAccess(userOrderModel *model.UserOrderModel, userProfileModel *model.UserProfileModel, userMembershipModel *model.UserMembershipModel, userID int64) (phoneVerified bool, rechargeMember bool, canDownload bool, activeMembership *model.UserMembership, legacyRecharge bool, err error) {
	if userID <= 0 {
		return false, false, false, nil, false, nil
	}
	if userProfileModel != nil {
		profile, profileErr := userProfileModel.GetOrCreate(userID, "")
		if profileErr != nil {
			return false, false, false, nil, false, profileErr
		}
		if profile != nil {
			phone := strings.TrimSpace(profile.Phone)
			phoneVerified = phone != ""
		}
	}
	access, err := resolveUserMembershipAccess(userMembershipModel, userOrderModel, userID)
	if err != nil {
		return phoneVerified, false, false, nil, false, err
	}
	activeMembership = access.ActiveMembership
	legacyRecharge = access.LegacyRecharge
	rechargeMember = access.HasEntitlement
	canDownload = phoneVerified && rechargeMember
	return phoneVerified, rechargeMember, canDownload, activeMembership, legacyRecharge, nil
}

func appendTemplateDownloadState(resp gin.H, loggedIn bool, phoneVerified bool, rechargeMember bool, activeMembership *model.UserMembership, legacyRecharge bool) {
	resp["download_requires_login"] = true
	resp["download_requires_phone_verify"] = true
	resp["download_requires_recharge_member"] = true
	resp["download_member_label"] = "下载会员"
	resp["user_logged_in"] = loggedIn
	resp["user_phone_verified"] = phoneVerified
	resp["user_recharge_member"] = rechargeMember
	resp["legacy_recharge_member"] = legacyRecharge
	resp["can_download_images"] = loggedIn && phoneVerified && rechargeMember
	if activeMembership != nil {
		resp["membership_active"] = true
		resp["membership_plan_code"] = activeMembership.PlanCode
		resp["membership_plan_title"] = activeMembership.PlanTitle
		resp["membership_expired_at"] = activeMembership.ExpiredAt
		resp["membership_expired_at_text"] = formatMembershipTimeText(activeMembership.ExpiredAt)
		if strings.TrimSpace(activeMembership.PlanTitle) != "" {
			resp["download_member_label"] = activeMembership.PlanTitle
		}
	} else {
		resp["membership_active"] = false
		resp["membership_plan_code"] = ""
		resp["membership_plan_title"] = ""
		resp["membership_expired_at"] = nil
		resp["membership_expired_at_text"] = ""
		if legacyRecharge {
			resp["download_member_label"] = "已充值用户（一期兼容）"
		}
	}
	if !loggedIn {
		resp["download_action_text"] = "登录后下载"
		resp["download_action_hint"] = "登录后可继续验证并下载当前模板图片"
		return
	}
	if !phoneVerified {
		resp["download_action_text"] = "验证后下载"
		resp["download_action_hint"] = "完成手机号授权验证后即可继续下载模板图片"
		return
	}
	if !rechargeMember {
		resp["download_action_text"] = "查看下载权益"
		resp["download_action_hint"] = "下载模板图片需要有效的下载权益，请到充值中心查看当前权限和有效期"
		return
	}
	resp["download_action_text"] = "下载当前图片"
	if activeMembership != nil && !activeMembership.ExpiredAt.IsZero() {
		if model.IsLifetimeMembership(activeMembership) {
			resp["download_action_hint"] = "你当前已开通长期有效下载资格，可保存当前模板图片到相册"
			return
		}
		resp["download_action_hint"] = "会员有效期至" + formatMembershipTimeText(activeMembership.ExpiredAt) + "，可保存当前模板图片到相册"
		return
	}
	if legacyRecharge {
		resp["download_action_hint"] = "你当前享有一期兼容下载资格，可保存当前模板图片到相册"
		return
	}
	resp["download_action_hint"] = "已开通下载资格，可保存当前模板图片到相册"
}

func fillTemplateStats(resp gin.H, templateID int64, templateCommentModel *model.TemplateCommentModel, templateShareModel *model.TemplateShareModel) {
	commentCount := int64(0)
	if templateCommentModel != nil {
		if count, err := templateCommentModel.CountByTemplateID(templateID); err == nil {
			commentCount = count
		}
	}
	if templateShareModel != nil {
		if count, err := templateShareModel.CountByTemplateID(templateID); err == nil {
			resp["share_count"] = count
		}
	}
	resp["comment_count"] = commentCount
}

// RegisterTemplateRoutes 注册小程序模板路由
func RegisterTemplateRoutes(r *gin.RouterGroup, templateModel *model.TemplateModel, templateCategoryModel *model.TemplateCategoryModel, templateSquareConfigModel *model.TemplateSquareConfigModel, templateUnlockModel *model.TemplateUnlockModel, templateLikeModel *model.TemplateLikeModel, templateCommentModel *model.TemplateCommentModel, templateShareModel *model.TemplateShareModel, codeSessionModel *model.CodeSessionRedisModel, userModel *model.UserRedisModel, pricingModel *model.AIPricingModel, stoneRecordModel *model.StoneRecordModel, userOrderModel *model.UserOrderModel, userProfileModel *model.UserProfileModel, userMembershipModel *model.UserMembershipModel, userDBModel *model.UserModel, featuredCaseGroupModel *model.FeaturedCaseGroupModel, taskModel *model.AITaskModel, aiToolModel *model.AIToolModel) {
	templates := r.Group("/templates")
	{
		// 获取模板列表（公开接口，不需要认证）
		templates.GET("", templateSquareHandler(templateModel, userProfileModel, userDBModel, false))

		// 获取模板分类列表（公开接口，从 DB 读取）
		templates.GET("/categories", func(c *gin.Context) {
			list, err := templateCategoryModel.List()
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{
					"code": 500,
					"msg":  "获取分类列表失败: " + err.Error(),
				})
				return
			}
			categories := make([]gin.H, 0, len(list))
			for _, cat := range list {
				categories = append(categories, gin.H{"id": cat.ID, "name": cat.Name, "sort_order": cat.SortOrder})
			}
			c.JSON(http.StatusOK, gin.H{
				"code": 0,
				"msg":  "success",
				"data": gin.H{"list": categories},
			})
		})

		// 获取精选案例组列表（公开接口，供小程序首页调用）
		templates.GET("/featured", func(c *gin.Context) {
			groups, err := featuredCaseGroupModel.GetAll()
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{
					"code": 500,
					"msg":  "获取精选案例组失败: " + err.Error(),
				})
				return
			}

			// 获取每个组的案例详情
			var result []gin.H
			for _, group := range groups {
				groupData := gin.H{
					"id":           group.ID,
					"name":         group.Name,
					"display_mode": group.DisplayMode,
					"case1_label":  group.Case1Label,
					"case2_label":  group.Case2Label,
				}

				// 获取第一个案例
				case1, err := templateModel.GetByID(group.Case1ID)
				if err == nil && case1 != nil && isPublicSquareTemplate(case1) {
					creatorInfo := buildTemplateCreatorInfo(case1.CreatorUserID, userProfileModel, userDBModel)
					groupData["case1"] = featuredTemplateResponse(case1, creatorInfo)
				}

				// 获取第二个案例（如果存在）
				if group.Case2ID > 0 {
					case2, err := templateModel.GetByID(group.Case2ID)
					if err == nil && case2 != nil && isPublicSquareTemplate(case2) {
						creatorInfo := buildTemplateCreatorInfo(case2.CreatorUserID, userProfileModel, userDBModel)
						groupData["case2"] = featuredTemplateResponse(case2, creatorInfo)
					}
				}

				// 只有当至少有一个有效案例时才添加到结果中
				if _, ok := groupData["case1"]; ok {
					result = append(result, groupData)
				}
			}

			c.JSON(http.StatusOK, gin.H{
				"code": 0,
				"msg":  "success",
				"data": gin.H{
					"groups": result,
				},
			})
		})

		// 获取模板广场双重 Tab 配置（公开接口）
		templates.GET("/tab-config", func(c *gin.Context) {
			parent := c.Query("parent") // 可选：只返回指定父级的二级tab
			if templateSquareConfigModel == nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "Tab 配置未就绪"})
				return
			}

			mainTabs := make([]gin.H, 0)
			subTabs := make([]gin.H, 0)
			thirdTabs := make([]gin.H, 0)
			cfg, err := templateSquareConfigModel.Get()
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "读取 Tab 配置失败: " + err.Error()})
				return
			}
			if cfg != nil {
				mainList, err := templateSquareConfigModel.ParseMainTabs(cfg.MainTabs)
				if err != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "解析一级 Tab 配置失败: " + err.Error()})
					return
				}
				for _, t := range mainList {
					mainTabs = append(mainTabs, gin.H{"label": t.Label, "value": t.Value})
				}

				subList, err := templateSquareConfigModel.ParseSubTabs(cfg.SubTabs)
				if err != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "解析二级 Tab 配置失败: " + err.Error()})
					return
				}
				for _, t := range subList {
					if parent == "" || t.Parent == parent {
						subTabs = append(subTabs, gin.H{"label": t.Label, "value": t.Value, "parent": t.Parent})
					}
				}
				thirdList, err := templateSquareConfigModel.ParseThirdTabs(cfg.ThirdTabs)
				if err != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "解析三级 Tab 配置失败: " + err.Error()})
					return
				}
				for _, t := range thirdList {
					thirdTabs = append(thirdTabs, gin.H{"label": t.Label, "value": t.Value, "parent": t.Parent})
				}
			}
			c.JSON(http.StatusOK, gin.H{
				"code": 0,
				"msg":  "success",
				"data": gin.H{"main_tabs": mainTabs, "sub_tabs": subTabs, "third_tabs": thirdTabs},
			})
		})

		// 模板搜索（公开接口，按名称/描述关键字搜索已发布模板）
		templates.GET("/search", templateSquareHandler(templateModel, userProfileModel, userDBModel, true))

		// 获取当前用户已点赞的模板 ID 列表（用于模板广场展示 liked 状态）
		templates.GET("/liked-ids", TokenAuthRequired(codeSessionModel), func(c *gin.Context) {
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
				return
			}
			if templateLikeModel == nil {
				c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"ids": []int64{}}})
				return
			}
			ids, err := templateLikeModel.GetLikedTemplateIDsContext(c.Request.Context(), codeSession.UserID)
			if err != nil {
				log.Printf("[template] operation=liked_ids error_type=%T", err)
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取失败，请稍后重试"})
				return
			}
			if ids == nil {
				ids = []int64{}
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"ids": ids}})
		})

		templates.GET("/favorites", TokenAuthRequired(codeSessionModel), func(c *gin.Context) {
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
				return
			}
			page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
			pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
			if page < 1 {
				page = 1
			}
			if pageSize < 1 || pageSize > 50 {
				pageSize = 20
			}
			if templateLikeModel == nil {
				c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"list": []gin.H{}, "total": 0, "page": page, "page_size": pageSize}})
				return
			}
			ids, err := templateLikeModel.GetLikedTemplateIDsContext(c.Request.Context(), codeSession.UserID)
			if err != nil {
				log.Printf("[template] operation=legacy_favorites error_type=%T", err)
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取收藏列表失败，请稍后重试"})
				return
			}
			total := len(ids)
			start, end := favoritePageBounds(total, page, pageSize)
			respList := make([]gin.H, 0, end-start)
			for _, id := range ids[start:end] {
				template, err := templateModel.GetByID(id)
				if err != nil || !isPublicSquareTemplate(template) {
					continue
				}
				creatorInfo := buildTemplateCreatorInfo(template.CreatorUserID, userProfileModel, userDBModel)
				item := templateToResponse(template, false, creatorInfo, taskModel)
				item["main_tab"] = template.MainTab
				item["sub_tab"] = template.SubTab
				item["third_tab"] = template.ThirdTab
				item["liked"] = true
				fillTemplateStats(item, template.ID, templateCommentModel, templateShareModel)
				respList = append(respList, item)
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"list": respList, "total": total, "page": page, "page_size": pageSize}})
		})

		// 获取模板详情（公开接口；付费模板不返回提示词，仅返回描述与价格）
		templates.GET("/:id", func(c *gin.Context) {
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{
					"code": 400,
					"msg":  "无效的模板ID",
				})
				return
			}

			template, err := templateModel.GetByID(id)
			if err != nil {
				c.JSON(http.StatusNotFound, gin.H{
					"code": 404,
					"msg":  "模板不存在",
				})
				return
			}

			if !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{
					"code": 404,
					"msg":  "模板不存在",
				})
				return
			}

			// 付费模板：公开接口不返回提示词，只返回描述（不含提示词部分），unlocked 为 false
			paidLocked := !template.IsFree && template.Price > 0

			// 获取创建者用户信息
			creatorInfo := buildTemplateCreatorInfo(template.CreatorUserID, userProfileModel, userDBModel)

			data := templateToResponse(template, paidLocked, creatorInfo, taskModel)
			fillTemplateStats(data, template.ID, templateCommentModel, templateShareModel)
			fillTemplateEngagement(c, data, templateModel, 0, template.ID)
			appendTemplateDownloadState(data, false, false, false, nil, false)
			c.JSON(http.StatusOK, gin.H{
				"code": 0,
				"msg":  "success",
				"data": data,
			})
		})

		// 获取模板评论列表（公开接口）
		templates.GET("/:id/comments", func(c *gin.Context) {
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil || id <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
				return
			}
			if templateCommentModel == nil {
				c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"list": []gin.H{}, "total": 0}})
				return
			}
			template, err := templateModel.GetByID(id)
			if err != nil || !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
			pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
			if page < 1 {
				page = 1
			}
			if pageSize < 1 || pageSize > 50 {
				pageSize = 20
			}
			offset := (page - 1) * pageSize
			list, err := templateCommentModel.ListByTemplateID(id, pageSize, offset)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取评论失败: " + err.Error()})
				return
			}
			total, _ := templateCommentModel.CountByTemplateID(id)
			respList := make([]gin.H, 0, len(list))
			for _, item := range list {
				respList = append(respList, gin.H{
					"id":            item.ID,
					"template_id":   item.TemplateID,
					"user_id":       item.UserID,
					"author_name":   item.AuthorName,
					"author_avatar": item.AuthorAvatar,
					"content":       item.Content,
					"created_at":    item.CreatedAt,
				})
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"list": respList, "total": total, "page": page, "page_size": pageSize}})
		})

		// 记录模板分享（公开接口）
		templates.POST("/:id/share", func(c *gin.Context) {
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil || id <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
				return
			}
			if templateShareModel == nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "分享功能未就绪"})
				return
			}
			template, err := templateModel.GetByID(id)
			if err != nil || !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			var req struct {
				Channel string `json:"channel"`
			}
			_ = c.ShouldBindJSON(&req)
			channel := strings.TrimSpace(req.Channel)
			if channel == "" {
				channel = "miniprogram_share"
			}
			record := &model.TemplateShare{
				TemplateID: id,
				UserID:     0,
				Channel:    channel,
			}
			if err := templateShareModel.Create(record); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "记录分享失败: " + err.Error()})
				return
			}
			shareCount, _ := templateShareModel.CountByTemplateID(id)
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"share_count": shareCount}})
		})

		templatesAuth := templates.Group("")
		templatesAuth.Use(TokenAuthRequired(codeSessionModel))
		templatesAuth.POST("/:id/explicit-like", newTemplateExplicitLikeHandler(templateModel, templateModel.GetByID, GetTokenUserID))

		// 根据模板ID获取原始任务的提示词和参考图（需要token验证）
		templatesAuth.GET("/:id/original-task", func(c *gin.Context) {
			handleGetTemplateOriginalTask(c, templateModel, taskModel, codeSessionModel)
		})

		// 获取模板详情（需登录；返回 unlocked 与完整 prompt）
		templatesAuth.GET("/:id/detail", func(c *gin.Context) {
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
				return
			}
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
				return
			}
			template, err := templateModel.GetByID(id)
			if err != nil {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			if !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			paidLocked := false
			if !template.IsFree && template.Price > 0 {
				unlocked, _ := templateUnlockModel.HasUnlocked(codeSession.UserID, id)
				paidLocked = !unlocked
			}

			// 获取创建者用户信息
			creatorInfo := buildTemplateCreatorInfo(template.CreatorUserID, userProfileModel, userDBModel)

			data := templateToResponse(template, paidLocked, creatorInfo, taskModel)
			fillTemplateStats(data, template.ID, templateCommentModel, templateShareModel)
			fillTemplateEngagement(c, data, templateModel, codeSession.UserID, template.ID)
			phoneVerified, rechargeMember, canDownload, activeMembership, legacyRecharge, accessErr := resolveTemplateDownloadAccess(userOrderModel, userProfileModel, userMembershipModel, codeSession.UserID)
			if accessErr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取模板下载资格失败: " + accessErr.Error()})
				return
			}
			appendTemplateDownloadState(data, true, phoneVerified, rechargeMember, activeMembership, legacyRecharge)
			data["can_download_images"] = canDownload
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": data})
		})

		templatesAuth.POST("/:id/generate", func(c *gin.Context) {
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "token validation failed"})
				return
			}
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "invalid template id"})
				return
			}
			template, err := templateModel.GetByID(id)
			if err != nil || !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "template not found"})
				return
			}
			if !template.IsFree && template.Price > 0 {
				unlocked, _ := templateUnlockModel.HasUnlocked(codeSession.UserID, id)
				if !unlocked {
					c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "please unlock template before generating"})
					return
				}
			}

			scene, payload, err := buildTemplateGeneratePayload(template, taskModel)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": err.Error()})
				return
			}
			task, totalStones, err := createTemplateGenerateTask(codeSession.UserID, scene, payload, userModel, pricingModel, taskModel, stoneRecordModel, userOrderModel, aiToolModel)
			if err != nil {
				if balanceErr, ok := err.(*templateGenerateBalanceError); ok {
					c.JSON(http.StatusPaymentRequired, gin.H{"code": 402, "msg": "insufficient balance", "data": gin.H{"required": balanceErr.Required, "current": balanceErr.Current}})
					return
				}
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "failed to create template task: " + err.Error()})
				return
			}
			_ = templateModel.IncrementDownloadCount(id)
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "task submitted", "data": gin.H{"task_id": task.ID, "task_no": task.TaskNo, "task_type": "ai_draw", "stones_used": totalStones}})
		})

		var commentWriter templateCommentWriter
		if templateCommentModel != nil {
			commentWriter = templateCommentModel
		}
		commentHandler := templateCommentHandler{
			getTemplate: templateModel.GetByID, comments: commentWriter,
			profiles: userProfileModel, users: userDBModel, moderate: newWechatUGCModerator(userDBModel),
		}
		templatesAuth.POST("/:id/comments", commentHandler.add)

		// 解锁模板（付费且未解锁时扣费一次，之后查看提示词/用提示词生成/下载均不再扣费）
		templatesAuth.POST("/:id/unlock", func(c *gin.Context) {
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
				return
			}
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
				return
			}
			template, err := templateModel.GetByID(id)
			if err != nil {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			if !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			if template.IsFree || template.Price <= 0 {
				c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "免费模板无需解锁", "data": gin.H{"unlocked": true}})
				return
			}
			unlocked, _ := templateUnlockModel.HasUnlocked(codeSession.UserID, id)
			if unlocked {
				c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "已解锁", "data": gin.H{"unlocked": true}})
				return
			}
			currentStones, err := userModel.GetStones(codeSession.UserID)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "查询余额失败: " + err.Error()})
				return
			}
			if currentStones < template.Price {
				c.JSON(http.StatusPaymentRequired, gin.H{
					"code": 402, "msg": "余额不足",
					"data": gin.H{"required": template.Price, "current": currentStones},
				})
				return
			}
			if err := userModel.DeductStones(codeSession.UserID, template.Price); err != nil {
				c.JSON(http.StatusPaymentRequired, gin.H{"code": 402, "msg": "扣费失败: " + err.Error()})
				return
			}
			if stoneRecordModel != nil {
				_ = stoneRecordModel.Create(codeSession.UserID, "consume", template.Price, "模板解锁", template.Name)
			}
			if userOrderModel != nil {
				orderNo := model.GenerateOrderNo("ORD")
				reviewStatus := "not_applicable"
				if template.CreatorUserID > 0 && template.CreatorUserID != codeSession.UserID {
					reviewStatus = "pending_review"
				}
				_ = userOrderModel.CreateDetailed(&model.UserOrder{
					UserID:         codeSession.UserID,
					DesignerUserID: template.CreatorUserID,
					TemplateID:     &id,
					OrderNo:        orderNo,
					Type:           "culture",
					OrderCategory:  "template",
					Amount:         -int64(template.Price),
					Status:         "success",
					ReviewStatus:   reviewStatus,
					Title:          "模板解锁",
					Description:    template.Name,
				})
			}
			_ = templateUnlockModel.Create(codeSession.UserID, id)
			if template.CreatorUserID > 0 {
				_ = userModel.AddStones(template.CreatorUserID, template.Price)
				if stoneRecordModel != nil {
					_ = stoneRecordModel.CreateWithTemplateID(template.CreatorUserID, "task", template.Price, "模板付费", template.Name, template.ID)
				}
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "解锁成功", "data": gin.H{"unlocked": true}})
		})

		// 下载模板图片（一期复用版：需登录 + 已完成手机号授权 + 已有成功充值记录）
		templatesAuth.POST("/:id/download", func(c *gin.Context) {
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
				return
			}
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
				return
			}
			template, err := templateModel.GetByID(id)
			if err != nil {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			if userProfileModel == nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "用户扩展信息服务不可用"})
				return
			}
			phoneVerified, rechargeMember, canDownload, dlMembership, _, accessErr := resolveTemplateDownloadAccess(userOrderModel, userProfileModel, userMembershipModel, codeSession.UserID)
			if accessErr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取模板下载资格失败: " + accessErr.Error()})
				return
			}
			if !phoneVerified {
				c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "请先完成手机号授权验证后再下载保存"})
				return
			}
			if !rechargeMember {
				c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "当前账号没有可用的模板下载权益，请到充值中心查看"})
				return
			}
			if !canDownload {
				c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "当前账号暂不具备模板下载权限"})
				return
			}

			if !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			imageURLs := collectTemplateDisplayImageURLs(template)
			if len(imageURLs) == 0 {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "当前模板暂无可下载图片"})
				return
			}
			// 会员下载限制检查
			if dlMembership != nil {
				dl := component.NewDownloadLimiter(model.NewMembershipPlanModel(component.GetDB()), component.GetRedis())
				if allowed, reason, limErr := dl.CheckDownloadAccess(codeSession.UserID, dlMembership, id, -1); limErr != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "检查下载限制失败: " + limErr.Error()})
					return
				} else if !allowed {
					c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": reason})
					return
				}
			}
			downloadURLs := make([]string, 0, len(imageURLs))
			for index := range imageURLs {
				downloadURLs = append(downloadURLs, "/api/v1/miniprogram/templates/"+strconv.FormatInt(id, 10)+"/download-file?image_index="+strconv.Itoa(index))
			}
			templateModel.IncrementDownloadCount(id)
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "下载成功", "data": gin.H{
				"template_id":   id,
				"image_urls":    imageURLs,
				"download_urls": downloadURLs,
			}})
		})

		templatesAuth.GET("/:id/download-file", func(c *gin.Context) {
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
				return
			}
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
				return
			}
			template, err := templateModel.GetByID(id)
			if err != nil {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			if userProfileModel == nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "用户扩展信息服务不可用"})
				return
			}
			phoneVerified, rechargeMember, canDownload, dlMembership, _, accessErr := resolveTemplateDownloadAccess(userOrderModel, userProfileModel, userMembershipModel, codeSession.UserID)
			if accessErr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取模板下载资格失败: " + accessErr.Error()})
				return
			}
			if !phoneVerified {
				c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "请先完成手机号授权验证后再下载保存"})
				return
			}
			if !rechargeMember {
				c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "当前账号没有可用的模板下载权益，请到充值中心查看"})
				return
			}
			if !canDownload {
				c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "当前账号暂不具备模板下载权限"})
				return
			}

			imageIndex, _ := strconv.Atoi(strings.TrimSpace(c.DefaultQuery("image_index", "0")))
			if imageIndex < 0 {
				imageIndex = 0
			}

			// 会员下载限制检查（文件下载也需受限）
			if dlMembership != nil {
				dl2 := component.NewDownloadLimiter(model.NewMembershipPlanModel(component.GetDB()), component.GetRedis())
				if allowed, reason, limErr := dl2.CheckDownloadAccess(codeSession.UserID, dlMembership, id, imageIndex); limErr != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "检查下载限制失败: " + limErr.Error()})
					return
				} else if !allowed {
					c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": reason})
					return
				}
			}

			if !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			targetURL := resolveTemplateDisplayImageURL(template, imageIndex)
			if targetURL == "" {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "当前模板暂无可下载图片"})
				return
			}
			if dlMembership != nil {
				dl2 := component.NewDownloadLimiter(model.NewMembershipPlanModel(component.GetDB()), component.GetRedis())
				dl2.RecordDownload(codeSession.UserID, id, imageIndex)
			}
			proxyRemoteDownload(c, targetURL, "template-image.png", "image/png")
		})

		// 增加模板使用次数（点击"做同款"时调用；公开接口，不需要认证）
		templates.POST("/:id/use", func(c *gin.Context) {
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
				return
			}
			template, err := templateModel.GetByID(id)
			if err != nil || !isPublicSquareTemplate(template) {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			err = templateModel.IncrementDownloadCount(id)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "更新使用次数失败: " + err.Error()})
				return
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success"})
		})

		// 点赞/取消点赞模板（每人只能点赞一次，再点即取消；需要 token）
		templatesAuth.POST("/:id/like", func(c *gin.Context) {
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
				return
			}
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil || id <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的模板ID"})
				return
			}
			if templateLikeModel == nil {
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "点赞功能未就绪"})
				return
			}
			liked, count, err := templateModel.ToggleLike(c.Request.Context(), templateLikeModel, codeSession.UserID, id)
			if err == model.ErrTemplateNotPublic {
				c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "模板不存在"})
				return
			}
			if err != nil {
				log.Printf("[template] operation=toggle_like error_type=%T", err)
				c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "更新点赞失败，请稍后重试"})
				return
			}
			msg := "已取消点赞"
			if liked {
				msg = "点赞成功"
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": msg, "data": gin.H{"like_count": count, "liked": liked}})
		})

		// 用户提交模板（发布到模板广场，需要审核）
		templatesAuth.POST("", func(c *gin.Context) {
			// 从中间件获取已验证的session信息
			codeSession := GetTokenCodeSession(c)
			if codeSession == nil {
				c.JSON(http.StatusUnauthorized, gin.H{
					"code": 401,
					"msg":  "未通过token验证",
				})
				return
			}

			var req struct {
				Name           string `json:"name" binding:"required"`
				Description    string `json:"description"`
				Category       string `json:"category"`
				MainTab        string `json:"main_tab"`  // 一级 Tab（可选）
				SubTab         string `json:"sub_tab"`   // 二级 Tab（可选）
				ThirdTab       string `json:"third_tab"` // 三级 Tab（可选）
				ImageURL       string `json:"image_url" binding:"required"`
				Prompt         string `json:"prompt"`
				IsFree         *bool  `json:"is_free"`          // 是否免费，默认 true
				Price          int64  `json:"price"`            // 付费时所需灵石，仅当 is_free=false 时有效
				OriginalTaskID *int64 `json:"original_task_id"` // 原始AI任务ID，用于关联原始任务
			}

			if err := c.ShouldBindJSON(&req); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{
					"code": 400,
					"msg":  FormatValidationError("参数错误: " + err.Error()),
				})
				return
			}

			isFree := true
			if req.IsFree != nil {
				isFree = *req.IsFree
			}
			price := req.Price
			if !isFree && price <= 0 {
				price = 1 // 付费时至少 1 灵石
			}
			if isFree {
				price = 0
			}

			// 模板隐藏提示词以原始任务里用户真实输入为准，不信任前端回传的 prompt
			//（前端详情接口在用户未填描述时会回传工具默认提示词，原样入库会污染模板配方）
			internalPrompt := ""
			if req.OriginalTaskID != nil && *req.OriginalTaskID > 0 {
				if originalTask, taskErr := taskModel.GetByID(*req.OriginalTaskID); taskErr == nil && originalTask != nil {
					internalPrompt = parseUserPromptFromPayload(originalTask.RequestPayload)
				}
			}
			if internalPrompt == "" && req.OriginalTaskID == nil {
				internalPrompt = strings.TrimSpace(req.Prompt)
			}

			// 创建模板为待审核（status=pending），后台审核通过后改为 published 才会在广场展示
			template := &model.Template{
				Name:           req.Name,
				Description:    strings.TrimSpace(req.Description),
				InternalPrompt: internalPrompt,
				Category:       req.Category,
				MainTab:        req.MainTab,
				SubTab:         req.SubTab,
				ThirdTab:       req.ThirdTab,
				Thumbnail:      req.ImageURL,
				PreviewURL:     req.ImageURL,
				IsFree:         isFree,
				Price:          price,
				Creator:        "用户投稿",
				CreatorUserID:  codeSession.UserID, // 用于「我的方案」展示
				Status:         "pending",          // 待审核，后台通过后改为 published
				PublishScope:   "square",
				SourceType:     "ai_generated",
			}
			if err := validateTemplateTabAssignment(templateSquareConfigModel, template.MainTab, template.SubTab, template.ThirdTab); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{
					"code": 400,
					"msg":  err.Error(),
				})
				return
			}

			// 如果提供了原始任务ID，设置关联
			if req.OriginalTaskID != nil && *req.OriginalTaskID > 0 {
				template.OriginalTaskID = *req.OriginalTaskID
			}

			if err := validateTemplatePrimaryImage(template); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{
					"code": 400,
					"msg":  err.Error(),
				})
				return
			}
			if err := generateTemplateDerivedImages(context.Background(), template, "templates/user_submit"); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{
					"code": 500,
					"msg":  "生成模板衍生图失败: " + err.Error(),
				})
				return
			}
			if err := templateModel.Create(template); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{
					"code": 500,
					"msg":  "提交失败: " + err.Error(),
				})
				return
			}

			c.JSON(http.StatusOK, gin.H{
				"code": 0,
				"msg":  "提交成功，等待审核",
				"data": gin.H{
					"id": template.ID,
				},
			})
		})
	}
}

// handleGetTemplateOriginalTask 处理获取模板原始任务信息请求
func handleGetTemplateOriginalTask(c *gin.Context, templateModel *model.TemplateModel, taskModel *model.AITaskModel, codeSessionModel *model.CodeSessionRedisModel) {
	// 验证token
	codeSession := GetTokenCodeSession(c)
	if codeSession == nil {
		c.JSON(http.StatusUnauthorized, gin.H{
			"code": 401,
			"msg":  "未通过token验证",
		})
		return
	}

	// 获取模板ID
	templateID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"code": 400,
			"msg":  "无效的模板ID",
		})
		return
	}

	// 获取模板
	template, err := templateModel.GetByID(templateID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"code": 404,
			"msg":  "模板不存在",
		})
		return
	}

	// 检查模板是否有原始任务ID
	if template.OriginalTaskID == 0 {
		c.JSON(http.StatusNotFound, gin.H{
			"code": 404,
			"msg":  "该模板没有关联的原始任务",
		})
		return
	}

	// 获取原始任务
	task, err := taskModel.GetByID(template.OriginalTaskID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"code": 404,
			"msg":  "原始任务不存在",
		})
		return
	}

	// 解析请求payload
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(task.RequestPayload), &payload); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"code": 500,
			"msg":  "解析任务数据失败",
		})
		return
	}

	// 提取提示词
	prompt := ""
	if v, ok := payload["prompt"].(string); ok {
		prompt = v
	}
	_ = prompt

	// 提取参考图URL（支持多种字段名）
	var imageURLs []string

	// 检查 images 数组
	if images, ok := payload["images"].([]interface{}); ok {
		for _, img := range images {
			if imgStr, ok := img.(string); ok && imgStr != "" {
				imageURLs = append(imageURLs, imgStr)
			}
		}
	}

	// 检查 image_urls 数组
	if imageUrls, ok := payload["image_urls"].([]interface{}); ok {
		for _, img := range imageUrls {
			if imgStr, ok := img.(string); ok && imgStr != "" {
				imageURLs = append(imageURLs, imgStr)
			}
		}
	}

	// 检查 reference_images 数组
	if refImages, ok := payload["reference_images"].([]interface{}); ok {
		for _, img := range refImages {
			if imgStr, ok := img.(string); ok && imgStr != "" {
				imageURLs = append(imageURLs, imgStr)
			}
		}
	}

	// 如果没有数组，检查单个图片字段
	if len(imageURLs) == 0 {
		if v, ok := payload["image"].(string); ok && v != "" {
			imageURLs = append(imageURLs, v)
		}
		if v, ok := payload["image_url"].(string); ok && v != "" {
			imageURLs = append(imageURLs, v)
		}
		if v, ok := payload["original_image"].(string); ok && v != "" {
			imageURLs = append(imageURLs, v)
		}
		if v, ok := payload["size_images"].([]interface{}); ok {
			for _, img := range v {
				if imgStr, ok := img.(string); ok && imgStr != "" {
					imageURLs = append(imageURLs, imgStr)
				}
			}
		}
	}
	if len(imageURLs) == 0 {
		imageURLs = collectTemplateDisplayImageURLs(template)
	}

	referenceImageURLs := append([]string(nil), imageURLs...)
	orderedImageURLs := append([]string(nil), imageURLs...)

	// 返回结果
	c.JSON(http.StatusOK, gin.H{
		"code": 0,
		"msg":  "success",
		"data": gin.H{
			"prompt":               "",
			"image_urls":           imageURLs,
			"original_image_urls":  []string{},
			"reference_image_urls": referenceImageURLs,
			"ordered_image_urls":   orderedImageURLs,
		},
	})
}
