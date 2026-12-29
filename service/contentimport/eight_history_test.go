package contentimport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// The historical 16-image case now uses the gallery provider. It still must
// keep all sixteen slots, including repeated URLs, without calling video.
func TestEightGallerySixteenSlotsAndIncompleteRetry(t *testing.T) {
	const id = "6a9206bc000000001e0160eb"
	const link = "https://www.xiaohongshu.com/explore/" + id
	const text = "公开页正文\n#A1 图集"
	var pageImages []map[string]any
	var urls []string
	for i := range 16 {
		pageImages = append(pageImages, xhsImage(fmt.Sprintf("https://sns-webpic-qc.xhscdn.com/view-%d.webp", i), "", 1080, 1440))
		urls = append(urls, fmt.Sprintf("https://ci.xiaohongshu.com/notes_pre_post/photo-%d", i%15))
	}
	page := &stubXHSPageFetcher{body: xhsInitialStatePage(id, "normal", "图集", text, pageImages)}
	video := &stubXHSVideoResolver{}
	calls := 0
	provider := NewDouyidouResolver(DouyidouConfig{AppID: "fixture", AppSecret: "fixture", HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Query().Get("url") != link {
			t.Fatal("wrong note")
		}
		images := urls
		if calls == 1 {
			images = images[:15]
		}
		payload, err := json.Marshal(map[string]any{"code": 0, "data": map[string]any{"id": id, "type": "note", "images": images, "text": "接口回退"}})
		if err != nil {
			t.Fatal(err)
		}
		return response(http.StatusOK, string(payload)), nil
	})}})
	r := VideoDocumentResolver{Resolver: XHSResolver{Fetcher: page, Video: video.Resolve, Gallery: provider.ResolveXHSGallery}}
	if _, err := r.ResolveDocument(t.Context(), link); errorCode(err) != "xhs_gallery_incomplete" || calls != 1 || video.calls != 0 {
		t.Fatalf("partial response: %v, gallery=%d video=%d", err, calls, video.calls)
	}
	doc, err := r.ResolveDocument(context.Background(), link)
	if err != nil || calls != 2 || video.calls != 0 || doc.Source.ID != id || doc.Source.Text != text || doc.Source.Title != "图集" || len(doc.Source.Media) != 16 || doc.CoverRef != "remote-0000" {
		t.Fatalf("gallery retry: %v, gallery=%d video=%d", err, calls, video.calls)
	}
	for i, m := range doc.Source.Media {
		if m.ID != fmt.Sprintf("%s:image:%d", id, i) || m.Kind != "image" || m.URL != urls[i] {
			t.Fatalf("lost gallery slot %d", i)
		}
	}
}
