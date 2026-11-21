package contentimport

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDajialaEmbeddedChannelConfirmsDownloadExportIdentity(t *testing.T) {
	const exportID = "export/Published_Widget-identity"
	const downloadExportID = "export/Download_Widget-identity"
	const objectID = "14940144898316503592"
	const videoURL = "https://finder.video.qq.com/251/20302/stodownload?encfilekey=fixture&token=signed"
	calls := 0
	resolver := NewDajialaArticleResolver(DajialaArticleConfig{
		APIKey: "example-key", VerifyCode: "example-pin",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.Method != http.MethodPost || req.URL.Scheme != "https" || req.URL.Host != "www.dajiala.com" ||
				req.URL.Path != "/fbmain/monitor/v3/wxvideo" || req.URL.RawQuery != "" || req.Header.Get("Content-Type") != "application/json" {
				t.Fatal("unexpected paid API request")
			}
			var body struct {
				Type       int             `json:"type"`
				ExportID   string          `json:"export_id"`
				ObjectID   json.RawMessage `json:"object_id"`
				NonceID    json.RawMessage `json:"object_nonce_id"`
				Key        string          `json:"key"`
				VerifyCode string          `json:"verifycode"`
			}
			if json.NewDecoder(req.Body).Decode(&body) != nil || len(body.NonceID) != 0 || body.Key != "example-key" || body.VerifyCode != "example-pin" {
				t.Fatal("unexpected paid request body")
			}
			switch calls {
			case 1, 3:
				expected := exportID
				if calls == 3 {
					expected = downloadExportID
				}
				if body.Type != 7 || body.ExportID != expected || len(body.ObjectID) != 0 {
					t.Fatal("unexpected ID-mapping request")
				}
				if calls == 1 {
					return response(http.StatusOK, `{"code":0,"object_id":"`+objectID+`","cost":0.05}`), nil
				}
				// The vendor may encode the same ID as a JSON integer. Every
				// digit must survive validation and identity matching.
				return response(http.StatusOK, `{"code":0,"object_id":`+objectID+`,"cost":0.05}`), nil
			case 2:
				if body.Type != 16 || string(body.ObjectID) != objectID || body.ExportID != "" {
					t.Fatal("unexpected V2 request or object ID precision lost")
				}
				return response(http.StatusOK, `{"code":0,"export_id":"`+downloadExportID+`","media_type":4,"download_url":"`+videoURL+`","cost":0.20}`), nil
			default:
				t.Fatal("unexpected extra billable request")
				return nil, nil
			}
		})},
	})
	gotID, gotURL, err := resolver.resolveEmbeddedChannel(context.Background(), exportID)
	if err != nil || gotID != objectID || gotURL != videoURL || calls != 3 {
		t.Fatalf("id=%q URL matches=%v err=%v calls=%d", gotID, gotURL == videoURL, err, calls)
	}
}

