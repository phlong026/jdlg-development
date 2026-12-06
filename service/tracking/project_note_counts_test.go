package tracking

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func requireProjectNoteCounts(t *testing.T, s *Service, scope Scope, projectID string, want projectNoteCounts) ProjectNoteProjectDetail {
	t.Helper()
	detail, err := s.ProjectNoteGetProjectDetail(context.Background(), scope, projectID)
	got := projectNoteCounts{detail.PackageDeliveryCount, detail.UnresolvedFeedbackCount, detail.ActiveMemberCount}
	if err != nil || got != want {
		t.Fatalf("project totals = %+v, %v; want %+v", got, err, want)
	}
	return detail
}

func publishCountTestPackage(t *testing.T, s *Service, scope Scope, draft ProjectPackageDraft) (ProjectPackageDelivery, ProjectPackagePublishInput) {
	t.Helper()
	ctx := context.Background()
	preview, err := s.ProjectPackagePreview(ctx, scope, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	input := ProjectPackagePublishInput{PackageID: draft.ID, ExpectedRevision: draft.Revision, PreviewSignature: preview.Signature, ExpiresAt: s.Now().Add(time.Hour), IdempotencyKey: "summary-package-publish"}
	delivery, err := s.ProjectPackagePublish(ctx, scope, input)
	if err != nil {
		t.Fatal(err)
	}
	return delivery, input
}

func TestProjectNoteCountsMeasureActualUnrevokedPackageDeliveries(t *testing.T) {
	ctx := context.Background()
	s, scope, project, v1, v2 := projectPackageFixture(t)
	requireProjectNoteCounts(t, s, scope, project.ID, projectNoteCounts{Members: 2})
	draft, err := s.ProjectPackageSaveDraft(ctx, scope, ProjectPackageDraftInput{ProjectID: project.ID, VersionIDs: []string{v1.ID, v2.ID}, RecipientIDs: []int64{101, 102}, IdempotencyKey: "summary-package-draft"})
	if err != nil {
		t.Fatal(err)
	}
	// A saved draft is not a delivery, regardless of its items or recipients.
	requireProjectNoteCounts(t, s, scope, project.ID, projectNoteCounts{Members: 2})
	delivery, input := publishCountTestPackage(t, s, scope, draft)
	detail := requireProjectNoteCounts(t, s, scope, project.ID, projectNoteCounts{Deliveries: 1, Members: 2})
	if len(detail.Shares) != 0 {
		t.Fatalf("package-only fixture unexpectedly has %d single-note shares", len(detail.Shares))
	}
	if _, err = s.ProjectPackagePublish(ctx, scope, input); err != nil {
		t.Fatal(err)
	}
	requireProjectNoteCounts(t, s, scope, project.ID, projectNoteCounts{Deliveries: 1, Members: 2})
	if _, err = s.ProjectNoteCreateLiveShare(ctx, scope, v1.ID, s.Now().Add(time.Hour), "summary-single-share"); err != nil {
		t.Fatal(err)
	}
	requireProjectNoteCounts(t, s, scope, project.ID, projectNoteCounts{Deliveries: 1, Members: 2})
	other, _, _, _ := seedProjectNote(t, s, scope, 101)
	detail = requireProjectNoteCounts(t, s, scope, other.ID, projectNoteCounts{Members: 1})
	if len(detail.Shares) != 1 {
		t.Fatal("single-share-only fixture lost its share")
	}
	// A delivery remains part of the history after expiry. Explicit revocation
	// removes it from this count; the UI labels it as delivery occurrences.
	now := s.Now().Add(2 * time.Hour)
	s.Now = func() time.Time { return now }
	requireProjectNoteCounts(t, s, scope, project.ID, projectNoteCounts{Deliveries: 1, Members: 2})
	if err = s.ProjectPackageRevoke(ctx, scope, delivery.ID); err != nil {
		t.Fatal(err)
	}
	requireProjectNoteCounts(t, s, scope, project.ID, projectNoteCounts{Members: 2})
}

func TestProjectNoteCountsCoverFeedbackAndMembersBeyondTheDetailPage(t *testing.T) {
	ctx := context.Background()
	s, scope, project, v1, v2 := projectPackageFixture(t)
	share, err := s.ProjectNoteCreateLiveShare(ctx, scope, v1.ID, s.Now().Add(time.Hour), "summary-feedback-share")
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 65; i++ {
		feedback, err := s.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, share.Token, 101, "请调整这里", "", fmt.Sprintf("summary-feedback-%03d", i), &view.Version.ID)
		if err != nil {
			t.Fatal(err)
		}
		if i < 5 {
			if _, err = s.ProjectNoteResolveFeedback(ctx, scope, feedback.ID, "已处理", fmt.Sprintf("summary-resolve-%03d", i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	draft, err := s.ProjectPackageSaveDraft(ctx, scope, ProjectPackageDraftInput{ProjectID: project.ID, VersionIDs: []string{v2.ID}, RecipientIDs: []int64{101}, IdempotencyKey: "summary-feedback-package"})
	if err != nil {
		t.Fatal(err)
	}
	delivery, _ := publishCountTestPackage(t, s, scope, draft)
	if _, err = s.ProjectPackageAddFeedback(ctx, delivery.Token, 101, v2.ID, "资料包反馈", "", "summary-package-feedback"); err != nil {
		t.Fatal(err)
	}
	if err = s.ProjectNoteRevokeShare(ctx, scope, share.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.ProjectPackageRevoke(ctx, scope, delivery.ID); err != nil {
		t.Fatal(err)
	}
	for actor := int64(200); actor < 260; actor++ {
		if _, err = s.ProjectNoteInviteMember(ctx, scope, project.ID, actor); err != nil {
			t.Fatal(err)
		}
	}
	// Make the most recent detail page entirely inactive. The active total must
	// still include the 62 earlier memberships, not the zero active rows shown.
	now := s.Now().Add(time.Minute)
	s.Now = func() time.Time { return now }
	for actor := int64(300); actor < 355; actor++ {
		if _, err = s.ProjectNoteInviteMember(ctx, scope, project.ID, actor); err != nil {
			t.Fatal(err)
		}
		if err = s.ProjectNoteRevokeMember(ctx, scope, project.ID, actor); err != nil {
			t.Fatal(err)
		}
	}
	detail := requireProjectNoteCounts(t, s, scope, project.ID, projectNoteCounts{Feedbacks: 61, Members: 62})
	if len(detail.Feedbacks) != 50 || len(detail.Members) != 50 || !detail.Truncated.Feedbacks || !detail.Truncated.Members {
		t.Fatalf("bounded detail changed: feedbacks=%d members=%d truncated=%+v", len(detail.Feedbacks), len(detail.Members), detail.Truncated)
	}
	for _, member := range detail.Members {
		if member.Active {
			t.Fatal("fixture should have only inactive members on its latest page")
		}
	}
}

func countTestRecord(kind, id, owner, project, payload string) Record {
	return Record{Kind: kind, ID: id, Owner: owner, Session: project, Payload: []byte(payload)}
}

func TestProjectNoteCountsFallbackUsesOwnerAndProjectScope(t *testing.T) {
	rows := reviewStore{}
	for _, kind := range []string{projectPackageDeliveryKind, projectNoteFeedbackKind, projectNoteMemberKind} {
		for _, row := range []Record{
			countTestRecord(kind, "included", "owner-a", "project-a", `{"active":true,"resolved":false,"revoked":false}`),
			countTestRecord(kind, "excluded", "owner-a", "project-a", `{"active":false,"resolved":true,"revoked":true}`),
			countTestRecord(kind, "other-owner", "owner-b", "project-a", `broken`),
			countTestRecord(kind, "other-project", "owner-a", "project-b", `broken`),
		} {
			rows.Put(row)
		}
	}
	indexed := &indexedTestStore{rows: rows, t: t}
	for name, repo := range map[string]Repository{"memory": rows, "scoped-without-counter": indexedTestRepo{indexed}} {
		t.Run(name, func(t *testing.T) {
			got, err := projectNoteCountsFor(boundedQueryRepository(repo), "owner-a", "project-a")
			if err != nil || got != (projectNoteCounts{1, 1, 1}) {
				t.Fatalf("scoped totals = %+v, %v", got, err)
			}
		})
	}
	if len(indexed.calls) != 3 {
		t.Fatalf("aggregate fallback issued %d reads, want three scoped kinds", len(indexed.calls))
	}
	for _, call := range indexed.calls {
		if !reflect.DeepEqual(call.query.Owners, []string{"owner-a"}) || !reflect.DeepEqual(call.query.Sessions, []string{"project-a"}) || call.query.Limit != 0 {
			t.Fatalf("fallback narrowed or lost its scope: %+v", call)
		}
	}
}

type countErrorRepo struct {
	Repository
	err error
}

func (r countErrorRepo) ListScoped(string, RecordQuery) ([]Record, error) { return nil, r.err }

func TestProjectNoteCountsFallbackDoesNotInventTotalsOnInvalidOrFailedReads(t *testing.T) {
	for _, metric := range []struct {
		kind, flag string
		whenFalse  projectNoteCounts
		whenTrue   projectNoteCounts
	}{
		{projectPackageDeliveryKind, "revoked", projectNoteCounts{Deliveries: 1}, projectNoteCounts{}},
		{projectNoteFeedbackKind, "resolved", projectNoteCounts{Feedbacks: 1}, projectNoteCounts{}},
		{projectNoteMemberKind, "active", projectNoteCounts{}, projectNoteCounts{Members: 1}},
	} {
		for _, payload := range []string{`{}`, `null`, fmt.Sprintf(`{"%s":null}`, metric.flag), fmt.Sprintf(`{"%s":false}`, metric.flag), fmt.Sprintf(`{"%s":true}`, metric.flag)} {
			rows := reviewStore{}
			rows.Put(countTestRecord(metric.kind, "record", "owner-a", "project-a", payload))
			want := metric.whenFalse
			if strings.Contains(payload, ":true") {
				want = metric.whenTrue
			}
			got, err := projectNoteCountsFor(boundedQueryRepository(rows), "owner-a", "project-a")
			if err != nil || got != want {
				t.Fatalf("boolean/default %s %s = %+v, %v; want %+v", metric.kind, payload, got, err, want)
			}
		}
		for _, payload := range []string{`[]`, `true`, `broken`, fmt.Sprintf(`{"%s":"false"}`, metric.flag), fmt.Sprintf(`{"%s":0}`, metric.flag)} {
			rows := reviewStore{}
			rows.Put(countTestRecord(metric.kind, "record", "owner-a", "project-a", payload))
			if _, err := projectNoteCountsFor(boundedQueryRepository(rows), "owner-a", "project-a"); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("invalid flag %s %s returned %v", metric.kind, payload, err)
			}
		}
	}
	failure := errors.New("aggregate backend unavailable")
	if _, err := projectNoteCountsFor(boundedQueryRepository(countErrorRepo{Repository: reviewStore{}, err: failure}), "owner-a", "project-a"); !errors.Is(err, failure) {
		t.Fatalf("backend failure became an empty total: %v", err)
	}
	budgeted := boundedQueryRepository(reviewStore{}).(*queryRepository)
	budgeted.budget.reject()
	if _, err := projectNoteCountsFor(budgeted, "owner-a", "project-a"); !errors.Is(err, ErrQueryTooLarge) {
		t.Fatalf("read-budget failure became an empty total: %v", err)
	}
}

type projectCountSQLProbe struct {
	probeSQL
	args   []driver.NamedValue
	values []driver.Value
	err    error
}

type projectCountConnector struct{ p *projectCountSQLProbe }

func (c projectCountConnector) Connect(context.Context) (driver.Conn, error) {
	return projectCountConn{probeConn{&c.p.probeSQL}, c.p}, nil
}
func (c projectCountConnector) Driver() driver.Driver { return probeDriver{} }

type projectCountConn struct {
	probeConn
	counts *projectCountSQLProbe
}

func (c projectCountConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.counts.queries = append(c.counts.queries, query)
	c.counts.args = append([]driver.NamedValue(nil), args...)
	if c.counts.err != nil {
		return nil, c.counts.err
	}
	return &probeRows{columns: []string{"deliveries", "feedbacks", "members", "invalid"}, values: [][]driver.Value{c.counts.values}}, nil
}

func TestProjectNoteCountsSQLPreservesAggregateCapabilityAndTenantScope(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values []driver.Value
		err    error
		want   projectNoteCounts
	}{
		{"full totals", []driver.Value{int64(71), int64(82), int64(93), int64(0)}, nil, projectNoteCounts{71, 82, 93}},
		{"empty project", []driver.Value{int64(0), int64(0), int64(0), int64(0)}, nil, projectNoteCounts{}},
		{"invalid stored flag", []driver.Value{int64(1), int64(2), int64(3), int64(1)}, ErrUnavailable, projectNoteCounts{}},
		{"database failure", nil, errors.New("count query unavailable"), projectNoteCounts{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &projectCountSQLProbe{values: tc.values}
			if tc.values == nil {
				probe.err = tc.err
			}
			db := sql.OpenDB(projectCountConnector{probe})
			defer db.Close()
			err := NewSQLStore(db, 0, 0).ReadTransaction(context.Background(), "tenant-a", func(repo Repository) error {
				got, err := projectNoteCountsFor(boundedQueryRepository(repo), "owner-a", "project-a")
				if !errors.Is(err, tc.err) || got != tc.want {
					t.Fatalf("aggregate = %+v, %v; want %+v, %v", got, err, tc.want, tc.err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(probe.queries) != 1 || !strings.Contains(probe.queries[0], "WHERE tenant_id=? AND owner_id=? AND session_id=?") || strings.Contains(probe.queries[0], "LIMIT") {
				t.Fatalf("SQL path lost its single scoped full aggregate: %v", probe.queries)
			}
			if len(probe.args) != 3 || probe.args[0].Value != "tenant-a" || probe.args[1].Value != "owner-a" || probe.args[2].Value != "project-a" {
				t.Fatalf("SQL scope arguments = %+v", probe.args)
			}
		})
	}
}
