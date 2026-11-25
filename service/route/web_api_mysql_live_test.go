package route

import (
	"context"
	"testing"
	"time"

	"service/tracking"
)

func TestWebAPIProjectAndCollectionMySQL(t *testing.T) {
	db := openPhase3MySQLLiveDB(t)
	defer db.Close()
	applyPhase3MySQLMigrations(t, db)
	cleanPhase3MySQLTenant(t, db)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := tracking.Scope{Tenant: phase3MySQLLiveTenant, Actor: 202, Owners: []string{"owner-phase3"}, View: true, Manage: true}
	owner := scope.Owners[0]
	svc := tracking.New(tracking.NewSQLStore(db, 4, 8), tracking.Config{
		Enabled: true, ContentEnabled: true, Tenant: scope.Tenant, DefaultOwner: owner,
		ConsentVersion: "v1", RawDays: 90,
		Routes: map[string]tracking.Route{"pages/contentreader/contentreader": {Title: "内容阅读", Public: true}},
	})
	svc.IsContentOperator = func(_ context.Context, actor int64, selectedOwner string) (bool, error) {
		return actor == scope.Actor && selectedOwner == owner, nil
	}

	project, err := svc.ProjectNoteCreateProject(ctx, scope, tracking.ProjectNoteProjectInput{Name: "MYSQL_甲地", Owner: owner, OperationID: "mysql-web-api-project"})
	if err != nil {
		t.Fatal(err)
	}
	page, err := svc.ProjectNoteListProjectsQuery(ctx, scope, tracking.ProjectNoteProjectQuery{Search: "mysql_甲地", Status: "initial", Limit: 1})
	if err != nil || page.TotalCount != 1 || len(page.Items) != 1 || page.Items[0].ID != project.ID {
		t.Fatalf("filtered project page: %+v, %v", page, err)
	}

	draft, err := svc.SaveContent(ctx, scope, "", tracking.Draft{Title: "来源", Owner: owner, Rights: "own", Body: "测试正文", BodyFormat: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), "mysql-web-api-content")
	if err != nil {
		t.Fatal(err)
	}
	content := result["content"].(tracking.Content)
	collection, err := svc.SaveProjectCollection(ctx, scope, "", tracking.ProjectCollectionDraft{
		Title: "合集", Owner: owner, IdempotencyKey: "mysql-web-api-collection",
		Items: []tracking.ProjectCollectionItemInput{{ContentID: content.ID, ContentVersion: content.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	current, err := svc.ProjectCollection(ctx, scope, collection.ID)
	if err != nil || len(current.Items) != 1 || !current.Items[0].Available || current.Items[0].Title != draft.Title {
		t.Fatalf("collection metadata: %+v, %v", current, err)
	}
}
