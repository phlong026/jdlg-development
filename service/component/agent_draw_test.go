package component

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"hash/crc64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
	"service/model"
)

type agentDrawRoundTrip func(*http.Request) (*http.Response, error)

func (f agentDrawRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type agentDrawResolverFunc func(context.Context, string, int64) ([]PrivateReferenceImage, error)

func (f agentDrawResolverFunc) Resolve(ctx context.Context, no string, userID int64) ([]PrivateReferenceImage, error) {
	return f(ctx, no, userID)
}

type agentDrawStored struct {
	key, mime string
	data      []byte
}
type agentDrawMemoryStorage struct {
	objects []agentDrawStored
	fail    int
}

func (s *agentDrawMemoryStorage) Put(_ context.Context, key, mime string, data []byte) error {
	s.objects = append(s.objects, agentDrawStored{key: key, mime: mime, data: append([]byte(nil), data...)})
	if s.fail == len(s.objects) {
		return errors.New("private storage credential must not escape")
	}
	return nil
}

func agentDrawPNG(t *testing.T, shade uint8) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			im.Set(x, y, color.RGBA{R: shade, G: uint8(x), B: uint8(y), A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, im); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func agentDrawSizedPNG(t *testing.T, width, height int, shade uint8) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			im.Set(x, y, color.RGBA{R: shade, G: uint8(x), B: uint8(y), A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, im); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func agentDrawSizedJPEG(t *testing.T, width, height int, shade uint8) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			im.Set(x, y, color.RGBA{R: shade, G: uint8(x), B: uint8(y), A: 255})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, im, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func agentDrawFixture(t *testing.T) (*RequestPool, *AITaskContext, *agentDrawMemoryStorage) {
	t.Helper()
	runID := int64(71)
	executionID := "tool_" + strings.Repeat("a", 64)
	no := model.AgentDrawTaskNo(executionID)
	bound := &model.AIDrawTask{AITask: model.AITask{TaskNo: no, UserID: 42, Scene: "ai_draw_single", Status: "processing"}, AgentRunID: &runID, ExecutionID: executionID, DispatchState: "queued", RequestedCount: 1}
	task := CreateAITaskContext(no, 42, "ai_draw", &AIAPIConfigData{TaskType: "ai_draw", ProviderCode: "gpt-image-2-vip", ProtocolType: "openai_image_sync", APIEndpoint: "https://images.example.test/v1/images/generations", Method: "POST", APIKey: "test-credential", APIKeyLocation: "header_bearer", BodyTemplate: `{"model":"test-image-model","prompt":"{{prompt}}","size":"{{image_size}}","n":1}`}, nil, map[string]interface{}{}, "private building prompt", "", nil)
	t.Cleanup(task.Cancel)
	task.agentTask = bound
	task.agentDispatch = func(context.Context) error { return nil }
	storage := &agentDrawMemoryStorage{}
	cfg := &config.Config{}
	cfg.COS.Prefix = "tenant/assets"
	preview := agentDrawPNG(t, 170)
	p := &RequestPool{cfg: cfg, AgentStorage: storage, AgentWatermark: func([]byte) ([]byte, error) { return preview, nil }}
	return p, task, storage
}

func agentDrawHTTPResponse(status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}
}
func agentDrawImageResponse(data []byte) []byte {
	body, _ := json.Marshal(map[string]interface{}{"data": []interface{}{map[string]interface{}{"b64_json": base64.StdEncoding.EncodeToString(data)}}})
	return body
}

func TestAgentDrawPrivateReferenceAtDequeue(t *testing.T) {
	for _, protocol := range []string{"openai", "gemini"} {
		t.Run(protocol, func(t *testing.T) {
			p, task, storage := agentDrawFixture(t)
			input := agentDrawPNG(t, 40)
			output := agentDrawPNG(t, 90)
			task.Payload = map[string]interface{}{"agent_reference_attachment_ids": []interface{}{"att_private"}, "agent_billing": map[string]interface{}{"stones": 900}, "private_field": "should-not-forward", "image": "https://evil.test/private", "generate_count": float64(1)}
			if protocol == "gemini" {
				task.APIConfig.ProtocolType = "gemini_sync"
				task.APIConfig.APIEndpoint = "https://images.example.test/v1beta/models/gemini-image:generateContent"
				task.APIConfig.BodyTemplate = getGeminiDrawBodyTemplate(true)
			}
			resolved, dispatched, requests := 0, 0, 0
			task.privateResolver = agentDrawResolverFunc(func(_ context.Context, no string, userID int64) ([]PrivateReferenceImage, error) {
				resolved++
				if no != task.TaskNo || userID != 42 {
					t.Fatal("private resolver received wrong ownership")
				}
				return []PrivateReferenceImage{{MIMEType: "image/png", Data: input}}, nil
			})
			task.agentDispatch = func(context.Context) error {
				if resolved != 1 {
					t.Fatal("dispatch preceded reference validation")
				}
				dispatched++
				return nil
			}
			p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				if dispatched != 1 {
					t.Fatal("HTTP preceded dispatch fence")
				}
				body, _ := io.ReadAll(r.Body)
				for _, forbidden := range []string{"att_private", "agent_", "private_field", "evil.test", "stones"} {
					if bytes.Contains(body, []byte(forbidden)) {
						t.Fatalf("provider received internal metadata %q", forbidden)
					}
				}
				var parsed map[string]interface{}
				if json.Unmarshal(body, &parsed) != nil {
					t.Fatal("invalid provider JSON")
				}
				if protocol == "openai" {
					if parsed["image"] != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(input) {
						t.Fatal("incorrect image data URL")
					}
				} else {
					parts := parsed["contents"].([]interface{})[0].(map[string]interface{})["parts"].([]interface{})
					if len(parts) != 2 {
						t.Fatalf("parts=%d", len(parts))
					}
					inline := parts[1].(map[string]interface{})["inline_data"].(map[string]interface{})
					if inline["mime_type"] != "image/png" || inline["data"] != base64.StdEncoding.EncodeToString(input) {
						t.Fatal("Gemini MIME/base64 mismatch")
					}
				}
				return agentDrawHTTPResponse(200, agentDrawImageResponse(output)), nil
			})}
			p.running = true
			p.taskQueue = make(chan *aiTaskWrapper, 1)
			if err := p.SubmitAITask(task, nil); err != nil {
				t.Fatal(err)
			}
			if resolved != 0 || requests != 0 {
				t.Fatal("private bytes materialized before dequeue")
			}
			queued := <-p.taskQueue
			result := p.executeAITask(queued.taskCtx)
			if !result.Success || result.AgentOutcome != "success" || result.PreDispatchFailure || resolved != 1 || requests != 1 {
				t.Fatalf("execution failed: %+v", result)
			}
			if len(result.AgentManifest.Images) != 1 || len(storage.objects) < 2 || task.agentImages != nil {
				t.Fatal("missing private output or retained input bytes")
			}
			entry := result.AgentManifest.Images[0]
			if entry.Raw.MIMEType != "image/png" || entry.Preview == nil || entry.Raw.SHA256 == entry.Preview.SHA256 {
				t.Fatal("raw/preview manifest mismatch")
			}
			for _, obj := range storage.objects {
				if !strings.HasPrefix(obj.key, "tenant/assets/agent/results/42/"+task.TaskNo+"/") {
					t.Fatal("wrong output namespace")
				}
			}
			if result.ResultURL != "" || len(result.ResultURLs) > 0 {
				t.Fatal("private result leaked public URL")
			}
		})
	}
}

