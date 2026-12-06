package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const projectNoteMaxLiveShares = 101

type projectNoteActiveLiveLink struct {
	Link  projectNoteLiveLink
	Share projectNoteShareRecord
}

func projectNoteInsertLiveLink(r Repository, project ProjectNoteProject, share ProjectNoteShare, now time.Time, versionID string) error {
	if !share.Live || share.NoteID == "" {
		return ErrUnavailable
	}
	row := projectNoteRecord(
		projectNoteLiveLinkKind,
		projectNoteLiveLinkID(share.NoteID, share.ID),
		project.Owner,
		now,
		projectNoteLiveLink{ShareID: share.ID, NoteID: share.NoteID, VersionID: versionID, CreatedAt: now},
		projectNoteActorKey(share.SharerID),
		project.ID,
		share.NoteID,
		share.ID,
	)
	return r.Insert(row)
}

func projectNoteLiveLinkID(noteID, shareID string) string {
	return "live:" + hash(fmt.Sprintf("%s:%s", noteID, shareID))
}

func projectNoteAdvanceLiveLinks(r Repository, project ProjectNoteProject, version ProjectNoteVersion, now time.Time) error {
	active, err := projectNoteActiveLiveLinks(r, project, now)
	if err != nil {
		return err
	}
	for _, active := range active {
		if active.Link.NoteID != version.NoteID {
			continue
		}
		row, err := r.Get(projectNoteLiveLinkKind, projectNoteLiveLinkID(version.NoteID, active.Link.ShareID))
		if err != nil {
			return err
		}
		link := active.Link
		link.VersionID = version.ID
		row.Payload = marshal(link)
		if err = r.Put(row); err != nil {
			return err
		}
	}
	return nil
}

