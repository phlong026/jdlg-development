package route

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"service/aivideostudio"
	"service/model"
	"service/tracking"
)

func requireStudioHEICDecoder(t *testing.T) {
	t.Helper()
	formats, err := exec.Command("convert", "-list", "format").Output()
	for _, line := range strings.Split(string(formats), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && strings.TrimSuffix(fields[0], "*") == "HEIC" && strings.HasPrefix(fields[2], "r") {
			return
		}
	}
	t.Skipf("requires ImageMagick with HEIC decoding: %v", err)
}

func TestStudioPhonePhotoUpload(t *testing.T) {
	photo, err := os.ReadFile("testdata/studio-camera.heic")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("conversion unavailable", func(t *testing.T) {
		t.Setenv("CONTENT_WORKBENCH_HEIF_ENABLED", "false")
		_, _, err := prepareStudioUpload(context.Background(), photo)
		var reason *tracking.Error
		if !errors.As(err, &reason) || reason.Status != http.StatusServiceUnavailable || !strings.Contains(reason.Message, "JPG") {
			t.Fatalf("expected actionable conversion error, got %v", err)
		}
	})
	t.Run("oversize original", func(t *testing.T) {
		raw := make([]byte, workbenchImageMaxBytes+1)
		copy(raw, photo)
		_, _, err := prepareStudioUpload(context.Background(), raw)
		var reason *tracking.Error
		if !errors.As(err, &reason) || reason.Status != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected image size error before decoding, got %v", err)
		}
	})
	t.Run("real camera format", func(t *testing.T) {
		requireStudioHEICDecoder(t)
		t.Setenv("CONTENT_WORKBENCH_HEIF_ENABLED", "true")
		data, info, err := prepareStudioUpload(context.Background(), photo)
		if err != nil || info.Kind != "image" || info.MIME != "image/jpeg" || info.Width != 40 || info.Height != 24 || http.DetectContentType(data) != "image/jpeg" {
			t.Fatalf("expected a validated 40x24 JPEG, got %+v err=%v", info, err)
		}
	})
}

func TestStudioMediaProbesActualImageAndRejectsFalseType(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 12, 8))); err != nil {
		t.Fatal(err)
	}
	info, err := inspectStudioMedia(context.Background(), data.Bytes(), "poster.png")
	if err != nil || info.Kind != "image" || info.Width != 12 || info.Height != 8 {
		t.Fatalf("info=%+v err=%v", info, err)
	}
	if _, err := inspectStudioMedia(context.Background(), []byte("a file claiming to be mp4"), "forged.mp4"); err == nil {
		t.Fatal("forged media accepted")
	}
	if _, err := inspectStudioMedia(context.Background(), data.Bytes()[:20], "truncated.png"); err == nil {
		t.Fatal("truncated media accepted")
	}
}

type studioRetentionDriver struct {
	affected                      int64
	status, raw, stable, external string
}
type studioRetentionConn struct{ fixture studioRetentionDriver }
type studioRetentionRows struct {
	status, raw, stable, external string
	done                          bool
}

func (d studioRetentionDriver) Open(string) (driver.Conn, error) { return studioRetentionConn{d}, nil }
func (studioRetentionConn) Prepare(string) (driver.Stmt, error)  { return nil, driver.ErrSkip }
func (studioRetentionConn) Close() error                         { return nil }
func (studioRetentionConn) Begin() (driver.Tx, error)            { return nil, driver.ErrSkip }
func (c studioRetentionConn) ExecContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Result, error) {
	if len(args) != 4 || args[2].Value != int64(1001) {
		return nil, errors.New("owner predicate missing")
	}
	return driver.RowsAffected(c.fixture.affected), nil
}
func (c studioRetentionConn) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	if len(args) != 2 || args[1].Value != int64(1001) {
		return nil, errors.New("owner predicate missing")
	}
	return &studioRetentionRows{status: c.fixture.status, raw: c.fixture.raw, stable: c.fixture.stable, external: c.fixture.external}, nil
}
func (*studioRetentionRows) Columns() []string {
	return []string{"status", "result_url", "stable_media_id", "external_id"}
}
func (*studioRetentionRows) Close() error { return nil }
func (r *studioRetentionRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.status
	dest[1] = r.raw
	dest[2] = r.stable
	dest[3] = r.external
	return nil
}

type failingStudioResultQuerier struct{}

func (failingStudioResultQuerier) Query(context.Context, string) (aivideostudio.GenerationStatus, error) {
	return aivideostudio.GenerationStatus{}, errors.New("provider temporarily unavailable")
}

