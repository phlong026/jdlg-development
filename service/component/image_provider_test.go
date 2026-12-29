package component

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"service/config"

	cos "github.com/tencentyun/cos-go-sdk-v5"
)

func TestImageProviderDoesNotReplayRedirectOrLoseCancellation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/generate" {
			http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	req := &HTTPRequest{Method: http.MethodPost, URL: server.URL + "/generate", Body: map[string]string{"model": "gpt-image-2.5-web"}}
	task := CreateAITaskContext("redirect", 1, "ai_draw", drawTestConfig(server.URL, "generate"), nil, nil, "villa", "", nil)
	defer task.Cancel()
	tracked, finish, err := beginImageAttempt(task, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	resp := DoHTTPRequest(tracked, req)
	finish(false, resp.Error)
	if resp.StatusCode != http.StatusTemporaryRedirect || calls.Load() != 1 {
		t.Errorf("redirect replayed generation, calls=%d status=%d", calls.Load(), resp.StatusCode)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _, err = (&RequestPool{}).executeSingleImageRequest(&AITaskContext{ctx: ctx, TaskType: "ai_draw"}, req)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancellation lost: %v", err)
	}
}

func TestImageProviderUsesPixelsForWebAndSunburst(t *testing.T) {
	for _, tc := range []struct{ model, canvas, want string }{
		{"gpt-image-2.5-web", "4:3", "2048x1536"},
		{"gpt-image-2.5-web", "3:4", "1536x2048"},
		{"gpt-image-2.5-web", "5:4", "2000x1600"},
		{"gpt-image-2.6-sunburst", "source", "2048x1536"},
	} {
		task := &AITaskContext{TaskType: "ai_draw", Prompt: "villa", ImageURL: "https://images.example.test/source.png",
			APIConfig: &AIAPIConfigData{ProviderCode: "gpt-image-2-vip", APIEndpoint: laoZhangImageGenerationEndpoint, BodyTemplate: getLaoZhangGPTImageDrawBodyTemplate(tc.model, "high", true)},
			Payload:   map[string]interface{}{"quality": "hd", "canvas": tc.canvas, "source_width": 1200, "source_height": 900, "model": "wrong", "tools": []string{"googleSearch"}, "n": 3}}
		body, err := (&RequestPool{}).buildRequestBody(task)
		if err != nil || body["size"] != tc.want || body["model"] != tc.model || body["tools"] != nil || body["n"] != float64(1) {
			t.Errorf("%s %s body=%v err=%v", tc.model, tc.canvas, body, err)
		}
		if timeout := resolveAIRequestTimeout(task); timeout < 300*time.Second {
			t.Errorf("image timeout=%v", timeout)
		}
	}
}

func TestImageProviderNanoBananaUsesNativeSizeAndTracksEndpoint(t *testing.T) {
	for _, model := range []string{"gemini-nano-banana-2.1", "gemini-nano-banana-3"} {
		task := &AITaskContext{TaskType: "ai_draw", Prompt: "render", APIConfig: &AIAPIConfigData{ProviderCode: "laozhang", ProtocolType: "gemini_sync", APIEndpoint: "https://api2.laozhang.ai/v1beta/models/" + model + ":generateContent", BodyTemplate: getGeminiDrawBodyTemplate(false)},
			Payload: map[string]interface{}{"quality": "uhd", "canvas": "4:5", "model": "wrong", "tools": []string{"googleSearch"}, "generationConfig": map[string]interface{}{"candidateCount": 3}}}
		body, err := (&RequestPool{}).buildRequestBody(task)
		if err != nil {
			t.Fatal(err)
		}
		used, _ := resolveExecutionMeta(task, body)
		_, _, _, _, aspect, size, extra := summarizeGeminiRequestBody(body)
		if used != model || aspect != "4:5" || size != "4K" || body["model"] != nil || body["tools"] != nil || len(extra) > 0 || body["generationConfig"].(map[string]interface{})["candidateCount"] != nil {
			t.Errorf("%s used=%s body=%v", model, used, body)
		}
		if timeout := resolveAIRequestTimeout(task); timeout <= 300*time.Second {
			t.Errorf("4K timeout=%v", timeout)
		}
	}
}

func TestImageProviderFindsImageAfterTextAndThought(t *testing.T) {
	for _, key := range []string{"inlineData", "inline_data"} {
		response := map[string]interface{}{"candidates": []interface{}{map[string]interface{}{"content": map[string]interface{}{"parts": []interface{}{
			map[string]interface{}{"text": "description"},
			map[string]interface{}{"thought": true, "inlineData": map[string]interface{}{"data": "draft"}},
			map[string]interface{}{key: map[string]interface{}{"data": "final", "mime_type": "image/jpeg"}},
		}}}}}
		if data, format := extractBase64ImageFromResponse(response); data != "final" || format != "jpeg" {
			t.Errorf("%s data=%q format=%q", key, data, format)
		}
	}
}

