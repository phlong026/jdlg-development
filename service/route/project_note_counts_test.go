package route

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"service/tracking"
)

func TestProjectDetailHTTPPublishesExactTotalsIndependentlyOfBoundedArrays(t *testing.T) {
	router, svc, scope, _ := newProjectNoteHandlerFixture(t)
	ctx := context.Background()
	project, err := svc.ProjectNoteCreateProject(ctx, *scope, tracking.ProjectNoteProjectInput{Name: "统计契约", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "/api/v1/miniprogram/project-notes/projects/" + project.ID
	readTotals := func(want map[string]float64) map[string]any {
		t.Helper()
		response := projectNoteRequest(t, router, http.MethodGet, endpoint, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("detail HTTP = %d %s", response.Code, response.Body.String())
		}
		data := projectNoteData[map[string]any](t, response)
		for field, total := range want {
			if data[field] != total {
				t.Fatalf("%s = %#v, want %v (including explicit zero)", field, data[field], total)
			}
		}
		return data
	}
	readTotals(map[string]float64{"package_delivery_count": 0, "unresolved_feedback_count": 0, "active_member_count": 0})
	for actor := int64(101); actor <= 155; actor++ {
		if _, err = svc.ProjectNoteInviteMember(ctx, *scope, project.ID, actor); err != nil {
			t.Fatal(err)
		}
	}
	note, err := svc.ProjectNoteCreateNote(ctx, *scope, project.ID, tracking.ProjectNoteDraft{Title: "方案", Body: "方案正文", BodyFormat: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	version, err := svc.ProjectNoteFreezeVersion(ctx, *scope, note.ID, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share, err := svc.ProjectNoteCreateShare(ctx, *scope, version.ID, svc.Now().Add(time.Hour), "summary-http-share")
	if err != nil {
		t.Fatal(err)
	}
	makeProjectNoteShareLegacy(t, svc, share)
	for i := 0; i < 56; i++ {
		if _, err = svc.ProjectNoteAddFeedback(ctx, share.Token, 101, "反馈", fmt.Sprintf("summary-http-feedback-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	draft, err := svc.ProjectPackageSaveDraft(ctx, *scope, tracking.ProjectPackageDraftInput{ProjectID: project.ID, VersionIDs: []string{version.ID}, RecipientIDs: []int64{101}, IdempotencyKey: "summary-http-package"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.ProjectPackagePreview(ctx, *scope, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ProjectPackagePublish(ctx, *scope, tracking.ProjectPackagePublishInput{PackageID: draft.ID, ExpectedRevision: draft.Revision, PreviewSignature: preview.Signature, ExpiresAt: svc.Now().Add(time.Hour), IdempotencyKey: "summary-http-publish"}); err != nil {
		t.Fatal(err)
	}
	data := readTotals(map[string]float64{"package_delivery_count": 1, "unresolved_feedback_count": 56, "active_member_count": 55})
	if len(data["members"].([]any)) != 50 || len(data["feedbacks"].([]any)) != 50 {
		t.Fatal("HTTP presentation changed the bounded detail arrays")
	}
}
