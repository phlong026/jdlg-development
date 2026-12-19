package tracking

import (
	"context"
	"encoding/json"
	"time"
)

type ProjectNoteMemberDirectory struct {
	Project    ProjectNoteProject          `json:"project"`
	Versions   []ProjectNoteVersionSummary `json:"versions"`
	NextCursor string                      `json:"next_cursor,omitempty"`
}

// Members receive only currently shared or explicitly delivered versions.
// Freezing alone grants no member access and never opens management drafts.
func (s *Service) ProjectNoteMemberDirectory(ctx context.Context, actor int64, projectID string, limit int, cursor string) (ProjectNoteMemberDirectory, error) {
	out := ProjectNoteMemberDirectory{Versions: []ProjectNoteVersionSummary{}}
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		project, err := projectNoteLoadProject(r, projectID)
		if err != nil {
			return err
		}
		if _, err = s.projectNoteReadAccess(ctx, r, project, actor); err != nil {
			return err
		}
		history, err := projectNoteHistoryPage(r, projectID, ProjectNoteHistoryVersions, "", limit, cursor)
		if err != nil {
			return err
		}
		candidates := make(map[string]bool, len(history.Versions))
		for _, version := range history.Versions {
			candidates[version.ID] = true
		}
		allowed, err := s.projectNoteMemberDeliveredVersions(r, project, actor, candidates)
		if err != nil {
			return err
		}
		// The current working version may be an internal frozen draft.
		project.CurrentVersionID = ""
		out.Project, out.NextCursor = project, history.NextCursor
		for _, version := range history.Versions {
			if _, ok := allowed[version.ID]; ok {
				out.Versions = append(out.Versions, version)
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) ProjectNoteMemberVersion(ctx context.Context, actor int64, projectID, versionID string) (ProjectNoteShareView, error) {
	var out ProjectNoteShareView
	err := s.readQueryTransaction(ctx, func(r Repository) error {
		access, err := s.authorizedMemberVersion(ctx, r, actor, projectID, versionID)
		if err != nil {
			return err
		}
		access.project.CurrentVersionID = ""
		out = ProjectNoteShareView{Project: access.project, Version: access.version, Feedbacks: []ProjectNoteFeedback{}, Resolutions: []ProjectNoteFeedbackResolution{}}
		return nil
	})
	return out, err
}

func (s *Service) ProjectNoteMemberMedia(ctx context.Context, actor int64, projectID, versionID, mediaID string) (Asset, error) {
	view, err := s.ProjectNoteMemberVersion(ctx, actor, projectID, versionID)
	if err != nil {
		return Asset{}, err
	}
	if view.Version.Cover != nil && view.Version.Cover.ID == mediaID {
		return *view.Version.Cover, nil
	}
	for _, asset := range view.Version.Media {
		if asset.ID == mediaID {
			return asset, nil
		}
	}
	return Asset{}, fail(404, "媒体不可访问")
}

// Reads are project scoped and paginated with the shared query budget. No
// fixed "recent N" window may turn an older active grant into a denial.
func (s *Service) projectNoteMemberDeliveredVersions(r Repository, project ProjectNoteProject, actor int64, candidates map[string]bool) (map[string]time.Time, error) {
	allowed := make(map[string]time.Time)
	if len(candidates) == 0 {
		return allowed, nil
	}
	for _, kind := range []string{projectNoteShareKind, projectPackageDeliveryKind} {
		query := RecordQuery{Owners: []string{project.Owner}, Sessions: []string{project.ID}, Descending: true, Limit: 100}
		if kind == projectNoteShareKind && len(candidates) == 1 {
			for id := range candidates {
				query.Content = id
			}
		}
		for {
			rows, err := pageRecords(r, kind, query)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				if kind == projectNoteShareKind {
					var share projectNoteShareRecord
					if json.Unmarshal(row.Payload, &share) != nil || share.ProjectID != project.ID || share.ID == "" || share.TokenHash != row.ID {
						return nil, ErrUnavailable
					}
					if !share.Revoked && s.Now().Before(share.ExpiresAt) && candidates[share.VersionID] {
						allowed[share.VersionID] = share.CreatedAt
					}
				} else {
					var delivery projectPackageDeliveryRecord
					if json.Unmarshal(row.Payload, &delivery) != nil || delivery.ProjectID != project.ID || delivery.ID == "" || delivery.TokenHash != row.ID {
						return nil, ErrUnavailable
					}
					if !delivery.Revoked && s.Now().Before(delivery.ExpiresAt) && projectPackageRecipient(delivery.RecipientIDs, actor) {
						for _, item := range delivery.Items {
							if candidates[item.VersionID] {
								allowed[item.VersionID] = delivery.CreatedAt
							}
						}
					}
				}
			}
			if len(allowed) == len(candidates) || len(rows) < query.Limit {
				break
			}
			last := rows[len(rows)-1]
			query.BeforeAt, query.BeforeID = last.At, last.ID
		}
		if len(allowed) == len(candidates) {
			break
		}
	}
	return allowed, nil
}

type projectMemberVersionAccess struct {
	project     ProjectNoteProject
	version     ProjectNoteVersion
	memberSince time.Time
	deliveredAt time.Time
}

// Reads and view registration share membership and delivery checks. A GET can
// also be a prefetch or a media request and must never record an opening.
func (s *Service) authorizedMemberVersion(ctx context.Context, r Repository, actor int64, projectID, versionID string) (projectMemberVersionAccess, error) {
	project, err := projectNoteLoadProject(r, projectID)
	if err != nil {
		return projectMemberVersionAccess{}, err
	}
	memberSince, err := s.projectNoteReadAccess(ctx, r, project, actor)
	if err != nil {
		return projectMemberVersionAccess{}, err
	}
	version, err := projectNoteRequired[ProjectNoteVersion](r, projectNoteVersionKind, versionID, "方案版本不可访问")
	if err != nil {
		return projectMemberVersionAccess{}, err
	}
	if version.ProjectID != project.ID {
		return projectMemberVersionAccess{}, fail(404, "方案版本不可访问")
	}
	allowed, err := s.projectNoteMemberDeliveredVersions(r, project, actor, map[string]bool{version.ID: true})
	if err != nil {
		return projectMemberVersionAccess{}, err
	}
	deliveredAt, ok := allowed[version.ID]
	if !ok {
		return projectMemberVersionAccess{}, fail(404, "方案尚未向当前成员共享，或分享已失效")
	}

	return projectMemberVersionAccess{project: project, version: version, memberSince: memberSince, deliveredAt: deliveredAt}, nil
}

func (s *Service) ProjectNoteViewMemberVersion(ctx context.Context, actor int64, projectID, versionID, eventID string, displayedAt ...time.Time) (ProjectNoteViewFact, error) {
	var out ProjectNoteViewFact
	if !validID(eventID) {
		return out, fail(400, "查看事件标识无效")
	}
	err := s.transaction(ctx, func(r Repository) error {
		access, err := s.authorizedMemberVersion(ctx, r, actor, projectID, versionID)
		if err != nil {
			return err
		}
		version := access.version
		out, err = s.saveProjectView(ctx, r, access.project, ProjectNoteViewFact{
			ID: eventID, ActorID: actor, Source: "project", NoteID: version.NoteID, VersionID: version.ID,
			// This is a private member read, with no share sender, receipt or share notification.
			Title: version.Title, Revision: version.Revision,
		}, displayedAt, access.memberSince, access.deliveredAt, version.FrozenAt)
		return err
	})
	return out, err
}
