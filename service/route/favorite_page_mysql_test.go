package route

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"service/config"
	"service/function"
	"service/model"
)

func favoritePageFixture(t *testing.T) (*sql.DB, func(string) []byte) {
	t.Helper()
	return favoritePageFixtureExpect(t, 200)
}

func favoritePageFixtureExpect(t *testing.T, status int) (*sql.DB, func(string) []byte) {
	t.Helper()
	db, request := signedPageRequester(t)
	return db, func(suffix string) []byte {
		t.Helper()
		return request("/favorites"+suffix, status)
	}
}

func signedPageRequester(t *testing.T) (*sql.DB, func(string, int) []byte) {
	t.Helper()
	db, _, templates := templatePageFixture(t)
	favorites, likes := model.NewUserFavoriteModel(db), model.NewTemplateLikeModel(db)
	certifications := model.NewCertificationApplicationModel(db)
	for _, init := range []func() error{favorites.InitTable, likes.InitTable, certifications.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		"INSERT INTO user_favorites(user_id,target_type,target_id,created_at) SELECT 3,'template',n,DATE_ADD('2026-01-01',INTERVAL n SECOND) FROM seq WHERE n<=100",
		"INSERT INTO template_likes(user_id,template_id,created_at) VALUES (3,100,'2026-01-10'),(3,101,'2026-01-06'),(3,501,'2026-01-04'),(3,502,'2026-01-03'),(3,900,'2026-01-02'),(4,401,'2026-01-01')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { client.Close() })
	sessions := model.NewCodeSessionRedisModel(db, client)
	session := model.CodeSession{SessionID: "favorite-page", DeviceID: "fixture-device", UserID: 3}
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
	r := gin.New()
	RegisterFavoriteRoutes(r.Group("/api/v1/miniprogram"), sessions, favorites, likes, templates, nil, nil, model.NewUserProfileModel(db), model.NewUserModel(db))
	RegisterTemplateRoutes(r.Group("/api/v1/miniprogram"), templates, nil, nil, nil, likes, nil, nil, sessions, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	RegisterUserDataRoutes(r.Group("/api/v1/miniprogram"), sessions, nil, nil, nil, nil, nil, nil, nil, model.NewUserModel(db), templates, model.NewUserProfileModel(db), nil, certifications, nil, nil, nil, &config.Config{})
	return db, func(path string, status int) []byte {
		t.Helper()
		req := signedProfileGateRequest(t, "/api/v1/miniprogram"+path, token, session.DeviceID)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("status=%d %.200s", w.Code, w.Body.Bytes())
		}
		return w.Body.Bytes()
	}
}

func TestFavoritePageMySQLBenchmark(t *testing.T) {
	db, request := favoritePageFixture(t)
	for _, tc := range []struct {
		url          string
		count, first int
	}{{"?page_size=20", 20, 100}, {"?type=template&page=2&page_size=50", 50, 50}, {"?page=6&page_size=20", 1, 101}} {
		ref := request(tc.url)
		var resp struct {
			Code int
			Data struct {
				Total int
				List  []map[string]any
			}
		}
		if err := json.Unmarshal(ref, &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Code != 0 || resp.Data.Total != 104 || len(resp.Data.List) != tc.count || bytes.Contains(ref, []byte("never-public")) {
			t.Fatalf("invalid favorites list, total=%d len=%d", resp.Data.Total, len(resp.Data.List))
		}
		for i, item := range resp.Data.List {
			if item["id"] != float64(tc.first-i) || item["subtitle"] != "说明" || item["target_type"] != "template" {
				t.Fatalf("wrong card at %d", i)
			}
		}
		if !bytes.Equal(request(tc.url), ref) {
			t.Fatal("warmup drift")
		}
		n := templatePageSelects(t, db)
		samples := make([]int64, 9)
		for i := range samples {
			start := time.Now()
			body := request(tc.url)
			samples[i] = time.Since(start).Microseconds()
			if !bytes.Equal(ref, body) {
				t.Fatal("favorites drift")
			}
		}
		reads := templatePageSelects(t, db) - n
		slices.Sort(samples)
		t.Logf("page=%s selects=%d/9 median_us=%d samples_us=%v bytes=%d sha256=%x", tc.url, reads, samples[4], samples, len(ref), sha256.Sum256(ref))
	}
}

func TestFavoritePageMySQLQueryBound(t *testing.T) {
	db, request := favoritePageFixture(t)
	n := templatePageSelects(t, db)
	request("?page_size=50")
	if count := templatePageSelects(t, db) - n; count > 12 || count < 5 {
		t.Errorf("got %d SELECTs, want 5..12 including session and profile checks", count)
	}
}

func TestFavoriteExtremePagesAndReadErrorsMySQL(t *testing.T) {
	db, request := signedPageRequester(t)
	t.Run("failures", func(t *testing.T) {
		if _, err := db.Exec("RENAME TABLE template_likes TO unavailable_likes"); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := db.Exec("RENAME TABLE unavailable_likes TO template_likes"); err != nil {
				t.Error(err)
			}
		}()
		for _, path := range []string{"/templates/favorites", "/templates/liked-ids", "/favorites"} {
			raw := request(path, 500)
			var reply struct {
				Code int
				Msg  string
			}
			if err := json.Unmarshal(raw, &reply); err != nil || reply.Code != 500 || reply.Msg == "" || bytes.Contains(raw, []byte("1146")) || bytes.Contains(raw, []byte("template_likes")) {
				t.Errorf("database error leaked at %s", path)
			}
		}
	})
	page := int(^uint(0) >> 1)
	for _, tc := range []struct {
		path  string
		total int
	}{{"/favorites", 104}, {"/templates/favorites", 5}} {
		raw := request(tc.path+"?page="+strconv.Itoa(page)+"&page_size=20", 200)
		var reply struct {
			Code int
			Data struct {
				Total, Page int
				List        []json.RawMessage
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Code != 0 || reply.Data.Page != page || reply.Data.Total != tc.total || reply.Data.List == nil || len(reply.Data.List) != 0 {
			t.Errorf("extreme page changed slots at %s", tc.path)
		}
	}
}

// An old installation may lack the profile table. A broken view, however,
// must fail without returning partial cards or raw database errors.
func TestFavoriteLegacyCreatorSchemaMySQL(t *testing.T) {
	db, request := signedPageRequester(t)
	const path = "/favorites?page_size=2"
	request(path, 200)
	if _, err := db.Exec("RENAME TABLE user_profiles TO stored_profiles"); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Data struct {
			List []struct {
				ID     int
				Author string
			}
			Total int
		}
	}
	raw := request(path, 200)
	if err := json.Unmarshal(raw, &r); err != nil || r.Data.Total != 104 || len(r.Data.List) != 2 || r.Data.List[0].ID != 100 || r.Data.List[0].Author != "匿名设计师" || r.Data.List[1].Author != "user99" {
		t.Fatalf("legacy author fallback lost slots or account guard: %v", err)
	}
	for _, q := range []string{"CREATE VIEW user_profiles AS SELECT * FROM stored_profiles", "RENAME TABLE stored_profiles TO offline_profiles"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw = request(path, 500)
	if bytes.Contains(raw, []byte("profiles")) || bytes.Contains(raw, []byte("1356")) || bytes.Contains(raw, []byte(`"data"`)) {
		t.Error("broken view returned partial cards or database details")
	}

	// Also exercise card attribution when neither source exists. The HTTP
	// session must still look up its own current identity in the users table.
	for _, q := range []string{"DROP VIEW user_profiles", "DROP TABLE users"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	refs := []favoriteRef{{TargetType: model.FavoriteTargetTemplate, TargetID: 99}}
	cards, err := favoriteTemplateCards(t.Context(), refs, model.NewTemplateModel(db), model.NewUserProfileModel(db), model.NewUserModel(db))
	if err != nil || len(cards) != 1 || cards[99]["author"] != "匿名设计师" {
		t.Fatalf("missing creator sources did not preserve anonymous attribution: %v", err)
	}
}
