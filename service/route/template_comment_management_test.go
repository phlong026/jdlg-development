package route

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"service/model"
	"testing"

	"github.com/gin-gonic/gin"
)

type fakeTemplateCommentManagementStore struct {
	list             []*model.TemplateComment
	total            int64
	deleted          bool
	deleteTemplateID int64
	deleteCommentID  int64
	err              error
	listLimit        int
	listOffset       int
}

func (f *fakeTemplateCommentManagementStore) ListByTemplateID(_ int64, limit, offset int) ([]*model.TemplateComment, error) {
	f.listLimit, f.listOffset = limit, offset
	return f.list, f.err
}
func (f *fakeTemplateCommentManagementStore) CountByTemplateID(int64) (int64, error) {
	return f.total, f.err
}

func TestTemplateCommentManagementCapsHugePageBeforeCalculatingOffset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &fakeTemplateCommentManagementStore{}
	router := gin.New()
	registerTemplateCommentManagementRoutes(router.Group("/templates"), store)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/templates/12/comments?page=999999999&page_size=50", nil))
	if response.Code != http.StatusOK || store.listLimit != 50 || store.listOffset != (maxTemplateCommentManagementPage-1)*50 {
		t.Fatalf("status=%d limit=%d offset=%d body=%s", response.Code, store.listLimit, store.listOffset, response.Body.String())
	}
}
func (f *fakeTemplateCommentManagementStore) DeleteByTemplateAndID(templateID, commentID int64) (bool, error) {
	f.deleteTemplateID, f.deleteCommentID = templateID, commentID
	return f.deleted, f.err
}

func TestTemplateCommentManagementDeleteScopesCommentToTemplate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &fakeTemplateCommentManagementStore{deleted: true}
	router := gin.New()
	registerTemplateCommentManagementRoutes(router.Group("/templates"), store)
	request := httptest.NewRequest(http.MethodDelete, "/templates/12/comments/34", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || store.deleteTemplateID != 12 || store.deleteCommentID != 34 {
		t.Fatalf("unexpected delete result status=%d template=%d comment=%d body=%s", response.Code, store.deleteTemplateID, store.deleteCommentID, response.Body.String())
	}
}

func TestTemplateCommentManagementDeleteNotFoundAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store *fakeTemplateCommentManagementStore
		want  int
	}{
		{"not found", &fakeTemplateCommentManagementStore{}, http.StatusNotFound},
		{"database failure", &fakeTemplateCommentManagementStore{err: errors.New("db down")}, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			registerTemplateCommentManagementRoutes(router.Group("/templates"), tc.store)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/templates/12/comments/34", nil))
			if response.Code != tc.want {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}
