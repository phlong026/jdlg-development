package route

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
)

const agentUploadBodyLimit = int64(21 << 20)

type agentAttachmentAPI interface {
	PDFReference(context.Context, int64, string, int, string) (agent.AttachmentView, error)
	Upload(context.Context, int64, string, string, []byte) (agent.AttachmentView, error)
	Get(context.Context, int64, string) (agent.AttachmentView, error)
	Delete(context.Context, int64, string) error
}

func registerAgentAttachmentRoutes(g *gin.RouterGroup, service agentAttachmentAPI) {
	// Bound concurrent decoding as well as HTTP payload size.
	uploadSlots := make(chan struct{}, 2)
	g.POST("/attachments", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		select {
		case uploadSlots <- struct{}{}:
			defer func() { <-uploadSlots }()
		default:
			agentHTTPError(c, http.StatusTooManyRequests, "文件处理繁忙，请稍后重试")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		controller := http.NewResponseController(c.Writer)
		if err := controller.SetReadDeadline(time.Now().Add(45 * time.Second)); err == nil {
			defer controller.SetReadDeadline(time.Time{})
		} else if !errors.Is(err, http.ErrNotSupported) {
			agentHTTPError(c, http.StatusServiceUnavailable, "附件服务暂不可用，请稍后重试")
			return
		}
		if c.Request.ContentLength > agentUploadBodyLimit {
			agentHTTPError(c, http.StatusRequestEntityTooLarge, "上传内容超过大小限制")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, agentUploadBodyLimit)
		fileName, conversation, data, err := readAgentUpload(c.Request)
		if err != nil {
			var maxErr *http.MaxBytesError
			var timeoutErr net.Error
			if errors.As(err, &maxErr) {
				agentHTTPError(c, http.StatusRequestEntityTooLarge, "上传内容超过大小限制")
			} else if errors.As(err, &timeoutErr) && timeoutErr.Timeout() {
				agentHTTPError(c, http.StatusRequestTimeout, "上传超时，请重试")
			} else {
				agentHTTPError(c, http.StatusBadRequest, "请上传一个文件，并检查上传参数")
			}
			return
		}
		item, err := service.Upload(ctx, userID, conversation, fileName, data)
		if err != nil {
			agentAttachmentFailure(c, err)
			return
		}
		agentHTTPOK(c, item)
	})
	// Bind the exact source, page and retry key to the signed request path. Deliberately
	// separate from multipart uploads and from creating a billable Run.
	renderSlot := make(chan struct{}, 1)
	g.POST("/attachments/pdf-page", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		var req struct {
			AttachmentID    string `json:"attachment_id"`
			ClientRequestID string `json:"client_request_id"`
			Page            int    `json:"page"`
		}
		if !workbenchBind(c, &req) {
			return
		}
		selection := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%s", req.AttachmentID, req.Page, req.ClientRequestID)))
		if req.Page < 1 || req.Page > 500 || req.AttachmentID == "" || req.ClientRequestID == "" || c.Request.URL.RawQuery != fmt.Sprintf("selection=%x", selection) {
			agentHTTPError(c, http.StatusBadRequest, "请输入有效的 PDF 页码")
			return
		}
		select {
		case renderSlot <- struct{}{}:
			defer func() { <-renderSlot }()
		default:
			agentHTTPError(c, http.StatusTooManyRequests, "正在处理其他图纸，请稍后再试")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 16*time.Second)
		defer cancel()
		view, err := service.PDFReference(ctx, userID, req.AttachmentID, req.Page, req.ClientRequestID)
		if errors.Is(err, agent.ErrInvalidFile) {
			agentHTTPError(c, http.StatusBadRequest, "请检查 PDF 文件和页码")
			return
		}
		if err != nil {
			agentAttachmentFailure(c, err)
			return
		}
		agentHTTPOK(c, view)
	})
	g.GET("/attachments/:id", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		item, err := service.Get(ctx, userID, c.Param("id"))
		if err != nil {
			agentAttachmentFailure(c, err)
			return
		}
		agentHTTPOK(c, item)
	})
	g.DELETE("/attachments/:id", func(c *gin.Context) {
		userID := agentAuthenticatedUser(c)
		if userID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		defer cancel()
		if err := service.Delete(ctx, userID, c.Param("id")); err != nil {
			agentAttachmentFailure(c, err)
			return
		}
		agentHTTPOK(c, gin.H{"deleted": true})
	})
}

