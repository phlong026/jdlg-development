package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"service/model"

	"github.com/gin-gonic/gin"
)

const templateBudgetSource = "template_budget"

type templateConsultationStore interface {
	SubmitTemplateConsultation(context.Context, model.TemplateConsultationCommand, model.TemplateConsultationVerifier) (model.TemplateConsultationReceipt, error)
}

func usesTemplateBudget(source string, payload map[string]any) bool {
	_, present := payload[templateBudgetSource]
	return present || strings.EqualFold(strings.TrimSpace(source), templateBudgetSource)
}

// 与小程序 publicTemplateImages 保持相同地址和顺序，不为缺图项生成占位图。
func consultationImageURL(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || value[0] == '?' || value[0] == '#' || strings.Contains(value, "\\") ||
		strings.IndexFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return ""
	}
	if strings.HasPrefix(value, "//") {
		value = "https:" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.User != nil {
		return ""
	}
	if !parsed.IsAbs() {
		value = "https://api.jiadilingguang.com/" + strings.TrimPrefix(value, "/")
	} else if (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" {
		return ""
	}
	return normalizeCosImageURL(value)
}

// 主图缺失才使用缩略图，每个图片对象最多对应一张图。
// 付费模板只能引用公开衍生图，即使提交者已经解锁原图。
func templateConsultationImages(t *model.Template) []string {
	thumbnail, preview, raw := publicTemplateMediaFields(t)
	seen := map[string]bool{}
	var images []string
	add := func(value any) bool {
		image, _ := value.(string)
		normalized := consultationImageURL(image)
		if normalized == "" {
			return false
		}
		if !seen[normalized] {
			images = append(images, normalized)
			seen[normalized] = true
		}
		return true
	}
	if !add(preview) {
		add(thumbnail)
	}
	var list []any
	if json.Unmarshal([]byte(raw), &list) != nil {
		return images
	}
	for _, image := range list {
		if item, ok := image.(map[string]any); ok {
			for _, key := range []string{"image", "url", "preview_url"} {
				if add(item[key]) {
					break
				}
			}
		} else {
			add(image)
		}
	}
	return images
}

var errPreferredDesignerUnavailable = errors.New("意向设计师已不可选，请重新选择或由平台安排")

// 仅记录客户选择时的公开名片，不修改线索的实际负责人。
func templatePreferredDesigner(ctx context.Context, reader model.TemplateConsultationReader, id int64) (string, error) {
	store, ok := reader.(model.SQLRowQueryer)
	if !ok || store == nil {
		return "", errors.New("designer directory unavailable")
	}
	where, args := buildPublicDesignerWhere(publicDesignerFilters{})
	query := "SELECT COALESCE(u.username,''),COALESCE(up.nickname,'') FROM users u LEFT JOIN user_profiles up ON up.user_id=u.id WHERE " + where + " AND u.id=? LIMIT 1"
	var username, nickname string
	err := store.QueryRowContext(ctx, query, append(args, id)...).Scan(&username, &nickname)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errPreferredDesignerUnavailable
	}
	if err != nil {
		return "", err
	}
	return designerPublicDisplayName(username, nickname), nil
}

