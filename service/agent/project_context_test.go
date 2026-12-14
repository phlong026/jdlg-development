package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"service/model"
)

type projectContextMemoryStore struct {
	bound *model.AgentProjectContext
	prefs []model.AgentProjectPreference
}

func (s *projectContextMemoryStore) Bind(_ context.Context, _ int64, conversation, projectID string, project, notes json.RawMessage, source string) (*model.AgentProjectContext, error) {
	s.bound = &model.AgentProjectContext{ConversationNo: conversation, ProjectID: projectID, Project: project, Notes: notes, Source: source, BoundAt: time.Unix(1, 0)}
	return s.bound, nil
}
func (s *projectContextMemoryStore) Get(_ context.Context, _ int64, _ string) (*model.AgentProjectContext, error) {
	if s.bound == nil {
		return nil, model.ErrAgentProjectContextNotFound
	}
	return s.bound, nil
}
func (s *projectContextMemoryStore) GetByConversationID(_ context.Context, _ int64, _ int64) (*model.AgentProjectContext, error) {
	if s.bound == nil {
		return nil, model.ErrAgentProjectContextNotFound
	}
	return s.bound, nil
}
func (s *projectContextMemoryStore) PutPreference(_ context.Context, _ int64, _ string, key string, value json.RawMessage, source string) (*model.AgentProjectPreference, error) {
	item := model.AgentProjectPreference{Key: key, Value: value, Source: source}
	s.prefs = []model.AgentProjectPreference{item}
	return &item, nil
}
func (s *projectContextMemoryStore) Preferences(_ context.Context, _ int64, _ string) ([]model.AgentProjectPreference, error) {
	return s.prefs, nil
}
func (s *projectContextMemoryStore) DeletePreference(_ context.Context, _ int64, _ string, _ string) error {
	return nil
}

