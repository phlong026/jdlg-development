package tracking

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestProjectFeedbackKeepsOneReviewAndSubmissionRolePerVersion(t *testing.T) {
	ctx := t.Context()
	s, designer, project, old, current := projectPackageFixture(t)
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	link, err := s.ProjectNoteCreateShare(ctx, designer, current.ID, s.Now().Add(time.Hour), "review-current")
	if err != nil {
		t.Fatal(err)
	}
	earlier, err := s.ProjectNoteCreateShare(ctx, designer, old.ID, s.Now().Add(time.Hour), "review-earlier")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteConfirmShare(ctx, link.Token, 101, "confirmed-current", current.ID); err != nil {
		t.Fatal(err)
	}
	var notices []NoticeEvent
	s.OnNoticeEvent = func(_ context.Context, event NoticeEvent) error {
		notices = append(notices, event)
		return nil
	}
	guest, err := s.ProjectNoteAddFeedbackWithSatisfaction(ctx, link.Token, 202, "请调整", ProjectNoteSatisfactionNeedsAdjustment, "guest-request")
	if err != nil {
		t.Fatal(err)
	}
	// Joining after the first attempt must not rewrite a historical role or replay the task.
	if _, err = s.ProjectNoteInviteMember(ctx, designer, project.ID, 202); err != nil {
		t.Fatal(err)
	}
	same, err := s.ProjectNoteAddFeedbackWithSatisfaction(ctx, link.Token, 202, "请调整", ProjectNoteSatisfactionNeedsAdjustment, "guest-request")
	if err != nil || same.ID != guest.ID || len(notices) != 1 || notices[0].ID != projectNoteFeedbackNoticeID(guest.ID) || notices[0].ContentID != current.ID {
		t.Fatalf("duplicate task or wrong target: %v %+v", err, notices)
	}
	detail := requireProjectNoteCounts(t, s, designer, project.ID, projectNoteCounts{Members: 3, Feedbacks: 1})
	if len(detail.Feedbacks) != 1 || detail.Project.Status != ProjectNoteProjectStatusConfirmed {
		t.Fatalf("feedbacks=%d status=%s", len(detail.Feedbacks), detail.Project.Status)
	}
	requireFeedbackRole(t, detail.Feedbacks[0], "link_visitor", true)
	if _, err = s.ProjectNoteResolveFeedback(ctx, designer, guest.ID, "已核实，保留原版本", "resolve-guest"); err != nil {
		t.Fatal(err)
	}
	previous, err := s.ProjectNoteAddFeedbackWithSatisfaction(ctx, earlier.Token, 101, "旧版意见", ProjectNoteSatisfactionNeedsAdjustment, "old-request")
	if err != nil || previous.VersionID != old.ID || len(notices) != 2 || notices[1].ContentID != old.ID {
		t.Fatalf("old version: %+v %+v %v", previous, notices, err)
	}
	detail = requireProjectNoteCounts(t, s, designer, project.ID, projectNoteCounts{Members: 3, Feedbacks: 1})
	if detail.Project.Status != ProjectNoteProjectStatusConfirmed || len(detail.Confirmations) != 1 || detail.Confirmations[0].VersionID != current.ID {
		t.Fatalf("lost confirmation: %s %+v", detail.Project.Status, detail.Confirmations)
	}
	for _, row := range detail.Feedbacks {
		if row.ID == guest.ID {
			requireFeedbackRole(t, row, "link_visitor", true)
		} else {
			requireFeedbackRole(t, row, "confirmer", true)
		}
	}
	shared, err := s.ProjectNoteReadShare(ctx, link.Token, 303)
	if err != nil || len(shared.Feedbacks) != 1 {
		t.Fatalf("shared feedback: %v", err)
	}
	requireFeedbackRole(t, shared.Feedbacks[0], "", false)
	history, err := s.ProjectNoteSharedHistory(ctx, link.Token, 303, ProjectNoteHistoryFeedbacks, 10, "", current.ID)
	if err != nil || len(history.Feedbacks) != 1 {
		t.Fatalf("shared history: %v", err)
	}
	requireFeedbackRole(t, history.Items.([]ProjectNoteFeedback)[0], "", false)
}

func requireFeedbackRole(t *testing.T, row ProjectNoteFeedback, role string, review bool) {
	t.Helper()
	var got struct {
		Role   string `json:"actor_role"`
		Review bool   `json:"needs_review"`
	}
	if err := json.Unmarshal(marshal(row), &got); err != nil || got.Role != role || got.Review != review {
		t.Fatalf("feedback %s role=%q review=%v, want %q %v, err=%v", row.ID, got.Role, got.Review, role, review, err)
	}
}