func TestImageProviderRetriesOnlySameStoredObject(t *testing.T) {
	png := agentDrawPNG(t, 42)
	var calls atomic.Int32
	var key string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		n := calls.Add(1)
		if n == 1 {
			key = r.URL.Path
		}
		if r.Method != "PUT" || !strings.Contains(r.URL.Path, "_raw.") || r.URL.Path != key || !bytes.Equal(body, png) || err != nil {
			t.Errorf("unexpected upload %s %q length=%d err=%v", r.Method, r.URL.Path, len(body), err)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	client := cos.NewClient(&cos.BaseURL{BucketURL: u}, server.Client())
	client.Conf.EnableCRC = false
	pool := &RequestPool{cosClient: client, cfg: &config.Config{COS: config.COSConfig{Domain: server.URL}}}
	task := CreateAITaskContext("retry-test", 1, "ai_draw", nil, nil, nil, "", "", nil)
	defer task.Cancel()
	_, _, err := pool.saveResultToOSS(task, nil, map[string]interface{}{"data": []interface{}{map[string]interface{}{"b64_json": base64.StdEncoding.EncodeToString(png)}}})
	if err == nil || calls.Load() != 2 {
		t.Fatalf("COS PUT calls=%d err=%v", calls.Load(), err)
	}
}

func TestImageProviderWebEditsSubmitOnlyMultipartOnce(t *testing.T) {
	source := agentDrawPNG(t, 41)
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/images/edits" || r.Method != "POST" || r.ParseMultipartForm(1<<20) != nil {
			t.Errorf("edit path/content type wrong: %s %s", r.URL.Path, r.Header.Get("Content-Type"))
			w.WriteHeader(400)
			return
		}
		defer r.MultipartForm.RemoveAll()
		files := r.MultipartForm.File["image[]"]
		if len(files) != 1 || r.FormValue("size") != "2048x1536" || r.FormValue("quality") != "" || r.FormValue("model") != "gpt-image-2.5-web" || r.FormValue("n") != "1" {
			t.Errorf("invalid edit form: %v", r.MultipartForm.Value)
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer s.Close()
	pool := &RequestPool{AgentHTTPClient: &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" {
			t.Errorf("unsafe reference download")
		}
		return agentDrawHTTPResponse(200, source), nil
	})}}
	task := CreateAITaskContext("edit", 1, "ai_draw", &AIAPIConfigData{ProviderCode: "gpt-image-2-web", Method: "POST", Headers: `{"Content-Type":"application/json"}`, APIEndpoint: s.URL + "/v1/images/generations", BodyTemplate: getLaoZhangGPTImageDrawBodyTemplate("gpt-image-2.5-web", "high", true)}, nil, map[string]interface{}{"quality": "hd", "canvas": "4:3"}, "villa", "https://images.example.test/source.png", nil)
	defer task.Cancel()
	_, _, _, _, endpoint, err := pool.executeImageTaskAttempt(task, 1)
	if calls.Load() != 1 || err == nil || !strings.HasSuffix(endpoint, "/v1/images/edits") {
		t.Fatalf("calls=%d endpoint=%s err=%v", calls.Load(), endpoint, err)
	}
}

func TestImageProviderNanoBananaOrderedReferencesAndOneOutput(t *testing.T) {
	source, style := agentDrawPNG(t, 21), agentDrawPNG(t, 42)
	pool := &RequestPool{AgentHTTPClient: &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Method != "GET" {
			t.Fatal("reference request contained gateway credentials")
		}
		switch r.URL.Path {
		case "/main.png":
			return agentDrawHTTPResponse(200, source), nil
		case "/style.png":
			return agentDrawHTTPResponse(200, style), nil
		default:
			return agentDrawHTTPResponse(404, nil), nil
		}
	})}}
	cfg := &AIAPIConfigData{ProviderCode: "laozhang", ProtocolType: "gemini_sync", APIEndpoint: "https://api2.laozhang.ai/v1beta/models/gemini-nano-banana-3:generateContent", BodyTemplate: getGeminiDrawBodyTemplate(true)}
	refs := []string{"https://images.example.test/main.png", "https://images.example.test/style.png"}
	task := CreateAITaskContext("nano-edit", 1, "ai_draw", cfg, nil, map[string]interface{}{"quality": "uhd", "canvas": "source", "source_width": 800, "source_height": 1000}, "画四个版本", "", refs)
	defer task.Cancel()
	body, err := pool.buildRequestBody(task)
	if err != nil {
		t.Fatal(err)
	}
	parts := body["contents"].([]interface{})[0].(map[string]interface{})["parts"].([]interface{})
	_, _, _, _, aspect, size, _ := summarizeGeminiRequestBody(body)
	prompt, _ := parts[0].(map[string]interface{})["text"].(string)
	if len(parts) != 3 || aspect != "4:5" || size != "4K" || !strings.Contains(prompt, "仅输出一张") {
		t.Errorf("parts=%d aspect=%s size=%s prompt=%q", len(parts), aspect, size, prompt)
	}
	for i, want := range [][]byte{source, style} {
		inline := parts[i+1].(map[string]interface{})["inline_data"].(map[string]interface{})
		if inline["data"] != base64.StdEncoding.EncodeToString(want) || inline["mime_type"] != "image/png" {
			t.Errorf("reference %d missing or malformed", i)
		}
	}
	task.ImageURLs[1] = "https://images.example.test/missing.png"
	if _, err := pool.buildRequestBody(task); err == nil {
		t.Error("missing reference must prevent generation")
	}
	task.ImageURLs = []string{"https://127.0.0.1/main.png"}
	if _, err := pool.buildRequestBody(task); err == nil {
		t.Error("private network URL must not be fetched")
	}
}