func TestDajialaEmbeddedChannelRejectsUnsafeOrMismatchedResponse(t *testing.T) {
	const exportID = "export/Published_Widget-identity"
	const aliasID = "export/Download_Widget-identity"
	const objectID = "14940144898316503592"
	const otherID = "14940144898316503593"
	const videoURL = "https://findermp.video.qq.com/251/20302/stodownload?token=signed"
	validObject := `{"code":0,"object_id":"` + objectID + `"}`
	validSameExportVideo := `{"code":0,"export_id":"` + exportID + `","download_url":"` + videoURL + `"}`
	validNewExportVideo := `{"code":0,"export_id":"` + aliasID + `","download_url":"` + videoURL + `"}`
	tests := []struct {
		name      string
		exportID  string
		mapBody   string
		videoBody string
		aliasBody string
		code      string
		calls     int
	}{
		{name: "reject missing card identifier before billing", exportID: "random", code: "invalid_native_id"},
		{name: "invalid mapping object ID", exportID: exportID, mapBody: `{"code":0,"object_id":1.4e19}`, code: "invalid_native_id", calls: 1},
		{name: "mapping did not report success", exportID: exportID, mapBody: `{"code":402,"object_id":"` + objectID + `"}`, code: "source_unavailable", calls: 1},
		{name: "mapping omitted status", exportID: exportID, mapBody: `{"object_id":"` + objectID + `"}`, code: "submission_uncertain", calls: 1},
		{name: "download did not report success", exportID: exportID, mapBody: validObject, videoBody: `{"code":402,"export_id":"` + exportID + `","download_url":"` + videoURL + `"}`, code: "source_unavailable", calls: 2},
		{name: "download alias refers to different object", exportID: exportID, mapBody: validObject, videoBody: validNewExportVideo, aliasBody: `{"code":0,"object_id":"` + otherID + `"}`, code: "provider_identity_mismatch", calls: 3},
		{name: "download omitted export ID", exportID: exportID, mapBody: validObject, videoBody: `{"code":0,"download_url":"` + videoURL + `"}`, code: "provider_identity_mismatch", calls: 2},
		{name: "photo post", exportID: exportID, mapBody: validObject, videoBody: `{"code":0,"export_id":"` + exportID + `","media_type":2,"download_url":"` + videoURL + `"}`, code: "unsupported_video", calls: 2},
		{name: "vendor proxy", exportID: exportID, mapBody: validObject, videoBody: `{"code":0,"export_id":"` + aliasID + `","download_url":"http://192.0.2.1:32123/download?key=fixture"}`, code: "unsupported_video", calls: 2},
		{name: "finder cover", exportID: exportID, mapBody: validObject, videoBody: `{"code":0,"export_id":"` + aliasID + `","download_url":"https://finder.video.qq.com/251/20304/stodownload?token=signed"}`, code: "unsupported_video", calls: 2},
		{name: "matching export and missing media_type allowed", exportID: exportID, mapBody: validObject, videoBody: validSameExportVideo, calls: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			resolver := NewDajialaArticleResolver(DajialaArticleConfig{APIKey: "example-key", HTTPClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					bodies := []string{tt.mapBody, tt.videoBody, tt.aliasBody}
					calls++
					if calls > tt.calls {
						t.Fatal("unexpected extra billable request")
					}
					var sent struct {
						VerifyCode string `json:"verifycode"`
					}
					if json.NewDecoder(req.Body).Decode(&sent) != nil || sent.VerifyCode != "" {
						t.Fatal("unexpected optional credentials")
					}
					return response(http.StatusOK, bodies[calls-1]), nil
				}),
			}})
			id, download, err := resolver.resolveEmbeddedChannel(context.Background(), tt.exportID)
			if calls != tt.calls || errorCode(err) != tt.code {
				t.Fatalf("calls=%d, err=%v, want %d %q", calls, err, tt.calls, tt.code)
			}
			if tt.code == "" && (id != objectID || download != videoURL) {
				t.Fatal("valid video mapping not returned")
			}
			if tt.code != "" && (id != "" || download != "") {
				t.Fatal("failed mapping leaked an ID or media URL")
			}
		})
	}
}

func TestDajialaChannelsDownloadValidatesExactHostAndVideoPath(t *testing.T) {
	const accepted = "https://finder.video.qq.com/251/20302/stodownload?token=signed%2fvalue&idx=1"
	if got := cleanDajialaChannelsVideoURL(accepted); got != accepted {
		t.Fatal("valid download URL or its signed query was modified")
	}
	invalid := []string{
		strings.Replace(accepted, "https:", "http:", 1),
		strings.Replace(accepted, "finder.video.qq.com", "finder.video.qq.com.example", 1),
		strings.Replace(accepted, "finder.video.qq.com", "test.finder.video.qq.com", 1),
		strings.Replace(accepted, "finder.video.qq.com", "user@finder.video.qq.com", 1),
		strings.Replace(accepted, "finder.video.qq.com", "finder.video.qq.com:444", 1),
		strings.Replace(accepted, "/20302/", "/20304/", 1),
		strings.Replace(accepted, "/20302/", "/20350/", 1),
		strings.Replace(accepted, "/20302/", "/20302%2F", 1),
		accepted + "#fragment",
	}
	for _, raw := range invalid {
		if got := cleanDajialaChannelsVideoURL(raw); got != "" {
			t.Fatal("unsafe download URL was accepted")
		}
	}
}
