package tracking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func TestProjectCollectionDiscoveryShowsOnlyCurrentPublicSnapshots(t *testing.T) {
	svc, viewer := fixture(t)
	checkProjectCollectionDiscoveryPublicSnapshots(t, svc, viewer)
}

func TestProjectCollectionDiscoveryWithMySQL(t *testing.T) {
	dsn := os.Getenv("JDLG_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set JDLG_TEST_MYSQL_DSN to a disposable loopback MySQL database")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil || config.Net != "tcp" || config.DBName == "" {
		t.Fatal("MySQL fixture requires a local TCP DSN and explicit schema")
	}
	host, _, err := net.SplitHostPort(config.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("MySQL fixture only supports a loopback address")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("could not open MySQL fixture")
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close discovery fixture: %v", closeErr)
		}
	})
	svc, scope := fixture(t)
	scope.Tenant = fmt.Sprintf("collection-discovery-test-%d", time.Now().UnixNano())
	svc.Config.Tenant = scope.Tenant
	svc.Store = NewSQLStore(db, 1, 1)
	fixtureID := time.Now().UnixNano()
	cleanupExec := func(query string, args ...any) {
		t.Helper()
		t.Cleanup(func() {
			if _, cleanupErr := db.Exec(query, args...); cleanupErr != nil {
				t.Errorf("cleanup discovery fixture: %v", cleanupErr)
			}
		})
	}
	insertUser := func(role string) int64 {
		t.Helper()
		result, insertErr := db.Exec(`INSERT INTO users(username,user_type,status,merge_status) VALUES(?,?,?,?)`,
			fmt.Sprintf("discovery-%s-%d", role, fixtureID), "miniprogram", "active", "normal")
		if insertErr != nil {
			t.Fatal(insertErr)
		}
		id, insertErr := result.LastInsertId()
		if insertErr != nil {
			t.Fatal(insertErr)
		}
		cleanupExec(`DELETE FROM users WHERE id=?`, id)
		return id
	}
	viewerID, peerID, outsiderID := insertUser("viewer"), insertUser("peer"), insertUser("outsider")
	scope.Actor = viewerID
	if _, err := db.Exec(`INSERT INTO user_profiles(user_id,nickname) VALUES(?,?),(?,?),(?,?)`, viewerID, "查看者", peerID, "组织同事", outsiderID, "外部成员"); err != nil {
		t.Fatal(err)
	}
	cleanupExec(`DELETE FROM user_profiles WHERE user_id IN (?,?,?)`, viewerID, peerID, outsiderID)
	result, err := db.Exec(`INSERT INTO workbench_organizations(name,enabled,starts_at_ms,expires_at_ms) VALUES(?,TRUE,?,?)`,
		fmt.Sprintf("discovery-org-%d", fixtureID), svc.Now().Add(-time.Hour).UnixMilli(), svc.Now().Add(time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	organizationID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	cleanupExec(`DELETE FROM workbench_organizations WHERE id=?`, organizationID)
	if _, err = db.Exec(`INSERT INTO workbench_organization_members(organization_id,user_id,enabled) VALUES(?,?,TRUE),(?,?,TRUE)`,
		organizationID, viewerID, organizationID, peerID); err != nil {
		t.Fatal(err)
	}
	cleanupExec(`DELETE FROM workbench_organization_members WHERE organization_id=?`, organizationID)
	result, err = db.Exec(`INSERT INTO workbench_organizations(name,enabled,starts_at_ms,expires_at_ms) VALUES(?,TRUE,?,?)`,
		fmt.Sprintf("discovery-outsider-org-%d", fixtureID), svc.Now().Add(-time.Hour).UnixMilli(), svc.Now().Add(time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	outsiderOrganizationID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	cleanupExec(`DELETE FROM workbench_organizations WHERE id=?`, outsiderOrganizationID)
	if _, err = db.Exec(`INSERT INTO workbench_organization_members(organization_id,user_id,enabled) VALUES(?,?,TRUE)`, outsiderOrganizationID, outsiderID); err != nil {
		t.Fatal(err)
	}
	cleanupExec(`DELETE FROM workbench_organization_members WHERE organization_id=?`, outsiderOrganizationID)
	for _, query := range []string{"DELETE FROM tracking_tenant_lock WHERE tenant_id=?", "DELETE FROM tracking_records WHERE tenant_id=?"} {
		cleanupExec(query, scope.Tenant)
	}
	checkProjectCollectionDiscoveryPublicSnapshots(t, svc, scope, peerID, outsiderID, organizationID)
	checkProjectCollectionDiscoveryTiedCursor(t, svc, scope, peerID)
}

func checkProjectCollectionDiscoveryTiedCursor(t *testing.T, svc *Service, viewer Scope, peerID int64) {
	t.Helper()
	ctx := context.Background()
	owner := "owner-b"
	at := svc.Now().UTC().Truncate(time.Second).Add(789123 * time.Microsecond)
	ids := []string{"Z-case-id", "a-case-id"}
	if err := svc.Store.Transaction(ctx, svc.Config.Tenant, func(r Repository) error {
		for _, id := range ids {
			master := map[string]any{
				"collection_id": id, "owner_id": owner, "version": 1,
				"status": "published", "creator_actor": peerID,
			}
			version := map[string]any{
				"collection_id": id, "owner_id": owner, "version": 1,
				"status": "published", "title": id, "description": "",
				"published_at": at.Format(time.RFC3339Nano), "items": []any{},
			}
			if err := r.Put(record(projectCollectionKind, id, owner, at, master)); err != nil {
				return err
			}
			if err := r.Put(Record{
				Kind: projectCollectionVersionKind, ID: projectCollectionVersionKey(id, 1),
				Owner: owner, Content: id, At: at, Payload: marshal(version),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	cursor := ""
	for index, want := range []string{"a-case-id", "Z-case-id"} {
		page, err := svc.DiscoverProjectCollections(ctx, viewer, cursor, 1, peerID)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != want || page.NextCursor == "" {
			t.Fatalf("tied page %d: got %#v, %v, want %s", index, page, err, want)
		}
		query, decodeErr := nativeReferenceQuery(Scope{}, page.NextCursor, 1)
		if decodeErr != nil || !query.BeforeAt.Equal(at) || query.BeforeID != projectCollectionVersionKey(want, 1) {
			t.Fatalf("tied page %d cursor: %+v, %v", index, query, decodeErr)
		}
		cursor = page.NextCursor
	}
	page, err := svc.DiscoverProjectCollections(ctx, viewer, cursor, 1, peerID)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID == ids[0] || page.Items[0].ID == ids[1] {
		t.Fatalf("tied cursor did not advance into older page: %#v, %v", page, err)
	}
}

func checkProjectCollectionDiscoveryPublicSnapshots(t *testing.T, svc *Service, viewer Scope, peerActors ...int64) {
	t.Helper()
	ctx := context.Background()
	base := svc.Now()
	now := base
	svc.Now = func() time.Time { return now }
	peer := viewer
	peer.Actor++
	if len(peerActors) > 0 {
		peer.Actor = peerActors[0]
	}
	outsider := viewer
	outsider.Actor += 2
	if len(peerActors) > 1 {
		outsider.Actor = peerActors[1]
	}
	organizationID := int64(9)
	if len(peerActors) > 2 {
		organizationID = peerActors[2]
	}
	svc.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == viewer.Actor {
			return organizationID, nil
		}
		return 0, nil
	}
	svc.ResolveCollectionDiscoveryMembers = func(_ context.Context, actor, memberID, afterID int64, limit int) ([]ProjectCollectionDiscoveryMember, error) {
		if actor != viewer.Actor || limit <= 0 {
			return []ProjectCollectionDiscoveryMember{}, nil
		}
		member := ProjectCollectionDiscoveryMember{MemberID: fmt.Sprint(peer.Actor), DisplayName: "组织同事"}
		if memberID > 0 {
			if memberID == peer.Actor {
				return []ProjectCollectionDiscoveryMember{member}, nil
			}
			return []ProjectCollectionDiscoveryMember{}, nil
		}
		if afterID < peer.Actor {
			return []ProjectCollectionDiscoveryMember{member}, nil
		}
		return []ProjectCollectionDiscoveryMember{}, nil
	}
	foreignOwner := peer
	foreignOwner.Owners = []string{"owner-b"}
	localSource := publishNativeReferenceContent(t, svc, viewer, "作品甲", "discover-local-source")
	foreignSource := publishNativeReferenceContent(t, svc, foreignOwner, "作品乙", "discover-foreign-source")
	outsiderSource := publishNativeReferenceContent(t, svc, outsider, "外部组织作品", "discover-outsider-source")
	withoutCover := publishNativeReferenceContent(t, svc, viewer, "无图作品", "discover-no-cover")
	attachCover := func(source Content, mediaID string) Content {
		t.Helper()
		source.Cover = &Asset{ID: mediaID, Kind: "image", MIME: "image/jpeg"}
		if err := svc.Store.Transaction(ctx, svc.Config.Tenant, func(r Repository) error {
			for _, row := range []Record{
				record("content", source.ID, source.Owner, base, source),
				record("version", contentKey(source.ID, source.Version), source.Owner, base, source),
			} {
				if err := r.Put(row); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return source
	}
	localSource = attachCover(localSource, "discover-local-cover-00000000001")
	foreignSource = attachCover(foreignSource, "discover-foreign-cover-0000001")

	draft := func(who Scope, source Content, key, title string, manualCover bool) ProjectCollection {
		t.Helper()
		in := collectionInput(who.Owners[0], key, source)
		in.Title = title
		if manualCover {
			coverIndex := 0
			in.CoverItemIndex = &coverIndex
		}
		result, err := svc.SaveProjectCollection(ctx, who, "", in)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	publish := func(who Scope, id, key string, revision int) PublishedProjectCollection {
		t.Helper()
		preview, err := svc.PreviewProjectCollection(ctx, who, id, revision)
		if err != nil {
			t.Fatal(err)
		}
		result, err := svc.PublishProjectCollection(ctx, who, id, revision, preview.PreviewToken, key)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	oldDraft := draft(peer, localSource, "discover-create-old", "公开合集旧版", true)
	old := publish(peer, oldDraft.ID, "discover-publish-old", oldDraft.Revision)
	now = base.Add(time.Minute)
	firstDraft := draft(foreignOwner, foreignSource, "discover-create-first", "公开合集乙", true)
	first := publish(foreignOwner, firstDraft.ID, "discover-publish-first", firstDraft.Revision)
	secondDraft := draft(peer, localSource, "discover-create-second", "公开合集甲", false)
	second := publish(peer, secondDraft.ID, "discover-publish-second", secondDraft.Revision)
	outsiderDraft := draft(outsider, outsiderSource, "discover-create-outsider", "其他组织合集", false)
	publish(outsider, outsiderDraft.ID, "discover-publish-outsider", outsiderDraft.Revision)

	now = base.Add(2 * time.Minute)
	edit := collectionInput(peer.Owners[0], "", localSource)
	edit.Items = append([]ProjectCollectionItemInput{{ContentID: withoutCover.ID, ContentVersion: withoutCover.Version}}, edit.Items...)
	coverIndex := 0
	edit.CoverItemIndex = &coverIndex
	edit.Title, edit.ExpectedRevision = "公开合集新版", old.Revision
	newDraft, err := svc.SaveProjectCollection(ctx, peer, old.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	latest := publish(peer, old.ID, "discover-publish-latest", newDraft.Revision)
	now = base.Add(3 * time.Minute)
	edit.Title, edit.Description, edit.ExpectedRevision = "未公开修改", "未公开简介", latest.Revision
	if _, err = svc.SaveProjectCollection(ctx, peer, latest.ID, edit); err != nil {
		t.Fatal(err)
	}
	draft(peer, localSource, "discover-draft-only", "尚未发布", true)
	ownDraft := draft(viewer, localSource, "discover-create-own", "自己的合集", true)
	publish(viewer, ownDraft.ID, "discover-publish-own", ownDraft.Revision)
	withdrawDraft := draft(peer, localSource, "discover-create-revoked", "已经撤回", true)
	withdraw := publish(peer, withdrawDraft.ID, "discover-publish-revoked", withdrawDraft.Revision)
	if _, err = svc.RevokeProjectCollection(ctx, peer, withdraw.ID, withdraw.Revision, "验收", "discover-revoke-test"); err != nil {
		t.Fatal(err)
	}
	deletedDraft := draft(peer, localSource, "discover-create-deleted", "已经删除", true)
	deleted := publish(peer, deletedDraft.ID, "discover-publish-deleted", deletedDraft.Revision)
	if _, err = svc.DeleteProjectCollection(ctx, peer, deleted.ID, deleted.Revision); err != nil {
		t.Fatal(err)
	}

	wantCoverSources := map[string]Content{
		latest.ID: localSource,
		first.ID:  foreignSource,
		second.ID: localSource,
	}
	wantIDs := map[string]bool{latest.ID: true, first.ID: true, second.ID: true}
	cursor := ""
	for index := 0; index < 3; index++ {
		page, pageErr := svc.DiscoverProjectCollections(ctx, viewer, cursor, 1)
		if pageErr != nil || len(page.Items) != 1 || !wantIDs[page.Items[0].ID] ||
			(page.NextCursor != "") != (index < 2) {
			t.Fatalf("page %d: got %#v, %v, remaining IDs=%v", index, page, pageErr, wantIDs)
		}
		item := page.Items[0]
		delete(wantIDs, item.ID)
		coverPosition := 0
		if item.ID == latest.ID {
			coverPosition = 1
		}
		if item.ItemCount != coverPosition+1 || item.PublishedAt.IsZero() || item.CuratorID != peer.Actor || item.AuthorID != fmt.Sprint(peer.Actor) || item.AuthorName != "组织同事" || page.Scope != "organization" || page.OrganizationID != fmt.Sprint(organizationID) {
			t.Fatalf("non-public or missing count/date: %+v", item)
		}
		coverSource := wantCoverSources[item.ID]
		if item.Cover == nil || coverSource.Cover == nil ||
			item.Cover.URL != projectCollectionCoverPath(item.ID, item.Version, coverPosition, coverSource.Cover.ID) {
			t.Fatalf("missing bounded discovery cover: %+v", item)
		}
		if index == 0 && (item.ID != latest.ID || item.Version != latest.Version || item.Title != latest.Title || item.Description != latest.Description) {
			t.Fatalf("snapshot was replaced with unsaved or outdated fields: %+v", item)
		}
		encoded := string(marshal(page))
		for _, forbidden := range []string{"owner_id", "creator_actor", "collaborators", "content_id", "未公开", localSource.ID, foreignSource.ID} {
			if strings.Contains(encoded, forbidden) {
				t.Fatalf("discovery response exposes %q: %s", forbidden, encoded)
			}
		}
		cursor = page.NextCursor
	}
	filtered, err := svc.DiscoverProjectCollections(ctx, viewer, "", 10, peer.Actor)
	if err != nil || len(filtered.Items) != 3 || filtered.SelectedMember == nil || filtered.SelectedMember.MemberID != fmt.Sprint(peer.Actor) {
		t.Fatalf("member filter: %#v, %v", filtered, err)
	}
	filtered, err = svc.DiscoverProjectCollections(ctx, viewer, "", 10, peer.Actor+99)
	if err != nil || len(filtered.Items) != 0 || filtered.SelectedMember != nil || filtered.OrganizationID != fmt.Sprint(organizationID) {
		t.Fatalf("foreign member filter: %#v, %v", filtered, err)
	}
	members, err := svc.ProjectCollectionDiscoveryMembers(ctx, viewer, "", 20)
	if err != nil || len(members.Items) != 1 || members.Items[0].MemberID != fmt.Sprint(peer.Actor) || members.Items[0].DisplayName != "组织同事" || members.OrganizationID != fmt.Sprint(organizationID) {
		t.Fatalf("members: %#v, %v", members, err)
	}
	emptyMembers, err := svc.ProjectCollectionDiscoveryMembers(ctx, viewer, fmt.Sprint(peer.Actor), 20)
	if err != nil || len(emptyMembers.Items) != 0 || emptyMembers.OrganizationID != fmt.Sprint(organizationID) {
		t.Fatalf("empty members page: %#v, %v", emptyMembers, err)
	}
}

func TestProjectCollectionDiscoveryMemoryRequiresOrganizationResolver(t *testing.T) {
	svc, scope := fixture(t)
	page, err := svc.DiscoverProjectCollections(context.Background(), scope, "", 10)
	var response *Error
	if !errors.As(err, &response) || response.Status != 403 || len(page.Items) != 0 || page.Scope != "organization" || page.OrganizationID != "" {
		t.Fatalf("page=%#v err=%v", page, err)
	}
}

func TestProjectCollectionDiscoveryLabelsEmptyPagesWithCurrentOrganization(t *testing.T) {
	svc, scope := fixture(t)
	organizationID := int64(9)
	svc.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return organizationID, nil }
	svc.ResolveCollectionDiscoveryMembers = func(context.Context, int64, int64, int64, int) ([]ProjectCollectionDiscoveryMember, error) {
		return []ProjectCollectionDiscoveryMember{}, nil
	}
	check := func(want string) {
		t.Helper()
		collections, err := svc.DiscoverProjectCollections(context.Background(), scope, "", 10)
		if err != nil || len(collections.Items) != 0 || collections.OrganizationID != want {
			t.Fatalf("collections=%#v err=%v", collections, err)
		}
		members, err := svc.ProjectCollectionDiscoveryMembers(context.Background(), scope, "", 10)
		if err != nil || len(members.Items) != 0 || members.OrganizationID != want {
			t.Fatalf("members=%#v err=%v", members, err)
		}
	}
	check("9")
	organizationID = 10
	check("10")
}

func TestProjectCollectionDiscoveryKeepsValidMemberFilterWithoutCollections(t *testing.T) {
	svc, scope := fixture(t)
	svc.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 9, nil }
	svc.ResolveCollectionDiscoveryMembers = func(_ context.Context, _ int64, memberID, _ int64, _ int) ([]ProjectCollectionDiscoveryMember, error) {
		if memberID == 42 {
			return []ProjectCollectionDiscoveryMember{{MemberID: "42", DisplayName: "新同事"}}, nil
		}
		return []ProjectCollectionDiscoveryMember{}, nil
	}
	page, err := svc.DiscoverProjectCollections(context.Background(), scope, "", 10, 42)
	if err != nil || len(page.Items) != 0 || page.SelectedMember == nil || page.SelectedMember.MemberID != "42" || page.OrganizationID != "9" {
		t.Fatalf("page=%#v err=%v", page, err)
	}
}

func TestProjectCollectionDiscoveryMemberNameIsSafe(t *testing.T) {
	if got := safeDiscoveryMemberName("  花园设计  ", 8); got != "花园设计" {
		t.Fatal(got)
	}
	for _, unsafe := range []string{"", "13800138000", strings.Repeat("长", 41)} {
		if got := safeDiscoveryMemberName(unsafe, 8); got != "成员 #8" {
			t.Fatalf("name %q became %q", unsafe, got)
		}
	}
}

func TestProjectCollectionDiscoveryRequiresAuthorizedWorkbenchScope(t *testing.T) {
	svc, scope := fixture(t)
	ctx := context.Background()
	checkStatus := func(scope Scope, cursor string, want int) {
		t.Helper()
		_, err := svc.DiscoverProjectCollections(ctx, scope, cursor, 10)
		var response *Error
		if !errors.As(err, &response) || response.Status != want {
			t.Fatalf("error=%v want status=%d", err, want)
		}
	}
	anonymous := scope
	anonymous.Actor = 0
	checkStatus(anonymous, "", 403)
	wrongTenant := scope
	wrongTenant.Tenant = "org-b"
	checkStatus(wrongTenant, "", 403)
	denied := scope
	denied.Manage = false
	checkStatus(denied, "", 403)
	checkStatus(scope, "invalid-cursor", 400)
}
