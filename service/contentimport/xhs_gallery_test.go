package contentimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type stubXHSPageFetcher struct {
	body []byte
	err  error
	seen string
}

type stubXHSVideoResolver struct {
	source Source
	err    error
	calls  int
	seen   string
}

func (resolver *stubXHSVideoResolver) Resolve(_ context.Context, raw, _ string) (Source, error) {
	resolver.calls++
	resolver.seen = raw
	return resolver.source, resolver.err
}

func (fetcher *stubXHSPageFetcher) FetchXHSPage(_ context.Context, raw string) ([]byte, error) {
	fetcher.seen = raw
	return fetcher.body, fetcher.err
}

func xhsImage(defaultURL, previewURL string, width, height int) map[string]any {
	return map[string]any{
		"urlDefault": defaultURL,
		"urlPre":     previewURL,
		"width":      width,
		"height":     height,
		"infoList": []map[string]any{
			{"imageScene": "WB_PRV", "url": previewURL},
			{"imageScene": "WB_DFT", "url": defaultURL},
		},
	}
}

func xhsInitialStatePage(noteID, noteType, title, description string, images []map[string]any) []byte {
	state := map[string]any{
		"note": map[string]any{
			"noteDetailMap": map[string]any{
				noteID: map[string]any{
					"note": map[string]any{
						"noteId":    noteID,
						"type":      noteType,
						"title":     title,
						"desc":      description,
						"user":      map[string]any{"nickname": "作者甲"},
						"imageList": images,
					},
				},
			},
		},
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		panic(err)
	}
	// Real pages currently contain JavaScript undefined values outside strings.
	// The parser must normalize those tokens without rewriting note text.
	script := string(encoded[:len(encoded)-1]) + `,"serverFlags":undefined}`
	return []byte(`<html><body><script>window.__INITIAL_STATE__=` + script + `;</script></body></html>`)
}

func TestParseXiaohongshuGalleryPreservesFullTextAndImageOrder(t *testing.T) {
	const noteID = "6a9206bc000000001e0160eb"
	const description = "第一段完整文案\n第二段的 undefined 字样仍需保留 #自建房[话题]#"
	first := "http://sns-webpic-qc.xhscdn.com/path/first.webp"
	second := "https://sns-webpic-qc.xhscdn.com/path/second.webp"
	page := xhsInitialStatePage(noteID, "normal", "三图案例", description, []map[string]any{
		xhsImage(first, "http://sns-webpic-qc.xhscdn.com/path/first-preview.webp", 1272, 2772),
		xhsImage(second, "https://sns-webpic-qc.xhscdn.com/path/second-preview.webp", 1080, 1440),
		xhsImage(first, "http://sns-webpic-qc.xhscdn.com/path/first-preview.webp", 1272, 2772),
	})

	source, err := ParseXiaohongshuGallery(
		"https://www.xiaohongshu.com/explore/6A9206BC000000001E0160EB?xsec_token=token%2Bvalue&xsec_source=pc_feed",
		page,
	)
	if err != nil {
		t.Fatal(err)
	}
	if source.ID != noteID || source.Platform != Xiaohongshu || source.Title != "三图案例" || source.Author != "作者甲" {
		t.Fatalf("metadata = %#v", source)
	}
	if source.SourceURL != "https://www.xiaohongshu.com/explore/6a9206bc000000001e0160eb?xsec_source=pc_feed&xsec_token=token%2Bvalue" {
		t.Fatalf("source URL = %q", source.SourceURL)
	}
	if source.Text != description {
		t.Fatalf("text = %q", source.Text)
	}
	if source.WatermarkExtraction {
		t.Fatal("photo gallery must not claim pixel-level watermark extraction")
	}
	if source.CoverURL != "https://sns-webpic-qc.xhscdn.com/path/first.webp" {
		t.Fatalf("cover = %q", source.CoverURL)
	}
	if len(source.Media) != 3 {
		t.Fatalf("media count = %d", len(source.Media))
	}
	wantURLs := []string{
		"https://sns-webpic-qc.xhscdn.com/path/first.webp",
		second,
		"https://sns-webpic-qc.xhscdn.com/path/first.webp",
	}
	for index, media := range source.Media {
		if media.Kind != "image" || media.URL != wantURLs[index] || media.Width <= 0 || media.Height <= 0 {
			t.Fatalf("media[%d] = %#v", index, media)
		}
		if media.ID != fmt.Sprintf("%s-image-%02d", noteID, index+1) {
			t.Fatalf("media[%d] id = %q", index, media.ID)
		}
	}

}

