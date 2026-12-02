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
	defer db.Close()
	svc, scope := fixture(t)
	scope.Tenant = fmt.Sprintf("collection-discovery-test-%d", time.Now().UnixNano())
	svc.Config.Tenant = scope.Tenant
	svc.Store = NewSQLStore(db, 1, 1)
	for _, query := range []string{"DELETE FROM tracking_tenant_lock WHERE tenant_id=?", "DELETE FROM tracking_records WHERE tenant_id=?"} {
		defer func(query string) {
			if _, err := db.Exec(query, scope.Tenant); err != nil {
				t.Errorf("remove discovery fixture: %v", err)
			}
		}(query)
	}
	checkProjectCollectionDiscoveryPublicSnapshots(t, svc, scope)
}

func checkProjectCollectionDiscoveryPublicSnapshots(t *testing.T, svc *Service, viewer Scope) {
	t.Helper()
	ctx := context.Background()
	base := svc.Now()
	now := base
	svc.Now = func() time.Time { return now }
	peer := viewer
	peer.Actor++
	foreignOwner := peer
	foreignOwner.Owners = []string{"owner-b"}
	localSource := publishNativeReferenceContent(t, svc, viewer, "作品甲", "discover-local-source")
	foreignSource := publishNativeReferenceContent(t, svc, foreignOwner, "作品乙", "discover-foreign-source")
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
		if item.ItemCount != coverPosition+1 || item.PublishedAt.IsZero() {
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
