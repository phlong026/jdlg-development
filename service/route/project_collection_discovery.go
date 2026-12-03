package route

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

func collectionCuratorNames(ctx context.Context, ids []int64, resolve projectNoteProfileResolver) map[int64]string {
	if resolve == nil || len(ids) == 0 {
		return nil
	}
	profiles, err := resolve(ctx, ids)
	if err != nil {
		log.Printf("[collection] warn operation=curator_profiles count=%d error_type=%T", len(ids), err)
		return nil
	}
	names := make(map[int64]string, len(profiles))
	for id, profile := range profiles {
		names[id] = strings.TrimSpace(profile.Nickname)
	}
	return names
}

func newProjectCollectionDiscoveryHandler(svc *tracking.Service, profiles projectNoteProfileResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		scope := c.MustGet("workbench.scope").(tracking.Scope)
		var memberID int64
		if values := c.QueryArray("member_id"); len(values) > 0 {
			id, err := strconv.ParseUint(values[0], 10, 63)
			if len(values) != 1 || err != nil || id == 0 {
				trackingResponse(c, nil, &tracking.Error{Status: http.StatusBadRequest, Message: "成员标识无效"})
				return
			}
			memberID = int64(id)
		}
		limit, _ := strconv.Atoi(c.Query("limit"))
		out, err := svc.DiscoverProjectCollections(c.Request.Context(), scope, c.Query("cursor"), limit, memberID)
		if err == nil {
			ids := make([]int64, 0, len(out.Items))
			seen := map[int64]bool{}
			for _, item := range out.Items {
				if item.CuratorID > 0 && !seen[item.CuratorID] {
					ids = append(ids, item.CuratorID)
					seen[item.CuratorID] = true
				}
			}
			names := collectionCuratorNames(c.Request.Context(), ids, profiles)
			for i := range out.Items {
				out.Items[i].CuratorName = names[out.Items[i].CuratorID]
			}
		}
		trackingResponse(c, out, err)
	}
}

func newProjectCollectionDiscoveryMembersHandler(svc *tracking.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		scope := c.MustGet("workbench.scope").(tracking.Scope)
		limit, _ := strconv.Atoi(c.Query("limit"))
		out, err := svc.ProjectCollectionDiscoveryMembers(c.Request.Context(), scope, c.Query("cursor"), limit)
		trackingResponse(c, out, err)
	}
}
