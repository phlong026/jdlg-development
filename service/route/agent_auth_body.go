package route

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const agentAuthBodyLimit = int64(64 << 10)

// TokenAuthRequired also runs in the global profile gate, before the Agent
// handlers. Multipart attachments are signed as {} and must remain unread until
// the upload handler has acquired a slot and installed its size/time limits.
// Every other Agent request signs its actual, bounded body, regardless of a
// claimed Content-Type. Keep the existing signature behavior for other routes.
func tokenAuthBodyForSin(c *gin.Context) ([]byte, bool) {
	path := c.Request.URL.Path
	const root = "/api/v1/miniprogram/agent"
	isAgent := path == root || strings.HasPrefix(path, root+"/")
	if isAgent {
		c.Header("Cache-Control", "private, no-store")
		mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if c.Request.Method == http.MethodPost && path == root+"/attachments" && err == nil && mediaType == "multipart/form-data" {
			return []byte("{}"), true
		}
	}

	var body []byte
	if isAgent {
		var ok bool
		body, ok = readAgentAuthBody(c)
		if !ok {
			return nil, false
		}
	} else {
		var err error
		body, err = io.ReadAll(c.Request.Body)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": 400, "msg": FormatParamError("读取请求体失败: " + err.Error())})
			return nil, false
		}
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	if !isAgent && strings.Contains(c.GetHeader("Content-Type"), "multipart/form-data") {
		return []byte("{}"), true
	}
	return body, true
}

func readAgentAuthBody(c *gin.Context) ([]byte, bool) {
	if c.Request.ContentLength > agentAuthBodyLimit {
		agentHTTPError(c, http.StatusRequestEntityTooLarge, "请求内容超过大小限制")
		return nil, false
	}
	controller := http.NewResponseController(c.Writer)
	if err := controller.SetReadDeadline(time.Now().Add(10 * time.Second)); err == nil {
		defer controller.SetReadDeadline(time.Time{})
	} else if !errors.Is(err, http.ErrNotSupported) {
		agentHTTPError(c, http.StatusServiceUnavailable, "请求暂时无法处理，请稍后重试")
		return nil, false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, agentAuthBodyLimit)
	body, err := io.ReadAll(c.Request.Body)
	if err == nil {
		return body, true
	}
	var maxErr *http.MaxBytesError
	var timeoutErr net.Error
	switch {
	case errors.As(err, &maxErr):
		agentHTTPError(c, http.StatusRequestEntityTooLarge, "请求内容超过大小限制")
	case errors.As(err, &timeoutErr) && timeoutErr.Timeout():
		agentHTTPError(c, http.StatusRequestTimeout, "请求读取超时，请重试")
	default:
		agentHTTPError(c, http.StatusBadRequest, "读取请求内容失败")
	}
	return nil, false
}
