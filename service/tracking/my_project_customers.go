package tracking

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

const myProjectActivityLimit = 100

// Only metadata goes into the unified customer timeline. Private正文, feedback
// text, media IDs and share credentials stay behind the project API.
type MyProjectCustomerActivity struct {
	Source      string    `json:"view_source,omitempty"`
	ID          string    `json:"activity_id"`
	ProjectID   string    `json:"project_id"`
	ProjectName string    `json:"project_name"`
	Title       string    `json:"title,omitempty"`
	VersionID   string    `json:"version_id,omitempty"`
	Revision    int       `json:"revision,omitempty"`
	Kind        string    `json:"kind"`
	At          time.Time `json:"occurred_at"`
}

func emptyMyCustomerAccumulator() *myVisitorAccumulator {
	return &myVisitorAccumulator{sessions: map[string]bool{}, shares: map[string]bool{}, contents: map[string]bool{}, entries: map[string]*MyVisitEntry{}, entryCovered: map[string][]interval{}}
}

func (s *Service) projectReadActivities(ctx context.Context, r Repository, scope Scope, actor int64, f Filter, detail bool) (map[string][]MyProjectCustomerActivity, bool, error) {
	if f.Route != "" || f.Content != "" || f.ContentVersion != 0 || f.Channel != "" && f.Channel != "all" && f.Channel != "project" {
		return nil, false, nil
	}
	if !detail {
		return s.myProjectCustomerActivitiesForKinds(ctx, r, scope, actor, f, []string{projectNoteViewKind})
	}
	return s.myProjectCustomerActivitiesForKinds(ctx, r, scope, actor, f, []string{projectNoteViewKind, projectNoteOpenKind, projectNoteFeedbackKind, projectNoteConfirmKind})
}

func projectActivityQuery(scope Scope, actor int64, f Filter, limit int) RecordQuery {
	q := RecordQuery{ProjectDesigner: actor, Owners: permittedOwners(scope, f.Owner), AtFrom: f.Start, AtBefore: f.End, AtThrough: f.AsOf, Descending: true, Limit: limit}
	if f.Visitor != "" {
		q.VisitorKeys = []string{f.Visitor}
		q.ExactVisitors = true
	}
	return q
}