func TestProjectFeedbackProtectsStateAndOldConfirmationRetry(t *testing.T) {
	for _, source := range []string{"share", "package"} {
		t.Run(source, func(t *testing.T) {
			ctx := t.Context()
			s, designer, project, _, current := projectPackageFixture(t)
			if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
				t.Fatal(err)
			}
			var feedback func(string, string) error
			var confirm func() error
			var packageToken string
			if source == "share" {
				link, err := s.ProjectNoteCreateShare(ctx, designer, current.ID, s.Now().Add(time.Hour), "status-share")
				if err != nil {
					t.Fatal(err)
				}
				feedback = func(satisfaction, key string) error {
					_, err := s.ProjectNoteAddFeedbackWithSatisfaction(ctx, link.Token, 101, "意见", satisfaction, key)
					return err
				}
				confirm = func() error {
					_, err := s.ProjectNoteConfirmShare(ctx, link.Token, 101, "status-confirm", current.ID)
					return err
				}
			} else {
				draft, err := s.ProjectPackageSaveDraft(ctx, designer, ProjectPackageDraftInput{ProjectID: project.ID, VersionIDs: []string{current.ID}, RecipientIDs: []int64{101, 102}, IdempotencyKey: "status-package"})
				if err != nil {
					t.Fatal(err)
				}
				link, _ := publishCountTestPackage(t, s, designer, draft)
				feedback = func(satisfaction, key string) error {
					_, err := s.ProjectPackageAddFeedback(ctx, link.Token, 101, current.ID, "意见", satisfaction, key)
					return err
				}
				confirm = func() error {
					_, err := s.ProjectPackageConfirmVersion(ctx, link.Token, 101, current.ID, "status-confirm")
					return err
				}
				packageToken = link.Token
			}
			assertStatus := func(want string) ProjectNoteProject {
				t.Helper()
				got, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
				if err != nil || got.Status != want {
					t.Errorf("status=%s want %s err=%v", got.Status, want, err)
				}
				return got
			}
			if err := confirm(); err != nil {
				t.Fatal(err)
			}
			if err := feedback(ProjectNoteSatisfactionUnsatisfied, "rating-only"); err != nil {
				t.Fatal(err)
			}
			assertStatus(ProjectNoteProjectStatusConfirmed)
			if err := feedback(ProjectNoteSatisfactionNeedsAdjustment, "explicit-adjustment"); err != nil {
				t.Fatal(err)
			}
			assertStatus(ProjectNoteProjectStatusRevising)
			if err := confirm(); err != nil {
				t.Fatal(err)
			}
			revising := assertStatus(ProjectNoteProjectStatusRevising)
			if _, err := s.ProjectNoteUpdateProject(ctx, designer, project.ID, ProjectNoteProjectUpdate{ExpectedRevision: revising.Revision, Status: stringPointer(ProjectNoteProjectStatusArchived)}); err != nil {
				t.Fatal(err)
			}
			if err := feedback(ProjectNoteSatisfactionNeedsAdjustment, "archived-adjustment"); err != nil {
				t.Fatal(err)
			}
			assertStatus(ProjectNoteProjectStatusArchived)
			if packageToken != "" {
				view, err := s.ProjectPackageReadVersion(ctx, packageToken, 102, current.ID)
				if err != nil || len(view.Feedbacks) == 0 {
					t.Errorf("package shared feedback: %v", err)
					return
				}
				for _, row := range view.Feedbacks {
					requireFeedbackRole(t, row, "", false)
				}
			}
		})
	}
}

// A fresh confirmation is different from a replay of an existing receipt.
func TestProjectArchivedBeforeFirstOwnerConfirmation(t *testing.T) {
	ctx := t.Context()
	s, designer, project, _, current := projectPackageFixture(t)
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	share, err := s.ProjectNoteCreateShare(ctx, designer, current.ID, s.Now().Add(time.Hour), "archive-share")
	if err != nil {
		t.Fatal(err)
	}
	get := func() ProjectNoteProject {
		t.Helper()
		p, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	change := func(status string) {
		t.Helper()
		_, err := s.ProjectNoteUpdateProject(ctx, designer, project.ID, ProjectNoteProjectUpdate{ExpectedRevision: get().Revision, Status: stringPointer(status)})
		if err != nil {
			t.Fatal(err)
		}
	}
	confirm := func() error {
		_, err := s.ProjectNoteConfirmShare(ctx, share.Token, 101, "first-confirm", current.ID)
		return err
	}
	change(ProjectNoteProjectStatusArchived)
	archived := get()
	if err := confirm(); trackingErrorStatus(err) != 409 {
		t.Fatalf("expected archived conflict, got %v", err)
	}
	if p := get(); p.Status != ProjectNoteProjectStatusArchived || p.Revision != archived.Revision || p.CurrentVersionID != archived.CurrentVersionID {
		t.Fatal("refused confirmation changed the archived project")
	}
	// A rejected transaction must not consume the request key.
	change(ProjectNoteProjectStatusRevising)
	if err := confirm(); err != nil {
		t.Fatal(err)
	}
	if p := get(); p.Status != ProjectNoteProjectStatusConfirmed || p.CurrentVersionID != current.ID {
		t.Fatal("a valid confirmation must be applied after reopening")
	}
}