// 客户端金额、图名、母版名均不落库，字段来自已核验的模板及历史发布版本。
func verifiedTemplateConsultation(ctx context.Context, reader model.TemplateConsultationReader, raw any) (map[string]any, string, error) {
	invalid := model.ErrInvalidTemplateBudget
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, "", invalid
	}
	var req struct {
		PreferredDesignerID int64                      `json:"preferred_designer_id"`
		TemplateID          int64                      `json:"template_id"`
		ImageIndex          *int                       `json:"image_index"`
		ImageURL            string                     `json:"image_url"`
		Question            string                     `json:"question"`
		Version             int64                      `json:"version"`
		Input               *model.TemplateBudgetInput `json:"input"`
	}
	data, err := json.Marshal(obj)
	if err != nil || json.Unmarshal(data, &req) != nil {
		return nil, "", invalid
	}
	req.Question = strings.TrimSpace(req.Question)
	if req.TemplateID <= 0 || req.ImageIndex == nil || *req.ImageIndex < 0 || req.ImageURL == "" || req.Question == "" || utf8.RuneCountInString(req.Question) > 300 {
		return nil, "", invalid
	}
	_, hasDesigner := obj["preferred_designer_id"]
	if hasDesigner && req.PreferredDesignerID <= 0 {
		return nil, "", errPreferredDesignerUnavailable
	}
	_, hasVersion := obj["version"]
	_, hasInput := obj["input"]
	if hasInput || hasVersion || req.Input != nil || req.Version != 0 {
		if !hasInput || !hasVersion || req.Version < 1 || req.Input == nil || req.Input.Validate() != nil {
			return nil, "", invalid
		}
		req.Input.Province = strings.TrimSpace(req.Input.Province)
		req.Input.City = strings.TrimSpace(req.Input.City)
	}
	if reader == nil {
		return nil, "", errors.New("template consultation service unavailable")
	}
	template, ref, err := reader.TemplateConsultationSource(ctx, req.TemplateID, req.Version)
	if err != nil {
		return nil, "", err
	}
	if !isPublicSquareTemplate(template) || template.ID != req.TemplateID {
		return nil, "", invalid
	}
	images := templateConsultationImages(template)
	index := *req.ImageIndex
	if index >= len(images) || images[index] != req.ImageURL {
		return nil, "", invalid
	}
	snap := map[string]any{"template_id": template.ID, "title": template.Name, "image_index": index, "image_url": images[index], "question": req.Question}
	summary := fmt.Sprintf("模板《%s》#%d 第%d张", template.Name, template.ID, index+1)
	if hasDesigner {
		name, err := templatePreferredDesigner(ctx, reader, req.PreferredDesignerID)
		if err != nil {
			return nil, "", err
		}
		snap["preferred_designer_id"] = req.PreferredDesignerID
		snap["preferred_designer_name"] = name
		summary += "，意向设计师：" + name
	}
	if req.Input != nil {
		if ref == nil || ref.Version != req.Version {
			return nil, "", invalid
		}
		reference := ref.Master.EstimateInput().Estimate(ref.Rates)
		estimate := req.Input.Estimate(ref.Rates)
		snap["version"] = ref.Version
		snap["master_name"] = ref.Master.Name
		snap["reference_amount"] = reference
		snap["estimate_amount"] = estimate
		snap["input"] = req.Input
		summary += fmt.Sprintf("，预算 v%d 已测算部分（不含桩基础）母版 %.2f 元，客户方案 %.2f 元", ref.Version, reference, estimate)
		if price := ref.Master.CatalogPrice; price != nil {
			snap["catalog_price"] = *price
			summary += fmt.Sprintf("，图册精装交付价 %.2f 元", *price)
		}
	}
	return snap, summary + "。客户问题：" + req.Question, nil
}

func submitTemplateConsultation(c *gin.Context, store templateConsultationStore, command model.TemplateConsultationCommand, confirmed consultationConfirmed) {
	if store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "模板咨询暂不可用"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	receipt, err := store.SubmitTemplateConsultation(ctx, command, verifiedTemplateConsultation)
	switch {
	case err == nil:
		if !receipt.Replayed {
			confirmConsultationAfterCommit(confirmed, c.GetHeader("X-Tracking-Token"), command.UserID, receipt.ID, nil)
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": receipt})
	case errors.Is(err, model.ErrTemplateConsultationConflict):
		c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": model.ErrTemplateConsultationConflict.Error()})
	case errors.Is(err, errPreferredDesignerUnavailable):
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": errPreferredDesignerUnavailable.Error()})
	case errors.Is(err, model.ErrInvalidTemplateBudget) || errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "请核对咨询问题、模板图片和预算版本，刷新后重试"})
	default:
		log.Printf("[template] operation=submit_consultation error_type=%T", err)
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "模板咨询暂不可用，请稍后重试"})
	}
}

func templateConsultationHistory(m *model.CustomerServiceModel) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的线索ID"})
			return
		}
		var before int64
		if value, present := c.GetQuery("before_id"); present {
			before, err = strconv.ParseInt(value, 10, 64)
			if err != nil || before <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "无效的咨询历史游标"})
				return
			}
		}
		if m == nil || m.DB == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "咨询历史暂不可用"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
		defer cancel()
		page, err := m.ListTemplateConsultations(ctx, id, before)
		switch {
		case err == nil:
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": page})
		case errors.Is(err, sql.ErrNoRows):
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "线索不存在"})
		default:
			log.Printf("[template] operation=consultation_history error_type=%T", err)
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "读取咨询历史失败，请稍后重试"})
		}
	}
}