func TestAgentDrawCountsInternalReferencesAsPrivateImages(t *testing.T) {
	p, task, _ := agentDrawFixture(t)
	inputs := [][]byte{agentDrawPNG(t, 18), agentDrawPNG(t, 43)}
	task.Payload["agent_reference_objects"] = []interface{}{map[string]interface{}{"object_key": "a"}, map[string]interface{}{"object_key": "b"}}
	calls := 0
	task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
		calls++
		return []PrivateReferenceImage{{MIMEType: "image/png", Data: inputs[0]}, {MIMEType: "image/png", Data: inputs[1]}}, nil
	})
	if err := p.materializeAgentReferences(task); err != nil || calls != 1 || len(task.agentImages) != 2 {
		t.Fatalf("internal references not materialized: %v calls=%d images=%d", err, calls, len(task.agentImages))
	}
	// The resolver must return exactly what the stored request names.
	task.agentImages = nil
	task.Payload["agent_reference_objects"] = append(task.Payload["agent_reference_objects"].([]interface{}), map[string]interface{}{"object_key": "c"})
	if err := p.materializeAgentReferences(task); err == nil {
		t.Fatal("a count mismatch was not refused")
	}
	if agentReferenceCount(map[string]interface{}{}) != 0 || agentReferenceCount(task.Payload) != 3 ||
		agentReferenceCount(map[string]interface{}{"agent_reference_attachment_ids": []string{"a", "b"}, "agent_source_artifact_id": "s"}) != 3 ||
		agentReferenceCount(map[string]interface{}{"agent_reference_attachment_ids": []interface{}{"a"}, "agent_reference_objects": []interface{}{}}) != 1 {
		t.Fatal("reference count does not follow the stored request")
	}
}

