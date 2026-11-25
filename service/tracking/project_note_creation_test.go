package tracking

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
)

func requireCreationStatus(t *testing.T, err error, status int) {
	t.Helper()
	var target *Error
	if !errors.As(err, &target) || target.Status != status {
		t.Fatalf("error = %v, want status %d", err, status)
	}
}

func creationCount(t *testing.T, s *Service, kind string) int {
	t.Helper()
	count := 0
	if err := s.readTransaction(context.Background(), func(r Repository) error {
		rows, err := r.List(kind)
		count = len(rows)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestProjectCreationLostResponseReplaysOriginalReceipt(t *testing.T) {
	ctx := context.Background()
	s, scope, _ := projectNoteFixture(t)
	input := ProjectNoteProjectInput{OperationID: "project-create-0001", Name: "张宅", Owner: "owner-a", Location: "南昌"}
	first, err := s.ProjectNoteCreateProject(ctx, scope, input)
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 3; attempt++ {
		replayed, err := s.ProjectNoteCreateProject(ctx, scope, input)
		if err != nil || !reflect.DeepEqual(first, replayed) {
			t.Fatalf("retry %d = %#v, %v; first = %#v", attempt, replayed, err, first)
		}
	}
	if got := creationCount(t, s, projectNoteProjectKind); got != 1 {
		t.Fatalf("lost-response retries created %d projects", got)
	}
	changed := "后续修改"
	updated, err := s.ProjectNoteUpdateProject(ctx, scope, first.ID, ProjectNoteProjectUpdate{ExpectedRevision: first.Revision, Name: &changed})
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := s.ProjectNoteCreateProject(ctx, scope, input)
	if err != nil || !reflect.DeepEqual(first, replayed) {
		t.Fatalf("retry did not return original committed result: %#v %v", replayed, err)
	}
	current, err := s.ProjectNoteGetProject(ctx, scope, first.ID)
	if err != nil || current.Name != changed || current.Revision != updated.Revision {
		t.Fatalf("retry changed later project edits: %#v %v", current, err)
	}
	input.Name = "另一项目"
	_, err = s.ProjectNoteCreateProject(ctx, scope, input)
	requireCreationStatus(t, err, 409)
}

func TestNoteCreationLostResponseReplaysOriginalReceipt(t *testing.T) {
	ctx := context.Background()
	s, scope, _ := projectNoteFixture(t)
	project, err := s.ProjectNoteCreateProject(ctx, scope, ProjectNoteProjectInput{Name: "张宅", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	draft := ProjectNoteDraft{OperationID: "note-create-0001", Title: "首版", Body: "第一次保存", BodyFormat: "plain"}
	first, err := s.ProjectNoteCreateNote(ctx, scope, project.ID, draft)
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 3; attempt++ {
		replayed, err := s.ProjectNoteCreateNote(ctx, scope, project.ID, draft)
		if err != nil || !reflect.DeepEqual(first, replayed) {
			t.Fatalf("retry %d = %#v, %v; first = %#v", attempt, replayed, err, first)
		}
	}
	if got := creationCount(t, s, projectNoteKind); got != 1 {
		t.Fatalf("lost-response retries created %d notes", got)
	}
	changed := draft
	changed.Body = "继续编辑的正文"
	updated, err := s.ProjectNoteSaveNote(ctx, scope, first.ID, changed, first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	// operation_id belongs to creation only: an update replay must still obey
	// its revision precondition rather than masquerade as an idempotent update.
	_, err = s.ProjectNoteSaveNote(ctx, scope, first.ID, changed, first.Revision)
	requireCreationStatus(t, err, 409)
	replayed, err := s.ProjectNoteCreateNote(ctx, scope, project.ID, draft)
	if err != nil || !reflect.DeepEqual(first, replayed) {
		t.Fatalf("retry did not return original committed result: %#v %v", replayed, err)
	}
	detail, err := s.ProjectNoteGetProjectDetail(ctx, scope, project.ID)
	if err != nil || len(detail.Notes) != 1 || detail.Notes[0].Body != updated.Body || detail.Notes[0].Revision != updated.Revision {
		t.Fatalf("retry changed later note edits: %#v %v", detail.Notes, err)
	}
	draft.Body = "用相同标识创建另一份内容"
	_, err = s.ProjectNoteCreateNote(ctx, scope, project.ID, draft)
	requireCreationStatus(t, err, 409)
}

func TestProjectCreationReceiptRemainsCreatorOwnerAndTenantScoped(t *testing.T) {
	ctx := context.Background()
	s, scope, other := projectNoteFixture(t)
	input := ProjectNoteProjectInput{OperationID: "shared-create-key", Name: "私人项目", Owner: "owner-a"}
	first, err := s.ProjectNoteCreateProject(ctx, scope, input)
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := s.ProjectNoteCreateProject(ctx, other, input)
	if err != nil || otherProject.ID == first.ID || otherProject.DesignerID != other.Actor {
		t.Fatalf("creator scopes shared a receipt: %#v %v", otherProject, err)
	}
	secondOwner := scope
	secondOwner.Owners = []string{"owner-b"}
	ownerInput := input
	ownerInput.Owner = "owner-b"
	ownerProject, err := s.ProjectNoteCreateProject(ctx, secondOwner, ownerInput)
	if err != nil || ownerProject.ID == first.ID || ownerProject.Owner != "owner-b" {
		t.Fatalf("owner scopes shared a receipt: %#v %v", ownerProject, err)
	}
	otherTenant := *s
	otherTenant.Config.Tenant = "org-b"
	tenantScope := scope
	tenantScope.Tenant = "org-b"
	tenantProject, err := otherTenant.ProjectNoteCreateProject(ctx, tenantScope, input)
	if err != nil || tenantProject.ID == first.ID {
		t.Fatalf("tenant scopes shared a receipt: %#v %v", tenantProject, err)
	}
	if _, err = s.ProjectNoteCreateProject(ctx, tenantScope, input); err == nil {
		t.Fatal("foreign tenant scope replayed project")
	}
	if _, err = s.ProjectNoteCreateProject(ctx, secondOwner, input); err == nil {
		t.Fatal("lost owner grant replayed project")
	}
	noManage := scope
	noManage.Manage = false
	if _, err = s.ProjectNoteCreateProject(ctx, noManage, input); err == nil {
		t.Fatal("lost management grant replayed project")
	}
}

func TestNoteCreationReceiptRemainsProjectScopedAndRequiresCurrentAccess(t *testing.T) {
	ctx := context.Background()
	s, scope, other := projectNoteFixture(t)
	firstProject, err := s.ProjectNoteCreateProject(ctx, scope, ProjectNoteProjectInput{Name: "甲项目", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	secondProject, err := s.ProjectNoteCreateProject(ctx, scope, ProjectNoteProjectInput{Name: "乙项目", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	draft := ProjectNoteDraft{OperationID: "shared-note-key", Title: "方案", Body: "相同草稿", BodyFormat: "plain"}
	first, err := s.ProjectNoteCreateNote(ctx, scope, firstProject.ID, draft)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ProjectNoteCreateNote(ctx, scope, secondProject.ID, draft)
	if err != nil || second.ID == first.ID || second.ProjectID != secondProject.ID {
		t.Fatalf("different projects shared a receipt: %#v %v", second, err)
	}
	noManage := scope
	noManage.Manage = false
	wrongOwner := scope
	wrongOwner.Owners = []string{"owner-b"}
	wrongTenant := scope
	wrongTenant.Tenant = "org-b"
	for _, denied := range []Scope{other, noManage, wrongOwner, wrongTenant} {
		if _, err = s.ProjectNoteCreateNote(ctx, denied, firstProject.ID, draft); err == nil {
			t.Fatalf("unauthorized scope replayed note: %#v", denied)
		}
	}
}

func TestCreationReceiptsCannotRestoreDeletedTargets(t *testing.T) {
	ctx := context.Background()
	s, scope, _ := projectNoteFixture(t)
	input := ProjectNoteProjectInput{OperationID: "project-delete-key", Name: "待删除项目", Owner: "owner-a"}
	project, err := s.ProjectNoteCreateProject(ctx, scope, input)
	if err != nil {
		t.Fatal(err)
	}
	draft := ProjectNoteDraft{OperationID: "note-delete-key", Title: "待删除笔记", Body: "正文", BodyFormat: "plain"}
	note, err := s.ProjectNoteCreateNote(ctx, scope, project.ID, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteDelete(ctx, scope, note.ID, note.Revision); err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteCreateNote(ctx, scope, project.ID, draft)
	requireCreationStatus(t, err, 404)
	draft.OperationID = "another-note-key"
	if _, err = s.ProjectNoteCreateNote(ctx, scope, project.ID, draft); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteDeleteProject(ctx, scope, project.ID, project.Revision); err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteCreateProject(ctx, scope, input)
	requireCreationStatus(t, err, 404)
	_, err = s.ProjectNoteCreateNote(ctx, scope, project.ID, draft)
	requireCreationStatus(t, err, 404)
	if got := creationCount(t, s, projectNoteProjectKind); got != 1 {
		t.Fatalf("replay resurrected deleted project (%d projects)", got)
	}
	if got := creationCount(t, s, projectNoteKind); got != 2 {
		t.Fatalf("replay resurrected deleted note (%d notes)", got)
	}
}

func TestCreationOperationValidationAndLegacyCompatibility(t *testing.T) {
	ctx := context.Background()
	s, scope, _ := projectNoteFixture(t)
	input := ProjectNoteProjectInput{Name: "旧客户端项目", Owner: "owner-a"}
	first, err := s.ProjectNoteCreateProject(ctx, scope, input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ProjectNoteCreateProject(ctx, scope, input)
	if err != nil || first.ID == second.ID {
		t.Fatalf("legacy creates unexpectedly deduplicated: %#v %v", second, err)
	}
	draft := ProjectNoteDraft{Title: "旧客户端笔记", Body: "正文", BodyFormat: "plain"}
	note, err := s.ProjectNoteCreateNote(ctx, scope, first.ID, draft)
	if err != nil {
		t.Fatal(err)
	}
	another, err := s.ProjectNoteCreateNote(ctx, scope, first.ID, draft)
	if err != nil || another.ID == note.ID {
		t.Fatalf("legacy notes unexpectedly deduplicated: %#v %v", another, err)
	}
	for _, invalid := range []string{"short", "invalid key with spaces", "invalid/key"} {
		input.OperationID, draft.OperationID = invalid, invalid
		_, err = s.ProjectNoteCreateProject(ctx, scope, input)
		requireCreationStatus(t, err, 400)
		_, err = s.ProjectNoteCreateNote(ctx, scope, first.ID, draft)
		requireCreationStatus(t, err, 400)
	}
}

type creationFailStore struct {
	base *memoryStore
	kind string
}

type creationFailRepo struct {
	Repository
	kind string
}

func (s creationFailStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.base.Transaction(ctx, tenant, func(r Repository) error {
		return fn(creationFailRepo{Repository: r, kind: s.kind})
	})
}

func (r creationFailRepo) Insert(record Record) error {
	if record.Kind == r.kind {
		return errors.New("receipt write failed")
	}
	return r.Repository.Insert(record)
}

func TestCreationReceiptAndTargetCommitAtomically(t *testing.T) {
	ctx := context.Background()
	s, scope, _ := projectNoteFixture(t)
	store := s.Store.(*memoryStore)
	input := ProjectNoteProjectInput{OperationID: "atomic-project-key", Name: "原子创建", Owner: "owner-a"}
	s.Store = creationFailStore{base: store, kind: projectNoteProjectCreationKind}
	if _, err := s.ProjectNoteCreateProject(ctx, scope, input); err == nil {
		t.Fatal("project committed without its receipt")
	}
	s.Store = store
	if got := creationCount(t, s, projectNoteProjectKind); got != 0 {
		t.Fatalf("failed receipt left %d projects", got)
	}
	project, err := s.ProjectNoteCreateProject(ctx, scope, input)
	if err != nil {
		t.Fatal(err)
	}
	draft := ProjectNoteDraft{OperationID: "atomic-note-key", Title: "原子笔记", Body: "正文", BodyFormat: "plain"}
	s.Store = creationFailStore{base: store, kind: projectNoteCreationKind}
	if _, err = s.ProjectNoteCreateNote(ctx, scope, project.ID, draft); err == nil {
		t.Fatal("note committed without its receipt")
	}
	s.Store = store
	if got := creationCount(t, s, projectNoteKind); got != 0 {
		t.Fatalf("failed receipt left %d notes", got)
	}
	if _, err = s.ProjectNoteCreateNote(ctx, scope, project.ID, draft); err != nil {
		t.Fatal(err)
	}
	if got := creationCount(t, s, projectNoteKind); got != 1 {
		t.Fatalf("retry after rollback created %d notes", got)
	}
}

func TestConcurrentCreationRetriesCreateOneRecord(t *testing.T) {
	ctx := context.Background()
	s, scope, _ := projectNoteFixture(t)
	input := ProjectNoteProjectInput{OperationID: "concurrent-project-key", Name: "并发重试", Owner: "owner-a"}
	project, err := s.ProjectNoteCreateProject(ctx, scope, input)
	if err != nil {
		t.Fatal(err)
	}
	draft := ProjectNoteDraft{OperationID: "concurrent-note-key", Title: "并发笔记", Body: "正文", BodyFormat: "plain"}
	var wg sync.WaitGroup
	ids := make(chan string, 12)
	errors := make(chan error, 24)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replayed, err := s.ProjectNoteCreateProject(ctx, scope, input)
			if err != nil {
				errors <- err
				return
			}
			if replayed.ID != project.ID {
				errors <- ErrUnavailable
				return
			}
			note, err := s.ProjectNoteCreateNote(ctx, scope, project.ID, draft)
			if err != nil {
				errors <- err
				return
			}
			ids <- note.ID
		}()
	}
	wg.Wait()
	close(errors)
	close(ids)
	for err := range errors {
		t.Error(err)
	}
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 || creationCount(t, s, projectNoteKind) != 1 || creationCount(t, s, projectNoteProjectKind) != 1 {
		t.Fatalf("concurrent retries produced duplicate records: note IDs %v", seen)
	}
}
