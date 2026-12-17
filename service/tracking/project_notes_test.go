package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type projectNoteListCountingStore struct {
	*memoryStore
	lists map[string]int
	gets  map[string]int
}

type projectNoteListCountingRepo struct {
	Repository
	store *projectNoteListCountingStore
}

func (r projectNoteListCountingRepo) List(kind string) ([]Record, error) {
	r.store.lists[kind]++
	return r.Repository.List(kind)
}

func (r projectNoteListCountingRepo) Get(kind, id string) (Record, error) {
	r.store.gets[kind]++
	return r.Repository.Get(kind, id)
}

func (s *projectNoteListCountingStore) ReadTransaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.memoryStore.ReadTransaction(ctx, tenant, func(r Repository) error {
		return fn(projectNoteListCountingRepo{Repository: r, store: s})
	})
}

func seedProjectNoteMediaRecord(t *testing.T, s *Service, project ProjectNoteProject, asset Asset) {
	t.Helper()
	err := s.Store.Transaction(context.Background(), s.Config.Tenant, func(r Repository) error {
		media := ProjectNoteMedia{ProjectID: project.ID, Owner: project.Owner, Asset: asset, CreatedAt: s.Now()}
		return r.Insert(projectNoteRecord(projectNoteMediaKind, asset.ID, project.Owner, s.Now(), media, projectNoteActorKey(project.DesignerID), project.ID, asset.ID, ""))
	})
	if err != nil {
		t.Fatal(err)
	}
}

func freezeProjectNoteWithMedia(t *testing.T, s *Service, scope Scope, project ProjectNoteProject, title, coverID string, mediaIDs []string) ProjectNoteVersion {
	t.Helper()
	note, err := s.ProjectNoteCreateNote(context.Background(), scope, project.ID, ProjectNoteDraft{Title: title, Body: "已固定方案", BodyFormat: "plain", CoverID: coverID, MediaIDs: mediaIDs})
	if err != nil {
		t.Fatal(err)
	}
	version, err := s.ProjectNoteFreezeVersion(context.Background(), scope, note.ID, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return version
}

func TestProjectNoteProjectListBatchesSafePreviewMediaFromCurrentVersions(t *testing.T) {
	s, designer, _ := projectNoteFixture(t)
	ctx := context.Background()

	withCover, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "有封面", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	cover := Asset{ID: "cover-image-0001", Kind: "image", URL: projectNoteMediaURL(withCover.ID, "cover-image-0001"), Width: 1600, Height: 1200, MIME: "image/jpeg", Title: "不应暴露"}
	fallback := Asset{ID: "body-image-00001", Kind: "image", URL: projectNoteMediaURL(withCover.ID, "body-image-00001"), Width: 900, Height: 1200, MIME: "image/jpeg"}
	seedProjectNoteMediaRecord(t, s, withCover, cover)
	seedProjectNoteMediaRecord(t, s, withCover, fallback)
	versionWithCover := freezeProjectNoteWithMedia(t, s, designer, withCover, "封面优先", cover.ID, []string{fallback.ID})

	withoutCover, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "回退首图", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	firstImage := Asset{ID: "first-image-0001", Kind: "image", URL: projectNoteMediaURL(withoutCover.ID, "first-image-0001"), Width: 800, Height: 600, MIME: "image/png"}
	seedProjectNoteMediaRecord(t, s, withoutCover, firstImage)
	freezeProjectNoteWithMedia(t, s, designer, withoutCover, "回退图", "", []string{firstImage.ID})

	videoOnly, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "仅视频", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	video := Asset{ID: "video-media-0001", Kind: "video", URL: projectNoteMediaURL(videoOnly.ID, "video-media-0001"), Width: 1920, Height: 1080, MIME: "video/mp4"}
	seedProjectNoteMediaRecord(t, s, videoOnly, video)
	freezeProjectNoteWithMedia(t, s, designer, videoOnly, "视频方案", "", []string{video.ID})

	unfrozen, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "未固定", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	foreignPointer, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "错指版本", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		foreignPointer.CurrentVersionID = versionWithCover.ID
		return r.Put(projectNoteRecord(projectNoteProjectKind, foreignPointer.ID, foreignPointer.Owner, foreignPointer.UpdatedAt, foreignPointer, projectNoteActorKey(foreignPointer.DesignerID), "", foreignPointer.ID, ""))
	})
	if err != nil {
		t.Fatal(err)
	}

	counting := &projectNoteListCountingStore{memoryStore: s.Store.(*memoryStore), lists: map[string]int{}, gets: map[string]int{}}
	s.Store = counting
	page, err := s.ProjectNoteListProjects(ctx, designer, 30, "", "")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ProjectNoteProject{}
	for _, project := range page.Items {
		byID[project.ID] = project
	}
	if got := byID[withCover.ID].PreviewMedia; got == nil || got.ID != cover.ID || got.Kind != "image" || got.Width != cover.Width || got.Height != cover.Height {
		t.Fatalf("cover preview = %#v", got)
	}
	if got := byID[withoutCover.ID].PreviewMedia; got == nil || got.ID != firstImage.ID {
		t.Fatalf("fallback preview = %#v", got)
	}
	if byID[unfrozen.ID].PreviewMedia != nil || byID[videoOnly.ID].PreviewMedia != nil || byID[foreignPointer.ID].PreviewMedia != nil {
		t.Fatalf("invalid preview leaked: unfrozen=%#v video=%#v foreign=%#v", byID[unfrozen.ID].PreviewMedia, byID[videoOnly.ID].PreviewMedia, byID[foreignPointer.ID].PreviewMedia)
	}
	if counting.lists[projectNoteVersionKind] != 1 || counting.gets[projectNoteVersionKind] != 0 {
		t.Fatalf("version enrichment queries: lists=%d gets=%d", counting.lists[projectNoteVersionKind], counting.gets[projectNoteVersionKind])
	}
	if counting.gets[projectNoteProjectKind] != 0 {
		t.Fatalf("preview enrichment must not point-read projects: gets=%d", counting.gets[projectNoteProjectKind])
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"url"`) || strings.Contains(string(encoded), `"mime"`) || strings.Contains(string(encoded), `"title":"不应暴露"`) {
		t.Fatalf("preview exposed private asset fields: %s", encoded)
	}
}

func TestProjectNoteProjectListRejectsMalformedCurrentVersionRows(t *testing.T) {
	for _, test := range []struct {
		name    string
		version ProjectNoteVersion
		corrupt bool
	}{
		{name: "invalid json", corrupt: true},
		{name: "payload id mismatch", version: ProjectNoteVersion{ID: "different-version-01"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, designer, _ := projectNoteFixture(t)
			ctx := context.Background()
			project, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "损坏固定版本", Owner: "owner-a"})
			if err != nil {
				t.Fatal(err)
			}
			versionID := "current-version-0001"
			version := test.version
			version.ProjectID = project.ID
			if version.ID == "" {
				version.ID = versionID
			}
			err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
				project.CurrentVersionID = versionID
				if putErr := r.Put(projectNoteRecord(projectNoteProjectKind, project.ID, project.Owner, project.UpdatedAt, project, projectNoteActorKey(project.DesignerID), "", project.ID, "")); putErr != nil {
					return putErr
				}
				record := projectNoteRecord(projectNoteVersionKind, versionID, project.Owner, s.Now(), version, "", project.ID, "", "")
				if test.corrupt {
					record.Payload = []byte("{not-json")
				}
				return r.Insert(record)
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.ProjectNoteListProjects(ctx, designer, 30, "", ""); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("malformed current version error = %v, want ErrUnavailable", err)
			}
		})
	}
}

func projectNoteFixture(t *testing.T) (*Service, Scope, Scope) {
	t.Helper()
	s, designer := fixture(t)
	s.IsContentOperator = func(_ context.Context, actor int64, owner string) (bool, error) {
		return actor == designer.Actor && owner == "owner-a", nil
	}
	otherDesigner := designer
	otherDesigner.Actor = 8
	return s, designer, otherDesigner
}

func seedProjectNote(t *testing.T, s *Service, designer Scope, memberID int64) (ProjectNoteProject, ProjectNote, ProjectNoteVersion, ProjectNoteShare) {
	t.Helper()
	ctx := context.Background()
	project, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "张宅方案", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteInviteMember(ctx, designer, project.ID, memberID); err != nil {
		t.Fatal(err)
	}
	note, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "首版", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案一"}]}`, BodyFormat: "article_v2"})
	if err != nil {
		t.Fatal(err)
	}
	version, err := s.ProjectNoteFreezeVersion(ctx, designer, note.ID, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "share-key-0001")
	if err != nil {
		t.Fatal(err)
	}
	share = makeProjectNoteShareLegacy(t, s, note, share)
	return project, note, version, share
}

func seedLegacyProjectNote(t *testing.T, s *Service, designer Scope, memberID int64) (ProjectNoteProject, ProjectNote, ProjectNoteVersion, ProjectNoteShare) {
	t.Helper()
	return seedProjectNote(t, s, designer, memberID)
}

func makeProjectNoteShareLegacy(t *testing.T, s *Service, note ProjectNote, share ProjectNoteShare) ProjectNoteShare {
	t.Helper()
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	shareKey := projectNoteShareKind + ":" + hash(share.Token)
	var record projectNoteShareRecord
	if json.Unmarshal(rows[shareKey].Payload, &record) != nil {
		t.Fatal("legacy share payload unreadable")
	}
	record.Live = false
	row := rows[shareKey]
	row.Payload = marshal(record)
	rows[shareKey] = row
	delete(rows, projectNoteLiveLinkKind+":"+projectNoteLiveLinkID(note.ID, share.ID))
	share.Live = false
	return share
}

func TestProjectNoteSameOwnerOtherDesignerCannotRead(t *testing.T) {
	s, designer, other := projectNoteFixture(t)
	project, _, _, _ := seedProjectNote(t, s, designer, 101)
	if _, err := s.ProjectNoteGetProject(context.Background(), other, project.ID); err == nil {
		t.Fatal("same-owner designer must not read another designer's private project")
	}
}

func TestProjectNoteInvitedMemberCanReadAndFeedbackWithoutManage(t *testing.T) {
	s, designer, _ := projectNoteFixture(t)
	_, _, _, share := seedProjectNote(t, s, designer, 101)
	view, err := s.ProjectNoteReadShare(context.Background(), share.Token, 101)
	if err != nil || view.Version.Body == "" {
		t.Fatalf("read share: %#v %v", view, err)
	}
	var checks int
	s.ModerateComment = func(_ context.Context, actor int64, text string) error {
		checks++
		if actor != 101 {
			t.Fatalf("wrong feedback actor: %d", actor)
		}
		if text == "门厅请再优化" {
			return nil
		}
		return ErrWechatTextRejected
	}
	if _, err := s.ProjectNoteAddFeedback(t.Context(), share.Token, 101, "拒绝发布", "feedback-blocked"); !errors.Is(err, ErrWechatTextRejected) {
		t.Fatalf("unsafe feedback outcome: %v", err)
	}
	feedback, err := s.ProjectNoteAddFeedback(context.Background(), share.Token, 101, "门厅请再优化", "feedback-key-1")
	if err != nil || feedback.ActorID != 101 {
		t.Fatalf("add feedback: %#v %v", feedback, err)
	}
	s.ModerateComment = func(context.Context, int64, string) error {
		t.Fatal("an existing idempotent feedback was moderated again")
		return ErrUnavailable
	}
	replayed, err := s.ProjectNoteAddFeedback(t.Context(), share.Token, 101, "  门厅请再优化  ", "feedback-key-1")
	if err != nil || replayed.ID != feedback.ID || checks != 2 {
		t.Fatalf("replay = %#v, moderation calls=%d, %v", replayed, checks, err)
	}
	view, err = s.ProjectNoteReadShare(t.Context(), share.Token, 101)
	if err != nil || len(view.Feedbacks) != 1 || view.Feedbacks[0].ID != feedback.ID {
		t.Fatalf("unreviewed feedback became visible: %+v %v", view.Feedbacks, err)
	}
}

