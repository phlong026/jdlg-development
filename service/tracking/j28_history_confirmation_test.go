package tracking

import (
	"context"
	"testing"
)

// 审核正文可能跨越换人操作。改变项目状态时要以写入时的确认人身份为准。
func TestJ28ConfirmerReplacementDuringFeedbackReview(t *testing.T) {
	ctx := t.Context()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, link := seedProjectNote(t, s, designer, 101)
	if _, err := s.ProjectNoteInviteMember(ctx, designer, project.ID, 102); err != nil {
		t.Fatal(err)
	}
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	receipt, err := s.ProjectNoteConfirmShare(ctx, link.Token, 101, "j28-owner-first-approval", version.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.ModerateComment = func(ctx context.Context, actor int64, _ string) error {
		if actor != 101 {
			t.Fatalf("wrong author %d", actor)
		}
		return s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 102)
	}
	adjust := func(actor int64, key string) ProjectNoteFeedback {
		t.Helper()
		f, err := s.ProjectNoteAddFeedbackWithSatisfaction(ctx, link.Token, actor, "请修改方案", ProjectNoteSatisfactionNeedsAdjustment, key)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	previous := adjust(101, "j28-previous-owner")
	s.ModerateComment = nil
	detail, err := s.ProjectNoteGetProjectDetail(ctx, designer, project.ID)
	if err != nil || detail.Project.Status != ProjectNoteProjectStatusConfirmed || detail.Project.ConfirmerID != 102 || len(detail.Feedbacks) != 1 {
		t.Fatalf("former confirmer changed project during moderation: %v", err)
	}
	requireFeedbackRole(t, detail.Feedbacks[0], "member", true)
	if replay := adjust(101, "j28-previous-owner"); replay.ID != previous.ID {
		t.Fatal("stale feedback duplicated")
	}
	adjust(102, "j28-current-owner")
	last, err := s.ProjectNoteGetProjectDetail(ctx, designer, project.ID)
	if err != nil || last.Project.Status != ProjectNoteProjectStatusRevising || last.Project.Revision != detail.Project.Revision+1 || len(last.Feedbacks) != 2 {
		t.Fatalf("new confirmer did not reopen exactly once: %v", err)
	}
	if len(last.Confirmations) != 1 || last.Confirmations[0].ID != receipt.ID || last.Confirmations[0].ConfirmedAt != receipt.ConfirmedAt {
		t.Fatal("adjustment lost the original approval")
	}
}
