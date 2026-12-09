package route

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

type commentWriteRecorder struct {
	writes []model.TemplateComment
}

func (r *commentWriteRecorder) Create(comment *model.TemplateComment) error {
	comment.ID = 9
	r.writes = append(r.writes, *comment)
	return nil
}

func (r *commentWriteRecorder) CountByTemplateID(int64) (int64, error) {
	return int64(len(r.writes)), nil
}

func TestTemplateCommentModeratesBeforeInsert(t *testing.T) {
	gin.SetMode(gin.TestMode)
	commentStore := &commentWriteRecorder{}
	var moderated []string
	var verdict error
	handler := templateCommentHandler{
		getTemplate: func(id int64) (*model.Template, error) {
			if id != 1 {
				return nil, errors.New("no template")
			}
			return &model.Template{Status: "published", PublishScope: "square"}, nil
		},
		comments: commentStore,
		moderate: func(_ context.Context, userID int64, scene int, texts ...string) error {
			if userID != 41 || scene != 2 {
				t.Fatalf("wrong moderation identity %d and scene %d", userID, scene)
			}
			moderated = append(moderated, texts...)
			return verdict
		},
	}
	router := gin.New()
	router.POST("/templates/:id/comments", func(c *gin.Context) {
		c.Set("code_session", &model.CodeSession{UserID: 41})
		handler.add(c)
	})
	post := func(path, body string, code int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != code {
			t.Fatalf("comment HTTP %d, want %d, %s", resp.Code, code, resp.Body.String())
		}
	}
	post("/templates/2/comments", `{"content":"不存在的模板"}`, http.StatusNotFound)
	post("/templates/1/comments", `{"content":"   "}`, http.StatusBadRequest)
	verdict = tracking.ErrWechatTextRejected
	post("/templates/1/comments", `{"content":"  审核未通过  "}`, http.StatusUnprocessableEntity)
	verdict = tracking.ErrUnavailable
	post("/templates/1/comments", `{"content":"服务异常"}`, http.StatusServiceUnavailable)
	verdict = nil
	post("/templates/1/comments", `{"content":"  允许发布  "}`, http.StatusOK)
	if got := strings.Join(moderated, "/"); got != "审核未通过/服务异常/允许发布" {
		t.Fatalf("unexpected moderation inputs %q", got)
	}
	if len(commentStore.writes) != 1 || commentStore.writes[0].Content != "允许发布" {
		t.Fatalf("unchecked comments reached storage: %+v", commentStore.writes)
	}
}
