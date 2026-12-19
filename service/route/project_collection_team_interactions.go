package route

import (
	"context"
	"log"
	"strconv"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func registerTeamNoteInteractionHandlers(collections *gin.RouterGroup, svc *tracking.Service, profiles projectNoteProfileResolver, scope func(*gin.Context) tracking.Scope) {
	h := contentInteractionHandler{service: svc, profiles: profiles}
	base := collections.Group("/:id/team/folders/:folder/items/:content/versions/:version/interactions", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		ctx, cancel := context.WithTimeout(c.Request.Context(), interactionRequestTimeout(c))
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
		if c.Writer.Status() >= 500 {
			log.Printf("[team-note-interactions] error route=%s status=%d", c.FullPath(), c.Writer.Status())
		}
	})
	handle := func(action func(*gin.Context, tracking.Scope, tracking.TeamCollectionNoteRef)) gin.HandlerFunc {
		return func(c *gin.Context) {
			version, ok := projectCollectionTeamVersion(c)
			if !ok {
				return
			}
			action(c, scope(c), tracking.TeamCollectionNoteRef{
				RootID: c.Param("id"), FolderID: c.Param("folder"), ContentID: c.Param("content"), Version: version,
			})
		}
	}

	base.GET("", handle(func(c *gin.Context, reader tracking.Scope, ref tracking.TeamCollectionNoteRef) {
		limit, _ := strconv.Atoi(c.Query("limit"))
		out, err := svc.TeamNoteInteractions(c.Request.Context(), reader, ref, c.Query("cursor"), limit)
		h.presentInteractions(c, out, err)
	}))
	base.POST("/comments", handle(func(c *gin.Context, reader tracking.Scope, ref tracking.TeamCollectionNoteRef) {
		var input contentCommentInput
		if !trackingBind(c, &input) {
			return
		}
		comment, err := svc.AddTeamNoteReply(c.Request.Context(), reader, ref, input.ParentID, input.Text)
		h.presentComment(c, comment, err)
	}))
	base.DELETE("/comments/:comment_id", handle(func(c *gin.Context, reader tracking.Scope, ref tracking.TeamCollectionNoteRef) {
		err := svc.DeleteTeamNoteComment(c.Request.Context(), reader, ref, c.Param("comment_id"))
		trackingResponse(c, gin.H{"deleted": err == nil}, err)
	}))
	reaction := func(set func(context.Context, tracking.Scope, tracking.TeamCollectionNoteRef, bool) (int, error)) gin.HandlerFunc {
		return handle(func(c *gin.Context, reader tracking.Scope, ref tracking.TeamCollectionNoteRef) {
			active, ok := bindContentReaction(c)
			if !ok {
				return
			}
			count, err := set(c.Request.Context(), reader, ref, active)
			trackingResponse(c, gin.H{"active": active, "count": count}, err)
		})
	}
	base.POST("/like", reaction(svc.SetTeamNoteLike))
	base.POST("/favorite", reaction(svc.SetTeamNoteFavorite))
	base.POST("/comments/:comment_id/like", handle(func(c *gin.Context, reader tracking.Scope, ref tracking.TeamCollectionNoteRef) {
		active, ok := bindContentReaction(c)
		if !ok {
			return
		}
		count, err := svc.SetTeamNoteCommentLike(c.Request.Context(), reader, ref, c.Param("comment_id"), active)
		trackingResponse(c, gin.H{"active": active, "count": count}, err)
	}))
}