func TestAgentDrawTargetReferenceIndexControlsCropAndColorPlanOverlay(t *testing.T) {
	p, task, storage := agentDrawFixture(t)
	source := agentDrawSizedPNG(t, 8, 6, 10)
	lineArt := agentDrawSizedPNG(t, 24, 18, 240)
	task.Payload = map[string]interface{}{
		"agent_reference_objects":      []interface{}{map[string]interface{}{"object_key": "source"}, map[string]interface{}{"object_key": "plan"}},
		"agent_target_reference_index": 1,
		"agent_purpose":                "color_plan",
		"agent_crop_box":               map[string]interface{}{"x": 25.0, "y": 25.0, "width": 50.0, "height": 50.0},
	}
	task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
		return []PrivateReferenceImage{{MIMEType: "image/png", Data: source}, {MIMEType: "image/png", Data: lineArt}}, nil
	})
	if err := p.materializeAgentReferences(task); err != nil {
		t.Fatal(err)
	}
	if first, _, err := image.Decode(bytes.NewReader(task.agentImages[0].Data)); err != nil || first.Bounds().Dx() != 8 || first.Bounds().Dy() != 6 {
		t.Fatalf("source image was cropped instead of target: %v", err)
	}
	if target, _, err := image.Decode(bytes.NewReader(task.agentImages[1].Data)); err != nil || target.Bounds().Dx() != 12 || target.Bounds().Dy() != 9 {
		t.Fatalf("target crop was not applied: %v", err)
	}

	// Execute with a fresh target page (no crop): the final colour plan must
	// take its dimensions from the indexed line-art page, not a preceding source.
	p, task, storage = agentDrawFixture(t)
	task.Payload = map[string]interface{}{
		"agent_reference_objects":      []interface{}{map[string]interface{}{"object_key": "source"}, map[string]interface{}{"object_key": "plan"}},
		"agent_target_reference_index": 1,
		"agent_purpose":                "color_plan",
	}
	task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
		return []PrivateReferenceImage{{MIMEType: "image/png", Data: source}, {MIMEType: "image/png", Data: lineArt}}, nil
	})
	p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) {
		return agentDrawHTTPResponse(http.StatusOK, agentDrawImageResponse(agentDrawSizedPNG(t, 3, 2, 80))), nil
	})}
	result := p.executeAgentDrawTask(task)
	if !result.Success || len(storage.objects) == 0 {
		t.Fatalf("color plan execution failed: %+v", result)
	}
	final, _, err := image.Decode(bytes.NewReader(storage.objects[0].data))
	if err != nil || final.Bounds().Dx() != 24 || final.Bounds().Dy() != 18 {
		t.Fatalf("colour layer was not composed onto target line art: %v", err)
	}
}

func TestAgentDrawCropChangesDerivedReferenceMIMEToPNG(t *testing.T) {
	p, task, _ := agentDrawFixture(t)
	task.Payload = map[string]interface{}{
		"agent_reference_objects":      []interface{}{map[string]interface{}{"object_key": "room"}},
		"agent_target_reference_index": 0,
		"agent_crop_box":               map[string]interface{}{"x": 25.0, "y": 25.0, "width": 50.0, "height": 50.0},
	}
	task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
		return []PrivateReferenceImage{{MIMEType: "image/jpeg", Data: agentDrawSizedJPEG(t, 20, 16, 80)}}, nil
	})
	if err := p.materializeAgentReferences(task); err != nil {
		t.Fatal(err)
	}
	if got := task.agentImages[0].MIMEType; got != "image/png" {
		t.Fatalf("cropped PNG retained stale MIME %q", got)
	}
	if contentType, _, err := validateAgentDrawImage(task.agentImages[0].Data); err != nil || contentType != task.agentImages[0].MIMEType {
		t.Fatalf("cropped image MIME does not match bytes: type=%q err=%v", contentType, err)
	}
}

