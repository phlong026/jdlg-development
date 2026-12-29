package contentimport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// The public page still supplies the note ID, text and image count. Only the
// verified gallery provider may supply the files, including the sixteenth one.
func TestP2HistorySixteenImageGallery(t *testing.T) {
	const noteID = "6a9206bc000000001e0160eb"
	const share = "https://xhslink.cn/m/sample"
	var images []map[string]any
	var urls []string
	for i := 0; i < 16; i++ {
		images = append(images, xhsImage(fmt.Sprintf("https://sns-webpic-qc.xhscdn.com/%d.webp", i), "", 1080, 1440))
		urls = append(urls, fmt.Sprintf("https://ci.xiaohongshu.com/notes_pre_post/%d", i))
	}
	page := xhsInitialStatePage(noteID, "normal", "十六图", "完整正文", images)
	for _, size := range []int{16, 15, 17} {
		t.Run(fmt.Sprintf("provider-%d", size), func(t *testing.T) {
			list, err := json.Marshal(append(urls, urls[0])[:size])
			if err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"code":0,"data":{"type":"note","id":%q,"video":[],"images":%s}}`, noteID, list)
			calls := 0
			provider := NewDouyidouResolver(DouyidouConfig{
				AppID: "fixture", AppSecret: "fixture",
				HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.URL.Query().Get("url") != share {
						t.Fatal("provider received a different share link")
					}
					return response(http.StatusOK, body), nil
				})},
			})
			video := &stubXHSVideoResolver{}
			resolver := VideoDocumentResolver{Resolver: XHSResolver{
				Fetcher: &stubXHSPageFetcher{body: page}, Video: video.Resolve, Gallery: provider.ResolveXHSGallery,
			}}
			doc, err := resolver.ResolveDocument(context.Background(), share)
			if video.calls != 0 || calls != 1 {
				t.Fatalf("gallery calls=%d video calls=%d", calls, video.calls)
			}
			if size != len(images) {
				if errorCode(err) != "xhs_gallery_incomplete" || len(doc.Source.Media) != 0 {
					t.Fatalf("mismatched gallery returned %d images, error=%v", len(doc.Source.Media), err)
				}
				return
			}
			if err != nil || doc.Source.ID != noteID || doc.Source.Text != "完整正文" || doc.CoverRef != "remote-0000" || len(doc.Source.Media) != len(urls) {
				t.Fatalf("incorrect gallery: images=%d cover=%q error=%v", len(doc.Source.Media), doc.CoverRef, err)
			}
			for i, media := range doc.Source.Media {
				if media.Kind != "image" || media.URL != urls[i] || media.ID != fmt.Sprintf("%s:image:%d", noteID, i) {
					t.Fatalf("gallery item %d lost order or identity: %#v", i, media)
				}
			}
		})
	}
}
