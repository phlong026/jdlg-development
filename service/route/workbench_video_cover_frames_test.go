package route

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"service/contentstorage"
	"service/tracking"
)

type workbenchFrameTransport func(*http.Request) (*http.Response, error)

func (f workbenchFrameTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestVideoCoverFrameScorePrefersLocalDetail(t *testing.T) {
	smooth := image.NewGray(image.Rect(0, 0, 64, 64))
	sharp := image.NewGray(smooth.Bounds())
	for index := range smooth.Pix {
		smooth.Pix[index] = uint8(40 + 176*(index%64)/63)
		sharp.Pix[index] = uint8(96 + 64*(index%2))
	}
	score := func(frame *image.Gray) float64 {
		t.Helper()
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, frame, nil); err != nil {
			t.Fatal(err)
		}
		result, err := videoCoverFrameScore(encoded.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if smoothScore, sharpScore := score(smooth), score(sharp); sharpScore <= smoothScore {
		t.Fatalf("sharp detail should beat similar exposure with a stronger but smooth gradient: sharp=%f smooth=%f", sharpScore, smoothScore)
	}
}

func TestWorkbenchVideoCoverFrames(t *testing.T) {
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	t.Setenv("CONTENT_VIDEO_COVER_FRAMES_ENABLED", "true")
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a", "owner-b"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	videoID := strings.Repeat("v", 32)
	imageID := strings.Repeat("i", 32)
	for _, asset := range []tracking.Asset{
		{ID: videoID, Kind: "video", MIME: "video/mp4"},
		{ID: imageID, Kind: "image", MIME: "image/jpeg"},
	} {
		asset.URL = "/api/v1/miniprogram/tracking/media/" + asset.ID
		if err := svc.AddMedia(t.Context(), scope, asset, "owner-a"); err != nil {
			t.Fatal(err)
		}
	}
	frameJPEG := func(pattern bool) []byte {
		t.Helper()
		picture := image.NewGray(image.Rect(0, 0, 64, 64))
		if pattern {
			for i := range picture.Pix {
				picture.Pix[i] = uint8(40 + (i*31)%150)
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, picture, nil); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	black, detailed := frameJPEG(false), frameJPEG(true)
	var metadataCalls, frameCalls atomic.Int32
	var invalidFrame atomic.Bool
	var expectedKey string
	transport := workbenchFrameTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/"+expectedKey || req.Header.Get("Authorization") == "" {
			return nil, fmt.Errorf("unexpected COS method, key or authorization")
		}
		var data []byte
		var typeHeader string
		switch req.URL.Query().Get("ci-process") {
		case "videoinfo":
			metadataCalls.Add(1)
			typeHeader = "application/xml"
			data = []byte("<Response><MediaInfo><Stream><Video><Height>1080</Height><Width>1920</Width><Rotation>90</Rotation><Duration>10.000</Duration></Video></Stream><Format><Duration>10.250</Duration></Format></MediaInfo></Response>")
		case "snapshot":
			frameCalls.Add(1)
			query := req.URL.Query()
			sec, err := strconv.ParseFloat(query.Get("time"), 64)
			if err != nil || sec < 0 || sec >= 10 || query.Get("mode") != "exactframe" || query.Get("format") != "jpg" || query.Get("height") != "960" || query.Get("rotate") != "auto" {
				return nil, fmt.Errorf("unexpected COS snapshot query: %s", req.URL.RawQuery)
			}
			data, typeHeader = black, "image/jpeg"
			if sec > 4 && sec < 6 {
				data = detailed
			}
			if invalidFrame.Load() {
				data = []byte("not a JPEG")
			}
		default:
			return nil, fmt.Errorf("unexpected COS operation")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {typeHeader}}, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data)), Request: req}, nil
	})
	store, err := contentstorage.NewCOSStore(&contentstorage.Config{
		Enabled: true, Bucket: "test-bucket-1234567890", Region: "ap-chongqing",
		SecretID: "test-id", SecretKey: "test-secret", Transport: transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.MediaObjects = store
	expectedKey, err = store.ObjectKey(scope.Tenant, videoID)
	if err != nil {
		t.Fatal(err)
	}
	capability := func() bool {
		t.Helper()
		reply := workbenchRequest(t, router, http.MethodGet, "/workbench/context", nil)
		var envelope struct {
			Data struct {
				VideoCoverFrames bool `json:"video_cover_frames"`
			} `json:"data"`
		}
		if err := json.Unmarshal(reply.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data.VideoCoverFrames
	}
	post := func(id string, body map[string]any, want int) []byte {
		t.Helper()
		reply := workbenchRequest(t, router, http.MethodPost, "/workbench/media/"+id+"/video-cover-frames", body)
		if reply.Code != want || reply.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("frame response %d, want %d: %.300s", reply.Code, want, reply.Body.String())
		}
		return reply.Body.Bytes()
	}
	owner := map[string]any{"owner_id": "owner-a"}
	if !capability() {
		t.Fatal("configured private COS should enable capability")
	}
	t.Setenv("CONTENT_VIDEO_COVER_FRAMES_ENABLED", "false")
	if capability() {
		t.Fatal("disabled capability advertised")
	}
	post(videoID, owner, http.StatusServiceUnavailable)
	t.Setenv("CONTENT_VIDEO_COVER_FRAMES_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	if capability() {
		t.Fatal("filesystem storage should not advertise COS frames")
	}
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	post(videoID, map[string]any{"owner_id": "owner-b"}, http.StatusNotFound)
	post(videoID, map[string]any{"owner_id": "outsider"}, http.StatusForbidden)
	post(imageID, owner, http.StatusNotFound)
	post("invalid", owner, http.StatusNotFound)
	post(videoID, map[string]any{"owner_id": "owner-a", "time_ms": -1}, http.StatusBadRequest)
	post(videoID, map[string]any{"owner_id": "owner-a", "time_ms": 0.5}, http.StatusBadRequest)
	scope.Manage = false
	post(videoID, owner, http.StatusNotFound)
	scope.Manage = true
	if metadataCalls.Load() != 0 || frameCalls.Load() != 0 {
		t.Fatal("denied requests reached COS")
	}
	parse := func(payload []byte) []struct {
		Time        int64  `json:"time_ms"`
		JPEG        string `json:"jpeg_base64"`
		Recommended bool   `json:"recommended"`
	} {
		t.Helper()
		var envelope struct {
			Code int `json:"code"`
			Data struct {
				Duration int64 `json:"duration_ms"`
				Frames   []struct {
					Time        int64  `json:"time_ms"`
					JPEG        string `json:"jpeg_base64"`
					Recommended bool   `json:"recommended"`
				} `json:"frames"`
			} `json:"data"`
		}
		if err := json.Unmarshal(payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Code != 0 || envelope.Data.Duration != 10000 {
			t.Fatalf("unexpected response code or duration: %+v", envelope.Data.Duration)
		}
		return envelope.Data.Frames
	}
	candidates := parse(post(videoID, owner, http.StatusOK))
	// Four of the five samples are the same black frame; a static scene must
	// still surface the full five timestamps so every sample stays selectable.
	if len(candidates) != 5 || frameCalls.Load() != 5 {
		t.Fatalf("expected five timestamped candidates including duplicates, got %d frames and %d calls", len(candidates), frameCalls.Load())
	}
	recommendations := 0
	for i, item := range candidates {
		if item.Time < 0 || item.Time >= 10000 || (i > 0 && item.Time <= candidates[i-1].Time) {
			t.Fatalf("unexpected frame timestamp %d", item.Time)
		}
		data, err := base64.StdEncoding.DecodeString(item.JPEG)
		if err != nil {
			t.Fatal(err)
		}
		if item.Recommended {
			recommendations++
			if !bytes.Equal(data, detailed) {
				t.Fatal("recommended a black frame over the detailed frame")
			}
		}
	}
	if recommendations != 1 {
		t.Fatalf("got %d recommended frames", recommendations)
	}
	exact := parse(post(videoID, map[string]any{"owner_id": "owner-a", "time_ms": 5123}, http.StatusOK))
	if len(exact) != 1 || exact[0].Time != 5123 || frameCalls.Load() != 6 {
		t.Fatalf("exact frame request returned wrong number or time")
	}
	post(videoID, map[string]any{"owner_id": "owner-a", "time_ms": 10000}, http.StatusBadRequest)
	if frameCalls.Load() != 6 {
		t.Fatal("out-of-range timestamp reached snapshot operation")
	}
	invalidFrame.Store(true)
	if frames := parse(post(videoID, owner, http.StatusOK)); frames == nil || len(frames) != 0 {
		t.Fatal("candidate failure should keep the duration and return an empty array for manual recovery")
	}
	post(videoID, map[string]any{"owner_id": "owner-a", "time_ms": 5123}, http.StatusServiceUnavailable)
}