// The read cursor advances over scanned rows, even if a page consists entirely
// of late, deleted or revoked views. The extra row belongs to the next page.
func (s *Service) projectVisitPage(ctx context.Context, r Repository, scope Scope, actor int64, f Filter, beforeAt time.Time, beforeID string, limit int) (map[string][]MyProjectCustomerActivity, []Record, bool, error) {
	if s.IsContentOperator == nil || limit <= 0 {
		return nil, nil, false, nil
	}
	q := projectActivityQuery(scope, actor, f, limit+1)
	q.BeforeAt, q.BeforeID = beforeAt, beforeID
	rows, err := pageRecords(r, projectNoteViewKind, q)
	if err != nil {
		return nil, nil, false, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	visible, err := s.visibleProjectActivities(ctx, r, scope, actor, f, rows)
	if err != nil {
		return nil, nil, false, err
	}
	return visible, rows, more, nil
}

// Client display time determines order. A late receipt must not consume a
// slot or shift page two of a snapshot taken before that receipt arrived.
func projectActivityPage(r Repository, kind string, q RecordQuery) ([]Record, error) {
	if kind != projectNoteViewKind {
		return pageRecords(r, kind, q)
	}
	var rows []Record
	for len(rows) < q.Limit {
		page, err := pageRecords(r, kind, q)
		if err != nil {
			return nil, err
		}
		for _, row := range page {
			var view struct {
				Received time.Time `json:"received_at"`
			}
			if json.Unmarshal(row.Payload, &view) != nil {
				return nil, ErrUnavailable
			}
			if !view.Received.After(q.AtThrough) {
				rows = append(rows, row)
				if len(rows) == q.Limit {
					break
				}
			}
		}
		if len(page) < q.Limit {
			break
		}
		last := page[len(page)-1]
		q.BeforeAt, q.BeforeID = last.At, last.ID
	}
	return rows, nil
}

func (s *Service) myProjectCustomerActivitiesForKinds(ctx context.Context, r Repository, scope Scope, actor int64, f Filter, kinds []string) (map[string][]MyProjectCustomerActivity, bool, error) {
	if s.IsContentOperator == nil {
		return map[string][]MyProjectCustomerActivity{}, false, nil
	}
	q := projectActivityQuery(scope, actor, f, myProjectActivityLimit+1)
	var records []Record
	truncated := false
	for _, kind := range kinds {
		rows, err := projectActivityPage(r, kind, q)
		if err != nil {
			return nil, false, err
		}
		if len(rows) > myProjectActivityLimit {
			truncated = true
			rows = rows[:myProjectActivityLimit]
		}
		records = append(records, rows...)
	}
	out, err := s.visibleProjectActivities(ctx, r, scope, actor, f, records)
	if err != nil {
		return nil, false, err
	}
	if len(kinds) > 1 {
		for key := range out {
			sort.Slice(out[key], func(i, j int) bool {
				a, b := out[key][i], out[key][j]
				if a.At.Equal(b.At) {
					return a.ID < b.ID
				}
				return a.At.After(b.At)
			})
		}
	}
	return out, truncated, nil
}

func (s *Service) visibleProjectActivities(ctx context.Context, r Repository, scope Scope, actor int64, f Filter, rows []Record) (map[string][]MyProjectCustomerActivity, error) {
	out := map[string][]MyProjectCustomerActivity{}
	type candidate struct {
		activity       MyProjectCustomerActivity
		owner, visitor string
	}
	var candidates []candidate
	var ids []string
	for _, row := range rows {
		if strings.HasPrefix(row.ID, "request:") {
			continue
		}
		var fact struct {
			Received  time.Time `json:"received_at"`
			Source    string    `json:"view_source"`
			ProjectID string    `json:"project_id"`
			Actor     int64     `json:"actor_id"`
			Confirmer int64     `json:"confirmer_id"`
			Title     string    `json:"title"`
			VersionID string    `json:"version_id"`
			Revision  int       `json:"revision"`
		}
		if json.Unmarshal(row.Payload, &fact) != nil {
			return nil, ErrUnavailable
		}
		if row.Kind == projectNoteViewKind && fact.Received.After(f.AsOf) {
			continue
		}
		customer := fact.Actor
		if row.Kind == projectNoteConfirmKind {
			customer = fact.Confirmer
		}
		key := projectNoteActorKey(customer)
		if customer <= 0 || customer == actor || fact.ProjectID == "" || row.Visitor != key {
			continue
		}
		ids = append(ids, fact.ProjectID)
		activity := MyProjectCustomerActivity{Source: fact.Source, ID: row.ID, ProjectID: fact.ProjectID, Title: fact.Title, VersionID: fact.VersionID, Revision: fact.Revision, Kind: row.Kind, At: row.At}
		candidates = append(candidates, candidate{activity: activity, owner: row.Owner, visitor: key})
	}
	if len(ids) == 0 {
		return out, nil
	}
	// Batch both lookups inside this read transaction. A project name must
	// only be attached after checking current ownership, grant and deletion.
	ids = uniqueSorted(ids)
	records, err := scopedRecords(r, projectNoteProjectKind, RecordQuery{IDs: ids, Owners: permittedOwners(scope, f.Owner)})
	if err != nil {
		return nil, err
	}
	projects := make(map[string]ProjectNoteProject, len(records))
	for _, row := range records {
		var project ProjectNoteProject
		if json.Unmarshal(row.Payload, &project) != nil || project.ID != row.ID {
			return nil, ErrUnavailable
		}
		if project.DesignerID == actor && project.Owner == row.Owner && scope.Allows(row.Owner) {
			projects[row.ID] = project
		}
	}
	deletions, err := scopedRecords(r, projectNoteProjectDeletionKind, RecordQuery{IDs: ids})
	if err != nil {
		return nil, err
	}
	for _, row := range deletions {
		var deletion ProjectNoteProjectDeletion
		if json.Unmarshal(row.Payload, &deletion) != nil || !deletion.validFor(row.ID) {
			return nil, ErrUnavailable
		}
		delete(projects, row.ID)
	}
	grants := map[string]bool{}
	for _, item := range candidates {
		project, ok := projects[item.activity.ProjectID]
		if !ok || project.Owner != item.owner {
			continue
		}
		if _, checked := grants[project.Owner]; !checked {
			err := s.projectNoteGrant(ctx, r, project)
			if err != nil && !projectNoteMissing(err) {
				return nil, err
			}
			grants[project.Owner] = err == nil
		}
		if grants[project.Owner] {
			item.activity.ProjectName = project.Name
			out[item.visitor] = append(out[item.visitor], item.activity)
		}
	}
	// Query tombstones once for the small, already authorized set of
	// accounts. Apply them before any counts, profiles or cards are built.
	if len(out) > 0 {
		keys := make([]string, 0, len(out))
		for k := range out {
			keys = append(keys, k)
		}
		removed, err := scopedRecords(r, "deletion", RecordQuery{IDs: keys})
		if err != nil {
			return nil, err
		}
		for _, row := range removed {
			delete(out, row.ID)
		}
	}
	return out, nil
}

func includeProjectCustomers(aggregates map[string]*myVisitorAccumulator, activities map[string][]MyProjectCustomerActivity) {
	for key, items := range activities {
		for _, item := range items {
			if item.Kind != projectNoteViewKind {
				continue
			}
			a := aggregates[key]
			if a == nil {
				a = emptyMyCustomerAccumulator()
				aggregates[key] = a
			}
			a.projectViews++
			if a.first.IsZero() || item.At.Before(a.first) {
				a.first = item.At
			}
			if item.At.After(a.last) {
				a.last = item.At
			}
		}
	}
}
