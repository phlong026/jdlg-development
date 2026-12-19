package route

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"io"
	"reflect"
	"service/model"
	"service/tracking"
	"sort"
	"strings"
	"testing"
	"time"
)

type designerScopeCertification struct{ kind, status, identity string }
type designerScopeGrant struct {
	owner                 string
	enabled, manage, view bool
}
type designerScopeAccount struct {
	userType, status string
	certifications   []designerScopeCertification
	grants           []designerScopeGrant
	licensed         bool
}
type designerScopeConnector struct {
	accounts map[int64]designerScopeAccount
	queries  int
	shares   map[int64][]string
}
type designerScopeConn struct{ state *designerScopeConnector }

func (s *designerScopeConnector) Connect(context.Context) (driver.Conn, error) {
	return designerScopeConn{s}, nil
}
func (*designerScopeConnector) Driver() driver.Driver         { return materialScopeDriver{} }
func (designerScopeConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (designerScopeConn) Close() error                        { return nil }
func (designerScopeConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func workbenchAuthorizationFixtureRows(kind, status string, licensed bool) driver.Rows {
	values := []driver.Value{kind, status, "normal", nil, nil, nil, nil, nil, nil, nil, int64(0)}
	if licensed {
		values = []driver.Value{kind, status, "normal", int64(1), true, "授权机构", true, time.Now().Add(-time.Hour).UnixMilli(), time.Now().Add(time.Hour).UnixMilli(), false, int64(0)}
	}
	return &profileGateAuthRows{columns: []string{"user_type", "status", "merge_status", "organization_id", "member_enabled", "name", "organization_enabled", "starts_at_ms", "expires_at_ms", "unlimited_seats", "purchased_seats"}, values: [][]driver.Value{values}}
}
func (c designerScopeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.queries++
	query = strings.Join(strings.Fields(query), " ")
	actor := args[0].Value.(int64)
	account := c.state.accounts[actor]
	if strings.Contains(query, "workbench_organization_members") && !strings.Contains(query, "tracking_access") {
		if len(args) != 1 || strings.Contains(query, "certification_applications") {
			return nil, errors.New("license must bind current user and have no certification fallback")
		}
		return workbenchAuthorizationFixtureRows(account.userType, account.status, account.licensed), nil
	}
	for _, predicate := range []string{"t.user_id=?", "t.tenant_id=?", "t.enabled=TRUE", "u.user_type='miniprogram'", "COALESCE(u.status,'active')='active'", "UNION"} {
		if !strings.Contains(query, predicate) {
			return nil, fmt.Errorf("missing owner predicate: %s", predicate)
		}
	}
	if strings.Contains(query, "certification_applications") || strings.Contains(query, "can_withdraw") || strings.Contains(query, "user_profiles") {
		return nil, errors.New("identity must not control data ownership")
	}
	viewOnly := strings.Contains(query, "t.can_view=TRUE")
	tenant := args[1].Value.(string)
	if viewOnly {
		for _, predicate := range []string{"r.tenant_id=?", "r.kind='share'", "r.visitor_key=?", "r.visitor_key=''", "'$.sharer_id'", "NOT EXISTS", "denied.user_id=u.id", "denied.tenant_id=?", "denied.owner_id=candidate.owner_id", "denied.enabled=FALSE OR denied.can_view=FALSE"} {
			if !strings.Contains(query, predicate) {
				return nil, fmt.Errorf("missing self-share boundary: %s", predicate)
			}
		}
		if len(args) != 11 || args[2].Value != args[0].Value || args[6].Value != args[0].Value || args[7].Value != int64(1) || args[8].Value != actor || args[9].Value != "1" || args[3].Value != args[1].Value || args[10].Value != args[1].Value || args[4].Value != fmt.Sprintf("u:%d", actor) || args[5].Value != args[4].Value {
			return nil, errors.New("incorrect actor/tenant binding")
		}
	} else if len(args) != 4 || args[2].Value != args[0].Value || args[3].Value != args[1].Value {
		return nil, errors.New("personal owner must match current user")
	}
	rows := &materialScopeRows{}
	if account.userType != "miniprogram" || account.status != "active" {
		return rows, nil
	}
	if viewOnly {
		// Mirrors the UNION: explicit view grants first, then the personal owner
		// and the actor's share owners unless explicitly denied.
		scoped := &myScopeOwnerRows{}
		for _, grant := range account.grants {
			if tenant == "tenant-a" && grant.enabled && grant.view {
				scoped.values = append(scoped.values, myScopeOwner{grant.owner, false})
			}
		}
		for _, owner := range append([]string{fmt.Sprintf("designer-%d", actor)}, c.state.shares[actor]...) {
			if !designerScopeDenied(account.grants, owner, true) {
				scoped.values = append(scoped.values, myScopeOwner{owner, true})
			}
		}
		return scoped, nil
	}
	for _, grant := range account.grants {
		if tenant == "tenant-a" && grant.enabled && grant.manage {
			rows.values = append(rows.values, grant.owner)
		}
	}
	if !designerScopeDenied(account.grants, fmt.Sprintf("designer-%d", actor), false) {
		rows.values = append(rows.values, fmt.Sprintf("designer-%d", actor))
	}
	return rows, nil
}

func designerScopeDenied(grants []designerScopeGrant, owner string, viewOnly bool) bool {
	for _, grant := range grants {
		if grant.owner == owner && (!grant.enabled || viewOnly && !grant.view || !viewOnly && !grant.manage) {
			return true
		}
	}
	return false
}

// myScopeOwnerRows answers the designer scope query: owner_id plus a borrowed
// flag telling an owner found through the actor's share records from a grant.
type myScopeOwner struct {
	owner    string
	borrowed bool
}
type myScopeOwnerRows struct {
	values []myScopeOwner
	index  int
}

func (r *myScopeOwnerRows) Columns() []string {
	return []string{"owner_id", "borrowed", "moved", "since_ms"}
}
func (r *myScopeOwnerRows) Close() error { return nil }
func (r *myScopeOwnerRows) Next(dest []driver.Value) error {
	if r.index >= len(r.values) {
		return io.EOF
	}
	dest[0], dest[1], dest[2], dest[3] = r.values[r.index].owner, r.values[r.index].borrowed, false, time.Now().Add(-24*time.Hour).UnixMilli()
	r.index++
	return nil
}
func designerScopeDB(t *testing.T, accounts map[int64]designerScopeAccount) (*sql.DB, *designerScopeConnector) {
	t.Helper()
	state := &designerScopeConnector{accounts: accounts}
	db := sql.OpenDB(state)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db, state
}
func TestWorkbenchInstitutionMaterialScopeAuthorityMatrix(t *testing.T) {
	approved := []designerScopeCertification{{"designer", "approved", "设计师"}}
	cases := []struct {
		name    string
		account designerScopeAccount
		owners  []string
	}{
		{"old certified without license", designerScopeAccount{userType: "miniprogram", status: "active", certifications: approved}, nil},
		{"old explicit grant without license", designerScopeAccount{userType: "miniprogram", status: "active", grants: []designerScopeGrant{{"company", true, true, true}}}, nil},
		{"ordinary licensed WeChat user", designerScopeAccount{userType: "miniprogram", status: "active", licensed: true}, []string{"designer-41"}},
		{"certified licensed user", designerScopeAccount{userType: "miniprogram", status: "active", certifications: approved, licensed: true}, []string{"designer-41"}},
		{"licensed explicit owner", designerScopeAccount{userType: "miniprogram", status: "active", licensed: true, grants: []designerScopeGrant{{"company", true, true, false}}}, []string{"company", "designer-41"}},
		{"disabled explicit owner", designerScopeAccount{userType: "miniprogram", status: "active", licensed: true, grants: []designerScopeGrant{{"company", false, true, true}}}, []string{"designer-41"}},
		{"view-only team owner remains excluded", designerScopeAccount{userType: "miniprogram", status: "active", licensed: true, grants: []designerScopeGrant{{"company", true, false, true}}}, []string{"designer-41"}},
		{"explicit personal denial", designerScopeAccount{userType: "miniprogram", status: "active", licensed: true, grants: []designerScopeGrant{{"designer-41", false, true, true}}}, nil},
		{"banned licensed account", designerScopeAccount{userType: "miniprogram", status: "banned", licensed: true}, nil},
		{"management account", designerScopeAccount{userType: "management", status: "active", licensed: true}, nil},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			db, _ := designerScopeDB(t, map[int64]designerScopeAccount{41: tt.account})
			scope, err := loadMiniTrackingMaterialScope(context.Background(), db, "tenant-a", 41)
			if len(tt.owners) == 0 {
				var denied *tracking.Error
				if !errors.As(err, &denied) || denied.Status != 403 {
					t.Fatalf("want403: %+v %v", scope, err)
				}
				return
			}
			sort.Strings(scope.Owners)
			if err != nil || !reflect.DeepEqual(scope.Owners, tt.owners) || !scope.Manage || scope.View || scope.CRM || scope.Delete || scope.Rules {
				t.Fatalf("scope=%+v err=%v", scope, err)
			}
		})
	}
}
func TestWorkbenchInstitutionOwnSharesBoundary(t *testing.T) {
	cases := []struct {
		name     string
		licensed bool
		grants   []designerScopeGrant
		owners   []string
	}{
		{"old certified license absent", false, nil, nil},
		{"licensed only own share owners", true, nil, []string{"company", "designer-41"}},
		{"explicit owner view denial", true, []designerScopeGrant{{"company", true, true, false}}, []string{"designer-41"}},
		{"explicit owner disabled", true, []designerScopeGrant{{"company", false, true, true}}, []string{"designer-41"}},
		{"separate explicit view", true, []designerScopeGrant{{"organization", true, false, true}}, []string{"company", "designer-41", "organization"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			db, state := designerScopeDB(t, map[int64]designerScopeAccount{41: {userType: "miniprogram", status: "active", licensed: tt.licensed, grants: tt.grants}})
			state.shares = map[int64][]string{41: {"company"}}
			scope, err := loadMiniTrackingMyScope(context.Background(), db, "tenant-a", 41)
			if tt.owners == nil {
				var denied *tracking.Error
				if !errors.As(err, &denied) || denied.Status != 403 {
					t.Fatal(scope, err)
				}
				return
			}
			sort.Strings(scope.Owners)
			if err != nil || !reflect.DeepEqual(scope.Owners, tt.owners) || !scope.View || scope.Manage || scope.CRM || scope.Delete || scope.Rules {
				t.Fatal(scope, err)
			}
		})
	}
}

