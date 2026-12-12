package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"service/model"
	"service/tracking"
	"strings"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

type customerLinkDriver struct{}
type customerLinkConn struct{}
type customerLinkRows struct {
	value driver.Value
	done  bool
}

func (customerLinkDriver) Open(string) (driver.Conn, error)  { return customerLinkConn{}, nil }
func (customerLinkConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (customerLinkConn) Close() error                        { return nil }
func (customerLinkConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (customerLinkConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "workbench_organization_members") && !strings.Contains(query, "tracking_access") {
		return workbenchAuthorizationFixtureRows("miniprogram", "active", true), nil
	}
	if strings.Contains(query, "FROM users u LEFT JOIN business_contact_consents") {
		ids := []int64{}
		for _, arg := range args[1:] {
			if id, ok := arg.Value.(int64); ok {
				ids = append(ids, id)
			}
		}
		return &pickerHandoffRows{ids: ids}, nil
	}

	if strings.Contains(query, "SELECT p.user_id") {
		return &customerChoiceRows{values: []driver.Value{int64(101), "张女士", "", "乡墅业主"}}, nil
	}
	if strings.Contains(query, "SELECT u.id,COALESCE(b.accepted") {
		return &customerChoiceRows{values: []driver.Value{int64(101), true, int64(1), model.BusinessContactConsentPurpose, model.BusinessContactConsentVersion, true, "contacted", "sales", nil}}, nil
	}
	if strings.Contains(query, "SELECT t.owner_id, 0 AS borrowed") {
		return &myScopeOwnerRows{values: []myScopeOwner{{"company", false}}}, nil
	}
	if strings.Contains(query, "SELECT 1 FROM users") {
		return &customerLinkRows{value: int64(1)}, nil
	}
	for _, clause := range []string{"tomb.kind='deletion'", "sh.kind='share'", "e.owner_id IN", "touch.source='share_tracking_my'", "project.kind='note_project'", "deleted.kind='note_project_deletion'"} {
		if !strings.Contains(query, clause) {
			return nil, errors.New("missing trusted relationship: " + clause)
		}
	}
	if strings.Contains(query, "LIMIT 400") || strings.Contains(query, "share_cursor") {
		return nil, errors.New("relationship must not depend on analytics window")
	}
	hasCompany := false
	for _, arg := range args {
		if arg.Value == "company" {
			hasCompany = true
		}
	}
	return &customerLinkRows{value: args[4].Value == "u:7" && args[3].Value == "u:101" && hasCompany}, nil
}
func (*customerLinkRows) Columns() []string { return []string{"allowed"} }
func (*customerLinkRows) Close() error      { return nil }
func (r *customerLinkRows) Next(out []driver.Value) error {
	if r.done {
		return io.EOF
	}
	out[0] = r.value
	r.done = true
	return nil
}
func init() { sql.Register("my-customer-project-link-test", customerLinkDriver{}) }

func TestProjectCustomerVerifierAcceptsOlderOwnRelationshipAndRejectsOtherActor(t *testing.T) {
	db, _ := sql.Open("my-customer-project-link-test", "")
	defer db.Close()
	svc := tracking.New(nil, tracking.Config{Tenant: "tenant"})
	verify := makeProjectCustomerLinkVerifier(db, svc)
	own := tracking.Scope{Tenant: "tenant", Actor: 7, Owners: []string{"designer-7"}, Manage: true, View: true}
	if err := verify(context.Background(), own, "u:101"); err != nil {
		t.Fatalf("own pre-400 relationship rejected: %v", err)
	}
	other := own
	other.Actor = 8
	if err := verify(context.Background(), other, "u:101"); err == nil {
		t.Fatal("same-owner other actor acquired customer reference")
	}
	for _, ref := range []string{"u:0101", "101", "crm-101", "u:0"} {
		if err := verify(context.Background(), own, ref); err == nil {
			t.Fatalf("invalid canonical ref accepted: %s", ref)
		}
	}
	revoked := own
	revoked.Manage = false
	if err := verify(context.Background(), revoked, "u:101"); err == nil {
		t.Fatal("revoked project manager linked customer")
	}
}

func TestProjectCustomerRelationshipParametersNeverInterpolateCallerValues(t *testing.T) {
	scope := tracking.Scope{Tenant: "tenant' OR 1=1", Actor: 7, Owners: []string{"owner' OR 1=1"}}
	query, args := projectCustomerRelationshipQuery(scope, "u:101", 101)
	if strings.Contains(query, scope.Tenant) || strings.Contains(query, scope.Owners[0]) || len(args) == 0 || strings.Count(query, "?") != len(args) {
		t.Fatal("relationship query interpolates data")
	}
}

type pickerHandoffRows struct {
	ids  []int64
	done int
}

func (r *pickerHandoffRows) Columns() []string {
	return []string{"id", "accepted", "revision", "purpose", "version", "phone", "status", "assigned", "next"}
}
func (*pickerHandoffRows) Close() error { return nil }
func (r *pickerHandoffRows) Next(out []driver.Value) error {
	if r.done >= len(r.ids) {
		return io.EOF
	}
	out[0], out[1], out[2], out[3], out[4], out[5], out[6], out[7], out[8] =
		r.ids[r.done], false, int64(0), "", "", false, "", "", nil
	r.done++
	return nil
}

// 「可关联客户」候选必须与关系核验同口径（2026-12-08 用户拍板放开为内容口径）：
// 核验含内容分支后，选择器照客户查看的全量列，列出即可关联。
func TestProjectCustomerPickerListsOnlyLinkableCustomers(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	store := &myRouteStore{rows: map[string]tracking.Record{}}
	seed := func(row tracking.Record, payload any) {
		t.Helper()
		var err error
		row.Payload, err = json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		store.rows[row.Kind+":"+row.ID] = row
	}
	seedVisit := func(id int, sharer, visitor string) {
		shareID := fmt.Sprintf("share-%d", id)
		seed(tracking.Record{Kind: "share", ID: "token-" + shareID, Owner: "company", Visitor: sharer, Share: shareID, At: now.Add(-time.Duration(id) * time.Hour)},
			tracking.Share{ID: shareID, Owner: "company", Sharer: sharer, Route: "pages/inspirationdetail/inspirationdetail", Content: fmt.Sprintf("legacy-%d", id), Version: 7, Channel: "app_message", Expires: now.Add(time.Hour)})
		seed(tracking.Record{Kind: "event", ID: fmt.Sprintf("view-%d", id), Owner: "company", Session: fmt.Sprintf("session-%d", id), Visitor: visitor, Share: shareID, At: now.Add(-time.Minute)},
			tracking.Event{ID: fmt.Sprintf("view-%d", id), Type: "page_view", Route: "pages/inspirationdetail/inspirationdetail", Version: 7, View: fmt.Sprintf("view-%d", id), Session: fmt.Sprintf("session-%d", id), Share: shareID, Occurred: now.Add(-time.Minute), Received: now.Add(-time.Minute)})
	}
	seedVisit(1, "u:11", "u:77") // 我的分享带来的客户
	seedVisit(2, "u:22", "u:99") // 同事的分享带来的客户：放开后同样可关联

	db, _ := sql.Open("my-customer-project-link-test", "")
	defer db.Close()
	service := tracking.New(store, tracking.Config{Tenant: "tenant"})
	service.Now = func() time.Time { return now }
	scope := tracking.Scope{Tenant: "tenant", Actor: 11, Owners: []string{"company"}, View: true, ContentOwners: []string{"company"}}
	page, err := myProjectCustomerChoices(context.Background(), service, model.NewCustomerServiceModel(db), scope, tracking.Filter{AsOf: now, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]bool{}
	for _, item := range page["items"].([]myProjectCustomerChoice) {
		refs[item.CustomerRef] = true
	}
	if !refs["u:77"] || !refs["u:99"] || len(refs) != 2 {
		t.Fatalf("linkable candidates = %v, want both u:77 and u:99 (content scope is now the linking scope)", refs)
	}
}

func TestNamedProjectViewDoesNotExpandCustomerLinkEligibility(t *testing.T) {
	query, _ := projectCustomerRelationshipQuery(tracking.Scope{Tenant: "tenant", Actor: 7, Owners: []string{"owner"}}, "u:101", 101)
	if strings.Contains(query, "'note_view'") {
		t.Fatal("passive named view must not qualify an account for CRM/project linking")
	}
	if !strings.Contains(query, "activity.kind IN ('note_open','note_feedback','note_confirm')") {
		t.Fatal("trusted explicit project relationship predicates changed")
	}
}

type customerHandoffFixture struct{ state model.MyCustomerHandoff }

func (f customerHandoffFixture) MyCustomerHandoff(_ context.Context, actor, customer int64) (model.MyCustomerHandoff, error) {
	if actor != 7 || customer != 101 {
		return model.MyCustomerHandoff{}, errors.New("wrong customer actor")
	}
	return f.state, nil
}
func TestMyCustomerDetailChecksRealContactReadinessAndKeepsConvertedStatus(t *testing.T) {
	detail := tracking.MyVisitorDetail{Visitor: tracking.Visitor{Key: "u:101", State: "identified", IdentityType: "乡墅业主"}}
	scope := tracking.Scope{Actor: 7}
	for _, tc := range []struct {
		state model.MyCustomerHandoff
		can   bool
	}{
		{model.MyCustomerHandoff{}, false},
		{model.MyCustomerHandoff{ContactReady: true}, true},
		{model.MyCustomerHandoff{Converted: true, Status: "contacted", Assigned: true}, false},
	} {
		out, err := presentMyCustomerHandoff(context.Background(), customerHandoffFixture{tc.state}, scope, detail)
		if err != nil || out.CanConvertLead != tc.can || out.Handoff.Converted != tc.state.Converted {
			t.Fatalf("contact gating failed: %+v %v", out, err)
		}
		if !tc.state.ContactReady && !tc.state.Converted && out.ConversionReason == "" {
			t.Fatal("missing lawful contact guidance")
		}
	}
}

type customerChoiceRows struct{ values []driver.Value }

func (r *customerChoiceRows) Columns() []string {
	columns := make([]string, len(r.values))
	for i := range columns {
		columns[i] = "field"
	}
	return columns
}
func (*customerChoiceRows) Close() error { return nil }
func (r *customerChoiceRows) Next(out []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(out, r.values)
	r.values = nil
	return nil
}
func TestProjectCustomerExactPreselectionUsesIndependentAuthorizedRelationship(t *testing.T) {
	db, _ := sql.Open("my-customer-project-link-test", "")
	defer db.Close()
	// No analytics store: a legitimate old customer is selected through the
	// indexed relationship, not through the first 400-share analytics window.
	svc := tracking.New(nil, tracking.Config{Tenant: "tenant"})
	scope := tracking.Scope{Tenant: "tenant", Actor: 7, Owners: []string{"company"}, View: true}
	page, err := myProjectCustomerChoices(context.Background(), svc, model.NewCustomerServiceModel(db), scope, tracking.Filter{Visitor: "u:101"})
	if err != nil {
		t.Fatal(err)
	}
	items := page["items"].([]myProjectCustomerChoice)
	if len(items) != 1 || items[0].CustomerRef != "u:101" || items[0].Nickname != "张女士" {
		t.Fatalf("wrong precise candidate: %+v", items)
	}
	for _, ref := range []string{"u:999", "u:0101"} {
		if _, err := myProjectCustomerChoices(context.Background(), svc, model.NewCustomerServiceModel(db), scope, tracking.Filter{Visitor: ref}); err == nil {
			t.Fatalf("unknown/untrusted customer fell back to list: %s", ref)
		}
	}
	other := scope
	other.Actor = 8
	if _, err := myProjectCustomerChoices(context.Background(), svc, model.NewCustomerServiceModel(db), other, tracking.Filter{Visitor: "u:101"}); err == nil {
		t.Fatal("another actor selected private customer")
	}
}

func TestMyCustomerHandoffUsesCurrentIdentityRoutingWithoutDroppingConsent(t *testing.T) {
	for _, tc := range []struct {
		identity string
		ready    bool
		can      bool
	}{
		{"乡墅业主", true, true},
		{"设计师", true, true},
		{"设计师", false, false},
		{"", true, true},
		{"unknown", true, false},
	} {
		detail := tracking.MyVisitorDetail{Visitor: tracking.Visitor{Key: "u:101", State: "identified", IdentityType: tc.identity}}
		out, err := presentMyCustomerHandoff(context.Background(), customerHandoffFixture{model.MyCustomerHandoff{ContactReady: tc.ready}}, tracking.Scope{Actor: 7}, detail)
		if err != nil || out.CanConvertLead != tc.can {
			t.Fatalf("identity=%q ready=%v out=%+v err=%v", tc.identity, tc.ready, out, err)
		}
		if !tc.can && out.ConversionReason == "" {
			t.Fatal("missing conversion guidance")
		}
	}
}

// 2026-12-08 用户拍板：写口径放开为与展示一致——只要是我的内容，客户经同事的
// 分享、直接打开进来也可关联项目、可转线索。内容分支的 SQL 语义必须上真库验证：
// 内容归属上的非本人访问算数；其它归属不算；本人自看不算；删除标记优先。
func TestProjectCustomerRelationshipContentBranchWithMySQL(t *testing.T) {
	dsn := os.Getenv("JDLG_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set JDLG_TEST_MYSQL_DSN to a disposable loopback MySQL database")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse JDLG_TEST_MYSQL_DSN: %v", err)
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || cfg.Net != "tcp" || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
		t.Fatalf("JDLG_TEST_MYSQL_DSN must use loopback TCP, got network=%q", cfg.Net)
	}
	// 核验查询在一条 SQL 里多次引用 tracking_records，会话级临时表不能重开：
	// 建一个一次性真实库，跑完整库删除。
	cfg.DBName = fmt.Sprintf("jdlg_link_branch_%d", time.Now().UnixNano())
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE DATABASE " + cfg.DBName + " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DROP DATABASE IF EXISTS " + cfg.DBName) })
	if _, err = db.Exec("USE " + cfg.DBName); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, ddl := range []string{`CREATE TABLE tracking_records (
		tenant_id VARCHAR(64) NOT NULL, kind VARCHAR(24) NOT NULL, record_id VARCHAR(128) NOT NULL,
		owner_id VARCHAR(64) NOT NULL DEFAULT '', visitor_key VARCHAR(128) NOT NULL DEFAULT '',
		session_id VARCHAR(128) NOT NULL DEFAULT '', content_id VARCHAR(128) NOT NULL DEFAULT '',
		share_id VARCHAR(128) NOT NULL DEFAULT '', occurred_at DATETIME(6) NOT NULL, payload JSON NOT NULL,
		PRIMARY KEY (tenant_id, kind, record_id),
		INDEX tracking_scope_time (tenant_id, kind, owner_id, occurred_at),
		INDEX tracking_visitor_time (tenant_id, visitor_key, occurred_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`, `CREATE TABLE customer_service_events (
		id BIGINT AUTO_INCREMENT PRIMARY KEY, user_id BIGINT NOT NULL, event_type VARCHAR(64) NOT NULL,
		source VARCHAR(64) NOT NULL DEFAULT '', payload JSON NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`} {
		if _, err = db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	const tenant = "local-link-branch-fixture"
	now := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	insert := func(recs ...tracking.Record) {
		t.Helper()
		for _, rec := range recs {
			if _, err = db.ExecContext(ctx, `INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,visitor_key,session_id,share_id,occurred_at,payload) VALUES (?,?,?,?,?,?,?,?,?)`,
				tenant, rec.Kind, rec.ID, rec.Owner, rec.Visitor, rec.Session, rec.Share, rec.At.UTC().Format("2006-01-02 15:04:05.999999"), string(rec.Payload)); err != nil {
				t.Fatal(err)
			}
		}
	}
	marshal := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	sh77 := tracking.Share{ID: "share-77", Route: "pages/contentreader/contentreader", Content: "c-1", Version: 1, Owner: "company", Sharer: "u:7", Session: "designer-session", Channel: "app_message", Origin: "miniprogram", Expires: now.Add(time.Hour)}
	srow := tracking.Record{Kind: "share", ID: "token-share-77", Owner: "company", At: now.Add(-2 * time.Hour), Payload: marshal(sh77)}
	srow.Visitor, srow.Session, srow.Share = sh77.Sharer, sh77.Session, sh77.ID
	event := func(id, owner string, at time.Time) tracking.Record {
		return tracking.Record{Kind: "event", ID: id, Owner: owner, At: at, Payload: marshal(map[string]any{"event_id": id, "event_type": "page_view"})}
	}
	insert(srow,
		event("view-77", "company", now.Add(-time.Hour)),
		event("view-202", "company", now.Add(-50*time.Minute)),
		event("view-203", "other", now.Add(-45*time.Minute)),
		event("view-204", "company", now.Add(-40*time.Minute)),
		event("view-205", "company", now.Add(-35*time.Minute)),
		tracking.Record{Kind: "deletion", ID: "u:205", Owner: "company", At: now.Add(-30 * time.Minute), Payload: marshal(map[string]string{"visitor": "u:205"})},
	)
	fix := func(visitor string) {
		t.Helper()
		if _, err = db.ExecContext(ctx, `UPDATE tracking_records SET visitor_key=? WHERE tenant_id=? AND kind='event' AND record_id=?`, visitor, tenant, "view-"+strings.TrimPrefix(visitor, "u:")); err != nil {
			t.Fatal(err)
		}
	}
	fix("u:77")
	fix("u:202")
	fix("u:203")
	fix("u:7")
	fix("u:205")
	if _, err = db.ExecContext(ctx, `UPDATE tracking_records SET session_id=? WHERE tenant_id=? AND kind='share' AND record_id=?`, "designer-session", tenant, "token-share-77"); err != nil {
		t.Fatal(err)
	}
	// view-77 经 share-77 入场：入场分享盖在事件的 share_id 列上。
	if _, err = db.ExecContext(ctx, `UPDATE tracking_records SET share_id=? WHERE tenant_id=? AND kind='event' AND record_id=?`, "share-77", tenant, "view-77"); err != nil {
		t.Fatal(err)
	}

	scope := tracking.Scope{Tenant: tenant, Actor: 7, Owners: []string{"company", "other"}, ContentOwners: []string{"company"}}
	for _, tc := range []struct {
		ref  string
		want bool
	}{
		{"u:77", true},  // 经我的分享（sharer 分支，回归）
		{"u:202", true}, // 经同事的分享看过我的内容（内容分支）
		{"u:203", false},
		{"u:204", false}, // 只是设计师本人自看
		{"u:205", false}, // 访问记录已删除
	} {
		query, args := projectCustomerRelationshipQuery(scope, tc.ref, 0)
		var allowed bool
		if err = db.QueryRowContext(ctx, query, args...).Scan(&allowed); err != nil {
			t.Fatalf("%s: %v", tc.ref, err)
		}
		if allowed != tc.want {
			t.Fatalf("%s allowed = %v, want %v", tc.ref, allowed, tc.want)
		}
	}

	// Borrowed material alone may only authorize the customer relationship
	// through a verifiable card from the current organization.
	scope.ContentOwners = []string{}
	scope.OrganizationID = 12
	for _, since := range []time.Time{{}, srow.At, srow.At.Add(time.Millisecond)} {
		scope.LegacyShareSince = since
		query, args := projectCustomerRelationshipQuery(scope, "u:77", 77)
		var allowed bool
		if err := db.QueryRowContext(ctx, query, args...).Scan(&allowed); err != nil || allowed != since.Equal(srow.At) {
			t.Fatalf("relationship with grant since %v: allowed=%v, err=%v", since, allowed, err)
		}
	}
	scope.MultipleOrganizations = true
	for _, issuer := range []int64{0, 11, 12} {
		if issuer > 0 {
			if _, err := db.ExecContext(ctx, `UPDATE tracking_records SET payload=JSON_SET(payload,'$.issuer_organization_id',CAST(? AS UNSIGNED)) WHERE tenant_id=? AND kind='share' AND record_id='token-share-77'`, issuer, tenant); err != nil {
				t.Fatal(err)
			}
		}
		query, args := projectCustomerRelationshipQuery(scope, "u:77", 77)
		var allowed bool
		if err := db.QueryRowContext(ctx, query, args...).Scan(&allowed); err != nil || allowed != (issuer == 12) {
			t.Fatalf("relationship with issuer %d: allowed=%v, err=%v", issuer, allowed, err)
		}
	}
}
