package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"service/model"
)

const sourceLimit = 8

type RunSourceService struct {
	Projects  *ProjectContextService
	Templates interface {
		PublishedByIDs(context.Context, []int64) ([]*model.Template, error)
	}
	Web *sourceWebSearch
}

type SourceView struct {
	Kind            string    `json:"kind"`
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	Scope           string    `json:"scope"`
	Version         string    `json:"version"`
	CheckedAt       time.Time `json:"checked_at"`
	MiniProgramPath string    `json:"mini_program_path,omitempty"`
	URL             string    `json:"url,omitempty"`
}

// Private bodies never enter task metadata, events or source cards. A
// reference is usable only if both permission and the exact revision survive.
type sourceRef struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Version string `json:"version"`
}
type sourceBundle struct {
	ProjectID string         `json:"project_id,omitempty"`
	Refs      []sourceRef    `json:"refs,omitempty"`
	WebStatus string         `json:"web_status,omitempty"`
	Web       []sourceWebHit `json:"web,omitempty"`
	CheckedAt time.Time      `json:"checked_at"`
}
type sourceEvidence struct {
	SourceView
	Excerpt string `json:"excerpt"`
}

func (in CreateRunInput) HasSources() bool {
	return len(in.ProjectNoteIDs)+len(in.TemplateIDs) > 0 || in.WebQuery != ""
}

func (in *CreateRunInput) normalizeSources() error {
	if !in.HasSources() {
		return nil
	}
	if len(in.ProjectNoteIDs)+len(in.TemplateIDs) > sourceLimit || len(in.ProjectNoteIDs) > 0 && in.ProjectID == "" && in.ConversationID == "" ||
		batchCommand(in.Prompt) || IsLegacyImageConfirmation(in.Prompt) ||
		!utf8.ValidString(in.WebQuery) || len(in.WebQuery) > 200 || strings.IndexFunc(in.WebQuery, unicode.IsControl) >= 0 ||
		in.WebQuery != "" && strings.TrimSpace(in.WebQuery) == "" {
		return model.ErrAgentRunInvalid
	}
	in.WebQuery = strings.TrimSpace(in.WebQuery)
	in.DirectImageRelease = ""
	notes := map[string]bool{}
	for _, id := range in.ProjectNoteIDs {
		if !runProjectID.MatchString(id) || notes[id] {
			return model.ErrAgentRunInvalid
		}
		notes[id] = true
	}
	templates := map[int64]bool{}
	for _, id := range in.TemplateIDs {
		if id <= 0 || id > 1<<53-1 || templates[id] {
			return model.ErrAgentRunInvalid
		}
		templates[id] = true
	}
	return nil
}

func sourceVersion(fields ...string) string {
	raw, _ := json.Marshal(fields)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func noteEvidence(project string, note ProjectContextNote) sourceEvidence {
	note.Title = strings.TrimSpace(note.Title)
	body, _ := truncateSearchProjectNoteBody(note.Body)
	return sourceEvidence{SourceView: SourceView{Kind: "project_note", ID: note.ID, Title: note.Title, Scope: "project",
		Version:         sourceVersion(note.Title, body, note.UpdatedAt.UTC().Format(time.RFC3339Nano)),
		MiniProgramPath: "/pages/projectnotes/projectnotes?project_id=" + url.QueryEscape(project) + "&note_id=" + url.QueryEscape(note.ID)}, Excerpt: sourceText(body, 512)}
}

func templateEvidence(row *model.Template) sourceEvidence {
	id := strconv.FormatInt(row.ID, 10)
	description, _ := model.SplitTemplateDescriptionPrompt(row.Description)
	return sourceEvidence{SourceView: SourceView{Kind: "template", ID: id, Title: row.Name, Scope: "public", Version: sourceVersion(row.Name, row.Category, description),
		MiniProgramPath: "/pages/templatesquaredetails/templatesquaredetails?id=" + id}, Excerpt: sourceText(row.Category+" "+description, 512)}
}

func (e sourceEvidence) ref() sourceRef { return sourceRef{Kind: e.Kind, ID: e.ID, Version: e.Version} }

func (s *RunSourceService) project(ctx context.Context, user int64, conversation string) (ProjectBindingInput, error) {
	if s == nil || s.Projects == nil || s.Projects.Store == nil || conversation == "" {
		return ProjectBindingInput{}, model.ErrAgentRunInvalid
	}
	bound, err := s.Projects.Store.Get(ctx, user, conversation)
	if err != nil {
		return ProjectBindingInput{}, err
	}
	if bound == nil || bound.ConversationNo != conversation {
		return ProjectBindingInput{}, model.ErrAgentProjectContextNotFound
	}
	current, err := s.Projects.requireCurrentProject(ctx, user, bound.ProjectID)
	if err != nil {
		return ProjectBindingInput{}, err
	}
	if current.ProjectID != bound.ProjectID {
		return ProjectBindingInput{}, model.ErrAgentProjectContextNotFound
	}
	return current, nil
}

func (s *RunSourceService) templates(ctx context.Context, ids []int64) (map[string]sourceEvidence, error) {
	if s == nil || s.Templates == nil {
		return nil, model.ErrAgentRunInvalid
	}
	rows, err := s.Templates.PublishedByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]sourceEvidence{}
	for _, row := range rows {
		if row != nil && row.Status == "published" && row.PublishScope == "square" && row.ID > 0 && row.Name != "" {
			item := templateEvidence(row)
			out[item.ID] = item
		}
	}
	return out, nil
}

