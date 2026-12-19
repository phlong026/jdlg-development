package route

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

type contentInteractionHandler struct {
	service  *tracking.Service
	profiles projectNoteProfileResolver
	access   publicContentIdentityPolicy
}

type contentCommentAuthor struct {
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar,omitempty"`
}

type contentCommentPresentation struct {
	ID        string               `json:"comment_id"`
	ParentID  string               `json:"parent_id"`
	IsAuthor  bool                 `json:"is_author"`
	Liked     bool                 `json:"liked"`
	LikeCount int                  `json:"like_count"`
	Text      string               `json:"text"`
	CreatedAt time.Time            `json:"created_at"`
	Mine      bool                 `json:"mine"`
	Author    contentCommentAuthor `json:"author"`
}

type contentInteractionPresentation struct {
	CommentThreads bool                         `json:"comment_threads"`
	LikeCount      int                          `json:"like_count"`
	FavoriteCount  int                          `json:"favorite_count"`
	CommentCount   int                          `json:"comment_count"`
	Liked          bool                         `json:"liked"`
	Favorited      bool                         `json:"favorited"`
	Comments       []contentCommentPresentation `json:"comments"`
	NextCursor     string                       `json:"next_cursor,omitempty"`
}

func parseContentInteractionTarget(c *gin.Context) (string, int, error) {
	version, err := strconv.Atoi(c.Param("version"))
	if err != nil || version <= 0 {
		return "", 0, &tracking.Error{Status: http.StatusNotFound, Message: "内容不可访问"}
	}
	return c.Param("id"), version, nil
}

func (h contentInteractionHandler) presentComments(ctx context.Context, comments []tracking.ContentComment) []contentCommentPresentation {
	ids := make([]int64, 0, len(comments))
	seen := map[int64]bool{}
	for _, comment := range comments {
		if comment.ActorID > 0 && !seen[comment.ActorID] {
			seen[comment.ActorID] = true
			ids = append(ids, comment.ActorID)
		}
	}
	profiles := map[int64]model.UserProfilePresentation{}
	if h.profiles != nil && len(ids) > 0 {
		var err error
		profiles, err = h.profiles(ctx, ids)
		if err != nil {
			log.Printf("[content-interactions] error operation=profile_projection error_type=%T", err)
			profiles = map[int64]model.UserProfilePresentation{}
		}
	}
	out := make([]contentCommentPresentation, 0, len(comments))
	for _, comment := range comments {
		profile := profiles[comment.ActorID]
		nickname := strings.TrimSpace(profile.Nickname)
		if nickname == "" {
			nickname = "微信用户"
		}
		out = append(out, contentCommentPresentation{
			ID: comment.ID, Text: comment.Text, CreatedAt: comment.CreatedAt, Mine: comment.Mine,
			ParentID: comment.ParentID, IsAuthor: comment.IsAuthor, Liked: comment.Liked, LikeCount: comment.LikeCount,
			Author: contentCommentAuthor{Nickname: nickname, Avatar: sanitizePublicImageURL(profile.Avatar)},
		})
	}
	return out
}

func (h contentInteractionHandler) presentInteractions(c *gin.Context, interactions tracking.ContentInteractions, err error) {
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	comments := h.presentComments(c.Request.Context(), interactions.Comments)
	trackingResponse(c, contentInteractionPresentation{
		CommentThreads: interactions.CommentThreads,
		LikeCount:      interactions.LikeCount, FavoriteCount: interactions.FavoriteCount, CommentCount: interactions.CommentCount,
		Liked: interactions.Liked, Favorited: interactions.Favorited, Comments: comments, NextCursor: interactions.NextCursor,
	}, nil)
}

func (h contentInteractionHandler) presentComment(c *gin.Context, comment tracking.ContentComment, err error) {
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	presented := h.presentComments(c.Request.Context(), []tracking.ContentComment{comment})
	trackingResponse(c, presented[0], nil)
}

func requestedCommentPage(c *gin.Context) tracking.CommentPage {
	limit, _ := strconv.Atoi(c.Query("limit"))
	values := c.QueryArray("comment_threads")
	return tracking.CommentPage{Cursor: c.Query("cursor"), Limit: limit, IncludeReplies: len(values) == 1 && values[0] == "1"}
}

