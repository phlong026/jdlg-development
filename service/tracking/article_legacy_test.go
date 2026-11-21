package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestLegacyArticleShowsBackgroundsInlineWithoutMovingVideo(t *testing.T) {
	layout := `<section style="background-position:center"><img data-media-id="image-main"><section data-background-media-id="background-one" style="color:#123;background-position:30% 40%;background-size:cover;background-repeat:no-repeat"><p style="display:flex;justify-content:center">叠字</p><jd-video data-media-id="video-main"></jd-video><div data-background-media-id="background-two">片尾</div></section></section>`
	doc := ArticleDocument{Schema: 1, LayoutHTML: layout, Blocks: []ArticleBlock{{Kind: "paragraph", Text: "正文"}}}
	body, _ := json.Marshal(doc)
	content := Content{
		Body: string(body), BodyFormat: "article_v2",
		Media: []Asset{{ID: "image-main", Kind: "image"}, {ID: "background-one", Kind: "image"}, {ID: "video-main", Kind: "video"}, {ID: "background-two", Kind: "image"}},
	}
	legacy, err := ArticleForLegacyClient(content)
	if err != nil {
		t.Fatal(err)
	}
	const want = `<section><img data-media-id="image-main" style="max-width:100%"><section style="color:#123"><img data-media-id="background-one" style="max-width:100%"><p style="display:flex">叠字</p><jd-video data-media-id="video-main"></jd-video><div><img data-media-id="background-two" style="max-width:100%">片尾</div></section></section>`
	if err := json.Unmarshal([]byte(legacy.Body), &doc); err != nil || doc.LayoutHTML != want {
		t.Fatalf("legacy layout = %q, error = %v", doc.LayoutHTML, err)
	}
	if content.Body != string(body) || !reflect.DeepEqual(legacy.Media, content.Media) {
		t.Fatal("projection changed canonical content or its authorized media")
	}
	again, err := ArticleForLegacyClient(legacy)
	if err != nil || again.Body != legacy.Body {
		t.Fatalf("projection was not stable: %v", err)
	}
	for _, bodyFormat := range []string{"plain", "article_v2"} {
		original := Content{Body: `{"schema":1,"blocks":[{"kind":"paragraph","text":"普通正文"}]}`, BodyFormat: bodyFormat}
		got, err := ArticleForLegacyClient(original)
		if err != nil || got.Body != original.Body {
			t.Fatalf("regular content changed: %v", err)
		}
	}
}

func TestLegacyArticleAllowsFlexLayoutWithoutBackground(t *testing.T) {
	body, _ := json.Marshal(ArticleDocument{Schema: 1, LayoutHTML: `<p style="display:flex;justify-content:center">正文</p>`, Blocks: []ArticleBlock{{Kind: "paragraph", Text: "正文"}}})
	out, err := ArticleForLegacyClient(Content{Body: string(body), BodyFormat: "article_v2"})
	if err != nil || strings.Contains(out.Body, "justify-content:") || !strings.Contains(out.Body, "display:flex") {
		t.Fatalf("flex-only article was not adjusted for the old renderer: %v", err)
	}
}

func TestLegacyArticleSaveRetainsStoredLayout(t *testing.T) {
	s, scope := fixture(t)
	ctx := context.Background()
	addAsset := func(id, kind, mime string) {
		t.Helper()
		asset := Asset{ID: id, Kind: kind, URL: "/api/v1/miniprogram/tracking/media/" + id, Width: 800, Height: 600, MIME: mime}
		if err := s.AddMedia(ctx, scope, asset, "owner-a"); err != nil {
			t.Fatal(err)
		}
	}
	addAsset("background-one", "image", "image/jpeg")
	addAsset("video-main", "video", "video/mp4")
	const layout = `<section data-background-media-id="background-one" style="background-position:30% 40%"><p>叠字</p></section><jd-video data-media-id="video-main"></jd-video>`
	doc := ArticleDocument{Schema: 1, LayoutHTML: layout, Blocks: []ArticleBlock{{Kind: "paragraph", Text: "正文"}}}
	canonical, _ := json.Marshal(doc)
	input := Draft{
		Title: "原始标题", Body: string(canonical), BodyFormat: "article_v2", Rights: "own", Owner: "owner-a",
		MediaIDs: []string{"background-one", "video-main"},
	}
	saved, err := s.SaveContent(ctx, scope, "", input)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := ArticleForLegacyClient(saved)
	if err != nil {
		t.Fatal(err)
	}
	input.Revision, input.Body, input.Title, input.LegacyArticleLayout = saved.Revision, legacy.Body, "旧版改标题", true
	updated, err := s.SaveContent(ctx, scope, saved.ID, input)
	if err != nil || updated.Body != saved.Body || updated.Title != input.Title || len(updated.Media) != 2 || updated.Revision != saved.Revision+1 {
		t.Fatalf("legacy save lost original layout or update: %v", err)
	}
	assertConflict := func(in Draft, message string) {
		t.Helper()
		_, err := s.SaveContent(ctx, scope, saved.ID, in)
		var status *Error
		if !errors.As(err, &status) || status.Status != 409 || !strings.Contains(status.Message, message) {
			t.Fatalf("wanted conflict %q, got %v", message, err)
		}
	}
	assertConflict(input, "素材已更新")
	input.Revision = updated.Revision
	untouched := input
	input.Body = strings.Replace(input.Body, "叠字", "误删正文", 1)
	assertConflict(input, "原排版")

	// A client can submit the current canonical article as before.
	input.Body, input.LegacyArticleLayout = updated.Body, false
	input.Title = "新版改标题"
	modern, err := s.SaveContent(ctx, scope, saved.ID, input)
	if err != nil || modern.Body != saved.Body || modern.Title != input.Title {
		t.Fatalf("modern save changed unexpectedly: %v", err)
	}

	// Returning the compatibility copy is lossless even with the capability header.
	untouched.Revision, untouched.LegacyArticleLayout = modern.Revision, false
	replayed, err := s.SaveContent(ctx, scope, saved.ID, untouched)
	if err != nil || replayed.Body != saved.Body {
		t.Fatalf("resubmitted compatibility body replaced canonical layout: %v", err)
	}
}
