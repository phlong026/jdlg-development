package route

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"service/function"
	"service/model"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func sevenLikeFixture(t *testing.T) (*sql.DB, func(string, string, int, int) []byte) {
	t.Helper()
	db, _, templates := reactionPageFixture(t)
	likes, fav := model.NewTemplateLikeModel(db), model.NewUserFavoriteModel(db)
	for _, init := range []func() error{likes.InitTable, fav.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	if err := function.InitCrypto("", "", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { client.Close() })
	sessions := model.NewCodeSessionRedisModel(db, client)
	session := model.CodeSession{SessionID: "seven-likes", DeviceID: "fixture-device", UserID: 3}
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.HSet(t.Context(), "code_session:session:"+session.SessionID, "data", raw).Err(); err != nil {
		t.Fatal(err)
	}
	token, err := function.GenerateToken(session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	group := r.Group("/api/v1/miniprogram")
	RegisterTemplateRoutes(group, templates, nil, nil, nil, likes, nil, nil, sessions, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	RegisterFavoriteRoutes(group, sessions, fav, likes, templates, nil, nil, model.NewUserProfileModel(db), model.NewUserModel(db))
	return db, func(route, method string, id, want int) []byte {
		t.Helper()
		path := "/api/v1/miniprogram/" + route
		body := []byte("{}")
		if route == "favorites" {
			body = []byte(fmt.Sprintf(`{"target_type":"template","target_id":%d}`, id))
		} else if route == "explicit-like" {
			path = fmt.Sprintf("/api/v1/miniprogram/templates/%d/explicit-like", id)
			body = []byte(`{"liked":true}`)
		} else {
			path += fmt.Sprintf("/%d/like", id)
		}
		req := signedProfileGateJSONRequest(t, path, token, session.DeviceID, body)
		req.Method = method
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || bytes.Contains(w.Body.Bytes(), []byte("counter blocked")) {
			t.Errorf("%s %s status=%d want=%d or leaked database error", method, route, w.Code, want)
		}
		return w.Body.Bytes()
	}
}

func sevenAssertLikes(t *testing.T, db *sql.DB, id, n, liked, favorite int) {
	t.Helper()
	var got, a, b int
	err := db.QueryRow(`SELECT like_count,(SELECT COUNT(*) FROM template_likes WHERE user_id=3 AND template_id=?),(SELECT COUNT(*) FROM user_favorites WHERE user_id=3 AND target_type='template' AND target_id=?) FROM templates WHERE id=?`, id, id, id).Scan(&got, &a, &b)
	if err != nil || got != n || a != liked || b != favorite {
		t.Errorf("id=%d count/liked/favorite=%d/%d/%d want=%d/%d/%d err=%v", id, got, a, b, n, liked, favorite, err)
	}
}

func TestSevenLikeCounterAndRankMySQL(t *testing.T) {
	db, r, m := reactionPageFixture(t)
	var indexes int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='templates' AND column_name='like_count'").Scan(&indexes); err != nil {
		t.Fatal(err)
	}
	if indexes != 1 {
		t.Errorf("updating %d secondary indexes for a single like", indexes)
	}
	const q = "?main_tab=home&page_size=2"
	if err := m.IncrementLikeCount(499); err != nil {
		t.Fatal(err)
	}
	if err := m.DecrementLikeCount(499); err != nil {
		t.Fatal(err)
	}
	if err := m.IncrementDownloadCount(499); err != nil {
		t.Fatal(err)
	}
	n := reactionPrepares(t, db)
	if err := m.IncrementDownloadCount(499); err != nil {
		t.Fatal(err)
	}
	var downloads int
	if err := db.QueryRow("SELECT download_count FROM templates WHERE id=499").Scan(&downloads); err != nil || downloads != 501 {
		t.Fatal("download counter mismatch", err)
	}
	for i := 0; i < 2; i++ {
		if err := m.IncrementLikeCount(499); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.DecrementLikeCount(498); err != nil {
		t.Fatal(err)
	}
	if diff := reactionPrepares(t, db) - n; diff != 0 {
		t.Errorf("hot counter writes prepared %d statements", diff)
	}
	var reply struct {
		Data struct {
			List []struct {
				ID    int
				Likes int `json:"like_count"`
			}
		}
	}
	if err := json.Unmarshal(reactionPageRequest(t, r, q), &reply); err != nil || len(reply.Data.List) != 2 || reply.Data.List[0].ID != 499 || reply.Data.List[0].Likes != 501 {
		t.Fatal("rank not current", err)
	}
	if err := m.DecrementLikeCount(1); err != nil {
		t.Fatal(err)
	}
	if err := m.DecrementLikeCount(1); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT like_count FROM templates WHERE id=1").Scan(&count); err != nil || count != 0 {
		t.Fatal("negative counter", err)
	}
}

func TestSevenLikeFailureMustRollbackMySQL(t *testing.T) {
	db, call := sevenLikeFixture(t)
	if _, err := db.Exec("UPDATE templates SET internal_prompt=REPEAT('a',1048576),make_same_prompt=REPEAT('b',1048576) WHERE id=7"); err != nil {
		t.Fatal(err)
	}
	before := reactionReadStatus(t, db)["Bytes_sent"]
	call("templates", http.MethodPost, 7, 200)
	sent := reactionReadStatus(t, db)["Bytes_sent"] - before
	t.Logf("large template reaction transferred %d bytes", sent)
	if sent <= 0 || sent > 32768 {
		t.Errorf("unbounded template reaction read: %d bytes", sent)
	}
	sevenAssertLikes(t, db, 7, 8, 1, 0)
	if _, err := db.Exec("UPDATE templates SET description=NULL WHERE id=8"); err != nil {
		t.Fatal(err)
	}
	call("templates", http.MethodPost, 8, 500)
	sevenAssertLikes(t, db, 8, 8, 0, 0)
	for _, id := range []int{501, 502} {
		call("templates", http.MethodPost, id, 404)
		sevenAssertLikes(t, db, id, id, 0, 0)
	}
	call("favorites", http.MethodPost, 2, 200)
	call("favorites", http.MethodPost, 2, 200)
	sevenAssertLikes(t, db, 2, 3, 1, 1)
	if _, err := db.Exec("CREATE TRIGGER block_counter BEFORE UPDATE ON templates FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='counter blocked'"); err != nil {
		t.Fatal(err)
	}
	call("templates", http.MethodPost, 4, 500)
	sevenAssertLikes(t, db, 4, 4, 0, 0)
	call("favorites", http.MethodPost, 5, 500)
	sevenAssertLikes(t, db, 5, 5, 0, 0)
	call("favorites", http.MethodDelete, 2, 500)
	sevenAssertLikes(t, db, 2, 3, 1, 1)
	if _, err := db.Exec("DROP TRIGGER block_counter"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER wrong_counter BEFORE UPDATE ON templates FOR EACH ROW SET NEW.like_count=OLD.like_count"); err != nil {
		t.Fatal(err)
	}
	call("templates", http.MethodPost, 4, 500)
	sevenAssertLikes(t, db, 4, 4, 0, 0)
	if _, err := db.Exec("DROP TRIGGER wrong_counter"); err != nil {
		t.Fatal(err)
	}
	call("favorites", http.MethodDelete, 2, 200)
	call("favorites", http.MethodDelete, 2, 200)
	sevenAssertLikes(t, db, 2, 2, 0, 0)
	for _, liked := range []bool{true, false} {
		raw := call("templates", http.MethodPost, 4, 200)
		n := 0
		if liked {
			n = 1
		}
		if !bytes.Contains(raw, []byte(fmt.Sprintf(`"liked":%t`, liked))) || !bytes.Contains(raw, []byte(fmt.Sprintf(`"like_count":%d`, 4+n))) {
			t.Fatal("invalid like receipt")
		}
		sevenAssertLikes(t, db, 4, 4+n, n, 0)
	}
}

func TestSevenLikeRankRoundTripMySQL(t *testing.T) {
	db, r, m := reactionPageFixture(t)
	requests := []string{"?main_tab=home&page_size=12", "?main_tab=home&page_size=500", "/search?keyword=villa&page_size=100", "/search?keyword=villa&page=2&page_size=100", "/search?keyword=villa3&page_size=20", "/search?keyword=missing"}
	original := make([][]byte, len(requests))
	for i, q := range requests {
		original[i] = reactionPageRequest(t, r, q)
	}
	for _, dir := range []string{"down", "up"} {
		sqlBytes, err := os.ReadFile("../sql/template_rank_consolidate_" + dir + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(sqlBytes)); err != nil {
			t.Fatal(err)
		}
		var indexes int
		if err = db.QueryRow("SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='templates' AND column_name='like_count'").Scan(&indexes); err != nil {
			t.Fatal(err)
		}
		if dir == "up" && indexes != 1 || dir == "down" && indexes != 2 {
			t.Fatal(dir, indexes)
		}
		for i, q := range requests {
			if !bytes.Equal(original[i], reactionPageRequest(t, r, q)) {
				t.Fatal("response changed", q, dir)
			}
		}
		if err = m.IncrementLikeCount(501); err != nil {
			t.Fatal(err)
		}
		if err = m.DecrementLikeCount(501); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSevenConcurrentFavoriteReusesReceiptMySQL(t *testing.T) {
	db, _, m := reactionPageFixture(t)
	likes, favorites := model.NewTemplateLikeModel(db), model.NewUserFavoriteModel(db)
	if err := likes.InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := favorites.InitTable(); err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(4)
	type result struct {
		receipt *model.UserFavorite
		err     error
	}
	check := func(active bool) {
		t.Helper()
		start := make(chan struct{})
		results := make(chan result, 8)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		for i := 0; i < cap(results); i++ {
			go func() {
				<-start
				receipt, err := m.SetTemplateFavorite(ctx, likes, favorites, 3, 20, active)
				results <- result{receipt, err}
			}()
		}
		close(start)
		var first *model.UserFavorite
		for i := 0; i < cap(results); i++ {
			out := <-results
			if out.err != nil || active != (out.receipt != nil) {
				t.Errorf("invalid reaction: %v", out.err)
				continue
			}
			if first != nil && *first != *out.receipt {
				t.Error("duplicate favorite created different receipts")
			}
			first = out.receipt
		}
	}
	check(true)
	sevenAssertLikes(t, db, 20, 21, 1, 1)
	if _, err := db.Exec("UPDATE templates SET status='draft' WHERE id=20"); err != nil {
		t.Fatal(err)
	}
	check(false)
	sevenAssertLikes(t, db, 20, 20, 0, 0)
	if _, err := db.Exec("DELETE FROM templates WHERE id=20"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_favorites(user_id,target_type,target_id) VALUES(3,'template',20)"); err != nil {
		t.Fatal(err)
	}
	if err := likes.Like(3, 20); err != nil {
		t.Fatal(err)
	}
	check(false)
	liked, err := likes.HasLiked(3, 20)
	if err != nil || liked {
		t.Fatal("deleted template like remains", err)
	}
	saved, err := favorites.Exists(3, model.FavoriteTargetTemplate, 20)
	if err != nil || saved {
		t.Fatal("deleted template favorite remains", err)
	}
}

// The separate explicit-like endpoint must never change the legacy counter,
// and toggling a legacy like must preserve a separately saved favorite.
func TestSevenLikeExplicitAndLegacyRemainIndependentMySQL(t *testing.T) {
	db, call := sevenLikeFixture(t)
	ddl, err := os.ReadFile("../sql/template_explicit_likes_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), string(ddl)); err != nil {
		t.Fatal(err)
	}
	templates := model.NewTemplateModel(db)
	check := func(liked, favorite, count int) {
		t.Helper()
		sevenAssertLikes(t, db, 9, 9+liked, liked, favorite)
		engagement, err := templates.TemplateEngagement(t.Context(), 3, 9)
		if err != nil || !engagement.Liked || engagement.Likes != 1 || engagement.Favorites != int64(count) {
			t.Fatalf("explicit or saved reactions crossed: %+v error=%v", engagement, err)
		}
	}
	call("explicit-like", http.MethodPost, 9, 200)
	check(0, 0, 0)
	call("favorites", http.MethodPost, 9, 200)
	check(1, 1, 1)
	call("templates", http.MethodPost, 9, 200)
	check(0, 1, 1)
	call("favorites", http.MethodDelete, 9, 200)
	check(0, 0, 0)
	call("templates", http.MethodPost, 9, 200)
	check(1, 0, 1)
	call("favorites", http.MethodDelete, 9, 200)
	check(0, 0, 0)
}