// prepare runs after idempotency lookup and before opening a DB transaction.
// A failed internal selection must not trigger an external query.
func (s *RunSourceService) prepare(ctx context.Context, user int64, in CreateRunInput, bound ProjectBindingInput, meta *model.AgentRunRequestMeta) error {
	var bundle sourceBundle
	if len(in.ProjectNoteIDs) > 0 {
		if s == nil || s.Projects == nil {
			return model.ErrAgentRunInvalid
		}
		if in.ProjectID == "" {
			var err error
			bound, err = s.project(ctx, user, in.ConversationID)
			if err != nil {
				return err
			}
		}
		bundle.ProjectID = bound.ProjectID
		for _, id := range in.ProjectNoteIDs {
			found := false
			for _, note := range bound.Notes {
				if note.ID != id {
					continue
				}
				bundle.Refs = append(bundle.Refs, noteEvidence(bound.ProjectID, note).ref())
				found = true
				break
			}
			if !found {
				return model.ErrAgentRunInvalid
			}
		}
	}
	if len(in.TemplateIDs) > 0 {
		rows, err := s.templates(ctx, in.TemplateIDs)
		if err != nil {
			return err
		}
		for _, id := range in.TemplateIDs {
			item, ok := rows[strconv.FormatInt(id, 10)]
			if !ok {
				return model.ErrAgentRunInvalid
			}
			bundle.Refs = append(bundle.Refs, item.ref())
		}
	}
	if in.WebQuery != "" {
		var web *sourceWebSearch
		if s != nil {
			web = s.Web
		}
		bundle.Web, bundle.WebStatus = web.search(ctx, in.WebQuery)
	}
	bundle.CheckedAt = time.Now().UTC()
	// All existing readers cap the complete user message at 8192 bytes,
	// including space for a future manual image approval and JSON expansion.
	for {
		var err error
		meta.SourceRefs, err = json.Marshal(bundle)
		if err != nil {
			return model.ErrAgentRunInvalid
		}
		raw, err := json.Marshal(meta)
		if err == nil && len(raw) <= 7<<10 {
			return nil
		}
		if len(bundle.Web) == 0 {
			return model.ErrAgentRunInvalid
		}
		bundle.Web = bundle.Web[:len(bundle.Web)-1]
		if len(bundle.Web) == 0 {
			bundle.WebStatus = "unavailable"
		}
	}
}

func readSourceBundle(raw json.RawMessage) sourceBundle {
	var b sourceBundle
	if len(raw) == 0 || json.Unmarshal(raw, &b) != nil || len(b.Refs) > sourceLimit || len(b.Web) > 3 {
		return sourceBundle{}
	}
	return b
}

// resolve is shared by model inputs and client projections. A missing or
// revised source is never silently substituted for the original selection.
func (s *RunSourceService) resolve(ctx context.Context, user int64, conversation string, b sourceBundle) []sourceEvidence {
	available := map[sourceRef]sourceEvidence{}
	if b.ProjectID != "" {
		current, err := s.project(ctx, user, conversation)
		if err == nil && current.ProjectID == b.ProjectID {
			for _, note := range current.Notes {
				for _, ref := range b.Refs {
					if ref.Kind == "project_note" && ref.ID == note.ID {
						evidence := noteEvidence(current.ProjectID, note)
						available[evidence.ref()] = evidence
						break
					}
				}
			}
		}
	}
	var ids []int64
	for _, ref := range b.Refs {
		if ref.Kind == "template" {
			if id, err := strconv.ParseInt(ref.ID, 10, 64); err == nil && id > 0 {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) > 0 {
		if rows, err := s.templates(ctx, ids); err == nil {
			for _, e := range rows {
				available[e.ref()] = e
			}
		}
	}
	var out []sourceEvidence
	for _, ref := range b.Refs {
		if item, ok := available[ref]; ok {
			item.CheckedAt = b.CheckedAt
			out = append(out, item)
		}
	}
	if b.WebStatus == "ok" {
		for _, hit := range b.Web {
			if hit.Title == "" || hit.Content == "" || !validSourceURL(hit.URL) {
				continue
			}
			out = append(out, sourceEvidence{SourceView: SourceView{Kind: "web", ID: sourceVersion(hit.URL), Title: hit.Title, Scope: "public", Version: sourceVersion(hit.Title, hit.Content), URL: hit.URL, CheckedAt: b.CheckedAt}, Excerpt: hit.Content})
		}
	}
	return out
}
