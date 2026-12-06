package contentimport

import (
	"context"
	"crypto/md5" // #nosec G501 -- required by the provider's signing protocol.
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	douyidouEndpoint         = "https://gateway.diadi.cn/api/parse"
	providerRequestTimeout   = 25 * time.Second
	maxProviderResponseBytes = 2 << 20
	maxDouyinTags            = 10
	maxDouyinTagRunes        = 32
)

type DouyidouConfig struct {
	AppID      string
	AppSecret  string
	HTTPClient *http.Client
}

type DouyidouResolver struct {
	appID     string
	appSecret string
	client    *http.Client
}

func NewDouyidouResolver(config DouyidouConfig) *DouyidouResolver {
	return &DouyidouResolver{
		appID:     strings.TrimSpace(config.AppID),
		appSecret: strings.TrimSpace(config.AppSecret),
		client:    boundedHTTPClient(config.HTTPClient),
	}
}

func (resolver *DouyidouResolver) Resolve(ctx context.Context, raw string) (Source, error) {
	if resolver.appID == "" || resolver.appSecret == "" {
		return Source{}, fail("provider_not_configured")
	}
	link, err := ParseLink(raw)
	if err != nil {
		return Source{}, err
	}
	if link.Platform != Douyin && link.Platform != Xiaohongshu && link.Platform != Kuaishou {
		return Source{}, fail("unsupported_platform")
	}

	query, signature := douyidouSignature(resolver.appID, resolver.appSecret, link.URL)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, douyidouEndpoint+"?"+query, nil)
	if err != nil {
		return Source{}, fail("provider_request")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Sign", signature)

	response, err := resolver.client.Do(request)
	if err != nil {
		// The paid request may already have reached the provider. A transport
		// cancellation cannot prove that it did not consume quota or finish.
		return Source{}, uncertainResult()
	}
	defer response.Body.Close()
	if response.StatusCode >= http.StatusInternalServerError {
		return Source{}, uncertainResult()
	}
	if response.StatusCode != http.StatusOK {
		return Source{}, fail("provider_failed")
	}

	body, err := readLimitedBody(response.Body)
	if err != nil {
		return Source{}, uncertainResult()
	}
	payload, err := decodeDouyidou(body)
	if err != nil {
		if code := resolveErrorCode(err); code == "parse_failed" || code == "source_unavailable" {
			return Source{}, err
		}
		return Source{}, uncertainResult()
	}
	source, err := douyidouSource(link, payload)
	if err != nil {
		return Source{}, uncertainResult()
	}
	return source, nil
}

func resolveErrorCode(err error) string {
	var resolved *ResolveError
	if errors.As(err, &resolved) {
		return resolved.Code
	}
	return ""
}

func douyidouSignature(appID, appSecret, sourceURL string) (string, string) {
	values := url.Values{"app_id": []string{appID}, "url": []string{sourceURL}}
	query := values.Encode()
	digest := md5.Sum([]byte(query + appSecret)) // #nosec G401 -- provider contract, not cryptographic authentication.
	return query, hex.EncodeToString(digest[:])
}

type douyidouPayload struct {
	AwemeID     json.RawMessage `json:"aweme_id"`
	NoteID      json.RawMessage `json:"note_id"`
	PhotoID     json.RawMessage `json:"photo_id"`
	ItemID      json.RawMessage `json:"item_id"`
	ID          json.RawMessage `json:"id"`
	Title       string          `json:"title"`
	Text        string          `json:"text"`
	Description json.RawMessage `json:"description"`
	Tags        json.RawMessage `json:"tags"`
	Type        string          `json:"type"`
	Author      json.RawMessage `json:"author"`
	Cover       string          `json:"cover"`
	Video       json.RawMessage `json:"video"`
	// Images 为网关图集字段（B18-B：抖音/快手图文笔记）。官方契约文档明确该数组
	// 与 video 同级；历史上本服务只消费 video，图集链接被整体丢弃。
	Images json.RawMessage `json:"images"`
	Other  struct {
		Duration json.RawMessage `json:"duration"`
	} `json:"other"`
	Duration      json.RawMessage `json:"duration"`
	VideoDuration json.RawMessage `json:"video_duration"`
	Time          json.RawMessage `json:"time"`
	Length        json.RawMessage `json:"length"`
}

func decodeDouyidou(body []byte) (douyidouPayload, error) {
	var envelope struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return douyidouPayload{}, fail("invalid_provider_response")
	}
	code, ok := rawInt(envelope.Code)
	if !ok {
		return douyidouPayload{}, fail("invalid_provider_response")
	}
	if code != 0 {
		message := strings.ToLower(strings.TrimSpace(envelope.Message + " " + envelope.Msg))
		if containsAny(message, "过期", "失效", "不存在", "下架", "expired", "not found", "offline") {
			return douyidouPayload{}, fail("source_unavailable")
		}
		return douyidouPayload{}, fail("parse_failed")
	}
	var payload douyidouPayload
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" || json.Unmarshal(envelope.Data, &payload) != nil {
		return douyidouPayload{}, fail("invalid_provider_response")
	}
	return payload, nil
}

