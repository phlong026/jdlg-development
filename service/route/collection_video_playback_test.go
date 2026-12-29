package route

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

// One immutable video can be reached both ways. Revoking only team access must not
// kill the published share, nor can the signed team URL fall back to that share.
func TestCollectionVideoPlaybackScopesAndRechecksEveryRange(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	dir := t.TempDir()
	t.Setenv("TRACKING_MEDIA_DIR", dir)
	ctx := context.Background()
	owner, peer := teamRouteScope(11, "owner-a"), teamRouteScope(12, "owner-b")
	_, svc, objects := newPublishedCollectionCoverRouter(t, owner)
	svc.Config.VideoEnabled = true
	video := []byte("0123456789abcdef")
	fixture := publishCollectionCoverFixture(t, svc, objects, owner, "c", "video", "video/mp4", video, tracking.ContentOriginWorkbench)
	id := fixture.content.Media[0].ID
	svc.MediaObjects = nil
	if err := os.WriteFile(filepath.Join(dir, id), video, 0600); err != nil {
		t.Fatal(err)
	}
	svc.ResolveCollectionDiscoveryOrganization = func(_ context.Context, actor int64) (int64, error) {
		if actor == owner.Actor || actor == peer.Actor {
			return 7, nil
		}
		return 9, nil
	}
	memberActive := true
	svc.ResolveCollectionDiscoveryMembers = func(_ context.Context, viewer, member, _ int64, _ int) ([]tracking.ProjectCollectionDiscoveryMember, error) {
		if memberActive && viewer == peer.Actor && member == owner.Actor {
			return []tracking.ProjectCollectionDiscoveryMember{{MemberID: strconv.FormatInt(member, 10), DisplayName: "作者"}}, nil
		}
		return nil, nil
	}
	root, err := svc.SetProjectCollectionTeamSharing(ctx, owner, fixture.collection.ID, fixture.collection.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	active := true
	check := func(_ context.Context, actor int64) error {
		if !active || actor != peer.Actor {
			return &tracking.Error{Status: 403, Message: "无效账号"}
		}
		return nil
	}
	router := gin.New()
	registerPublicProjectCollectionHandlers(router.Group("/public"), svc, nil, publicContentIdentityPolicy{
		auth: func(c *gin.Context) {
			if c.GetHeader("token") != "valid" {
				c.AbortWithStatus(401)
				return
			}
			c.Set("user_id", peer.Actor)
		},
		load: func(context.Context, int64) (miniprogramProfile, error) {
			return miniprogramProfile{Nickname: "客户", Avatar: "https://example.org/a.jpg"}, nil
		},
		verify: check,
	})
	scope := peer
	registerProjectCollectionHandlers(router.Group("/workbench", func(c *gin.Context) { c.Set("workbench.scope", scope); c.Next() }), svc, nil)
	registerSharedVideoPlaybackRoutes(router.Group("/api/v1"), svc, func(ctx context.Context, id int64, _ sharedVideoKind) error { return check(ctx, id) }, func(context.Context, int64) (tracking.Scope, error) { return scope, nil })
	send := func(method, path, part string, auth bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		if part != "" {
			r.Header.Set("Range", "bytes="+part)
		}
		if auth {
			r.Header.Set("token", "valid")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s %s: status %d, want %d, body %q", method, strings.Split(path, "?")[0], rec.Code, want, rec.Body.String())
		}
		return rec
	}
	published := strings.TrimSuffix(fixture.mediaPath, "/media/"+id+"/cover")
	team := "/workbench/project-collections/" + root.ID + "/team/folders/" + root.ID + "/items/" + fixture.content.ID + "/versions/" + strconv.Itoa(fixture.content.Version)
	suffix := "/media/" + id + "/playback"
	send("POST", published+suffix, "", false, 401)
	send("POST", strings.Replace(published, "/items/0", "/items/2", 1)+suffix, "", true, 404)
	send("POST", strings.Replace(team, "/folders/"+root.ID, "/folders/other-folder", 1)+suffix, "", true, 404)
	send("POST", team+"/media/"+strings.Repeat("x", 32)+"/playback", "", true, 404)
	for _, wrong := range []tracking.Content{
		{ID: strings.Repeat("a", 32), Version: fixture.content.Version},
		{ID: fixture.content.ID, Version: fixture.content.Version + 1},
	} {
		if _, err := svc.ReadBoundProjectCollectionItemMedia(ctx, fixture.collection.ID, fixture.collection.Version, 0, wrong.ID, wrong.Version, id); err == nil {
			t.Fatal("a different work or version must not inherit a collection ticket")
		}
	}
	paths := []string{published, team}
	tickets := make([]string, 2)
	for i, base := range paths {
		content := send("GET", base+"/content", "", true, 200)
		if !strings.Contains(content.Body.String(), `"collection_video_playback":true`) {
			t.Fatal("missing playback capability")
		}
		issued := send("POST", base+suffix, "", true, 200)
		ticket := playbackURL(t, issued.Body.Bytes())
		tickets[i] = ticket
		if strings.Contains(ticket, id) || strings.Contains(ticket, root.ID) || !strings.HasPrefix(ticket, "/api/v1/shared-video/") {
			t.Fatal("unexpected ticket")
		}
		head := send("HEAD", ticket, "", false, 200)
		if head.Body.Len() != 0 || head.Header().Get("Content-Length") != "16" {
			t.Fatal("bad HEAD")
		}
		for part, want := range map[string]string{"0-3": "0123", "8-11": "89ab"} {
			rec := send("GET", ticket, part, false, 206)
			if rec.Body.String() != want || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") || rec.Header().Get("Content-Range") != "bytes "+part+"/16" {
				t.Fatal("wrong bytes or cache policy")
			}
		}
		send("GET", ticket, "99-", false, 416)
		active = false
		send("GET", ticket, "4-7", false, 403)
		active = true
	}
	svc.Config.VideoEnabled = false
	for i, base := range paths {
		send("GET", tickets[i], "4-7", false, 403)
		send("POST", base+suffix, "", true, 403)
	}
	svc.Config.VideoEnabled = true
	memberActive = false
	send("GET", tickets[1], "4-7", false, 404)
	memberActive = true
	scope = teamRouteScope(13, "owner-c")
	send("GET", tickets[1], "4-7", false, 404)
	scope = peer
	if _, err = svc.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, false); err != nil {
		t.Fatal(err)
	}
	send("GET", tickets[1], "4-7", false, 404)
	send("POST", team+suffix, "", true, 404)
	send("GET", tickets[0], "4-7", false, 206)
	if _, err = svc.Revoke(ctx, owner, fixture.content.ID, fixture.content.Revision, "撤回", "collection-video-revoke"); err != nil {
		t.Fatal(err)
	}
	send("GET", tickets[0], "4-7", false, 404)
	send("HEAD", tickets[0], "", false, 404)
	send("POST", published+suffix, "", true, 404)
}
