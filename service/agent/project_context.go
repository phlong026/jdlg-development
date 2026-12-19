package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"service/model"
)

const (
	// Bind snapshots are audit/recovery indexes only. Project-note search
	// re-resolves current authorization and reads live bodies when requested.
	projectContextSnapshotLimit      = 48 << 10
	projectContextViewLimit          = 12 << 10
	projectModelContextLimit         = 12 << 10
	projectModelPreferenceValueLimit = 2 << 10
	projectModelPreferenceTotalLimit = 4 << 10
	projectModelPreferenceCount      = 8
)

type ProjectBindingInput struct {
	ProjectID string
	Project   ProjectContextProject
	Notes     []ProjectContextNote
}

type ProjectContextProject struct {
	Name         string  `json:"name"`
	Location     string  `json:"location,omitempty"`
	BuildingArea float64 `json:"building_area,omitempty"`
	Floors       int     `json:"floors,omitempty"`
	Style        string  `json:"style,omitempty"`
	Status       string  `json:"status,omitempty"`
	Revision     int     `json:"revision"`
}

type ProjectContextNote struct {
	ID        string    `json:"note_id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ProjectContextNoteIndex struct {
	ID        string    `json:"note_id"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ProjectPreferenceInput struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// ProjectAccessResolver is provided by the route layer. It must use the
// current tracking scope, rather than treating a historical bind as authority.
type ProjectAccessResolver func(context.Context, int64, string) (ProjectBindingInput, error)

// ProjectContextStore intentionally exposes only user-scoped operations. It
// makes accidental cross-account project restore impossible at tool call sites.
type ProjectContextStore interface {
	Bind(context.Context, int64, string, string, json.RawMessage, json.RawMessage, string) (*model.AgentProjectContext, error)
	Get(context.Context, int64, string) (*model.AgentProjectContext, error)
	GetByConversationID(context.Context, int64, int64) (*model.AgentProjectContext, error)
	PutPreference(context.Context, int64, string, string, json.RawMessage, string) (*model.AgentProjectPreference, error)
	Preferences(context.Context, int64, string) ([]model.AgentProjectPreference, error)
	DeletePreference(context.Context, int64, string, string) error
}

type ProjectContextService struct {
	Store    ProjectContextStore
	Resolver ProjectAccessResolver
}

func NewProjectContextService(store ProjectContextStore) *ProjectContextService {
	return &ProjectContextService{Store: store}
}

func (s *ProjectContextService) SetProjectResolver(resolve ProjectAccessResolver) {
	s.Resolver = resolve
}

func (s *ProjectContextService) requireCurrentProject(ctx context.Context, userID int64, projectID string) (ProjectBindingInput, error) {
	if s == nil || s.Resolver == nil || strings.EqualFold(strings.TrimSpace(projectID), personalScope) {
		return ProjectBindingInput{}, model.ErrAgentRunInvalid
	}
	return s.Resolver(ctx, userID, projectID)
}

func validProjectText(value string, max int) bool {
	return utf8.ValidString(value) && len(value) <= max && strings.IndexByte(value, 0) < 0
}

func normalizeProjectBinding(input ProjectBindingInput) (ProjectBindingInput, error) {
	input.ProjectID = strings.TrimSpace(input.ProjectID)
	input.Project.Name = strings.TrimSpace(input.Project.Name)
	input.Project.Location = strings.TrimSpace(input.Project.Location)
	input.Project.Style = strings.TrimSpace(input.Project.Style)
	input.Project.Status = strings.TrimSpace(input.Project.Status)
	if input.ProjectID == "" || len(input.ProjectID) > 128 || !validProjectText(input.Project.Name, 400) || input.Project.Name == "" || !validProjectText(input.Project.Location, 800) || !validProjectText(input.Project.Style, 400) || !validProjectText(input.Project.Status, 64) || input.Project.Floors < 0 || input.Project.Floors > 100 || input.Project.Revision < 0 {
		return input, model.ErrAgentRunInvalid
	}
	for i := range input.Notes {
		input.Notes[i].ID = strings.TrimSpace(input.Notes[i].ID)
		input.Notes[i].Title = strings.TrimSpace(input.Notes[i].Title)
		if input.Notes[i].ID == "" || len(input.Notes[i].ID) > 128 || input.Notes[i].Title == "" || !validProjectText(input.Notes[i].Title, 512) || !validProjectText(input.Notes[i].Body, 8192) {
			return input, model.ErrAgentRunInvalid
		}
	}
	sort.SliceStable(input.Notes, func(i, j int) bool { return input.Notes[i].UpdatedAt.After(input.Notes[j].UpdatedAt) })
	return input, nil
}

// projectNoteIndexWithin removes note bodies and keeps the newest entries that
// fit the supplied JSON budget. It lets legitimate projects with >24 notes
// bind without turning an oversized index into a chat failure.
func projectNoteIndexWithin(notes []ProjectContextNote, budget int) []ProjectContextNote {
	indexed := make([]ProjectContextNote, 0, len(notes))
	for _, note := range notes {
		candidate := append(append([]ProjectContextNote(nil), indexed...), ProjectContextNote{ID: note.ID, Title: note.Title, UpdatedAt: note.UpdatedAt})
		raw, err := json.Marshal(candidate)
		if err != nil || len(raw) > budget {
			continue
		}
		indexed = candidate
	}
	return indexed
}

func projectViewNoteIndexWithin(notes []ProjectContextNote, budget int) []ProjectContextNoteIndex {
	indexed := make([]ProjectContextNoteIndex, 0, len(notes))
	for _, note := range notes {
		candidate := append(append([]ProjectContextNoteIndex(nil), indexed...), ProjectContextNoteIndex{ID: note.ID, Title: note.Title, UpdatedAt: note.UpdatedAt})
		raw, err := json.Marshal(candidate)
		if err != nil || len(raw) > budget {
			continue
		}
		indexed = candidate
	}
	return indexed
}

// Bind follows the route's live tracking authorization check. The input cannot
// be called by a model or client directly, and source is fixed for audit.
func (s *ProjectContextService) Bind(ctx context.Context, userID int64, conversationNo string, input ProjectBindingInput) (*model.AgentProjectContext, error) {
	if s == nil || s.Store == nil || userID <= 0 {
		return nil, model.ErrAgentRunInvalid
	}
	input, err := normalizeProjectBinding(input)
	if err != nil {
		return nil, err
	}
	current, err := s.requireCurrentProject(ctx, userID, input.ProjectID)
	if err != nil {
		return nil, err
	}
	// Persist the freshly authorized server result, never a stale caller copy.
	input = current
	input, err = normalizeProjectBinding(input)
	if err != nil {
		return nil, err
	}
	project, err := json.Marshal(input.Project)
	if err != nil {
		return nil, err
	}
	notes, err := json.Marshal(projectNoteIndexWithin(input.Notes, projectContextSnapshotLimit))
	if err != nil {
		return nil, err
	}
	return s.Store.Bind(ctx, userID, conversationNo, input.ProjectID, project, notes, "project_notes")
}

func (s *ProjectContextService) Get(ctx context.Context, userID int64, conversationNo string) (*model.AgentProjectContext, error) {
	if s == nil || s.Store == nil {
		return nil, model.ErrAgentRunInvalid
	}
	bound, err := s.Store.Get(ctx, userID, conversationNo)
	if err != nil {
		return nil, err
	}
	if _, err = s.requireCurrentProject(ctx, userID, bound.ProjectID); err != nil {
		return nil, err
	}
	return bound, nil
}

// ProjectContextView is the only project-context representation returned to a
// client. It is rebuilt from live authorized data and never contains bodies
// from the historical binding snapshot.
type ProjectContextView struct {
	ConversationID string                    `json:"conversation_id"`
	ProjectID      string                    `json:"project_id"`
	Project        ProjectContextProject     `json:"project"`
	Notes          []ProjectContextNoteIndex `json:"notes"`
	Source         string                    `json:"source"`
	BoundAt        time.Time                 `json:"bound_at"`
	UpdatedAt      time.Time                 `json:"updated_at"`
}

func (s *ProjectContextService) View(ctx context.Context, userID int64, conversationNo string) (*ProjectContextView, error) {
	bound, err := s.Get(ctx, userID, conversationNo)
	if err != nil {
		return nil, err
	}
	current, err := s.requireCurrentProject(ctx, userID, bound.ProjectID)
	if err != nil {
		return nil, err
	}
	if current.ProjectID != bound.ProjectID {
		return nil, model.ErrAgentProjectContextNotFound
	}
	return &ProjectContextView{ConversationID: bound.ConversationNo, ProjectID: bound.ProjectID, Project: current.Project,
		Notes: projectViewNoteIndexWithin(current.Notes, projectContextViewLimit), Source: bound.Source, BoundAt: bound.BoundAt, UpdatedAt: bound.UpdatedAt}, nil
}

func (s *ProjectContextService) SavePreference(ctx context.Context, userID int64, projectID string, input ProjectPreferenceInput) (*model.AgentProjectPreference, error) {
	if s == nil || s.Store == nil || userID <= 0 || !validProjectText(projectID, 128) || !validProjectText(input.Key, 64) || len(input.Value) == 0 || len(input.Value) > 8<<10 || !json.Valid(input.Value) {
		return nil, model.ErrAgentRunInvalid
	}
	if _, err := s.requireCurrentProject(ctx, userID, projectID); err != nil {
		return nil, err
	}
	return s.Store.PutPreference(ctx, userID, projectID, input.Key, input.Value, "user")
}

func (s *ProjectContextService) Preferences(ctx context.Context, userID int64, projectID string) ([]model.AgentProjectPreference, error) {
	if s == nil || s.Store == nil || userID <= 0 || !validProjectText(projectID, 128) {
		return nil, model.ErrAgentRunInvalid
	}
	if _, err := s.requireCurrentProject(ctx, userID, projectID); err != nil {
		return nil, err
	}
	return s.Store.Preferences(ctx, userID, projectID)
}

func (s *ProjectContextService) DeletePreference(ctx context.Context, userID int64, projectID, key string) error {
	if s == nil || s.Store == nil || userID <= 0 || !validProjectText(projectID, 128) || !validProjectText(key, 64) {
		return model.ErrAgentRunInvalid
	}
	if _, err := s.requireCurrentProject(ctx, userID, projectID); err != nil {
		return err
	}
	return s.Store.DeletePreference(ctx, userID, projectID, key)
}

// ModelContext is a bounded, persisted recovery input. It includes only the
// project the user bound to this conversation plus that user's active prefs.
func (s *ProjectContextService) ModelContext(ctx context.Context, userID, conversationID int64) (json.RawMessage, error) {
	if s == nil || s.Store == nil || userID <= 0 || conversationID <= 0 {
		return nil, model.ErrAgentRunInvalid
	}
	bound, err := s.Store.GetByConversationID(ctx, userID, conversationID)
	if errors.Is(err, model.ErrAgentProjectContextNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.modelContext(ctx, userID, bound)
}

// ModelContextByConversationNo is the usable counterpart for route and run
// code that already has the public conversation id. It intentionally returns
// nil for no explicit binding, so unbound conversations leak no project data.
func (s *ProjectContextService) ModelContextByConversationNo(ctx context.Context, userID int64, conversationNo string) (json.RawMessage, error) {
	bound, err := s.Get(ctx, userID, conversationNo)
	if errors.Is(err, model.ErrAgentProjectContextNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.modelContext(ctx, userID, bound)
}

func (s *ProjectContextService) modelContext(ctx context.Context, userID int64, bound *model.AgentProjectContext) (json.RawMessage, error) {
	current, err := s.requireCurrentProject(ctx, userID, bound.ProjectID)
	if errors.Is(err, model.ErrAgentProjectContextNotFound) {
		// A member can be revoked between runs. Project context is optional, so
		// omit it rather than failing an otherwise ordinary assistant request.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if current.ProjectID != bound.ProjectID {
		return nil, nil
	}
	prefs, err := s.Store.Preferences(ctx, userID, bound.ProjectID)
	if err != nil {
		return nil, err
	}
	project := current.Project
	type noteIndex struct {
		ID        string    `json:"note_id"`
		Title     string    `json:"title"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	context := struct {
		ProjectID   string                         `json:"project_id"`
		Project     ProjectContextProject          `json:"project"`
		Notes       []noteIndex                    `json:"notes"`
		Preferences []model.AgentProjectPreference `json:"preferences"`
		Source      string                         `json:"source"`
		BoundAt     time.Time                      `json:"bound_at"`
	}{ProjectID: bound.ProjectID, Project: project, Notes: []noteIndex{}, Preferences: []model.AgentProjectPreference{}, Source: bound.Source, BoundAt: bound.BoundAt}
	preferenceBytes := 0
	for _, preference := range prefs {
		if len(context.Preferences) >= projectModelPreferenceCount || len(preference.Value) > projectModelPreferenceValueLimit || preferenceBytes+len(preference.Value) > projectModelPreferenceTotalLimit {
			continue
		}
		candidate := context
		candidate.Preferences = append(append([]model.AgentProjectPreference(nil), context.Preferences...), preference)
		raw, marshalErr := json.Marshal(candidate)
		if marshalErr != nil || len(raw) > projectModelContextLimit {
			continue
		}
		context = candidate
		preferenceBytes += len(preference.Value)
	}
	for _, note := range current.Notes {
		candidate := context
		candidate.Notes = append(append([]noteIndex(nil), context.Notes...), noteIndex{note.ID, note.Title, note.UpdatedAt})
		raw, marshalErr := json.Marshal(candidate)
		if marshalErr != nil || len(raw) > projectModelContextLimit {
			continue
		}
		context = candidate
	}
	raw, err := json.Marshal(context)
	if err != nil || len(raw) > projectModelContextLimit {
		return nil, model.ErrAgentRunInvalid
	}
	return raw, nil
}

func (s *ProjectContextService) SearchNotes(ctx context.Context, userID int64, conversationNo, query string, limit int) ([]ProjectContextNote, error) {
	bound, err := s.Get(ctx, userID, conversationNo)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" || len(query) > 200 {
		return nil, model.ErrAgentRunInvalid
	}
	if limit < 1 || limit > 8 {
		return nil, model.ErrAgentRunInvalid
	}
	current, err := s.requireCurrentProject(ctx, userID, bound.ProjectID)
	if err != nil {
		return nil, err
	}
	if current.ProjectID != bound.ProjectID {
		return nil, model.ErrAgentProjectContextNotFound
	}
	notes := current.Notes
	result := make([]ProjectContextNote, 0, limit)
	for _, note := range notes {
		if strings.Contains(strings.ToLower(note.Title), query) || strings.Contains(strings.ToLower(note.Body), query) {
			result = append(result, note)
			if len(result) == limit {
				break
			}
		}
	}
	return result, nil
}
