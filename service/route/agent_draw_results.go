package route

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/component"
	"service/config"
	"service/model"
)

func agentDrawTask(task *model.AITask) bool {
	return task != nil && strings.HasPrefix(task.TaskNo, "agt_")
}

func agentDrawStorage() agent.ArtifactStorage {
	return agent.NewCOSArtifactStorage(component.GetCOSClient(), config.Get())
}

// Legacy task lists can still contain Agent children. Construct a fresh view,
// rather than subtracting a few known sensitive fields from an evolving result.
func agentDrawPublicResult(task *model.AITask, storage agent.ArtifactStorage) gin.H {
	if task == nil || !agentDrawTask(task) {
		return nil
	}
	result := gin.H{}
	var counters struct {
		Requested      int64 `json:"requested_count"`
		Generated      int64 `json:"generated_count"`
		Refunded       int64 `json:"refunded_stones"`
		RefundedImages int64 `json:"refunded_image_count"`
	}
	if json.Unmarshal([]byte(task.GetResultPayload()), &counters) == nil &&
		counters.Requested >= 1 && counters.Requested <= 3 && counters.Generated >= 0 && counters.Generated <= counters.Requested &&
		counters.Refunded >= 0 && counters.RefundedImages >= 0 && counters.RefundedImages <= counters.Requested {
		result["requested_count"], result["generated_count"] = counters.Requested, counters.Generated
		result["refunded_stones"], result["refunded_image_count"] = counters.Refunded, counters.RefundedImages
	}
	if task.Status != "success" || storage == nil {
		return result
	}
	images, err := model.AgentCompleteImages(task.GetResultPayload(), task.UserID, task.TaskNo)
	if err != nil {
		return result
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	previews, thumbnails := []string{}, []string{}
	for _, image := range images {
		url, err := storage.PreviewURL(ctx, image.Preview.ObjectKey)
		if err != nil {
			return result
		}
		previews = append(previews, url)
		thumbnail := url
		if image.Thumbnail != nil {
			if signed, err := storage.PreviewURL(ctx, image.Thumbnail.ObjectKey); err == nil {
				thumbnail = signed
			}
		}
		thumbnails = append(thumbnails, thumbnail)
	}
	if len(previews) > 0 {
		result["url"], result["images"] = previews[0], previews
		result["thumbnail_url"], result["thumbnail_urls"] = thumbnails[0], thumbnails
	}
	return result
}

func agentDrawPublicTask(task *model.AITask) gin.H {
	result := agentDrawPublicResult(task, agentDrawStorage())
	view := gin.H{"id": task.ID, "task_no": task.TaskNo, "scene": task.Scene,
		"status": task.Status, "stones_used": task.StonesUsed, "created_at": task.CreatedAt, "updated_at": task.UpdatedAt,
		"task_type": "ai_draw", "source": "agent", "result": result}
	for _, key := range []string{"thumbnail_url", "thumbnail_urls", "requested_count", "generated_count", "refunded_stones", "refunded_image_count"} {
		if value, ok := result[key]; ok {
			view[key] = value
		}
	}
	if task.Status == "failed" {
		view["error_message"] = "绘图未能完成，灵石已按实际结果结算"
	}
	return view
}

func agentDrawRawObject(task *model.AITask, index int) (model.AgentStoredObject, error) {
	if !agentDrawTask(task) || task.Status != "success" || index < 0 || index > 2 {
		return model.AgentStoredObject{}, model.ErrAgentArtifactNotFound
	}
	images, err := model.AgentCompleteImages(task.GetResultPayload(), task.UserID, task.TaskNo)
	if err != nil {
		return model.AgentStoredObject{}, err
	}
	// Legacy clients send the position in the displayed images array. A partial
	// success may leave holes in the provider's original manifest indexes.
	if index < len(images) {
		return images[index].Raw, nil
	}
	return model.AgentStoredObject{}, model.ErrAgentArtifactNotFound
}

// Called only after the legacy owner, success and phone-verification gates.
// Signing the original here does not add a second charge.
func serveAgentDrawOriginal(c *gin.Context, task *model.AITask, index int, file bool, storage agent.ArtifactStorage) {
	object, err := agentDrawRawObject(task, index)
	if err != nil || storage == nil {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "原图暂不可用"})
		return
	}
	c.Header("Cache-Control", "private, no-store")
	if !file {
		url, err := storage.PreviewURL(c.Request.Context(), object.ObjectKey)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "原图暂不可读取"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"url": url}})
		return
	}
	data, err := storage.Get(c.Request.Context(), object.ObjectKey, object.Size)
	hash := sha256.Sum256(data)
	if err != nil || int64(len(data)) != object.Size || hex.EncodeToString(hash[:]) != object.SHA256 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "原图暂不可读取"})
		return
	}
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "generated-image" + path.Ext(object.ObjectKey)}))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, object.MIMEType, data)
}
