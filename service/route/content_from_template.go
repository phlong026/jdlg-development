package route

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func templateImportImageURLs(template *model.Template, paidLocked bool) []string {
	preview, thumbnail := template.PreviewURL, template.Thumbnail
	var images []string
	if paidLocked {
		thumbnail, preview, _ = publicTemplateMediaFields(template)
	} else {
		images = model.ParseImageURLList(template.Images)
	}
	if len(images) == 0 {
		if strings.TrimSpace(preview) != "" {
			images = []string{preview}
		} else {
			images = []string{thumbnail}
		}
	}
	seen := make(map[string]bool, len(images))
	unique := make([]string, 0, len(images))
	for _, image := range images {
		image = strings.TrimSpace(image)
		if image != "" && !seen[image] {
			unique = append(unique, image)
			seen[image] = true
		}
	}
	return unique
}

func newTemplateContentImportHandler(svc *tracking.Service, lookup func(int64) (*model.Template, error), hasUnlocked func(int64, int64) (bool, error), fetch importMediaFetch, scopeFor func(*gin.Context) tracking.Scope) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			TemplateID int64 `json:"template_id"`
		}
		if !trackingBind(c, &input) {
			return
		}
		if input.TemplateID <= 0 {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "模板编号无效"})
			return
		}
		scope := scopeFor(c)
		owner := "designer-" + strconv.FormatInt(scope.Actor, 10)
		if scope.Actor <= 0 || !scope.Manage || !scope.Allows(owner) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "没有保存个人图文笔记的权限"})
			return
		}
		template, err := lookup(input.TemplateID)
		if err != nil || !isPublicSquareTemplate(template) || template.ID != input.TemplateID {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "该模板不可存为图文笔记"})
			return
		}
		if !workbenchEnabled() || svc == nil || !contentMediaConfigured(svc) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "内容创作暂不可用，请稍后重试"})
			return
		}
		own := template.CreatorUserID == scope.Actor
		paidLocked := !own && !template.IsFree && template.Price > 0
		if paidLocked {
			unlocked, unlockErr := hasUnlocked(scope.Actor, template.ID)
			if unlockErr != nil {
				log.Printf("[template-import] error operation=check_unlock template_id=%d error_type=%T", template.ID, unlockErr)
				trackingResponse(c, nil, tracking.ErrUnavailable)
				return
			}
			paidLocked = !unlocked
		}
		images := templateImportImageURLs(template, paidLocked)
		title := clipImportText(template.Name, 80)
		if len(images) == 0 || len(images) > 50 || title == "" {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusUnprocessableEntity, Message: "模板标题或图片不完整，暂无法导入"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
		defer cancel()
		scope.Owners = []string{owner}
		mediaIDs := make([]string, 0, len(images))
		blocks := make([]tracking.ArticleBlock, 0, len(images)+1)
		for _, source := range images {
			identity, _ := json.Marshal([]any{scope.Tenant, owner, template.ID, source})
			hash := sha256.Sum256(identity)
			id := base64.RawURLEncoding.EncodeToString(hash[:24])
			asset, err := persistImportedMedia(ctx, svc, scope, persistImportedMediaInput{
				ID: id, Kind: "image", URL: source, DefaultTitle: "模板图片", Max: 10 << 20, Fetch: fetch,
				PlatformForFetch: "square_template", Origin: "square-template:" + strconv.FormatInt(template.ID, 10), Owner: owner,
			})
			if err != nil {
				log.Printf("[template-import] error operation=copy_image template_id=%d error_type=%T", template.ID, err)
				trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadGateway, Message: "模板图片暂无法读取，请稍后重试"})
				return
			}
			mediaIDs = append(mediaIDs, asset.ID)
			blocks = append(blocks, tracking.ArticleBlock{Kind: "image", MediaID: asset.ID})
		}
		description, _ := model.SplitTemplateDescriptionPrompt(template.Description)
		if description != "" {
			blocks = append(blocks, tracking.ArticleBlock{Kind: "paragraph", Text: description})
		}
		body, err := json.Marshal(tracking.ArticleDocument{Schema: 1, Presentation: "gallery", Blocks: blocks})
		if err != nil {
			trackingResponse(c, nil, tracking.ErrUnavailable)
			return
		}
		// The same source revision resolves to the same content even if the
		// response was lost or the designer reopened the template detail.
		identity, _ := json.Marshal([]any{owner, template.ID, title, string(body)})
		hash := sha256.Sum256(identity)
		rights := "authorized"
		if own {
			rights = "own"
		}
		content, err := svc.SaveContent(ctx, scope, "", tracking.Draft{
			Title: title, Body: string(body), BodyFormat: "article_v2", MediaIDs: mediaIDs, CoverID: mediaIDs[0],
			Rights: rights, Owner: owner, SourceNote: fmt.Sprintf("来自模板广场作品 #%d", template.ID),
			IdempotencyKey: "import-template-" + base64.RawURLEncoding.EncodeToString(hash[:24]),
			ContentOrigin:  tracking.ContentOriginWorkbench,
		})
		trackingResponse(c, gin.H{"content_id": content.ID, "status": content.Status}, err)
	}
}
