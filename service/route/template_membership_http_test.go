package route

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"service/component"
	"service/config"
	"service/function"
	"service/model"
)

func TestTemplateMembershipDownloadHTTP(t *testing.T) {
	db := membershipAccessTestDB(t)
	// The existing download limiter reads its configured DB from this global.
	previous := component.DB
	component.DB = db
	t.Cleanup(func() { component.DB = previous })
	templates := model.NewTemplateModel(db)
	if err := templates.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := model.NewMembershipPlanModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}

	if err := model.NewUserFavoriteModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := model.NewTemplateLikeModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE template_explicit_likes LIKE template_likes"); err != nil {
		t.Fatal(err)
	}

	const file = "template-image-fixture"
	image := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte(file))
	}))
	defer image.Close()
	item := &model.Template{Name: "测试模板", Category: "villa", Status: "published", IsFree: true, PreviewURL: image.URL, Images: "[]"}
	if err := templates.Create(item); err != nil {
		t.Fatal(err)
	}
	for id := int64(71); id <= 77; id++ {
		insertMembershipUser(t, db, id)
		if id != 76 {
			if _, err := db.Exec("UPDATE user_profiles SET phone=? WHERE user_id=?", "138000000"+strconv.FormatInt(id, 10), id); err != nil {
				t.Fatal(err)
			}
		}
	}
	now := time.Now()
	for _, id := range []int64{71, 72, 73, 77} {
		insertMembershipOrder(t, db, id, "original-"+strconv.FormatInt(id, 10), "success", 100, "recharge")
	}
	putMembership(t, db, 71, "active", true, now.Add(-time.Hour), "month")
	putMembership(t, db, 72, "active", false, now.Add(time.Hour), "month")
	putMembership(t, db, 74, "active", true, now.Add(time.Hour), "month")
	putMembership(t, db, 75, "active", true, model.LifetimeMembershipExpiredAt(), model.DefaultRechargePermanentPlanCode)
	putMembership(t, db, 76, "active", true, now.Add(time.Hour), "month")
	putMembership(t, db, 77, "revoked", true, now.Add(time.Hour), "month")

	applyMembershipSQLFile(t, db, "legacy_download_entitlements_schema_up.sql")
	applyMembershipSQLFile(t, db, "legacy_download_entitlements_snapshot.sql")

	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { client.Close() })
	sessions := model.NewCodeSessionRedisModel(db, client)
	memberships := model.NewUserMembershipModel(db)
	orders := model.NewUserOrderModel(db)
	router := gin.New()
	group := router.Group("/api/v1/miniprogram")
	RegisterUserDataRoutes(group, sessions, nil, nil, nil, nil, nil, orders, nil, nil, nil, nil, nil, nil, nil, nil, nil, &config.Config{})
	RegisterMembershipRoutes(group, sessions, nil, memberships, orders)
	RegisterTemplateRoutes(group, templates, nil, nil, nil, nil, nil, nil, sessions, nil, nil, nil, orders, model.NewUserProfileModel(db), memberships, nil, nil, nil, nil)
	for _, tc := range []struct {
		name               string
		id                 int64
		status             string
		entitled, download bool
	}{
		{"expired", 71, "expired", false, false}, {"disabled", 72, "active", false, false}, {"legacy", 73, "legacy_active", true, true},
		{"timed", 74, "active", true, true}, {"lifetime", 75, "active", true, true}, {"phone verification required", 76, "active", true, false},
		{"revoked", 77, "revoked", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := model.CodeSession{SessionID: "member-http-" + strconv.FormatInt(tc.id, 10), DeviceID: "fixture-device", UserID: tc.id}
			raw, err := json.Marshal(session)
			if err != nil {
				t.Fatal(err)
			}
			if err := client.HSet(context.Background(), "code_session:session:"+session.SessionID, "data", raw).Err(); err != nil {
				t.Fatal(err)
			}
			token, err := function.GenerateToken(session.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			request := func(method, path string, want int) *httptest.ResponseRecorder {
				t.Helper()
				url := "/api/v1/miniprogram" + path
				req := signedProfileGateRequest(t, url, token, session.DeviceID)
				if method == http.MethodPost {
					req = signedProfileGateJSONRequest(t, url, token, session.DeviceID, nil)
				}
				out := httptest.NewRecorder()
				router.ServeHTTP(out, req)
				if out.Code != want {
					t.Errorf("%s %s: HTTP %d, want %d: %s", method, path, out.Code, want, out.Body.String())
				}
				return out
			}
			data := func(out *httptest.ResponseRecorder) map[string]any {
				t.Helper()
				var envelope struct {
					Data map[string]any `json:"data"`
				}
				if err := json.Unmarshal(out.Body.Bytes(), &envelope); err != nil {
					t.Fatal(err)
				}
				return envelope.Data
			}
			if tc.name == "legacy" {
				request(http.MethodPost, "/user/recharge", http.StatusGone)
			}
			membership := data(request(http.MethodGet, "/user/membership", 200))
			if membership["status"] != tc.status || membership["template_download_enabled"] != tc.entitled {
				t.Errorf("membership: %+v", membership)
			}
			path := "/templates/" + strconv.FormatInt(item.ID, 10)
			detail := data(request(http.MethodGet, path+"/detail", 200))
			if detail["can_download_images"] != tc.download {
				t.Errorf("download button: %v", detail["can_download_images"])
			}
			expected := http.StatusForbidden
			if tc.download {
				expected = http.StatusOK
			}
			request(http.MethodPost, path+"/download", expected)
			delivery := request(http.MethodGet, path+"/download-file", expected)
			if tc.download && delivery.Body.String() != file {
				t.Fatalf("unexpected downloaded file: %q", delivery.Body.String())
			}
		})
	}
}
