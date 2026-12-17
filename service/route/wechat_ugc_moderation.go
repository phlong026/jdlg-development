package route

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/html"
	"service/model"
	"service/tracking"
)

type wechatUGCModerator func(ctx context.Context, userID int64, scene int, texts ...string) error

func newWechatUGCModerator(users *model.UserModel) wechatUGCModerator {
	mini := miniprogramCredentials()
	api := newTrackingWechatAPI(mini)
	return func(ctx context.Context, userID int64, scene int, texts ...string) error {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		var openID string
		return scanWechatUGC(ctx, texts, func(ctx context.Context, text string) error {
			if openID == "" {
				if userID <= 0 || users == nil || users.DB == nil {
					return tracking.ErrUnavailable
				}
				if err := users.DB.QueryRowContext(ctx, "SELECT COALESCE(openid, '') FROM users WHERE id=?", userID).Scan(&openID); err != nil {
					return err
				}
				openID = strings.TrimSpace(openID)
				if openID == "" {
					return errWechatUGCIdentityRequired
				}
			}
			return api.CheckText(ctx, mini.AppID, mini.Secret, openID, scene, text)
		})
	}
}

func scanWechatUGC(ctx context.Context, texts []string, check func(context.Context, string) error) error {
	// A small overlap preserves words and short phrases spanning a provider limit.
	const overlap = 128
	for _, field := range texts {
		runes := []rune(strings.TrimSpace(field))
		for len(runes) > 0 {
			n := min(len(runes), tracking.MaxWechatTextRunes)
			if err := ctx.Err(); err != nil {
				return err
			}
			if text := strings.TrimSpace(string(runes[:n])); text != "" {
				if err := check(ctx, text); err != nil {
					return err
				}
			}
			if n == len(runes) {
				break
			}
			runes = runes[n-overlap:]
		}
	}
	return nil
}

func wechatUGCError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, tracking.ErrWechatTextRejected) {
		return &tracking.Error{Status: http.StatusUnprocessableEntity, Message: "内容含违规信息，请修改后重试"}
	}
	var apiError *tracking.WechatError
	if errors.As(err, &apiError) {
		log.Printf("[wechat-ugc] moderation failed errcode=%d", apiError.Code)
	} else {
		log.Printf("[wechat-ugc] moderation unavailable error_type=%T", err)
	}
	return &tracking.Error{Status: http.StatusServiceUnavailable, Message: "内容审核暂不可用，请稍后重试"}
}

func checkWechatUGC(c *gin.Context, moderate wechatUGCModerator, userID int64, scene int, texts ...string) bool {
	if moderate == nil {
		trackingResponse(c, nil, wechatUGCError(tracking.ErrUnavailable))
		return false
	}
	err := wechatUGCError(moderate(c.Request.Context(), userID, scene, texts...))
	if err != nil {
		trackingResponse(c, nil, err)
		return false
	}
	return true
}

var errWechatUGCIdentityRequired = errors.New("missing WeChat identity for moderation")

func moderateWechatPublication(ctx context.Context, moderateUGC wechatUGCModerator, scope tracking.Scope, content tracking.Content) error {
	if content.ContentOrigin == tracking.ContentOriginPlatform {
		return nil
	}
	parts, err := publicationUGCText(content)
	if err != nil {
		return wechatUGCError(err)
	}
	// Publication already checked the tenant, owner, edit permission and
	// actor-specific preview. Attribution must not select the moderation identity.
	err = moderateUGC(ctx, scope.Actor, tracking.WechatTextSceneSocial, parts...)
	if errors.Is(err, errWechatUGCIdentityRequired) {
		return &tracking.Error{Status: http.StatusPreconditionRequired, Message: "当前发布账号未绑定微信，请先绑定微信后再发布"}
	}
	return wechatUGCError(err)
}

func publicationUGCText(content tracking.Content) ([]string, error) {
	text := []string{content.Title}
	text = append(text, content.Tags...)
	switch content.BodyFormat {
	case "document_v1":
		// This body stores a document reference, not a rendered text field.
	case "article_v2":
		var doc tracking.ArticleDocument
		if err := json.Unmarshal([]byte(content.Body), &doc); err != nil {
			return nil, err
		}
		layoutText, err := wechatUGCHTMLText(doc.LayoutHTML)
		if err != nil {
			return nil, err
		}
		text = append(text, doc.ShareCopy, doc.MomentsCopy, layoutText)
		var blocks []string
		for _, block := range doc.Blocks {
			blocks = append(blocks, block.Text, block.Caption)
			blocks = append(blocks, block.Items...)
		}
		text = append(text, strings.Join(blocks, "\n"))
	case "rich_text":
		body, err := wechatUGCHTMLText(content.Body)
		if err != nil {
			return nil, err
		}
		text = append(text, body)
	default:
		text = append(text, content.Body)
	}
	return text, nil
}

func wechatUGCHTMLText(body string) (string, error) {
	tokens := html.NewTokenizer(strings.NewReader(body))
	var text strings.Builder
	for {
		switch tokens.Next() {
		case html.TextToken:
			text.Write(tokens.Text())
		case html.ErrorToken:
			if errors.Is(tokens.Err(), io.EOF) {
				return text.String(), nil
			}
			return "", tokens.Err()
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			tag, _ := tokens.TagName()
			switch string(tag) {
			case "p", "div", "li", "br", "section", "h1", "h2", "h3", "blockquote":
				text.WriteByte('\n')
			}
		}
	}
}