func TestStudioResultFallsBackToExistingSafeDirectURL(t *testing.T) {
	name := fmt.Sprintf("studio-result-%d", time.Now().UnixNano())
	safeURL := "https://cdn.example.com/existing.mp4"
	sql.Register(name, studioRetentionDriver{status: "completed", raw: safeURL, external: "provider-task-1"})
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	status, raw, stable, err := studioResultWithProvider(context.Background(), model.NewAIVideoStudioStore(db), 1001, "task-1", failingStudioResultQuerier{})
	if err != nil || status != "completed" || raw != safeURL || stable != "" {
		t.Fatalf("safe direct fallback lost: status=%q raw=%q stable=%q err=%v", status, raw, stable, err)
	}

	unsafeName := fmt.Sprintf("studio-result-unsafe-%d", time.Now().UnixNano())
	sql.Register(unsafeName, studioRetentionDriver{status: "completed", raw: "https://127.0.0.1/private", external: "provider-task-2"})
	unsafeDB, openErr := sql.Open(unsafeName, "")
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer unsafeDB.Close()
	if _, unsafeRaw, _, unsafeErr := studioResultWithProvider(context.Background(), model.NewAIVideoStudioStore(unsafeDB), 1001, "task-2", failingStudioResultQuerier{}); unsafeErr == nil || unsafeRaw != "" {
		t.Fatalf("unsafe stored URL bypassed refresh failure: raw=%q err=%v", unsafeRaw, unsafeErr)
	}
}

func TestReadStudioResultBodyReportsSizeLimitPrecisely(t *testing.T) {
	_, err := readStudioResultBody(strings.NewReader(strings.Repeat("x", int(studioMediaMaxBytes+1))))
	if err == nil || err.Error() != "成片超过50MB留存上限" {
		t.Fatalf("oversized result error=%v", err)
	}
}

func TestStudioRetentionDoesNotReportConflictingAttachmentAsSuccess(t *testing.T) {
	for _, tc := range []struct {
		fixture  studioRetentionDriver
		conflict bool
	}{
		{studioRetentionDriver{affected: 1}, false},
		{studioRetentionDriver{status: "completed", stable: "same-media"}, false},
		{studioRetentionDriver{status: "completed", stable: "other-media"}, true},
		{studioRetentionDriver{status: "failed", stable: "same-media"}, true},
	} {
		name := fmt.Sprintf("studio-retention-%d", time.Now().UnixNano())
		sql.Register(name, tc.fixture)
		db, err := sql.Open(name, "")
		if err != nil {
			t.Fatal(err)
		}
		err = attachStudioRetainedMedia(context.Background(), model.NewAIVideoStudioStore(db), 1001, "task-1", "same-media")
		db.Close()
		if errors.Is(err, model.ErrAIVideoStudioConflict) != tc.conflict || (!tc.conflict && err != nil) {
			t.Fatalf("fixture=%+v error=%v", tc.fixture, err)
		}
	}
}

func TestStudioRetainedResponseExplicitlyMarksCompletion(t *testing.T) {
	body, err := json.Marshal(studioRetainedResponse(&model.AIVideoStudioMedia{ID: "media-1", Status: "ready"}))
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err = json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	if response["retained"] != true || response["retention_status"] != "retained" || response["delivery_type"] != "retained" || response["media_id"] != "media-1" {
		t.Fatalf("ambiguous response: %s", body)
	}
}

