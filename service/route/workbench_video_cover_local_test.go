package route

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"service/contentstorage"
	"service/tracking"
)

func TestWorkbenchVideoCoverUsesPrivateMP4WhenCIMetadataIsDenied(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	movie := filepath.Join(t.TempDir(), "fixture.mp4")
	if output, err := exec.CommandContext(t.Context(), ffmpeg,
		"-v", "error", "-nostdin", "-f", "lavfi", "-i", "testsrc2=size=180x320:rate=15:duration=2",
		"-c:v", "mpeg4", "-threads", "1", movie).CombinedOutput(); err != nil {
		t.Fatalf("build MP4 fixture: %v: %s", err, output)
	}
	input, err := os.ReadFile(movie)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_WORKBENCH_ENABLED", "true")
	t.Setenv("CONTENT_MEDIA_STORAGE", "cos")
	t.Setenv("CONTENT_VIDEO_COVER_FRAMES_ENABLED", "true")
	t.Setenv("TMPDIR", t.TempDir())
	scope := tracking.Scope{Tenant: "workbench", Actor: 11, Owners: []string{"owner-a", "owner-b"}, Manage: true}
	router, svc := newWorkbenchHandlerFixture(t, &scope)
	id := strings.Repeat("v", 32)
	asset := tracking.Asset{ID: id, Kind: "video", MIME: "video/mp4", URL: "/api/v1/miniprogram/tracking/media/" + id}
	if err := svc.AddMedia(t.Context(), scope, asset, "owner-a"); err != nil {
		t.Fatal(err)
	}
	var key string
	var metadataCalls, objectReads int
	denyMetadata := true
	var partialJPEG []byte
	transport := workbenchFrameTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/"+key || req.Header.Get("Authorization") == "" {
			return nil, fmt.Errorf("unexpected COS key or authorization")
		}
		status := http.StatusOK
		headers := http.Header{}
		var data []byte
		switch {
		case req.Method == http.MethodGet && req.URL.Query().Get("ci-process") == "videoinfo":
			metadataCalls++
			headers.Set("Content-Type", "application/xml")
			if denyMetadata {
				status = http.StatusForbidden
				data = []byte("<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>")
			} else {
				data = []byte("<Response><MediaInfo><Stream><Video><Height>320</Height><Width>180</Width><Duration>2.000</Duration></Video></Stream></MediaInfo></Response>")
			}
		case req.Method == http.MethodGet && req.URL.Query().Get("ci-process") == "snapshot":
			seconds, _ := strconv.ParseFloat(req.URL.Query().Get("time"), 64)
			if len(partialJPEG) > 0 && seconds > 0 && seconds <= 1 {
				headers.Set("Content-Type", "image/jpeg")
				data = partialJPEG
			} else {
				status = http.StatusForbidden
				headers.Set("Content-Type", "application/xml")
				data = []byte("<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>")
			}
		case (req.Method == http.MethodHead || req.Method == http.MethodGet) && req.URL.RawQuery == "":
			headers.Set("Content-Type", "video/mp4")
			headers.Set("Content-Length", strconv.Itoa(len(input)))
			headers.Set("X-Cos-Meta-Sha256", fmt.Sprintf("%x", sha256.Sum256(input)))
			if req.Method == http.MethodGet {
				objectReads++
				data = input
			}
		default:
			return nil, fmt.Errorf("unexpected COS operation")
		}
		return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data)), Request: req}, nil
	})
	store, err := contentstorage.NewCOSStore(&contentstorage.Config{
		Enabled: true, Bucket: "test-bucket-1234567890", Region: "ap-chongqing",
		SecretID: "fixture-id", SecretKey: "fixture-secret", Transport: transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	key, err = store.ObjectKey(scope.Tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	svc.MediaObjects = store
	path := "/workbench/media/" + id + "/video-cover-frames"
	post := func(body map[string]any, want int) []byte {
		t.Helper()
		reply := workbenchRequest(t, router, http.MethodPost, path, body)
		if reply.Code != want || reply.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("frame response %d, want %d: %.300s", reply.Code, want, reply.Body.String())
		}
		return reply.Body.Bytes()
	}
	post(map[string]any{"owner_id": "owner-b"}, http.StatusNotFound)
	if metadataCalls != 0 || objectReads != 0 {
		t.Fatal("unauthorized request read the private object")
	}
	parse := func(body []byte) []workbenchVideoCoverFrame {
		t.Helper()
		var envelope struct {
			Data struct {
				Duration int64                      `json:"duration_ms"`
				Frames   []workbenchVideoCoverFrame `json:"frames"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil || envelope.Data.Duration != 2000 {
			t.Fatalf("unexpected video metadata: duration=%d, error=%v", envelope.Data.Duration, err)
		}
		return envelope.Data.Frames
	}
	candidates := parse(post(map[string]any{"owner_id": "owner-a"}, http.StatusOK))
	if len(candidates) < 3 || len(candidates) > 5 || metadataCalls != 1 || objectReads != 1 {
		t.Fatalf("expected 3–5 frames from one object read, frames=%d metadata=%d reads=%d", len(candidates), metadataCalls, objectReads)
	}
	var recommendations int
	for index, frame := range candidates {
		image, err := jpeg.DecodeConfig(bytes.NewReader(frame.JPEG))
		if err != nil || image.Width >= image.Height || frame.TimeMS >= 2000 || index > 0 && frame.TimeMS <= candidates[index-1].TimeMS {
			t.Fatalf("unexpected candidate frame at index %d: image=%+v, time=%d, error=%v", index, image, frame.TimeMS, err)
		}
		if frame.Recommended {
			recommendations++
		}
	}
	if recommendations != 1 {
		t.Fatalf("got %d recommended frames", recommendations)
	}
	manual := parse(post(map[string]any{"owner_id": "owner-a", "time_ms": 620}, http.StatusOK))
	if len(manual) != 1 || manual[0].TimeMS != 620 || !manual[0].Recommended || len(manual[0].JPEG) == 0 {
		t.Fatal("manual timestamp did not return a single JPEG")
	}
	last := parse(post(map[string]any{"owner_id": "owner-a", "time_ms": 1999}, http.StatusOK))
	if len(last) != 1 || last[0].TimeMS != 1999 || len(last[0].JPEG) == 0 {
		t.Fatal("the last millisecond did not return the last displayable frame")
	}
	post(map[string]any{"owner_id": "owner-a", "time_ms": 2000}, http.StatusBadRequest)
	denyMetadata = false
	readsBefore := objectReads
	first := parse(post(map[string]any{"owner_id": "owner-a", "time_ms": 0}, http.StatusOK))
	if objectReads != readsBefore+1 || len(first) != 1 || first[0].TimeMS != 0 || len(first[0].JPEG) == 0 {
		t.Fatal("denied CI snapshot did not fall back to the first local frame")
	}
	readsBefore = objectReads
	post(map[string]any{"owner_id": "owner-a", "time_ms": 2000}, http.StatusBadRequest)
	if objectReads != readsBefore {
		t.Fatal("out-of-range timestamp with valid CI metadata opened the local object")
	}
	partialJPEG = candidates[0].JPEG
	readsBefore = objectReads
	complete := parse(post(map[string]any{"owner_id": "owner-a"}, http.StatusOK))
	if len(complete) != 5 || objectReads != readsBefore+1 {
		t.Fatalf("partial cloud snapshots should be filled using one private MP4 read: frames=%d reads=%d", len(complete), objectReads-readsBefore)
	}
	recommendations = 0
	for i, frame := range complete {
		if frame.TimeMS != int64(200+i*400) {
			t.Fatalf("unexpected candidate order at %d: %d", i, frame.TimeMS)
		}
		expected := partialJPEG
		if i >= 3 {
			expected = candidates[i].JPEG
		}
		if !bytes.Equal(frame.JPEG, expected) {
			t.Fatalf("candidate %d did not use the expected cloud or local JPEG", i)
		}
		if frame.Recommended {
			recommendations++
		}
	}
	if recommendations != 1 {
		t.Fatalf("got %d recommendations after filling cloud candidates", recommendations)
	}
	denyMetadata = true
	input = []byte("non-MP4 bytes with a valid object checksum")
	post(map[string]any{"owner_id": "owner-a"}, http.StatusServiceUnavailable)
	leftovers, err := os.ReadDir(os.TempDir())
	if err != nil || len(leftovers) != 0 {
		t.Fatalf("temporary video was not removed: files=%d, error=%v", len(leftovers), err)
	}
}
