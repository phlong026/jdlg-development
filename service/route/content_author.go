package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func historicalPersonalContentCreator(owner string) int64 {
	const prefix = "designer-"
	if !strings.HasPrefix(owner, prefix) {
		return 0
	}
	raw := strings.TrimPrefix(owner, prefix)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || owner != prefix+strconv.FormatInt(id, 10) {
		return 0
	}
	return id
}

func presentContentAuthors(ctx context.Context, contents []tracking.Content, resolve projectNoteProfileResolver) ([]tracking.Content, error) {
	out := make([]tracking.Content, len(contents))
	copy(out, contents)
	ids := make([]int64, 0, len(out))
	seen := make(map[int64]bool, len(out))
	for _, content := range out {
		id := content.CreatorID
		if id == 0 {
			id = historicalPersonalContentCreator(content.Owner)
		}
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || resolve == nil {
		return out, nil
	}
	profiles, err := resolve(ctx, ids)
	if err != nil {
		log.Printf("[content-author] warn operation=resolve_profiles author_count=%d error_type=%T", len(ids), err)
		return out, nil
	}
	for i := range out {
		id := out[i].CreatorID
		if id == 0 {
			id = historicalPersonalContentCreator(out[i].Owner)
		}
		profile, ok := profiles[id]
		name := strings.TrimSpace(profile.Nickname)
		if !ok || name == "" {
			continue
		}
		author := &tracking.ContentAuthor{DisplayName: name, Avatar: sanitizePublicImageURL(profile.Avatar)}
		if profile.FollowableDesigner {
			author.DesignerUserID = strconv.FormatInt(id, 10)
		}
		out[i].Author = author
	}
	return out, nil
}

// Designer follow targets use the same public-homepage eligibility rule as the
// designer directory. A private or unknown account keeps its display credit.
func makeContentAuthorProfileResolver(db *sql.DB) projectNoteProfileResolver {
	base := makeProjectNoteProfileResolver(db)
	return func(ctx context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		profiles, err := base(ctx, ids)
		if err != nil || len(profiles) == 0 {
			return profiles, err
		}
		query := tracking.SourceReadDB(ctx, db)
		followable, err := readFollowableContentAuthors(ctx, query, ids, profiles)
		if err != nil {
			log.Printf("[content-author] warn operation=resolve_followable_designers author_count=%d error_type=%T", len(ids), err)
			return profiles, nil
		}
		for _, id := range followable {
			profile := profiles[id]
			profile.FollowableDesigner = true
			profiles[id] = profile
		}
		return profiles, nil
	}
}

func readFollowableContentAuthors(ctx context.Context, query model.SQLProfileQueryer, ids []int64, profiles map[int64]model.UserProfilePresentation) ([]int64, error) {
	placeholders, args := legacyBatchArgs(ids)
	rows, err := query.QueryContext(ctx, `SELECT u.id, u.username, u.user_type, p.designer_visible,
		COALESCE(p.service_title, ''), COALESCE(p.designer_bio, ''), COALESCE(p.specialty_styles, ''),
		EXISTS(SELECT 1 FROM templates t WHERE t.creator_user_id = u.id AND t.status = 'published')
		FROM users u JOIN user_profiles p ON p.user_id = u.id WHERE u.id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	followable := make([]int64, 0, len(profiles))
	for rows.Next() {
		var user model.User
		var profile model.UserProfile
		var hasWorks int64
		if err := rows.Scan(&user.ID, &user.Username, &user.UserType, &profile.DesignerVisible,
			&profile.ServiceTitle, &profile.DesignerBio, &profile.SpecialtyStyles, &hasWorks); err != nil {
			return nil, err
		}
		author, ok := profiles[user.ID]
		if !ok {
			continue
		}
		profile.Nickname, profile.Avatar = author.Nickname, author.Avatar
		if isDesignerPublicVisible(&user, &profile, hasWorks) {
			followable = append(followable, user.ID)
		}
	}
	return followable, rows.Err()
}

type publicContentIdentityPolicy struct {
	auth   gin.HandlerFunc
	load   miniprogramProfileLoader
	verify func(context.Context, int64) error
}

func verifyPublicContentAccount(ctx context.Context, db *sql.DB, account int64) error {
	if db == nil || account <= 0 {
		return &tracking.Error{Status: http.StatusUnauthorized, Message: "账号登录状态无效"}
	}
	var found int
	err := tracking.SourceReadDB(ctx, db).QueryRowContext(ctx, `SELECT 1 FROM users WHERE id=? AND user_type='miniprogram' AND COALESCE(status,'active')='active'`, account).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return &tracking.Error{Status: http.StatusUnauthorized, Message: "账号登录状态无效"}
	}
	if err != nil {
		return tracking.ErrUnavailable
	}
	return nil
}

func requirePublicContentIdentity(c *gin.Context, content tracking.Content, access ...publicContentIdentityPolicy) bool {
	_, allowed := checkPublicContentIdentity(c, content, access...)
	return allowed
}

// checkPublicContentIdentity returns an actor only if the existing transport,
// active-account and profile policies all verified this protected request.
func checkPublicContentIdentity(c *gin.Context, content tracking.Content, access ...publicContentIdentityPolicy) (int64, bool) {
	if !tracking.ContentRequiresLogin(content) {
		return 0, true
	}
	c.Header("X-Content-Requires-Login", "1")
	c.Header("Cache-Control", "private,no-store")
	if len(access) != 1 || access[0].auth == nil || access[0].load == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "用户身份暂时无法核验"})
		return 0, false
	}
	access[0].auth(c)
	if c.IsAborted() {
		return 0, false
	}
	account := GetTokenUserID(c)
	if account <= 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未登录"})
		return 0, false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	if access[0].verify != nil {
		if err := access[0].verify(ctx, account); err != nil {
			trackingResponse(c, nil, err)
			return 0, false
		}
	}
	profile, err := access[0].load(ctx, account)
	if err != nil {
		log.Printf("[content-access] error reason=profile_read_failed error_type=%T", err)
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "用户资料暂时无法核验，请重试"})
		return 0, false
	}
	missing := miniprogramProfileMissingFields(profile)
	if len(missing) > 0 {
		c.AbortWithStatusJSON(http.StatusPreconditionRequired, gin.H{
			"code": 428,
			"msg":  "请先补充头像和昵称",
			"data": gin.H{"requires_login": true, "profile_required": true, "missing_fields": missing},
		})
		return 0, false
	}
	if access[0].verify == nil {
		// Legacy callers may check the profile without proving the account is still active.
		return 0, true
	}
	return account, true
}

func registerPublicContentReadHandler(group *gin.RouterGroup, svc *tracking.Service, profiles projectNoteProfileResolver, access ...publicContentIdentityPolicy) {
	registerPublicDocumentPreviewHandlers(group, svc, access...)
	group.GET("/contents/:id/versions/:version/share-cover", func(c *gin.Context) { servePublicContentShareCover(c, svc) })
	group.GET("/contents/:id/versions/:version/share-preview", trackingEntryRateLimit(), func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		version, err := strconv.Atoi(c.Param("version"))
		if err != nil || version < 1 {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "素材版本无效"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		content, err := svc.ReadContent(ctx, c.Param("id"), version)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if content.ID != c.Param("id") || content.Version != version || content.ReadOnly ||
			content.ProjectID != "" || !tracking.ContentRequiresLogin(content) {
			trackingResponse(c, nil, &tracking.Error{Status: 404, Message: "内容不可访问"})
			return
		}
		// Resolve current visibility instead of trusting a cached byline from the published snapshot.
		content.Author = nil
		content, err = presentContentAuthor(ctx, content, profiles)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		card := gin.H{"content_id": content.ID, "version": content.Version, "title": content.Title}
		if author := content.Author; author != nil && author.DesignerUserID != "" && usableDesignerName(author.DisplayName) {
			byline := gin.H{"display_name": author.DisplayName}
			if author.Avatar != "" {
				byline["avatar"] = author.Avatar
			}
			card["author"] = byline
			// 首屏只在当前版本的有效卡片确由作者分享时才称其为分享人。
			if token := c.GetHeader("X-Share-Token"); token != "" {
				share, resolveErr := svc.ResolveShareRecord(ctx, token)
				if resolveErr == nil && share.Origin == "miniprogram" && share.Route == "pages/contentreader/contentreader" &&
					share.Content == content.ID && share.Version == content.Version && share.Sharer == "u:"+author.DesignerUserID {
					card["shared_by_author"] = true
				}
			}
		}
		if summary := friendCardSummary(content); summary != "" {
			card["summary"] = summary
		}
		trackingResponse(c, card, nil)
	})
	group.GET("/contents/:id/versions/:version", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		version, err := strconv.Atoi(c.Param("version"))
		if err != nil || version < 1 {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "素材版本无效"})
			return
		}
		id := c.Param("id")
		content, err := svc.ReadContent(c.Request.Context(), id, version)
		if err == nil {
			readerID, allowed := checkPublicContentIdentity(c, content, access...)
			if !allowed {
				return
			}
			content, err = presentContentAuthor(c.Request.Context(), content, profiles)
			if err == nil && content.Type == "document" {
				trackingResponse(c, publicDocumentContent{
					ContentID: content.ID, ContentVersion: content.Version, Title: content.Title,
					Type: content.Type, Status: content.Status, BodyFormat: content.BodyFormat, Author: content.Author,
					RequiresLogin: content.RequiresLogin,
				}, nil)
				return
			}
			if err == nil && readerID > 0 && content.RequiresLogin && content.ID == id && content.Version == version {
				// This is an assertion about the current response only, not a
				// credential for a future content, media or tracking request.
				imageID, videoID := readerPreviewSelection(content)
				miniprogramArticleLayoutResponse(c, publicProtectedReaderContent{
					Content: content, ProtectedReaderAccessConfirmed: true, ProtectedReaderAccountID: readerID,
					ReaderPreviewMediaID: imageID, ReaderPosterVideoID: videoID, ReaderPosterPrebuilt: videoID != "",
				}, nil)
				return
			}
		}
		miniprogramArticleLayoutResponse(c, content, err)
	})
}

// The reader uses share_copy as the public friend-card title (80 UTF-16 units).
// Forty runes fit even when every character needs a surrogate pair. Never excerpt blocks.
func friendCardSummary(content tracking.Content) string {
	if content.BodyFormat != "article_v2" {
		return ""
	}
	var card struct {
		ShareCopy string `json:"share_copy"`
	}
	if err := json.Unmarshal([]byte(content.Body), &card); err != nil {
		log.Printf("[content-preview] warn operation=read_share_copy error_type=%T", err)
		return ""
	}
	text := []rune(strings.Join(strings.Fields(card.ShareCopy), " "))
	return string(text[:min(len(text), 40)])
}

type publicProtectedReaderContent struct {
	tracking.Content
	ProtectedReaderAccessConfirmed bool   `json:"protected_reader_access_confirmed"`
	ProtectedReaderAccountID       int64  `json:"protected_reader_account_id"`
	ReaderPreviewMediaID           string `json:"reader_preview_media_id,omitempty"`
	ReaderPosterVideoID            string `json:"reader_poster_video_id,omitempty"`
	ReaderPosterPrebuilt           bool   `json:"reader_poster_prebuilt,omitempty"`
}

type publicDocumentContent struct {
	ContentID      string                  `json:"content_id"`
	ContentVersion int                     `json:"version"`
	Title          string                  `json:"title"`
	Type           string                  `json:"type"`
	Status         string                  `json:"status"`
	BodyFormat     string                  `json:"body_format"`
	Author         *tracking.ContentAuthor `json:"author,omitempty"`
	RequiresLogin  bool                    `json:"requires_login,omitempty"`
}

func presentContentAuthor(ctx context.Context, content tracking.Content, resolve projectNoteProfileResolver) (tracking.Content, error) {
	contents, err := presentContentAuthors(ctx, []tracking.Content{content}, resolve)
	if err != nil {
		return tracking.Content{}, err
	}
	return contents[0], nil
}

func presentContentList(ctx context.Context, list tracking.List, resolve projectNoteProfileResolver) (tracking.List, error) {
	contents, ok := list.Items.([]tracking.Content)
	if !ok {
		return list, tracking.ErrUnavailable
	}
	presented, err := presentContentAuthors(ctx, contents, resolve)
	if err != nil {
		return list, err
	}
	list.Items = presented
	return list, nil
}
