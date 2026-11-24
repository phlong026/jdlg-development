package tracking

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func bulkInvitationFixture(t *testing.T) (*Service, Scope, ProjectNoteProject) {
	t.Helper()
	s, scope, _ := projectNoteFixture(t)
	project, err := s.ProjectNoteCreateProject(t.Context(), scope, ProjectNoteProjectInput{Name: "批量撤邀请", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	return s, scope, project
}

func createBulkTestInvitation(t *testing.T, s *Service, scope Scope, projectID, key string, expiry time.Time) ProjectNoteInvitation {
	t.Helper()
	invitation, err := s.ProjectNoteCreateInvitation(t.Context(), scope, projectID, expiry, key)
	if err != nil {
		t.Fatal(err)
	}
	return invitation
}

func TestProjectInvitationBulkRevokeCoversMoreThan100AndOlderActiveLinks(t *testing.T) {
	s, scope, project := bulkInvitationFixture(t)
	now := s.Now()
	active := make([]ProjectNoteInvitation, 0, 101)
	for i := 0; i < 101; i++ {
		active = append(active, createBulkTestInvitation(t, s, scope, project.ID, fmt.Sprintf("bulk-active-%03d", i), now.Add(4*time.Hour)))
	}
	expired := createBulkTestInvitation(t, s, scope, project.ID, "bulk-expired-link", now.Add(time.Minute))
	if _, err := s.ProjectNoteApplyInvitation(t.Context(), active[0].Token, 101, "bulk-existing-member"); err != nil {
		t.Fatal(err)
	}
	otherProject, err := s.ProjectNoteCreateProject(t.Context(), scope, ProjectNoteProjectInput{Name: "另一个项目", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	other := createBulkTestInvitation(t, s, scope, otherProject.ID, "bulk-other-project", now.Add(4*time.Hour))
	now = now.Add(time.Hour)
	s.Now = func() time.Time { return now }
	for i := 0; i < 105; i++ {
		invitation := createBulkTestInvitation(t, s, scope, project.ID, fmt.Sprintf("bulk-revoked-%03d", i), now.Add(time.Hour))
		if err = s.ProjectNoteRevokeInvitation(t.Context(), scope, project.ID, invitation.ID); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := s.ProjectNoteListInvitations(t.Context(), scope, project.ID)
	if err != nil || len(listed) != 100 {
		t.Fatalf("recent revoked rows hid old active invitations: count=%d err=%v", len(listed), err)
	}
	activeIDs := map[string]bool{}
	for _, invitation := range active {
		activeIDs[invitation.ID] = true
	}
	for _, invitation := range listed {
		if !activeIDs[invitation.ID] {
			t.Fatalf("list included an inactive invitation: %+v", invitation)
		}
	}
	count, err := s.ProjectNoteRevokeAllInvitations(t.Context(), scope, project.ID)
	if err != nil || count != 101 {
		t.Fatalf("bulk result = %d, %v; want 101", count, err)
	}
	for _, invitation := range active {
		_, err = s.ProjectNoteReadInvitation(t.Context(), invitation.Token, 102)
		projectInvitationStatus(t, err, 404)
	}
	if count, err = s.ProjectNoteRevokeAllInvitations(t.Context(), scope, project.ID); err != nil || count != 0 {
		t.Fatalf("idempotent repeat = %d, %v", count, err)
	}
	if _, err = s.ProjectNoteReadInvitation(t.Context(), other.Token, 102); err != nil {
		t.Fatal("another project's invitation was revoked:", err)
	}
	if err = s.readTransaction(t.Context(), func(r Repository) error {
		stored, err := decode[projectNoteInvitationRecord](r, projectNoteInvitationKind, hash(expired.Token))
		if err != nil || stored.Revoked {
			t.Fatalf("expired invitation was rewritten: %+v, %v", stored, err)
		}
		_, err = projectNoteLoadMember(r, project.ID, 101)
		return err
	}); err != nil {
		t.Fatal("revoking invitations removed an existing membership:", err)
	}
}

func TestProjectInvitationBulkRevokeEnforcesCurrentProjectAndTenantScope(t *testing.T) {
	s, scope, project := bulkInvitationFixture(t)
	invitation := createBulkTestInvitation(t, s, scope, project.ID, "bulk-scope-invitation", s.Now().Add(time.Hour))
	for _, change := range []func(*Scope){
		func(s *Scope) { s.Actor = 8 }, func(s *Scope) { s.Tenant = "another-tenant" },
		func(s *Scope) { s.Owners = []string{"owner-b"} }, func(s *Scope) { s.Manage = false },
	} {
		wrong := scope
		change(&wrong)
		if count, err := s.ProjectNoteRevokeAllInvitations(t.Context(), wrong, project.ID); err == nil || count != 0 {
			t.Fatalf("unauthorized revoke succeeded: %d, %v", count, err)
		}
	}
	if _, err := s.ProjectNoteReadInvitation(t.Context(), invitation.Token, 101); err != nil {
		t.Fatal("denied revocations changed invitation:", err)
	}
	if _, err := s.ProjectNoteDeleteProject(t.Context(), scope, project.ID, project.Revision); err != nil {
		t.Fatal(err)
	}
	_, err := s.ProjectNoteRevokeAllInvitations(t.Context(), scope, project.ID)
	projectInvitationStatus(t, err, 404)
}

type bulkInvitationFailStore struct{ Store }
type bulkInvitationFailRepo struct {
	Repository
	writes int
}

func (s bulkInvitationFailStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.Store.Transaction(ctx, tenant, func(r Repository) error { return fn(&bulkInvitationFailRepo{Repository: r}) })
}
func (r *bulkInvitationFailRepo) Put(row Record) error {
	if row.Kind == projectNoteInvitationKind {
		r.writes++
		if r.writes == 2 {
			return errors.New("invitation write failed")
		}
	}
	return r.Repository.Put(row)
}

func TestProjectInvitationBulkRevokeRollsBackEveryInvitationOnWriteFailure(t *testing.T) {
	s, scope, project := bulkInvitationFixture(t)
	var invitations []ProjectNoteInvitation
	for i := 0; i < 3; i++ {
		invitations = append(invitations, createBulkTestInvitation(t, s, scope, project.ID, fmt.Sprintf("bulk-rollback-%03d", i), s.Now().Add(time.Hour)))
	}
	store := s.Store
	s.Store = bulkInvitationFailStore{Store: store}
	if count, err := s.ProjectNoteRevokeAllInvitations(t.Context(), scope, project.ID); err == nil || count != 0 {
		t.Fatalf("partial bulk revocation reported success: %d, %v", count, err)
	}
	s.Store = store
	for _, invitation := range invitations {
		if _, err := s.ProjectNoteReadInvitation(t.Context(), invitation.Token, 101); err != nil {
			t.Fatal("failed batch partially revoked a token:", err)
		}
	}
}

func TestProjectInvitationBulkRevokeBudgetFailureDoesNotPartiallyCommit(t *testing.T) {
	s, scope, project := bulkInvitationFixture(t)
	now := s.Now()
	if err := s.transaction(t.Context(), func(r Repository) error {
		for i := 0; i <= maxQueryRecords; i++ {
			id := fmt.Sprintf("bulk-budget-%05d", i)
			invitation := projectNoteInvitationRecord{ProjectNoteInvitation: ProjectNoteInvitation{ID: id, ProjectID: project.ID, DesignerID: scope.Actor, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, TokenHash: id}
			if err := r.Put(projectNoteRecord(projectNoteInvitationKind, id, project.Owner, now, invitation, projectNoteActorKey(scope.Actor), project.ID, project.ID, id)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	count, err := s.ProjectNoteRevokeAllInvitations(t.Context(), scope, project.ID)
	if !errors.Is(err, ErrQueryTooLarge) || count != 0 {
		t.Fatalf("oversized batch = %d, %v", count, err)
	}
	if err = s.readTransaction(t.Context(), func(r Repository) error {
		rows, err := r.List(projectNoteInvitationKind)
		if err != nil {
			return err
		}
		for _, row := range rows {
			invitation, err := decode[projectNoteInvitationRecord](r, row.Kind, row.ID)
			if err != nil || invitation.Revoked {
				t.Fatalf("budget failure partially changed invitation: %+v, %v", invitation, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestProjectInvitationActiveFilterUsesExactExpiryBeforeLimit(t *testing.T) {
	base := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		now, expiry time.Time
		active      bool
	}{
		{base, base.Add(time.Nanosecond), true},
		{base.Add(time.Nanosecond), base, false},
		{base.Add(time.Nanosecond), base.Add(time.Nanosecond), false},
		{base.Add(999999999 * time.Nanosecond), base.Add(time.Second), true},
	} {
		payload := ProjectNoteInvitation{ExpiresAt: tc.expiry}
		row := record(projectNoteInvitationKind, "expiry-boundary", "owner-a", base, payload)
		row.Session = "project-a"
		query := RecordQuery{Owners: []string{"owner-a"}, Sessions: []string{"project-a"}, ProjectNoteActiveInvitationsAt: tc.now, Limit: 100}
		got, err := matchesRecordQuery(reviewStore{}, row, query)
		if err != nil || got != tc.active {
			t.Fatalf("expiry %s at %s = %v, %v", tc.expiry, tc.now, got, err)
		}
		sql, args := buildScopedQuery("tenant-a", projectNoteInvitationKind, query, 1000)
		for _, clause := range []string{"r.tenant_id=?", "r.owner_id IN", "r.session_id IN", "$.revoked", "$.expires_at", "RPAD(", "LIMIT ?"} {
			if !strings.Contains(sql, clause) {
				t.Fatalf("active invitation SQL missing %s: %s", clause, sql)
			}
		}
		if args[len(args)-2] != tc.now.UTC().Format("2006-01-02T15:04:05.000000000") || args[len(args)-1] != 100 {
			t.Fatalf("expiry/limit arguments = %v", args)
		}
	}
}