func TestAgentDrawLaoZhangUsesPrivateMultipartForReferenceImages(t *testing.T) {
	for _, modelID := range []string{"gpt-image-2.5-sunburst-vip", "gpt-image-2.6-web"} {
		t.Run(modelID, func(t *testing.T) {
			pool, task, _ := agentDrawFixture(t)
			task.APIConfig.APIEndpoint = "https://api2.laozhang.ai/v1/images/generations"
			task.APIConfig.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(modelID, "", true)
			task.APIConfig.Headers = `{"content-type":"application/json"}`
			task.Payload["agent_source_artifact_id"] = "art_private"
			task.Payload["agent_reference_attachment_ids"] = []string{"att_private"}
			inputs := [][]byte{agentDrawPNG(t, 18), agentDrawPNG(t, 43)}
			task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
				return []PrivateReferenceImage{{MIMEType: "image/png", Data: inputs[0]}, {MIMEType: "image/png", Data: inputs[1]}}, nil
			})
			requests := 0
			pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(request *http.Request) (*http.Response, error) {
				requests++
				if request.URL.String() != "https://api2.laozhang.ai/v1/images/edits" || request.Header.Get("Authorization") != "Bearer test-credential" {
					t.Errorf("unexpected edit URL or authentication mode")
					return agentDrawHTTPResponse(http.StatusBadRequest, nil), nil
				}
				if err := request.ParseMultipartForm(1 << 20); err != nil {
					t.Error(err)
					return agentDrawHTTPResponse(http.StatusBadRequest, nil), nil
				}
				defer request.MultipartForm.RemoveAll()
				photos := request.MultipartForm.File["image[]"]
				if len(request.MultipartForm.File) != 1 || len(photos) != len(inputs) || request.FormValue("model") != modelID ||
					request.FormValue("prompt") != "private building prompt" || request.FormValue("n") != "1" || request.FormValue("size") == "" {
					t.Error("documented edit fields are missing")
					return agentDrawHTTPResponse(http.StatusBadRequest, nil), nil
				}
				for name := range request.MultipartForm.Value {
					switch name {
					case "model", "prompt", "size", "quality", "n":
					default:
						t.Errorf("unexpected multipart field %q", name)
					}
				}
				for i, photo := range photos {
					part, err := photo.Open()
					if err != nil {
						t.Error(err)
						continue
					}
					raw, err := io.ReadAll(part)
					part.Close()
					if err != nil || photo.Header.Get("Content-Type") != "image/png" || !bytes.Equal(raw, inputs[i]) {
						t.Error("wrong reference byte order or MIME")
					}
				}
				return agentDrawHTTPResponse(http.StatusOK, agentDrawImageResponse(agentDrawPNG(t, 190))), nil
			})}
			result := pool.executeAgentDrawTask(task)
			if requests != 1 || !result.Success || result.APIEndpoint != "https://api2.laozhang.ai/v1/images/edits" {
				t.Fatalf("requests=%d outcome=%s err=%s", requests, result.AgentOutcome, result.AgentErrorCode)
			}
		})
	}
}

