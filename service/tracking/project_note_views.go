package tracking

import (
	"context"
	"errors"
	"time"
)

// ProjectNoteViewFact records an account opening shared project content. A
// package directory has no NoteID or VersionID.
// It is separate from note_open, which remains the customer's explicit receipt.
type ProjectNoteViewFact struct {
	ID        string    `json:"event_id,omitempty"`
	ProjectID string    `json:"project_id,omitempty"`
	NoteID    string    `json:"note_id,omitempty"`
	VersionID string    `json:"version_id,omitempty"`
	ShareID   string    `json:"share_id,omitempty"`
	ActorID   int64     `json:"actor_id,omitempty"`
	Title     string    `json:"title,omitempty"`
	Revision  int       `json:"revision,omitempty"`
	ViewedAt  time.Time `json:"viewed_at,omitempty"`
	Recorded  bool      `json:"recorded"`
}

// ProjectNoteViewShare records only a viewer whose current account profile was
// confirmed by the private-route profile gate. It emits no receipt or notice.
func (s *Service) ProjectNoteViewShare(ctx context.Context, token string, actor int64, eventID string, profileConfirmed bool) (ProjectNoteViewFact, error) {
	var out ProjectNoteViewFact
	if !validID(eventID) {
		return out, fail(400, "查看事件标识无效")
	}
	if !profileConfirmed {
		return out, fail(400, "请先确认头像和昵称")
	}
	err := s.transaction(ctx, func(r Repository) error {
		view, _, err := s.projectNoteReadShareIn(ctx, r, token, actor)
		if err != nil {
			return err
		}
		out, err = s.saveProjectView(r, view.Project, ProjectNoteViewFact{
			ID: eventID, ShareID: view.Share.ID, ActorID: actor,
			NoteID: view.Version.NoteID, VersionID: view.Version.ID, Title: view.Version.Title, Revision: view.Version.Revision,
		})
		return err
	})
	return out, err
}

// ProjectPackageViewDirectory records opening the delivered directory itself.
// It intentionally has no note or version identity and emits no receipt.
func (s *Service) ProjectPackageViewDirectory(ctx context.Context, token string, actor int64, eventID string, profileConfirmed bool) (ProjectNoteViewFact, error) {
	return s.projectPackageView(ctx, token, actor, "", eventID, profileConfirmed)
}

// ProjectPackageViewVersion records opening one exact fixed version from a
// delivered package. It is separate from both the directory view and receipt.
func (s *Service) ProjectPackageViewVersion(ctx context.Context, token string, actor int64, versionID, eventID string, profileConfirmed bool) (ProjectNoteViewFact, error) {
	return s.projectPackageView(ctx, token, actor, versionID, eventID, profileConfirmed)
}

func (s *Service) projectPackageView(ctx context.Context, token string, actor int64, versionID, eventID string, profileConfirmed bool) (ProjectNoteViewFact, error) {
	var out ProjectNoteViewFact
	if !validID(eventID) {
		return out, fail(400, "查看事件标识无效")
	}
	if !profileConfirmed {
		return out, fail(400, "请先确认头像和昵称")
	}
	err := s.transaction(ctx, func(r Repository) error {
		var project ProjectNoteProject
		var delivery ProjectPackageDelivery
		var noteID, title string
		var revision int
		if versionID == "" {
			view, _, err := s.projectPackageReadIn(ctx, r, token, actor)
			if err != nil {
				return err
			}
			project, delivery = view.Project, view.Delivery
			title = project.Name + " · 分享资料"
		} else {
			view, err := s.projectPackageVersionIn(ctx, r, token, actor, versionID)
			if err != nil {
				return err
			}
			project, delivery = view.Package.Project, view.Package.Delivery
			noteID, title, revision = view.Version.NoteID, view.Version.Title, view.Version.Revision
		}
		var err error
		out, err = s.saveProjectView(r, project, ProjectNoteViewFact{
			ID: eventID, ShareID: delivery.ID, ActorID: actor, NoteID: noteID,
			VersionID: versionID, Title: title, Revision: revision,
		})
		return err
	})
	return out, err
}

func (s *Service) saveProjectView(r Repository, project ProjectNoteProject, view ProjectNoteViewFact) (ProjectNoteViewFact, error) {
	var empty ProjectNoteViewFact
	if view.ActorID == project.DesignerID {
		return empty, nil
	}
	visitor := projectNoteActorKey(view.ActorID)
	if _, err := r.Get("deletion", visitor); err == nil {
		return empty, fail(410, "访问记录已删除")
	} else if !errors.Is(err, ErrNotFound) {
		return empty, err
	}
	if old, err := decode[ProjectNoteViewFact](r, projectNoteViewKind, view.ID); err == nil {
		if old.ProjectID != project.ID || old.ActorID != view.ActorID || old.ShareID != view.ShareID ||
			old.VersionID != view.VersionID || old.NoteID != view.NoteID {
			return empty, fail(409, "查看事件标识已用于其他访问")
		}
		return old, nil
	} else if !errors.Is(err, ErrNotFound) {
		return empty, err
	}
	view.ProjectID, view.ViewedAt, view.Recorded = project.ID, s.Now().UTC(), true
	row := projectNoteRecord(projectNoteViewKind, view.ID, project.Owner, view.ViewedAt, view, visitor, "", view.VersionID, view.ShareID)
	if err := r.Insert(row); err != nil {
		return empty, err
	}
	return view, nil
}
