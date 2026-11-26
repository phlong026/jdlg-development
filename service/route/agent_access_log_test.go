package route

import (
	"bytes"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAgentAccessLogsAndRecoveryExcludeCredentialsInEveryGinMode(t *testing.T) {
	priorMode, priorOut, priorErr, priorLog := gin.Mode(), gin.DefaultWriter, gin.DefaultErrorWriter, log.Writer()
	defer func() {
		gin.SetMode(priorMode)
		gin.DefaultWriter, gin.DefaultErrorWriter = priorOut, priorErr
		log.SetOutput(priorLog)
	}()
	for _, mode := range []string{gin.DebugMode, gin.ReleaseMode} {
		t.Run(mode, func(t *testing.T) {
			gin.SetMode(mode)
			var raw, recovery, safe bytes.Buffer
			gin.DefaultWriter, gin.DefaultErrorWriter = &raw, &recovery
			log.SetOutput(&safe)
			r := gin.New()
			// Match main.go's order. The inner safe recovery must intercept the
			// panic before Gin can dump request headers or the panic payload.
			r.Use(gin.LoggerWithConfig(gin.LoggerConfig{Output: gin.DefaultWriter, Skip: SkipPhase3RawAccessLog}))
			r.Use(gin.Recovery(), Phase3AccessLog())
			r.GET("/api/v1/miniprogram/agent", func(c *gin.Context) { c.Status(http.StatusOK) })
			r.GET("/api/v1/miniprogram/agent/runs/:task", func(c *gin.Context) { c.Status(http.StatusOK) })
			r.POST("/api/v1/miniprogram/agent/runs", func(c *gin.Context) { panic("private-agent-panic") })
			r.POST("/api/v1/management/ai/agent/models/:code", func(c *gin.Context) {
				panic(&net.OpError{Op: "private-agent-network", Net: "tcp", Err: &os.SyscallError{Syscall: "private-agent-syscall", Err: syscall.EPIPE}})
			})
			r.GET("/api/v1/miniprogram/agent/runs/:task/events", func(c *gin.Context) {
				c.Header("Content-Type", "text/event-stream")
				_, _ = c.Writer.WriteString(": heartbeat\n\n")
				c.Writer.Flush()
				panic("private-stream-panic")
			})
			r.GET("/api/v1/miniprogram/agentfoo/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
			raw.Reset()
			for _, tc := range []struct {
				method, target string
				status         int
			}{
				{"GET", "/api/v1/miniprogram/agent?query=private-agent-query", 200},
				{"GET", "/api/v1/miniprogram/agent/runs/private-task-id?query=private-agent-query", 200},
				{"POST", "/api/v1/miniprogram/agent/runs?query=private-agent-query", 500},
				{"POST", "/api/v1/management/ai/agent/models/private-model-code?query=private-agent-query", 500},
				{"GET", "/api/v1/miniprogram/agent/unmatched/private-task-id?query=private-agent-query", 404},
				{"GET", "/api/v1/miniprogram/agent/runs/private-task-id/events?query=private-agent-query", 200},
			} {
				request := httptest.NewRequest(tc.method, tc.target, strings.NewReader(`{"prompt":"private-agent-body"}`))
				for _, header := range []string{"Authorization", "Token", "Token-Signature", "Sin", "MD5-Signature", "Pass"} {
					request.Header.Set(header, "private-agent-header-"+header)
				}
				response := httptest.NewRecorder()
				r.ServeHTTP(response, request)
				if response.Code != tc.status {
					t.Fatalf("unexpected response status: got=%d want=%d", response.Code, tc.status)
				}
				if strings.Contains(tc.target, "/events?") && response.Body.String() != ": heartbeat\n\n" {
					t.Fatal("recovery appended JSON to an already-written SSE response")
				}
				if strings.Contains(response.Body.String(), "private-") {
					t.Fatal("panic data was exposed in the response")
				}
			}
			joined := raw.String() + recovery.String() + safe.String()
			for _, marker := range []string{"private-agent", "private-stream", "private-task", "private-model", "Token-Signature", "MD5-Signature"} {
				if strings.Contains(joined, marker) {
					t.Fatalf("private request data entered logs: %s", marker)
				}
			}
			if raw.Len() != 0 || recovery.Len() != 0 || !strings.Contains(safe.String(), "/api/v1/miniprogram/agent/runs/:task") || !strings.Contains(safe.String(), "request_panic") {
				t.Fatal("Agent requests did not remain inside sanitized observability")
			}
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/miniprogram/agentfoo/ping?legacy=observable", nil))
			if !strings.Contains(raw.String(), "legacy=observable") {
				t.Fatal("exact namespace protection disabled unrelated access logs")
			}
		})
	}
}