func TestAgentDrawPreparationAndDispatchFailures(t *testing.T) {
	for _, tc := range []struct {
		name        string
		prepare     bool
		dispatchErr error
		want        string
	}{
		{"resolver_failure", true, nil, "failed"}, {"already_dispatched", false, model.ErrAIDrawDispatchAlreadyStarted, "unchanged"}, {"parent_cancelled", false, model.ErrAIDrawCancelled, "unchanged"}, {"dispatch_commit_unknown", false, errors.New("database secret"), "unchanged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, task, _ := agentDrawFixture(t)
			dispatches, requests := 0, 0
			if tc.prepare {
				task.Payload["agent_reference_attachment_ids"] = []string{"att_private"}
				task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
					return nil, errors.New("private URL secret")
				})
			}
			task.agentDispatch = func(context.Context) error { dispatches++; return tc.dispatchErr }
			p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) { requests++; return nil, errors.New("unexpected") })}
			result := p.executeAITask(task)
			if result.AgentOutcome != tc.want || !result.PreDispatchFailure || requests != 0 {
				t.Fatalf("unexpected pre-dispatch result: %+v requests=%d", result, requests)
			}
			if tc.prepare && dispatches != 0 {
				t.Fatal("invalid reference reached dispatch")
			}
			if strings.Contains(result.Error, "secret") {
				t.Fatal("raw provider error escaped")
			}
		})
	}
}

func TestAgentDrawUnavailableStorageFailsBeforeDispatch(t *testing.T) {
	p, task, _ := agentDrawFixture(t)
	p.AgentStorage = nil
	dispatches := 0
	task.agentDispatch = func(context.Context) error { dispatches++; return nil }
	result := p.executeAITask(task)
	if result.AgentOutcome != "failed" || !result.PreDispatchFailure || dispatches != 0 || result.AgentErrorCode != "result_storage_unavailable" {
		t.Fatalf("local storage configuration consumed a paid dispatch: %+v", result)
	}
}

func TestAgentDrawKnownFailureAndUnknownOutcomeNeverFallback(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		network bool
		want    string
	}{
		{"empty_429", 429, "", false, "uncertain"},
		{"missing_capacity_code", 429, `{"error":{"message":"too many requests"}}`, false, "uncertain"},
		{"quota_not_capacity", 429, `{"error":{"code":"insufficient_user_quota"}}`, false, "uncertain"},
		{"conflicting_capacity", 429, `{"error":{"code":"rate_limit_exceeded","message":"insufficient balance"}}`, false, "uncertain"},
		{"capacity_refused", 429, `{"error":{"code":"rate_limit_exceeded"}}`, false, "failed"},
		{"ambiguous_task_text", 429, `{"task_id":"rate-limit"}`, false, "uncertain"},
		{"timeout_after_accept", 429, `{"error":{"code":"rate_limit_error","message":"upstream timed out"}}`, false, "uncertain"},
		{"conflicting_receipt", 429, `{"task_id":"job1","error":{"code":"rate_limit_exceeded"}}`, false, "uncertain"},
		{"conflicting_image", 400, `{"url":"https://example.test/a","error":"invalid_request"}`, false, "uncertain"},
		{"truncated_rejection", 429, `{"error":`, false, "uncertain"},
		{"rejected", 429, `{"secret":"rate-limit"}`, false, "failed"}, {"server_error", 503, `{"secret":"provider"}`, false, "uncertain"}, {"network", 0, "", true, "uncertain"}, {"invalid_response", 200, `{"secret":"missing-output"}`, false, "uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, task, _ := agentDrawFixture(t)
			requests := 0
			task.FallbackConfigs = []*AIAPIConfigData{{APIEndpoint: "https://fallback.example.test/generate"}}
			p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.URL.Host != "images.example.test" {
					t.Fatal("Agent entered fallback")
				}
				if tc.network {
					return nil, errors.New("secret provider URL")
				}
				return agentDrawHTTPResponse(tc.status, []byte(tc.body)), nil
			})}
			result := p.executeAITask(task)
			if result.AgentOutcome != tc.want || result.PreDispatchFailure || requests != 1 || strings.Contains(result.Error, "secret") {
				t.Fatalf("incorrect classified outcome: %+v requests=%d", result, requests)
			}
		})
	}
}

func TestAgentDrawPlannedBatchPartialSuccess(t *testing.T) {
	p, task, _ := agentDrawFixture(t)
	task.agentTask.RequestedCount = 3
	calls := 0
	raw := agentDrawPNG(t, 50)
	p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 2 {
			return agentDrawHTTPResponse(422, []byte(`{"error":"blocked"}`)), nil
		}
		return agentDrawHTTPResponse(200, agentDrawImageResponse(raw)), nil
	})}
	result := p.executeAITask(task)
	if !result.Success || result.AgentOutcome != "success" || calls != 3 || len(result.AgentManifest.Images) != 2 {
		t.Fatalf("partial batch result: %+v calls=%d", result, calls)
	}
	if result.AgentManifest.Images[0].Index != 0 || result.AgentManifest.Images[1].Index != 2 {
		t.Fatal("planned image indexes changed")
	}
}