func douyidouSource(link ParsedLink, payload douyidouPayload) (Source, error) {
	videoURL := firstRemoteURL(payload.Video)
	imageURLs := douyidouImageURLs(payload.Images)
	if videoURL == "" && len(imageURLs) == 0 {
		return Source{}, fail("no_video")
	}

	var sourceID string
	switch link.Platform {
	case Xiaohongshu:
		sourceID = validXiaohongshuID(firstRawString(payload.NoteID, payload.ItemID, payload.ID))
	case Kuaishou:
		// 官方契约仅保证 platform=1（抖音）的 id 字段语义；快手 ID 放宽为
		// 非空短标识，避免把合法链接误判为无效。
		sourceID = validKuaishouID(firstRawString(payload.PhotoID, payload.ItemID, payload.AwemeID, payload.ID))
	default:
		sourceID = validDouyinID(firstRawString(payload.AwemeID, payload.ItemID, payload.ID))
	}
	if sourceID == "" {
		return Source{}, fail("invalid_native_id")
	}

	title := strings.TrimSpace(payload.Title)
	text := strings.TrimSpace(payload.Text)
	var tags []string
	if link.Platform == Douyin {
		text, tags = douyinDescription(payload, text)
	} else if title == "" {
		title = truncateRunes(text, 40)
		if title == "" {
			title = "链接视频"
		}
	}
	media := make([]RemoteMedia, 0, len(imageURLs)+1)
	if videoURL != "" {
		media = append(media, RemoteMedia{
			ID:         sourceID,
			Kind:       "video",
			URL:        videoURL,
			DurationMS: douyidouDuration(payload),
		})
	}
	for index, image := range imageURLs {
		media = append(media, RemoteMedia{
			ID:   fmt.Sprintf("%s:image:%d", sourceID, index),
			Kind: "image",
			URL:  image,
		})
	}
	return Source{
		Platform:            link.Platform,
		ID:                  sourceID,
		SourceURL:           link.URL,
		Title:               truncateRunes(title, 200),
		Text:                text,
		Tags:                tags,
		Author:              truncateRunes(douyidouAuthor(payload.Author), 120),
		Media:               media,
		CoverURL:            validRemoteURL(payload.Cover),
		WatermarkExtraction: true,
	}, nil
}

func douyinDescription(payload douyidouPayload, text string) (string, []string) {
	var description string
	if json.Unmarshal(payload.Description, &description) == nil && strings.TrimSpace(description) != "" {
		text = strings.TrimSpace(description)
	}
	var tags []string
	seen := make(map[string]bool)
	addTag := func(tag string) {
		tag = strings.TrimSpace(strings.Trim(tag, "#＃"))
		if tag != "" && len(tags) < maxDouyinTags && utf8.RuneCountInString(tag) <= maxDouyinTagRunes && !seen[tag] {
			tags = append(tags, tag)
			seen[tag] = true
		}
	}
	var entries []json.RawMessage
	if json.Unmarshal(payload.Tags, &entries) == nil {
		for _, entry := range entries {
			var tag string
			if json.Unmarshal(entry, &tag) == nil {
				addTag(strings.TrimSpace(tag))
			}
		}
	}

	// Space-delimited topic tokens are metadata. Keep the original spacing and
	// punctuation for surrounding prose, including literal uses such as C#.
	var body strings.Builder
	remaining := text
	for field := range strings.FieldsSeq(text) {
		offset := strings.Index(remaining, field)
		space := remaining[:offset]
		remaining = remaining[offset+len(field):]
		topics := douyinTopicToken(field)
		var newTopics []string
		for _, topic := range topics {
			if !seen[topic] && !slices.Contains(newTopics, topic) {
				newTopics = append(newTopics, topic)
				if len(tags)+len(newTopics) > maxDouyinTags {
					break
				}
			}
		}
		// Keep the original token intact if any of its topics cannot be stored.
		if len(topics) == 0 || len(tags)+len(newTopics) > maxDouyinTags {
			body.WriteString(space)
			body.WriteString(field)
			continue
		}
		body.WriteString(strings.TrimRight(space, " \t"))
		for _, topic := range newTopics {
			addTag(topic)
		}
	}
	return strings.TrimSpace(body.String()), tags
}

