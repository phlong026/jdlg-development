package route

import (
	"context"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func registerProjectNoteMemberHandlers(manage *gin.RouterGroup, svc *tracking.Service, deps projectNoteHandlerDeps) {
	manage.GET("/projects/:id/members", func(c *gin.Context) {
		limit, ok := projectNoteHistoryLimit(c)
		if !ok {
			return
		}
		names := func(ctx context.Context, ids []int64) (map[int64]string, error) {
			out := map[int64]string{}
			if deps.profiles == nil {
				return out, nil
			}
			profiles, err := deps.profiles(ctx, ids)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				out[id] = profiles[id].Nickname
			}
			return out, nil
		}
		page, err := svc.ProjectNoteListMembers(c.Request.Context(), projectNoteScope(c), c.Param("id"), limit, c.Query("cursor"), c.Query("q"), names)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		items, err := presentProjectNoteMembers(c.Request.Context(), page.Items, deps.profiles)
		if err != nil {
			trackingResponse(c, nil, tracking.ErrUnavailable)
			return
		}
		trackingResponse(c, struct {
			Items      []projectNoteMemberPresentation `json:"items"`
			NextCursor string                          `json:"next_cursor,omitempty"`
		}{items, page.NextCursor}, nil)
	})
}
