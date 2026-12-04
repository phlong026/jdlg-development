package route

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"service/contentstorage"
	"service/tracking"
)

func TestPublicContentShareCoverUsesVersionAndRechecksRevocation(t *testing.T) {
	ctx := context.Background()
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/tracking"), svc, nil)
	src := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = src, cache

	addImage := func(id string, saveBytes bool) string {
		t.Helper()
		asset := tracking.Asset{ID: id, Kind: "image", MIME: "image/jpeg", URL: "/api/v1/miniprogram/tracking/media/" + id}
		if err := svc.AddMedia(ctx, scope, asset, "owner-a"); err != nil {
			t.Fatal(err)
		}
		if saveBytes {
			var data bytes.Buffer
			if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 900, 640)), nil); err != nil {
				t.Fatal(err)
			}
			if err := src.Put(ctx, scope.Tenant, id, data.Bytes(), asset.MIME); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	missingCover := addImage(strings.Repeat("c", 32), false)
	firstImage := addImage(strings.Repeat("d", 32), true)
	draft, err := svc.SaveContent(ctx, scope, "", tracking.Draft{
		Title: "真实封面", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", CoverID: missingCover, MediaIDs: []string{firstImage},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := func(version int, format string) string {
		return "/tracking/contents/" + draft.ID + "/versions/" + strconv.Itoa(version) + "/share-cover?format=" + format
	}
	get := func(version int, format string, status int) []byte {
		t.Helper()
		res := workbenchRequest(t, router, http.MethodGet, path(version, format), nil)
		if res.Code != status {
			t.Fatalf("version %d, format %s: got %d, want %d", version, format, res.Code, status)
		}
		if got := res.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("cache-control %q", got)
		}
		if status == http.StatusOK && res.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("content-type %q", res.Header().Get("Content-Type"))
		}
		return res.Body.Bytes()
	}

	get(1, "chat-cover", http.StatusNotFound)
	if cache.gets != 0 || src.gets != 0 {
		t.Fatal("draft request accessed media storage")
	}
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), "cover-publish-test")
	if err != nil {
		t.Fatal(err)
	}
	content := result["content"].(tracking.Content)
	get(content.Version+1, "chat", http.StatusNotFound)
	get(content.Version, "bad-format", http.StatusBadRequest)
	prewarmContentShareCovers(svc, result)
	select {
	case contentShareCoverPrewarmSlot <- struct{}{}:
		<-contentShareCoverPrewarmSlot
	case <-time.After(5 * time.Second):
		t.Fatal("published cover prewarming did not finish")
	}
	if cache.puts != 3 {
		t.Fatalf("expected a list cover and two prewarmed share renditions, got %d", cache.puts)
	}
	// Simulate a white-padded cover cached by the previous deployment.
	oldCacheSeed := "content-share-600-jpeg82-contain-v2\x00" + svc.Config.Tenant + "\x00" + content.ID + "\x00" + strconv.Itoa(content.Version) + "\x00chat"
	if _, err := loadCachedContentCover(ctx, svc, oldCacheSeed, func() ([]byte, error) {
		return []byte("legacy cached bytes"), nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		format        string
		width, height int
	}{{"chat-soft", 600, 480}, {"timeline-soft", 600, 600}} {
		b := get(content.Version, tc.format, http.StatusOK)
		dimensions, err := jpeg.DecodeConfig(bytes.NewReader(b))
		if err != nil || dimensions.Width != tc.width || dimensions.Height != tc.height {
			t.Fatalf("unexpected %s dimensions: %+v, %v", tc.format, dimensions, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		// The dark 900x640 source is wider than both target canvases.
		// The top must show the softened image background and the center the original.
		top, _, _, _ := img.At(tc.width/2, 2).RGBA()
		center, _, _, _ := img.At(tc.width/2, tc.height/2).RGBA()
		if top < 0x2800 || top > 0x7000 || center > 0x1000 {
			t.Fatalf("%s did not keep a dark image centered against its softened background", tc.format)
		}
		if legacy := get(content.Version, strings.TrimSuffix(tc.format, "-soft"), http.StatusOK); !bytes.Equal(legacy, b) {
			t.Fatal("legacy client did not receive the same full-image cover")
		}

		if again := get(content.Version, strings.TrimSuffix(tc.format, "-soft")+"-full", http.StatusOK); !bytes.Equal(again, b) {
			t.Fatal("previous full format did not receive the same softened cover")
		}
	}
	beforeFilledReads := cache.puts
	for _, tc := range []struct {
		format string
		height int
	}{{"chat-cover", 480}, {"timeline-cover", 600}} {
		filled := get(content.Version, tc.format, http.StatusOK)
		cover, err := jpeg.Decode(bytes.NewReader(filled))
		if err != nil || cover.Bounds().Size() != image.Pt(600, tc.height) {
			t.Fatalf("expected a 600x%d JPEG for %s: %v", tc.height, tc.format, err)
		}
		for _, point := range []image.Point{{2, 2}, {597, 2}, {2, tc.height - 3}, {597, tc.height - 3}} {
			if r, _, _, _ := cover.At(point.X, point.Y).RGBA(); r > 0x1000 {
				t.Fatalf("%s edge %v contains padding", tc.format, point)
			}
		}
		if again := get(content.Version, tc.format, http.StatusOK); !bytes.Equal(again, filled) {
			t.Fatalf("cached crop differs for %s", tc.format)
		}
	}
	if cache.puts != beforeFilledReads {
		t.Fatal("reading center-crop formats should reuse the prewarmed renditions")
	}
	if cache.puts != 6 || src.gets != 10 {
		t.Fatalf("expected one old cache entry and one render per format, got %d cache writes and %d source reads", cache.puts, src.gets)
	}
	if _, err = svc.Revoke(ctx, scope, content.ID, content.Revision, "test revocation", "cover-revoke-test"); err != nil {
		t.Fatal(err)
	}
	reads := cache.gets
	get(content.Version, "chat-cover", http.StatusNotFound)
	if cache.gets != reads {
		t.Fatal("revoked version accessed cached media")
	}
}

func TestPublicContentShareCoverDeferredColdMiss(t *testing.T) {
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/tracking"), svc, nil)
	sources := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = sources, cache

	mediaID := strings.Repeat("q", 32)
	asset := tracking.Asset{ID: mediaID, Kind: "image", MIME: "image/jpeg", URL: "/api/v1/miniprogram/tracking/media/" + mediaID}
	if err := svc.AddMedia(t.Context(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 900, 640)), nil); err != nil {
		t.Fatal(err)
	}
	if err := sources.Put(t.Context(), scope.Tenant, mediaID, original.Bytes(), asset.MIME); err != nil {
		t.Fatal(err)
	}
	draft, err := svc.SaveContent(t.Context(), scope, "", tracking.Draft{Title: "分享封面", Body: "正文", Rights: "own", Owner: "owner-a", CoverID: mediaID})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(t.Context(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(t.Context(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "deferred-share-cover")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	path := "/tracking/contents/" + content.ID + "/versions/" + strconv.Itoa(content.Version) + "/share-cover?format=chat-cover&defer=1"
	first := workbenchRequest(t, router, http.MethodGet, path, nil)
	if first.Code != http.StatusAccepted || first.Body.Len() != 0 || first.Header().Get("Retry-After") != "1" || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cold deferred share cover = %d headers=%v body=%q", first.Code, first.Header(), first.Body.String())
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ready := workbenchRequest(t, router, http.MethodGet, path, nil)
		if ready.Code == http.StatusOK {
			if ready.Header().Get("Content-Type") != "image/jpeg" {
				t.Fatalf("deferred share content-type = %q", ready.Header().Get("Content-Type"))
			}
			return
		}
		if ready.Code != http.StatusAccepted {
			t.Fatalf("deferred share while warming = %d", ready.Code)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("deferred share cover never became ready")
}

func TestPublicContentShareCoverReturnsNotFoundWithoutVideoFrameStore(t *testing.T) {
	ctx := context.Background()
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/tracking"), svc, nil)
	src := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.MediaObjects, svc.CoverObjects = src, cache
	id := strings.Repeat("v", 32)
	asset := tracking.Asset{ID: id, Kind: "video", MIME: "video/mp4", URL: "/api/v1/miniprogram/tracking/media/" + id}
	if err := svc.AddMedia(ctx, scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	draft, err := svc.SaveContent(ctx, scope, "", tracking.Draft{
		Title: "旧视频", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", MediaIDs: []string{id},
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(ctx, scope, draft.ID, draft.Revision, preview["preview_token"].(string), "legacy-video-cover-test")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	path := "/tracking/contents/" + draft.ID + "/versions/" + strconv.Itoa(content.Version) + "/share-cover?format=chat"
	result := workbenchRequest(t, router, http.MethodGet, path, nil)
	if result.Code != http.StatusNotFound || src.gets != 0 || cache.gets != 0 {
		t.Fatalf("missing poster should avoid media lookups, got %d (source=%d cache=%d)", result.Code, src.gets, cache.gets)
	}
}

func TestPublicContentShareCoverRendersLegacyVideoAndRechecksRevocation(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	movie := filepath.Join(t.TempDir(), "fixture.mp4")
	if output, err := exec.CommandContext(t.Context(), ffmpeg,
		"-v", "error", "-nostdin", "-f", "lavfi",
		"-i", `color=black:s=180x320:r=15:d=2,drawbox=c=red:t=fill:enable='gte(t,0.5)'`,
		"-c:v", "mpeg4", "-threads", "1", movie).CombinedOutput(); err != nil {
		t.Fatalf("build MP4 fixture: %v: %s", err, output)
	}
	clip, err := os.ReadFile(movie)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	t.Setenv("CONTENT_VIDEO_COVER_FRAMES_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	registerPublicContentReadHandler(router.Group("/tracking"), svc, nil)
	cache := &testPrivateObjects{data: map[string][]byte{}, mime: map[string]string{}}
	svc.CoverObjects = cache
	id := strings.Repeat("v", 32)
	var key string
	var metadataReads, videoDownloads int
	transport := workbenchFrameTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/"+key || req.Header.Get("Authorization") == "" {
			return nil, fmt.Errorf("unexpected COS key or authorization")
		}
		if req.URL.Query().Get("ci-process") == "videoinfo" {
			for _, slot := range contentCoverRenderSlots {
				select {
				case slot <- struct{}{}:
					<-slot
				default:
					t.Error("cold video decoding occupies an image render slot")
				}
			}
			metadataReads++
			return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {"application/xml"}},
				Body: io.NopCloser(strings.NewReader("<Error><Code>FunctionNotEnabled</Code></Error>")), Request: req}, nil
		}
		if req.URL.RawQuery != "" || (req.Method != http.MethodHead && req.Method != http.MethodGet) {
			return nil, fmt.Errorf("unexpected COS operation")
		}
		var data []byte
		if req.Method == http.MethodGet {
			videoDownloads++
			data = clip
		}
		headers := http.Header{"Content-Type": {"video/mp4"}, "Content-Length": {strconv.Itoa(len(clip))}}
		headers.Set("X-Cos-Meta-Sha256", fmt.Sprintf("%x", sha256.Sum256(clip)))
		return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewReader(data)),
			ContentLength: int64(len(data)), Request: req}, nil
	})
	store, err := contentstorage.NewCOSStore(&contentstorage.Config{
		Enabled: true, Bucket: "test-bucket-1234567890", Region: "ap-chongqing",
		SecretID: "fixture-id", SecretKey: "fixture-secret", Transport: transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	key, err = store.ObjectKey(scope.Tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	svc.MediaObjects = store
	if err := svc.AddMedia(t.Context(), scope, tracking.Asset{
		ID: id, Kind: "video", MIME: "video/mp4", URL: "/api/v1/miniprogram/tracking/media/" + id,
	}, "owner-a"); err != nil {
		t.Fatal(err)
	}
	draft, err := svc.SaveContent(t.Context(), scope, "", tracking.Draft{
		Title: "旧视频", Body: "正文", BodyFormat: "plain", Rights: "own", Owner: "owner-a", MediaIDs: []string{id},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/tracking/contents/" + draft.ID + "/versions/1/share-cover?format="
	get := func(format string, want int) []byte {
		t.Helper()
		result := workbenchRequest(t, router, http.MethodGet, path+format, nil)
		if result.Code != want {
			t.Fatalf("share cover returned %d, want %d: %.120s", result.Code, want, result.Body.String())
		}
		if want == http.StatusOK && result.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatal("expected JPEG")
		}
		if want == http.StatusTooManyRequests && result.Header().Get("Retry-After") != "1" {
			t.Fatal("busy response lacks Retry-After")
		}
		return result.Body.Bytes()
	}
	withBusyFrameSlot := func(check func()) {
		t.Helper()
		select {
		case videoShareFrameSlot <- struct{}{}:
			defer func() { <-videoShareFrameSlot }()
		default:
			t.Fatal("test expected an available video frame slot")
		}
		check()
	}
	get("chat-cover", http.StatusNotFound)
	if metadataReads != 0 || videoDownloads != 0 || cache.gets != 0 {
		t.Fatal("draft accessed video or cache")
	}
	preview, err := svc.Preview(t.Context(), scope, draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	published, err := svc.Publish(t.Context(), scope, draft.ID, draft.Revision, preview["preview_token"].(string), "published-video-share")
	if err != nil {
		t.Fatal(err)
	}
	content := published["content"].(tracking.Content)
	withBusyFrameSlot(func() {
		get("chat-cover", http.StatusTooManyRequests)
	})
	if metadataReads != 0 || videoDownloads != 0 {
		t.Fatal("busy cold request accessed the source video")
	}
	first := get("chat-cover", http.StatusOK)
	img, err := jpeg.Decode(bytes.NewReader(first))
	if err != nil || img.Bounds().Size() != image.Pt(600, 480) {
		t.Fatalf("expected a 5:4 JPEG: %v", err)
	}
	r, g, b, _ := img.At(300, 240).RGBA()
	if r < 0xa000 || g > 0x3000 || b > 0x3000 {
		t.Fatal("cover should show the red scene after the black first frames")
	}
	var timeline, legacyTimeline []byte
	withBusyFrameSlot(func() {
		if again := get("chat-cover", http.StatusOK); !bytes.Equal(first, again) {
			t.Fatal("warm cover differs from the initial response")
		}
		timeline = get("timeline-cover", http.StatusOK)
		legacyTimeline = get("timeline-soft", http.StatusOK)
	})
	img, err = jpeg.Decode(bytes.NewReader(timeline))
	if err != nil || img.Bounds().Size() != image.Pt(600, 600) {
		t.Fatalf("expected a square JPEG: %v", err)
	}
	for _, point := range []image.Point{{2, 2}, {597, 2}, {2, 597}, {597, 597}} {
		r, g, b, _ := img.At(point.X, point.Y).RGBA()
		if r < 0xa000 || g > 0x3000 || b > 0x3000 {
			t.Fatalf("portrait video did not fill the timeline cover at %v", point)
		}
	}
	if bytes.Equal(timeline, legacyTimeline) {
		t.Fatal("legacy timeline soft format should use a separate rendition")
	}
	if metadataReads != 1 || videoDownloads != 1 || cache.puts != 4 {
		t.Fatalf("warm cover should avoid re-decoding: CI=%d video=%d cache PUT=%d", metadataReads, videoDownloads, cache.puts)
	}
	if _, err := svc.Revoke(t.Context(), scope, content.ID, content.Revision, "test revocation", "video-share-revoke"); err != nil {
		t.Fatal(err)
	}
	reads := cache.gets
	get("chat-cover", http.StatusNotFound)
	if metadataReads != 1 || videoDownloads != 1 || cache.gets != reads {
		t.Fatal("revoked content touched the cache or video")
	}

	t.Run("author sees a real frame for an unpublished draft without saving a cover", func(t *testing.T) {
		t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
		draft, err := svc.SaveContent(t.Context(), scope, "", tracking.Draft{
			Title: "未发布的视频", Body: "正文", Rights: "own", Owner: "owner-a", MediaIDs: []string{id},
		})
		if err != nil {
			t.Fatal(err)
		}
		path := "/workbench/contents/" + draft.ID + "/preview-cover"
		withBusyFrameSlot(func() {
			if got := workbenchRequest(t, router, http.MethodGet, path, nil); got.Code != http.StatusOK {
				t.Fatalf("draft did not reuse the persisted video frame while capture was busy: %d", got.Code)
			}
		})
		for range 2 {
			got := workbenchRequest(t, router, http.MethodGet, path, nil)
			if got.Code != http.StatusOK {
				t.Fatalf("draft video preview = %d", got.Code)
			}
			preview, err := jpeg.Decode(got.Body)
			if err != nil || preview.Bounds().Dx() != preview.Bounds().Dy() || preview.Bounds().Dx() > 480 {
				t.Fatalf("draft preview is not a bounded square JPEG: %v", err)
			}
			r, g, b, _ := preview.At(45, 45).RGBA()
			if r < 0xa000 || g > 0x3000 || b > 0x3000 {
				t.Fatal("draft preview did not use the red scene")
			}
		}
		svc.ResolveCollectionDiscoveryOrganization = func(context.Context, int64) (int64, error) { return 7, nil }
		root, err := svc.SaveProjectCollection(t.Context(), scope, "", tracking.ProjectCollectionDraft{
			Title: "团队视频", Owner: scope.Owners[0], IdempotencyKey: "team-video-frame",
		})
		if err != nil {
			t.Fatal(err)
		}
		organized, err := svc.OrganizeProjectCollections(t.Context(), scope, tracking.ProjectCollectionOrganizeRequest{
			Items:   []tracking.ProjectCollectionItemInput{{ContentID: draft.ID}},
			Changes: []tracking.ProjectCollectionChange{{CollectionID: root.ID, ExpectedRevision: root.Revision, Operation: "add"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SetProjectCollectionTeamSharing(t.Context(), scope, root.ID, organized.Collections[0].Revision, true); err != nil {
			t.Fatal(err)
		}
		teamPath := "/workbench/project-collections/" + root.ID + "/team/folders/" + root.ID + "/items/" + draft.ID + "/versions/0/cover"
		withBusyFrameSlot(func() {
			team := workbenchRequest(t, router, http.MethodGet, teamPath, nil)
			if team.Code != http.StatusOK || team.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("team preview = %d, cache = %q", team.Code, team.Header().Get("Cache-Control"))
			}
			img, err := jpeg.Decode(team.Body)
			if err != nil {
				t.Fatal(err)
			}
			r, g, b, _ := img.At(45, 45).RGBA()
			if r < 0xa000 || g > 0x3000 || b > 0x3000 {
				t.Fatal("team preview did not use the persisted red frame")
			}
		})
		if metadataReads != 1 || videoDownloads != 1 {
			t.Fatal("draft and published covers did not reuse one persisted frame")
		}
		list, err := svc.WorkbenchContents(t.Context(), scope, tracking.Filter{Content: draft.ID})
		if err != nil {
			t.Fatal(err)
		}
		if latest := list.Items.([]tracking.Content)[0]; latest.Revision != draft.Revision || latest.Cover != nil || len(latest.Media) != 1 || latest.Status != "draft" {
			t.Fatal("preview changed the draft")
		}
	})
}

func TestCaptureLegacyVideoShareFrameSamplesShortClipsAndSkipsFades(t *testing.T) {
	jpg := func(brightness byte) []byte {
		t.Helper()
		frame := image.NewGray(image.Rect(0, 0, 32, 32))
		for i := range frame.Pix {
			frame.Pix[i] = brightness
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, frame, nil); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	black, visible := jpg(0), jpg(128)
	for _, tc := range []struct {
		name     string
		duration int64
		times    []int64
	}{{"short clip", 400, []int64{200}}, {"slow fade", 4000, []int64{1000, 3000}}} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []int64
			got, err := captureLegacyVideoShareFrame(tc.duration, func(ms int64) ([]byte, error) {
				calls = append(calls, ms)
				if len(tc.times) > 1 && ms == tc.times[0] {
					return black, nil
				}
				return visible, nil
			})
			if err != nil || !bytes.Equal(got, visible) {
				t.Fatalf("expected a visible frame: %v", err)
			}
			if !slices.Equal(calls, tc.times) {
				t.Fatalf("unexpected timestamps: %v", calls)
			}
		})
	}
}