func readAgentUpload(r *http.Request) (fileName, conversation string, data []byte, err error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return "", "", nil, err
	}
	fields := make(map[string]string)
	for count := 0; ; count++ {
		part, readErr := reader.NextPart()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", "", nil, readErr
		}
		if count >= 3 {
			_ = part.Close()
			return "", "", nil, agent.ErrInvalidFile
		}
		name := part.FormName()
		if name == "file" && part.FileName() != "" && fileName == "" {
			fileName = part.FileName()
			data, err = io.ReadAll(io.LimitReader(part, (20<<20)+1))
			_ = part.Close()
			if err != nil {
				return "", "", nil, err
			}
			if len(data) > 20<<20 {
				return "", "", nil, &http.MaxBytesError{Limit: 20 << 20}
			}
			continue
		}
		if part.FileName() != "" || (name != "conversation_id" && name != "purpose") {
			_ = part.Close()
			return "", "", nil, agent.ErrInvalidFile
		}
		if _, duplicate := fields[name]; duplicate {
			_ = part.Close()
			return "", "", nil, agent.ErrInvalidFile
		}
		value, readErr := io.ReadAll(io.LimitReader(part, 129))
		_ = part.Close()
		if readErr != nil {
			return "", "", nil, readErr
		}
		if len(value) > 128 {
			return "", "", nil, agent.ErrInvalidFile
		}
		fields[name] = strings.TrimSpace(string(value))
	}
	if fileName == "" || len(data) == 0 || len(fields["conversation_id"]) > 40 || (fields["purpose"] != "" && fields["purpose"] != "user_input") {
		return "", "", nil, agent.ErrInvalidFile
	}
	return fileName, fields["conversation_id"], data, nil
}

func agentAuthenticatedUser(c *gin.Context) int64 {
	c.Header("Cache-Control", "private, no-store")
	userID := GetTokenUserID(c)
	if userID <= 0 {
		agentHTTPError(c, http.StatusUnauthorized, "请先登录")
		return 0
	}
	return userID
}

func agentHTTPOK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": data})
}

func agentHTTPError(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"code": status, "msg": message})
}

func agentAttachmentFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, agent.ErrNotFound):
		agentHTTPError(c, http.StatusNotFound, "附件或会话不存在")
	case errors.Is(err, agent.ErrConflict):
		agentHTTPError(c, http.StatusConflict, "附件已被任务引用或正在处理中")
	case errors.Is(err, agent.ErrInvalidFile):
		agentHTTPError(c, http.StatusBadRequest, "文件无效：支持 PDF（20MB）、图片（10MB）和 TXT/MD（2MB）")
	case errors.Is(err, agent.ErrQuota):
		agentHTTPError(c, http.StatusTooManyRequests, "临时附件空间已满，请删除未使用的附件后重试")
	default:
		// File contents, object keys, credentials and provider responses stay out
		// of user-visible errors and ordinary logs.
		log.Printf("[agent] operation=attachment failed error_type=%T", err)
		agentHTTPError(c, http.StatusServiceUnavailable, "附件服务暂不可用，请稍后重试")
	}
}

func startAgentAttachmentCleanup(parent context.Context, service *agent.AttachmentService) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cleanCtx, finish := context.WithTimeout(ctx, 30*time.Second)
				_, err := service.Cleanup(cleanCtx, 100)
				finish()
				if err != nil && ctx.Err() == nil {
					log.Printf("[agent] operation=attachment_cleanup failed error_type=%T", err)
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