func TestParseXiaohongshuGalleryRoutesVideoWithoutUsingItsCover(t *testing.T) {
	const noteID = "6a77dfe10000000029032ba0"
	page := xhsInitialStatePage(noteID, "video", "视频笔记", "视频说明", []map[string]any{
		xhsImage("https://sns-webpic-qc.xhscdn.com/video/cover.webp", "https://sns-webpic-qc.xhscdn.com/video/preview.webp", 1080, 1440),
	})
	_, err := ParseXiaohongshuGallery("https://www.xiaohongshu.com/explore/"+noteID, page)
	if errorCode(err) != "xhs_video_source" {
		t.Fatalf("error = %#v", err)
	}
	_, err = (XHSResolver{Fetcher: &stubXHSPageFetcher{body: page}}).Resolve(context.Background(), "https://www.xiaohongshu.com/explore/"+noteID)
	if errorCode(err) != "provider_not_configured" {
		t.Fatalf("missing video provider error = %#v", err)
	}

	fetcher := &stubXHSPageFetcher{body: page}
	video := &stubXHSVideoResolver{source: Source{Platform: Xiaohongshu, ID: noteID}}
	resolver := XHSResolver{Fetcher: fetcher, Video: video.Resolve}
	source, err := resolver.Resolve(context.Background(), "https://www.xiaohongshu.com/explore/"+noteID)
	if err != nil || source.ID != noteID {
		t.Fatalf("Resolve() = %#v, %v", source, err)
	}
	if video.calls != 1 || video.seen != "https://www.xiaohongshu.com/explore/"+noteID {
		t.Fatalf("video fallback calls=%d seen=%q", video.calls, video.seen)
	}

	video = &stubXHSVideoResolver{err: uncertainResult()}
	resolver.Video = video.Resolve
	_, err = resolver.Resolve(context.Background(), "https://www.xiaohongshu.com/explore/"+noteID)
	if resolved, ok := err.(*ResolveError); !ok || resolved.Code != "submission_uncertain" || !resolved.Uncertain || video.calls != 1 {
		t.Fatalf("uncertain paid result = %#v, calls=%d", err, video.calls)
	}
}

func TestXHSVideoImportValidatesLiWeigangNoteIdentity(t *testing.T) {
	const noteID = "6a1000830000000035033b38"
	const share = "86 【李维刚 | 小红书】 😆 https://www.xiaohongshu.com/discovery/item/" + noteID + "?xsec_token=example&xsec_source=pc_share"
	const videoURL = "https://sns-video-qc.xhscdn.com/stream/example.mp4"
	const coverURL = "https://ci.xiaohongshu.com/spectrum/example.jpg"
	page := xhsInitialStatePage(noteID, "video", "老房改造", "", nil)
	tests := []struct {
		name           string
		share          string
		identityFields string
		imagesOnly     bool
		wantCode       string
	}{
		{name: "missing ID", share: share, identityFields: `"id":null`},
		{name: "short link with missing ID", share: "https://xhslink.cn/m/sample", identityFields: `"id":null`},
		{name: "matching ID", share: share, identityFields: `"note_id":"6A1000830000000035033B38"`},
		{name: "different ID", share: share, identityFields: `"id":"6a1000830000000035033b39"`, wantCode: "provider_identity_mismatch"},
		{name: "conflicting ID fields", share: share, identityFields: `"note_id":"6a1000830000000035033b38","id":"6a1000830000000035033b39"`, wantCode: "provider_identity_mismatch"},
		{name: "image-only response for verified video", share: share, identityFields: `"id":null`, imagesOnly: true, wantCode: "missing_video"},
		{name: "malformed ID", share: share, identityFields: `"id":"123"`, wantCode: "invalid_native_id"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			body := `{"code":0,"data":{"video":["` + videoURL + `"],"images":[],"title":null,"text":"上次50万改造的老宅基本完工","cover":"` + coverURL + `","type":"video","author":{"nickname":"李维刚"},` + test.identityFields + `}}`
			if test.imagesOnly {
				body = `{"code":0,"data":{"video":[],"images":["https://ci.xiaohongshu.com/notes_pre_post/sample"],"cover":null,"type":"note","id":null}}`
			}
			provider := NewDouyidouResolver(DouyidouConfig{AppID: "demo", AppSecret: "demo", HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return response(http.StatusOK, body), nil
			})}})
			resolver := VideoDocumentResolver{Resolver: XHSResolver{Fetcher: &stubXHSPageFetcher{body: page}, Video: provider.ResolveXHSVideo}}
			doc, err := resolver.ResolveDocument(context.Background(), test.share)
			if calls != 1 || errorCode(err) != test.wantCode {
				t.Fatalf("provider calls=%d, err=%v, want %q", calls, err, test.wantCode)
			}
			if test.wantCode != "" {
				status, code := failureState(err)
				if status == Uncertain || canRetryJob(Job{Status: status, ErrorCode: code, RequestSent: true}) {
					t.Fatalf("identity error should be definitive and prevent a paid retry: %s, %s", status, code)
				}
				return
			}
			if doc.Source.ID != noteID || doc.Source.Author != "李维刚" || len(doc.Source.Media) != 2 || doc.Source.Media[0].URL != videoURL || doc.Source.Media[1].URL != coverURL || doc.CoverRef != "remote-0001" {
				t.Fatalf("wrong video document: %#v", doc)
			}
		})
	}
}

