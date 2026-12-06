package tracking

import (
	"encoding/json"
	"fmt"
	"time"
)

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
	rows, err := pageRecords(r, projectNoteLiveLinkKind, RecordQuery{Owners: []string{project.Owner}, Content: version.NoteID, Limit: 102})
	if err != nil {
		return err
	}
	if len(rows) > 101 {
		return ErrQueryTooLarge
	}
	for _, row := range rows {
		var link projectNoteLiveLink
		if json.Unmarshal(row.Payload, &link) != nil || link.NoteID != version.NoteID || link.ShareID == "" {
			return ErrUnavailable
		}
		_, shareRecord, shareErr := projectNoteShareByID(r, project.Owner, link.ShareID)
		if shareErr != nil || !shareRecord.Live || shareRecord.NoteID != version.NoteID || shareRecord.ProjectID != project.ID || shareRecord.Revoked || !now.Before(shareRecord.ExpiresAt) {
			continue
		}
		link.VersionID = version.ID
		row.Payload = marshal(link)
		if err = r.Put(row); err != nil {
			return err
		}
	}
	return nil
}

func projectNoteHasActiveLiveShare(r Repository, project ProjectNoteProject, noteID string, now time.Time) (bool, error) {
	rows, err := pageRecords(r, projectNoteLiveLinkKind, RecordQuery{Owners: []string{project.Owner}, Content: noteID, Limit: 102})
	if err != nil {
		return false, err
	}
	if len(rows) > 101 {
		return false, ErrQueryTooLarge
	}
	for _, row := range rows {
		var link projectNoteLiveLink
		if json.Unmarshal(row.Payload, &link) != nil || link.NoteID != noteID || link.ShareID == "" {
			continue
		}
		_, shareRecord, shareErr := projectNoteShareByID(r, project.Owner, link.ShareID)
		if shareErr != nil || !shareRecord.Live || shareRecord.NoteID != noteID || shareRecord.ProjectID != project.ID || shareRecord.Revoked || !now.Before(shareRecord.ExpiresAt) {
			continue
		}
		return true, nil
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
	rows, err := pageRecords(r, projectNoteVersionKind, RecordQuery{Owners: []string{project.Owner}, Sessions: []string{project.ID}, Content: noteID, Limit: 102})
	if err != nil {
		return ProjectNoteVersion{}, err
	}
	if len(rows) == 0 {
		return ProjectNoteVersion{}, fail(404, "项目笔记版本不存在")
	}
	if len(rows) > 101 {
		return ProjectNoteVersion{}, ErrQueryTooLarge
	}
	var latest ProjectNoteVersion
	for _, row := range rows {
		var version ProjectNoteVersion
		if err = json.Unmarshal(row.Payload, &version); err != nil || version.ProjectID != project.ID || version.NoteID != noteID {
			return ProjectNoteVersion{}, ErrUnavailable
		}
		if latest.ID == "" || version.Revision > latest.Revision {
			latest = version
		}
	}
	return latest, nil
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
	return out, nil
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