func projectNoteActiveLiveLinks(r Repository, project ProjectNoteProject, now time.Time) ([]projectNoteActiveLiveLink, error) {
	var cursor Record
	out := []projectNoteActiveLiveLink{}
	for {
		rows, err := pageRecords(r, projectNoteLiveLinkKind, RecordQuery{
			Owners: []string{project.Owner}, Sessions: []string{project.ID},
			AfterAt: cursor.At, AfterID: cursor.ID, Limit: projectNoteMaxLiveShares + 1,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			var link projectNoteLiveLink
			if json.Unmarshal(row.Payload, &link) != nil || link.NoteID == "" || link.ShareID == "" || link.VersionID == "" {
				return nil, ErrUnavailable
			}
			_, shareRecord, shareErr := projectNoteShareByID(r, project.Owner, link.ShareID)
			if shareErr != nil {
				return nil, shareErr
			}
			if !shareRecord.Live || shareRecord.NoteID != link.NoteID || shareRecord.ProjectID != project.ID || shareRecord.Revoked || !now.Before(shareRecord.ExpiresAt) {
				continue
			}
			if err := projectNoteRequireActive(r, link.NoteID); err != nil {
				var missing *Error
				if errors.As(err, &missing) && (missing.Status == 404 || missing.Status == 410) {
					continue
				}
				return nil, err
			}
			out = append(out, projectNoteActiveLiveLink{Link: link, Share: shareRecord})
			if len(out) > projectNoteMaxLiveShares {
				return nil, fail(409, "活跃实时分享已达上限")
			}
		}
		if len(rows) < projectNoteMaxLiveShares+1 {
			return out, nil
		}
		cursor = rows[len(rows)-1]
	}
}

func projectNoteRequireLiveShareQuota(r Repository, project ProjectNoteProject, now time.Time) error {
	active, err := projectNoteActiveLiveLinks(r, project, now)
	if err != nil {
		return err
	}
	if len(active) >= projectNoteMaxLiveShares {
		return fail(409, "活跃实时分享已达上限")
	}
	return nil
}

type ProjectNoteLiveCatchUpResult struct {
	Updated int `json:"updated"`
}

func (s *Service) ProjectNoteCatchUpLiveShares(ctx context.Context, scope Scope, projectID string) (ProjectNoteLiveCatchUpResult, error) {
	var out ProjectNoteLiveCatchUpResult
	if err := s.projectNoteRequireLiveSharingEnabled(); err != nil {
		return out, err
	}
	if err := s.authorized(scope); err != nil {
		return out, err
	}
	err := s.transaction(ctx, func(r Repository) error {
		project, err := s.projectNoteManaged(r, scope, projectID)
		if err != nil {
			return err
		}
		active, err := projectNoteActiveLiveLinks(r, project, s.Now())
		if err != nil {
			return err
		}
		linksByNote := map[string][]projectNoteActiveLiveLink{}
		noteOrder := []string{}
		for _, item := range active {
			if _, seen := linksByNote[item.Link.NoteID]; !seen {
				noteOrder = append(noteOrder, item.Link.NoteID)
			}
			linksByNote[item.Link.NoteID] = append(linksByNote[item.Link.NoteID], item)
		}
		for _, noteID := range noteOrder {
			latest, err := projectNoteLatestFrozenVersionForNote(r, project, noteID)
			if err != nil {
				return err
			}
			note, err := projectNoteRequired[ProjectNote](r, projectNoteKind, noteID, "项目笔记不存在")
			if err != nil {
				return err
			}
			target := latest
			if !projectNoteVersionMatchesNote(latest, project, note) {
				target, err = projectNoteCatchUpFreezeVersion(r, project, note.ID, s.Now().UTC())
				if err != nil {
					return err
				}
			}
			for _, item := range linksByNote[noteID] {
				if item.Link.VersionID == target.ID {
					continue
				}
				row, err := r.Get(projectNoteLiveLinkKind, projectNoteLiveLinkID(noteID, item.Link.ShareID))
				if err != nil {
					return err
				}
				link := item.Link
				link.VersionID = target.ID
				row.Payload = marshal(link)
				if err = r.Put(row); err != nil {
					return err
				}
				out.Updated++
			}
		}
		return nil
	})
	return out, err
}

func projectNoteHasActiveLiveShare(r Repository, project ProjectNoteProject, noteID string, now time.Time) (bool, error) {
	active, err := projectNoteActiveLiveLinks(r, project, now)
	if err != nil {
		return false, err
	}
	for _, link := range active {
		if link.Link.NoteID == noteID {
			return true, nil
		}
	}
	return false, nil
}

func projectNoteLiveVersionIDAtShareCreation(r Repository, project ProjectNoteProject, version ProjectNoteVersion) (string, error) {
	latest, err := projectNoteLatestFrozenVersionForNote(r, project, version.NoteID)
	if err != nil {
		return "", err
	}
	return latest.ID, nil
}

func projectNoteLatestFrozenVersionForNote(r Repository, project ProjectNoteProject, noteID string) (ProjectNoteVersion, error) {
	rows, err := pageRecords(r, projectNoteVersionKind, RecordQuery{
		Owners: []string{project.Owner}, Sessions: []string{project.ID}, ContentIDs: []string{noteID},
		ProjectNoteVersionLatest: true, Descending: true, Limit: 1,
	})
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	if len(rows) == 0 {
		return ProjectNoteVersion{}, fail(404, "项目笔记版本不存在")
	}
	var latest ProjectNoteVersion
	if err = json.Unmarshal(rows[0].Payload, &latest); err != nil || latest.ProjectID != project.ID || latest.NoteID != noteID {
		return ProjectNoteVersion{}, ErrUnavailable
	}
	return latest, nil
}

func projectNoteCatchUpFreezeVersion(r Repository, project ProjectNoteProject, noteID string, now time.Time) (ProjectNoteVersion, error) {
	note, err := projectNoteRequired[ProjectNote](r, projectNoteKind, noteID, "项目笔记不存在")
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	version, err := projectNoteBuildVersionSnapshot(r, project, noteID, note.Revision, now)
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	if err = r.Insert(projectNoteRecord(projectNoteVersionKind, version.ID, project.Owner, now, version, projectNoteActorKey(project.DesignerID), project.ID, version.NoteID, "")); err != nil {
		return ProjectNoteVersion{}, err
	}
	if err = projectNoteAdvanceLiveLinks(r, project, version, now); err != nil {
		return ProjectNoteVersion{}, err
	}
	return version, nil
}

func projectNoteLatestLiveVersion(r Repository, project ProjectNoteProject, share ProjectNoteShare) (ProjectNoteVersion, error) {
	var out ProjectNoteVersion
	if share.NoteID == "" || share.ProjectID != project.ID {
		return out, ErrUnavailable
	}
	link, err := decode[projectNoteLiveLink](r, projectNoteLiveLinkKind, projectNoteLiveLinkID(share.NoteID, share.ID))
	if err != nil {
		return out, err
	}
	if link.ShareID != share.ID || link.NoteID != share.NoteID || link.VersionID == "" {
		return out, ErrUnavailable
	}
	if err = projectNoteRequiredVersion(r, project, link.VersionID, &out); err != nil {
		return out, err
	}
	if out.NoteID != share.NoteID {
		return ProjectNoteVersion{}, ErrUnavailable
	}
	return out, nil
}

func projectNoteVersionMatchesNote(version ProjectNoteVersion, project ProjectNoteProject, note ProjectNote) bool {
	mediaIDs := append([]string(nil), note.MediaIDs...)
	coverID := ""
	if version.Cover != nil {
		coverID = version.Cover.ID
	}
	if coverID != note.CoverID || len(version.Media) != len(note.MediaIDs) {
		return false
	}
	for index, asset := range version.Media {
		if asset.ID != mediaIDs[index] {
			return false
		}
	}
	return version.Revision == note.Revision && version.Title == note.Title && version.Body == note.Body && version.BodyFormat == note.BodyFormat
}

func projectNoteRequiredVersion(r Repository, project ProjectNoteProject, versionID string, out *ProjectNoteVersion) error {
	version, err := projectNoteRequired[ProjectNoteVersion](r, projectNoteVersionKind, versionID, "项目笔记版本不存在")
	if err != nil {
		return err
	}
	if version.ProjectID != project.ID || version.NoteID == "" {
		return ErrUnavailable
	}
	if out != nil {
		*out = version
	}
	return nil
}