func TestXHSGalleryUsesDouyidouImagesInOrder(t *testing.T) {
	const noteID = "6a9206bc000000001e0160eb"
	const text = "完整正文\n第二段仍用公开页内容"
	const display = "https://sns-webpic-qc.xhscdn.com/with-watermark.webp"
	const first = "https://ci.xiaohongshu.com/notes_pre_post/first?imageView2/2/w/0/format/jpg"
	const second = "https://ci.xiaohongshu.com/notes_pre_post/second?imageView2/2/w/0/format/jpg"
	page := xhsInitialStatePage(noteID, "normal", "样本标题", text, []map[string]any{
		xhsImage(display, "", 1080, 1440), xhsImage(display, "", 1080, 1440), xhsImage(display, "", 1080, 1440),
	})
	body := `{"code":0,"data":{"type":"note","id":null,"title":null,"text":"接口文本","cover":null,"video":[],"images":["` + first + `","` + second + `","` + first + `"]}}`
	calls := 0
	provider := NewDouyidouResolver(DouyidouConfig{AppID: "app", AppSecret: "secret", HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if got := r.URL.Query().Get("url"); got != "https://xhslink.cn/m/sample" {
			t.Fatalf("unexpected provider link: %q", got)
		}
		return response(http.StatusOK, body), nil
	})}})
	video := &stubXHSVideoResolver{}
	resolver := VideoDocumentResolver{Resolver: XHSResolver{
		Fetcher: &stubXHSPageFetcher{body: page},
		Video:   video.Resolve,
		Gallery: provider.ResolveXHSGallery,
	}}
	doc, err := resolver.ResolveDocument(context.Background(), "https://xhslink.cn/m/sample")
	if err != nil || video.calls != 0 || calls != 1 {
		t.Fatalf("gallery resolve error=%v, gallery calls=%d, video calls=%d", err, calls, video.calls)
	}
	if doc.Source.ID != noteID || doc.Source.Text != text || doc.Source.Title != "样本标题" || doc.Source.Author != "作者甲" || len(doc.Source.Media) != 3 || doc.CoverRef != "remote-0000" {
		t.Fatalf("gallery lost metadata, media or cover: %#v", doc)
	}
	for index, want := range []string{first, second, first} {
		media := doc.Source.Media[index]
		if media.Kind != "image" || media.URL != want || media.ID != fmt.Sprintf("%s:image:%d", noteID, index) {
			t.Fatalf("gallery image %d: %#v, want %s", index, media, want)
		}
	}
}