func TestAgentDrawPostProcessingPreservesRawAndStops(t *testing.T) {
	for _, kind := range []string{"watermark", "preview_storage", "raw_storage"} {
		t.Run(kind, func(t *testing.T) {
			p, task, storage := agentDrawFixture(t)
			task.agentTask.RequestedCount = 3
			requests := 0
			if kind == "watermark" {
				p.AgentWatermark = func([]byte) ([]byte, error) { return nil, errors.New("watermark secret") }
			} else if kind == "preview_storage" {
				storage.fail = 2
			} else {
				storage.fail = 1
			}
			p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) {
				requests++
				return agentDrawHTTPResponse(200, agentDrawImageResponse(agentDrawPNG(t, 20))), nil
			})}
			result := p.executeAITask(task)
			if result.AgentOutcome != "uncertain" || result.Success || requests != 1 || len(result.AgentManifest.Images) != 1 || result.AgentManifest.Images[0].Preview != nil || result.AgentManifest.Images[0].Raw.ObjectKey == "" {
				t.Fatalf("unsafe post-processing result: %+v", result)
			}
		})
	}
}

func TestAgentDrawWebPRawAndWatermarkedPNGPreview(t *testing.T) {
	p, task, storage := agentDrawFixture(t)
	raw, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvD8ADAAdQo1JUsP+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	called := false
	p.AgentWatermark = func(data []byte) ([]byte, error) {
		called = true
		_, format, err := image.Decode(bytes.NewReader(data))
		if err != nil || format != "png" {
			t.Fatal("WebP was not converted for watermark decoder")
		}
		return agentDrawPNG(t, 180), nil
	}
	stored, err := p.agentStoreImage(context.Background(), task, 0, raw)
	if err != nil || !called || stored.Raw.MIMEType != "image/webp" || stored.Preview == nil || stored.Preview.MIMEType != "image/png" || !bytes.Equal(storage.objects[0].data, raw) {
		t.Fatalf("WebP result invalid: %+v err=%v", stored, err)
	}
}

func TestAgentDrawImageValidationAndNetworkBounds(t *testing.T) {
	raw := agentDrawPNG(t, 20)
	huge := append([]byte(nil), raw...)
	binary.BigEndian.PutUint32(huge[16:20], 8192)
	binary.BigEndian.PutUint32(huge[20:24], 8192)
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	for _, data := range [][]byte{nil, []byte("<svg>bad</svg>"), raw[:len(raw)/2], huge} {
		if _, _, err := validateAgentDrawImage(data); err == nil {
			t.Fatal("invalid or excessive image accepted")
		}
	}
	for _, rawURL := range []string{"http://images.example.test/a", "https://127.0.0.1/a", "https://user:pass@images.example.test/a", "https://images.example.test:8443/a", "https://images.internal/a", "https://images.example.test/a#fragment"} {
		if _, err := agentDrawURL(rawURL); err == nil {
			t.Fatalf("unsafe URL accepted: %s", rawURL)
		}
	}
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::1", "::ffff:127.0.0.1", "2002:7f00:1::"} {
		if agentDrawPublicIP(netip.MustParseAddr(address)) {
			t.Fatalf("unsafe address accepted: %s", address)
		}
	}
	if _, err := agentDrawRead(strings.NewReader("12345"), 4); err == nil {
		t.Fatal("unbounded provider read")
	}
	p := &RequestPool{}
	client := p.agentHTTPClient()
	transport := client.Transport.(*http.Transport)
	if transport.Proxy != nil || transport.DialContext == nil || client.CheckRedirect(nil, nil) != http.ErrUseLastResponse || client != p.agentHTTPClient() {
		t.Fatal("secure shared transport not enforced")
	}
}

