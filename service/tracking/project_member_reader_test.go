package tracking

import (
	"context"
	"testing"
	"time"
)

func TestMemberDirectoryReadsFrozenVersionsWithoutDraftOrManagementAccess(t *testing.T) {
	ctx := context.Background()
	s, designer, other := projectNoteFixture(t)
	project, note, version, _ := seedProjectNote(t, s, designer, 101)
	directory, err := s.ProjectNoteMemberDirectory(ctx, 101, project.ID, 10, "")
	if err != nil || len(directory.Versions) != 1 || directory.Versions[0].ID != version.ID {
		t.Fatalf("member directory: %+v %v", directory, err)
	}
	view, err := s.ProjectNoteMemberVersion(ctx, 101, project.ID, version.ID)
	if err != nil || view.Version.Body != note.Body {
		t.Fatalf("member version: %+v %v", view, err)
	}
	if _, err = s.ProjectNoteGetProjectDetail(ctx, other, project.ID); err == nil {
		t.Fatal("member reader must not broaden designer management")
	}
	if _, err = s.ProjectNoteMemberDirectory(ctx, 102, project.ID, 10, ""); err == nil {
		t.Fatal("nonmember read directory")
	}
	if err = s.ProjectNoteRevokeMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteMemberVersion(ctx, 101, project.ID, version.ID); err == nil {
		t.Fatal("revoked member read version")
	}
}

