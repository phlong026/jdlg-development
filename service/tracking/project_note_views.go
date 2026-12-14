package tracking

import (
	"context"
	"errors"
	"time"
)

// ProjectNoteViewFact records an account opening authorized project content. A
// package directory has no NoteID or VersionID.
// It is separate from note_open, which remains the customer's explicit receipt.
// SharerID and Notify follow ProjectNoteOpenFact: the account that sent the
// share is told about the view unless it is the viewer. A direct member
// read has no associated share or share notification.
type ProjectNoteViewFact struct {
	Source     string    `json:"view_source,omitempty"`
	ID         string    `json:"event_id,omitempty"`
	ProjectID  string    `json:"project_id,omitempty"`
	NoteID     string    `json:"note_id,omitempty"`
	VersionID  string    `json:"version_id,omitempty"`
	ShareID    string    `json:"share_id,omitempty"`
	ActorID    int64     `json:"actor_id,omitempty"`
	SharerID   int64     `json:"sharer_id,omitempty"`
	Title      string    `json:"title,omitempty"`
	Revision   int       `json:"revision,omitempty"`
	ViewedAt   time.Time `json:"viewed_at,omitempty"`
	ReceivedAt time.Time `json:"received_at,omitzero"`
	Recorded   bool      `json:"recorded"`
	Notify     bool      `json:"notify,omitempty"`
}

// ProjectNoteViewShare records only a viewer whose current account profile was
// confirmed by the private-route profile gate. It emits no receipt; the share's
// sender is notified exactly as an explicit open would.
// versionID names the frozen version the reader actually saw. A reader can
// finish rendering while a live link advances, so the displayed snapshot is
// kept when it belongs to the same note within the link's revision range;
// fixed shares only accept their pinned version. An empty versionID comes from
// a client that cannot report what it displayed: the link's current version is
// recorded, exactly as before the displayed version was introduced.
func (s *Service) ProjectNoteViewShare(ctx context.Context, token string, actor int64, versionID, eventID string, profileConfirmed bool, displayedAt ...time.Time) (ProjectNoteViewFact, error) {
	var out ProjectNoteViewFact
	if !validID(eventID) {
		return out, fail(400, "查看事件标识无效")
	}
	if versionID != "" && !validID(versionID) {
		return out, fail(400, "展示版本标识无效")
	}
	if !profileConfirmed {
		return out, fail(400, "请先确认头像和昵称")
	}
	err := s.transaction(ctx, func(r Repository) error {
		view, stored, err := s.projectNoteReadShareIn(ctx, r, token, actor)
		if err != nil {
			return err
		}
		version := view.Version
		if versionID != "" && versionID != version.ID {
			if !view.Share.Live {
				return fail(409, "展示版本不属于当前分享")
			}
			// 阅读器可能在链接前进后仍在渲染旧版本：保留读者实际看到的快照，
			// 但必须同属这条链接钉住的笔记，且修订号不越出链接的推进范围。
			var first, displayed ProjectNoteVersion
			if err = projectNoteRequiredVersion(r, view.Project, stored.VersionID, &first); err != nil {
				return err
			}
			if err = projectNoteRequiredVersion(r, view.Project, versionID, &displayed); err != nil {
				return err
			}
			if displayed.NoteID != version.NoteID || displayed.Revision < first.Revision || displayed.Revision > version.Revision {
				return fail(409, "展示版本不属于当前分享")
			}
			version = displayed
		}
		out, err = s.saveProjectView(ctx, r, view.Project, ProjectNoteViewFact{
			Source: "share", ID: eventID, ShareID: view.Share.ID, ActorID: actor, SharerID: stored.SharerID, Notify: actor != stored.SharerID,
			NoteID: version.NoteID, VersionID: version.ID, Title: version.Title, Revision: version.Revision,
		}, displayedAt, view.Share.CreatedAt, version.FrozenAt)
		return err
	})
	return out, err
}

// ProjectPackageViewDirectory records opening the delivered directory itself.
// It intentionally has no note or version identity and emits no receipt.
func (s *Service) ProjectPackageViewDirectory(ctx context.Context, token string, actor int64, eventID string, profileConfirmed bool, displayedAt ...time.Time) (ProjectNoteViewFact, error) {
	return s.projectPackageView(ctx, token, actor, "", eventID, profileConfirmed, displayedAt...)
}

// ProjectPackageViewVersion records opening one exact fixed version from a
// delivered package. It is separate from both the directory view and receipt.
func (s *Service) ProjectPackageViewVersion(ctx context.Context, token string, actor int64, versionID, eventID string, profileConfirmed bool, displayedAt ...time.Time) (ProjectNoteViewFact, error) {
	return s.projectPackageView(ctx, token, actor, versionID, eventID, profileConfirmed, displayedAt...)
}