func TestStudioMediaProbesAudioDurationWithoutClientMetadata(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	// A real PCM WAV fixture: one channel, 8kHz, 16bit, exactly 2 seconds.
	samples := make([]byte, 32000)
	var wav bytes.Buffer
	wav.WriteString("RIFF")
	binary.Write(&wav, binary.LittleEndian, uint32(36+len(samples)))
	wav.WriteString("WAVEfmt ")
	for _, value := range []any{uint32(16), uint16(1), uint16(1), uint32(8000), uint32(16000), uint16(2), uint16(16)} {
		if err := binary.Write(&wav, binary.LittleEndian, value); err != nil {
			t.Fatal(err)
		}
	}
	wav.WriteString("data")
	binary.Write(&wav, binary.LittleEndian, uint32(len(samples)))
	wav.Write(samples)
	info, err := inspectStudioMedia(context.Background(), wav.Bytes(), "reference.wav")
	if err != nil || info.Kind != "audio" || info.DurationSeconds != 2 {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

func TestStudioMediaSignedURLRequiresSecretAndDomainSeparation(t *testing.T) {
	id := strings.Repeat("a", 32)
	t.Setenv("TRACKING_MEDIA_SIGN_KEY", "")
	if _, err := studioMediaSignedURL(id, time.Now().Add(time.Minute)); err == nil {
		t.Fatal("predictable fallback allowed")
	}
	t.Setenv("TRACKING_MEDIA_SIGN_KEY", strings.Repeat("test-only-", 4))
	expires := time.Now().Add(time.Minute)
	link, err := studioMediaSignedURL(id, expires)
	if err != nil || !strings.HasPrefix(link, "https://api.jiadilingguang.com/api/v1/ai-video-studio-media/") {
		t.Fatalf("link=%s err=%v", link, err)
	}
	if trackingMediaSignature(id, expires.Unix()) == trackingMediaSignature("studio:"+id, expires.Unix()) {
		t.Fatal("signature domain reused")
	}
	if _, err := studioMediaSignedURL("../secret", expires); err == nil {
		t.Fatal("invalid storage id accepted")
	}
}

func TestStudioRetentionRefusesUnsafeURLsBeforeDialing(t *testing.T) {
	for _, raw := range []string{"http://cdn.example.com/video.mp4", "https://127.0.0.1/private", "https://169.254.169.254/meta", "https://user:password@cdn.example.com/video.mp4", "https://cdn.example.com:8443/video.mp4"} {
		if _, err := downloadStudioResult(context.Background(), raw); err == nil {
			t.Fatalf("unsafe source accepted: %s", raw)
		}
	}
}

func TestStudioUploadNormalizesPhoneRecordingAndQuickTimeVideo(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err = exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	for _, test := range []struct {
		name, source, codec, wantKind, wantMIME string
	}{
		{"recording.m4a", "sine=frequency=440:sample_rate=44100:duration=3", "aac", "audio", "audio/wave"},
		{"phone.mov", "color=black:size=640x480:rate=24:duration=3", "libx264", "video", "video/mp4"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), test.name)
			codecOption := "-c:a"
			if test.wantKind == "video" {
				codecOption = "-c:v"
			}
			if output, err := exec.Command(ffmpeg, "-v", "error", "-nostdin", "-f", "lavfi", "-i", test.source, codecOption, test.codec, path).CombinedOutput(); err != nil {
				t.Fatalf("create media fixture: %v %s", err, output)
			}
			input, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			data, info, err := prepareStudioUpload(context.Background(), input)
			if err != nil || info.Kind != test.wantKind || info.MIME != test.wantMIME || info.DurationSeconds < 2.9 || info.DurationSeconds > 3.1 {
				t.Fatalf("prepared upload: %+v, %v", info, err)
			}
			if detected := http.DetectContentType(data); detected != info.MIME {
				t.Fatalf("stored bytes = %q, MIME = %q", detected, info.MIME)
			}
		})
	}
}

type studioUploadFixtureDriver struct{ inserts *int }
type studioUploadFixtureConn struct{ studioUploadFixtureDriver }