func TestWorkbenchIsolationAndLicenseRevocationPreservesDeliveredProject(t *testing.T) {
	account := designerScopeAccount{userType: "miniprogram", status: "active", licensed: true}
	db, state := designerScopeDB(t, map[int64]designerScopeAccount{41: account, 42: account})
	ctx := context.Background()
	designer, err := loadMiniTrackingMaterialScope(ctx, db, "tenant-a", 41)
	if err != nil {
		t.Fatal(err)
	}
	other, err := loadMiniTrackingMaterialScope(ctx, db, "tenant-a", 42)
	if err != nil {
		t.Fatal(err)
	}
	svc := tracking.New(&governanceTestStore{records: map[string]tracking.Record{}}, tracking.Config{Tenant: "tenant-a", Enabled: true, ContentEnabled: true, Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Public: true}}})
	var notice tracking.NoticeEvent
	svc.OnNoticeEvent = func(_ context.Context, event tracking.NoticeEvent) error { notice = event; return nil }
	gin.SetMode(gin.TestMode)
	registerTrackingMaterialRoutes(gin.New().Group("/materials"), svc, &model.UserModel{DB: db}, nil)
	draft, err := svc.SaveContent(ctx, designer, "", tracking.Draft{Title: "设计师自己的内容", Body: "正文", Owner: "designer-41", Rights: "own"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SaveContent(ctx, other, draft.ID, tracking.Draft{Title: "其他设计师修改", Body: "正文", Owner: "designer-41", Rights: "own", Revision: draft.Revision}); err == nil {
		t.Fatal("another designer edited private content")
	}
	contents, err := svc.Contents(ctx, other, tracking.Filter{}, draft.ID)
	if err != nil || len(contents.Items.([]tracking.Content)) != 0 {
		t.Fatalf("another designer read private content: %+v error=%v", contents, err)
	}
	preview, err := svc.Preview(ctx, designer, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Publish(ctx, designer, draft.ID, draft.Revision, preview["preview_token"].(string), "designer-publish-1"); err != nil {
		t.Fatal(err)
	}
	ref, err := svc.CreateNativeReference(ctx, designer, tracking.NativeReferenceInput{ContentID: draft.ID, ContentVersion: 1, IdempotencyKey: "designer-reference-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.NativeReferenceTarget(ctx, other, ref.ReferenceID); err == nil {
		t.Fatal("another designer opened a private reference")
	}
	if _, err = svc.CreateNativeReference(ctx, other, tracking.NativeReferenceInput{ContentID: draft.ID, ContentVersion: 1, IdempotencyKey: "foreign-reference-1"}); err == nil {
		t.Fatal("another designer selected an unauthorized source")
	}
	project, err := svc.ProjectNoteCreateProject(ctx, designer, tracking.ProjectNoteProjectInput{Name: "个人项目", Owner: "designer-41"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ProjectNoteGetProject(ctx, other, project.ID); err == nil {
		t.Fatal("another designer read a private project")
	}
	if _, err = svc.ProjectNoteInviteMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	note, err := svc.ProjectNoteCreateNote(ctx, designer, project.ID, tracking.ProjectNoteDraft{Title: "方案", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"首版"}]}`, BodyFormat: "article_v2"})
	if err != nil {
		t.Fatal(err)
	}
	version, err := svc.ProjectNoteFreezeVersion(ctx, designer, note.ID, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share, err := svc.ProjectNoteCreateLiveShare(ctx, designer, version.ID, svc.Now().Add(time.Hour), "designer-note-share-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, share.Token, 101, "调整门厅", "", "designer-feedback-1", &version.ID); err != nil {
		t.Fatal(err)
	}
	if eligible, err := svc.ProjectNoteNoticeEligible(ctx, notice.ID, designer.Actor, designer.Owners...); err != nil || !eligible {
		t.Fatalf("current designer feedback notice denied: eligible=%v error=%v", eligible, err)
	}
	account.licensed = false
	state.accounts[41] = account
	if _, err = loadMiniTrackingMaterialScope(ctx, db, "tenant-a", 41); err == nil {
		t.Fatal("revoked institution retained creator access")
	}
	// Institution expiry/revocation changes creator entry, not previously delivered
	// customer access. Their own share token, membership and author account still apply.
	if allowed, err := svc.IsContentOperator(ctx, 41, "designer-41"); err != nil || !allowed {
		t.Fatalf("ownership was mistaken for license: %v %v", allowed, err)
	}
	if _, err = svc.ProjectNoteReadShare(ctx, share.Token, 101); err != nil {
		t.Fatal("customer lost delivered project", err)
	}
	if _, err = svc.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, share.Token, 101, "调整庭院", "", "license-revoked-feedback", &version.ID); err != nil {
		t.Fatal("customer feedback lost delivery rights", err)
	}
	account.status = "banned"
	state.accounts[41] = account
	if _, err = svc.ProjectNoteReadShare(ctx, share.Token, 101); err == nil {
		t.Fatal("existing author account ban check was bypassed")
	}
}

func TestWorkbenchOwnSharesBoundaryKeepsContentOwnersSeparate(t *testing.T) {
	cases := []struct {
		name    string
		grants  []designerScopeGrant
		content []string
	}{
		// 分享过机构内容只放开「经我分享」的那部分，机构内容不算我的内容。
		{"licensed only own share owners", nil, []string{"designer-41"}},
		// 显式查看授权放开整个归属的客户访问，与管理端同一含义。
		{"licensed explicit owner", []designerScopeGrant{{"company", true, false, true}}, []string{"company", "designer-41"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			db, state := designerScopeDB(t, map[int64]designerScopeAccount{41: {userType: "miniprogram", status: "active", licensed: true, grants: tt.grants}})
			state.shares = map[int64][]string{41: {"company"}}
			scope, err := loadMiniTrackingMyScope(context.Background(), db, "tenant-a", 41)
			sort.Strings(scope.Owners)
			sort.Strings(scope.ContentOwners)
			if err != nil || !reflect.DeepEqual(scope.Owners, []string{"company", "designer-41"}) || !reflect.DeepEqual(scope.ContentOwners, tt.content) {
				t.Fatalf("owners=%v content=%v err=%v, want content owners %v", scope.Owners, scope.ContentOwners, err, tt.content)
			}
		})
	}
}