func TestProjectNoteShareTokenGrantsLoggedInViewerReadWithoutMembership(t *testing.T) {
	s, designer, _ := projectNoteFixture(t)
	_, _, _, share := seedProjectNote(t, s, designer, 101)
	view, err := s.ProjectNoteReadShare(context.Background(), share.Token, 102)
	if err != nil || view.Version.Body == "" {
		t.Fatalf("logged-in viewer without membership should read share: %#v %v", view, err)
	}
	// 分享链接本身是访问凭据；撤销链接后立即失效。
	if err = s.ProjectNoteRevokeShare(context.Background(), designer, share.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteReadShare(context.Background(), share.Token, 102); err == nil {
		t.Fatal("revoked share retained read access")
	}
}

func TestProjectNoteSharePinsVersionAndFrozenVersionIsImmutable(t *testing.T) {
	s, designer, _ := projectNoteFixture(t)
	_, note, v1, share := seedProjectNote(t, s, designer, 101)
	updated, err := s.ProjectNoteSaveNote(context.Background(), designer, note.ID, ProjectNoteDraft{Title: "二版", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案二"}]}`, BodyFormat: "article_v2"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(context.Background(), designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.ProjectNoteReadShare(context.Background(), share.Token, 101)
	if err != nil || view.Version.ID != v1.ID || view.Version.ID == v2.ID || view.Version.Body != v1.Body {
		t.Fatalf("share moved versions: %#v %v", view, err)
	}
	if _, err = s.ProjectNoteSaveNote(context.Background(), designer, note.ID, ProjectNoteDraft{Title: "冲突", Body: v1.Body, BodyFormat: "article_v2"}, note.Revision); err == nil {
		t.Fatal("stale revision overwrote note")
	}
	if got, err := s.ProjectNoteReadShare(context.Background(), share.Token, 101); err != nil || got.Version.Body != v1.Body {
		t.Fatal("frozen version changed after draft update")
	}
}

func TestProjectNoteNewLiveShareTracksLatestVersionWhileOldShareStaysPinned(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, v1, oldShare := seedLegacyProjectNote(t, s, designer, 101)

	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{
		Title: "二版", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案二"}]}`, BodyFormat: "article_v2",
	}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	liveShare, err := s.ProjectNoteCreateLiveShare(ctx, designer, v2.ID, s.Now().Add(time.Hour), "live-share-key-0001")
	if err != nil || !liveShare.Live || liveShare.NoteID != note.ID {
		t.Fatalf("new share is not live: %#v %v", liveShare, err)
	}
	if oldShare.Live {
		t.Fatal("legacy share became live")
	}

	media := Asset{ID: "live-media-0001", Kind: "image", URL: projectNoteMediaURL(project.ID, "live-media-0001"), Width: 900, Height: 1200, MIME: "image/png"}
	cover := Asset{ID: "live-cover-0001", Kind: "image", URL: projectNoteMediaURL(project.ID, "live-cover-0001"), Width: 1200, Height: 900, MIME: "image/png"}
	seedProjectNoteMediaRecord(t, s, project, media)
	seedProjectNoteMediaRecord(t, s, project, cover)
	replaced, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{
		Title: "三版", Body: `{"schema":1,"blocks":[{"kind":"image","media_id":"live-media-0001"}]}`,
		BodyFormat: "article_v2", CoverID: cover.ID, MediaIDs: []string{media.ID},
	}, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}

	oldView, err := s.ProjectNoteReadShare(ctx, oldShare.Token, 101)
	if err != nil || oldView.Version.ID != v1.ID || oldView.Version.Title != "首版" {
		t.Fatalf("legacy share no longer pinned: %#v %v", oldView, err)
	}
	liveView, err := s.ProjectNoteReadShare(ctx, liveShare.Token, 101)
	if err != nil {
		t.Fatal(err)
	}
	if liveView.Version.ID == v2.ID || liveView.Version.NoteID != note.ID || liveView.Version.Revision != replaced.Revision {
		t.Fatalf("live share did not create/read a new version: %#v", liveView.Version)
	}
	if liveView.Version.Title != "三版" || liveView.Version.Cover == nil || liveView.Version.Cover.ID != cover.ID || len(liveView.Version.Media) != 2 || liveView.Version.Media[0].ID != media.ID || liveView.Version.Media[1].ID != cover.ID {
		t.Fatalf("live share missed latest note or media: %#v", liveView.Version)
	}
	if liveView.Version.FrozenAt.Before(v2.FrozenAt) {
		t.Fatalf("live version updated time regressed: %#v", liveView.Version.FrozenAt)
	}

	mediaIdentity := ProjectNoteInteractionIdentity{ActorID: 101, OperationID: "latest-live-media-read"}
	mediaVersion := liveView.Version.ID
	mediaView, err := s.ProjectNoteReadShareMediaWithIdentity(ctx, liveShare.Token, 101, media.ID, &mediaVersion, &mediaIdentity)
	if err != nil || mediaView.ID != media.ID {
		t.Fatalf("live media route missed latest version: %#v %v", mediaView, err)
	}
}

func TestProjectNoteLegacySaveDoesNotCreateLiveVersion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, _, _ := seedLegacyProjectNote(t, s, designer, 101)
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "草稿", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"草稿"}]}`, BodyFormat: "article_v2"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := s.ProjectNoteGetProjectDetail(ctx, designer, note.ProjectID)
	if err != nil || len(detail.Versions) != 1 {
		t.Fatalf("legacy save unexpectedly froze a version: %#v %v", detail.Versions, err)
	}
	if _, err = s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision); err != nil {
		t.Fatal(err)
	}
}

func TestProjectNoteNewShareAdoptsLatestFrozenNoteAtCreation(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, v1, _ := seedLegacyProjectNote(t, s, designer, 101)
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "二版", Body: "二版正文", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision); err != nil {
		t.Fatal(err)
	}
	latest, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "三版", Body: "三版正文", BodyFormat: "plain"}, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v3, err := s.ProjectNoteFreezeVersion(ctx, designer, latest.ID, latest.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share, err := s.ProjectNoteCreateLiveShare(ctx, designer, v1.ID, s.Now().Add(time.Hour), "new-share-latest-key")
	if err != nil || !share.Live {
		t.Fatalf("create share: %#v %v", share, err)
	}
	view, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || view.Version.ID != v3.ID || view.Version.Title != "三版" {
		t.Fatalf("new share did not adopt latest version: %#v %v", view, err)
	}
}

func TestProjectNoteNewShareAdoptsLatestVersionWhenAnotherNoteIsCurrent(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, noteA, v1, _ := seedLegacyProjectNote(t, s, designer, 101)
	updated, err := s.ProjectNoteSaveNote(ctx, designer, noteA.ID, ProjectNoteDraft{Title: "方案A2", Body: "方案A2正文", BodyFormat: "plain"}, noteA.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	noteB, err := s.ProjectNoteCreateNote(ctx, designer, updated.ProjectID, ProjectNoteDraft{Title: "方案B", Body: "方案B正文", BodyFormat: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteFreezeVersion(ctx, designer, noteB.ID, noteB.Revision); err != nil {
		t.Fatal(err)
	}
	share, err := s.ProjectNoteCreateLiveShare(ctx, designer, v1.ID, s.Now().Add(time.Hour), "cross-note-share-latest-key")
	if err != nil || !share.Live {
		t.Fatalf("create cross-note share: %#v %v", share, err)
	}
	view, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || view.Version.ID != v2.ID || view.Version.Title != "方案A2" {
		t.Fatalf("share ignored latest same-note version: %#v %v", view, err)
	}
}

func TestProjectNoteLiveShareAdvancesWhenAnotherNoteIsCurrent(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, noteA, v1, _ := seedProjectNote(t, s, designer, 101)
	liveShare, err := s.ProjectNoteCreateLiveShare(ctx, designer, v1.ID, s.Now().Add(time.Hour), "cross-note-live-key")
	if err != nil || !liveShare.Live {
		t.Fatalf("create live share: %#v %v", liveShare, err)
	}
	noteB, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "方案B", Body: "方案B正文", BodyFormat: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteFreezeVersion(ctx, designer, noteB.ID, noteB.Revision); err != nil {
		t.Fatal(err)
	}
	before, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil || before.CurrentVersionID == "" || before.Status == "" {
		t.Fatalf("load cross-note baseline: %#v %v", before, err)
	}
	savedA, err := s.ProjectNoteSaveNote(ctx, designer, noteA.ID, ProjectNoteDraft{Title: "方案A2", Body: "方案A2正文", BodyFormat: "plain"}, noteA.Revision)
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.ProjectNoteReadShare(ctx, liveShare.Token, 101)
	if err != nil || view.Version.NoteID != noteA.ID || view.Version.Revision != savedA.Revision || view.Version.Title != "方案A2" {
		t.Fatalf("live share did not follow saved note: %#v %v", view, err)
	}
	after, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil || after.CurrentVersionID != before.CurrentVersionID || after.Status != before.Status || after.Revision != before.Revision {
		t.Fatalf("live note save changed project proposal: before=%#v after=%#v err=%v", before, after, err)
	}
}

func TestProjectNoteLiveSharePermissionAndDeletionBoundaries(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, _ := seedProjectNote(t, s, designer, 101)
	liveShare, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "live-permission-key")
	if err != nil || !liveShare.Live {
		t.Fatalf("create live share: %#v %v", liveShare, err)
	}
	if _, err = s.ProjectNoteReadShare(ctx, liveShare.Token, 0); err == nil {
		t.Fatal("unauthenticated actor read live share")
	}
	if err = s.ProjectNoteRevokeShare(ctx, designer, liveShare.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteReadShare(ctx, liveShare.Token, 101); err == nil {
		t.Fatal("revoked live share remained readable")
	}

	second, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "live-deletion-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteDelete(ctx, designer, note.ID, note.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteReadShare(ctx, second.Token, 101); err == nil {
		t.Fatal("deleted note remained readable through live share")
	}
	if _, err = s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "deleted-new-token-key"); err == nil {
		t.Fatal("deleted note received a new live token")
	}
}

func TestProjectNoteLiveShareConfirmationDoesNotConfirmLaterVersion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, version, _ := seedProjectNote(t, s, designer, 101)
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	share, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "live-confirm-key")
	if err != nil || !share.Live {
		t.Fatalf("create live share: %#v %v", share, err)
	}
	first, err := s.ProjectNoteConfirmShare(ctx, share.Token, 101, "live-confirm-operation", version.ID)
	if err != nil || first.VersionID != version.ID {
		t.Fatalf("confirm live version: %#v %v", first, err)
	}
	beforeSave, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "更新版", Body: "更新后的方案", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteConfirmShare(ctx, share.Token, 101, "live-confirm-operation", version.ID)
	if err == nil {
		t.Fatal("stale live confirmation replayed as latest-version confirmation")
	}
	current, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil || current.CurrentVersionID != version.ID || current.Status != ProjectNoteProjectStatusConfirmed {
		t.Fatalf("live save reset the previously confirmed proposal: %#v %v", current, err)
	}
	if current.Revision != beforeSave.Revision {
		t.Fatalf("live save advanced project proposal revision: before=%d after=%d", beforeSave.Revision, current.Revision)
	}
}

func TestProjectNoteMemberAndShareRevocationTakeEffectImmediately(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, _, share := seedProjectNote(t, s, designer, 101)
	if err := s.ProjectNoteRevokeMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	// 分享链接是访问凭据：成员被移除后仍可凭有效链接查看固定版本。
	if _, err := s.ProjectNoteReadShare(ctx, share.Token, 101); err != nil {
		t.Fatalf("valid share should stay readable after membership revoke: %v", err)
	}
	if _, err := s.ProjectNoteInviteMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	if err := s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteReadShare(ctx, share.Token, 101); err == nil {
		t.Fatal("revoked share retained access")
	}
}

func TestProjectNoteFeedbackResolutionRequiresOwningDesigner(t *testing.T) {
	ctx := context.Background()
	s, designer, other := projectNoteFixture(t)
	_, _, _, share := seedProjectNote(t, s, designer, 101)
	feedback, err := s.ProjectNoteAddFeedback(ctx, share.Token, 101, "需要修改", "feedback-key-2")
	if err != nil {
		t.Fatal(err)
	}
	var moderated int
	s.ModerateComment = func(_ context.Context, actor int64, text string) error {
		moderated++
		if actor != designer.Actor {
			t.Fatalf("unauthorized designer reached moderation: %d", actor)
		}
		if text != "已调整" {
			return ErrUnavailable
		}
		return nil
	}
	if _, err = s.ProjectNoteResolveFeedback(ctx, other, feedback.ID, "已调整", "resolve-key-1"); err == nil {
		t.Fatal("other designer resolved private feedback")
	}
	if _, err = s.ProjectNoteResolveFeedback(ctx, designer, feedback.ID, "服务异常时拒绝", "resolve-key-blocked"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("reply skipped moderation: %v", err)
	}
	reply, err := s.ProjectNoteResolveFeedback(ctx, designer, feedback.ID, "已调整", "resolve-key-1")
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.ProjectNoteResolveFeedback(ctx, designer, feedback.ID, "已调整", "resolve-key-2")
	if err != nil || replay.ID != reply.ID || moderated != 2 {
		t.Fatalf("reply replay = %#v, moderation calls=%d, %v", replay, moderated, err)
	}
}

func TestProjectNoteConfirmationIsDesignatedVersionBoundAndIdempotent(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, share := seedProjectNote(t, s, designer, 101)
	if _, err := s.ProjectNoteInviteMember(ctx, designer, project.ID, 102); err != nil {
		t.Fatal(err)
	}
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteConfirmShare(ctx, share.Token, 102, "confirm-key-1", version.ID); err == nil {
		t.Fatal("non-designated member confirmed")
	}
	first, err := s.ProjectNoteConfirmShare(ctx, share.Token, 101, "confirm-key-1", version.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ProjectNoteConfirmShare(ctx, share.Token, 101, "confirm-key-2", version.ID)
	if err != nil || first.ID != second.ID || second.VersionID != version.ID {
		t.Fatalf("confirmation not idempotent/version-bound: %#v %#v %v", first, second, err)
	}
	if err = s.ProjectNoteRevokeMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteConfirmShare(ctx, share.Token, 101, "confirm-key-3", version.ID); err == nil {
		t.Fatal("inactive designated member confirmed")
	}
}

func TestProjectNoteConfirmationStaysUniqueAfterConfirmerChanges(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, _, share1 := seedProjectNote(t, s, designer, 101)
	if _, err := s.ProjectNoteInviteMember(ctx, designer, project.ID, 102); err != nil {
		t.Fatal(err)
	}
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	first, err := s.ProjectNoteConfirmShare(ctx, share1.Token, 101, "confirm-a-v1", share1.VersionID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 102); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteConfirmShare(ctx, share1.Token, 102, "confirm-b-v1", share1.VersionID); err == nil {
		t.Fatal("changed confirmer created a second confirmation for v1")
	}
	view1, err := s.ProjectNoteReadShare(ctx, share1.Token, 102)
	if err != nil || view1.Confirmation == nil || view1.Confirmation.ID != first.ID {
		t.Fatalf("v1 became unreadable after confirmer change: %#v %v", view1, err)
	}
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "二版", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案二"}]}`, BodyFormat: "article_v2"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share2, err := s.ProjectNoteCreateLiveShare(ctx, designer, v2.ID, s.Now().Add(time.Hour), "share-v2-confirm")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ProjectNoteConfirmShare(ctx, share2.Token, 102, "confirm-b-v2", v2.ID)
	if err != nil || second.VersionID != v2.ID {
		t.Fatalf("new confirmer could not confirm v2: %#v %v", second, err)
	}
	detail, err := s.ProjectNoteGetProjectDetail(ctx, designer, project.ID)
	if err != nil || len(detail.Confirmations) != 2 {
		t.Fatalf("confirmation rows = %d err=%v", len(detail.Confirmations), err)
	}
}

