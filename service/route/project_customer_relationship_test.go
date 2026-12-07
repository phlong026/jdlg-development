package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"service/model"
	"service/tracking"
	"strings"
	"testing"
	"time"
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
	if strings.Contains(query, "workbench_organization_members") {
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

// 「可关联客户」候选必须与关系核验同口径：核验只认经本人分享或本人项目的客户。
// 按内容展示（MyVisitors）比核验宽，选择器若照单全收，用户选中就 403。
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
	seedVisit(2, "u:22", "u:99") // 同事的分享带来的客户：看得见，但核验不认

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
	if !refs["u:77"] || refs["u:99"] || len(refs) != 1 {
		t.Fatalf("linkable candidates = %v, want only u:77; a customer listed here must pass the relationship check", refs)
	}
}

// 写动作（关联项目、转线索）只认经本人分享的客户；展示按内容更宽，但展示不扩权。
func TestSharerOnlyScopeKeepsWritesOnTheShareGraph(t *testing.T) {
	scope := tracking.Scope{Tenant: "tenant", Actor: 11, Owners: []string{"company", "partner"}, View: true, ContentOwners: []string{"company"}}
	linkable := sharerOnlyScope(scope)
	if linkable.ContentOwners == nil || len(linkable.ContentOwners) != 0 || strings.Join(linkable.Owners, ",") != "company,partner" || linkable.Actor != 11 || !linkable.View {
		t.Fatalf("sharerOnlyScope = %+v, want ContentOwners empty, Owners/View untouched", linkable)
	}
	if mutated := sharerOnlyScope(scope); len(mutated.Owners) != 2 {
		t.Fatal("sharerOnlyScope must not mutate its argument")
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
		state     model.MyCustomerHandoff
		can       bool
		reachable bool
	}{
		{model.MyCustomerHandoff{}, false, true},
		{model.MyCustomerHandoff{ContactReady: true}, true, true},
		{model.MyCustomerHandoff{Converted: true, Status: "contacted", Assigned: true}, false, true},
		// 仅经内容可见（同事的分享、直接打开）的客户：资料再齐全也不能转。
		{model.MyCustomerHandoff{ContactReady: true}, false, false},
	} {
		out, err := presentMyCustomerHandoff(context.Background(), customerHandoffFixture{tc.state}, scope, detail, tc.reachable)
		if err != nil || out.CanConvertLead != tc.can || out.Handoff.Converted != tc.state.Converted {
			t.Fatalf("contact gating failed: %+v %v", out, err)
		}
		if !tc.reachable && out.ConversionReason == "" {
			t.Fatal("content-only visibility must explain why conversion is unavailable")
		}
		if !tc.can && tc.reachable && !tc.state.Converted && out.ConversionReason == "" {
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
		out, err := presentMyCustomerHandoff(context.Background(), customerHandoffFixture{model.MyCustomerHandoff{ContactReady: tc.ready}}, tracking.Scope{Actor: 7}, detail, true)
		if err != nil || out.CanConvertLead != tc.can {
			t.Fatalf("identity=%q ready=%v out=%+v err=%v", tc.identity, tc.ready, out, err)
		}
		if !tc.can && out.ConversionReason == "" {
			t.Fatal("missing conversion guidance")
		}
	}
}
