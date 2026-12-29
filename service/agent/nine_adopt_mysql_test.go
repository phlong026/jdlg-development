package agent

import (
	"context"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"service/model"
)

// A missed startup scan previously left a local-only edit unavailable on
// another host until the next daily sweep. Keep the original startup test too.
func TestNineLegacyDraftTransientReadMySQL(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, _, _, _, receipt := runMySQLV2Fixture(t, nil)
	for _, file := range []string{"agent_page_book_editions_v1_up.sql", "agent_page_book_workspaces_v1_up.sql"} {
		applyAgentMigrationFile(t, ctx, db, file)
	}
	if _, err := db.ExecContext(ctx, "UPDATE agent_runs SET status='completed', completed_at=CURRENT_TIMESTAMP(3) WHERE task_no=?", receipt.TaskNo); err != nil {
		t.Fatal(err)
	}
	owner := model.NewAgentQueryModel(db).OwnedPageBookRun
	s := &PageBookService{ctx: ctx, root: t.TempDir(), owner: owner}
	s.source = func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
		return bookExample(), &model.AgentTaskState{}, nil
	}
	v, err := s.Read(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	idx := 2
	edit := BookCommand{Revision: v.Revision, Page: 4, Section: &idx, Action: "edit", Text: "必须保留的旧稿"}
	if _, err := s.Change(ctx, 1, receipt.TaskNo, edit); err != nil {
		t.Fatal(err)
	}
	run, dir, err := s.resolve(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "state.json")
	local, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	objects := &bookTestObjects{data: make(map[string][]byte)}
	repo := model.NewAgentPageBookModel(db)
	s.workspace, s.parts = repo, objects
	s.archive = &bookArchive{repo, objects, ""}
	calls := 0
	s.owner = func(context.Context, int64, string) (model.AgentQueryRun, error) {
		calls++
		return model.AgentQueryRun{}, model.ErrAgentRunNotFound
	}
	s.adoptLegacy(dir)
	if calls != 1 {
		t.Fatalf("retried a permanent denial %d times", calls)
	}
	if _, _, err := repo.Workspace(ctx, run); !errors.Is(err, model.ErrAgentDocumentNotFound) {
		t.Fatal("unexpected workspace", err)
	}
	calls = 0
	s.owner = func(ctx context.Context, u int64, n string) (model.AgentQueryRun, error) {
		calls++
		if calls == 1 {
			return model.AgentQueryRun{}, driver.ErrBadConn
		}
		return owner(ctx, u, n)
	}
	journal, err := bookLock(ctx, filepath.Join(dir, "journal.lock"), false)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() { time.Sleep(15 * time.Millisecond); released <- journal.Close() }()
	s.adoptLegacy(dir)
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("startup did not recheck ownership after transient failures: %d calls", calls)
	}
	other := &PageBookService{ctx: ctx, root: t.TempDir(), owner: owner, archive: s.archive, workspace: repo, parts: objects}
	got, err := other.Read(ctx, 1, receipt.TaskNo)
	if err != nil || got.Revision != v.Revision+1 || got.Pages[3].Sections[0].Content != edit.Text {
		t.Fatal("edited draft lost", err)
	}
	edit.Revision, edit.Text = got.Revision, "另一节点的新稿"
	if _, err = other.Change(ctx, 1, receipt.TaskNo, edit); err != nil {
		t.Fatal(err)
	}
	before, gen, err := repo.Workspace(ctx, run)
	if err != nil || gen != 2 {
		t.Fatal("unexpected generation", gen, err)
	}
	if err := os.WriteFile(file, local, 0600); err != nil {
		t.Fatal(err)
	}
	calls = 0
	s.adoptLegacy(dir)
	after, gen, err := repo.Workspace(ctx, run)
	if err != nil || calls != 2 || gen != 2 || string(before) != string(after) {
		t.Fatal("stale node replaced shared draft", calls, gen, err)
	}
	calls = 0
	s.owner = func(context.Context, int64, string) (model.AgentQueryRun, error) {
		calls++
		return model.AgentQueryRun{}, driver.ErrBadConn
	}
	s.adoptLegacy(dir)
	if calls != 5 {
		t.Fatal("unexpected attempt limit", calls)
	}
	calls = 0
	s.owner = func(context.Context, int64, string) (model.AgentQueryRun, error) {
		calls++
		cancel()
		return model.AgentQueryRun{}, driver.ErrBadConn
	}
	s.adoptLegacy(dir)
	if calls != 1 {
		t.Fatal("retried after cancellation", calls)
	}
}
