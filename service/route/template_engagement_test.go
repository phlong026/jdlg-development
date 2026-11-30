package route

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"service/model"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type templateEngagementStub struct {
	likes    int64
	liked    bool
	actor    int64
	template int64
	err      error
}

func (s *templateEngagementStub) SetTemplateExplicitLike(_ context.Context, actor, template int64, liked bool) error {
	s.actor, s.template, s.liked = actor, template, liked
	if liked {
		s.likes = 1
	} else {
		s.likes = 0
	}
	return s.err
}

func (s *templateEngagementStub) TemplateEngagement(_ context.Context, actor, template int64) (model.TemplateEngagement, error) {
	return model.TemplateEngagement{Likes: s.likes, Favorites: 7, Liked: actor == s.actor && template == s.template && s.liked}, s.err
}

func TestTemplateExplicitLikeIsIndependentFromFavorites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &templateEngagementStub{}
	lookup := func(id int64) (*model.Template, error) {
		if id != 42 {
			return nil, errors.New("not found")
		}
		return &model.Template{ID: id, Status: "published", PublishScope: "square"}, nil
	}
	router := gin.New()
	router.POST("/:id/explicit-like", newTemplateExplicitLikeHandler(store, lookup, func(*gin.Context) int64 { return 9 }))
	for _, tc := range []struct {
		path, payload, expected string
		status                  int
	}{
		{"/42/explicit-like", `{"liked":true}`, `"explicit_like_count":1`, http.StatusOK},
		{"/42/explicit-like", `{"liked":true}`, `"favorite_count":7`, http.StatusOK},
		{"/42/explicit-like", `{"liked":false}`, `"explicit_like_count":0`, http.StatusOK},
		{"/999/explicit-like", `{"liked":true}`, "模板不存在", http.StatusNotFound},
		{"/42/explicit-like", `{}`, "点赞状态", http.StatusBadRequest},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.payload))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		if recorder.Code != tc.status || !strings.Contains(recorder.Body.String(), tc.expected) {
			t.Fatalf("%s: status=%d body=%s", tc.path, recorder.Code, recorder.Body)
		}
	}
}
