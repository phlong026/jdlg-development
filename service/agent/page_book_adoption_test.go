package agent

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"service/model"
)

func TestPageBookMySQLValidatesLegacySource(t *testing.T) {
	ctx := t.Context()
	db, _, _, _, receipt := runMySQLV2Fixture(t, nil)
	for _, file := range []string{"agent_page_book_editions_v1_up.sql", "agent_page_book_workspaces_v1_up.sql"} {
		applyAgentMigrationFile(t, ctx, db, file)
	}
	if _, err := db.ExecContext(ctx, "UPDATE agent_runs SET status='completed',completed_at=CURRENT_TIMESTAMP(3) WHERE task_no=?", receipt.TaskNo); err != nil {
		t.Fatal(err)
	}
	s := &PageBookService{ctx: ctx, root: t.TempDir(), owner: model.NewAgentQueryModel(db).OwnedPageBookRun}
	s.source = func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
		return bookExample(), &model.AgentTaskState{Version: 3}, nil
	}
	v, err := s.Read(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	idx := 2
	if _, err = s.Change(ctx, 1, receipt.TaskNo, BookCommand{Action: "edit", Revision: v.Revision, Page: 4, Section: &idx, Text: "保留的修改"}); err != nil {
		t.Fatal(err)
	}
	run, dir, err := s.resolve(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "state.json")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	repo := model.NewAgentPageBookModel(db)
	objects := &bookTestObjects{data: map[string][]byte{}}
	s.workspace, s.parts, s.archive = repo, objects, &bookArchive{repo, objects, ""}
	s.prepare = func(_ context.Context, _ model.AgentQueryRun, _ *model.AgentTaskState, d string) (map[string]map[string]string, error) {
		if err := os.MkdirAll(d, 0700); err != nil {
			return nil, err
		}
		assets := map[string]map[string]string{}
		for _, key := range []string{"plan", "room"} {
			path := filepath.Join(d, key+".png")
			if err := os.WriteFile(path, []byte(bookPNG+key), 0600); err != nil {
				return nil, err
			}
			assets[key] = map[string]string{"path": path}
		}
		return assets, nil
	}
	staged := func(b *bookState) {
		b.Source = nil
		b.View.Status = "paused"
		b.Snapshot.Assets, err = s.prepare(ctx, run, nil, filepath.Join(dir, "assets"))
		if err != nil {
			t.Fatal(err)
		}
		b.Assets = map[string]string{}
		for key := range b.Snapshot.Assets {
			b.Assets[key] = bookHash([]byte(bookPNG + key))
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*bookState)
	}{
		{"unrelated binding", func(b *bookState) { b.Binding = strings.Repeat("a", 64) }},
		{"wrong image", func(b *bookState) { b.Snapshot.Pages[0].Image = "unrelated" }},
		{"unpaired text", func(b *bookState) { b.View.Pages[3].Sections[0].Content = "另一份文本" }},
		{"wrong page index", func(b *bookState) { b.View.Pages[3].Sections[0].Index = 100 }},
		{"newer task", func(b *bookState) { b.Source.Version++ }},
		{"invalid edit", func(b *bookState) {
			x := strings.Repeat("x", 32769)
			b.Snapshot.Sections[2].Content = x
			b.View.Pages[3].Sections[0].Content = x
		}},
		{"invalid resume page", func(b *bookState) { b.Single = b.View.Total + 1 }},
		{"missing inputs", func(b *bookState) { b.Source = nil }},
		{"modified original with matching local digest", func(b *bookState) {
			staged(b)
			changed := []byte(bookPNG + "other")
			if err := os.WriteFile(b.Snapshot.Assets["room"]["path"], changed, 0600); err != nil {
				t.Fatal(err)
			}
			b.Assets["room"] = bookHash(changed)
		}},
	} {
		b, err := decodeBook(original)
		if err != nil {
			t.Fatal(err)
		}
		tc.change(&b)
		if err := bookWrite(dir, "state.json", b); err != nil {
			t.Fatal(err)
		}
		saved, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		s.adoptLegacy(dir)
		if _, err = s.Read(ctx, 1, receipt.TaskNo); err == nil {
			t.Fatalf("%s: accepted incompatible journal", tc.name)
		}
		if _, _, err := repo.Workspace(ctx, run); !errors.Is(err, model.ErrAgentDocumentNotFound) || len(objects.data) != 0 {
			t.Fatalf("%s: remote write before validation: %v", tc.name, err)
		}
		if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, saved) {
			t.Fatalf("%s: changed local draft: %v", tc.name, err)
		}
	}
	b, err := decodeBook(original)
	if err != nil {
		t.Fatal(err)
	}
	staged(&b)
	if err := bookWrite(dir, "state.json", b); err != nil {
		t.Fatal(err)
	}
	readSource, calls := s.source, 0
	s.source = func(ctx context.Context, r model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
		calls++
		if calls == 1 {
			return proposalSnapshot{}, nil, driver.ErrBadConn
		}
		return readSource(ctx, r)
	}
	s.adoptLegacy(dir)
	if _, gen, err := repo.Workspace(ctx, run); err != nil || gen != 1 || calls != 2 || len(objects.data) != 2 {
		t.Fatal("did not retry and adopt verified inputs exactly once", gen, calls, err)
	}
	other := &PageBookService{ctx: ctx, root: t.TempDir(), owner: s.owner, workspace: repo, parts: objects, archive: s.archive}
	got, err := other.Read(ctx, 1, receipt.TaskNo)
	if err != nil || got.Pages[3].Sections[0].Content != "保留的修改" || got.Status != "paused" {
		t.Fatal("verified draft did not survive failover", err)
	}
}

func TestPageBookRejectsRestagingChangedSources(t *testing.T) {
	s := &PageBookService{}
	b := bookState{Binding: bookBinding(bookExample()), Source: &model.AgentTaskState{}}
	for _, newRun := range []bool{true, false} {
		s.source = func(context.Context, model.AgentQueryRun) (proposalSnapshot, *model.AgentTaskState, error) {
			if newRun {
				return proposalSnapshot{}, nil, model.ErrAgentRunConflict
			}
			snap := bookExample()
			snap.Pages[0].Image = "replaced"
			return snap, &model.AgentTaskState{}, nil
		}
		if err := s.stage(t.Context(), model.AgentQueryRun{}, t.TempDir(), b); !errors.Is(err, model.ErrAgentRunConflict) {
			t.Fatal("changed inputs reached asset preparation", err)
		}
	}
}
