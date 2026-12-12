package tracking

import (
	"context"
	"encoding/json"
	"errors"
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
	if f.Route != "" || f.Content != "" || f.ContentVersion != 0 || f.Channel != "" && f.Channel != "all" {
		return nil, false, nil
	}
	if !detail {
		return s.myProjectCustomerActivitiesForKinds(ctx, r, scope, actor, f, []string{projectNoteViewKind})
	}
	return s.myProjectCustomerActivitiesForKinds(ctx, r, scope, actor, f, []string{projectNoteViewKind, projectNoteOpenKind, projectNoteFeedbackKind, projectNoteConfirmKind})
}

func (s *Service) myProjectCustomerActivitiesForKinds(ctx context.Context, r Repository, scope Scope, actor int64, f Filter, kinds []string) (map[string][]MyProjectCustomerActivity, bool, error) {
	out := map[string][]MyProjectCustomerActivity{}
	if s.IsContentOperator == nil {
		return out, false, nil
	} // Existing accounts with no project capability still see public traffic.
	projects := map[string]ProjectNoteProject{}
	denied := map[string]bool{}
	// The content grant depends on owner and designer. Both are fixed for
	// every project under this owner within the same read transaction.
	grants := map[string]bool{}
	truncated := false
	for _, kind := range kinds {
		query := RecordQuery{ProjectDesigner: actor, Owners: permittedOwners(scope, f.Owner), AtFrom: f.Start, AtBefore: f.End, AtThrough: f.AsOf, Descending: true, Limit: myProjectActivityLimit + 1}
		if f.Visitor != "" {
			query.VisitorKeys = []string{f.Visitor}
			query.ExactVisitors = true
		}
		rows, err := pageRecords(r, kind, query)
		if err != nil {
			return nil, false, err
		}
		if len(rows) > myProjectActivityLimit {
			truncated = true
			rows = rows[:myProjectActivityLimit]
		}
		for _, row := range rows {
			if strings.HasPrefix(row.ID, "request:") {
				continue
			}
			var fact struct {
				Source    string `json:"view_source"`
				ProjectID string `json:"project_id"`
				Actor     int64  `json:"actor_id"`
				Confirmer int64  `json:"confirmer_id"`
				Title     string `json:"title"`
				VersionID string `json:"version_id"`
				Revision  int    `json:"revision"`
			}
			if json.Unmarshal(row.Payload, &fact) != nil {
				return nil, false, ErrUnavailable
			}
			customer := fact.Actor
			if kind == projectNoteConfirmKind {
				customer = fact.Confirmer
			}
			if customer <= 0 || customer == actor || fact.ProjectID == "" || denied[fact.ProjectID] {
				continue
			}
			project, found := projects[fact.ProjectID]
			if !found {
				project, err = projectNoteLoadProject(r, fact.ProjectID)
				if err != nil {
					var te *Error
					if errors.As(err, &te) && te.Status == 404 {
						denied[fact.ProjectID] = true
						continue
					}
					return nil, false, err
				}
				if project.DesignerID != actor || project.Owner != row.Owner || !scope.Allows(project.Owner) {
					denied[fact.ProjectID] = true
					continue
				}
				if _, checked := grants[project.Owner]; !checked {
					err = s.projectNoteGrant(ctx, r, project)
					if err != nil && !projectNoteMissing(err) {
						return nil, false, err
					}
					grants[project.Owner] = err == nil
				}
				if !grants[project.Owner] {
					denied[fact.ProjectID] = true
					continue
				}
				projects[fact.ProjectID] = project
			}
			key := projectNoteActorKey(customer)
			if row.Visitor != key || project.Owner != row.Owner {
				continue
			}
			out[key] = append(out[key], MyProjectCustomerActivity{Source: fact.Source, ID: row.ID, ProjectID: project.ID, ProjectName: project.Name, Title: fact.Title, VersionID: fact.VersionID, Revision: fact.Revision, Kind: kind, At: row.At})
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
			return nil, false, err
		}
		for _, row := range removed {
			delete(out, row.ID)
		}
	}
	if len(kinds) == 1 {
		return out, truncated, nil
	}
	for key := range out {
		sort.Slice(out[key], func(i, j int) bool {
			a, b := out[key][i], out[key][j]
			if a.At.Equal(b.At) {
				return a.ID < b.ID
			}
			return a.At.After(b.At)
		})
	}
	return out, truncated, nil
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
