package route

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The single-connection fixture also catches borrowing another connection
// while a previous result is still open. Only the two SQL shapes may persist.
func TestNineHomePreparedIdentityMySQL(t *testing.T) {
	db, router := designerPageFixture(t)
	for _, tc := range []struct {
		path  string
		works int
	}{{"/57/homepage", 8}, {"/1/homepage", 128}} {
		want := designerRequest(t, router, tc.path)
		checkDesignerPage(t, want, tc.works, 0)
		n, p := templatePageSelects(t, db), sessionPrepares(t, db)
		if !bytes.Equal(designerRequest(t, router, tc.path), want) {
			t.Fatalf("%s changed after warmup", tc.path)
		}
		reads, prepares := templatePageSelects(t, db)-n, sessionPrepares(t, db)-p
		t.Logf("%s selects=%d prepares=%d", tc.path, reads, prepares)
		if reads != 5 || prepares != 0 {
			t.Errorf("%s expected five live reads and no repeated wire prepares", tc.path)
		}
	}

	// A previously missing profile can be created, hidden, or corrupted
	// between requests. A failed visibility read must not become a public card.
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	expectFailure := func(code int) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/designers/57/homepage", nil))
		if w.Code != code || bytes.Contains(w.Body.Bytes(), []byte(`"data"`)) || bytes.Contains(w.Body.Bytes(), []byte("never-public")) {
			t.Fatalf("expected %d without public or private data, got %d", code, w.Code)
		}
	}
	exec("UPDATE users SET username='renamed57' WHERE id=57")
	if !bytes.Contains(designerRequest(t, router, "/57/homepage"), []byte("renamed57")) {
		t.Fatal("cached a former username")
	}
	exec("INSERT INTO user_profiles(user_id,nickname,phone,designer_visible) VALUES (57,'new57','never-public',1)")
	body := designerRequest(t, router, "/57/homepage")
	checkDesignerPage(t, body, 8, 0)
	if !bytes.Contains(body, []byte("new57")) {
		t.Fatal("cached a missing profile")
	}
	exec("UPDATE user_profiles SET designer_visible=0 WHERE user_id=57")
	expectFailure(http.StatusNotFound)
	exec("UPDATE user_profiles SET designer_visible=1,has_password=2 WHERE user_id=57")
	expectFailure(http.StatusInternalServerError)
	exec("UPDATE user_profiles SET has_password=0 WHERE user_id=57")
	exec("UPDATE users SET password=NULL WHERE id=57")
	expectFailure(http.StatusNotFound)
}
