package route

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"service/contentstorage"
	"service/tracking"
)

func sharedFastStartFixture(t *testing.T) (original, fast string, tool string) {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg required for the synthetic MP4 fixture")
	}
	tool, err = exec.LookPath("qt-faststart")
	if err != nil || !contentstorage.FastStartToolAvailable(tool) {
		t.Skip("Linux qt-faststart required for the synthetic MP4 fixture")
	}
	root := t.TempDir()
	original, fast = filepath.Join(root, "tail.mp4"), filepath.Join(root, "early.mp4")
	run := func(program string, args ...string) {
		t.Helper()
		c := exec.CommandContext(t.Context(), program, args...)
		if output, err := c.CombinedOutput(); err != nil {
			t.Fatalf("synthetic fixture command %s: %v %s", filepath.Base(program), err, output)
		}
	}
	run(ff, "-nostdin", "-v", "error", "-threads", "1", "-f", "lavfi", "-i", "testsrc2=size=128x96:rate=16:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=523:sample_rate=44100:duration=1", "-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", original)
	run(tool, original, fast)
	return original, fast, tool
}

func TestSharedNoteFastStartKeepsEachTicketOnOneRepresentation(t *testing.T) {
	originalPath, readyPath, tool := sharedFastStartFixture(t)
	svc, _, actor, router, _, _, share, asset, _ := createSharedVideoFixture(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_VIDEO_FASTSTART_ENABLED", "true")
	t.Setenv("CONTENT_VIDEO_FASTSTART_DIR", dir)
	t.Setenv("CONTENT_VIDEO_FASTSTART_TOOL", tool)
	t.Setenv("CONTENT_MEDIA_STORAGE", "filesystem")
	original, err := os.ReadFile(originalPath)
	if err != nil {
		t.Fatal(err)
	}
	variant, err := os.ReadFile(readyPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(original) != len(variant) || bytes.Equal(original, variant) {
		t.Fatalf("expected same size and relocated bytes: original=%d fast=%d", len(original), len(variant))
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("TRACKING_MEDIA_DIR"), asset.ID), original, 0600); err != nil {
		t.Fatal(err)
	}
	// Fixture emulates an already verified asynchronous worker publication.
	key := sha256.Sum256([]byte("jdlg/mp4-faststart/v1\x00" + svc.Config.Tenant + "\x00" + asset.ID))
	published := filepath.Join(dir, hex.EncodeToString(key[:])+".mp4")
	*actor = 101
	issue := func() string {
		t.Helper()
		r := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shared/"+share.Token+"/media/"+asset.ID+"/playback", nil)
		if r.Code != http.StatusOK {
			t.Fatal(r.Code, r.Body.String())
		}
		return playbackURL(t, r.Body.Bytes())
	}
	request := func(method, ticket, byteRange string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, ticket, nil)
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		req.RemoteAddr = "192.0.2.33:54321"
		r := newMediaDeadlineRecorder()
		router.ServeHTTP(r, req)
		return r.ResponseRecorder
	}
	assertRange := func(ticket string, want []byte) {
		t.Helper()
		rec := request(http.MethodGet, ticket, "bytes=24-255")
		if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), want[24:256]) {
			t.Fatalf("checked range uses the wrong representation: code=%d range=%q", rec.Code, rec.Header().Get("Content-Range"))
		}
		if got := request(http.MethodGet, ticket, "bytes=987654321-"); got.Code != http.StatusRequestedRangeNotSatisfiable || got.Header().Get("Content-Range") == "" {
			t.Fatalf("invalid range status=%d", got.Code)
		}
	}
	old := issue()
	assertRange(old, original)
	if err := os.WriteFile(published, variant, 0600); err != nil {
		t.Fatal(err)
	}
	assertRange(old, original) // a new derivative must never change old range coordinates
	fast := issue()            // old share ID can issue a new fast representation
	assertRange(fast, variant)
	if rec := request(http.MethodGet, fast, "bytes=0-8,20-25"); rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("multipart variant range must be rejected: %d", rec.Code)
	}
	if rec := request(http.MethodHead, fast, ""); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD on pinned representation code=%d body=%d", rec.Code, rec.Body.Len())
	}
	t.Run("shared slot saturation is isolated without changing representation", func(t *testing.T) {
		for len(contentMediaReadSlots) < cap(contentMediaReadSlots) {
			contentMediaReadSlots <- struct{}{}
		}
		t.Cleanup(func() {
			for len(contentMediaReadSlots) > 0 {
				<-contentMediaReadSlots
			}
		})
		rec := request(http.MethodGet, fast, "bytes=24-255")
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || rec.Body.Len() != 0 {
			t.Fatalf("slot saturation must not stream or silently fall back: %d", rec.Code)
		}
	})
	t.Run("slow writes retain the idle deadline and release their slot", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, fast, nil)
		req.RemoteAddr = "192.0.2.35:54321"
		w := newMediaDeadlineRecorder()
		w.failWrite = true
		before := len(contentMediaReadSlots)
		router.ServeHTTP(w, req)
		if len(w.deadlines) == 0 || w.deadlines[0].IsZero() || time.Until(w.deadlines[0]) > 31*time.Second ||
			w.wroteWithoutDeadline || w.deadlines[len(w.deadlines)-1].IsZero() || len(contentMediaReadSlots) != before {
			t.Fatalf("write deadline/slot not preserved: %v", w.deadlines)
		}
	})
	assertRange(fast, variant)
	// A rollout switch affects new tickets, never the bytes of an open range.
	t.Setenv("CONTENT_VIDEO_FASTSTART_ENABLED", "false")
	assertRange(issue(), original)
	assertRange(fast, variant)
	// Verify no silent fallback on loss of an already issued derivative.
	if err := os.Rename(published, filepath.Join(dir, "fixture-removed.mp4")); err != nil {
		t.Fatal(err)
	}
	if got := request(http.MethodGet, fast, "bytes=24-255"); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("lost derivative cannot fall back under an old ticket; status=%d", got.Code)
	}
	assertRange(issue(), original)
	assertRange(old, original)
	*actor = 7
	if rec := projectNoteRequest(t, router, http.MethodPost, "/api/v1/miniprogram/project-notes/shares/"+share.ID+"/revoke", nil); rec.Code != http.StatusOK {
		t.Fatalf("revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
	for _, ticket := range []string{old, fast} {
		if got := request(http.MethodGet, ticket, "bytes=24-255"); got.Code != http.StatusNotFound {
			t.Fatalf("revoked share returned media bytes under a pinned grant: %d", got.Code)
		}
	}
}

func waitFastStartFile(t *testing.T, path string) []byte {
	t.Helper()
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		if data, err := os.ReadFile(path); err == nil {
			return data
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("asynchronous fast-start output missing: %s", filepath.Base(path))
	return nil
}

func TestFastStartWorkerRelocatesAndKeepsPictureSoundAndTimestamps(t *testing.T) {
	original, reference, tool := sharedFastStartFixture(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONTENT_VIDEO_FASTSTART_ENABLED", "true")
	t.Setenv("CONTENT_VIDEO_FASTSTART_DIR", dir)
	t.Setenv("CONTENT_VIDEO_FASTSTART_TOOL", tool)
	before, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	wantFast, err := os.ReadFile(reference)
	if err != nil {
		t.Fatal(err)
	}
	asset := tracking.Asset{ID: strings.Repeat("m", 32), MIME: "video/mp4", Kind: "video"}
	digest := sha256.Sum256(before)
	tenant := "test-faststart-tenant"
	target := fastStartVideoPath(dir, tenant, asset.ID)
	prepareFastStartVideo(tenant, asset, original, int64(len(before)), hex.EncodeToString(digest[:]))
	got := waitFastStartFile(t, target)
	if !bytes.Equal(got, wantFast) {
		t.Fatal("worker output differs from the verified MP4 relocation")
	}
	after, err := os.ReadFile(original)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("original video changed: %v", err)
	}
	fprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Fatal("ffprobe is required for the synthetic media validation: ", err)
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal("ffmpeg is required for full frame-hash validation: ", err)
	}
	probe := func(tool string, args ...string) []byte {
		t.Helper()
		result, err := exec.CommandContext(t.Context(), tool, args...).Output()
		if err != nil {
			t.Fatalf("valid synthetic video must remain playable: %v", err)
		}
		return result
	}
	ffprobe := func(path string) []byte {
		return probe(fprobe, "-v", "error", "-show_packets", "-show_streams", "-show_data_hash", "sha256",
			"-show_entries", "stream=index,codec_name,time_base,start_pts,duration_ts,nb_frames:packet=stream_index,pts,dts,duration,size,data_hash",
			"-of", "json", path)
	}
	if !bytes.Equal(ffprobe(original), ffprobe(target)) {
		t.Fatal("packet payload or a/v timing changed")
	}
	for _, stream := range []string{"0:v:0", "0:a:0"} {
		decoded := func(path string) []byte {
			return probe(ff, "-v", "error", "-i", path, "-map", stream, "-f", "framemd5", "-")
		}
		if !bytes.Equal(decoded(original), decoded(target)) {
			t.Fatalf("decoded %s samples changed", stream)
		}
	}
	// A second optimization of the already-front-loaded object must do nothing,
	// even while the feature is enabled.
	readyHash := sha256.Sum256(got)
	present := filepath.Join(t.TempDir(), "must-not-exist.mp4")
	already, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer already.Close()
	if err := contentstorage.GenerateVideoFastStart(t.Context(), tool, already, int64(len(got)), hex.EncodeToString(readyHash[:]), present); !errors.Is(err, contentstorage.ErrVideoFastStartIneligible) {
		t.Fatalf("already-fast original must not generate another object: %v", err)
	}
	if _, err := os.Lstat(present); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("already-fast file unexpectedly generated output: %v", err)
	}
}

