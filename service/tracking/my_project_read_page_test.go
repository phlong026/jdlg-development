package tracking

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestProjectVisitPageContinuesPastSummaryCapAtSameTimestamp(t *testing.T) {
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	f := Filter{Start: now.AddDate(0, 0, -7), End: now, AsOf: now}
	at := now.Add(-time.Minute)
	project := ProjectNoteProject{ID: "project-first", Owner: "one", DesignerID: scope.Actor, Name: "项目"}
	rows.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, at, project, "u:100", "", project.ID, ""))
	const numViews, limit = 120, 20
	for i := 0; i < numViews; i++ {
		id := fmt.Sprintf("view-%03d", i)
		v := ProjectNoteViewFact{ID: id, ProjectID: project.ID, ActorID: 101, Source: "project", ViewedAt: at, Recorded: true}
		rows.Put(projectNoteRecord(projectNoteViewKind, id, project.Owner, at, v, "u:101", "", "", ""))
	}
	summary, truncated, err := s.projectReadActivities(t.Context(), rows, scope, scope.Actor, f, false)
	if err != nil || !truncated || len(summary["u:101"]) != myProjectActivityLimit {
		t.Fatalf("unexpected summary: %d truncated=%v err=%v", len(summary["u:101"]), truncated, err)
	}
	var before Record
	for i := 0; i < numViews; i += limit {
		visible, raw, more, err := s.projectVisitPage(t.Context(), rows, scope, scope.Actor, f, before.At, before.ID, limit)
		visits := visible["u:101"]
		if err != nil || len(raw) != limit || len(visits) != limit || more != (i+limit < numViews) {
			t.Fatalf("offset %d: raw=%d visible=%d more=%v err=%v", i, len(raw), len(visits), more, err)
		}
		for j, row := range raw {
			want := fmt.Sprintf("view-%03d", numViews-i-j-1)
			if row.ID != want || visits[j].ID != want || visits[j].ProjectName != project.Name {
				t.Fatalf("offset %d: got %q/%q, want %q", i+j, row.ID, visits[j].ID, want)
			}
		}
		before = raw[len(raw)-1]
	}
}

func TestProjectVisitPageAdvancesPastHiddenRowsAndRechecksGrants(t *testing.T) {
	s, rows, scope, now := visitsFixture(t)
	scope.Actor = 100
	f := Filter{Start: now.AddDate(0, 0, -7), End: now, AsOf: now}
	for _, project := range []ProjectNoteProject{
		{ID: "owned", Owner: "one", DesignerID: 100, Name: "项目"},
		{ID: "deleted", Owner: "one", DesignerID: 100, Name: "已删除"},
		{ID: "colleague", Owner: "one", DesignerID: 102, Name: "同事项目"},
	} {
		rows.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, now, project, projectNoteActorKey(project.DesignerID), "", project.ID, ""))
	}
	put := func(id, project string, visitor int64, at, received time.Time) {
		v := ProjectNoteViewFact{ID: id, ProjectID: project, ActorID: visitor, Source: "project", ViewedAt: at, ReceivedAt: received, Recorded: true}
		rows.Put(projectNoteRecord(projectNoteViewKind, id, "one", at, v, projectNoteActorKey(visitor), "", "", ""))
	}
	put("past-end", "owned", 101, f.End, now)
	put("before-start", "owned", 101, f.Start.Add(-time.Second), f.Start)
	put("other", "colleague", 101, now.Add(-time.Second), now)
	put("late", "owned", 101, now.Add(-2*time.Second), now.Add(time.Second))
	put("gone", "deleted", 101, now.Add(-3*time.Second), now)
	put("forgotten", "owned", 103, now.Add(-4*time.Second), now)
	put("eligible", "owned", 101, f.Start, now)
	deletion := ProjectNoteProjectDeletion{ProjectID: "deleted", Revision: 2, DeletedBy: scope.Actor, DeletedAt: now}
	rows.Put(projectNoteRecord(projectNoteProjectDeletionKind, "deleted", "one", now, deletion, "u:100", "", "deleted", ""))
	rows.Put(record("deletion", "u:103", "one", now, map[string]any{}))
	visible, raw, more, err := s.projectVisitPage(t.Context(), rows, scope, scope.Actor, f, time.Time{}, "", 2)
	if err != nil || len(visible) != 0 || len(raw) != 2 || raw[0].ID != "late" || raw[1].ID != "gone" || !more {
		t.Fatalf("hidden first page: visible=%v raw=%d more=%v err=%v", visible, len(raw), more, err)
	}
	before := raw[1]
	visible, raw, more, err = s.projectVisitPage(t.Context(), rows, scope, scope.Actor, f, before.At, before.ID, 2)
	if err != nil || len(visible) != 1 || len(visible["u:101"]) != 1 || visible["u:101"][0].ID != "eligible" || len(raw) != 2 || more {
		t.Fatalf("last page: visible=%v raw=%d more=%v err=%v", visible, len(raw), more, err)
	}
	s.IsContentOperator = func(context.Context, int64, string) (bool, error) { return false, nil }
	visible, _, _, err = s.projectVisitPage(t.Context(), rows, scope, scope.Actor, f, before.At, before.ID, 2)
	if err != nil || len(visible) != 0 {
		t.Fatalf("after revocation: visible=%v err=%v", visible, err)
	}
}