func TestProjectNoteRevokingCurrentConfirmerClearsDesignation(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, _, _ := seedProjectNote(t, s, designer, 101)
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	before, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ProjectNoteRevokeMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	after, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil || after.ConfirmerID != 0 || after.Revision != before.Revision+1 {
		t.Fatalf("confirmer not cleared atomically: before=%#v after=%#v err=%v", before, after, err)
	}
}

func TestProjectNoteOpenKeepsActualSharerAndSuppressesSelfNotice(t *testing.T) {
	s, designer, _ := projectNoteFixture(t)
	_, _, _, share := seedProjectNote(t, s, designer, designer.Actor)
	fact, err := s.ProjectNoteOpenShare(context.Background(), share.Token, designer.Actor, "open-event-0001")
	if err != nil {
		t.Fatal(err)
	}
	if fact.ActualSharerID != designer.Actor || fact.Notify {
		t.Fatalf("unexpected self-open fact: %#v", fact)
	}
}

func TestProjectNoteDesignerGrantFailureClosesMemberRead(t *testing.T) {
	s, designer, _ := projectNoteFixture(t)
	_, _, _, share := seedProjectNote(t, s, designer, 101)
	s.IsContentOperator = func(context.Context, int64, string) (bool, error) { return false, errors.New("directory unavailable") }
	if _, err := s.ProjectNoteReadShare(context.Background(), share.Token, 101); err == nil {
		t.Fatal("grant lookup failure must fail closed")
	}
}

func TestProjectNoteMediaUsesFrozenAuthorizedSnapshot(t *testing.T) {
	ctx := context.Background()
	s, designer, other := projectNoteFixture(t)
	project, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "含图方案", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	asset := Asset{ID: "asset-0001", Kind: "image", URL: projectNoteMediaURL(project.ID, "asset-0001"), Width: 1200, Height: 800, MIME: "image/jpeg"}
	operation, already, err := s.ProjectNotePrepareMedia(ctx, designer, project.ID, asset, strings.Repeat("a", 64), "upload")
	if err != nil || already || operation == "" {
		t.Fatalf("prepare private media: op=%q already=%v err=%v", operation, already, err)
	}
	retryOperation, already, err := s.ProjectNotePrepareMedia(ctx, designer, project.ID, asset, strings.Repeat("a", 64), "upload")
	if err != nil || already || retryOperation != operation {
		t.Fatalf("pending retry: op=%q already=%v err=%v", retryOperation, already, err)
	}
	privateMedia, err := s.ProjectNoteFinalizeMedia(ctx, designer, project.ID, asset.ID, operation)
	if err != nil || privateMedia.Asset != asset {
		t.Fatalf("finalize private media: %#v %v", privateMedia, err)
	}
	if _, err = s.Media(ctx, &designer, asset.ID); err == nil {
		t.Fatal("private project media became readable through generic media API")
	}
	generic, err := s.ListMedia(ctx, designer)
	if err != nil || len(generic.Items.([]Asset)) != 0 {
		t.Fatalf("private media leaked into generic list: %#v %v", generic, err)
	}
	if _, err = s.ProjectNoteGetMedia(ctx, other, project.ID, asset.ID); err == nil {
		t.Fatal("same-owner designer read another designer's private media")
	}
	retryOperation, already, err = s.ProjectNotePrepareMedia(ctx, designer, project.ID, asset, strings.Repeat("a", 64), "upload")
	if err != nil || !already || retryOperation != operation {
		t.Fatalf("finalized retry: op=%q already=%v err=%v", retryOperation, already, err)
	}
	privateList, err := s.ProjectNoteListMedia(ctx, designer, project.ID, 50, "")
	if err != nil || len(privateList.Items) != 1 || privateList.Items[0].Asset != asset {
		t.Fatalf("private media list: %#v %v", privateList, err)
	}
	if _, err = s.ProjectNoteInviteMember(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	note, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "含图首版", Body: `{"schema":1,"blocks":[{"kind":"image","media_id":"asset-0001"}]}`, BodyFormat: "article_v2", MediaIDs: []string{"asset-0001"}})
	if err != nil {
		t.Fatal(err)
	}
	version, err := s.ProjectNoteFreezeVersion(ctx, designer, note.ID, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "share-media-key")
	if err != nil {
		t.Fatal(err)
	}
	shareView, viewErr := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if viewErr != nil {
		t.Fatal(viewErr)
	}
	mediaIdentity := ProjectNoteInteractionIdentity{ActorID: 101, OperationID: "frozen-media-read"}
	frozenVersion := shareView.Version.ID
	got, err := s.ProjectNoteReadShareMediaWithIdentity(ctx, share.Token, 101, asset.ID, &frozenVersion, &mediaIdentity)
	if err != nil || got != asset {
		t.Fatalf("read frozen media: %#v %v", got, err)
	}
	replayed, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "share-media-key")
	if err != nil || !replayed.Replayed || replayed.Token != "" || replayed.ID != share.ID {
		t.Fatalf("unsafe share replay: %#v %v", replayed, err)
	}
}

func TestProjectNoteRejectsGenericOwnerMediaAsPrivateReference(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	asset := Asset{ID: "generic-asset-1", Kind: "image", URL: "/api/v1/miniprogram/tracking/media/generic-asset-1", Width: 1200, Height: 800, MIME: "image/jpeg"}
	if err := s.AddMedia(ctx, designer, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	project, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "隔离媒体方案", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "不得引用", Body: `{"schema":1,"blocks":[{"kind":"image","media_id":"generic-asset-1"}]}`, BodyFormat: "article_v2", MediaIDs: []string{asset.ID}})
	if err == nil {
		t.Fatal("generic owner media was accepted as private project media")
	}
}

func TestProjectNoteArticleUpgradesPreserveExplicitAttachments(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "附件保留方案", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	document := Asset{ID: "document-asset-001", Kind: "document", URL: projectNoteMediaURL(project.ID, "document-asset-001"), MIME: "application/pdf", Title: "施工清单.pdf"}
	image := Asset{ID: "body-image-asset-1", Kind: "image", URL: projectNoteMediaURL(project.ID, "body-image-asset-1"), Width: 1200, Height: 800, MIME: "image/jpeg"}
	seedProjectNoteMediaRecord(t, s, project, document)
	seedProjectNoteMediaRecord(t, s, project, image)

	body := `{"schema":1,"blocks":[{"kind":"paragraph","text":"设计说明见附件"}]}`
	note, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{
		Title: "升级前", Body: body, BodyFormat: "article_v2", MediaIDs: []string{document.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(note.MediaIDs) != 1 || note.MediaIDs[0] != document.ID {
		t.Fatalf("created attachments = %#v", note.MediaIDs)
	}

	structured := `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案一"},{"kind":"image","media_id":"body-image-asset-1"}]}`
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{
		Title: "升级后", Body: structured, BodyFormat: "article_v2", CoverID: image.ID, MediaIDs: []string{image.ID, document.ID},
	}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.MediaIDs) != 2 || updated.MediaIDs[0] != image.ID || updated.MediaIDs[1] != document.ID {
		t.Fatalf("saved attachments = %#v", updated.MediaIDs)
	}
	version, err := s.ProjectNoteFreezeVersion(ctx, designer, note.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(version.Media) != 2 || version.Media[0].ID != image.ID || version.Media[1].ID != document.ID {
		t.Fatalf("version attachments = %#v", version.Media)
	}
}

func TestProjectNoteRejectsBodyReferenceWithoutExplicitMedia(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "引用校验方案", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{
		Title:      "缺显式引用",
		Body:       `{"schema":1,"blocks":[{"kind":"image","media_id":"missing-asset-1"}]}`,
		BodyFormat: "article_v2",
	})
	if err == nil {
		t.Fatal("body reference without explicit private media was accepted")
	}
}

func TestProjectNoteDetailIsBoundedAndDoesNotReturnFrozenBodies(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, share := seedProjectNote(t, s, designer, 101)
	for actor := int64(200); actor < 251; actor++ {
		if _, err := s.ProjectNoteInviteMember(ctx, designer, project.ID, actor); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := s.ProjectNoteGetProjectDetail(ctx, designer, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Members) != 50 || !detail.Truncated.Members {
		t.Fatalf("unbounded members: %d %#v", len(detail.Members), detail.Truncated)
	}
	if len(detail.Versions) != 1 || detail.Versions[0].ID != version.ID || len(detail.Shares) != 1 || detail.Shares[0].ID != share.ID {
		t.Fatalf("restore payload missing or request row leaked: %#v", detail)
	}
	if detail.Shares[0].Token != "" {
		t.Fatal("detail leaked raw share token")
	}
}

func TestProjectNoteShareViewOnlyAggregatesFixedVersion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, v1, share1 := seedProjectNote(t, s, designer, 101)
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	feedback1, err := s.ProjectNoteAddFeedback(ctx, share1.Token, 101, "版本一反馈", "version-one-feedback")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteResolveFeedback(ctx, designer, feedback1.ID, "版本一已处理", "version-one-resolve"); err != nil {
		t.Fatal(err)
	}
	confirmation, err := s.ProjectNoteConfirmShare(ctx, share1.Token, 101, "version-one-confirm", v1.ID)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "二版", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案二"}]}`, BodyFormat: "article_v2"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share2, err := s.ProjectNoteCreateLiveShare(ctx, designer, v2.ID, s.Now().Add(time.Hour), "version-two-share")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, share2.Token, 101, "版本二反馈", "", "version-two-feedback", &v2.ID); err != nil {
		t.Fatal(err)
	}
	view, err := s.ProjectNoteReadShare(ctx, share1.Token, 101)
	if err != nil {
		t.Fatal(err)
	}
	if view.Version.ID != v1.ID || len(view.Feedbacks) != 1 || view.Feedbacks[0].VersionID != v1.ID || len(view.Resolutions) != 1 || view.Confirmation == nil || view.Confirmation.ID != confirmation.ID || view.CanConfirm {
		t.Fatalf("cross-version activity leaked: %#v", view)
	}
}