func TestXHSGalleryRejectsIncompleteOrMismatchedProviderResult(t *testing.T) {
	const noteID = "6a9206bc000000001e0160eb"
	const url = "https://www.xiaohongshu.com/explore/" + noteID
	const image = `"https://ci.xiaohongshu.com/notes_pre_post/first"`
	page := &stubXHSPageFetcher{body: xhsInitialStatePage(noteID, "normal", "", "测试", []map[string]any{
		xhsImage("https://sns-webpic-qc.xhscdn.com/with-watermark.webp", "", 1080, 1440),
	})}
	if _, err := (XHSResolver{Fetcher: page}).Resolve(context.Background(), url); errorCode(err) != "xhs_gallery_incomplete" {
		t.Fatalf("gallery without provider used webpage media: %v", err)
	}
	for _, tc := range []struct{ name, fields, code string }{
		{"missing images", `"id":null`, "xhs_gallery_incomplete"},
		{"too many images", `"images":[` + image + `,` + image + `]`, "xhs_gallery_incomplete"},
		{"foreign image host", `"images":["https://example.com/image.jpg"]`, "xhs_gallery_incomplete"},
		{"video response", `"type":"video","images":[` + image + `]`, "xhs_gallery_incomplete"},
		{"video alongside images", `"video":["https://sns-video-qc.xhscdn.com/clip.mp4"],"images":[` + image + `]`, "xhs_gallery_incomplete"},
		{"provider ID differs", `"id":"6a9206bc000000001e0160ec","images":[` + image + `]`, "provider_identity_mismatch"},
		{"provider ID malformed", `"id":123,"images":[` + image + `]`, "invalid_native_id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			provider := NewDouyidouResolver(DouyidouConfig{AppID: "app", AppSecret: "secret", HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return response(http.StatusOK, `{"code":0,"data":{`+tc.fields+`}}`), nil
			})}})
			resolver := XHSResolver{Fetcher: page, Gallery: provider.ResolveXHSGallery}
			source, err := resolver.Resolve(context.Background(), url)
			if errorCode(err) != tc.code || len(source.Media) != 0 || calls != 1 {
				t.Fatalf("source=%#v err=%v want=%q calls=%d", source, err, tc.code, calls)
			}
		})
	}
}

func TestParseXiaohongshuGalleryFailsClosedForIncompleteOrOversizedGallery(t *testing.T) {
	const noteID = "6a9206bc000000001e0160eb"
	tests := []struct {
		name string
		page []byte
		code string
	}{
		{
			name: "one invalid image rejects the complete gallery",
			page: xhsInitialStatePage(noteID, "normal", "", "正文", []map[string]any{
				xhsImage("https://sns-webpic-qc.xhscdn.com/one.webp", "https://sns-webpic-qc.xhscdn.com/one-preview.webp", 1080, 1440),
				xhsImage("http://127.0.0.1/private.webp", "", 1080, 1440),
			}),
			code: "xhs_gallery_incomplete",
		},
		{
			name: "unknown note type does not trigger paid video fallback",
			page: xhsInitialStatePage(noteID, "live", "", "正文", nil),
			code: "xhs_unknown_source",
		},
		{
			name: "missing initial state",
			page: []byte(`<html><body>risk page</body></html>`),
			code: "invalid_xhs_response",
		},
		{
			name: "malformed initial state",
			page: []byte(`<html><script>window.__INITIAL_STATE__={;</script></html>`),
			code: "invalid_xhs_response",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseXiaohongshuGallery("https://www.xiaohongshu.com/explore/"+noteID, test.page)
			if errorCode(err) != test.code {
				t.Fatalf("error = %#v", err)
			}
		})
	}

	images := make([]map[string]any, 51)
	for index := range images {
		images[index] = xhsImage(
			fmt.Sprintf("https://sns-webpic-qc.xhscdn.com/%02d.webp", index),
			fmt.Sprintf("https://sns-webpic-qc.xhscdn.com/%02d-preview.webp", index),
			1080,
			1440,
		)
	}
	_, err := ParseXiaohongshuGallery(
		"https://www.xiaohongshu.com/explore/"+noteID,
		xhsInitialStatePage(noteID, "normal", "", "正文", images),
	)
	if errorCode(err) != "article_too_large" {
		t.Fatalf("oversized gallery error = %#v", err)
	}
}

func TestParseXiaohongshuGalleryRequiresMatchingNativeIdentity(t *testing.T) {
	const requested = "6a9206bc000000001e0160eb"
	const returned = "6abf037c000000001a02903d"
	_, err := ParseXiaohongshuGallery(
		"https://www.xiaohongshu.com/explore/"+requested,
		xhsInitialStatePage(returned, "normal", "", "正文", []map[string]any{
			xhsImage("https://sns-webpic-qc.xhscdn.com/one.webp", "https://sns-webpic-qc.xhscdn.com/one-preview.webp", 1080, 1440),
		}),
	)
	if errorCode(err) != "invalid_native_id" {
		t.Fatalf("error = %#v", err)
	}
}

