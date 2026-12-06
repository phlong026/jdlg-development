package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"testing"
	"time"
)

// This driver exercises the real model scan and route resolver, not a fake
// tracking resolver. It never opens a connection to a production database.
type legacyTestDriver struct{}
type legacyTestConn struct{}
type legacyTestRows struct {
	columns []string
	values  []driver.Value
	done    bool
}

func (legacyTestDriver) Open(string) (driver.Conn, error)  { return legacyTestConn{}, nil }
func (legacyTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (legacyTestConn) Close() error                        { return nil }
func (legacyTestConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (legacyTestConn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	start := strings.Index(q, "SELECT ") + 7
	end := strings.Index(q, "FROM ")
	names := legacySelectColumns(q[start:end])
	r := &legacyTestRows{columns: names}
	id := args[0].Value.(int64)
	if id == 404 {
		return r, nil
	}
	for _, raw := range names {
		n := strings.TrimSpace(raw)
		// Nullable text columns are selected as COALESCE(col, '') since the
		// customer-tracking 503 fix; value them by the underlying column.
		if inner, ok := strings.CutPrefix(n, "COALESCE("); ok {
			if col, ok := strings.CutSuffix(inner, ", '')"); ok {
				n = col
			}
		}
		var v driver.Value = ""
		switch n {
		case "id", "user_id":
			v = id
		case "created_at", "updated_at":
			v = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		case "name", "title", "username", "nickname":
			v = "公共庭院"
		case "thumbnail", "list_cover_image", "cover_image", "avatar":
			v = "https://public.example/cover.jpg"
			if n == "thumbnail" && (id == 4 || id == 5) {
				v = "https://public.example/paid-original.jpg"
			}
		case "preview_url":
			if id == 4 {
				v = "https://static.jiadilingguang.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_detail_preview.jpg"
			}
		case "description":
			v = "公开描述\n\n提示词: private-prompt"
		case "internal_prompt":
			v = "private-system-prompt"
		case "status":
			v = "published"
			if id == 2 {
				v = "draft"
			}
		case "publish_scope":
			v = "square"
			if id == 3 {
				v = "private"
			}
		case "image_width":
			v = int64(900)
		case "image_height":
			v = int64(1600)
		case "is_published":
			v = int64(1)
			if id == 2 {
				v = int64(0)
			}
		case "user_type":
			v = "miniprogram"
			if id == 2 {
				v = "management"
			}
		case "designer_visible":
			v = int64(1)
			if id == 3 {
				v = int64(0)
			}
		case "device_bind_time", "last_device_change_time", "enterprise_wechat_verified_at":
			v = nil
		case "password", "openid", "unionid", "phone", "device_id", "enterprise_wechat_contact":
			v = "private-account-data"
		case "price":
			v = int64(0)
			if id == 4 || id == 5 {
				v = int64(30)
			}
		case "is_free", "is_featured", "download_count", "like_count", "creator_user_id", "original_task_id", "sort_order", "show_usage_tips", "is_common", "usage_count", "view_count", "COALESCE(can_withdraw,0)", "designer_experience_years", "service_quote", "service_enabled", "enterprise_wechat_verified", "has_password":
			v = int64(0)
		}
		r.values = append(r.values, v)
	}
	return r, nil
}
func (r *legacyTestRows) Columns() []string { return r.columns }
func (r *legacyTestRows) Close() error      { return nil }
func (r *legacyTestRows) Next(dest []driver.Value) error {
	if r.done || r.values == nil {
		return io.EOF
	}
	copy(dest, r.values)
	r.done = true
	return nil
}
func init() { sql.Register("tracking-legacy-test", legacyTestDriver{}) }
func TestLegacyTemplateResolverEnforcesPublicSource(t *testing.T) {
	db, e := sql.Open("tracking-legacy-test", "")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	resolve := makeTrackingLegacyResolver(db)
	route := "pages/templatesquaredetails/templatesquaredetails"
	for _, id := range []int64{2, 3, 404} {
		if _, e := resolve(context.Background(), route, id); e == nil {
			t.Fatalf("accepted private/draft/missing %d", id)
		}
	}
	m, e := resolve(context.Background(), route, 1)
	if e != nil {
		t.Fatal(e)
	}
	if m.Title != "公共庭院" || m.Width != 900 || m.Height != 1600 || strings.Contains(m.VersionSeed, "private") {
		t.Fatalf("bad safe metadata %+v", m)
	}
}

func TestLegacyTemplateResolverUsesPublicCoverForPaidTemplates(t *testing.T) {
	db, err := sql.Open("tracking-legacy-test", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	resolve := makeTrackingLegacyResolver(db)
	route := "pages/templatesquaredetails/templatesquaredetails"
	withPreview, err := resolve(context.Background(), route, 4)
	if err != nil {
		t.Fatal(err)
	}
	want := "https://static.jiadilingguang.com/derived_images/templates/admin/" + testTemplateDerivativeSHA1 + "_detail_preview.jpg"
	if withPreview.CoverURL != want {
		t.Fatalf("paid template cover = %q, want approved preview %q", withPreview.CoverURL, want)
	}
	withoutPreview, err := resolve(context.Background(), route, 5)
	if err != nil {
		t.Fatal(err)
	}
	if withoutPreview.CoverURL != "" {
		t.Fatalf("paid template without a public preview returned %q", withoutPreview.CoverURL)
	}
}

// SELECT expressions can include commas (for example COALESCE on user fields).
func legacySelectColumns(list string) []string {
	var out []string
	depth, start := 0, 0
	for i, c := range list {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, list[start:i])
				start = i + 1
			}
		}
	}
	return append(out, list[start:])
}