func requireProjectNoteStatus(t *testing.T, err error, status int) {
	t.Helper()
	var known *Error
	if !errors.As(err, &known) || known.Status != status {
		t.Fatalf("status = %v, want %d", err, status)
	}
}

func TestProjectNoteShareLikeCountsEachAccountOnceAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, _, version, share := seedProjectNote(t, s, designer, 101)
	_, err := s.ProjectNoteSetShareLike(ctx, share.Token, 0, true, "like-key-anonymous", nil)
	requireProjectNoteStatus(t, err, 401)
	_, err = s.ProjectNoteSetShareLike(ctx, share.Token, 101, true, "bad", nil)
	requireProjectNoteStatus(t, err, 400)
	stale := hash("another-version")
	_, err = s.ProjectNoteSetShareLike(ctx, share.Token, 101, true, "like-key-stale", &stale)
	requireProjectNoteStatus(t, err, 409)
	first, err := s.ProjectNoteSetShareLike(ctx, share.Token, 101, true, "like-key-first", &version.ID)
	if err != nil || !first.Active || first.Count != 1 {
		t.Fatalf("first like = %#v %v", first, err)
	}
	if again, err := s.ProjectNoteSetShareLike(ctx, share.Token, 101, true, "like-key-again", &version.ID); err != nil || again.Count != 1 {
		t.Fatalf("repeated like changed the count: %#v %v", again, err)
	}
	other, err := s.ProjectNoteSetShareLike(ctx, share.Token, 102, true, "like-key-other", &version.ID)
	if err != nil || other.Count != 2 {
		t.Fatalf("second account like = %#v %v", other, err)
	}
	mine, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || mine.LikeCount != 2 || !mine.Liked {
		t.Fatalf("liker view = count %d liked %v err=%v", mine.LikeCount, mine.Liked, err)
	}
	encoded, err := json.Marshal(mine)
	if err != nil || !strings.Contains(string(encoded), `"like_count":2`) || !strings.Contains(string(encoded), `"liked":true`) {
		t.Fatalf("view like fields = %s err=%v", encoded, err)
	}
	removed, err := s.ProjectNoteSetShareLike(ctx, share.Token, 101, false, "like-key-remove", &version.ID)
	if err != nil || removed.Active || removed.Count != 1 {
		t.Fatalf("unlike = %#v %v", removed, err)
	}
	if repeated, err := s.ProjectNoteSetShareLike(ctx, share.Token, 101, false, "like-key-remove-again", &version.ID); err != nil || repeated.Count != 1 {
		t.Fatalf("repeated unlike changed the count: %#v %v", repeated, err)
	}
	if mine, err = s.ProjectNoteReadShare(ctx, share.Token, 101); err != nil || mine.LikeCount != 1 || mine.Liked {
		t.Fatalf("unliker view = count %d liked %v err=%v", mine.LikeCount, mine.Liked, err)
	}
	if err = s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteSetShareLike(ctx, share.Token, 102, true, "like-key-revoked", &version.ID)
	requireProjectNoteStatus(t, err, 404)
}

func TestProjectNoteShareLikeIsVersionBoundAndSharedAcrossLinks(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, v1, share1 := seedProjectNote(t, s, designer, 101)
	live, err := s.ProjectNoteCreateLiveShare(ctx, designer, v1.ID, s.Now().Add(time.Hour), "like-live-key")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteSetShareLike(ctx, live.Token, 101, true, "like-live-no-version", nil)
	requireProjectNoteStatus(t, err, 400)
	_, err = s.ProjectNoteSetShareLikeWithIdentity(ctx, live.Token, 101, true, "like-live-no-identity", &v1.ID, nil)
	requireProjectNoteStatus(t, err, 400)
	mismatch := ProjectNoteInteractionIdentity{ActorID: 102, OperationID: "like-live-attempt-a"}
	_, err = s.ProjectNoteSetShareLikeWithIdentity(ctx, live.Token, 101, true, "like-live-mismatch", &v1.ID, &mismatch)
	requireProjectNoteStatus(t, err, 403)
	identity := ProjectNoteInteractionIdentity{ActorID: 101, OperationID: "like-live-attempt-a"}
	state, err := s.ProjectNoteSetShareLikeWithIdentity(ctx, live.Token, 101, true, "like-live-first", &v1.ID, &identity)
	if err != nil || state.Count != 1 {
		t.Fatalf("live like = %#v %v", state, err)
	}
	// 同一账号换一条链接打开同一版本：已经赞过，不重复计数。
	if state, err = s.ProjectNoteSetShareLike(ctx, share1.Token, 101, true, "like-fixed-same-version", &v1.ID); err != nil || state.Count != 1 {
		t.Fatalf("same account liked twice through another link: %#v %v", state, err)
	}
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "二版", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案二"}]}`, BodyFormat: "article_v2"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ProjectNoteSetShareLikeWithIdentity(ctx, live.Token, 101, false, "like-live-stale", &v1.ID, &identity)
	requireProjectNoteStatus(t, err, 409)
	// 赞不跨版本延续：新版本从 0 开始。
	advanced, err := s.ProjectNoteReadShare(ctx, live.Token, 101)
	if err != nil || advanced.Version.ID != v2.ID || advanced.LikeCount != 0 || advanced.Liked {
		t.Fatalf("like carried over to the new version: version=%s count=%d liked=%v err=%v", advanced.Version.ID, advanced.LikeCount, advanced.Liked, err)
	}
	if state, err = s.ProjectNoteSetShareLikeWithIdentity(ctx, live.Token, 101, true, "like-live-second", &v2.ID, &identity); err != nil || state.Count != 1 {
		t.Fatalf("live like on new version = %#v %v", state, err)
	}
	fixed1, err := s.ProjectNoteReadShare(ctx, share1.Token, 101)
	if err != nil || fixed1.LikeCount != 1 || !fixed1.Liked {
		t.Fatalf("old version lost its like: count %d liked %v err=%v", fixed1.LikeCount, fixed1.Liked, err)
	}
	if state, err = s.ProjectNoteSetShareLikeWithIdentity(ctx, live.Token, 101, false, "like-live-remove", &v2.ID, &identity); err != nil || state.Count != 0 {
		t.Fatalf("live unlike = %#v %v", state, err)
	}
	if fixed1, err = s.ProjectNoteReadShare(ctx, share1.Token, 101); err != nil || fixed1.LikeCount != 1 || !fixed1.Liked {
		t.Fatalf("unlike on the new version touched the old one: count %d liked %v err=%v", fixed1.LikeCount, fixed1.Liked, err)
	}
}

// 小程序在没有图片时把图文笔记存成纯文字、没有视频时把视频笔记存成未完成草稿。这里固定服务端对这两种存法的态度。
func TestProjectNoteUnfinishedLayoutNotesSaveButVideoDraftNeverFreezes(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, _, _ := seedProjectNote(t, s, designer, 101)
	// 只有段落的正文不能标成「图文」：所以小程序在没有图片时存纯文字。
	_, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "只有说明", Body: `{"schema":1,"presentation":"gallery","blocks":[{"kind":"paragraph","text":"说明"}]}`, BodyFormat: "article_v2"})
	requireProjectNoteStatus(t, err, 400)
	plain, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "只有说明", Body: "说明", BodyFormat: "plain"})
	if err != nil {
		t.Fatalf("plain text note rejected: %v", err)
	}
	// 没有视频的视频笔记存成未完成草稿：可以保存，重新打开仍是视频笔记。
	const unfinished = `{"schema":1,"presentation":"video","draft_only":true,"blocks":[{"kind":"paragraph","text":"漫游说明"}]}`
	draft, err := s.ProjectNoteSaveNote(ctx, designer, plain.ID, ProjectNoteDraft{Title: "漫游", Body: unfinished, BodyFormat: "article_v2"}, plain.Revision)
	if err != nil {
		t.Fatalf("unfinished video draft rejected: %v", err)
	}
	// 但未完成的草稿不能冻结成版本：版本是发给客户的东西，和内容创作的规则一样。
	if _, err = s.ProjectNoteFreezeVersion(ctx, designer, draft.ID, draft.Revision); err == nil {
		t.Fatal("unfinished video draft froze into a sendable version")
	} else {
		requireProjectNoteStatus(t, err, 400)
	}
	video := Asset{ID: "video-asset-0001", Kind: "video", URL: projectNoteMediaURL(project.ID, "video-asset-0001"), MIME: "video/mp4"}
	seedProjectNoteMediaRecord(t, s, project, video)
	complete, err := s.ProjectNoteSaveNote(ctx, designer, draft.ID, ProjectNoteDraft{Title: "漫游", Body: `{"schema":1,"presentation":"video","blocks":[{"kind":"video","media_id":"video-asset-0001","caption":""},{"kind":"paragraph","text":"漫游说明"}]}`, BodyFormat: "article_v2", MediaIDs: []string{video.ID}}, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteFreezeVersion(ctx, designer, complete.ID, complete.Revision); err != nil {
		t.Fatalf("video note with its video could not freeze: %v", err)
	}
}

