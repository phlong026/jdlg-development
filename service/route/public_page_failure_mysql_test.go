package route

import (
	"bytes"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"service/config"
	"service/model"
)

// Each test owns a disposable schema. Rename only the test's table/column to
// distinguish a failed read from an invisible template or anonymous creator.
func TestFavoritePageMySQLReadFailure(t *testing.T) {
	for _, query := range []string{
		"RENAME TABLE templates TO unavailable",
		"ALTER TABLE user_profiles RENAME COLUMN service_title TO unavailable",
		"ALTER TABLE users RENAME COLUMN username TO unavailable",
	} {
		db, request := favoritePageFixtureExpect(t, 500)
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
		body := request("?page_size=50")
		if bytes.Contains(body, []byte("unavailable")) || bytes.Contains(body, []byte("list")) {
			t.Fatal("partial data or SQL details in error")
		}
	}
}

func TestDesignerPageMySQLReadFailure(t *testing.T) {
	for _, query := range []string{
		"ALTER TABLE templates RENAME COLUMN image_width TO unavailable",
		"ALTER TABLE user_profiles RENAME COLUMN designer_experience_years TO unavailable",
	} {
		db, r := designerPageFixture(t)
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/designers?page_size=10", nil))
		if w.Code != 500 || bytes.Contains(w.Body.Bytes(), []byte("unavailable")) || bytes.Contains(w.Body.Bytes(), []byte("list")) {
			t.Errorf("expected explicit failure without partial data, got %d", w.Code)
		}
	}
}

// An explicitly configured source with no database must fail closed. It is
// distinct from a deliberately omitted optional model. In particular, a typed
// nil *sql.DB must not escape through a non-nil QueryContext interface.
func TestDesignerPageMySQLReadFailureDisconnectedSource(t *testing.T) {
	db, _ := designerPageFixture(t)
	for _, source := range []string{"templates", "profiles", "certifications"} {
		t.Run(source, func(t *testing.T) {
			works, profiles, certs := model.NewTemplateModel(db), model.NewUserProfileModel(db), model.NewCertificationApplicationModel(db)
			switch source {
			case "templates":
				works.DB = nil
			case "profiles":
				profiles.DB = nil
			case "certifications":
				certs.DB = nil
			}
			router := gin.New()
			RegisterUserDataRoutes(router.Group("/api/v1/miniprogram"), nil, nil, nil, nil, nil, nil, nil, nil, model.NewUserModel(db), works, profiles, nil, certs, nil, nil, nil, &config.Config{})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/miniprogram/designers?page_size=10", nil))
			if w.Code != 500 || bytes.Contains(w.Body.Bytes(), []byte("list")) || bytes.Contains(w.Body.Bytes(), []byte("never-public")) {
				t.Fatalf("disconnected source must not return any directory data, status %d", w.Code)
			}
		})
	}
}
