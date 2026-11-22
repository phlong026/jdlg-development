package route

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"service/contentimport"
	"service/contentstorage"
	"service/tracking"
)

type importFileObjects struct {
	data     map[string][]byte
	filePuts int
	gets     int
	headMIME string
}

func (s *importFileObjects) Put(context.Context, string, string, []byte, string) error {
	return errors.New("byte put must not be used")
}
func (s *importFileObjects) PutFile(_ context.Context, tenant, id, path string, size int64, _ string, digest string) error {
	data, err := os.ReadFile(path)
	if err != nil || int64(len(data)) != size {
		return contentstorage.ErrIntegrity
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != digest {
		return contentstorage.ErrIntegrity
	}
	s.filePuts++
	s.data[tenant+":"+id] = data
	return nil
}
func (s *importFileObjects) Get(_ context.Context, tenant, id string, max int64) ([]byte, string, error) {
	s.gets++
	data, ok := s.data[tenant+":"+id]
	if !ok {
		return nil, "", contentstorage.ErrNotFound
	}
	if int64(len(data)) > max {
		return nil, "", contentstorage.ErrIntegrity
	}
	return data, "video/mp4", nil
}
func (s *importFileObjects) Head(_ context.Context, tenant, id string) (contentstorage.Metadata, error) {
	data, ok := s.data[tenant+":"+id]
	if !ok {
		return contentstorage.Metadata{}, contentstorage.ErrNotFound
	}
	mime := s.headMIME
	if mime == "" {
		mime = "video/mp4"
	}
	return contentstorage.Metadata{Size: int64(len(data)), MIME: mime}, nil
}

func TestLargeImportVideoUsesFilePipelineAndFiveHundredMiBLimit(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	payload := videoUploadMP4(1280, 720)
	path := filepath.Join(t.TempDir(), "source.mp4")
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(payload)
	var gotMax int64
	asset, err := saveImportedMediaFile(context.Background(), svc, scope, contentimport.Job{ID: "large-video-job", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Platform: contentimport.Channels}, 0, contentimport.RemoteMedia{ID: "channel-video", Kind: "video", URL: "https://mpvideo.qpic.cn/v.mp4"}, func(_ context.Context, _ contentimport.Platform, _ string, max int64) (contentimport.MediaFile, error) {
		gotMax = max
		return contentimport.MediaFile{Path: path, Size: int64(len(payload)), MIME: "video/mp4", SHA256: hex.EncodeToString(digest[:])}, nil
	})
	if err != nil || gotMax != 500<<20 || asset.Kind != "video" || asset.Width != 1280 || asset.Height != 720 {
		t.Fatalf("asset=%+v max=%d err=%v", asset, gotMax, err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary source was not cleaned up: %v", err)
	}
}

func TestImportVideoUsesCOSPutFileAndHeadForDedupe(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	objects := &importFileObjects{data: map[string][]byte{}}
	svc.MediaObjects = objects
	payload := videoUploadMP4(640, 360)
	digest := sha256.Sum256(payload)
	fetches := 0
	job := contentimport.Job{ID: "cos-video-job", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Platform: contentimport.Channels}
	source := contentimport.RemoteMedia{ID: "channel-video-cos", Kind: "video", URL: "https://mpvideo.qpic.cn/v.mp4"}
	fetch := func(context.Context, contentimport.Platform, string, int64) (contentimport.MediaFile, error) {
		fetches++
		path := filepath.Join(t.TempDir(), "source.mp4")
		if err := os.WriteFile(path, payload, 0600); err != nil {
			t.Fatal(err)
		}
		return contentimport.MediaFile{Path: path, Size: int64(len(payload)), MIME: "video/mp4", SHA256: hex.EncodeToString(digest[:])}, nil
	}
	first, err := saveImportedMediaFile(context.Background(), svc, scope, job, 0, source, fetch)
	if err != nil {
		t.Fatal(err)
	}
	second, err := saveImportedMediaFile(context.Background(), svc, scope, job, 0, source, fetch)
	if err != nil || first.ID != second.ID || objects.filePuts != 1 || objects.gets != 0 || fetches != 1 {
		t.Fatalf("first=%+v second=%+v puts=%d gets=%d fetches=%d err=%v", first, second, objects.filePuts, objects.gets, fetches, err)
	}
}

type xhsImportFixturePage string

func (page xhsImportFixturePage) FetchXHSPage(context.Context, string) ([]byte, error) {
	return []byte(page), nil
}

type xhsImportFixtureStore struct {
	contentimport.JobStore
	job contentimport.Job
}

func (store *xhsImportFixtureStore) Claim(context.Context, time.Time, time.Duration) (contentimport.Job, error) {
	return store.job, nil
}

func (store *xhsImportFixtureStore) BeginResolve(context.Context, string, string) error { return nil }
func (store *xhsImportFixtureStore) Renew(context.Context, string, string, time.Time, time.Duration) error {
	return nil
}

func (store *xhsImportFixtureStore) SaveResolution(_ context.Context, _, _ string, doc contentimport.Document) error {
	store.job.Document = &doc
	return nil
}

func (store *xhsImportFixtureStore) Finish(_ context.Context, _, _, status, contentID, code string) error {
	store.job.Status = status
	store.job.ContentID = contentID
	store.job.ErrorCode = code
	return nil
}

func TestXHSImportStoresLiWeigangVideoAndCoverInDraft(t *testing.T) {
	const noteID = "6a1000830000000035033b38"
	const shareURL = "https://www.xiaohongshu.com/discovery/item/" + noteID + "?source=webshare&xhsshare=pc_web&xsec_token=sample&xsec_source=pc_share"
	const videoURL = "https://sns-video-qc.xhscdn.com/stream/sample.mp4?sign=sample"
	const coverURL = "https://ci.xiaohongshu.com/spectrum/sample?imageView2/2/w/0/format/jpg"
	const caption = "上次50万改造的老宅基本完工，看看这次总共又多花了多少钱"

	ctx := context.Background()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	link, err := contentimport.ParseSourceLink(shareURL)
	if err != nil {
		t.Fatal(err)
	}
	store := &xhsImportFixtureStore{job: contentimport.Job{ID: "xhs-import-regression", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Platform: link.Platform, URL: link.URL, Rights: "authorized"}}
	var page contentimport.XHSPageFetcher = xhsImportFixturePage(`<script>window.__INITIAL_STATE__={"note":{"noteDetailMap":{"` + noteID + `":{"note":{"noteId":"` + noteID + `","type":"video"}}}}};</script>`)
	providerCalls := 0
	paid := contentimport.NewDouyidouResolver(contentimport.DouyidouConfig{AppID: "test-app", AppSecret: "test-secret", HTTPClient: &http.Client{
		Transport: identityTransport(func(req *http.Request) (*http.Response, error) {
			providerCalls++
			if !strings.Contains(req.URL.Query().Get("url"), noteID) {
				t.Fatal("upstream request did not identify the requested note")
			}
			body := `{"code":0,"data":{"video":["` + videoURL + `"],"images":[],"cover":"` + coverURL + `","type":"video","title":null,"text":"` + caption + `","id":null,"author":{"nickname":"李维刚"},"other":{"duration":0}},"message":"ok"}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		}),
	}})
	var cover bytes.Buffer
	if err := png.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 20, 30))); err != nil {
		t.Fatal(err)
	}
	video := videoUploadMP4(720, 1280)
	media := map[string][]byte{videoURL: video, coverURL: cover.Bytes()}
	fetch := func(_ context.Context, platform contentimport.Platform, raw string, _ int64) (contentimport.MediaFile, error) {
		payload, ok := media[raw]
		if !ok || platform != contentimport.Xiaohongshu {
			return contentimport.MediaFile{}, errors.New("unexpected media fetch")
		}
		path := filepath.Join(t.TempDir(), "download")
		if err := os.WriteFile(path, payload, 0600); err != nil {
			return contentimport.MediaFile{}, err
		}
		return contentimport.MediaFile{Path: path, Size: int64(len(payload))}, nil
	}
	worker := &contentimport.Worker{
		Store:         store,
		LeaseDuration: time.Minute,
		Resolvers: map[contentimport.Platform]contentimport.DocumentResolver{
			contentimport.Xiaohongshu: contentimport.VideoDocumentResolver{Resolver: contentimport.XHSResolver{Fetcher: page, Video: paid.ResolveXHSVideo}},
		},
		Authorize: func(context.Context, contentimport.Job) error { return nil },
		SaveMedia: func(ctx context.Context, job contentimport.Job, index int, media contentimport.RemoteMedia) (tracking.Asset, error) {
			return saveImportedMediaFile(ctx, svc, scope, job, index, media, fetch)
		},
		SaveDraft: func(ctx context.Context, job contentimport.Job, doc contentimport.Document, assets []tracking.Asset) (string, error) {
			draft, err := importDraft(job, doc, assets)
			if err != nil {
				return "", err
			}
			content, err := svc.SaveImportedDraft(ctx, scope, job.ID, draft, map[string]string{"source_id": doc.Source.ID})
			return content.ID, err
		},
	}
	if ran, err := worker.RunOnce(ctx); err != nil || !ran || store.job.Status != contentimport.Ready || providerCalls != 1 {
		t.Fatalf("ran=%v status=%s error_code=%s provider_calls=%d err=%v", ran, store.job.Status, store.job.ErrorCode, providerCalls, err)
	}
	if store.job.Document == nil || store.job.Document.Source.ID != noteID {
		t.Fatal("worker did not persist the requested note identity")
	}
	response := callImport(router, "GET", "/workbench/contents/"+store.job.ContentID, "")
	var envelope struct {
		Data tracking.Content `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil || response.Code != http.StatusOK {
		t.Fatalf("workbench draft read: HTTP %d: %s, error %v", response.Code, response.Body.String(), err)
	}
	content := envelope.Data
	if content.Status != "draft" || content.Presentation != "video" || content.SourceURL != store.job.Document.Source.SourceURL || !strings.Contains(content.Body, caption) || len(content.Media) != 1 || content.Cover == nil {
		t.Fatalf("unexpected draft: %+v", content)
	}
	videoAsset, coverAsset := content.Media[0], *content.Cover
	if videoAsset.MIME != "video/mp4" || coverAsset.MIME != "image/png" || !strings.Contains(content.Body, videoAsset.ID) || strings.Contains(content.Body, "remote-") {
		t.Fatalf("draft media references: body=%s video=%+v cover=%+v", content.Body, videoAsset, coverAsset)
	}
	for _, fixture := range []struct {
		asset tracking.Asset
		bytes []byte
	}{{videoAsset, video}, {coverAsset, cover.Bytes()}} {
		stored, err := os.ReadFile(filepath.Join(root, fixture.asset.ID))
		if err != nil || !bytes.Equal(stored, fixture.bytes) {
			t.Fatalf("stored %s did not match source file, err=%v", fixture.asset.Kind, err)
		}
	}
}

func TestImportMediaIsPrivateValidatedAndRestartIdempotent(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	fetches := 0
	fetch := func(context.Context, contentimport.Platform, string, int64) ([]byte, string, error) {
		fetches++
		return data.Bytes(), "image/png", nil
	}
	job := contentimport.Job{ID: "job-import-test-one", Tenant: "workbench", Owner: "owner-a", Actor: 11, Platform: contentimport.WechatArticle}
	media := contentimport.RemoteMedia{ID: "source-image-one", Kind: "image", URL: "https://mmbiz.qpic.cn/source"}
	first, err := saveImportedMedia(context.Background(), svc, scope, job, 0, media, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Media(context.Background(), nil, first.ID); err == nil {
		t.Fatal("draft image public")
	}
	again, err := saveImportedMedia(context.Background(), svc, scope, job, 0, media, fetch)
	if err != nil || first.ID != again.ID || fetches != 1 {
		t.Fatal(first, again, fetches, err)
	}
	another := job
	another.ID = "different-import-job"
	reused, reuseErr := saveImportedMedia(context.Background(), svc, scope, another, 0, media, fetch)
	if reuseErr != nil || reused.ID != first.ID || fetches != 1 {
		t.Fatal("source cache not reused", reused, fetches, reuseErr)
	}
	stat, err := os.Stat(os.Getenv("TRACKING_MEDIA_DIR") + "/" + first.ID)
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal(stat, err)
	}
	path := os.Getenv("TRACKING_MEDIA_DIR") + "/" + first.ID
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := saveImportedMedia(context.Background(), svc, scope, job, 0, media, fetch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("missing object was not restored", err)
	}
	media.Kind = "video"
	if _, err = saveImportedMedia(context.Background(), svc, scope, job, 1, media, fetch); err == nil {
		t.Fatal("image masqueraded as video")
	}
}

func TestDajialaArticleDraftPreservesImageAndVideoPlacement(t *testing.T) {
	const articleURL = "https://mp.weixin.qq.com/s/dajiala-test"
	const firstImage = "https://mmbiz.qpic.cn/mmbiz_png/first/0"
	const secondImage = "https://mmbiz.qpic.cn/mmbiz_png/second/0"
	const firstVideo = "https://mpvideo.qpic.cn/first.mp4?vid=wxv_11111111"
	const secondVideo = "https://mpvideo.qpic.cn/second.mp4?vid=wxv_22222222"
	const response = `{"code":0,"title":"多视频文章","url":"` + articleURL + `","content_multi_text":"<h2 style=\"text-align:center\">正文开头</h2><img data-src=\"` + firstImage + `\"><p>首段视频</p><iframe data-mpvid=\"wxv_11111111\"></iframe><p>两段之间</p><img data-src=\"` + secondImage + `\"><p>下一段视频</p><iframe data-mpvid=\"wxv_22222222\"></iframe><p>正文末尾</p>","video_urls":["` + secondVideo + `","` + firstVideo + `"]}`
	resolver := contentimport.NewDajialaArticleResolver(contentimport.DajialaArticleConfig{APIKey: "test-only", HTTPClient: &http.Client{
		Transport: identityTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}, nil
		}),
	}})
	ctx := context.Background()
	doc, err := resolver.ResolveDocument(ctx, articleURL)
	if err != nil {
		t.Fatal(err)
	}
	wantURLs := []string{firstImage, firstVideo, secondImage, secondVideo}
	if len(doc.Source.Media) != len(wantURLs) {
		t.Fatalf("media count=%d, want %d", len(doc.Source.Media), len(wantURLs))
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	job := contentimport.Job{ID: "dajiala-fixture", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Rights: "authorized", Platform: contentimport.WechatArticle}
	var firstPNG, secondPNG bytes.Buffer
	if err := png.Encode(&firstPNG, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&secondPNG, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	payloads := map[string][]byte{
		firstImage: firstPNG.Bytes(), firstVideo: videoUploadMP4(640, 360),
		secondImage: secondPNG.Bytes(), secondVideo: videoUploadMP4(720, 1280),
	}
	fetch := func(_ context.Context, platform contentimport.Platform, raw string, _ int64) (contentimport.MediaFile, error) {
		data, ok := payloads[raw]
		if platform != contentimport.WechatArticle || !ok {
			return contentimport.MediaFile{}, errors.New("unexpected article media request")
		}
		path := filepath.Join(t.TempDir(), "media")
		err := os.WriteFile(path, data, 0600)
		return contentimport.MediaFile{Path: path, Size: int64(len(data))}, err
	}
	assets := make([]tracking.Asset, len(wantURLs))
	for index, media := range doc.Source.Media {
		if media.URL != wantURLs[index] {
			t.Fatalf("media %d=%s, want %s", index, media.URL, wantURLs[index])
		}
		asset, err := saveImportedMediaFile(ctx, svc, scope, job, index, media, fetch)
		if err != nil {
			t.Fatalf("save media %d: %v", index, err)
		}
		data, err := os.ReadFile(filepath.Join(root, asset.ID))
		if err != nil || !bytes.Equal(data, payloads[media.URL]) {
			t.Fatalf("media %d does not match stored bytes: %v", index, err)
		}
		assets[index] = asset
	}
	draft, err := importDraft(job, doc, assets)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := svc.SaveImportedDraft(ctx, scope, job.ID, draft, map[string]string{"source_id": doc.Source.ID})
	if err != nil {
		t.Fatal(err)
	}
	read := callImport(router, "GET", "/workbench/contents/"+saved.ID, "")
	var envelope struct {
		Data tracking.Content `json:"data"`
	}
	if err := json.Unmarshal(read.Body.Bytes(), &envelope); err != nil || read.Code != http.StatusOK {
		t.Fatalf("draft read: HTTP %d, error %v: %s", read.Code, err, read.Body.String())
	}
	if envelope.Data.Status != "draft" || envelope.Data.SourceURL != articleURL || len(envelope.Data.Media) != len(wantURLs) {
		t.Fatalf("expected readable draft with four assets, got %+v", envelope.Data)
	}
	var body tracking.ArticleDocument
	if err := json.Unmarshal([]byte(envelope.Data.Body), &body); err != nil {
		t.Fatal(err)
	}
	layout := body.LayoutHTML
	if !strings.Contains(layout, `style="text-align:center"`) || strings.Contains(layout, "remote-") {
		t.Fatalf("expected preserved style and local asset references: %s", layout)
	}
	markers := []string{"正文开头", assets[0].ID, "首段视频", assets[1].ID, "两段之间", assets[2].ID, "下一段视频", assets[3].ID, "正文末尾"}
	last := -1
	for _, marker := range markers {
		offset := strings.Index(layout, marker)
		if offset <= last {
			t.Fatalf("marker %q is missing or out of order: %s", marker, layout)
		}
		last = offset
	}
}

func TestImportDraftReplacesEveryRemoteReference(t *testing.T) {
	doc := contentimport.Document{Source: contentimport.Source{Title: "导入", SourceURL: "https://mp.weixin.qq.com/s/example", Media: []contentimport.RemoteMedia{{Kind: "image"}}}, Body: tracking.ArticleDocument{Schema: 1, Blocks: []tracking.ArticleBlock{{Kind: "image", MediaID: "remote-0000"}}}}
	job := contentimport.Job{ID: "job-test", Owner: "one", Rights: "authorized"}
	draft, err := importDraft(job, doc, []tracking.Asset{{ID: "actual-media-one", Kind: "image"}})
	if err != nil || bytes.Contains([]byte(draft.Body), []byte("remote-")) {
		t.Fatal(draft, err)
	}
	doc.Body.Blocks[0].MediaID = "remote-9999"
	if _, err = importDraft(job, doc, []tracking.Asset{{ID: "actual-media-one", Kind: "image"}}); err == nil {
		t.Fatal("missing reference accepted")
	}
}
func TestImportDraftRepeatedImageUsesOneAssetGrant(t *testing.T) {
	doc := contentimport.Document{Source: contentimport.Source{Title: "重复图片", SourceURL: "https://mp.weixin.qq.com/s/example", Media: []contentimport.RemoteMedia{{Kind: "image"}}}, Body: tracking.ArticleDocument{Schema: 1, Blocks: []tracking.ArticleBlock{{Kind: "image", MediaID: "remote-0000"}, {Kind: "image", MediaID: "remote-0000"}}}}
	draft, err := importDraft(contentimport.Job{Owner: "one", Rights: "authorized"}, doc, []tracking.Asset{{ID: "stored-image-one", Kind: "image"}})
	if err != nil || len(draft.MediaIDs) != 1 || strings.Count(draft.Body, "stored-image-one") != 2 {
		t.Fatal(draft, err)
	}
}

func TestImportDraftRewritesLayoutOnlyNestedMediaAndKeepsGrant(t *testing.T) {
	doc := contentimport.Document{
		Source: contentimport.Source{Title: "嵌套视频", SourceURL: "https://mp.weixin.qq.com/s/example", Media: []contentimport.RemoteMedia{{Kind: "video"}}},
		Body:   tracking.ArticleDocument{Schema: 1, LayoutHTML: `<blockquote>引用<jd-video data-media-id="remote-0000"></jd-video></blockquote>`, Blocks: []tracking.ArticleBlock{{Kind: "quote", Text: "引用"}}},
	}
	draft, err := importDraft(contentimport.Job{Owner: "one", Rights: "authorized"}, doc, []tracking.Asset{{ID: "stored-video-one", Kind: "video"}})
	if err != nil || len(draft.MediaIDs) != 1 || draft.MediaIDs[0] != "stored-video-one" || strings.Contains(draft.Body, "remote-0000") || !strings.Contains(draft.Body, "stored-video-one") {
		t.Fatalf("layout-only media not rewritten: %+v err=%v", draft, err)
	}
}

// Exercise the file pipeline past the old 50MiB boundary without allocating
// the video payload in the test process.
func TestImportStoresVideoLargerThanLegacyFiftyMiBLimit(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	sourcePath := filepath.Join(t.TempDir(), "large-import.mp4")
	file, err := os.OpenFile(sourcePath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err = file.Write(videoUploadMP4(1280, 720)); err != nil {
		t.Fatal(err)
	}
	const payload = int64(51 << 20)
	header := make([]byte, 8)
	binary.BigEndian.PutUint32(header[:4], uint32(payload+8))
	copy(header[4:], "mdat")
	if _, err = file.Write(header); err != nil {
		t.Fatal(err)
	}
	size, err := file.Seek(payload-1, io.SeekCurrent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte{0}); err != nil {
		t.Fatal(err)
	}
	size++
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	asset, err := saveImportedMediaFile(context.Background(), svc, scope, contentimport.Job{ID: "over-fifty", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Platform: contentimport.Channels}, 0, contentimport.RemoteMedia{ID: "large", Kind: "video", URL: "https://mpvideo.qpic.cn/v.mp4"}, func(context.Context, contentimport.Platform, string, int64) (contentimport.MediaFile, error) {
		return contentimport.MediaFile{Path: sourcePath, Size: size, MIME: "video/mp4"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := os.Stat(filepath.Join(root, asset.ID))
	if err != nil || stored.Size() != size || stored.Size() <= 50<<20 {
		t.Fatalf("size=%d stored=%v err=%v", size, stored, err)
	}
}

func TestImportDedupeRejectsStoredObjectMIMEMismatch(t *testing.T) {
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	id := "11111111111111111111111111111111"
	asset := tracking.Asset{ID: id, Kind: "video", URL: "/api/v1/miniprogram/tracking/media/" + id, MIME: "video/mp4", Width: 640, Height: 360}
	if err := svc.AddMedia(context.Background(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	objects := &importFileObjects{data: map[string][]byte{scope.Tenant + ":" + id: videoUploadMP4(640, 360)}, headMIME: "image/jpeg"}
	svc.MediaObjects = objects
	_, found, err := existingImportedMediaFile(context.Background(), svc, scope, id, 500<<20)
	var resolveErr *contentimport.ResolveError
	if found || !errors.As(err, &resolveErr) || resolveErr.Code != "invalid_stored_media" {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if objects.gets != 0 {
		t.Fatal("dedupe buffered the video")
	}
}

func TestEmbeddedChannelsVideoUsesChannelsDownloadPolicy(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	t.Setenv("TRACKING_MEDIA_DIR", root)
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a"}, Manage: true}
	_, svc := newWorkbenchHandlerFixture(t, &scope)
	job := contentimport.Job{ID: "embedded-channels-test", Tenant: scope.Tenant, Actor: scope.Actor, Owner: "owner-a", Platform: contentimport.WechatArticle}
	source := contentimport.RemoteMedia{ID: "channels-14940144898316503592", Kind: "video", URL: "https://finder.video.qq.com/251/20302/stodownload?token=example", DownloadPlatform: contentimport.Channels}
	videos := 0
	fetch := func(_ context.Context, platform contentimport.Platform, raw string, _ int64) (contentimport.MediaFile, error) {
		if platform != contentimport.Channels || raw != source.URL {
			t.Fatal("wrong platform policy for Channels download")
		}
		videos++
		data := videoUploadMP4(640, 360)
		path := filepath.Join(t.TempDir(), "video")
		return contentimport.MediaFile{Path: path, Size: int64(len(data))}, os.WriteFile(path, data, 0600)
	}
	for _, invalid := range []struct {
		job   contentimport.Job
		media contentimport.RemoteMedia
	}{
		{job, contentimport.RemoteMedia{ID: source.ID, Kind: "image", DownloadPlatform: contentimport.Channels}},
		{job, contentimport.RemoteMedia{ID: "unverified-video", Kind: "video", DownloadPlatform: contentimport.Channels}},
		{contentimport.Job{Platform: contentimport.Xiaohongshu, Tenant: job.Tenant, Actor: job.Actor, Owner: job.Owner}, source},
	} {
		if _, err := saveImportedMediaFile(context.Background(), svc, scope, invalid.job, 0, invalid.media, fetch); err == nil {
			t.Fatal("unexpected platform override")
		}
	}
	if asset, err := saveImportedMediaFile(context.Background(), svc, scope, job, 0, source, fetch); err != nil || asset.Kind != "video" || videos != 1 {
		t.Fatalf("asset kind=%q fetches=%d err=%v", asset.Kind, videos, err)
	}
}
