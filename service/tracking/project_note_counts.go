package tracking

import "encoding/json"

type projectNoteCounts struct {
	Deliveries, Feedbacks, Members int64
}

type projectNoteCounter interface {
	CountProjectNotes(owner, projectID string) (projectNoteCounts, error)
}

func projectNoteCountsFor(r Repository, owner, projectID string) (projectNoteCounts, error) {
	if counter, ok := r.(projectNoteCounter); ok {
		return counter.CountProjectNotes(owner, projectID)
	}
	return projectNoteCountsFromRecords(r, owner, projectID)
}

// CountProjectNotes preserves the SQL aggregate capability through the query
// budget wrapper. Repositories without it must calculate scoped totals rather
// than returning an invented zero or using the first detail page.
func (r *queryRepository) CountProjectNotes(owner, projectID string) (projectNoteCounts, error) {
	if r.budget.err != nil {
		return projectNoteCounts{}, r.budget.err
	}
	if counter, ok := r.Repository.(projectNoteCounter); ok {
		return counter.CountProjectNotes(owner, projectID)
	}
	return projectNoteCountsFromRecords(r, owner, projectID)
}

func projectNoteCountsFromRecords(r Repository, owner, projectID string) (projectNoteCounts, error) {
	var out projectNoteCounts
	for _, metric := range []struct {
		kind, flag string
		want       bool
		count      *int64
	}{
		{projectPackageDeliveryKind, "revoked", false, &out.Deliveries},
		{projectNoteFeedbackKind, "resolved", false, &out.Feedbacks},
		{projectNoteMemberKind, "active", true, &out.Members},
	} {
		rows, err := scopedRecords(r, metric.kind, RecordQuery{Owners: []string{owner}, Sessions: []string{projectID}})
		if err != nil {
			return projectNoteCounts{}, err
		}
		for _, row := range rows {
			var fields map[string]json.RawMessage
			if json.Unmarshal(row.Payload, &fields) != nil {
				return projectNoteCounts{}, ErrUnavailable
			}
			flag := false
			if raw, exists := fields[metric.flag]; exists && json.Unmarshal(raw, &flag) != nil {
				return projectNoteCounts{}, ErrUnavailable
			}
			if flag == metric.want {
				*metric.count++
			}
		}
	}
	return out, nil
}

// The WHERE clause binds the tenant, owner and exact project before evaluating
// flags; tracking_session / tracking_session_time keep this an indexed project
// aggregate. No note bodies or unbounded tenant record list enter Go memory.
// Missing/null boolean fields retain Go JSON's false default. Any other JSON
// type fails the query instead of making the SQL and memory adapters disagree.
const projectNoteCountsSQL = `SELECT
 COALESCE(SUM(kind='project_package_delivery' AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(payload,'$.revoked')),'false')<>'true'),0),
 COALESCE(SUM(kind='note_feedback' AND COALESCE(JSON_UNQUOTE(JSON_EXTRACT(payload,'$.resolved')),'false')<>'true'),0),
 COALESCE(SUM(kind='note_member' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.active'))='true'),0),
 COALESCE(SUM(JSON_TYPE(payload) NOT IN ('OBJECT','NULL') OR CASE kind
   WHEN 'project_package_delivery' THEN COALESCE(JSON_TYPE(JSON_EXTRACT(payload,'$.revoked')),'NULL') NOT IN ('BOOLEAN','NULL')
   WHEN 'note_feedback' THEN COALESCE(JSON_TYPE(JSON_EXTRACT(payload,'$.resolved')),'NULL') NOT IN ('BOOLEAN','NULL')
   WHEN 'note_member' THEN COALESCE(JSON_TYPE(JSON_EXTRACT(payload,'$.active')),'NULL') NOT IN ('BOOLEAN','NULL')
   ELSE FALSE END),0)
 FROM tracking_records
 WHERE tenant_id=? AND owner_id=? AND session_id=?
 AND kind IN ('project_package_delivery','note_feedback','note_member')`

func (r *sqlRepo) CountProjectNotes(owner, projectID string) (projectNoteCounts, error) {
	var out projectNoteCounts
	if r.budget.err != nil {
		return out, r.budget.err
	}
	var invalid int64
	err := r.tx.QueryRowContext(r.ctx, projectNoteCountsSQL, r.tenant, owner, projectID).Scan(&out.Deliveries, &out.Feedbacks, &out.Members, &invalid)
	if err != nil {
		return projectNoteCounts{}, err
	}
	if invalid != 0 {
		return projectNoteCounts{}, ErrUnavailable
	}
	return out, nil
}
