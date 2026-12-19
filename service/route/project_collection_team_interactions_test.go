package route

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"service/model"
	"service/tracking"
)

func TestTeamNoteInteractionsFollowGrantAndStayPrivate(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	owner, peer, outsider := teamRouteScope(11, "owner-a"), teamRouteScope(12, "owner-b"), teamRouteScope(19, "owner-c")
	scope := owner
	router, svc := newProjectCollectionRouteFixtureWithProfiles(t, &scope, func(_ context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		profiles := make(map[int64]model.UserProfilePresentation, len(ids))
		for _, id := range ids {
			avatar := "javascript:alert(1)"
			if id == owner.Actor {
				avatar = "https://cdn.example.com/designer.png"
			}
			profiles[id] = model.UserProfilePresentation{UserID: id, Nickname: fmt.Sprintf("成员%d", id), Avatar: avatar, IdentityType: "内部身份"}
		}
		return profiles, nil
	})
	organizations := map[int64]int64{owner.Actor: 7, peer.Actor: 7, outsider.Actor: 9}
	svc.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		return organizations[actor], nil
	}
	svc.ResolveCollectionDiscoveryMembers = func(_ context.Context, viewer, member, _ int64, _ int) ([]tracking.ProjectCollectionDiscoveryMember, error) {
		if member == owner.Actor && organizations[viewer] == organizations[member] {
			return []tracking.ProjectCollectionDiscoveryMember{{MemberID: strconv.FormatInt(member, 10)}}, nil
		}
		return nil, nil
	}
	ctx := t.Context()
	fixed := publishCollectionRouteContent(t, svc, owner, "公开笔记", "team-interactions-publish")
	draft, err := svc.SaveContent(ctx, owner, "", tracking.Draft{
		Title: "私有草稿", Body: "团队正文", BodyFormat: "plain", Rights: "own", Owner: owner.Owners[0],
	})
	if err != nil {
		t.Fatal(err)
	}
	fixedItem := tracking.ProjectCollectionItemInput{ContentID: fixed.ID, ContentVersion: fixed.Version}
	root, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{
		Title: "团队合集", Owner: owner.Owners[0], IdempotencyKey: "team-interactions-root", Items: []tracking.ProjectCollectionItemInput{fixedItem},
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.SaveProjectCollection(ctx, owner, "", tracking.ProjectCollectionDraft{
		Title: "子目录", Owner: owner.Owners[0], ParentID: &root.ID, IdempotencyKey: "team-interactions-child", Items: []tracking.ProjectCollectionItemInput{fixedItem},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.OrganizeProjectCollections(ctx, owner, tracking.ProjectCollectionOrganizeRequest{
		Items:   []tracking.ProjectCollectionItemInput{{ContentID: draft.ID}},
		Changes: []tracking.ProjectCollectionChange{{CollectionID: child.ID, ExpectedRevision: child.Revision, Operation: "add"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	root, err = svc.ProjectCollection(ctx, owner, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err = svc.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.AddContentComment(ctx, fixed.ID, fixed.Version, outsider.Actor, "公开评论"); err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, data any, status int) []byte {
		t.Helper()
		rec := workbenchRequest(t, router, method, path, data)
		if rec.Code != status || rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %s => %d cache=%q body=%s; want %d private", method, path, rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String(), status)
		}
		return rec.Body.Bytes()
	}
	path := func(folderID, noteID string, version int) string {
		return fmt.Sprintf("/workbench/project-collections/%s/team/folders/%s/items/%s/versions/%d/interactions", root.ID, folderID, noteID, version)
	}
	fixedPath, fixedChildPath, draftPath := path(root.ID, fixed.ID, fixed.Version), path(child.ID, fixed.ID, fixed.Version), path(child.ID, draft.ID, 0)
	read := func(path string) contentInteractionPresentation {
		t.Helper()
		return projectCollectionRouteData[contentInteractionPresentation](t, request(http.MethodGet, path, nil, http.StatusOK))
	}
	postComment := func(route, body string) contentCommentPresentation {
		t.Helper()
		return projectCollectionRouteData[contentCommentPresentation](t, request(http.MethodPost, route+"/comments", map[string]string{"text": body}, http.StatusOK))
	}
	scope = peer
	teamContentPath := strings.TrimSuffix(fixedPath, "/interactions") + "/content"
	teamContent := workbenchRequest(t, router, http.MethodGet, teamContentPath, nil)
	if teamContent.Code != http.StatusOK || !strings.Contains(teamContent.Body.String(), `"display_name":"成员11"`) || !strings.Contains(teamContent.Body.String(), `"avatar":"https://cdn.example.com/designer.png"`) {
		t.Fatalf("team reader is missing the public author profile: %s", teamContent.Body.String())
	}
	for _, private := range []string{"creator_id", "user_id", "内部身份", "javascript:"} {
		if strings.Contains(teamContent.Body.String(), private) {
			t.Fatalf("team reader leaked a private profile field: %s", teamContent.Body.String())
		}
	}
	svc.ModerateComment = func(_ context.Context, actor int64, text string) error {
		if actor == outsider.Actor {
			t.Fatal("unauthorized viewer reached comment moderation")
		}
		if text == "被挡评论" {
			return &tracking.Error{Status: http.StatusUnprocessableEntity, Message: "内容含违规信息，请修改后重试"}
		}
		return nil
	}
	request(http.MethodPost, fixedPath+"/comments", map[string]string{"text": " 被挡评论 "}, http.StatusUnprocessableEntity)
	if got := read(fixedPath); got.CommentCount != 0 || got.Comments == nil {
		t.Fatalf("team initialized from public comments: %+v", got)
	}
	comment := postComment(fixedPath, " 同事评论 ")
	if comment.Text != "同事评论" || !comment.Mine || comment.Author.Nickname != "成员12" || comment.Author.Avatar != "" {
		t.Fatalf("unexpected presentation: %+v", comment)
	}
	for _, reaction := range []string{"like", "favorite", "favorite"} {
		request(http.MethodPost, fixedPath+"/"+reaction, map[string]bool{"active": true}, http.StatusOK)
	}
	if got := read(fixedChildPath); got.LikeCount != 1 || got.FavoriteCount != 1 || !got.Liked || !got.Favorited || got.CommentCount != 1 {
		t.Fatalf("team root and child should share one thread: %+v", got)
	}
	if got := read(draftPath); got.CommentCount != 0 || got.LikeCount != 0 || got.FavoriteCount != 0 {
		t.Fatalf("unrelated draft acquired fixed-version interactions: %+v", got)
	}
	draftComment := postComment(draftPath, "草稿评论")
	request(http.MethodPost, draftPath+"/like", map[string]bool{"active": true}, http.StatusOK)
	if got := read(draftPath); got.CommentCount != 1 || !got.Liked {
		t.Fatalf("draft interactions: %+v", got)
	}
	request(http.MethodDelete, fixedPath+"/comments/"+draftComment.ID, nil, http.StatusNotFound)
	request(http.MethodGet, path(root.ID, draft.ID, 0), nil, http.StatusNotFound)
	request(http.MethodGet, path(child.ID, fixed.ID, 0), nil, http.StatusNotFound)
	request(http.MethodGet, path(child.ID, fixed.ID, -1), nil, http.StatusNotFound)

	scope = owner
	if got := read(fixedPath); got.LikeCount != 1 || got.FavoriteCount != 1 || got.Liked || got.Favorited || got.Comments[0].Mine {
		t.Fatalf("different viewer must see counts without owning reactions: %+v", got)
	}
	request(http.MethodDelete, fixedPath+"/comments/"+comment.ID, nil, http.StatusForbidden)
	ownerComment := postComment(fixedChildPath, "作者评论")
	page := read(fixedPath + "?limit=1")
	if page.CommentCount != 2 || len(page.Comments) != 1 || page.NextCursor == "" {
		t.Fatalf("expected first comment page: %+v", page)
	}
	next := read(fixedPath + "?limit=1&cursor=" + page.NextCursor)
	if len(next.Comments) != 1 || next.Comments[0].ID == page.Comments[0].ID || next.NextCursor != "" {
		t.Fatalf("expected different comment on second page: %+v", next)
	}
	request(http.MethodDelete, fixedPath+"/comments/"+ownerComment.ID, nil, http.StatusOK)
	likePath := fixedPath + "/comments/" + comment.ID + "/like"
	request(http.MethodPost, likePath, map[string]bool{"active": true}, http.StatusOK)
	reply := map[string]string{"text": "团队回复", "parent_id": comment.ID}
	request(http.MethodPost, fixedChildPath+"/comments", reply, http.StatusOK)
	if old := read(fixedPath + "?limit=1"); old.CommentThreads || old.CommentCount != 1 || len(old.Comments) != 1 || old.Comments[0].ID != comment.ID || old.NextCursor != "" || old.LikeCount != 1 || old.FavoriteCount != 1 {
		t.Fatalf("legacy team reader includes replies or changed counts: %+v", old)
	}
	first := read(fixedPath + "?limit=1&comment_threads=1")
	if first.CommentCount != 2 || first.NextCursor != comment.ID || len(first.Comments) != 1 || first.Comments[0].ID != comment.ID {
		t.Fatalf("team first page: %+v", first)
	}
	second := read(fixedChildPath + "?limit=1&comment_threads=1&cursor=" + first.NextCursor)
	if second.CommentCount != 2 || second.NextCursor != "" || len(second.Comments) != 1 || second.Comments[0].ParentID != comment.ID {
		t.Fatalf("team reply page: %+v", second)
	}
	thread := read(fixedPath + "?comment_threads=1")
	if !thread.CommentThreads || len(thread.Comments) != 2 || thread.Comments[0].ID != comment.ID ||
		!thread.Comments[0].Liked || thread.Comments[0].LikeCount != 1 || thread.Comments[0].IsAuthor ||
		thread.Comments[1].ParentID != comment.ID || !thread.Comments[1].IsAuthor {
		t.Fatalf("team reply / like missing: %+v", thread)
	}
	request(http.MethodPost, draftPath+"/comments/"+comment.ID+"/like", map[string]bool{"active": true}, http.StatusNotFound)
	request(http.MethodPost, draftPath+"/comments", reply, http.StatusNotFound)
	if _, err = svc.SetContentCommentLike(ctx, fixed.ID, fixed.Version, owner.Actor, comment.ID, true); err == nil {
		t.Fatal("public path accepted a reaction to a private comment")
	}

	scope = outsider
	if got := workbenchRequest(t, router, http.MethodGet, teamContentPath, nil); got.Code != http.StatusNotFound || strings.Contains(got.Body.String(), "成员11") || strings.Contains(got.Body.String(), "designer.png") {
		t.Fatalf("unauthorized user received an author profile: %d %s", got.Code, got.Body.String())
	}
	request(http.MethodPost, likePath, map[string]bool{"active": true}, http.StatusNotFound)
	request(http.MethodPost, fixedPath+"/comments", reply, http.StatusNotFound)
	request(http.MethodGet, fixedPath, nil, http.StatusNotFound)
	request(http.MethodGet, fixedPath+"?comment_threads=1", nil, http.StatusNotFound)
	request(http.MethodPost, fixedPath+"/comments", map[string]string{"text": "组织外评论"}, http.StatusNotFound)
	request(http.MethodPost, fixedPath+"/favorite", map[string]bool{"active": true}, http.StatusNotFound)
	public, err := svc.ContentInteractions(ctx, fixed.ID, fixed.Version, outsider.Actor, tracking.CommentPage{Limit: 20})
	if err != nil || public.LikeCount != 0 || public.FavoriteCount != 0 || public.CommentCount != 1 || public.Comments[0].Text != "公开评论" {
		t.Fatalf("public interactions contain private activity: %+v %v", public, err)
	}
	if err = svc.DeleteContentComment(ctx, fixed.ID, fixed.Version, peer.Actor, comment.ID); err == nil {
		t.Fatal("public path accepted deletion of a private team comment")
	}

	scope = peer
	request(http.MethodPost, fixedPath+"/favorite", map[string]bool{"active": false}, http.StatusOK)
	if got := read(fixedPath); got.FavoriteCount != 0 || got.Favorited {
		t.Fatalf("favorite was not cleared: %+v", got)
	}
	withdrawn, err := svc.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	request(http.MethodGet, fixedPath, nil, http.StatusNotFound)
	request(http.MethodDelete, fixedPath+"/comments/"+comment.ID, nil, http.StatusNotFound)
	request(http.MethodPost, likePath, map[string]bool{"active": false}, http.StatusNotFound)
	request(http.MethodPost, fixedPath+"/comments", reply, http.StatusNotFound)
	request(http.MethodPost, draftPath+"/like", map[string]bool{"active": false}, http.StatusNotFound)

	organizations[owner.Actor] = organizations[outsider.Actor]
	if _, err = svc.SetProjectCollectionTeamSharing(ctx, owner, root.ID, withdrawn.Revision, true); err != nil {
		t.Fatal(err)
	}
	request(http.MethodGet, fixedPath, nil, http.StatusNotFound)
	scope = outsider
	if got := read(fixedPath); got.CommentCount != 0 || got.LikeCount != 0 || got.FavoriteCount != 0 {
		t.Fatalf("new organization inherited old organization interactions: %+v", got)
	}
	request(http.MethodDelete, fixedPath+"/comments/"+comment.ID, nil, http.StatusNotFound)
	if body := request(http.MethodGet, draftPath, nil, http.StatusOK); strings.Contains(string(body), "草稿评论") {
		t.Fatal("new organization saw the old organization draft comment")
	}
}