func TestProjectContextRequiresExplicitBindingAndRestoresOnlyBoundSnapshot(t *testing.T) {
	store := &projectContextMemoryStore{}
	svc := NewProjectContextService(store)
	svc.SetProjectResolver(func(_ context.Context, _ int64, _ string) (ProjectBindingInput, error) {
		return ProjectBindingInput{ProjectID: "project_123", Project: ProjectContextProject{Name: "张宅"}, Notes: []ProjectContextNote{{ID: "note_123", Title: "客厅", Body: "保留挑空"}}}, nil
	})
	if raw, err := svc.ModelContext(context.Background(), 8, 4); err != nil || raw != nil {
		t.Fatalf("unbound context = %s, %v", raw, err)
	}
	_, err := svc.Bind(context.Background(), 8, "conv_0123456789abcdef0123456789abcdef", ProjectBindingInput{ProjectID: "project_123", Project: ProjectContextProject{Name: "张宅", Revision: 2}, Notes: []ProjectContextNote{{ID: "note_123", Title: "客厅", Body: "保留挑空"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.SavePreference(context.Background(), 8, "project_123", ProjectPreferenceInput{Key: "style", Value: json.RawMessage(`{"name":"新中式"}`)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := svc.ModelContext(context.Background(), 8, 4)
	if err != nil || !json.Valid(raw) || string(raw) == "" {
		t.Fatalf("restore=%s err=%v", raw, err)
	}
	if string(raw) == "" || !strings.Contains(string(raw), "张宅") || !strings.Contains(string(raw), "新中式") {
		t.Fatalf("context misses bound data: %s", raw)
	}
}

func TestProjectContextSearchNeverFindsOtherProject(t *testing.T) {
	store := &projectContextMemoryStore{}
	svc := NewProjectContextService(store)
	svc.SetProjectResolver(func(_ context.Context, _ int64, _ string) (ProjectBindingInput, error) {
		return ProjectBindingInput{ProjectID: "project_a", Project: ProjectContextProject{Name: "A"}, Notes: []ProjectContextNote{{ID: "note_a", Title: "厨房", Body: "白色橱柜"}}}, nil
	})
	_, _ = svc.Bind(context.Background(), 8, "conv_0123456789abcdef0123456789abcdef", ProjectBindingInput{ProjectID: "project_a", Project: ProjectContextProject{Name: "A"}, Notes: []ProjectContextNote{{ID: "note_a", Title: "厨房", Body: "白色橱柜"}}})
	rows, err := svc.SearchNotes(context.Background(), 8, "conv_0123456789abcdef0123456789abcdef", "橱柜", 3)
	if err != nil || len(rows) != 1 || rows[0].ID != "note_a" {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
}

func TestProjectContextRechecksACLForRestoreSearchAndPreferences(t *testing.T) {
	store := &projectContextMemoryStore{}
	svc := NewProjectContextService(store)
	allowed := true
	svc.SetProjectResolver(func(_ context.Context, _ int64, _ string) (ProjectBindingInput, error) {
		if !allowed {
			return ProjectBindingInput{}, model.ErrAgentProjectContextNotFound
		}
		return ProjectBindingInput{ProjectID: "project_a", Project: ProjectContextProject{Name: "A"}, Notes: []ProjectContextNote{{ID: "note_a", Title: "厨房", Body: "白色橱柜"}}}, nil
	})
	if _, err := svc.Bind(context.Background(), 8, "conv_0123456789abcdef0123456789abcdef", ProjectBindingInput{ProjectID: "project_a", Project: ProjectContextProject{Name: "A"}, Notes: []ProjectContextNote{{ID: "note_a", Title: "厨房", Body: "白色橱柜"}}}); err != nil {
		t.Fatal(err)
	}
	allowed = false
	if raw, err := svc.ModelContext(context.Background(), 8, 4); err != nil || raw != nil {
		t.Fatalf("revoked project must be omitted without blocking chat: raw=%s err=%v", raw, err)
	}
	if _, err := svc.SearchNotes(context.Background(), 8, "conv_0123456789abcdef0123456789abcdef", "橱柜", 1); err == nil {
		t.Fatal("revoked project notes searchable")
	}
	if _, err := svc.Preferences(context.Background(), 8, "project_a"); err == nil {
		t.Fatal("revoked project preferences readable")
	}
	if _, err := svc.SavePreference(context.Background(), 8, "project_a", ProjectPreferenceInput{Key: "style", Value: json.RawMessage(`{"name":"x"}`)}); err == nil {
		t.Fatal("revoked project preferences writable")
	}
	if err := svc.DeletePreference(context.Background(), 8, "project_a", "style"); err == nil {
		t.Fatal("revoked project preferences deletable")
	}
}

func TestProjectContextIndexesManyNotesAndSkipsOversizedPreferences(t *testing.T) {
	store := &projectContextMemoryStore{}
	notes := make([]ProjectContextNote, 0, 25)
	for i := 0; i < 25; i++ {
		notes = append(notes, ProjectContextNote{ID: "note_" + string(rune('a'+i)), Title: "空间", Body: "只可由授权搜索读取的正文", UpdatedAt: time.Unix(int64(100+i), 0)})
	}
	svc := NewProjectContextService(store)
	svc.SetProjectResolver(func(_ context.Context, _ int64, projectID string) (ProjectBindingInput, error) {
		return ProjectBindingInput{ProjectID: projectID, Project: ProjectContextProject{Name: "张宅"}, Notes: notes}, nil
	})
	conversation := "conv_0123456789abcdef0123456789abcdef"
	if _, err := svc.Bind(context.Background(), 8, conversation, ProjectBindingInput{ProjectID: "project_many_notes", Project: ProjectContextProject{Name: "ignored"}}); err != nil {
		t.Fatalf("25 authorized notes must bind: %v", err)
	}
	if strings.Contains(string(store.bound.Notes), "只可由授权搜索读取的正文") {
		t.Fatalf("durable index retained a note body: %s", store.bound.Notes)
	}
	large, _ := json.Marshal(map[string]string{"text": string(make([]byte, projectModelPreferenceValueLimit+1))})
	store.prefs = []model.AgentProjectPreference{{Key: "oversized", Value: large, Source: "user"}, {Key: "style", Value: json.RawMessage(`{"text":"新中式"}`), Source: "user"}}
	raw, err := svc.ModelContext(context.Background(), 8, 4)
	if err != nil || len(raw) == 0 || len(raw) > projectModelContextLimit || !strings.Contains(string(raw), "新中式") || strings.Contains(string(raw), "oversized") {
		t.Fatalf("budgeted model context=%d %s err=%v", len(raw), raw, err)
	}
	view, err := svc.View(context.Background(), 8, conversation)
	if err != nil || len(view.Notes) != 25 || strings.Contains(string(mustJSON(t, view)), "只可由授权搜索读取的正文") {
		t.Fatalf("live view leaked a body or dropped valid indexes: %#v err=%v", view, err)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
