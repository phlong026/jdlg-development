package contentimport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type importRoundTripFunc func(*http.Request) (*http.Response, error)

func (f importRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWorkbenchImageImportUsesProjectCDN(t *testing.T) {
	const origin = "https://jiadilingguangcos-1393500756.cos.ap-chongqing.myqcloud.com"
	const cdn = "https://static.jiadilingguang.com"
	const path = "/templates/one%2Ftwo%20three.jpg"
	const redirect = cdn + "/redirect.jpg"
	const signed = path + "?q-header-list=host&q-signature=example"
	for _, tc := range []struct {
		name     string
		platform Platform
		source   string
		want     string
	}{
		{"legacy template", "square_template", origin + path, cdn + path},
		{"redirect to legacy template", "square_template", redirect, cdn + path},
		{"current template", "square_template", cdn + path, cdn + path},
		{"generated image", "ai_generation", cdn + path, cdn + path},
		{"legacy generated image", "ai_generation", origin + path, cdn + path},
		{"signed source keeps its host", "square_template", origin + signed, origin + signed},
		{"empty query keeps its host", "square_template", origin + path + "?", origin + path + "?"},
		{"existing AI provider", "ai_generation", "https://images.byteimg.com" + path, "https://images.byteimg.com" + path},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewHTTPFetcher()
			f.client.Transport = importRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == redirect {
					return &http.Response{StatusCode: 302, Header: http.Header{"Location": {origin + path}}, Body: http.NoBody}, nil
				}
				if req.Host != "" && req.Host != req.URL.Host {
					t.Fatalf("unexpected Host %q for %s", req.Host, req.URL)
				}
				if got := req.URL.String(); got != tc.want {
					t.Fatalf("requested %s, want %s", got, tc.want)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/jpeg"}}, Body: io.NopCloser(strings.NewReader("jpeg")), ContentLength: 4}, nil
			})
			body, mime, err := f.FetchMedia(context.Background(), tc.platform, tc.source, 10<<20)
			if err != nil || mime != "image/jpeg" || string(body) != "jpeg" {
				t.Fatalf("fetch: mime=%s bytes=%d error=%v", mime, len(body), err)
			}
		})
	}
}

func TestWorkbenchImageImportKeepsHostChecks(t *testing.T) {
	f := NewHTTPFetcher()
	requests := 0
	f.client.Transport = importRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.Host != "static.jiadilingguang.com" {
			t.Fatalf("unexpected host %q", req.URL.Host)
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://other.jiadilingguang.com/image.jpg"}}, Body: http.NoBody}, nil
	})
	for _, platform := range []Platform{"square_template", "ai_generation"} {
		for _, host := range []string{"other.jiadilingguang.com", "sub.static.jiadilingguang.com", "static.jiadilingguang.com.invalid", "user@static.jiadilingguang.com", "static.jiadilingguang.com:8443"} {
			if _, _, err := f.FetchMedia(context.Background(), platform, "https://"+host+"/image.jpg", 100); errorCode(err) != "media_host_not_allowed" {
				t.Fatalf("unexpected result for %s on %q: %v", platform, host, err)
			}
		}
		if _, _, err := f.FetchMedia(context.Background(), platform, "https://static.jiadilingguang.com/image.jpg", 100); err == nil {
			t.Fatalf("%s followed a redirect to an unexpected host", platform)
		}
	}
	if _, _, err := f.FetchMedia(context.Background(), Douyin, "https://static.jiadilingguang.com/image.jpg", 100); errorCode(err) != "media_host_not_allowed" {
		t.Fatalf("unrelated platform accepted project CDN: %v", err)
	}
	if _, _, err := f.FetchMedia(context.Background(), "square_template", "https://other.myqcloud.com/image.jpg", 100); errorCode(err) != "media_host_not_allowed" {
		t.Fatalf("template accepted another bucket: %v", err)
	}
	if requests != 2 {
		t.Fatalf("expected one initial request per platform, got %d", requests)
	}
}