func TestXiaohongshuGalleryResolverPreservesPageErrorsAndCanonicalToken(t *testing.T) {
	const noteID = "6a9206bc000000001e0160eb"
	fetcher := &stubXHSPageFetcher{err: fail("risk_control")}
	video := &stubXHSVideoResolver{}
	resolver := XHSResolver{Fetcher: fetcher, Video: video.Resolve}
	raw := "笔记 https://www.xiaohongshu.com/discovery/item/" + strings.ToUpper(noteID) + "?xsec_token=token%2Bvalue&xsec_source=pc_feed&ignored=1"
	_, err := resolver.Resolve(context.Background(), raw)
	if errorCode(err) != "risk_control" {
		t.Fatalf("error = %#v", err)
	}
	if fetcher.seen != "https://www.xiaohongshu.com/explore/"+noteID+"?xsec_source=pc_feed&xsec_token=token%2Bvalue" {
		t.Fatalf("fetched URL = %q", fetcher.seen)
	}
	if video.calls != 0 {
		t.Fatalf("paid video fallback called after page risk error: %d", video.calls)
	}

	fetcher.err = errors.New("unexpected")
	_, err = resolver.Resolve(context.Background(), raw)
	if !errors.Is(err, fetcher.err) {
		t.Fatalf("non-provider error changed: %#v", err)
	}
	if video.calls != 0 {
		t.Fatalf("paid video fallback called after fetch error: %d", video.calls)
	}
}

func TestXHSGalleryFindsRequestedNoteInPopulatedPageState(t *testing.T) {
	const id = "6a9206bc000000001e0160eb"
	raw := string(xhsInitialStatePage(id, "normal", "正确的图集", "正文", []map[string]any{xhsImage("https://sns-webpic-qc.xhscdn.com/full.webp", "", 900, 1200)}))
	raw = strings.Replace(raw, `window.__INITIAL_STATE__=`, `window.__INITIAL_STATE__ = `, 1)
	raw = strings.Replace(raw, `"noteDetailMap":{`, `"noteDetailMap":{"6a9206bc000000001e0160ec":{"note":{"noteId":"6a9206bc000000001e0160ec","type":"video"}},`, 1)
	source, err := ParseXiaohongshuGallery("https://www.xiaohongshu.com/explore/"+id, []byte(raw))
	if err != nil || source.ID != id || source.Title != "正确的图集" {
		t.Fatalf("source=%#v err=%v", source, err)
	}
	if _, err := ParseXiaohongshuGallery("https://xhslink.com/m/sample", []byte(raw)); err == nil {
		t.Fatal("ambiguous short link selected an unrelated note")
	}
}

func TestMobileXHSPageResolvesOnlyTheDisplayedShareableNote(t *testing.T) {
	const id = "6a9206bc000000001e0160eb"
	const note = `{"noteId":"6a9206bc000000001e0160eb","type":"normal","title":"授权样本","desc":"第一段正文","user":{"nickName":"样本作者"},"shareInfo":{"unShare":false},"imageList":[{"width":1200,"height":900,"infoList":[{"imageScene":"H5_PRV","url":"https://sample.xhscdn.com/preview.webp"},{"imageScene":"H5_DTL","url":"https://sample.xhscdn.com/detail.webp"}]}]}`
	mobile := func(note string, block, errorPage bool) []byte {
		return []byte(fmt.Sprintf(`<script>window.__INITIAL_STATE__={"noteData":{"hasError":%t,"errorNoteData":{"show":%t},"data":{"noteData":%s}}};</script>`, block, errorPage, note))
	}
	source, err := ParseXiaohongshuGallery("https://www.xiaohongshu.com/explore/"+id, mobile(note, false, false))
	if err != nil || source.Text != "第一段正文" || source.Author != "样本作者" || len(source.Media) != 1 || source.Media[0].URL != "https://sample.xhscdn.com/detail.webp" {
		t.Fatalf("source=%#v, err=%v", source, err)
	}
	for _, page := range [][]byte{mobile(note, true, false), mobile(note, false, true), mobile(strings.Replace(note, `"unShare":false`, `"unShare":true`, 1), false, false)} {
		if _, err = ParseXiaohongshuGallery("https://xhslink.com/m/12345", page); errorCode(err) != "source_unavailable" {
			t.Fatalf("blocked page: %v", err)
		}
	}
	page := mobile(strings.Replace(note, `"type":"normal"`, `"type":"video"`, 1), false, false)
	if _, err = ParseXiaohongshuGallery("https://www.xiaohongshu.com/explore/"+id, page); errorCode(err) != "xhs_video_source" {
		t.Fatalf("video: %v", err)
	}
	if _, err = ParseXiaohongshuGallery("https://www.xiaohongshu.com/explore/6a9206bc000000001e0160ec", page); errorCode(err) != "invalid_native_id" {
		t.Fatalf("wrong note: %v", err)
	}
}
