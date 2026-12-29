package tracking

import (
	"context"
	"errors"
)

// Shared readers see the conversation, not other participants' membership or
// the designer's follow-up classification.
func (f ProjectNoteFeedback) forReader() ProjectNoteFeedback {
	f.ActorRole, f.NeedsReview = "", false
	return f
}

func projectFeedbackRole(r Repository, project ProjectNoteProject, actor int64) (string, error) {
	if actor == project.DesignerID {
		return "designer", nil
	}
	if _, err := projectNoteLoadMember(r, project.ID, actor); err != nil {
		var denied *Error
		if errors.As(err, &denied) && denied.Status == 403 {
			return "link_visitor", nil
		}
		return "", err
	}
	if actor == project.ConfirmerID {
		return "confirmer", nil
	}
	return "member", nil
}

// Single-note and package feedback share one transactional state transition,
// one unresolved item and one notification. Only the stored copy is enriched.
func (s *Service) saveProjectFeedback(ctx context.Context, r Repository, project ProjectNoteProject, f ProjectNoteFeedback) error {
	role, err := projectFeedbackRole(r, project, f.ActorID)
	if err != nil {
		return err
	}
	f.ActorRole = role
	requested := f.Satisfaction == ProjectNoteSatisfactionNeedsAdjustment
	action := projectMemberFeedback
	if role == "confirmer" && requested {
		action = projectOwnerAdjustment
	}
	f.NeedsReview = role == "link_visitor" || !projectStatusAllows(project.Status, ProjectNoteProjectStatusRevising, action)
	if !f.NeedsReview && role != "designer" {
		current, drivesStatus, err := projectNoteVersionDrivesStatus(r, project, f.VersionID)
		if err != nil {
			return err
		}
		f.NeedsReview = !drivesStatus
		if drivesStatus && (requested || f.Satisfaction == ProjectNoteSatisfactionUnsatisfied) {
			project.CurrentVersionID, project.Status, project.UpdatedAt = current.ID, ProjectNoteProjectStatusRevising, f.CreatedAt
			project.Revision++
			if err = r.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, f.CreatedAt, project, projectNoteActorKey(project.DesignerID), "", project.ID, "")); err != nil {
				return err
			}
		}
	}
	if err = r.Insert(projectNoteRecord(projectNoteFeedbackKind, f.ID, project.Owner, f.CreatedAt, f, projectNoteActorKey(f.ActorID), project.ID, f.VersionID, f.ShareID)); err != nil {
		return err
	}
	if f.ActorID == project.DesignerID || !s.Config.Enabled {
		return nil
	}
	notice := NoticeEvent{ID: projectNoteFeedbackNoticeID(f.ID), Kind: ProjectNoteFeedbackNoticeKind, Owner: project.Owner, RecipientID: project.DesignerID, VisitorKey: projectNoteActorKey(f.ActorID), ShareID: f.ShareID, ProjectID: project.ID, ContentID: f.VersionID, Route: ProjectNoteNoticeRoute, OccurredAt: f.CreatedAt}
	row := record("notice_event", notice.ID, notice.Owner, f.CreatedAt, notice)
	row.Visitor, row.Content, row.Share = notice.VisitorKey, notice.ContentID, notice.ShareID
	if err = r.Insert(row); err != nil {
		return err
	}
	if s.OnNoticeEvent != nil {
		return s.OnNoticeEvent(sourceReadContext(ctx, r), notice)
	}
	return nil
}