func TestImportFetcherRejectsDangerousHostsAndNeverSendsCredentials(t *testing.T) {
	f := NewHTTPFetcher()
	calls := 0
	f.client.Transport = importRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Fatal("credential leak")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"video/mp4"}}, Body: io.NopCloser(strings.NewReader("mp4")), ContentLength: 3}, nil
	})
	for _, u := range []string{"https://127.0.0.1/video.mp4", "https://mpvideo.qpic.cn.evil.example/video.mp4", "file:///etc/passwd", "https://user:pass@mpvideo.qpic.cn/v.mp4", "https://mpvideo.qpic.cn:8443/v.mp4"} {
		if _, _, err := f.FetchMedia(context.Background(), WechatArticle, u, 100); err == nil {
			t.Fatal("unsafe fetch", u)
		}
	}
	if calls != 0 {
		t.Fatal(calls)
	}
	if _, _, err := f.FetchMedia(context.Background(), WechatArticle, "https://mpvideo.qpic.cn/v.mp4", 100); err != nil {
		t.Fatal(err)
	}
}
func TestImportFetcherBoundsBodiesAndRejectsPartialMedia(t *testing.T) {
	f := NewHTTPFetcher()
	f.client.Transport = importRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": []string{"bytes 0-2/200"}}, Body: io.NopCloser(strings.NewReader("abc")), ContentLength: 3}, nil
	})
	if _, _, err := f.FetchMedia(context.Background(), WechatArticle, "https://mpvideo.qpic.cn/v.mp4", 10); err == nil {
		t.Fatal("partial media accepted")
	}
	f.client.Transport = importRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("0123456789abcd")), ContentLength: -1}, nil
	})
	if _, _, err := f.FetchMedia(context.Background(), WechatArticle, "https://mpvideo.qpic.cn/v.mp4", 10); err == nil {
		t.Fatal("unbounded body")
	}
}

func TestImportFetcherStreamsMediaToTemporaryFile(t *testing.T) {
	f := NewHTTPFetcher()
	payload := strings.Repeat("0123456789abcdef", 4096)
	f.client.Transport = importRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"video/mp4"}}, Body: io.NopCloser(strings.NewReader(payload)), ContentLength: int64(len(payload))}, nil
	})
	media, err := f.FetchMediaFile(context.Background(), Channels, "https://mpvideo.qpic.cn/v.mp4", int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	defer media.Remove()
	info, err := os.Stat(media.Path)
	if err != nil || info.Size() != int64(len(payload)) || media.Size != int64(len(payload)) || media.SHA256 == "" || media.MIME != "video/mp4" {
		t.Fatalf("media=%+v info=%v err=%v", media, info, err)
	}

	f.client.Transport = importRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(payload + "x")), ContentLength: -1}, nil
	})
	if _, err = f.FetchMediaFile(context.Background(), Channels, "https://mpvideo.qpic.cn/v.mp4", int64(len(payload))); errorCode(err) != "media_too_large" {
		t.Fatalf("oversize err=%v", err)
	}
}
func TestSourceLinkIncludesWechatArticleAndRejectsProfile(t *testing.T) {
	link, err := ParseSourceLink("文章 https://mp.weixin.qq.com/s/article-slug?scene=1 。")
	if err != nil || link.Platform != WechatArticle {
		t.Fatal(link, err)
	}
	if _, err = ParseSourceLink("https://mp.weixin.qq.com/mp/profile"); err == nil {
		t.Fatal("non-article accepted")
	}
	xhs, err := ParseSourceLink("https://www.xiaohongshu.com/discovery/item/6A9206BC000000001E0160EB?xsec_token=token%2Bvalue&xsec_source=pc_feed&ignored=1")
	if err != nil {
		t.Fatal(err)
	}
	if xhs.URL != "https://www.xiaohongshu.com/explore/6a9206bc000000001e0160eb?xsec_source=pc_feed&xsec_token=token%2Bvalue" {
		t.Fatalf("XHS source URL = %q", xhs.URL)
	}
}
func TestExpiredMediaLinkIsNotAdvertisedAsTransientDownloadFailure(t *testing.T) {
	f := NewHTTPFetcher()
	f.client.Transport = importRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("expired"))}, nil
	})
	if _, _, err := f.FetchMedia(context.Background(), Douyin, "https://test.douyinvod.com/file.mp4", 100); errorCode(err) != "media_source_expired" {
		t.Fatal(err)
	}
}
func TestArticleFetchTransientErrorHasFreeRetryCode(t *testing.T) {
	f := NewHTTPFetcher()
	f.client.Transport = importRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("unavailable"))}, nil
	})
	if _, err := f.FetchArticle(context.Background(), "https://mp.weixin.qq.com/s/test"); errorCode(err) != "article_fetch_failed" {
		t.Fatal(err)
	}
}