func TestFastStartWorkerRejectsUnsupportedOrChangedOriginals(t *testing.T) {
	original, _, tool := sharedFastStartFixture(t)
	data, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		input  []byte
		length int64
		digest [sha256.Size]byte
		want   error
	}{
		{"bad header", []byte("invalid local media fixture"), 27, sha256.Sum256([]byte("invalid local media fixture")), contentstorage.ErrVideoFastStartIneligible},
		{"truncated", data[:len(data)-32], int64(len(data) - 32), sha256.Sum256(data[:len(data)-32]), contentstorage.ErrVideoFastStartIneligible},
		{"source fingerprint mismatch", data, int64(len(data)), sha256.Sum256([]byte("other source")), contentstorage.ErrIntegrity},
		{"oversize", data, contentstorage.VideoFastStartMaxBytes + 1, sha256.Sum256(data), contentstorage.ErrVideoFastStartIneligible},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "source.mp4")
			dst := filepath.Join(dir, "output.mp4")
			if err := os.WriteFile(src, test.input, 0600); err != nil {
				t.Fatal(err)
			}
			fd, err := os.Open(src)
			if err != nil {
				t.Fatal(err)
			}
			defer fd.Close()
			if err := contentstorage.GenerateVideoFastStart(t.Context(), tool, fd, test.length, hex.EncodeToString(test.digest[:]), dst); !errors.Is(err, test.want) {
				t.Fatalf("wanted %v, got %v", test.want, err)
			}
			if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unsupported original generated bytes: %v", err)
			}
		})
	}
}
