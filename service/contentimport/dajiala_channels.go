package contentimport

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

const dajialaChannelsEndpoint = "https://www.dajiala.com/fbmain/monitor/v3/wxvideo"

func (resolver *DajialaArticleResolver) resolveEmbeddedChannel(ctx context.Context, exportID string) (string, string, error) {
	if resolver.key == "" {
		return "", "", fail("provider_not_configured")
	}
	if !validDajialaChannelExportID(exportID) {
		return "", "", fail("invalid_native_id")
	}

	// Use the article's export ID, rather than assigning article-level proxy
	// URLs by array position. V2 supplies a Tencent HTTPS media address.
	objectID, err := resolver.dajialaChannelObjectByExport(ctx, exportID)
	if err != nil {
		return "", "", err
	}
	input := struct {
		Type       int         `json:"type"`
		ObjectID   json.Number `json:"object_id"`
		Key        string      `json:"key"`
		VerifyCode string      `json:"verifycode,omitempty"`
	}{Type: 16, ObjectID: json.Number(objectID), Key: resolver.key, VerifyCode: resolver.verifyCode}
	var video struct {
		Code        *int   `json:"code"`
		ExportID    string `json:"export_id"`
		MediaType   int    `json:"media_type"`
		DownloadURL string `json:"download_url"`
	}
	if err := resolver.request(ctx, dajialaChannelsEndpoint, nil, input, &video); err != nil {
		return "", "", err
	}
	if err := dajialaChannelsBusinessError(video.Code); err != nil {
		return "", "", err
	}
	if video.MediaType != 0 && video.MediaType != 4 {
		return "", "", fail("unsupported_video")
	}
	downloadURL := cleanDajialaChannelsVideoURL(video.DownloadURL)
	if downloadURL == "" {
		return "", "", fail("unsupported_video")
	}
	if !validDajialaChannelExportID(video.ExportID) {
		return "", "", fail("provider_identity_mismatch")
	}
	if video.ExportID != exportID {
		// The download response may carry a new export ID for the same video.
		// Map it back to the object ID to prove correspondence before saving it.
		downloadObjectID, err := resolver.dajialaChannelObjectByExport(ctx, video.ExportID)
		if err != nil {
			return "", "", err
		}
		if downloadObjectID != objectID {
			return "", "", fail("provider_identity_mismatch")
		}
	}
	return objectID, downloadURL, nil
}

func (resolver *DajialaArticleResolver) dajialaChannelObjectByExport(ctx context.Context, exportID string) (string, error) {
	input := struct {
		Type       int    `json:"type"`
		ExportID   string `json:"export_id"`
		Key        string `json:"key"`
		VerifyCode string `json:"verifycode,omitempty"`
	}{Type: 7, ExportID: exportID, Key: resolver.key, VerifyCode: resolver.verifyCode}
	var mapping struct {
		Code     *int            `json:"code"`
		ObjectID json.RawMessage `json:"object_id"`
	}
	if err := resolver.request(ctx, dajialaChannelsEndpoint, nil, input, &mapping); err != nil {
		return "", err
	}
	if err := dajialaChannelsBusinessError(mapping.Code); err != nil {
		return "", err
	}
	objectID := dajialaChannelObjectID(mapping.ObjectID)
	if objectID == "" {
		return "", fail("invalid_native_id")
	}
	return objectID, nil
}

func dajialaChannelsBusinessError(code *int) error {
	if code == nil || *code == 50000 {
		return uncertainResult()
	}
	switch *code {
	case 0:
		return nil
	case 401, 402:
		return fail("source_unavailable")
	case 103:
		return fail("missing_video")
	default:
		return fail("parse_failed")
	}
}

func validDajialaChannelExportID(value string) bool {
	id, ok := strings.CutPrefix(value, "export/")
	if !ok || len(id) == 0 || len(id) > 512 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

func dajialaChannelObjectID(raw json.RawMessage) string {
	value := strings.TrimSpace(string(raw))
	if strings.HasPrefix(value, `"`) {
		if json.Unmarshal(raw, &value) != nil {
			return ""
		}
	}
	if !validDajialaChannelObjectID(value) {
		return ""
	}
	return value
}

func validDajialaChannelObjectID(value string) bool {
	number, err := strconv.ParseUint(value, 10, 64)
	return err == nil && number != 0 && strconv.FormatUint(number, 10) == value
}

func cleanDajialaChannelsVideoURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 16384 || u.Scheme != "https" || u.User != nil ||
		strings.Contains(raw, "#") || u.EscapedPath() != "/251/20302/stodownload" {
		return ""
	}
	if !strings.EqualFold(u.Host, "finder.video.qq.com") && !strings.EqualFold(u.Host, "findermp.video.qq.com") {
		return ""
	}
	return u.String()
}