func (d studioUploadFixtureDriver) Open(string) (driver.Conn, error) {
	return studioUploadFixtureConn{d}, nil
}
func (studioUploadFixtureConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (studioUploadFixtureConn) Close() error                        { return nil }
func (studioUploadFixtureConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c studioUploadFixtureConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !strings.HasPrefix(query, "INSERT INTO ai_video_studio_media ") || len(args) != 14 || args[1].Value != int64(73) {
		return nil, errors.New("expected an owned studio media insert")
	}
	*c.inserts++
	return driver.RowsAffected(1), nil
}

func TestStudioMultipartUploadStoresActualImageVideoAndAudio(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err = exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	inserts := 0
	driverName := fmt.Sprintf("studio-upload-%d", time.Now().UnixNano())
	sql.Register(driverName, studioUploadFixtureDriver{&inserts})
	db, err := sql.Open(driverName, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mediaDir := t.TempDir()
	if err := os.Chmod(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	t.Setenv("TRACKING_MEDIA_DIR", mediaDir)
	t.Setenv("TRACKING_MEDIA_SIGN_KEY", strings.Repeat("test-signer-", 4))
	engine := gin.New()
	group := engine.Group("/studio", func(c *gin.Context) { c.Set("user_id", int64(73)); c.Next() })
	registerAIVideoStudioMediaRoutes(group, nil, model.NewAIVideoStudioMediaStore(db), nil, nil)

	send := func(t *testing.T, data []byte, kind, name string) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for field, value := range map[string]string{"rights": "own", "media_type": kind, "original_name": name} {
			if err := form.WriteField(field, value); err != nil {
				t.Fatal(err)
			}
		}
		w, err := form.CreateFormFile("file", "wx-temp-file")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
		if err = form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/studio/media/uploads", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		return res
	}

	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	if mismatch := send(t, pngData.Bytes(), "audio", "wrong.wav"); mismatch.Code != 422 || inserts != 0 {
		t.Fatalf("wrong type should fail before persistence, HTTP %d (%d inserts)", mismatch.Code, inserts)
	}
	for _, test := range []struct{ kind, name, mime, source string }{
		{"image", "相册.png", "image/png", ""},
		{"video", "相机.mov", "video/mp4", "color=black:size=320x240:rate=24:duration=3"},
		{"audio", "录音.m4a", "audio/wave", "sine=frequency=440:sample_rate=44100:duration=3"},
	} {
		t.Run(test.kind, func(t *testing.T) {
			data := pngData.Bytes()
			if test.source != "" {
				file := filepath.Join(t.TempDir(), test.name)
				if output, err := exec.Command(ffmpeg, "-v", "error", "-nostdin", "-f", "lavfi", "-i", test.source, file).CombinedOutput(); err != nil {
					t.Fatalf("create synthetic media: %v %s", err, output)
				}
				var err error
				data, err = os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
			}
			res := send(t, data, test.kind, test.name)
			var body struct {
				Code int                      `json:"code"`
				Data model.AIVideoStudioMedia `json:"data"`
			}
			err := json.Unmarshal(res.Body.Bytes(), &body)
			item := body.Data
			if res.Code != 200 || err != nil || body.Code != 0 || item.Kind != test.kind || item.Name != test.name || item.MIME != test.mime || item.URL == "" {
				t.Fatalf("local upload failed: HTTP %d %s (%v)", res.Code, res.Body, err)
			}
			stored, err := os.ReadFile(filepath.Join(mediaDir, item.ID))
			if err != nil || len(stored) != int(item.SizeBytes) || http.DetectContentType(stored) != test.mime {
				t.Fatalf("stored upload does not match response: %v", err)
			}
		})
	}
	if inserts != 3 {
		t.Fatalf("expected three owned inserts, got %d", inserts)
	}
	photo, err := os.ReadFile("testdata/studio-camera.heic")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_WORKBENCH_HEIF_ENABLED", "false")
	disabled := send(t, photo, "image", "")
	if disabled.Code != 503 || !strings.Contains(disabled.Body.String(), "JPG") || inserts != 3 {
		t.Fatalf("disabled conversion: HTTP %d %s", disabled.Code, disabled.Body)
	}
	t.Run("camera photo without filename extension", func(t *testing.T) {
		requireStudioHEICDecoder(t)
		t.Setenv("CONTENT_WORKBENCH_HEIF_ENABLED", "true")
		res := send(t, photo, "image", "")
		var reply struct {
			Data model.AIVideoStudioMedia `json:"data"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &reply) != nil {
			t.Fatalf("camera upload: HTTP %d %s", res.Code, res.Body)
		}
		item := reply.Data
		if inserts != 4 || item.ID == "" || item.URL == "" || item.Kind != "image" || item.MIME != "image/jpeg" || item.Width != 40 || item.Height != 24 {
			t.Fatalf("unexpected camera upload record: %+v, inserts=%d", item, inserts)
		}
		stored, err := os.ReadFile(filepath.Join(mediaDir, item.ID))
		if err != nil || int64(len(stored)) != item.SizeBytes || http.DetectContentType(stored) != "image/jpeg" {
			t.Fatalf("camera upload stored unexpected bytes: %v", err)
		}
		named := send(t, photo, "image", "相机原图.HEIC")
		if named.Code != 200 || json.Unmarshal(named.Body.Bytes(), &reply) != nil || reply.Data.Name != "相机原图.jpg" {
			t.Fatalf("converted photo has wrong name: HTTP %d %s", named.Code, named.Body)
		}
	})
	t.Run("ordinary JPEG without filename extension", func(t *testing.T) {
		var photo bytes.Buffer
		if err := jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 32, 24)), nil); err != nil {
			t.Fatal(err)
		}
		before := inserts
		res := send(t, photo.Bytes(), "image", "")
		var reply struct {
			Data model.AIVideoStudioMedia `json:"data"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &reply) != nil || reply.Data.MIME != "image/jpeg" || inserts != before+1 {
			t.Fatalf("JPEG upload: HTTP %d %s", res.Code, res.Body)
		}
		stored, err := os.ReadFile(filepath.Join(mediaDir, reply.Data.ID))
		if err != nil || !bytes.Equal(stored, photo.Bytes()) {
			t.Fatalf("stored JPEG differs from uploaded photo: %v", err)
		}
		named := send(t, photo.Bytes(), "image", "微信已转码.heif")
		if named.Code != 200 || json.Unmarshal(named.Body.Bytes(), &reply) != nil || reply.Data.Name != "微信已转码.jpg" {
			t.Fatalf("phone-converted JPEG has wrong name: HTTP %d %s", named.Code, named.Body)
		}
	})
}