func douyinTopicToken(field string) []string {
	if !strings.HasPrefix(field, "#") && !strings.HasPrefix(field, "＃") {
		return nil
	}
	topics := strings.FieldsFunc(field, func(r rune) bool { return r == '#' || r == '＃' })
	for _, topic := range topics {
		if utf8.RuneCountInString(topic) > maxDouyinTagRunes || strings.IndexFunc(topic, unicode.IsLetter) < 0 {
			return nil
		}
		if strings.IndexFunc(topic, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && r != '_' && r != '-'
		}) >= 0 {
			return nil
		}
	}
	return topics
}

// douyidouImageURLs 提取网关图集数组中的合法图片直链（去重保序）。
func douyidouImageURLs(raw json.RawMessage) []string {
	var entries []json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	seen := map[string]bool{}
	var urls []string
	for _, entry := range entries {
		var candidates []string
		if value := rawString(entry); value != "" {
			candidates = []string{value}
		} else if err := json.Unmarshal(entry, &candidates); err == nil {
			// 兼容 [{url:...}] 对象数组形态。
			var objects []struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(entry, &objects) == nil {
				candidates = nil
				for _, object := range objects {
					candidates = append(candidates, object.URL)
				}
			}
		}
		for _, candidate := range candidates {
			if valid := validRemoteURL(candidate); valid != "" && !seen[valid] {
				seen[valid] = true
				urls = append(urls, valid)
			}
		}
	}
	return urls
}

// validKuaishouID：快手内容 ID 宽松校验（官方契约未保证其格式）。
func validKuaishouID(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < 4 || len(value) > 64 {
		return ""
	}
	for _, r := range value {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-') {
			return ""
		}
	}
	return value
}

func firstRemoteURL(raw json.RawMessage) string {
	var entries []json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &entries) != nil {
		return ""
	}
	for _, entry := range entries {
		if candidate := rawString(entry); candidate != "" {
			if candidate = validRemoteURL(candidate); candidate != "" {
				return candidate
			}
			continue
		}
		var object struct {
			URL     string `json:"url"`
			PlayURL string `json:"play_url"`
		}
		if json.Unmarshal(entry, &object) == nil {
			if candidate := validRemoteURL(firstNonEmpty(object.URL, object.PlayURL)); candidate != "" {
				return candidate
			}
		}
	}
	return ""
}

func validRemoteURL(candidate string) string {
	parsed, err := url.Parse(strings.TrimSpace(candidate))
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || !validSourcePort(parsed) {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()) {
		return ""
	}
	return parsed.String()
}

func douyidouAuthor(raw json.RawMessage) string {
	if value := rawString(raw); value != "" {
		return value
	}
	var author struct {
		Nickname string `json:"nickname"`
		Name     string `json:"name"`
	}
	if json.Unmarshal(raw, &author) != nil {
		return ""
	}
	return strings.TrimSpace(firstNonEmpty(author.Nickname, author.Name))
}

func douyidouDuration(payload douyidouPayload) int64 {
	for _, raw := range []json.RawMessage{payload.Duration, payload.VideoDuration, payload.Time, payload.Length, payload.Other.Duration} {
		if duration := durationMilliseconds(raw); duration > 0 {
			return duration
		}
	}
	return 0
}

func durationMilliseconds(raw json.RawMessage) int64 {
	value := rawString(raw)
	if value == "" {
		return 0
	}
	duration, err := strconv.ParseFloat(value, 64)
	if err != nil || duration <= 0 {
		return 0
	}
	if duration <= 10_000 {
		duration *= 1000
	}
	return int64(duration + 0.5)
}

func firstRawString(values ...json.RawMessage) string {
	for _, value := range values {
		if resolved := rawString(value); resolved != "" {
			return resolved
		}
	}
	return ""
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return strings.TrimSpace(value)
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}

func rawInt(raw json.RawMessage) (int, bool) {
	value := rawString(raw)
	if value == "" {
		return 0, false
	}
	resolved, err := strconv.Atoi(value)
	return resolved, err == nil
}

func boundedHTTPClient(existing *http.Client) *http.Client {
	client := &http.Client{}
	if existing != nil {
		copy := *existing
		client = &copy
	}
	client.Timeout = providerRequestTimeout
	client.Jar = nil
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
}

func readLimitedBody(reader io.Reader) ([]byte, error) {
	limited := io.LimitReader(reader, maxProviderResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fail("provider_read_failed")
	}
	if len(body) > maxProviderResponseBytes {
		return nil, fail("response_too_large")
	}
	return body, nil
}

func uncertainResult() *ResolveError {
	return &ResolveError{Code: "submission_uncertain", Uncertain: true, Retryable: false}
}

func containsAny(value string, candidates ...string) bool {
	for _, candidate := range candidates {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}

var _ Resolver = (*DouyidouResolver)(nil)
