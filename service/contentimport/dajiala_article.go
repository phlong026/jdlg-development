package contentimport

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const dajialaArticleEndpoint = "https://www.dajiala.com/fbmain/monitor/v3/article_detail_video"

type DajialaArticleConfig struct {
	APIKey     string
	VerifyCode string
	HTTPClient *http.Client
}

type DajialaArticleResolver struct {
	key, verifyCode string
	client          *http.Client
}

func NewDajialaArticleResolver(config DajialaArticleConfig) *DajialaArticleResolver {
	return &DajialaArticleResolver{
		key:        strings.TrimSpace(config.APIKey),
		verifyCode: strings.TrimSpace(config.VerifyCode),
		client:     boundedHTTPClient(config.HTTPClient),
	}
}

type dajialaArticleResponse struct {
	Code      *int     `json:"code"`
	URL       string   `json:"url"`
	Title     string   `json:"title"`
	Author    string   `json:"author"`
	Account   string   `json:"nick_name"`
	AccountID string   `json:"user_name"`
	BodyHTML  string   `json:"content_multi_text"`
	VideoURLs []string `json:"video_urls"`
	Pictures  []struct {
		URL string `json:"cdn_url"`
	} `json:"picture_page_info_list"`
	VideoInfo []struct {
		ID string `json:"video_id"`
	} `json:"video_page_infos"`
}

func (resolver *DajialaArticleResolver) ResolveDocument(ctx context.Context, articleURL string) (Document, error) {
	if resolver.key == "" {
		return Document{}, fail("provider_not_configured")
	}
	if !validArticleURL(articleURL) {
		return Document{}, fail("invalid_source_url")
	}
	article, err := resolver.fetch(ctx, articleURL)
	if err != nil {
		return Document{}, err
	}
	if strings.TrimSpace(article.BodyHTML) == "" {
		return Document{}, fail("article_body_missing")
	}
	if !sameDajialaArticle(articleURL, article.URL) {
		return Document{}, fail("provider_identity_mismatch")
	}

	page := `<meta property="og:title" content="` + html.EscapeString(article.Title) + `">` +
		`<meta name="author" content="` + html.EscapeString(article.Author) + `">` +
		`<meta name="account_name" content="` + html.EscapeString(article.Account) + `">` +
		`<meta name="user_name" content="` + html.EscapeString(article.AccountID) + `">` +
		`<div id="js_content">` + article.BodyHTML + `</div>`
	doc, err := parseArticleHTML(articleURL, page, true)
	if err != nil {
		return Document{}, err
	}
	if len(doc.Warnings) > 0 {
		return Document{}, fail("unsupported_embed")
	}

	if err := article.fillMedia(&doc); err != nil {
		return Document{}, err
	}
	for index := range doc.Source.Media {
		media := &doc.Source.Media[index]
		if media.embeddedChannelExportID == "" {
			continue
		}
		objectID, downloadURL, err := resolver.resolveEmbeddedChannel(ctx, media.embeddedChannelExportID)
		if err != nil {
			return Document{}, err
		}
		media.ID = "channels-" + objectID
		media.URL = downloadURL
		media.DownloadPlatform = Channels
		media.embeddedChannelExportID = ""
	}
	return doc, validateDocument(doc)
}

func (article dajialaArticleResponse) fillMedia(doc *Document) error {
	videos := dajialaArticleVideos(article.VideoURLs)
	seenVideos := make(map[string]bool)
	seenImages := make(map[string]bool)
	for index := range doc.Source.Media {
		media := &doc.Source.Media[index]
		if media.Kind == "image" {
			seenImages[dajialaImagePath(media.URL)] = true
			continue
		}
		if media.embeddedChannelExportID != "" {
			continue
		}
		if wxvIDPattern.MatchString(media.ID) {
			seenVideos[media.ID] = true
			media.URL = firstNonEmpty(videos[media.ID].URL, cleanCapturedVideoURL(media.URL, media.ID))
		}
		if media.URL == "" {
			return fail("missing_video")
		}
	}
	// The lists can confirm completeness. Only the HTML can assign positions.
	for id := range videos {
		if !seenVideos[id] {
			return fail("missing_video")
		}
	}
	for _, video := range article.VideoInfo {
		if wxvIDPattern.MatchString(video.ID) && !seenVideos[video.ID] {
			return fail("missing_video")
		}
	}
	for _, image := range article.Pictures {
		if image.URL != "" && !seenImages[dajialaImagePath(image.URL)] {
			return fail("missing_image")
		}
	}
	return nil
}

