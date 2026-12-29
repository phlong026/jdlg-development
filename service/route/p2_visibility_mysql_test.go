package route

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"service/config"
	"service/model"
)

func TestP2PublicDesignerProfileFailureMySQL(t *testing.T) {
	db, _ := designerPageFixture(t)
	profileDB, _ := designerPageFixture(t)
	// Use different stores for authoritative profiles and directory candidates.
	// Force the individual card path as well as the batch path.
	if _, err := profileDB.Exec("UPDATE user_profiles SET designer_visible=0 WHERE user_id=60"); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	RegisterUserDataRoutes(router.Group("/api/v1/miniprogram"), nil, nil, nil, nil, nil, nil, nil, nil, model.NewUserModel(db), model.NewTemplateModel(db), model.NewUserProfileModel(profileDB), nil, model.NewCertificationApplicationModel(profileDB), nil, nil, nil, &config.Config{})
	check := func(path string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/designers"+path, nil))
		if w.Code != code || bytes.Contains(w.Body.Bytes(), []byte("unavailable")) || (code != 200 && bytes.Contains(w.Body.Bytes(), []byte(`"data"`))) {
			t.Errorf("path=%s got %d want %d without partial data or SQL details", path, w.Code, code)
		}
	}
	check("/60/homepage", 404)
	check("/57/homepage", 200) // Legacy creator without a profile is still public.
	check("?page_size=5&sort=latest", 200)
	if _, err := profileDB.Exec("ALTER TABLE user_profiles RENAME COLUMN designer_experience_years TO unavailable"); err != nil {
		t.Fatal(err)
	}
	check("/60/homepage", 500)
	check("?page_size=5&sort=latest", 500)
	if cards, err := readDesignerCards(t.Context(), []int64{57, 60}, "", designerSources(db, model.NewUserModel(db), model.NewTemplateModel(db), model.NewUserProfileModel(profileDB), model.NewCertificationApplicationModel(db))); err == nil || len(cards) != 0 {
		t.Error("split-store batch returned partial results on profile failure")
	}
}

func TestP2DesignerCardsDifferentStoresMySQL(t *testing.T) {
	db, r := designerPageFixture(t)
	other, _ := designerPageFixture(t)
	users, profiles, certs := model.NewUserModel(db), model.NewUserProfileModel(db), model.NewCertificationApplicationModel(db)
	ids := []int64{57, 1, 60, 3, 2, 5}
	normal := func() []gin.H {
		rows, err := readDesignerCards(t.Context(), ids, "", designerSources(db, users, model.NewTemplateModel(db), profiles, certs))
		if err != nil || len(rows) != len(ids) {
			t.Fatalf("shared page %d %v", len(rows), err)
		}
		return rows
	}
	want := normal()
	dead, cancel := context.WithCancel(t.Context())
	cancel()
	if cards, err := readDesignerCards(dead, ids, "", designerSources(db, users, model.NewTemplateModel(other), profiles, certs)); !errors.Is(err, context.Canceled) || len(cards) != 0 {
		t.Errorf("canceled page: got %d err %v", len(cards), err)
	}
	start := templatePageSelects(t, db) + templatePageSelects(t, other)
	got, err := readDesignerCards(t.Context(), ids, "", designerSources(db, users, model.NewTemplateModel(other), model.NewUserProfileModel(other), model.NewCertificationApplicationModel(other)))
	if err != nil || !reflect.DeepEqual(want, got) {
		t.Errorf("split-store page differs from shared page: %v", err)
	}
	if n := templatePageSelects(t, db) + templatePageSelects(t, other) - start; n > 5 {
		t.Errorf("split-store queries=%d want at most 5", n)
	}
	if _, err := other.Exec("ALTER TABLE templates RENAME COLUMN image_width TO unavailable"); err != nil {
		t.Fatal(err)
	}
	if cards, err := readDesignerCards(t.Context(), ids, "", designerSources(db, users, model.NewTemplateModel(other), profiles, certs)); err == nil || len(cards) != 0 {
		t.Error("split-store work failure returned partial page")
	}
	if _, err := db.Exec("UPDATE user_profiles SET designer_visible=0,has_password=2 WHERE user_id=60"); err != nil {
		t.Fatal(err)
	}
	if cards, err := readDesignerCards(t.Context(), ids, "", designerSources(db, users, model.NewTemplateModel(db), profiles, certs)); err == nil || len(cards) != 0 {
		t.Error("invalid hidden profile silently treated as missing")
	}
	if _, err := db.Exec("ALTER TABLE templates RENAME COLUMN image_width TO unavailable"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/miniprogram/designers/57/homepage", nil))
	if w.Code != 500 || bytes.Contains(w.Body.Bytes(), []byte("unavailable")) || bytes.Contains(w.Body.Bytes(), []byte(`"data"`)) {
		t.Errorf("homepage work failure got %d", w.Code)
	}
}

// A second connection withdraws a creator's only public material between
// selecting the page and rendering its cards. No sleeps or timing assumptions.
func TestP2DesignerDirectorySnapshotMySQL(t *testing.T) {
	db, _ := designerPageFixture(t)
	db.SetMaxOpenConns(2)
	users, templates, profiles, certs := model.NewUserModel(db), model.NewTemplateModel(db), model.NewUserProfileModel(db), model.NewCertificationApplicationModel(db)
	ctx := t.Context()
	filter := publicDesignerFilters{Keyword: "designer57"}
	tx, err := beginDesignerSnapshot(ctx, users)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ids, total, err := queryDesignerIDs(ctx, tx, filter, 50, 0)
	if err != nil || total != 1 || !reflect.DeepEqual(ids, []int64{57}) {
		t.Fatalf("fixture %v %d %v", ids, total, err)
	}
	if _, err := db.Exec("UPDATE templates SET status='draft' WHERE creator_user_id=57"); err != nil {
		t.Fatal(err)
	}
	cards, err := readDesignerCards(ctx, ids, "", designerSources(tx, users, templates, profiles, certs))
	if err != nil || len(cards) != 1 {
		t.Fatalf("mixed revisions: selected %d cards %d err %v", total, len(cards), err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_, total, err = listPublicDesignerUserIDsWithFilters(users, filter, 50, 0)
	if err != nil || total != 0 {
		t.Fatalf("withdrawal missing on next read: %d %v", total, err)
	}
}
