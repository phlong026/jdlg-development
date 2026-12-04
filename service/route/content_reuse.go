package route

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

var contentReuseURLs = regexp.MustCompile(`https?://[^\s<>"'，。！？（）【】“”]+`)

// This resolves only our own stored share tokens. It never fetches a submitted
// URL or treats public reading access as permission to copy someone else's media.
func contentReuseToken(text string) (string, error) {
	if strings.Contains(text, "#小程序://") {
		return "", &tracking.Error{Status: http.StatusUnprocessableEntity, Message: "请先在微信中打开作品，再通过更多中的创建副本保存；暂不支持直接提取微信原生短链"}
	}
	if len([]rune(text)) > 4000 {
		return "", &tracking.Error{Status: http.StatusBadRequest, Message: "分享文字过长，请只粘贴一条作品链接"}
	}
	links := contentReuseURLs.FindAllString(text, -1)
	if len(links) != 1 {
		return "", &tracking.Error{Status: http.StatusBadRequest, Message: "请粘贴一条本站作品分享链接"}
	}
	origin, ok := shareWebOrigin()
	if !ok {
		return "", &tracking.Error{Status: http.StatusServiceUnavailable, Message: "本站分享链接暂不可用，请打开作品后创建副本"}
	}
	u, err := url.Parse(strings.TrimRight(links[0], ").,;!?:，。；！？”」』"))
	base, _ := url.Parse(origin)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, base.Host) || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/share/s/") {
		return "", &tracking.Error{Status: http.StatusBadRequest, Message: "请使用本站作品分享链接"}
	}
	token := strings.TrimPrefix(u.Path, "/share/s/")
	if token == "" || strings.Contains(token, "/") {
		return "", &tracking.Error{Status: http.StatusBadRequest, Message: "请使用本站单篇作品分享链接"}
	}
	return token, nil
}

func registerContentReuseHandler(g *gin.RouterGroup, svc *tracking.Service, scope func(*gin.Context) tracking.Scope) {
	g.POST("/reuse-content", func(c *gin.Context) {
		var in struct {
			SourceURL string `json:"source_url"`
			Owner     string `json:"owner_id"`
			Rights    string `json:"rights"`
			Key       string `json:"idempotency_key"`
		}
		if !trackingBind(c, &in) {
			return
		}
		token, err := contentReuseToken(strings.TrimSpace(in.SourceURL))
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if strings.TrimSpace(in.Key) == "" {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "请重新提交导入请求"})
			return
		}
		share, err := svc.ResolveShareRecord(c.Request.Context(), token)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if share.Route != trackingReaderRoute {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "请打开合集后，选择单篇作品创建副本"})
			return
		}
		currentScope := scope(c)
		source, err := svc.ReadManagedContent(c.Request.Context(), currentScope, share.Content, share.Version)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if source.Owner != strings.TrimSpace(in.Owner) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "请选择作品原有的内容归属后重试"})
			return
		}
		coverID := ""
		if source.Cover != nil {
			coverID = source.Cover.ID
		}
		draft := tracking.Draft{
			Title: source.Title, Body: source.Body, BodyFormat: source.BodyFormat,
			SourceURL: source.SourceURL, SourceNote: source.SourceNote,
			Rights: in.Rights, Owner: source.Owner, CoverID: coverID,
			Tags: source.Tags, IdempotencyKey: in.Key,
			ContentOrigin: tracking.ContentOriginWorkbench,
		}
		if source.BodyFormat == "plain" || source.BodyFormat == "" {
			// Plain text can be wrapped without interpreting markup or changing
			// whitespace. Keep separate cover media out of the visible body.
			blocks := []tracking.ArticleBlock{{Kind: "paragraph", Text: source.Body}}
			for _, media := range source.Media {
				if media.ID != coverID && (media.Kind == "image" || media.Kind == "video") {
					blocks = append(blocks, tracking.ArticleBlock{Kind: media.Kind, MediaID: media.ID})
				}
			}
			body, _ := json.Marshal(tracking.ArticleDocument{Schema: 1, Blocks: blocks})
			draft.Body, draft.BodyFormat = string(body), "article_v2"
		} else if source.BodyFormat != "article_v2" {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusUnprocessableEntity, Message: "此作品格式暂不支持链接导入，请在后台处理原排版或使用手动上传"})
			return
		}
		refs, err := tracking.ArticleMediaReferences(draft.Body)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		for _, media := range source.Media {
			if refs[media.ID] != "" {
				draft.MediaIDs = append(draft.MediaIDs, media.ID)
			}
		}
		out, err := svc.SaveContent(c.Request.Context(), currentScope, "", draft)
		trackingResponse(c, out, err)
	})
}
