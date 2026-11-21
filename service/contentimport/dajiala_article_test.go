package contentimport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestDajialaArticlePreservesBodyImageOrderAndVideoPosition(t *testing.T) {
	const articleURL = "https://mp.weixin.qq.com/s/public-fixture"
	const twoImages = `<img data-src="https://mmbiz.qpic.cn/a/first.jpg"><p>中间段落</p><img data-src="https://mmbiz.qpic.cn/a/second.jpg#imgIndex=2">`
	const firstPlayer = `<iframe data-mpvid="wxv_12345678"></iframe>`
	const secondPlayer = `<iframe data-mpvid="wxv_87654321"></iframe>`
	const firstVideo = "https://mpvideo.qpic.cn/first.mp4?vid=wxv_12345678&format_id=10002"
	const secondVideo = "https://mpvideo.qpic.cn/second.mp4?vid=wxv_87654321&format_id=10002"
	tests := []struct {
		name    string
		layout  string
		videos  []string
		channel bool
		want    []string
		code    string
	}{
		{name: "plain illustrated article", layout: twoImages, want: []string{"https://mmbiz.qpic.cn/a/first.jpg", "https://mmbiz.qpic.cn/a/second.jpg"}},
		{name: "single video", layout: firstPlayer + twoImages, videos: []string{firstVideo}, want: []string{firstVideo, "https://mmbiz.qpic.cn/a/first.jpg", "https://mmbiz.qpic.cn/a/second.jpg"}},
		{name: "multiple videos listed out of order", layout: firstPlayer + twoImages + secondPlayer, videos: []string{secondVideo, firstVideo}, want: []string{firstVideo, "https://mmbiz.qpic.cn/a/first.jpg", "https://mmbiz.qpic.cn/a/second.jpg", secondVideo}},
		{name: "video list without corresponding body node", layout: twoImages, videos: []string{firstVideo}, code: "missing_video"},
		{name: "wrong video identity", layout: firstPlayer + twoImages, videos: []string{secondVideo}, code: "missing_video"},
		{name: "untrusted video host", layout: firstPlayer, videos: []string{"https://example.org/first.mp4?vid=wxv_12345678"}, code: "missing_video"},
		{name: "embedded channels with unsecured supplier link", layout: twoImages + `<mp-common-videosnap data-id="export/test" data-url="https://mmbiz.qpic.cn/a/cover.jpg"></mp-common-videosnap>`, channel: true, code: "unsupported_video"},
		{name: "unrelated channels metadata without a body embed", layout: firstPlayer + twoImages, videos: []string{firstVideo}, channel: true, want: []string{firstVideo, "https://mmbiz.qpic.cn/a/first.jpg", "https://mmbiz.qpic.cn/a/second.jpg"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			upstream := map[string]any{
				"code": 0, "title": `甲 "乙" <丙>`, "author": "作者", "nick_name": "公众号", "user_name": "gh_fixture",
				"url": articleURL, "content_multi_text": `<section style="text-align:center"><p>开头</p>` + test.layout + `<p>结尾</p></section>`, "video_urls": test.videos,
			}
			if test.channel {
				upstream["sph_urls"] = []map[string]string{{"sph_dwonload_url": "http://192.0.2.1:32123/download?object_id=1&key=do-not-fetch"}}
			}
			body, err := json.Marshal(upstream)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			resolver := NewDajialaArticleResolver(DajialaArticleConfig{APIKey: "demo", VerifyCode: "pin", HTTPClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					calls++
					query := req.URL.Query()
					if req.Method != http.MethodPost || req.URL.Scheme != "https" || req.URL.Host != "www.dajiala.com" || req.URL.Path != "/fbmain/monitor/v3/article_detail_video" ||
						query.Get("url") != articleURL || query.Get("key") != "demo" || query.Get("verifycode") != "pin" || query.Get("mode") != "1" {
						t.Fatal("unexpected article API request")
					}
					return response(http.StatusOK, string(body)), nil
				}),
			}})
			doc, err := resolver.ResolveDocument(context.Background(), articleURL)
			if calls != 1 || resolveErrorCode(err) != test.code {
				t.Fatalf("calls=%d, error=%v, want %q", calls, err, test.code)
			}
			if test.code != "" {
				return
			}
			if err := validateDocument(doc); err != nil {
				t.Fatal(err)
			}
			if doc.Source.Title != `甲 "乙" <丙>` || doc.SourceAccountName != "公众号" || doc.SourceAccountID != "gh_fixture" || doc.Source.Author != "作者" || len(doc.Source.Media) != len(test.want) {
				t.Fatalf("wrong article metadata or media: %#v", doc)
			}
			lastPosition := -1
			for i, want := range test.want {
				position := strings.Index(doc.Body.LayoutHTML, remoteMediaID(i))
				if doc.Source.Media[i].URL != want || position <= lastPosition {
					t.Fatalf("media %d or HTML position out of order: %+v", i, doc.Source.Media)
				}
				lastPosition = position
			}
			if !strings.Contains(doc.Body.LayoutHTML, "text-align:center") || !strings.Contains(doc.Body.LayoutHTML, "中间段落") || !strings.Contains(doc.Body.LayoutHTML, "结尾") {
				t.Fatal("layout or article body was lost")
			}
		})
	}
}

func TestDajialaArticleDoesNotPromoteUncertainOrSummaryResponses(t *testing.T) {
	const articleURL = "https://mp.weixin.qq.com/s/public-fixture"
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "missing success code", status: 200, body: `{"title":"demo","content_multi_text":"<p>正文</p>"}`, want: "submission_uncertain"},
		{name: "missing rich text", status: 200, body: `{"code":0,"title":"demo","content":"只有纯文字"}`, want: "article_body_missing"},
		{name: "summary repeated as rich text", status: 200, body: `{"code":0,"url":"https://mp.weixin.qq.com/s/public-fixture","title":"demo","content_multi_text":"<div id=\"js_common_share_desc\"><p>这一句是分享摘要</p></div>"}`, want: "article_body_missing"},
		{name: "image list without corresponding body node", status: 200, body: `{"code":0,"url":"https://mp.weixin.qq.com/s/public-fixture","title":"demo","content_multi_text":"<p>正文</p>","picture_page_info_list":[{"cdn_url":"https://mmbiz.qpic.cn/a/omitted.jpg"}]}`, want: "missing_image"},
		{name: "wrong returned article", status: 200, body: `{"code":0,"url":"https://mp.weixin.qq.com/s/different","title":"demo","content_multi_text":"<p>正文</p>"}`, want: "provider_identity_mismatch"},
		{name: "removed source", status: 200, body: `{"code":101}`, want: "source_unavailable"},
		{name: "provider error", status: 502, body: `{}`, want: "submission_uncertain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			resolver := NewDajialaArticleResolver(DajialaArticleConfig{APIKey: "demo", HTTPClient: &http.Client{
				Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					calls++
					return response(tt.status, tt.body), nil
				}),
			}})
			_, err := resolver.ResolveDocument(context.Background(), articleURL)
			got := resolveErrorCode(err)
			if calls != 1 || got != tt.want {
				t.Fatalf("calls=%d err=%v want=%q", calls, err, tt.want)
			}
			var resolved *ResolveError
			if !errors.As(err, &resolved) || resolved.Uncertain != (tt.want == "submission_uncertain") {
				t.Fatalf("wrong classification: %#v", err)
			}
		})
	}
}