func TestAgentDrawCOSObjectsArePrivate(t *testing.T) {
	bucket, _ := url.Parse("https://agent-test-1250000000.cos.ap-shanghai.myqcloud.com")
	var sent *http.Request
	client := cos.NewClient(&cos.BaseURL{BucketURL: bucket}, &http.Client{Transport: &cos.AuthorizationTransport{SecretID: "test-id", SecretKey: "test-secret", Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		sent = r
		data, _ := io.ReadAll(r.Body)
		response := agentDrawHTTPResponse(200, nil)
		response.Header.Set("x-cos-hash-crc64ecma", strconv.FormatUint(crc64.Checksum(data, crc64.MakeTable(crc64.ECMA)), 10))
		return response, nil
	})}})
	cfg := &config.Config{}
	cfg.COS.Bucket = "agent-test-1250000000"
	cfg.COS.Region = "ap-shanghai"
	storage := newAgentCOSImageStorage(client, cfg)
	if err := storage.Put(context.Background(), "agent/results/42/fixture/raw.png", "image/png", []byte("test image bytes")); err != nil {
		t.Fatal(err)
	}
	if sent == nil || sent.Header.Get("x-cos-acl") != "private" || sent.Header.Get("Cache-Control") != "private, no-store" || sent.Header.Get("Content-Type") != "image/png" || !strings.Contains(sent.Header.Get("Content-Disposition"), "raw.png") {
		t.Fatal("missing private storage headers")
	}
}

func TestAgentDrawSensitiveDataNotLoggedOrPersistedInEndpoint(t *testing.T) {
	p, task, _ := agentDrawFixture(t)
	task.Prompt = "secret-user-prompt"
	task.APIConfig.APIEndpoint += "?preexisting=secret-query"
	task.APIConfig.APIKeyLocation = "query"
	task.APIConfig.APIKey = "secret-api-key"
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("api_key") != "secret-api-key" {
			t.Fatal("test credential missing")
		}
		return agentDrawHTTPResponse(200, agentDrawImageResponse(agentDrawPNG(t, 50))), nil
	})}
	result := p.executeAITask(task)
	if !result.Success {
		t.Fatalf("execution: %+v", result)
	}
	for _, needle := range []string{"secret-user-prompt", "secret-query", "secret-api-key", "agent/results", "b64_json"} {
		if strings.Contains(logs.String(), needle) || strings.Contains(result.APIEndpoint, needle) {
			t.Fatalf("sensitive data leaked: %s", needle)
		}
	}
}

func TestAgentDrawCancellationAfterDispatchIsUncertain(t *testing.T) {
	p, task, _ := agentDrawFixture(t)
	p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		task.Cancel()
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	started := time.Now()
	result := p.executeAITask(task)
	if result.AgentOutcome != "uncertain" || result.PreDispatchFailure || time.Since(started) > time.Second {
		t.Fatalf("cancel result: %+v", result)
	}
}

func TestManagedColorPlanUsesIndexedSourceBeforeStorage(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		p, task, storage := agentDrawFixture(t)
		line := plateFixture(t, 175)
		if invalid {
			line = agentDrawSizedPNG(t, 120, 90, 0)
		}
		task.Payload = map[string]any{
			"agent_reference_objects":      []any{map[string]any{"object_key": "style"}, map[string]any{"object_key": "drawing"}},
			"agent_target_reference_index": 1, "agent_target_kind": "color_plan", "agent_purpose": "color_plan",
		}
		task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
			return []PrivateReferenceImage{{MIMEType: "image/png", Data: plateFixture(t, 240)}, {MIMEType: "image/png", Data: line}}, nil
		})
		calls := 0
		p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) {
			calls++
			return agentDrawHTTPResponse(http.StatusOK, agentDrawImageResponse(composeTestPNG(t, 400, 300, func(x, y int) color.RGBA {
				if x == 310 {
					return color.RGBA{30, 30, 30, 255}
				}
				return color.RGBA{213, 177, 138, 255}
			}))), nil
		})}
		result := p.executeAgentDrawTask(task)
		if invalid {
			if calls != 0 || !result.PreDispatchFailure || result.Success {
				t.Fatal("invalid source reached provider")
			}
			continue
		}
		if !result.Success || len(storage.objects) == 0 || calls != 1 {
			t.Fatalf("draw calls=%d code=%s", calls, result.AgentErrorCode)
		}
		if _, e := CheckPlanGeometry(storage.objects[0].data, line); e != nil {
			t.Fatal("stored model distortion", e)
		}
	}
}

