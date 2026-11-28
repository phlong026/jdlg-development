package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"service/model"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestPublicDesignerReviewPageUsesAnonymousProjection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/designers/:id/homepage", func(c *gin.Context) {
		servePublicDesignerReviewPage(c, func(_ context.Context, id int64) (bool, error) {
			if id != 7 {
				t.Fatalf("wrong designer: %d", id)
			}
			return true, nil
		}, func(_ context.Context, id int64, offset int) ([]gin.H, bool, error) {
			if id != 7 || offset != 20 {
				t.Fatalf("wrong pagination scope: %d/%d", id, offset)
			}
			return []gin.H{{"id": 13, "name": "真实姓名", "avatar": "private", "content": "已完成", "score": 5, "sentiment": "positive", "related_title": "密件"}}, true, nil
		})
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/designers/7/homepage?review_offset=20", nil))
	var payload struct {
		Data struct {
			Reviews []gin.H `json:"reviews"`
			HasMore bool    `json:"has_more"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !payload.Data.HasMore || len(payload.Data.Reviews) != 1 {
		t.Fatalf("response: %d %s", response.Code, response.Body)
	}
	review := payload.Data.Reviews[0]
	if review["name"] != "匿名用户" || review["avatar"] != "" || review["content"] != "已完成" {
		t.Fatalf("projection: %#v", review)
	}
	if _, ok := review["related_title"]; ok {
		t.Fatalf("private context leaked: %#v", review)
	}
}

func TestPublicDesignerReviewPageChecksInputVisibilityAndErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, url         string
		visible           bool
		checkErr, loadErr error
		want, lookups     int
	}{
		{name: "invalid id", url: "/designers/zero/homepage?review_offset=0", want: 400},
		{name: "negative offset", url: "/designers/7/homepage?review_offset=-1", want: 400},
		{name: "empty offset", url: "/designers/7/homepage?review_offset=", want: 400},
		{name: "duplicate offset", url: "/designers/7/homepage?review_offset=0&review_offset=20", want: 400},
		{name: "hidden", url: "/designers/7/homepage?review_offset=0", want: 404},
		{name: "missing", url: "/designers/7/homepage?review_offset=0", checkErr: sql.ErrNoRows, want: 404},
		{name: "lookup error", url: "/designers/7/homepage?review_offset=0", checkErr: errors.New("lookup failed"), want: 500},
		{name: "load error", url: "/designers/7/homepage?review_offset=0", visible: true, loadErr: errors.New("read failed"), want: 500, lookups: 1},
		{name: "empty page", url: "/designers/7/homepage?review_offset=0", visible: true, want: 200, lookups: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lookups int
			router := gin.New()
			router.GET("/designers/:id/homepage", func(c *gin.Context) {
				servePublicDesignerReviewPage(c, func(context.Context, int64) (bool, error) {
					return tc.visible, tc.checkErr
				}, func(context.Context, int64, int) ([]gin.H, bool, error) {
					lookups++
					return nil, false, tc.loadErr
				})
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.url, nil))
			if response.Code != tc.want || lookups != tc.lookups {
				t.Fatalf("response: %d %s; lookups=%d", response.Code, response.Body, lookups)
			}
			if tc.name == "empty page" && response.Body.String() != `{"code":0,"data":{"has_more":false,"reviews":[]},"msg":"success"}` {
				t.Fatalf("expected empty JSON array: %s", response.Body)
			}
		})
	}
}

func TestOwnDesignerReviewPageUsesSessionIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, withSession := range []bool{false, true} {
		router := gin.New()
		router.GET("/user/designer-center", func(c *gin.Context) {
			if withSession {
				c.Set("code_session", &model.CodeSession{UserID: 7})
			}
			serveOwnDesignerReviewPage(c, func(_ context.Context, id int64) error {
				if id != 7 {
					t.Fatalf("wrong owner: %d", id)
				}
				return nil
			}, func(_ context.Context, id int64, offset int) ([]gin.H, bool, error) {
				if id != 7 || offset != 0 {
					t.Fatalf("untrusted scope: %d/%d", id, offset)
				}
				return []gin.H{{"id": 13, "name": "评价人", "related_title": "关联作品"}}, false, nil
			})
		})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/user/designer-center?review_offset=0&user_id=99", nil))
		if withSession {
			if response.Code != http.StatusOK || response.Body.String() != `{"code":0,"data":{"has_more":false,"reviews":[{"id":13,"name":"评价人","related_title":"关联作品"}]},"msg":"success"}` {
				t.Fatalf("owner response: %d %s", response.Code, response.Body)
			}
		} else if response.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous owner response: %d %s", response.Code, response.Body)
		}
	}
}

type designerReviewPageFixture struct{}

func (designerReviewPageFixture) Connect(context.Context) (driver.Conn, error) {
	return designerReviewPageFixture{}, nil
}
func (designerReviewPageFixture) Driver() driver.Driver               { return materialScopeDriver{} }
func (designerReviewPageFixture) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (designerReviewPageFixture) Close() error                        { return nil }
func (designerReviewPageFixture) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (designerReviewPageFixture) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	const total = int64(22)
	if len(args) == 0 || args[0].Value != int64(7) {
		return nil, errors.New("review query used a different owner")
	}
	if strings.Contains(query, "SELECT COUNT(*) FROM designer_reviews WHERE designer_user_id = ?") {
		return &legacyBatchRows{columns: []string{"count"}, rows: [][]driver.Value{{total}}}, nil
	}
	if len(args) != 3 || args[1].Value != int64(20) || !strings.Contains(query, "ORDER BY created_at DESC, id DESC") {
		return nil, errors.New("review page must be limited and stably ordered")
	}
	rows := &legacyBatchRows{columns: strings.Split("id order_id order_no designer_user_id reviewer_user_id reviewer_name reviewer_avatar rating content sentiment created_at", " ")}
	for index := args[2].Value.(int64); index < total && len(rows.rows) < 20; index++ {
		rows.rows = append(rows.rows, []driver.Value{total - index, int64(0), "", int64(7), int64(8), "评价人", "", int64(5), "评价", "positive", time.Time{}})
	}
	return rows, nil
}

func TestDesignerReviewPageLoaderKeepsReviewsPastThePreview(t *testing.T) {
	db := sql.OpenDB(designerReviewPageFixture{})
	t.Cleanup(func() { _ = db.Close() })
	load := loadDesignerReviewPage(model.NewDesignerReviewModel(db), nil)
	ctx := context.Background()
	for _, test := range []struct {
		offset, wantCount int
		wantFirstID       int64
		wantMore          bool
	}{
		{0, 20, 22, true},
		{20, 2, 2, false},
		{3, 19, 19, false},
		{22, 0, 0, false},
	} {
		reviews, hasMore, err := load(ctx, 7, test.offset)
		if err != nil || reviews == nil || len(reviews) != test.wantCount || hasMore != test.wantMore {
			t.Fatalf("offset %d: got %d reviews, more %v, err=%v", test.offset, len(reviews), hasMore, err)
		}
		if len(reviews) > 0 && reviews[0]["id"] != test.wantFirstID {
			t.Fatalf("offset %d: first review %#v", test.offset, reviews[0])
		}
	}
}
