package route

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestFavoritePageMySQLMixedAndWithdrawn(t *testing.T) {
	db, request := favoritePageFixture(t)
	for _, q := range []string{
		"INSERT INTO user_favorites(user_id,target_type,target_id,created_at) VALUES (3,'designer',99,'2026-01-15')",
		"UPDATE templates SET publish_scope='homepage_only' WHERE id=100",
		"UPDATE templates SET status='draft' WHERE id=98",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for pass := 0; pass < 2; pass++ {
		raw := request("?page_size=5")
		var reply struct {
			Data struct {
				Total int
				List  []struct {
					ID     int
					Type   string `json:"target_type"`
					Author string
				}
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		cards := reply.Data.List
		if reply.Data.Total != 105 || len(cards) != 3 || cards[0].ID != 99 || cards[0].Type != "designer" || cards[1].Type != "template" || cards[1].ID != 99 || cards[2].ID != 97 || bytes.Contains(raw, []byte("never-public")) {
			t.Fatal("mixed order, hidden template or total changed")
		}
		if pass == 0 && cards[1].Author != "设计师99" || pass == 1 && cards[1].Author != "新昵称" {
			t.Fatalf("stale author %q", cards[1].Author)
		}
		t.Logf("mixed=%d bytes=%d sha256=%x", pass, len(raw), sha256.Sum256(raw))
		if _, err := db.Exec("UPDATE user_profiles SET nickname='新昵称' WHERE user_id=99"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDesignerPageMySQLHiddenAndLegacy(t *testing.T) {
	db, r := designerPageFixture(t)
	if _, err := db.Exec("UPDATE users SET password=NULL WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	raw := designerRequest(t, r, "?page_size=50&sort=latest")
	checkDesignerPage(t, raw, 49, 60)
	if bytes.Contains(raw, []byte(`"designer_user_id":1,`)) {
		t.Fatal("legacy account should be ignored")
	}
	if _, err := db.Exec("UPDATE user_profiles SET designer_visible=0 WHERE user_id=60"); err != nil {
		t.Fatal(err)
	}
	raw = designerRequest(t, r, "?page_size=50&sort=latest")
	checkDesignerPage(t, raw, 49, 59)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/designers/60/homepage", nil))
	if w.Code != 404 {
		t.Fatal("hidden profile accessible")
	}
	t.Logf("legacy bytes=%d sha256=%x", len(raw), sha256.Sum256(raw))
}