func TestMemberReaderDoesNotExposeInternalFrozenVersionsAndRechecksShares(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, shared, share := seedProjectNote(t, s, designer, 101)
	note, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "内部冻结稿", Body: "未对客户共享", BodyFormat: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	internal, err := s.ProjectNoteFreezeVersion(ctx, designer, note.ID, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := s.ProjectNoteMemberDirectory(ctx, 101, project.ID, 30, "")
	if err != nil || len(directory.Versions) != 1 || directory.Versions[0].ID != shared.ID {
		t.Fatalf("internal version leaked: %+v %v", directory, err)
	}
	if _, err = s.ProjectNoteMemberVersion(ctx, 101, project.ID, internal.ID); err == nil {
		t.Fatal("member read an unshared frozen draft")
	}
	if _, err = s.ProjectNoteMemberVersion(ctx, 101, project.ID, shared.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	directory, err = s.ProjectNoteMemberDirectory(ctx, 101, project.ID, 30, "")
	if err != nil || len(directory.Versions) != 0 {
		t.Fatalf("withdrawn version stayed in member directory: %+v %v", directory, err)
	}
	if _, err = s.ProjectNoteMemberVersion(ctx, 101, project.ID, shared.ID); err == nil {
		t.Fatal("active membership bypassed revoked share")
	}
}

func TestMemberReaderRespectsPackageRecipientsAndDeliveryRevocation(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, share := seedProjectNote(t, s, designer, 101)
	if _, err := s.ProjectNoteInviteMember(ctx, designer, project.ID, 102); err != nil {
		t.Fatal(err)
	}
	if err := s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	draft, err := s.ProjectPackageSaveDraft(ctx, designer, ProjectPackageDraftInput{ProjectID: project.ID, VersionIDs: []string{version.ID}, RecipientIDs: []int64{101}, IdempotencyKey: "member-package-draft"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.ProjectPackagePreview(ctx, designer, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := s.ProjectPackagePublish(ctx, designer, ProjectPackagePublishInput{PackageID: draft.ID, ExpectedRevision: draft.Revision, PreviewSignature: preview.Signature, ExpiresAt: s.Now().Add(time.Hour), IdempotencyKey: "member-package-publish"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteMemberVersion(ctx, 101, project.ID, version.ID); err != nil {
		t.Fatal(err)
	}
	directory, err := s.ProjectNoteMemberDirectory(ctx, 102, project.ID, 30, "")
	if err != nil || len(directory.Versions) != 0 {
		t.Fatalf("nonrecipient saw package version: %+v %v", directory, err)
	}
	if _, err = s.ProjectNoteMemberVersion(ctx, 102, project.ID, version.ID); err == nil {
		t.Fatal("nonrecipient member bypassed package whitelist")
	}
	if err = s.ProjectPackageRevoke(ctx, designer, delivery.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteMemberVersion(ctx, 101, project.ID, version.ID); err == nil {
		t.Fatal("revoked delivery remained readable through member route")
	}
}

func TestMemberReaderRejectsExpiredShares(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, _ := seedProjectNote(t, s, designer, 101)
	now := s.Now()
	s.Now = func() time.Time { return now.Add(2 * time.Hour) }
	directory, err := s.ProjectNoteMemberDirectory(ctx, 101, project.ID, 30, "")
	if err != nil || len(directory.Versions) != 0 {
		t.Fatalf("expired share remained listed: %+v %v", directory, err)
	}
	if _, err = s.ProjectNoteMemberVersion(ctx, 101, project.ID, version.ID); err == nil {
		t.Fatal("expired share remained readable through member route")
	}
}

func TestProjectMemberAndCardThirdRevisionViewsWithRevocation(t *testing.T) {
	ctx := t.Context()
	s, designer, project, _, second := projectPackageFixture(t)
	note, err := s.ProjectNoteSaveNote(ctx, designer, second.NoteID, ProjectNoteDraft{Title: "第三版", Body: "正文", BodyFormat: "plain"}, second.Revision)
	if err != nil {
		t.Fatal(err)
	}
	third, err := s.ProjectNoteFreezeVersion(ctx, designer, note.ID, note.Revision)
	if err != nil || third.Revision != 3 {
		t.Fatalf("third revision=%d err=%v", third.Revision, err)
	}
	link, err := s.ProjectNoteCreateShare(ctx, designer, third.ID, s.Now().Add(time.Hour), "third-revision-share")
	if err != nil {
		t.Fatal(err)
	}
	directory, err := s.ProjectNoteMemberDirectory(ctx, 101, project.ID, 20, "")
	if err != nil || len(directory.Versions) != 1 || directory.Versions[0].ID != third.ID {
		t.Fatalf("directory=%+v err=%v", directory, err)
	}
	if _, err = s.ProjectNoteViewMemberVersion(ctx, 101, project.ID, second.ID, "second-unshared"); trackingErrorStatus(err) != 404 {
		t.Fatalf("ungranted version: %v", err)
	}
	if _, err = s.ProjectNoteViewMemberVersion(ctx, 101, project.ID, third.ID, "third-from-member"); err != nil {
		t.Fatal(err)
	}
	viewCard := func() error {
		_, err := s.ProjectNoteViewShare(ctx, link.Token, 101, third.ID, "third-from-card", true)
		return err
	}
	for i := 0; i < 2; i++ {
		if err = viewCard(); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := s.MyVisitorEntries(ctx, designer, designer.Actor, Filter{Visitor: "u:101", Limit: 20})
	if err != nil || detail.ProjectViews != 2 || len(detail.ProjectActivities) != 2 {
		t.Fatalf("views=%d activities=%+v err=%v", detail.ProjectViews, detail.ProjectActivities, err)
	}
	sources := map[string]int{}
	for _, activity := range detail.ProjectActivities {
		if activity.Kind != projectNoteViewKind || activity.VersionID != third.ID || activity.Revision != 3 {
			t.Fatalf("unexpected activity: %+v", activity)
		}
		sources[activity.Source]++
	}
	if sources["project"] != 1 || sources["share"] != 1 {
		t.Fatal(sources)
	}
	if err = s.ProjectNoteRevokeShare(ctx, designer, link.ID); err != nil {
		t.Fatal(err)
	}
	if err = viewCard(); trackingErrorStatus(err) != 404 {
		t.Fatalf("replayed revoked card: %v", err)
	}
	if _, err = s.ProjectNoteViewMemberVersion(ctx, 101, project.ID, third.ID, "third-from-member"); trackingErrorStatus(err) != 404 {
		t.Fatalf("replayed revoked member delivery: %v", err)
	}
}

func TestProjectMemberViewsCannotBackdateThroughRevocationAndRejoin(t *testing.T) {
	ctx := t.Context()
	s, designer, project, _, version := projectPackageFixture(t)
	draft, err := s.ProjectPackageSaveDraft(ctx, designer, ProjectPackageDraftInput{
		ProjectID: project.ID, VersionIDs: []string{version.ID}, RecipientIDs: []int64{101}, IdempotencyKey: "package-rejoin",
	})
	if err != nil {
		t.Fatal(err)
	}
	delivery, _ := publishCountTestPackage(t, s, designer, draft)
	first := s.Now()
	now := first.Add(10 * time.Second)
	s.Now = func() time.Time { return now }
	if err = s.ProjectNoteRevokeMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	priorDisplay := now.Add(-time.Second)
	memberView := func() (ProjectNoteViewFact, error) {
		return s.ProjectNoteViewMemberVersion(ctx, 101, project.ID, version.ID, "member-rejoin", priorDisplay)
	}
	packageView := func() (ProjectNoteViewFact, error) {
		return s.ProjectPackageViewVersion(ctx, delivery.Token, 101, version.ID, "package-rejoin", true, priorDisplay)
	}
	for _, read := range []func() (ProjectNoteViewFact, error){memberView, packageView} {
		if _, err = read(); trackingErrorStatus(err) != 403 {
			t.Fatalf("revoked read: %v", err)
		}
	}
	now = now.Add(time.Second)
	if _, err = s.ProjectNoteInviteMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Second)
	for _, read := range []func() (ProjectNoteViewFact, error){memberView, packageView} {
		view, err := read()
		if err != nil || !view.ViewedAt.Equal(now) || !view.ReceivedAt.Equal(now) {
			t.Fatalf("backdated before renewed permission: %+v %v", view, err)
		}
	}
}