func dajialaImagePath(raw string) string {
	u, err := url.Parse(cleanArticleImageURL(raw))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return strings.ToLower(u.Hostname()) + u.EscapedPath()
}

func (resolver *DajialaArticleResolver) fetch(ctx context.Context, articleURL string) (dajialaArticleResponse, error) {
	var article dajialaArticleResponse
	query := url.Values{"url": {articleURL}, "key": {resolver.key}, "mode": {"1"}}
	if resolver.verifyCode != "" {
		query.Set("verifycode", resolver.verifyCode)
	}
	if err := resolver.request(ctx, dajialaArticleEndpoint, query, nil, &article); err != nil {
		return article, err
	}
	if article.Code == nil {
		return article, uncertainResult()
	}
	switch *article.Code {
	case 0:
		return article, nil
	case 101:
		return article, fail("source_unavailable")
	default:
		return article, fail("parse_failed")
	}
}

func (resolver *DajialaArticleResolver) request(ctx context.Context, endpoint string, query url.Values, payload any, result any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fail("provider_request")
		}
		body = bytes.NewReader(encoded)
	}
	if len(query) != 0 {
		endpoint += "?" + query.Encode()
	}
	// Only fixed provider TLS endpoints are used. The client disallows redirects,
	// and transport errors must never expose request URLs with credentials.
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return fail("provider_request")
	}
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := resolver.client.Do(request)
	if err != nil {
		return uncertainResult()
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode >= http.StatusInternalServerError:
		return uncertainResult()
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return fail("provider_not_configured")
	case response.StatusCode == http.StatusTooManyRequests:
		return fail("rate_limited")
	case response.StatusCode != http.StatusOK:
		return fail("provider_failed")
	}

	const maxResponse = 2 * maxArticleHTMLBytes
	bodyBytes, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(bodyBytes) > maxResponse || json.Unmarshal(bodyBytes, result) != nil {
		return uncertainResult()
	}
	return nil
}

func sameDajialaArticle(requested, returned string) bool {
	link, err := ParseSourceLink(html.UnescapeString(returned))
	if err != nil || link.Platform != WechatArticle {
		return false
	}
	want, _ := url.Parse(requested)
	got, _ := url.Parse(link.URL)
	if want.Path != "/s" && got.Path != "/s" {
		return want.Path == got.Path
	}
	// For short-to-long canonicalization the response is associated with the
	// request by the provider. Compare identity fields when both URLs have them.
	wantQuery, gotQuery := want.Query(), got.Query()
	for _, field := range []string{"__biz", "mid", "idx", "sn"} {
		if (want.Path == "/s" && wantQuery.Get(field) == "") || (got.Path == "/s" && gotQuery.Get(field) == "") {
			return false
		}
		if want.Path == "/s" && got.Path == "/s" && wantQuery.Get(field) != gotQuery.Get(field) {
			return false
		}
	}
	return true
}

func dajialaArticleVideos(urls []string) map[string]CaptureVideo {
	videos := make(map[string]CaptureVideo, len(urls))
	for _, raw := range urls {
		id := videoIDFromURL(raw)
		if !wxvIDPattern.MatchString(id) {
			continue
		}
		cleaned := cleanCapturedVideoURL(raw, id)
		if cleaned == "" {
			continue
		}
		parsed, _ := url.Parse(cleaned)
		format, _ := strconv.Atoi(parsed.Query().Get("format_id"))
		if current, exists := videos[id]; !exists || format > current.FormatID {
			videos[id] = CaptureVideo{ID: id, URL: cleaned, FormatID: format}
		}
	}
	return videos
}
