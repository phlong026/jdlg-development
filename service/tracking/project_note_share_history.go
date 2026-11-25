package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// History only exposes revocation identifiers and public metadata. It cannot
// recover a link credential, including through its pagination cursor.
type ProjectNoteVersionShareSummary struct {
	ID        string    `json:"share_id"`
	ProjectID string    `json:"project_id"`
	VersionID string    `json:"version_id"`
	SharerID  int64     `json:"sharer_id"`
	ExpiresAt time.Time `json:"expires_at"`
	Revoked   bool      `json:"revoked"`
	CreatedAt time.Time `json:"created_at"`
	Status    string    `json:"status"`
}

type ProjectNoteVersionSharePage struct {
	Items      []ProjectNoteVersionShareSummary `json:"items"`
	NextCursor string                           `json:"next_cursor,omitempty"`
}

func (s *Service) ProjectNoteListVersionShares(ctx context.Context, scope Scope, projectID, versionID string, limit int, rawCursor string) (ProjectNoteVersionSharePage, error) {
	out := ProjectNoteVersionSharePage{Items: []ProjectNoteVersionShareSummary{}}
	if !validID(projectID) || !validID(versionID) {
		return out, fail(404, "私人方案版本不可访问")
	}
	if len(rawCursor) > 2048 {
		return out, fail(400, "分享历史游标无效")
	}
	cursor, err := decodeProjectNoteHistoryCursor(rawCursor, projectID, "shares", versionID)
	if err != nil {
		return out, err
	}
	limit = projectNoteHistoryLimit(limit)
	err = s.readQueryTransaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		if err = s.projectNoteGrant(ctx, r, project); err != nil {
			return err
		}
		version, err := projectNoteRequired[ProjectNoteVersion](r, projectNoteVersionKind, versionID, "私人方案版本不可访问")
		if err != nil {
			return err
		}
		if version.ID != versionID || version.ProjectID != project.ID {
			return fail(404, "私人方案版本不可访问")
		}
		query := RecordQuery{Owners: []string{project.Owner}, Sessions: []string{project.ID}, Content: version.ID, Descending: true, Limit: limit + 1}
		if rawCursor != "" {
			if !validID(cursor.BeforeID) {
				return fail(400, "分享历史游标无效")
			}
			row, share, err := projectNoteShareByID(r, project.Owner, cursor.BeforeID)
			if err != nil {
				var missing *Error
				if errors.As(err, &missing) && missing.Status == 404 {
					return fail(400, "分享历史游标无效")
				}
				return err
			}
			if share.ProjectID != project.ID || share.VersionID != version.ID || row.Session != project.ID || row.Content != version.ID || share.TokenHash != row.ID {
				return fail(400, "分享历史游标无效")
			}
			// The public share ID is resolved only after authorization. Preserve
			// the original timestamp so revoking the anchor does not break paging.
			query.BeforeAt, query.BeforeID = cursor.BeforeAt, row.ID
		}
		rows, err := pageRecords(r, projectNoteShareKind, query)
		if err != nil {
			return err
		}
		hasMore := len(rows) > limit
		if hasMore {
			rows = rows[:limit]
		}
		now := s.Now()
		for _, row := range rows {
			var share projectNoteShareRecord
			if json.Unmarshal(row.Payload, &share) != nil || !validID(share.ID) || share.ID != row.Share || share.TokenHash != row.ID || share.ProjectID != project.ID || share.VersionID != version.ID {
				return ErrUnavailable
			}
			status := "active"
			if share.Revoked {
				status = "revoked"
			} else if !now.Before(share.ExpiresAt) {
				status = "expired"
			}
			out.Items = append(out.Items, ProjectNoteVersionShareSummary{ID: share.ID, ProjectID: share.ProjectID, VersionID: share.VersionID, SharerID: share.SharerID,
				ExpiresAt: share.ExpiresAt, Revoked: share.Revoked, CreatedAt: share.CreatedAt, Status: status})
		}
		if hasMore {
			last, item := rows[len(rows)-1], out.Items[len(out.Items)-1]
			out.NextCursor, err = encodeProjectNoteHistoryCursor(projectNoteHistoryCursor{Kind: "project_note_history_v1", ProjectID: project.ID, Type: "shares", VersionID: version.ID, BeforeAt: last.At, BeforeID: item.ID})
		}
		return err
	})
	return out, err
}
