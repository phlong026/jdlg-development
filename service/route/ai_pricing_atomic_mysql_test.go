package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"

	"service/config"
	"service/internal/testmysql"
	"service/model"
)

type priceAdminFixture struct {
	db     *sql.DB
	ai     *model.AIPricingModel
	router *gin.Engine
}

func newPriceAdminFixture(t *testing.T, db *sql.DB, client *redis.Client) *priceAdminFixture {
	t.Helper()
	if db == nil {
		db = testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
		client = redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
		t.Cleanup(func() { client.Close() })
	}
	f := &priceAdminFixture{db, model.NewAIPricingModel(db, client), gin.New()}
	versions := model.NewAIPricingVersionModel(db)
	global := model.NewPricingConfigModel(db)
	for _, init := range []func() error{f.ai.InitTable, versions.InitTable, global.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	admin := f.router.Group("/admin", sessions.Sessions("test", cookie.NewStore([]byte("fixture-cookie-key-32-byte-local"))), func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set("user_id", int64(42))
		s.Set("username", "运营")
	}, AuthRequired)
	RegisterAIManagementRoutes(admin, f.ai, nil, versions)
	RegisterAIOverviewManagementRoutes(admin, nil, nil, f.ai, versions, nil, nil, nil)
	RegisterPricingManagementRoutes(admin, global, &config.Config{})
	return f
}

func (f *priceAdminFixture) request(method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "/admin"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	f.router.ServeHTTP(w, r)
	return w
}

func (f *priceAdminFixture) expect(t *testing.T, method, path, body string, status int) string {
	t.Helper()
	w := f.request(method, path, body)
	if w.Code != status || strings.Contains(w.Body.String(), "injected") || strings.Contains(w.Body.String(), "private") {
		t.Errorf("%s %s got %d, want %d; response %.140s", method, path, w.Code, status, w.Body.String())
	}
	return w.Body.String()
}

func (f *priceAdminFixture) exec(t *testing.T, q string) {
	t.Helper()
	if _, err := f.db.Exec(q); err != nil {
		t.Fatal(err)
	}
}

func (f *priceAdminFixture) check(t *testing.T, q, want string) {
	t.Helper()
	var got string
	if err := f.db.QueryRow(q).Scan(&got); err != nil || got != want {
		t.Errorf("%s: got %q (%v), want %q", q, got, err, want)
	}
}

const priceChange = `{"scene":"ai_draw_single","stones":27,"expected_revision":"0","note":"调价一","operator":"伪造"}`
const priceState = `SELECT CONCAT(stones,':',(SELECT COUNT(*) FROM ai_pricing_versions)) FROM ai_pricing WHERE scene='ai_draw_single'`

func TestPricingAuditFailureMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	f.exec(t, `CREATE TRIGGER reject_price_audit BEFORE INSERT ON ai_pricing_versions FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'`)
	f.expect(t, "POST", "/ai/pricing", priceChange, 500)
	f.check(t, priceState, "20:0")
	f.exec(t, "DROP TABLE ai_pricing_versions")
	f.expect(t, "POST", "/ai/pricing", priceChange, 500)
	f.expect(t, "GET", "/ai/pricing/ops", "", 500)
	f.check(t, "SELECT stones FROM ai_pricing WHERE scene='ai_draw_single'", "20")
}

func TestPricingConcurrentOperatorsMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	const n = 8
	start := make(chan struct{})
	results := make(chan int, n)
	for i := 0; i < n; i++ {
		go func() {
			<-start
			body := fmt.Sprintf(`{"scene":"ai_draw_single","stones":%d,"expected_revision":"0"}`, 30+i)
			results <- f.request("POST", "/ai/pricing", body).Code
		}()
	}
	close(start)
	got := map[int]int{}
	for i := 0; i < n; i++ {
		got[<-results]++
	}
	t.Logf("same revision: %v", got)
	if got[200] != 1 || got[409] != n-1 {
		t.Errorf("expected exactly 1 commit and %d conflicts", n-1)
	}
	f.check(t, "SELECT COUNT(*) FROM ai_pricing_versions", "1")
	f.check(t, `SELECT COUNT(*) FROM ai_pricing_versions v JOIN ai_pricing p USING(scene)
		WHERE v.old_stones=20 AND v.new_stones=p.stones AND v.operator='运营'`, "1")
}

func TestPricingConfirmationMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	for _, body := range []string{
		`{"scene":"ai_draw_single","stones":31}`,
		`{"scene":"ai_draw_single","stones":31,"expected_revision":null}`,
		`{"scene":"ai_draw_single","stones":31,"expected_revision":"0","EXPECTED_REVISION":"0"}`,
		`{"scene":"ai_draw_single","stones":31,"expected_revision":"0"}{}`,
		`{"scene":"ai_draw_single","stones":-1,"expected_revision":"0"}`,
		`{"scene":"ai_draw_single","stones":20,"expected_revision":"0","extra_config":[]}`,
		`{"scene":"ai_draw_single","stones":null,"expected_revision":"0"}`,
		`{"scene":"ai_draw_single","expected_revision":"0"}`,
	} {
		f.expect(t, "POST", "/ai/pricing", body, 400)
	}
	f.check(t, priceState, "20:0")
	f.expect(t, "POST", "/ai/pricing", `{"scene":"ai_draw_single","stones":0,"expected_revision":"0"}`, 200)
	f.check(t, priceState, "0:1")
}

func TestPricingAuthoritativeHistoryMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	if _, err := f.ai.GetByScene("ai_draw_single"); err != nil {
		t.Fatal(err)
	}
	// A previous deployment left the cache at 20 and the DB at 22.
	f.exec(t, `UPDATE ai_pricing SET stones=22, extra_config='{"provider":"private","reference":9007199254740993}' WHERE scene='ai_draw_single'`)
	f.expect(t, "POST", "/ai/pricing", priceChange, 200)
	f.check(t, `SELECT CONCAT(old_stones,':',new_stones,':',operator,':',note) FROM ai_pricing_versions`, "22:27:运营:调价一")
	p, err := f.ai.GetByScene("ai_draw_single")
	if err != nil || p.Stones != 27 || p.GetExtraConfig() != `{"provider":"private","reference":9007199254740993}` {
		t.Errorf("after price-only edit price or operational config changed unexpectedly (%v)", err)
	}
	for _, path := range []string{"/ai/pricing", "/ai/pricing/ops"} {
		raw := f.expect(t, "GET", path, "", 200)
		var result struct {
			Data []struct {
				Scene    string
				Stones   int64
				Revision string
				Latest   *model.AIPricingVersion `json:"latest_version"`
			}
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range result.Data {
			if item.Scene != "ai_draw_single" {
				continue
			}
			found = item.Revision == "1" && item.Stones == 27
			if strings.HasSuffix(path, "/ops") && (item.Latest == nil || item.Latest.NewStones != item.Stones || item.Latest.OldStones != 22) {
				t.Error("inconsistent management snapshot")
			}
		}
		if !found {
			t.Errorf("%s missing price revision", path)
		}
	}
	f.expect(t, "POST", "/ai/pricing", `{"scene":"ai_draw_single","stones":22,"expected_revision":"1"}`, 200)
	// Back to the original price, but the first revision must remain stale.
	f.expect(t, "POST", "/ai/pricing", priceChange, 409)
	f.check(t, priceState, "22:2")
}

func TestPricingFrozenTaskMySQL(t *testing.T) {
	g := newGenFixture(t)
	f := newPriceAdminFixture(t, g.db, g.client)
	first := g.post(t, 1, 10, genKeyBody, 200)
	f.expect(t, "POST", "/ai/pricing", priceChange, 200)
	g.post(t, 1, 10, `{"idempotency_key":"next","expected_price":20}`, 409)
	if replay := g.post(t, 1, 10, genKeyBody, 200); replay != first {
		t.Error("replay lost original frozen price")
	}
	g.check(t, 80, 1)
	g.post(t, 1, 10, `{"idempotency_key":"next","expected_price":27}`, 200)
	g.check(t, 53, 2)
}

const adminGlobalBody = `{"expected_revision":"0","recharge_plans":[{"title":"档位一","amount_fen":100}],"cert_prices":[{"product_id":"cert_designer","price_fen":200},{"product_id":"cert_enterprise","price_fen":600}]}`

func TestPricingGlobalRevisionMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	f.expect(t, "PUT", "/pricing", strings.Replace(adminGlobalBody, `"expected_revision":"0",`, "", 1), 400)
	f.expect(t, "PUT", "/pricing", adminGlobalBody, 200)
	reader := model.NewPricingConfigModel(f.db)
	if p, err := reader.Get(); err != nil || p == nil || p.CertPrices[0].PriceFen != 200 {
		t.Fatal("could not read first version", err)
	}
	next := strings.Replace(adminGlobalBody, ":200", ":300", 1)
	f.expect(t, "PUT", "/pricing", next, 409)
	next = strings.Replace(next, `"0"`, `"1"`, 1)
	f.expect(t, "PUT", "/pricing", next, 200)
	if p, err := reader.Get(); err != nil || p == nil || p.CertPrices[0].PriceFen != 300 {
		t.Error("second instance still serves old confirmation price", err)
	}
	f.check(t, `SELECT COUNT(*) FROM pricing_config_versions WHERE operator='运营'`, "2")
	f.exec(t, `CREATE TRIGGER reject_config_audit BEFORE INSERT ON pricing_config_versions FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'`)
	f.expect(t, "PUT", "/pricing", strings.Replace(adminGlobalBody, `"0"`, `"2"`, 1), 500)
	raw := f.expect(t, "GET", "/pricing", "", 200)
	if !strings.Contains(raw, `"revision":"2"`) || !strings.Contains(raw, `"price_fen":300`) {
		t.Errorf("audit failure changed current configuration: %.140s", raw)
	}
}

func TestPricingManagementAccessMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	users := model.NewUserModel(f.db)
	if err := users.InitTable(); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO users(id,username,user_type) VALUES(42,'operator','management')`)
	f.exec(t, `CREATE TABLE management_access(user_id BIGINT PRIMARY KEY,scope VARCHAR(32) NOT NULL,enabled BOOLEAN NOT NULL,version BIGINT NOT NULL) ENGINE=InnoDB`)
	f.exec(t, `INSERT INTO management_access VALUES(42,'crm_only',true,1)`)
	var loggedIn bool
	var username string
	f.router = gin.New()
	admin := f.router.Group("/admin", sessions.Sessions("test", cookie.NewStore([]byte("fixture-cookie-key-32-byte-local"))), func(c *gin.Context) {
		if loggedIn {
			sessions.Default(c).Set("user_id", int64(42))
			sessions.Default(c).Set("username", username)
		}
	}, AuthRequired, ManagementAccessRequired(users))
	RegisterAIManagementRoutes(admin, f.ai, nil, model.NewAIPricingVersionModel(f.db))
	RegisterAIOverviewManagementRoutes(admin, nil, nil, f.ai, model.NewAIPricingVersionModel(f.db), nil, nil, nil)
	RegisterPricingManagementRoutes(admin, model.NewPricingConfigModel(f.db), &config.Config{})
	both := func(status int) {
		t.Helper()
		f.expect(t, "POST", "/ai/pricing", priceChange, status)
		f.expect(t, "PUT", "/pricing", adminGlobalBody, status)
		f.expect(t, "GET", "/ai/pricing?include_config=1", "", status)
	}
	both(401)
	loggedIn, username = true, "运营"
	both(403)
	f.exec(t, `UPDATE management_access SET scope='platform_admin',enabled=false`)
	both(403)
	f.exec(t, `UPDATE management_access SET enabled=true`)
	username = ""
	both(401)
	f.check(t, priceState, "20:0")
	f.check(t, "SELECT COUNT(*) FROM pricing_configs", "0")
	username = "运营"
	both(200)
	const raw = `{"provider":"private","reference":9007199254740993}`
	f.exec(t, "UPDATE ai_pricing SET extra_config='"+raw+"' WHERE scene='ai_draw_single'")
	f.expect(t, "GET", "/ai/pricing", "", 200)
	f.expect(t, "GET", "/ai/pricing/ops", "", 200)
	w := f.request("GET", "/ai/pricing?include_config=1", "")
	var reply struct {
		Data []struct {
			Scene  string `json:"scene"`
			Config string `json:"extra_config"`
		} `json:"data"`
	}
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
		t.Fatal("administrator configuration response or caching policy invalid")
	}
	for _, p := range reply.Data {
		if p.Scene == "ai_draw_single" && p.Config == raw {
			return
		}
	}
	t.Fatal("administrator could not inspect the exact configuration")
}

func TestPricingCreateAndConfigMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	const body = `{"scene":"custom","stones":10,"expected_revision":"0","create":true}`
	f.expect(t, "POST", "/ai/pricing", strings.Replace(body, "custom", "ai_draw_single", 1), 409)
	f.expect(t, "POST", "/ai/pricing", body, 200)
	f.expect(t, "POST", "/ai/pricing", body, 409)
	f.expect(t, "POST", "/ai/pricing", `{"scene":"custom","stones":10,"expected_revision":"1","extra_config":{"provider":"private","reference":9007199254740993}}`, 200)
	f.expect(t, "POST", "/ai/pricing", `{"scene":"custom","stones":40,"expected_revision":"1"}`, 409)
	f.expect(t, "GET", "/ai/pricing/versions?scene=custom", "", 200)
	f.expect(t, "GET", "/ai/pricing", "", 200)
	f.expect(t, "GET", "/ai/pricing/ops", "", 200)
	f.check(t, `SELECT COUNT(*) FROM ai_pricing_versions WHERE scene='custom' AND old_stones=10 AND new_stones=10`, "2")
	f.check(t, `SELECT extra_config FROM ai_pricing WHERE scene='custom'`, `{"provider":"private","reference":9007199254740993}`)
}

func TestPricingConfigTextMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	f.expect(t, "GET", "/ai/pricing?include_config=1", "", 403)
	const prefix = `{"scene":"ai_draw_single","stones":21,"expected_revision":"0",`
	for _, test := range []string{
		`"extra_config_json":"[]"`, `"extra_config_json":"null"`, `"extra_config_json":""`,
		`"extra_config_json":"{}","extra_config":{}`, `"extra_config_json":123`,
		`"extra_config_json":"{\"x\":1,\"x\":2}"`,
	} {
		f.expect(t, "POST", "/ai/pricing", prefix+test+"}", 400)
	}
	f.check(t, priceState, "20:0")
	const raw = `{"provider":"private","reference":9007199254740993}`
	f.expect(t, "POST", "/ai/pricing", prefix+fmt.Sprintf(`"extra_config_json":%q}`, raw), 200)
	f.check(t, `SELECT extra_config FROM ai_pricing WHERE scene='ai_draw_single'`, raw)
}

func TestPricingGlobalConcurrentCreationMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	start := make(chan struct{})
	results := make(chan int, 2)
	for _, price := range []string{":300", ":400"} {
		go func() {
			<-start
			results <- f.request("PUT", "/pricing", strings.Replace(adminGlobalBody, ":200", price, 1)).Code
		}()
	}
	close(start)
	a, b := <-results, <-results
	if (a != 200 || b != 409) && (a != 409 || b != 200) {
		t.Fatalf("concurrent creation %d,%d", a, b)
	}
	f.check(t, `SELECT COUNT(*) FROM pricing_configs p JOIN pricing_config_versions v USING(config_key) WHERE v.new_value=p.config_value AND v.old_value IS NULL`, "1")
}

type pricingSetBarrier struct {
	ready, release chan struct{}
	once           sync.Once
}

func (h *pricingSetBarrier) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *pricingSetBarrier) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *pricingSetBarrier) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "set" {
			h.once.Do(func() { close(h.ready) })
			select {
			case <-h.release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return next(ctx, cmd)
	}
}

func TestPricingCacheCoherenceMySQL(t *testing.T) {
	f := newPriceAdminFixture(t, nil, nil)
	// Pause a genuine cold read immediately before it populates Redis. A concurrent
	// update must not be able to commit and invalidate the cache before this SET.
	h := &pricingSetBarrier{ready: make(chan struct{}), release: make(chan struct{})}
	f.ai.Redis.AddHook(h)
	done := make(chan error, 1)
	go func() { _, err := f.ai.GetByScene("ai_draw_single"); done <- err }()
	select {
	case <-h.ready:
	case err := <-done:
		t.Fatalf("cold read missed cache fill: %v", err)
	case <-time.After(5 * time.Second):
		close(h.release)
		t.Fatal("timed out waiting for cache fill")
	}
	var value int64
	err := f.db.QueryRow(`SELECT stones FROM ai_pricing WHERE scene='ai_draw_single' FOR UPDATE NOWAIT`).Scan(&value)
	close(h.release)
	if readErr := <-done; readErr != nil {
		t.Fatal(readErr)
	}
	var lockErr *mysql.MySQLError
	if !errors.As(err, &lockErr) || lockErr.Number != 3572 {
		t.Errorf("cache fill was not fenced by the locked price row: %v", err)
	}
	f.expect(t, "POST", "/ai/pricing", priceChange, 200)
	if f.ai.Redis.Exists(t.Context(), "ai_pricing:scene:ai_draw_single").Val() != 0 {
		t.Error("stale cache survived revision")
	}
	if err := f.ai.Redis.Close(); err != nil {
		t.Fatal(err)
	}
	f.expect(t, "POST", "/ai/pricing", `{"scene":"ai_draw_single","stones":28,"expected_revision":"1"}`, 500)
	f.check(t, priceState, "27:1")
}
