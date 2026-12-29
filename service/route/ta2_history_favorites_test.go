package route

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"service/model"
)

// 收藏只保存引用。收费或撤回公开范围后，重新读取仍须按当前模板规则投影。
func TestTA2FavoritePriceAndVisibilityChangesMySQL(t *testing.T) {
	db, get := favoritePageFixture(t)
	const original = "https://example.org/private-favorite.jpg"
	const base = "https://static.jiadilingguang.com/derived_images/templates/user_submit/" + testTemplateDerivativeSHA1
	const thumb = base + "_list_thumb.jpg"
	const preview = base + "_detail_preview.jpg"
	for _, test := range []struct {
		label, cover, detail, want string
		free                       bool
	}{
		{"free", original, original, original, true},
		{"repriced", original, original, "", false},
		{"no_derivative", "", "", "", false},
		{"preview_only", original, preview, preview, false},
		{"approved_preview", thumb, preview, thumb, false},
	} {
		t.Run(test.label, func(t *testing.T) {
			_, err := db.Exec("UPDATE templates SET thumbnail=?,preview_url=?,images=JSON_ARRAY(?),price=88,is_free=? WHERE id=100", test.cover, test.detail, original, test.free)
			if err != nil {
				t.Fatal(err)
			}
			raw := get("?type=template&page_size=1")
			var response struct {
				Code int
				Data struct {
					Total int
					List  []struct {
						ID    int
						Image string
						Badge string `json:"badge_text"`
					}
				}
			}
			if err := json.Unmarshal(raw, &response); err != nil {
				t.Fatal(err)
			}
			data := response.Data
			if response.Code != 0 || data.Total != 104 || len(data.List) != 1 || data.List[0].ID != 100 {
				t.Fatal("card or deduplication changed")
			}
			if !test.free && bytes.Contains(raw, []byte(original)) {
				t.Fatal("favorite leaked a paid original without entitlement")
			}
			price := "88 灵石"
			if test.free {
				price = "免费"
			}
			if data.List[0].Image != test.want || data.List[0].Badge != price {
				t.Fatal("favorite lost the allowed preview or the latest price")
			}
		})
	}
	if _, err := db.Exec("UPDATE templates SET publish_scope='homepage_only' WHERE id=100"); err != nil {
		t.Fatal(err)
	}
	raw := get("?type=template&page_size=1")
	var reply struct {
		Data struct {
			Total int
			List  []json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Data.Total != 104 || reply.Data.List == nil || len(reply.Data.List) != 0 {
		t.Fatal("withdrawn template reappeared or changed page boundaries")
	}
}

func TestTA2FavoriteLargePageIsEmptyMySQL(t *testing.T) {
	_, get := favoritePageFixture(t)
	checkLargeFavoritePage(t, 104, get)
}

func checkLargeFavoritePage(t *testing.T, total int, get func(string) []byte) {
	t.Helper()
	for _, page := range []int{math.MaxInt/2 + 2, math.MaxInt} {
		raw := get("?page=" + strconv.Itoa(page) + "&page_size=4")
		var reply struct {
			Code int
			Data struct {
				Total, Page int
				List        []json.RawMessage
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Code != 0 || reply.Data.Total != total || reply.Data.Page != page || reply.Data.List == nil || len(reply.Data.List) != 0 {
			t.Fatalf("page %d wrapped into a populated page", page)
		}
	}
}

// 旧模板收藏入口还返回 unlocked 和 images，应和详情页使用同一用户的权益。
func TestTA2LegacyFavoriteRequiresOwnGrantMySQL(t *testing.T) {
	f := newUnlockFixture(t)
	likes := model.NewTemplateLikeModel(f.db)
	if err := likes.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := model.NewTemplateModel(f.db).InitBudgetTable(); err != nil {
		t.Fatal(err)
	}
	const original = "https://example.org/legacy-paid.jpg"
	f.exec(t, "UPDATE templates SET thumbnail=?,preview_url=?,images=JSON_ARRAY(?) WHERE id=1", original, original, original)
	redisClient := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { redisClient.Close() })
	for _, userID := range []int64{1, 2} {
		if err := likes.Like(userID, 1); err != nil {
			t.Fatal(err)
		}
		session := model.CodeSession{SessionID: "unlock-" + strconv.FormatInt(userID, 10), DeviceID: "fixture-device", UserID: userID}
		raw, err := json.Marshal(session)
		if err != nil {
			t.Fatal(err)
		}
		if err := redisClient.HSet(t.Context(), "code_session:session:"+session.SessionID, "data", raw).Err(); err != nil {
			t.Fatal(err)
		}
	}
	r := gin.New()
	RegisterTemplateRoutes(r.Group("/api/v1/miniprogram"), model.NewTemplateModel(f.db), nil, nil, model.NewTemplateUnlockModel(f.db), likes, nil, nil, model.NewCodeSessionRedisModel(f.db, redisClient), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	get := func(userID int64, query string, want int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, signedProfileGateRequest(t, "/api/v1/miniprogram/templates/favorites"+query, f.tokens[userID], "fixture-device"))
		if w.Code != want {
			t.Errorf("HTTP status %d, expected %d", w.Code, want)
		}
		return w.Body.Bytes()
	}
	check := func(userID int64, want bool) {
		t.Helper()
		raw := get(userID, "", 200)
		var reply struct {
			Code int
			Data struct {
				Total int
				List  []struct {
					ID       int
					Unlocked *bool
					Images   string
				}
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Code != 0 || reply.Data.Total != 1 || len(reply.Data.List) != 1 {
			t.Fatal("missing template favorite")
		}
		item := reply.Data.List[0]
		if item.ID != 1 || item.Unlocked == nil || *item.Unlocked != want || bytes.Contains(raw, []byte(original)) != want || (!want && item.Images != "[]") {
			t.Errorf("legacy favorite does not reflect entitlement for user %d, want unlocked %t", userID, want)
		}
	}
	check(1, false)
	check(2, true)
	f.exec(t, "UPDATE templates SET creator_user_id=1 WHERE id=1")
	check(1, true)
	check(2, false)
	f.exec(t, "UPDATE templates SET creator_user_id=2 WHERE id=1")
	f.check(t, unlockState{buyer: 1000, author: 100})
	f.send(t, f.request(t, 1, 1, `{"expected_price":10}`), 200)
	check(1, true)
	f.exec(t, "UPDATE templates SET price=20 WHERE id=1")
	check(1, true)
	f.check(t, unlockState{990, 110, 1, 1, 1, 1})
	t.Run("large_page", func(t *testing.T) {
		checkLargeFavoritePage(t, 1, func(query string) []byte { return get(1, query, 200) })
	})
	f.exec(t, "RENAME TABLE templates TO unavailable_legacy_templates")
	if raw := get(1, "", 500); bytes.Contains(raw, []byte(original)) || bytes.Contains(raw, []byte("templates")) {
		t.Fatal("failed template lookup exposed an original or database details")
	}
	f.exec(t, "RENAME TABLE unavailable_legacy_templates TO templates")
	f.exec(t, "DROP TABLE template_unlocks")
	if raw := get(1, "", 500); bytes.Contains(raw, []byte(original)) || bytes.Contains(raw, []byte("template_unlocks")) {
		t.Fatal("failed grant lookup exposed an original or database details")
	}
	// Owner and free access do not depend on a paid grant. A stale like
	// remains in the total but must never bring back the original image.
	check(2, true)
	f.exec(t, "UPDATE templates SET is_free=1 WHERE id=1")
	check(1, true)
	f.exec(t, "UPDATE template_likes SET template_id=999999 WHERE user_id=1")
	var stale struct {
		Code int
		Data struct {
			Total int
			List  []json.RawMessage
		}
	}
	raw := get(1, "", 200)
	if err := json.Unmarshal(raw, &stale); err != nil || stale.Code != 0 || stale.Data.Total != 1 || stale.Data.List == nil || len(stale.Data.List) != 0 || bytes.Contains(raw, []byte(original)) {
		t.Fatal("stale favorite changed count, leaked media or failed the page")
	}
}