func TestProjectNoteOpenNoticeIsAtomicAndEligibilityRechecksShare(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, _, share := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	calls := 0
	s.OnNoticeEvent = func(_ context.Context, notice NoticeEvent) error {
		calls++
		if notice.Kind != "project_note_open" || notice.RecipientID != designer.Actor || notice.VisitorKey != "u:101" || notice.ProjectID != project.ID {
			t.Fatalf("wrong notice: %#v", notice)
		}
		return errors.New("projection unavailable")
	}
	if _, err := s.ProjectNoteOpenShare(ctx, share.Token, 101, "project-open-event"); err == nil {
		t.Fatal("projection failure did not roll back open")
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	if _, ok := rows[projectNoteOpenKind+":project-open-event"]; ok {
		t.Fatal("open committed without notice projection")
	}
	if _, ok := rows["notice_event:project-open-event"]; ok {
		t.Fatal("notice committed without projection")
	}
	s.OnNoticeEvent = func(context.Context, NoticeEvent) error { calls++; return nil }
	fact, err := s.ProjectNoteOpenShare(ctx, share.Token, 101, "project-open-event")
	if err != nil || !fact.Notify || calls != 2 {
		t.Fatalf("open notice: %#v calls=%d err=%v", fact, calls, err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || !ok {
		t.Fatalf("eligible=%v err=%v", ok, err)
	}
	if err = s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || ok {
		t.Fatalf("revoked eligible=%v err=%v", ok, err)
	}
}

func TestProjectNoteViewRecordsIdentifiedViewerWithoutCreatingReceipt(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, share := seedProjectNote(t, s, designer, 101)

	fact, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-event", true)
	if err != nil {
		t.Fatal(err)
	}
	if !fact.Recorded || fact.ActorID != 101 || fact.ProjectID != project.ID || fact.VersionID != version.ID || fact.ShareID != share.ID || fact.Title != version.Title || fact.Revision != version.Revision {
		t.Fatalf("view fact mismatch: %#v", fact)
	}
	replayed, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-event", true)
	if err != nil || replayed != fact {
		t.Fatalf("idempotent replay = %#v err=%v", replayed, err)
	}
	otherShare, err := s.ProjectNoteCreateShare(ctx, designer, version.ID, s.Now().Add(2*time.Hour), "project-view-other-share")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteViewShare(ctx, otherShare.Token, 101, otherShare.VersionID, "project-view-event", true); err == nil {
		t.Fatal("another share reused a view event")
	}
	if _, err = s.ProjectNoteViewShare(ctx, share.Token, 102, share.VersionID, "project-view-event", true); err == nil {
		t.Fatal("another account reused a view event")
	}
	if _, err = s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-without-profile", false); err == nil {
		t.Fatal("unconfirmed profile created a named view")
	}

	self, err := s.ProjectNoteViewShare(ctx, share.Token, designer.Actor, share.VersionID, "project-view-self", true)
	if err != nil || self.Recorded {
		t.Fatalf("designer preview recorded: %#v err=%v", self, err)
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	if _, ok := rows[projectNoteViewKind+":project-view-self"]; ok {
		t.Fatal("designer preview wrote a view fact")
	}
	if _, ok := rows[projectNoteOpenKind+":project-view-event"]; ok {
		t.Fatal("automatic view was stored as an explicit receipt")
	}
	if _, ok := rows["notice_event:project-view-event"]; ok {
		t.Fatal("automatic view notified while browse notices are disabled")
	}
}

// 原笔记删除后固定快照仍可读、仍可登记具名查看，但收件对象已随笔记退场，
// 不得再宣称或排队一条无法送达的提醒。
func TestArchivedProjectNoteViewKeepsFactWithoutQueuingUndeliverableNotice(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, share := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	if _, err := s.ProjectNoteDelete(ctx, designer, note.ID, note.Revision); err != nil {
		t.Fatal(err)
	}
	shown, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || shown.Version.ID != version.ID {
		t.Fatalf("archived version unreadable: %v", err)
	}
	view, err := s.ProjectNoteViewShare(ctx, share.Token, 101, version.ID, "archived-view-test", true)
	if err != nil || !view.Recorded {
		t.Fatalf("archived view fact missing: %+v %v", view, err)
	}
	if view.Notify {
		t.Fatal("archived snapshot view advertised a notification")
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	if _, found := rows["notice_event:archived-view-test"]; found {
		t.Fatal("created a queue row for a reminder that cannot be delivered")
	}
}

// 归档后的固定快照保留阅读，但不再接受新的主动阅读回执：客户无法对一份
// 已退场的管理对象「确认已读」，已确认的历史回执不受影响。
func TestProjectNoteArchivedSnapshotRemainsReadableWithoutNewReceipt(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, share := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	if _, err := s.ProjectNoteDelete(ctx, designer, note.ID, note.Revision); err != nil {
		t.Fatal(err)
	}
	if shown, err := s.ProjectNoteReadShare(ctx, share.Token, 101); err != nil || shown.Version.ID != version.ID {
		t.Fatalf("fixed archive cannot be read: %v", err)
	}
	if _, err := s.ProjectNoteOpenShare(ctx, share.Token, 101, "archive-receipt-blocked"); trackingStatus(err) != 410 {
		t.Errorf("archived note accepted new receipt: %v", err)
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	for _, kind := range []string{projectNoteOpenKind, "notice_event"} {
		if _, ok := rows[kind+":archive-receipt-blocked"]; ok {
			t.Errorf("archived note wrote %s", kind)
		}
	}
}

func TestProjectNoteViewNoticeIsAtomicAndEligibilityRechecksShare(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, share := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	calls := 0
	s.OnNoticeEvent = func(_ context.Context, notice NoticeEvent) error {
		calls++
		if notice.Kind != "project_note_open" || notice.ID != "project-view-notice-event" || notice.RecipientID != designer.Actor || notice.VisitorKey != "u:101" || notice.ProjectID != project.ID || notice.ContentID != version.ID || notice.ShareID != share.ID || notice.Route != ProjectNoteNoticeRoute {
			t.Fatalf("wrong notice: %#v", notice)
		}
		return errors.New("projection unavailable")
	}
	if _, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-notice-event", true); err == nil {
		t.Fatal("projection failure did not roll back view")
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	if _, ok := rows[projectNoteViewKind+":project-view-notice-event"]; ok {
		t.Fatal("view committed without notice projection")
	}
	if _, ok := rows["notice_event:project-view-notice-event"]; ok {
		t.Fatal("notice committed without projection")
	}
	s.OnNoticeEvent = func(context.Context, NoticeEvent) error { calls++; return nil }
	if _, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-notice-event", true); err != nil || calls != 2 {
		t.Fatalf("view notice: calls=%d err=%v", calls, err)
	}
	if _, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-notice-event", true); err != nil || calls != 2 {
		t.Fatalf("replay re-emitted the notice: calls=%d err=%v", calls, err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, "project-view-notice-event", designer.Actor, "owner-a"); err != nil || !ok {
		t.Fatalf("eligible=%v err=%v", ok, err)
	}
	if err := s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, "project-view-notice-event", designer.Actor, "owner-a"); err != nil || ok {
		t.Fatalf("revoked eligible=%v err=%v", ok, err)
	}
}

func TestProjectNoteViewNoticePresentationNamesViewerAndVersion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, share := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	s.OnNoticeEvent = func(context.Context, NoticeEvent) error { return nil }
	if _, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-presentation", true); err != nil {
		t.Fatal(err)
	}
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "张宅方案终稿", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案二"}]}`, BodyFormat: "article_v2"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share2, err := s.ProjectNoteCreateShare(ctx, designer, v2.ID, s.Now().Add(time.Hour), "project-view-presentation-v2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteViewShare(ctx, share2.Token, 101, share2.VersionID, "project-view-presentation-v2", true); err != nil {
		t.Fatal(err)
	}
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		if len(ids) != 1 || ids[0] != 101 {
			t.Fatalf("unscoped profile ids=%v", ids)
		}
		return map[int64]VisitorProfile{101: {Nickname: "张业主"}}, nil
	}
	// A project notice follows project ownership; the my-shares view grant is not required.
	material := Scope{Tenant: "org-a", Actor: designer.Actor, Owners: []string{"owner-a"}, Manage: true}
	for eventID, title := range map[string]string{"project-view-presentation": version.Title, "project-view-presentation-v2": "张宅方案终稿 V2"} {
		got, ok, err := s.BrowseNoticePresentation(ctx, material, designer.Actor, eventID)
		if err != nil || !ok || got.VisitorName != "张业主" || got.ContentTitle != title {
			t.Fatalf("%s: got=%+v eligible=%v err=%v", eventID, got, ok, err)
		}
	}
	for _, scope := range []Scope{
		{Tenant: "other", Actor: designer.Actor, Owners: []string{"owner-a"}, Manage: true},
		{Tenant: "org-a", Actor: 101, Owners: []string{"owner-a"}, View: true},
		{Tenant: "org-a", Actor: designer.Actor, Owners: []string{"other"}, Manage: true},
	} {
		if got, ok, err := s.BrowseNoticePresentation(ctx, scope, scope.Actor, "project-view-presentation"); ok || got != (BrowseNoticePresentation{}) {
			t.Fatalf("unauthorized presentation leaked: %+v eligible=%v err=%v", got, ok, err)
		}
	}
	if got, ok, err := s.BrowseNoticePresentation(ctx, material, designer.Actor, "project-view-missing"); err != nil || ok || got != (BrowseNoticePresentation{}) {
		t.Fatalf("missing view: got=%+v eligible=%v err=%v", got, ok, err)
	}
}