func TestImageProviderUntrackedPOSTKeepsRedirectBehavior(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/first" {
			http.Redirect(w, r, "/second", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	r := DoHTTPRequest(context.Background(), &HTTPRequest{Method: "POST", URL: srv.URL + "/first", Body: "test"})
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("unrelated POST redirect behavior changed: %d", r.StatusCode)
	}
}

func TestImageProviderReceiptFencesDuplicateAndCapturesRefusal(t *testing.T) {
	var sent atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		w.Header().Set("X-Oneapi-Request-Id", "request-123")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"rate_limit_exceeded"}}`))
	}))
	defer s.Close()
	task := CreateAITaskContext("receipt", 1, "ai_draw", drawTestConfig(s.URL, "generate"), nil, map[string]interface{}{"quality": "hd", "canvas": "4:3"}, "villa", "", nil)
	defer task.Cancel()
	ctx, finish, err := beginImageAttempt(task, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	task.ctx = ctx
	pool := &RequestPool{}
	_, _, _, _, _, err = pool.executeImageTaskAttempt(task, 1)
	finish(false, err)
	receipt := currentImageReceipt(ctx)
	if !isImageCapacityRejection(err) || !receipt.sent || receipt.row.HTTPStatus != 429 || receipt.row.RequestID != "request-123" || receipt.row.RequestedSize != "2048x1536" || receipt.row.State != "unbilled" {
		t.Fatalf("receipt=%+v err=%v", receipt.row, err)
	}
	_, _, _, _, _, err = pool.executeImageTaskAttempt(task, 1)
	if err == nil || isImageCapacityRejection(err) || sent.Load() != 1 {
		t.Fatalf("unexpected duplicate dispatch or fallback, calls=%d err=%v", sent.Load(), err)
	}
}

func TestImageProviderRejectsInvalidImageBeforeCOS(t *testing.T) {
	var writes atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writes.Add(1); w.WriteHeader(200) }))
	defer s.Close()
	u, _ := url.Parse(s.URL)
	client := cos.NewClient(&cos.BaseURL{BucketURL: u}, s.Client())
	client.Conf.EnableCRC = false
	pool := &RequestPool{cosClient: client, cfg: &config.Config{COS: config.COSConfig{Domain: s.URL}}}
	task := CreateAITaskContext("invalid", 1, "ai_draw", drawTestConfig(s.URL, "generate"), nil, nil, "villa", "", nil)
	defer task.Cancel()
	_, _, _, err := pool.processImageHTTPResponse(task, &HTTPResponse{StatusCode: 200, Body: []byte(`{"data":[{"b64_json":"YQ=="}]}`)})
	if err == nil || isImageCapacityRejection(err) || writes.Load() != 0 {
		t.Fatalf("invalid image stored or retried: writes=%d err=%v", writes.Load(), err)
	}
}

func TestImageProviderRejectsUpscaled4KBeforePadding(t *testing.T) {
	var writes atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writes.Add(1); w.WriteHeader(200) }))
	defer s.Close()
	u, _ := url.Parse(s.URL)
	client := cos.NewClient(&cos.BaseURL{BucketURL: u}, s.Client())
	client.Conf.EnableCRC = false
	pool := &RequestPool{cosClient: client, cfg: &config.Config{COS: config.COSConfig{Domain: s.URL}}}
	small := agentDrawPNG(t, 54)
	for _, model := range []string{nanoBanana21, nanoBanana3} {
		cfg := (&AITaskProcessor{}).imageConfigFor(model, true)
		task := CreateAITaskContext("small-4k", 1, "ai_draw", cfg, nil, map[string]interface{}{"canvas": "source", "source_width": 3840, "source_height": 2160, "quality": "uhd"}, "villa", "https://images.example.test/main.png", nil)
		_, _, err := pool.saveResultToOSS(task, small, map[string]interface{}{})
		task.Cancel()
		if err == nil || isImageCapacityRejection(err) || writes.Load() != 0 {
			t.Errorf("%s upscaled or stored undersized image, writes=%d err=%v", model, writes.Load(), err)
		}
	}
}

func TestImageProviderNative4KChecksBothDimensionsAndPixelCount(t *testing.T) {
	header := agentDrawPNG(t, 44)[:33]
	for _, tc := range []struct {
		model, quality string
		w, h           uint32
		ok             bool
	}{
		{nanoBanana21, "uhd", 5504, 3072, true},
		{nanoBanana3, "4K", 3060, 5440, true},
		{nanoBanana3, "4K", 4096, 4096, true},
		{nanoBanana3, "4K", 4096, 1024, false},
		{nanoBanana21, "4K", 3200, 3200, false},
		{nanoBanana3, "hd", 2048, 2048, true},
		{sunburst26, "uhd", 2880, 2880, true},
	} {
		// DecodeConfig only reads the PNG IHDR chunk. Keep these routing
		// checks cheap without allocating seven large pixel buffers.
		binary.BigEndian.PutUint32(header[16:20], tc.w)
		binary.BigEndian.PutUint32(header[20:24], tc.h)
		binary.BigEndian.PutUint32(header[29:33], crc32.ChecksumIEEE(header[12:29]))
		task := &AITaskContext{TaskType: "ai_draw", APIConfig: (&AITaskProcessor{}).imageConfigFor(tc.model, false), Payload: map[string]interface{}{"quality": tc.quality}}
		if err := validateNanoBanana4K(task, header); (err == nil) != tc.ok {
			t.Errorf("%s %s %dx%d: %v", tc.model, tc.quality, tc.w, tc.h, err)
		}
	}
}

func TestImageProviderRefusesPrivateResultURL(t *testing.T) {
	var fetches atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer s.Close()
	u, _ := url.Parse(s.URL)
	pool := &RequestPool{cfg: &config.Config{}, cosClient: cos.NewClient(&cos.BaseURL{BucketURL: u}, s.Client())}
	task := CreateAITaskContext("result-url", 1, "ai_draw", drawTestConfig(s.URL, "first"), nil, nil, "test", "", nil)
	defer task.Cancel()
	_, _, err := pool.saveResultToOSS(task, nil, map[string]interface{}{"data": []interface{}{map[string]interface{}{"url": s.URL + "/image.png"}}})
	if err == nil || fetches.Load() != 0 {
		t.Fatal("private network result URL must be rejected before download")
	}
}

func isImageCapacityRejection(err error) bool {
	var capacity imageCapacityError
	return errors.As(err, &capacity) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)
}

func TestImageProviderWebEditReceiptSurvivesReferenceDownload(t *testing.T) {
	source := agentDrawPNG(t, 42)
	var posts, downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/edits" || r.Method != http.MethodPost {
			t.Errorf("unexpected generation %s %s", r.Method, r.URL.Path)
		}
		posts.Add(1)
		w.Header().Set("X-Request-Id", "edit-refusal")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
	}))
	defer server.Close()
	for _, count := range []int{1, 3} {
		var receipt *imageReceipt
		pool := &RequestPool{AgentHTTPClient: &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
				t.Error("unexpected credentials or method")
			}
			downloads.Add(1)
			if count == 1 {
				receipt = currentImageReceipt(r.Context())
				if receipt == nil || receipt.sent {
					t.Error("single-slot reference must carry an unsent receipt")
				}
			}
			return agentDrawHTTPResponse(http.StatusOK, source), nil
		})}}
		cfg := drawTestConfig(server.URL, "v1/images/generations")
		cfg.BodyTemplate = getLaoZhangGPTImageDrawBodyTemplate("gpt-image-2.5-web", "", true)
		task := CreateAITaskContext("tracked-reference", 1, "ai_draw", cfg, nil, map[string]any{"quality": "hd", "canvas": "4:3", "generate_count": count}, "fixture", "https://reference.example.test/source.png", nil)
		result := pool.executeAITask(task)
		task.Cancel()
		if result.Success || result.ImagePending || downloads.Swap(0) != 1 || posts.Swap(0) != int32(count) {
			t.Errorf("expected one download and %d rejected submissions", count)
		}
		if count == 1 && (receipt == nil || !receipt.sent || receipt.row.State != "unbilled" || receipt.row.RequestID != "edit-refusal") {
			t.Error("missing single-slot refusal receipt")
		}
	}
}