func (h contentInteractionHandler) get(c *gin.Context) {
	id, version, err := parseContentInteractionTarget(c)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	actor := GetTokenUserID(c)
	out, err := h.service.ContentInteractions(c.Request.Context(), id, version, actor, requestedCommentPage(c))
	if out.RequiresLogin {
		// optionalAuth already verified a supplied signature. Reuse the reader's
		// account and profile checks before projecting any commenter profiles.
		if actor > 0 {
			h.access.auth = func(c *gin.Context) { c.Next() }
		}
		if !requirePublicContentIdentity(c, tracking.Content{ContentOrigin: tracking.ContentOriginWorkbench}, h.access) {
			return
		}
	}
	h.presentInteractions(c, out, err)
}

type contentCommentInput struct {
	Text     string `json:"text"`
	ParentID string `json:"parent_id"`
}

func (h contentInteractionHandler) addComment(c *gin.Context) {
	id, version, err := parseContentInteractionTarget(c)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	var input contentCommentInput
	if !trackingBind(c, &input) {
		return
	}
	comment, err := h.service.AddContentReply(c.Request.Context(), id, version, GetTokenUserID(c), input.ParentID, input.Text)
	h.presentComment(c, comment, err)
}

func bindContentReaction(c *gin.Context) (bool, bool) {
	var input struct {
		Active *bool `json:"active"`
	}
	if !trackingBind(c, &input) {
		return false, false
	}
	if input.Active == nil {
		trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "active字段不能为空"})
		return false, false
	}
	return *input.Active, true
}

func (h contentInteractionHandler) setLike(c *gin.Context) {
	h.setReaction(c, h.service.SetContentLike)
}

func (h contentInteractionHandler) setCommentLike(c *gin.Context) {
	h.setReaction(c, func(ctx context.Context, id string, version int, actor int64, active bool) (int, error) {
		return h.service.SetContentCommentLike(ctx, id, version, actor, c.Param("comment_id"), active)
	})
}

func (h contentInteractionHandler) setFavorite(c *gin.Context) {
	h.setReaction(c, h.service.SetContentFavorite)
}

func (h contentInteractionHandler) setReaction(c *gin.Context, set func(context.Context, string, int, int64, bool) (int, error)) {
	id, version, err := parseContentInteractionTarget(c)
	if err != nil {
		trackingResponse(c, nil, err)
		return
	}
	active, ok := bindContentReaction(c)
	if !ok {
		return
	}
	count, err := set(c.Request.Context(), id, version, GetTokenUserID(c), active)
	trackingResponse(c, gin.H{"active": active, "count": count}, err)
}

func (h contentInteractionHandler) deleteComment(c *gin.Context) {
	id, version, err := parseContentInteractionTarget(c)
	if err == nil {
		err = h.service.DeleteContentComment(c.Request.Context(), id, version, GetTokenUserID(c), c.Param("comment_id"))
	}
	trackingResponse(c, gin.H{"deleted": err == nil}, err)
}

func interactionRequestTimeout(c *gin.Context) time.Duration {
	// New comments and replies include a moderation scan of up to 20 seconds.
	if c.Request.Method == http.MethodPost && strings.HasSuffix(c.FullPath(), "/interactions/comments") {
		return 30 * time.Second
	}
	return 8 * time.Second
}

func registerContentInteractionRoutes(pub *gin.RouterGroup, service *tracking.Service, users *model.UserModel, codes *model.CodeSessionRedisModel, profiles projectNoteProfileResolver, access ...publicContentIdentityPolicy) {
	h := contentInteractionHandler{service: service, profiles: profiles}
	if len(access) == 1 {
		h.access = access[0]
	}
	if h.access.auth == nil {
		h.access.auth = TokenAuthRequired(codes)
	}
	base := pub.Group("/contents/:id/versions/:version/interactions", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), interactionRequestTimeout(c))
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Header("Cache-Control", "private, no-store")
		c.Next()
		if c.Writer.Status() >= 500 {
			log.Printf("[content-interactions] error route=%s status=%d", c.FullPath(), c.Writer.Status())
		}
	})
	optionalAuth := func(c *gin.Context) {
		if c.GetHeader("token") == "" {
			c.Next()
			return
		}
		h.access.auth(c)
	}
	base.GET("", optionalAuth, MiniprogramBannedBlock(users), h.get)
	authed := base.Group("", TokenAuthRequired(codes), MiniprogramBannedBlock(users))
	authed.POST("/comments", h.addComment)
	authed.POST("/comments/:comment_id/like", h.setCommentLike)
	authed.POST("/like", h.setLike)
	authed.POST("/favorite", h.setFavorite)
	authed.DELETE("/comments/:comment_id", h.deleteComment)
}