func TestProjectNoteOpenReceiptPresentationNamesViewerAndVersion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, share := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	if _, err := s.ProjectNoteOpenShare(ctx, share.Token, 101, "project-receipt-presentation"); err != nil {
		t.Fatal(err)
	}
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "张宅方案终稿", Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"方案二"}]}`, BodyFormat: "article_v2"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	share2, err := s.ProjectNoteCreateShare(ctx, designer, v2.ID, s.Now().Add(time.Hour), "project-receipt-presentation-v2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteOpenShare(ctx, share2.Token, 101, "project-receipt-presentation-v2"); err != nil {
		t.Fatal(err)
	}
	s.ResolveVisitorProfiles = func(_ context.Context, ids []int64) (map[int64]VisitorProfile, error) {
		return map[int64]VisitorProfile{101: {Nickname: "张业主"}}, nil
	}
	// A receipt is offered the visitor template too, so it must name the version
	// that was opened instead of a fallback.
	material := Scope{Tenant: "org-a", Actor: designer.Actor, Owners: []string{"owner-a"}, Manage: true}
	for eventID, title := range map[string]string{"project-receipt-presentation": version.Title, "project-receipt-presentation-v2": "张宅方案终稿 V2"} {
		got, ok, err := s.BrowseNoticePresentation(ctx, material, designer.Actor, eventID)
		if err != nil || !ok || got.VisitorName != "张业主" || got.ContentTitle != title {
			t.Fatalf("%s: got=%+v eligible=%v err=%v", eventID, got, ok, err)
		}
	}
}

func TestProjectNoteViewNoticeStopsWhenShareExpiresOrViewerIsDeleted(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, _, version, share := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	s.OnNoticeEvent = func(context.Context, NoticeEvent) error { return nil }
	expiring, err := s.ProjectNoteCreateShare(ctx, designer, version.ID, s.Now().Add(time.Minute), "project-view-expiring-share")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteViewShare(ctx, expiring.Token, 101, expiring.VersionID, "project-view-expiring", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-deleted", true); err != nil {
		t.Fatal(err)
	}
	now := s.Now
	s.Now = func() time.Time { return now().Add(2 * time.Minute) }
	if ok, err := s.ProjectNoteNoticeEligible(ctx, "project-view-expiring", designer.Actor, "owner-a"); err != nil || ok {
		t.Fatalf("expired share eligible=%v err=%v", ok, err)
	}
	s.Now = now
	if ok, err := s.ProjectNoteNoticeEligible(ctx, "project-view-deleted", designer.Actor, "owner-a"); err != nil || !ok {
		t.Fatalf("live share eligible=%v err=%v", ok, err)
	}
	if err := s.transaction(ctx, func(r Repository) error {
		return r.Put(record("deletion", "u:101", "", s.Now(), deletionMark{DeletedAt: s.Now()}))
	}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, "project-view-deleted", designer.Actor, "owner-a"); err != nil || ok {
		t.Fatalf("deleted viewer eligible=%v err=%v", ok, err)
	}
}

func TestProjectNotePrivacyDeletionRemovesSelectedVisitorViewFacts(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, share := seedProjectNote(t, s, designer, 101)
	if _, err := s.ProjectNoteInviteMember(ctx, designer, project.ID, 102); err != nil {
		t.Fatal(err)
	}
	s.NoticeRules.BrowseEnabled = true
	for _, visit := range []struct {
		actor int64
		event string
	}{{101, "project-view-user-101"}, {102, "project-view-user-102"}} {
		if _, err := s.ProjectNoteViewShare(ctx, share.Token, visit.actor, share.VersionID, visit.event, true); err != nil {
			t.Fatal(err)
		}
	}
	done, err := s.DeleteVisitorProgress(ctx, designer, "u:101", "本人请求", 0)
	if err != nil || !done {
		t.Fatalf("delete visitor: done=%v err=%v", done, err)
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	// A view and the notice it raised leave together; the other member stays.
	for _, kind := range []string{projectNoteViewKind, "notice_event"} {
		if _, ok := rows[kind+":project-view-user-101"]; ok {
			t.Fatalf("selected visitor %s survived deletion", kind)
		}
		if _, ok := rows[kind+":project-view-user-102"]; !ok {
			t.Fatalf("other project member %s was deleted", kind)
		}
	}
	if _, ok := rows[projectNoteVersionKind+":"+version.ID]; !ok {
		t.Fatal("privacy deletion removed frozen version")
	}
	if _, err := s.ProjectNoteReadShare(ctx, share.Token, 101); err != nil {
		t.Fatalf("privacy tombstone incorrectly blocked private business read: %v", err)
	}
	if _, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "project-view-after-delete", true); err == nil {
		t.Fatal("privacy-deleted visitor created a new view fact")
	}
}

func TestProjectNoteViewRejectsRevokedShareAndDeletedViewer(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, _, share := seedProjectNote(t, s, designer, 101)
	if err := s.transaction(ctx, func(r Repository) error {
		return r.Put(record("deletion", "u:101", project.Owner, s.Now(), map[string]any{}))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteViewShare(ctx, share.Token, 101, share.VersionID, "deleted-viewer-event", true); err == nil {
		t.Fatal("deleted visitor created a named view")
	}
	if err := s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectNoteViewShare(ctx, share.Token, 102, share.VersionID, "revoked-view-event", true); err == nil {
		t.Fatal("revoked share created a named view")
	}
}

func TestProjectNoteLiveOpenNoticeFollowsAdvancedVersion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, _, legacyShare := seedProjectNote(t, s, designer, 101)
	liveShare, err := s.ProjectNoteCreateLiveShare(ctx, designer, legacyShare.VersionID, s.Now().Add(time.Hour), "live-notice-key")
	if err != nil || !liveShare.Live {
		t.Fatalf("create live share: %#v %v", liveShare, err)
	}
	if _, err = s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "新版", Body: "新版正文", BodyFormat: "plain"}, note.Revision); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	s.NoticeRules.BrowseEnabled = true
	s.OnNoticeEvent = func(context.Context, NoticeEvent) error { return nil }
	latest, err := s.ProjectNoteReadShare(ctx, liveShare.Token, 101)
	if err != nil {
		t.Fatal(err)
	}
	fact, err := s.ProjectNoteOpenShareWithVersion(ctx, liveShare.Token, 101, "live-open-after-update", &latest.Version.ID)
	if err != nil || fact.VersionID == legacyShare.VersionID {
		t.Fatalf("open advanced live share: %#v %v", fact, err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || !ok {
		t.Fatalf("advanced live open eligible=%v err=%v", ok, err)
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	openKey := projectNoteOpenKind + ":" + fact.ID
	open := rows[openKey]
	var opened ProjectNoteOpenFact
	if err = json.Unmarshal(open.Payload, &opened); err != nil {
		t.Fatal(err)
	}
	opened.NoteID = "other-note-000000000000"
	open.Payload = marshal(opened)
	rows[openKey] = open
	noticeKey := "notice_event:" + fact.ID
	notice := rows[noticeKey]
	notice.Content = opened.VersionID
	rows[noticeKey] = notice
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || ok {
		t.Fatalf("wrong-note live open eligible=%v err=%v", ok, err)
	}
}

func TestProjectNoteLegacyOpenNoticeRejectsOtherVersion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, _, legacyShare := seedProjectNote(t, s, designer, 101)
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "二版", Body: "二版正文", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	s.NoticeRules.BrowseEnabled = true
	s.OnNoticeEvent = func(context.Context, NoticeEvent) error { return nil }
	fact, err := s.ProjectNoteOpenShare(ctx, legacyShare.Token, 101, "legacy-open-pinned-version")
	if err != nil || fact.VersionID != legacyShare.VersionID {
		t.Fatalf("legacy open fact: %#v %v", fact, err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || !ok {
		t.Fatalf("pinned legacy open eligible=%v err=%v", ok, err)
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	openKey := projectNoteOpenKind + ":" + fact.ID
	open := rows[openKey]
	var opened ProjectNoteOpenFact
	if err = json.Unmarshal(open.Payload, &opened); err != nil {
		t.Fatal(err)
	}
	opened.VersionID = v2.ID
	open.Payload = marshal(opened)
	rows[openKey] = open
	noticeKey := "notice_event:" + fact.ID
	notice := rows[noticeKey]
	notice.Content = v2.ID
	rows[noticeKey] = notice
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || ok {
		t.Fatalf("version-mismatched legacy open eligible=%v err=%v", ok, err)
	}
}

func TestProjectNoteLegacyOpenNoticeStopsAfterNoteDeletion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, _, legacyShare := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	s.OnNoticeEvent = func(context.Context, NoticeEvent) error { return nil }
	fact, err := s.ProjectNoteOpenShare(ctx, legacyShare.Token, 101, "legacy-open-before-delete")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteDelete(ctx, designer, note.ID, note.Revision); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || ok {
		t.Fatalf("deleted legacy notice eligible=%v err=%v", ok, err)
	}
}

func TestProjectNoteOpenReplayRejectsAdvancedVersion(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, _, legacyShare := seedProjectNote(t, s, designer, 101)
	liveShare, err := s.ProjectNoteCreateLiveShare(ctx, designer, legacyShare.VersionID, s.Now().Add(time.Hour), "replay-version-key")
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.ProjectNoteReadShare(ctx, liveShare.Token, 101)
	if err != nil {
		t.Fatal(err)
	}
	event := "open-replay-version-event"
	if _, err = s.ProjectNoteOpenShareWithVersion(ctx, liveShare.Token, 101, event, &first.Version.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "新版", Body: "新版正文", BodyFormat: "plain"}, note.Revision); err != nil {
		t.Fatal(err)
	}
	latest, err := s.ProjectNoteReadShare(ctx, liveShare.Token, 101)
	if err != nil || latest.Version.ID == first.Version.ID {
		t.Fatalf("latest live view: %#v %v", latest, err)
	}
	if _, err = s.ProjectNoteOpenShareWithVersion(ctx, liveShare.Token, 101, event, &latest.Version.ID); err == nil {
		t.Fatal("replay accepted an event ID bound to the older version")
	}
	reopened, err := s.ProjectNoteOpenShareWithVersion(ctx, liveShare.Token, 101, "open-replay-latest-event", &latest.Version.ID)
	if err != nil || reopened.VersionID != latest.Version.ID {
		t.Fatalf("latest open after replay rejection: %#v %v", reopened, err)
	}
}

func TestProjectNotePrivacyDeletionOnlyRemovesSelectedVisitorOpenFacts(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, _, version, share := seedProjectNote(t, s, designer, 101)
	if _, err := s.ProjectNoteInviteMember(ctx, designer, project.ID, 102); err != nil {
		t.Fatal(err)
	}
	s.NoticeRules.BrowseEnabled = true
	for _, visit := range []struct {
		actor int64
		event string
	}{{101, "project-open-user-101"}, {102, "project-open-user-102"}} {
		view, err := s.ProjectNoteReadShare(ctx, share.Token, visit.actor)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ProjectNoteOpenShareWithVersion(ctx, share.Token, visit.actor, visit.event, &view.Version.ID); err != nil {
			t.Fatal(err)
		}
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	for _, event := range []string{"project-open-user-101", "project-open-user-102"} {
		if rows[projectNoteOpenKind+":"+event].Session != "" || rows["notice_event:"+event].Session != "" {
			t.Fatalf("project id was persisted as a tracking session for %s", event)
		}
	}
	done, err := s.DeleteVisitorProgress(ctx, designer, "u:101", "本人请求", 0)
	if err != nil || !done {
		t.Fatalf("delete visitor: done=%v err=%v", done, err)
	}
	rows = s.Store.(*memoryStore).data[s.Config.Tenant]
	for _, kind := range []string{projectNoteOpenKind, "notice_event"} {
		if _, ok := rows[kind+":project-open-user-101"]; ok {
			t.Fatalf("selected visitor %s survived deletion", kind)
		}
		if _, ok := rows[kind+":project-open-user-102"]; !ok {
			t.Fatalf("other project member %s was deleted", kind)
		}
	}
	if _, ok := rows["deletion_session:"+project.ID]; ok {
		t.Fatal("project id was turned into a session tombstone")
	}
	if _, ok := rows[projectNoteProjectKind+":"+project.ID]; !ok {
		t.Fatal("privacy deletion removed private project")
	}
	if _, ok := rows[projectNoteVersionKind+":"+version.ID]; !ok {
		t.Fatal("privacy deletion removed frozen version")
	}
	if _, err = s.ProjectNoteReadShare(ctx, share.Token, 101); err != nil {
		t.Fatalf("privacy tombstone incorrectly blocked private business read: %v", err)
	}
	if _, err = s.ProjectNoteOpenShare(ctx, share.Token, 101, "project-open-after-delete"); err == nil {
		t.Fatal("privacy-deleted visitor created a new raw open fact")
	}
	if _, ok := rows[projectNoteOpenKind+":project-open-after-delete"]; ok {
		t.Fatal("rejected open wrote a raw fact")
	}
}

func TestNonmemberShareReceiptKeepsNotificationEligibilityUntilShareRevoked(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, _, _, share := seedProjectNote(t, s, designer, 101)
	s.NoticeRules.BrowseEnabled = true
	fact, err := s.ProjectNoteOpenShare(ctx, share.Token, 102, "nonmember-open-notice")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || !ok {
		t.Fatalf("valid nonmember receipt filtered: %v %v", ok, err)
	}
	if err := s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ProjectNoteNoticeEligible(ctx, fact.ID, designer.Actor, "owner-a"); err != nil || ok {
		t.Fatalf("revoked share retained notice: %v %v", ok, err)
	}
}

func TestProjectNoteProjectListUsesSavedDraftCoverUntilDeleted(t *testing.T) {
	svc, designer, _ := projectNoteFixture(t)
	ctx := context.Background()
	project, err := svc.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "未固定草稿", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	cover := Asset{ID: "draft-cover-0001", Kind: "image", URL: projectNoteMediaURL(project.ID, "draft-cover-0001"), Width: 1000, Height: 800, MIME: "image/jpeg"}
	seedProjectNoteMediaRecord(t, svc, project, cover)
	note, err := svc.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "草稿封面", Body: "正文", BodyFormat: "plain", CoverID: cover.ID, MediaIDs: []string{cover.ID}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := svc.ProjectNoteListProjects(ctx, designer, 30, "", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].PreviewMedia == nil || page.Items[0].PreviewMedia.ID != cover.ID {
		t.Fatalf("draft preview = %+v, err=%v", page, err)
	}
	if _, err := svc.ProjectNoteDelete(ctx, designer, note.ID, note.Revision); err != nil {
		t.Fatal(err)
	}
	page, err = svc.ProjectNoteListProjects(ctx, designer, 30, "", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].PreviewMedia != nil {
		t.Fatalf("deleted draft preview = %+v, err=%v", page, err)
	}
}

type projectNoteGetFailureStore struct {
	*memoryStore
	kind string
}

type projectNoteGetFailureRepo struct {
	Repository
	store *projectNoteGetFailureStore
}

func (r projectNoteGetFailureRepo) Get(kind, id string) (Record, error) {
	if kind == r.store.kind {
		return Record{}, errors.New("active link read failed")
	}
	return r.Repository.Get(kind, id)
}

func (s *projectNoteGetFailureStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.memoryStore.Transaction(ctx, tenant, func(r Repository) error {
		return fn(projectNoteGetFailureRepo{Repository: r, store: s})
	})
}

func TestProjectNoteLatestFrozenVersionPrefersNewestEqualRevision(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, version, _ := seedProjectNote(t, s, designer, 101)
	newest := ProjectNoteVersion{ID: "version-equal-newest", ProjectID: project.ID, NoteID: note.ID, Revision: version.Revision, Title: "同号新快照", BodyFormat: "plain", FrozenAt: s.Now().Add(time.Minute)}
	err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		return r.Insert(projectNoteRecord(projectNoteVersionKind, newest.ID, project.Owner, newest.FrozenAt, newest, projectNoteActorKey(designer.Actor), project.ID, note.ID, ""))
	})
	if err != nil {
		t.Fatal(err)
	}
	share, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "latest-equal-key")
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || view.Version.ID != newest.ID || view.Version.Title != "同号新快照" {
		t.Fatalf("ascending scan chose an older equal revision: %#v %v", view, err)
	}
}

func TestProjectNoteLatestFrozenVersionSupportsLongHistory(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, oldest, _ := seedProjectNote(t, s, designer, 101)
	err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		for index := 1; index <= 102; index++ {
			version := ProjectNoteVersion{
				ID: fmt.Sprintf("long-history-version-%03d", index), ProjectID: project.ID, NoteID: note.ID,
				Revision: oldest.Revision, Title: fmt.Sprintf("长历史 %d", index), BodyFormat: "plain",
				FrozenAt: s.Now().Add(time.Duration(index) * time.Minute),
			}
			if err := r.Insert(projectNoteRecord(projectNoteVersionKind, version.ID, project.Owner, version.FrozenAt, version,
				projectNoteActorKey(designer.Actor), project.ID, note.ID, "")); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	share, err := s.ProjectNoteCreateLiveShare(ctx, designer, oldest.ID, s.Now().Add(time.Hour), "long-history-live-key")
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || view.Version.ID != "long-history-version-102" || view.Version.Title != "长历史 102" {
		t.Fatalf("long history did not select indexed latest: %#v %v", view, err)
	}
}

func TestProjectNoteActiveLinkReadFailureRollsBackSave(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, _ := seedProjectNote(t, s, designer, 101)
	if _, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "rollback-live-key"); err != nil {
		t.Fatal(err)
	}
	base := note.Revision
	baseTitle := note.Title
	s.Store = &projectNoteGetFailureStore{memoryStore: s.Store.(*memoryStore), kind: projectNoteLiveLinkKind}
	draft := ProjectNoteDraft{Title: "保存中", Body: "正文", BodyFormat: "plain"}
	if _, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, draft, base); err == nil || err.Error() != "active link read failed" {
		t.Fatalf("save ignored active-link read failure: %v", err)
	}
	s.Store = s.Store.(*projectNoteGetFailureStore).memoryStore
	stored, err := s.ProjectNoteGetNote(ctx, designer, note.ProjectID, note.ID)
	if err != nil || stored.Revision != base || stored.Title != baseTitle {
		t.Fatalf("failed active-link read committed a draft: %#v %v", stored, err)
	}
}

func TestProjectNoteDeletedNoteReleasesActiveLiveQuota(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, version, _ := seedProjectNote(t, s, designer, 101)
	liveShare, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "deleted-live-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteDelete(ctx, designer, note.ID, note.Revision); err != nil {
		t.Fatal(err)
	}
	var active []projectNoteActiveLiveLink
	err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		var listErr error
		active, listErr = projectNoteActiveLiveLinks(r, project, s.Now())
		return listErr
	})
	if err != nil || len(active) != 0 {
		t.Fatalf("deleted note link remained active: active=%d err=%v", len(active), err)
	}
	if _, err = s.ProjectNoteReadShare(ctx, liveShare.Token, 101); err == nil {
		t.Fatal("deleted note link remained readable")
	}
}

func TestProjectNoteMalformedActiveLinkFailsClosed(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, version, _ := seedProjectNote(t, s, designer, 101)
	liveShare, shareErr := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "malformed-live-key")
	if shareErr != nil {
		t.Fatal(shareErr)
	}
	err := s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		row, err := r.Get(projectNoteLiveLinkKind, projectNoteLiveLinkID(note.ID, liveShare.ID))
		if err != nil {
			return err
		}
		row.Payload = []byte("{broken")
		return r.Put(row)
	})
	if err != nil {
		t.Fatal(err)
	}
	base := note.Revision
	if _, err = s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "新题", Body: "新正文", BodyFormat: "plain"}, base); err == nil || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("malformed live pointer did not fail closed: %v", err)
	}
	stored, err := s.ProjectNoteGetNote(ctx, designer, note.ProjectID, note.ID)
	if err != nil || stored.Revision != base {
		t.Fatalf("malformed live pointer committed a draft: %#v %v", stored, err)
	}
	if _, err = s.ProjectNoteReadShare(ctx, liveShare.Token, 101); err == nil {
		t.Fatal("malformed live pointer remained readable")
	}
	_ = project
	_ = version
}

func TestProjectNoteActiveLiveQuotaCountsAndRevocationReleases(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, _ := seedProjectNote(t, s, designer, 101)
	first, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "quota-key-001")
	if err != nil {
		t.Fatal(err)
	}
	for index := 2; index <= projectNoteMaxLiveShares; index++ {
		_, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), fmt.Sprintf("quota-key-%03d", index))
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "quota-key-over-limit"); err == nil {
		t.Fatal("active live-share quota was not enforced")
	}
	if _, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "超限保存", Body: "正文", BodyFormat: "plain"}, note.Revision); err == nil {
		t.Fatal("live save quota was not enforced")
	}
	if err = s.ProjectNoteRevokeShare(ctx, designer, first.ID); err != nil {
		t.Fatal(err)
	}
	saved, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "释放后保存", Body: "新正文", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	newShare, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "quota-key-after-release")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := s.ProjectNoteGetProjectDetail(ctx, designer, saved.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteReadShare(ctx, first.Token, 101); err == nil {
		t.Fatal("revoked live link remained accessible")
	}
	if _, err = s.ProjectNoteReadShare(ctx, newShare.Token, 101); err != nil {
		t.Fatalf("new live link inaccessible after quota release: %v", err)
	}
	if len(detail.Versions) < 2 {
		t.Fatalf("revocation removed immutable version history: %#v", detail)
	}
}

func TestProjectNoteManualFreezeUsesActiveLiveQuotaAndExpiredLinksReleaseIt(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, version, _ := seedProjectNote(t, s, designer, 101)
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "二版", Body: "二版正文", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, updated.Revision)
	if err != nil {
		t.Fatal(err)
	}
	for index := 1; index <= projectNoteMaxLiveShares; index++ {
		if _, err = s.ProjectNoteCreateLiveShare(ctx, designer, v2.ID, s.Now().Add(time.Hour), fmt.Sprintf("manual-quota-key-%03d", index)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, v2.Revision); err == nil {
		t.Fatal("manual freeze ignored active live quota")
	}
	if _, err = s.ProjectNoteCreateLiveShare(ctx, designer, v2.ID, s.Now().Add(time.Hour), "manual-quota-new-link"); err == nil {
		t.Fatal("new share ignored active live quota")
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	for key, row := range rows {
		if row.Kind != projectNoteLiveLinkKind {
			continue
		}
		var link projectNoteLiveLink
		if json.Unmarshal(row.Payload, &link) != nil {
			t.Fatal("invalid live-link fixture")
		}
		link.CreatedAt = s.Now().Add(-2 * time.Hour)
		row.Payload = marshal(link)
		rows[key] = row
	}
	for index := 1; index <= projectNoteMaxLiveShares; index++ {
		_, err = s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(-time.Minute), fmt.Sprintf("manual-expired-key-%03d", index))
		if err == nil {
			t.Fatal("expired share unexpectedly created")
		}
	}
	rows = s.Store.(*memoryStore).data[s.Config.Tenant]
	for key, row := range rows {
		if row.Kind != projectNoteShareKind || row.Session != project.ID {
			continue
		}
		var share projectNoteShareRecord
		if json.Unmarshal(row.Payload, &share) != nil || share.ID == "" {
			continue
		}
		share.ExpiresAt = s.Now().Add(-time.Minute)
		row.Payload = marshal(share)
		rows[key] = row
	}
	third, err := s.ProjectNoteFreezeVersion(ctx, designer, updated.ID, v2.Revision)
	if err != nil {
		t.Fatalf("expired links still blocked manual freeze: %v", err)
	}
	if _, err = s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "manual-quota-after-expiry"); err != nil {
		t.Fatalf("expired links still blocked new share: %v", err)
	}
	if third.ID == "" {
		t.Fatal("missing frozen version")
	}
}

type projectNoteLiveLinkPutFailureStore struct {
	*memoryStore
	failRecordID string
}

func (s *projectNoteLiveLinkPutFailureStore) Transaction(ctx context.Context, tenant string, fn func(Repository) error) error {
	return s.memoryStore.Transaction(ctx, tenant, func(r Repository) error {
		return fn(projectNoteLiveLinkPutFailureRepo{Repository: r, store: s})
	})
}

type projectNoteLiveLinkPutFailureRepo struct {
	Repository
	store *projectNoteLiveLinkPutFailureStore
}

func (r projectNoteLiveLinkPutFailureRepo) Put(record Record) error {
	if record.Kind == projectNoteLiveLinkKind && record.ID == r.store.failRecordID {
		return errors.New("second live pointer write failed")
	}
	return r.Repository.Put(record)
}

func TestProjectNoteVersionAndEveryLivePointerRollBackTogether(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, _ := seedProjectNote(t, s, designer, 101)
	first, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "atomic-live-key-1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "atomic-live-key-2")
	if err != nil {
		t.Fatal(err)
	}
	secondID := projectNoteLiveLinkID(note.ID, second.ID)
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	countKind := func(kind string) int {
		count := 0
		for _, row := range rows {
			if row.Kind == kind {
				count++
			}
		}
		return count
	}
	beforeVersions, beforePointers := countKind(projectNoteVersionKind), countKind(projectNoteLiveLinkKind)
	s.Store = &projectNoteLiveLinkPutFailureStore{memoryStore: s.Store.(*memoryStore), failRecordID: secondID}
	if _, err = s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "原子失败", Body: "不应提交", BodyFormat: "plain"}, note.Revision); err == nil || err.Error() != "second live pointer write failed" {
		t.Fatalf("expected second pointer failure: %v", err)
	}
	s.Store = s.Store.(*projectNoteLiveLinkPutFailureStore).memoryStore
	rows = s.Store.(*memoryStore).data[s.Config.Tenant]
	if countKind(projectNoteVersionKind) != beforeVersions || countKind(projectNoteLiveLinkKind) != beforePointers {
		t.Fatalf("failed save committed partial rows: versions %d/%d pointers %d/%d", countKind(projectNoteVersionKind), beforeVersions, countKind(projectNoteLiveLinkKind), beforePointers)
	}
	for _, shareID := range []string{first.ID, second.ID} {
		row := rows[projectNoteLiveLinkKind+":"+projectNoteLiveLinkID(note.ID, shareID)]
		var link projectNoteLiveLink
		if json.Unmarshal(row.Payload, &link) != nil || link.VersionID != version.ID {
			t.Fatalf("pointer committed for share %s: %#v", shareID, link)
		}
	}
}

func TestProjectNoteTrueLegacyShareResolvesNoteFromOriginalSnapshot(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, note, version, share := seedProjectNote(t, s, designer, 101)
	if err := s.ProjectNoteSetConfirmer(ctx, designer, share.ProjectID, 101); err != nil {
		t.Fatal(err)
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	key := projectNoteShareKind + ":" + hash(share.Token)
	row := rows[key]
	var payload map[string]any
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	delete(payload, "note_id")
	delete(payload, "is_live")
	row.Payload = marshal(payload)
	rows[key] = row
	share.NoteID, share.Live = "", false
	view, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || view.Version.ID != version.ID || view.Version.NoteID != note.ID || view.Share.NoteID != note.ID {
		t.Fatalf("true legacy share did not resolve original snapshot: %#v %v", view, err)
	}
	if _, err = s.ProjectNoteAddFeedback(ctx, share.Token, 101, "旧客户端固定链接", "true-legacy-feedback"); err != nil {
		t.Fatalf("true legacy fixed feedback failed: %v", err)
	}
	if _, err = s.ProjectNoteConfirmShare(ctx, share.Token, 101, "true-legacy-confirm", version.ID); err != nil {
		t.Fatalf("true legacy fixed confirmation failed: %v", err)
	}
}

func TestProjectNoteExpiredAndRevokedMediaRemainClosed(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, err := s.ProjectNoteCreateProject(ctx, designer, ProjectNoteProjectInput{Name: "媒体边界", Owner: "owner-a"})
	if err != nil {
		t.Fatal(err)
	}
	cover := Asset{ID: "media-boundary-cover", Kind: "image", URL: projectNoteMediaURL(project.ID, "media-boundary-cover"), Width: 800, Height: 600, MIME: "image/png"}
	seedProjectNoteMediaRecord(t, s, project, cover)
	version := freezeProjectNoteWithMedia(t, s, designer, project, "媒体方案", cover.ID, nil)
	share, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "media-boundary-key")
	if err != nil {
		t.Fatal(err)
	}
	shareView, viewErr := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if viewErr != nil {
		t.Fatal(viewErr)
	}
	mediaIdentity := ProjectNoteInteractionIdentity{ActorID: 101, OperationID: "media-boundary-read"}
	currentVersion := shareView.Version.ID
	if _, err := s.ProjectNoteReadShareMediaWithIdentity(ctx, share.Token, 101, cover.ID, &currentVersion, &mediaIdentity); err != nil {
		t.Fatal(err)
	}
	err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		row, err := r.Get(projectNoteShareKind, hash(share.Token))
		if err != nil {
			return err
		}
		var stored projectNoteShareRecord
		if err = json.Unmarshal(row.Payload, &stored); err != nil {
			return err
		}
		stored.ExpiresAt = s.Now().Add(-time.Minute)
		row.Payload = marshal(stored)
		return r.Put(row)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteReadShareMedia(ctx, share.Token, 101, cover.ID); err == nil {
		t.Fatal("expired share media remained accessible")
	}
	if err = s.ProjectNoteRevokeShare(ctx, designer, share.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteReadShareMedia(ctx, share.Token, 101, cover.ID); err == nil {
		t.Fatal("revoked share media remained accessible")
	}
}

func TestProjectNoteVersionBindingCompatibilityAndRefresh(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, note, version, share := seedProjectNote(t, s, designer, 101)
	liveShare, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "version-binding-live-key")
	if err != nil {
		t.Fatal(err)
	}
	share = liveShare
	if err := s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	empty := ""
	if _, err := s.ProjectNoteOpenShareWithVersion(ctx, share.Token, 101, "empty-open-event", &empty); err == nil {
		t.Fatal("explicit empty open version was accepted")
	}
	if _, err := s.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, share.Token, 101, "请调整", "", "empty-feedback-key", &empty); err == nil {
		t.Fatal("explicit empty feedback version was accepted")
	}
	if _, err := s.ProjectNoteConfirmShareWithVersion(ctx, share.Token, 101, "empty-confirm-key", &empty); err == nil {
		t.Fatal("explicit empty confirm version was accepted")
	}
	if _, err := s.ProjectNoteOpenShare(ctx, share.Token, 101, "legacy-open"); err == nil {
		t.Fatal("live open accepted a missing displayed version")
	}
	if _, err := s.ProjectNoteAddFeedback(ctx, share.Token, 101, "旧客户端反馈", "legacy-feedback-key"); err == nil {
		t.Fatal("live feedback accepted a missing displayed version")
	}
	if _, err := s.ProjectNoteConfirmShareWithVersion(ctx, share.Token, 101, "legacy-confirm-key", nil); err == nil {
		t.Fatal("live confirmation accepted a missing displayed version")
	}
	updated, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "新版", Body: "新版正文", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || fresh.Version.Revision != updated.Revision {
		t.Fatalf("read latest version after save: %#v %v", fresh, err)
	}
	stale := version.ID
	if _, err := s.ProjectNoteOpenShareWithVersion(ctx, share.Token, 101, "stale-open-event", &stale); err == nil {
		t.Fatal("stale open version was accepted")
	}
	if _, err := s.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, share.Token, 101, "旧版反馈", "", "stale-feedback-key", &stale); err == nil {
		t.Fatal("stale feedback version was accepted")
	}
	fact, err := s.ProjectNoteOpenShareWithVersion(ctx, share.Token, 101, "fresh-open-event", &fresh.Version.ID)
	if err != nil || fact.VersionID != fresh.Version.ID {
		t.Fatalf("client did not open latest version for receipt: %#v %v", fact, err)
	}
	feedback, err := s.ProjectNoteAddFeedbackWithSatisfactionAndVersion(ctx, share.Token, 101, "新版反馈", "", "fresh-feedback-key", &fresh.Version.ID)
	if err != nil || feedback.VersionID != fresh.Version.ID {
		t.Fatalf("client did not resubmit feedback with new version: %#v %v", feedback, err)
	}
}

func TestProjectNoteLiveIdentityAndFixedHistoryStayExact(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, _, version, share := seedProjectNote(t, s, designer, 101)
	if err := s.ProjectNoteSetConfirmer(ctx, designer, share.ProjectID, 101); err != nil {
		t.Fatal(err)
	}
	live, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "identity-live-key")
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := s.ProjectNoteCreateShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "identity-fixed-key")
	if err != nil {
		t.Fatal(err)
	}
	if fixed.Live || fixed.VersionID != version.ID || fixed.Revoked {
		t.Fatalf("fixed share issuance = %#v", fixed)
	}
	note, err := s.ProjectNoteGetNote(ctx, designer, share.ProjectID, version.NoteID)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.ProjectNoteSaveNote(ctx, designer, note.ID, ProjectNoteDraft{Title: "第二版", Body: "新正文", BodyFormat: "plain"}, note.Revision)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.ProjectNoteFreezeVersion(ctx, designer, saved.ID, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	view, err := s.ProjectNoteReadShare(ctx, share.Token, 101)
	if err != nil || view.Version.ID != version.ID {
		t.Fatalf("fixed share followed live pointer: %#v %v", view, err)
	}
	if _, err = s.ProjectNoteSharedHistory(ctx, share.Token, 101, ProjectNoteHistoryFeedbacks, 10, "", fresh.ID); err == nil {
		t.Fatal("fixed share allowed another version's history")
	}
	page, err := s.ProjectNoteSharedHistory(ctx, share.Token, 101, ProjectNoteHistoryFeedbacks, 10, "", version.ID)
	if err != nil || len(page.Feedbacks) != 0 {
		t.Fatalf("fixed share refused its issued snapshot: %#v %v", page, err)
	}

	if _, err = s.ProjectNoteOpenShareWithVersionAndIdentity(ctx, live.Token, 101, "identity-open-old-client", &fresh.ID, nil); err == nil {
		t.Fatal("live open accepted a legacy request without operation identity")
	}
	mismatch := ProjectNoteInteractionIdentity{ActorID: 102, OperationID: "identity-attempt-one"}
	if _, err = s.ProjectNoteOpenShareWithVersionAndIdentity(ctx, live.Token, 101, "identity-open-live", &fresh.ID, &mismatch); err == nil {
		t.Fatal("live open accepted a claimed account other than the authenticated actor")
	}
	identity := ProjectNoteInteractionIdentity{ActorID: 101, OperationID: "identity-attempt-one"}
	opened, err := s.ProjectNoteOpenShareWithVersionAndIdentity(ctx, live.Token, 101, "identity-open-live", &fresh.ID, &identity)
	if err != nil || opened.VersionID != fresh.ID || opened.OperationID != identity.OperationID {
		t.Fatalf("identity open = %#v %v", opened, err)
	}
	replayed, err := s.ProjectNoteOpenShareWithVersionAndIdentity(ctx, live.Token, 101, "identity-open-live", &fresh.ID, &identity)
	if err != nil || replayed.ID != opened.ID || replayed.OperationID != opened.OperationID {
		t.Fatalf("same account background replay = %#v %v", replayed, err)
	}
	if _, err = s.ProjectNoteOpenShareWithVersionAndIdentity(ctx, live.Token, 102, "identity-open-live", &fresh.ID, &identity); err == nil {
		t.Fatal("another account reused a live read receipt identity")
	}
	stored, err := s.ProjectNoteReadShare(ctx, live.Token, 101)
	if err != nil || len(stored.Feedbacks) != 0 {
		t.Fatalf("rejected replay altered visible activity: %#v %v", stored, err)
	}
}

func TestProjectNoteShareModesHaveSeparateIdempotencyAndQuota(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	_, _, version, _ := seedProjectNote(t, s, designer, 101)
	for index := 1; index <= projectNoteMaxLiveShares; index++ {
		if _, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), fmt.Sprintf("mode-quota-key-%03d", index)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, s.Now().Add(time.Hour), "mode-shared-key"); err == nil {
		t.Fatal("live quota was not enforced")
	}
	expiry := s.Now().Add(2 * time.Hour)
	fixed, err := s.ProjectNoteCreateShare(ctx, designer, version.ID, expiry, "mode-shared-key")
	if err != nil {
		t.Fatalf("fixed share consumed or collided with live quota: %v", err)
	}
	fixedReplay, err := s.ProjectNoteCreateShare(ctx, designer, version.ID, expiry, "mode-shared-key")
	if err != nil || !fixedReplay.Replayed || fixedReplay.ID != fixed.ID || fixedReplay.Live {
		t.Fatalf("fixed replay = %#v %v", fixedReplay, err)
	}
	if _, err = s.ProjectNoteCreateLiveShare(ctx, designer, version.ID, expiry, "mode-shared-key"); err == nil {
		t.Fatal("fixed idempotency key silently became a live share")
	}
	rows := s.Store.(*memoryStore).data[s.Config.Tenant]
	foundMode := false
	for _, row := range rows {
		if row.Kind != projectNoteShareKind || !strings.Contains(row.ID, "request:") {
			continue
		}
		var request projectNoteShareRequest
		if json.Unmarshal(row.Payload, &request) != nil || request.VersionID != version.ID {
			continue
		}
		if request.Mode == "fixed" {
			foundMode = true
		}
	}
	if !foundMode {
		t.Fatal("fixed share request record was not stored")
	}
}

func TestProjectNoteCatchUpFreezesDraftOnceAndKeepsConfirmedProject(t *testing.T) {
	ctx := context.Background()
	s, designer, _ := projectNoteFixture(t)
	project, noteA, versionA, _ := seedProjectNote(t, s, designer, 101)
	noteB, err := s.ProjectNoteCreateNote(ctx, designer, project.ID, ProjectNoteDraft{Title: "方案 B", Body: "B1", BodyFormat: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	versionB, err := s.ProjectNoteFreezeVersion(ctx, designer, noteB.ID, noteB.Revision)
	if err != nil {
		t.Fatal(err)
	}
	shareB, err := s.ProjectNoteCreateLiveShare(ctx, designer, versionB.ID, s.Now().Add(time.Hour), "catch-up-live-b")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ProjectNoteSetConfirmer(ctx, designer, project.ID, 101); err != nil {
		t.Fatal(err)
	}
	confirmIdentity := ProjectNoteInteractionIdentity{ActorID: 101, OperationID: "catch-up-confirm-attempt"}
	if _, err = s.ProjectNoteConfirmShareWithVersionAndIdentity(ctx, shareB.Token, 101, "catch-up-confirm-b", &versionB.ID, &confirmIdentity); err != nil {
		t.Fatal(err)
	}
	before, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProjectNoteSaveNote(ctx, designer, noteA.ID, ProjectNoteDraft{Title: "方案 A2", Body: "A2", BodyFormat: "plain"}, versionA.Revision); err != nil {
		t.Fatal(err)
	}
	shareA, err := s.ProjectNoteCreateLiveShare(ctx, designer, versionA.ID, s.Now().Add(time.Hour), "catch-up-live-a")
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.ProjectNoteCatchUpLiveShares(ctx, designer, project.ID)
	if err != nil || result.Updated < 1 {
		t.Fatalf("catch-up = %#v %v", result, err)
	}
	recovered, err := s.ProjectNoteReadShare(ctx, shareA.Token, 101)
	if err != nil || recovered.Version.ID == versionA.ID || recovered.Version.Title != "方案 A2" {
		t.Fatalf("catch-up did not freeze and publish the draft: %#v %v", recovered, err)
	}
	bView, err := s.ProjectNoteReadShare(ctx, shareB.Token, 101)
	if err != nil || bView.Version.ID != versionB.ID {
		t.Fatalf("catch-up moved another live pointer: %#v %v", bView, err)
	}
	after, err := s.ProjectNoteGetProject(ctx, designer, project.ID)
	if err != nil || after.CurrentVersionID != versionB.ID || after.Status != before.Status || after.Revision != before.Revision {
		t.Fatalf("catch-up changed confirmed project: before=%#v after=%#v err=%v", before, after, err)
	}
	firstVersionCount := 0
	err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		rows, rowErr := pageRecords(r, projectNoteVersionKind, RecordQuery{Owners: []string{project.Owner}, Sessions: []string{project.ID}, ContentIDs: []string{noteA.ID}})
		if rowErr != nil {
			return rowErr
		}
		firstVersionCount = len(rows)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.ProjectNoteCatchUpLiveShares(ctx, designer, project.ID)
	if err != nil || again.Updated != 0 {
		t.Fatalf("second catch-up = %#v %v", again, err)
	}
	err = s.Store.Transaction(ctx, s.Config.Tenant, func(r Repository) error {
		rows, rowErr := pageRecords(r, projectNoteVersionKind, RecordQuery{Owners: []string{project.Owner}, Sessions: []string{project.ID}, ContentIDs: []string{noteA.ID}})
		if rowErr != nil {
			return rowErr
		}
		if len(rows) != firstVersionCount {
			t.Fatalf("second catch-up created %d extra versions", len(rows)-firstVersionCount)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = noteA
}