func (s *Service) projectPackageView(ctx context.Context, token string, actor int64, versionID, eventID string, profileConfirmed bool, displayedAt ...time.Time) (ProjectNoteViewFact, error) {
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
		var memberSince time.Time
		if versionID == "" {
			view, _, err := s.projectPackageReadIn(ctx, r, token, actor)
			if err != nil {
				return err
			}
			project, delivery, memberSince = view.Project, view.Delivery, view.memberSince
			title = project.Name + " · 分享资料"
		} else {
			view, err := s.projectPackageVersionIn(ctx, r, token, actor, versionID)
			if err != nil {
				return err
			}
			project, delivery, memberSince = view.Package.Project, view.Package.Delivery, view.Package.memberSince
			noteID, title, revision = view.Version.NoteID, view.Version.Title, view.Version.Revision
		}
		var err error
		out, err = s.saveProjectView(ctx, r, project, ProjectNoteViewFact{
			Source: "package", ID: eventID, ShareID: delivery.ID, ActorID: actor, SharerID: delivery.SharerID, Notify: actor != delivery.SharerID, NoteID: noteID,
			VersionID: versionID, Title: title, Revision: revision,
		}, displayedAt, delivery.CreatedAt, memberSince)
		return err
	})
	return out, err
}

// A client clock is evidence only within the retry window and after every
// required grant. Older clients and uncertain timestamps keep server time.
func projectViewTime(received time.Time, displayed []time.Time, validFrom ...time.Time) time.Time {
	if len(displayed) != 1 || displayed[0].After(received) || received.Sub(displayed[0]) >= 90*time.Second {
		return received
	}
	for _, start := range validFrom {
		if start.IsZero() || displayed[0].Before(start) {
			return received
		}
	}
	return displayed[0].UTC()
}

func (s *Service) saveProjectView(ctx context.Context, r Repository, project ProjectNoteProject, view ProjectNoteViewFact, displayedAt []time.Time, validFrom ...time.Time) (ProjectNoteViewFact, error) {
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
			old.VersionID != view.VersionID || old.NoteID != view.NoteID || (old.Source == "project") != (view.Source == "project") {
			return empty, fail(409, "查看事件标识已用于其他访问")
		}
		return old, nil
	} else if !errors.Is(err, ErrNotFound) {
		return empty, err
	}
	// Retiring a draft leaves its fixed snapshot readable and reportable.
	// Its retired management target should no longer produce a reminder.
	// A package directory has no note to check; it never notifies anyway.
	if view.Notify && view.NoteID != "" {
		active, err := projectNoteReminderActive(r, view.NoteID)
		if err != nil {
			return empty, err
		}
		view.Notify = active
	}
	view.ProjectID, view.ReceivedAt, view.Recorded = project.ID, s.Now().UTC(), true
	view.ViewedAt = projectViewTime(view.ReceivedAt, displayedAt, validFrom...)
	row := projectNoteRecord(projectNoteViewKind, view.ID, project.Owner, view.ViewedAt, view, visitor, "", view.VersionID, view.ShareID)
	if err := r.Insert(row); err != nil {
		return empty, err
	}
	if err := s.notifyProjectView(ctx, r, project, view); err != nil {
		return empty, err
	}
	return view, nil
}

// notifyProjectView tells the share's sender that a fixed version was opened.
// It shares the project_note_open notice so released clients already label and
// route it. A package directory has no version to point at, so it stays silent.
func (s *Service) notifyProjectView(ctx context.Context, r Repository, project ProjectNoteProject, view ProjectNoteViewFact) error {
	if view.VersionID == "" || !view.Notify || view.SharerID <= 0 || !s.Config.Enabled || !s.NoticeRules.BrowseEnabled {
		return nil
	}
	notice := NoticeEvent{ID: view.ID, Kind: "project_note_open", Owner: project.Owner, RecipientID: view.SharerID, VisitorKey: projectNoteActorKey(view.ActorID), ShareID: view.ShareID, ProjectID: view.ProjectID, ContentID: view.VersionID, Route: ProjectNoteNoticeRoute, OccurredAt: view.ViewedAt}
	row := record("notice_event", notice.ID, notice.Owner, view.ViewedAt, notice)
	row.Visitor, row.Content, row.Share = notice.VisitorKey, notice.ContentID, notice.ShareID
	if err := r.Insert(row); err != nil {
		return err
	}
	if s.OnNoticeEvent != nil {
		return s.OnNoticeEvent(sourceReadContext(ctx, r), notice)
	}
	return nil
}