func TestAgentDrawPersistsAsyncReceiptBeforeFirstPoll(t *testing.T) {
	p, task, _ := agentDrawFixture(t)
	task.APIConfig.ProviderCode = "toapis"
	task.APIConfig.ProtocolType = "toapis_async"
	task.APIConfig.APIEndpoint = "https://api.toapis.test/v1/images/generations"
	requests, receipts := 0, 0
	task.agentReceipt = func(_ context.Context, ids []string, status string) error {
		if len(ids) != 1 {
			t.Fatal("wrong receipt count")
		}
		id := ids[0]
		receipts++
		if requests != 0 || id != "provider-job-1" || status != "pending" {
			t.Fatalf("receipt persisted too late or with wrong identity: requests=%d id=%q status=%q", requests, id, status)
		}
		// Simulate the process losing its execution context immediately after the
		// durable receipt commits. No provider poll may be needed to retain it.
		task.Cancel()
		return nil
	}
	p.AgentPollInterval = time.Millisecond
	p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) {
		requests++
		return agentDrawHTTPResponse(http.StatusOK, []byte(`{"id":"provider-job-1","status":"completed"}`)), nil
	})}
	result := &AITaskResult{}
	_, err := p.agentPollResult(task, &HTTPRequest{URL: task.APIConfig.APIEndpoint}, []byte(`{"id":"provider-job-1","status":"pending"}`), result)
	if err == nil || receipts != 1 || requests != 0 || result.ExternalTaskID != "provider-job-1" || result.ExternalStatus != "pending" {
		t.Fatalf("receipt did not survive pre-poll interruption: result=%+v receipts=%d requests=%d err=%v", result, receipts, requests, err)
	}
}

func TestAgentDrawNativePartialRetainsOriginalSlots(t *testing.T) {
	raw := base64.StdEncoding.EncodeToString(agentDrawPNG(t, 60))
	image := map[string]string{"b64_json": raw}
	for _, tc := range []struct {
		name    string
		items   []map[string]string
		want    []int
		outcome string
	}{
		{"complete", []map[string]string{image, image, image}, []int{0, 1, 2}, "success"},
		{"short", []map[string]string{image, image}, []int{0, 1}, "uncertain"},
		{"failed_with_output", []map[string]string{image, {"status": "FAILED", "b64_json": raw}, image}, []int{0, 2}, "uncertain"},
		{"missing_middle", []map[string]string{image, {}, image}, []int{0, 2}, "uncertain"},
		{"invalid_base64", []map[string]string{image, {"b64_json": "??"}, image}, []int{0, 2}, "uncertain"},
		{"invalid_image", []map[string]string{image, {"b64_json": "YWJj"}, image}, []int{0, 2}, "uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, task, _ := agentDrawFixture(t)
			task.agentTask.RequestedCount = 3
			task.APIConfig.ProviderCode = "seedream"
			task.APIConfig.BodyTemplate = `{"model":"seedream-4-5-251128","prompt":"{{prompt}}","size":"{{aspect_ratio}}","n":1}`
			task.FallbackConfigs = []*AIAPIConfigData{{APIEndpoint: "https://backup.example.test/generate"}}
			calls := 0
			p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != "images.example.test" || r.Method != "POST" {
					t.Fatal("unexpected dispatch")
				}
				body, err := json.Marshal(map[string]any{"data": tc.items})
				if err != nil {
					t.Fatal(err)
				}
				return agentDrawHTTPResponse(200, body), nil
			})}
			result := p.executeAITask(task)
			if calls != 1 || result.AgentOutcome != tc.outcome || result.Success != (tc.outcome == "success") || result.AgentManifest == nil || len(result.AgentManifest.Images) != len(tc.want) {
				t.Fatalf("requests=%d outcome=%s success=%t code=%q", calls, result.AgentOutcome, result.Success, result.AgentErrorCode)
			}
			for i, v := range result.AgentManifest.Images {
				if v.Index != tc.want[i] || v.Raw.ObjectKey == "" || v.Preview == nil {
					t.Fatalf("image %d lost original slot or stored bytes", i)
				}
			}
		})
	}
}
