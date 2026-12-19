package route

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/model"
	"service/tracking"
)

type agentProjectContextAPI interface {
	Bind(context.Context, int64, string, agent.ProjectBindingInput) (*model.AgentProjectContext, error)
	Get(context.Context, int64, string) (*model.AgentProjectContext, error)
	View(context.Context, int64, string) (*agent.ProjectContextView, error)
	SavePreference(context.Context, int64, string, agent.ProjectPreferenceInput) (*model.AgentProjectPreference, error)
	Preferences(context.Context, int64, string) ([]model.AgentProjectPreference, error)
	DeletePreference(context.Context, int64, string, string) error
}

type agentProjectBindingRequest struct {
	ProjectID string `json:"project_id"`
}
type agentProjectPreferenceRequest struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// newAgentProjectBindingResolver checks current project membership before any
// project text is copied into an Agent conversation. A project id from the
// client is therefore a lookup key, never authority.
func newAgentProjectBindingResolver(svc *tracking.Service, users *model.UserModel) agent.ProjectAccessResolver {
	return func(ctx context.Context, userID int64, projectID string) (agent.ProjectBindingInput, error) {
		if svc == nil || users == nil || users.DB == nil || userID <= 0 || strings.TrimSpace(projectID) == "" {
			return agent.ProjectBindingInput{}, tracking.ErrUnavailable
		}
		scope, err := loadMiniTrackingMaterialScope(ctx, users.DB, svc.Config.Tenant, userID)
		if err != nil {
			return agent.ProjectBindingInput{}, err
		}
		detail, err := svc.ProjectNoteGetProjectDetail(ctx, scope, projectID)
		if err != nil {
			var access *tracking.Error
			if errors.As(err, &access) && (access.Status == http.StatusForbidden || access.Status == http.StatusNotFound) {
				return agent.ProjectBindingInput{}, model.ErrAgentProjectContextNotFound
			}
			return agent.ProjectBindingInput{}, err
		}
		out := agent.ProjectBindingInput{ProjectID: detail.Project.ID, Project: agent.ProjectContextProject{Name: detail.Project.Name, Location: detail.Project.Location, BuildingArea: detail.Project.BuildingArea, Floors: detail.Project.Floors, Style: detail.Project.Style, Status: detail.Project.Status, Revision: detail.Project.Revision}}
		for _, note := range detail.Notes {
			out.Notes = append(out.Notes, agent.ProjectContextNote{ID: note.ID, Title: note.Title, Body: note.Body, UpdatedAt: note.UpdatedAt})
		}
		return out, nil
	}
}

func registerAgentProjectRoutes(group *gin.RouterGroup, service agentProjectContextAPI, resolve agent.ProjectAccessResolver) {
	if group == nil || service == nil || resolve == nil {
		return
	}
	group.POST("/conversations/:conversation_id/project-binding", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		var request agentProjectBindingRequest
		if !agentProjectBind(c, &request) {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		input, err := resolve(ctx, userID, strings.TrimSpace(request.ProjectID))
		if err == nil {
			_, err = service.Bind(ctx, userID, c.Param("conversation_id"), input)
		}
		if err != nil {
			agentProjectFailure(c, err)
			return
		}
		bound, err := service.View(ctx, userID, c.Param("conversation_id"))
		if err != nil {
			agentProjectFailure(c, err)
			return
		}
		agentHTTPOK(c, bound)
	})
	group.GET("/conversations/:conversation_id/project-context", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		bound, err := service.View(ctx, userID, c.Param("conversation_id"))
		if err != nil {
			agentProjectFailure(c, err)
			return
		}
		agentHTTPOK(c, bound)
	})
	group.GET("/projects/:project_id/preferences", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		items, err := service.Preferences(ctx, userID, c.Param("project_id"))
		if err != nil {
			agentProjectFailure(c, err)
			return
		}
		agentHTTPOK(c, gin.H{"items": items})
	})
	group.PUT("/projects/:project_id/preferences", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		var request agentProjectPreferenceRequest
		if !agentProjectBind(c, &request) {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		item, err := service.SavePreference(ctx, userID, c.Param("project_id"), agent.ProjectPreferenceInput{Key: request.Key, Value: request.Value})
		if err != nil {
			agentProjectFailure(c, err)
			return
		}
		agentHTTPOK(c, item)
	})
	group.DELETE("/projects/:project_id/preferences/:key", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		if err := service.DeletePreference(ctx, userID, c.Param("project_id"), c.Param("key")); err != nil {
			agentProjectFailure(c, err)
			return
		}
		agentHTTPOK(c, gin.H{"deleted": true})
	})
}

func agentProjectBind(c *gin.Context, value any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 12<<10)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		agentHTTPError(c, http.StatusBadRequest, "项目绑定参数无效")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		agentHTTPError(c, http.StatusBadRequest, "项目绑定参数无效")
		return false
	}
	return true
}

func agentProjectFailure(c *gin.Context, err error) {
	var trackingErr *tracking.Error
	if errors.As(err, &trackingErr) {
		agentHTTPError(c, trackingErr.Status, trackingErr.Message)
		return
	}
	switch {
	case errors.Is(err, model.ErrAgentProjectContextNotFound), errors.Is(err, model.ErrAgentRunNotFound):
		agentHTTPError(c, http.StatusNotFound, "项目、会话或偏好不存在")
	case errors.Is(err, model.ErrAgentProjectContextConflict):
		agentHTTPError(c, http.StatusConflict, "该会话已绑定其他项目，不能切换")
	case errors.Is(err, model.ErrAgentProjectContextInvalid), errors.Is(err, model.ErrAgentRunInvalid):
		agentHTTPError(c, http.StatusBadRequest, "项目绑定参数无效")
	default:
		agentHTTPError(c, http.StatusServiceUnavailable, "项目助手上下文暂不可用，请稍后重试")
	}
}