func TestXHSPageFetchPreservesTokenAndSendsNoCredentials(t *testing.T) {
	f := NewHTTPFetcher()
	var seen *http.Request
	f.client.Transport = importRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		seen = request.Clone(request.Context())
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body:          io.NopCloser(strings.NewReader("<html>public note</html>")),
			ContentLength: 24,
		}, nil
	})
	body, err := f.FetchXHSPage(context.Background(), "https://www.xiaohongshu.com/discovery/item/6A9206BC000000001E0160EB?xsec_token=token%2Bvalue&xsec_source=pc_feed&ignored=1")
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "<html>public note</html>" {
		t.Fatalf("body = %q", body)
	}
	if seen == nil || seen.URL.String() != "https://www.xiaohongshu.com/explore/6a9206bc000000001e0160eb?xsec_source=pc_feed&xsec_token=token%2Bvalue" {
		t.Fatalf("request = %#v", seen)
	}
	if seen.Header.Get("Cookie") != "" || seen.Header.Get("Authorization") != "" {
		t.Fatal("credentials were sent to public page")
	}
	if !strings.Contains(seen.Header.Get("User-Agent"), "Mozilla/5.0") {
		t.Fatalf("user agent = %q", seen.Header.Get("User-Agent"))
	}

	seen = nil
	if _, err := f.FetchXHSPage(context.Background(), "https://xhslink.com/m/1gJ5tOG"); err != nil {
		t.Fatal(err)
	}
	if seen == nil || seen.URL.String() != "https://xhslink.com/m/1gJ5tOG" {
		t.Fatalf("short-link request = %#v", seen)
	}
}

func TestXHSPageFetchRejectsUnknownPathsAndRedirectHosts(t *testing.T) {
	f := NewHTTPFetcher()
	calls := 0
	f.client.Transport = importRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("network should not run")
	})
	for _, raw := range []string{
		"https://www.xiaohongshu.com/user/profile/6a9206bc000000001e0160eb",
		"https://www.xiaohongshu.com/explore/not-a-native-id",
		"https://www.xiaohongshu.com:8443/explore/6a9206bc000000001e0160eb",
		"https://user:pass@www.xiaohongshu.com/explore/6a9206bc000000001e0160eb",
	} {
		if _, err := f.FetchXHSPage(context.Background(), raw); err == nil {
			t.Fatalf("unsafe XHS page accepted: %s", raw)
		}
	}
	if calls != 0 {
		t.Fatalf("network calls = %d", calls)
	}

	f.client.Transport = importRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"https://evil.example/steal"}},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	_, err := f.FetchXHSPage(context.Background(), "https://www.xiaohongshu.com/explore/6a9206bc000000001e0160eb")
	if errorCode(err) != "xhs_page_fetch_failed" {
		t.Fatalf("redirect error = %#v", err)
	}
}

func TestXHSMobileCNShareLink(t *testing.T) {
	const short = "https://xhslink.cn/o/Example123"
	const note = "https://www.xiaohongshu.com/discovery/item/0123456789abcdef01234567"
	const body = "<html>public note</html>"
	for _, copy := range []string{"建筑笔记 " + short + " 进入【小红书】发现更多内容~", "分享笔记 xhslink.cn/o/Example123。"} {
		link, err := ParseSourceLink(copy)
		if err != nil || link.Platform != Xiaohongshu || link.URL != short {
			t.Fatalf("share copy: link=%+v err=%v", link, err)
		}
	}
	if stored, platform, err := normalizeImportURL(short); err != nil || platform != Xiaohongshu || stored != short {
		t.Fatalf("stored link=%q platform=%q err=%v", stored, platform, err)
	}
	f := NewHTTPFetcher()
	f.client.Transport = importRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case short:
			return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": []string{note}}, Body: http.NoBody}, nil
		case note:
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}, nil
		default:
			t.Fatalf("unexpected request host/path: %s%s", req.URL.Host, req.URL.Path)
			return nil, errors.New("unexpected request")
		}
	})
	if got, err := f.FetchXHSPage(context.Background(), short); err != nil || string(got) != body {
		t.Fatalf("fetch mobile short link: body=%q err=%v", got, err)
	}
}

func TestXHSPageFetchReportsSourceErrorRedirect(t *testing.T) {
	f := NewHTTPFetcher()
	f.client.Transport = importRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasPrefix(req.URL.Path, "/404/") {
			t.Fatal("should stop when redirected to the source error page")
		}
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": []string{"/404/sec_example?originalUrl=example"}}, Body: http.NoBody}, nil
	})
	_, err := f.FetchXHSPage(context.Background(), "https://www.xiaohongshu.com/discovery/item/0123456789abcdef01234567")
	if errorCode(err) != "source_unavailable" {
		t.Fatalf("error page redirect: %v", err)
	}
}

func TestCopiedArticleWithWechatAnchor(t *testing.T) {
	const article = "https://mp.weixin.qq.com/s/share-id?mid=123"
	for _, anchor := range []string{"#wechat_redirect", "#rd"} {
		link, err := ParseSourceLink("原文 " + article + "&scene=1" + anchor)
		if err != nil || link.Platform != WechatArticle || link.URL != article {
			t.Fatalf("copy: got %#v, %v", link, err)
		}
	}
}
