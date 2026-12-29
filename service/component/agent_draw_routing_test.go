package component

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"testing"
	"time"

	"service/config"
)

func TestAgentDrawLaoZhangRouteFromBoundTask(t *testing.T) {
	for _, tc := range []struct {
		name, payload, model, path, requestedSize string
		timeout                                   time.Duration
	}{
		{"default", `{"prompt":"design","aspect_ratio":"16:9"}`, "gpt-image-2.5-web", "/v1/images/generations", "2048x1152", 300 * time.Second},
		{"private_edit", `{"prompt":"design","aspect_ratio":"4:3","agent_reference_attachment_ids":["att_private","att_second"]}`, "gpt-image-2.5-web", "/v1/images/edits", "2048x1536", 540 * time.Second},
		{"bound_4K", `{"prompt":"design","aspect_ratio":"3:4","quality":"uhd","agent_reference_attachment_ids":["att_private"]}`, "gemini-nano-banana-3", "/v1beta/models/gemini-nano-banana-3:generateContent", "4K 3:4", 540 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, initial, _ := agentDrawFixture(t)
			initial.agentTask.RequestPayload = tc.payload
			repo := &agentDrawRepositoryFixture{task: initial.agentTask}
			pool.running, pool.taskQueue = true, make(chan *aiTaskWrapper, 1)
			processor := &AITaskProcessor{drawService: NewAIDrawService(repo), requestPool: pool, cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "test-key"}}}
			input, output := agentDrawPNG(t, 19), agentDrawPNG(t, 24)
			if tc.name == "bound_4K" {
				var full bytes.Buffer
				if err := jpeg.Encode(&full, image.NewGray(image.Rect(0, 0, 3072, 4096)), nil); err != nil {
					t.Fatal(err)
				}
				output = full.Bytes()
			}
			processor.SetPrivateReferenceResolver(agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
				refs := []PrivateReferenceImage{{MIMEType: "image/png", Data: input}}
				if tc.name == "private_edit" {
					refs = append(refs, PrivateReferenceImage{MIMEType: "image/png", Data: agentDrawPNG(t, 32)})
				}
				return refs, nil
			}))
			if err := processor.submitTask(&repo.task.AITask); err != nil {
				t.Fatal(err)
			}
			task := (<-pool.taskQueue).taskCtx
			defer task.Cancel()
			if len(task.FallbackConfigs) != 0 || resolveConfiguredModel(task.APIConfig) != tc.model {
				t.Fatalf("unexpected agent model %s, fallbacks=%d", resolveConfiguredModel(task.APIConfig), len(task.FallbackConfigs))
			}
			var receipt *imageReceipt
			requests := 0
			pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				receipt = currentImageReceipt(r.Context())
				if receipt == nil || !receipt.sent || receipt.row.Slot != 1 || receipt.row.Attempt != 1 || !receipt.row.Agent {
					t.Fatal("paid agent request sent before acquiring the per-slot receipt")
				}
				if r.URL.Path != tc.path || r.Header.Get("Authorization") != "Bearer test-key" || r.URL.RawQuery != "" {
					t.Fatal("unexpected agent endpoint or credentials")
				}
				checkAgentDrawDeadline(t, r, tc.timeout)
				response := agentDrawHTTPResponse(200, agentDrawImageResponse(output))
				response.Header.Set("X-Request-Id", "request-1")
				if tc.name == "private_edit" {
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Fatal(err)
					}
					defer r.MultipartForm.RemoveAll()
					if len(r.MultipartForm.File["image[]"]) != 2 || r.FormValue("size") != "2048x1536" || r.FormValue("quality") != "" || r.FormValue("model") != tc.model {
						t.Fatal("Web edit lost its private references or image settings")
					}
				} else {
					raw, err := io.ReadAll(r.Body)
					var body map[string]interface{}
					if err != nil || json.Unmarshal(raw, &body) != nil || bytes.Contains(raw, []byte("att_private")) || bytes.Contains(raw, []byte("agent_")) {
						t.Fatal("invalid payload or private metadata leaked")
					}
					if tc.name == "default" {
						if body["model"] != tc.model || body["size"] != "2048x1152" || body["n"] != float64(1) || body["image"] != nil || body["quality"] != nil {
							t.Fatal("unexpected Web request")
						}
					} else {
						imageConfig := body["generationConfig"].(map[string]interface{})["imageConfig"].(map[string]interface{})
						parts := body["contents"].([]interface{})[0].(map[string]interface{})["parts"].([]interface{})
						if imageConfig["imageSize"] != "4K" || imageConfig["aspectRatio"] != "3:4" || body["n"] != nil || body["tools"] != nil || len(parts) != 2 ||
							parts[1].(map[string]interface{})["inline_data"].(map[string]interface{})["data"] != base64.StdEncoding.EncodeToString(input) {
							t.Fatal("Gemini request lost private bytes, aspect or native resolution")
						}
						response.Body = io.NopCloser(bytes.NewReader([]byte(`{"candidates":[{"content":{"parts":[{"inlineData":{"data":"` + base64.StdEncoding.EncodeToString(output) + `"}}]}}]}`)))
					}
				}
				return response, nil
			})}
			result := pool.executeAITask(task)
			if !result.Success || result.UsedModel != tc.model || requests != 1 || repo.dispatches != 1 || len(result.AgentManifest.Images) != 1 || task.agentImages != nil {
				t.Fatalf("outcome=%s error=%s requests=%d dispatches=%d", result.AgentOutcome, result.AgentErrorCode, requests, repo.dispatches)
			}
			if !receipt.row.Delivered || receipt.row.Model != tc.model || receipt.row.RequestedSize != tc.requestedSize || receipt.row.HTTPStatus != 200 || receipt.row.RequestID != "request-1" {
				t.Fatalf("incorrect agent receipt: %+v", receipt.row)
			}
		})
	}
}

func TestAgentDrawProcessorWiresDurableExternalReceipt(t *testing.T) {
	pool, initial, _ := agentDrawFixture(t)
	initial.agentTask.RequestPayload = `{"prompt":"design"}`
	repo := &agentDrawRepositoryFixture{task: initial.agentTask}
	pool.running, pool.taskQueue = true, make(chan *aiTaskWrapper, 1)
	processor := &AITaskProcessor{drawService: NewAIDrawService(repo), requestPool: pool, cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "test-key"}}}
	if err := processor.submitTask(&repo.task.AITask); err != nil {
		t.Fatal(err)
	}
	task := (<-pool.taskQueue).taskCtx
	defer task.Cancel()
	if task.agentReceipt == nil {
		t.Fatal("trusted Agent task has no durable external receipt boundary")
	}
	if err := task.agentReceipt(context.Background(), []string{"provider-job-1"}, "pending"); err != nil {
		t.Fatal(err)
	}
	if len(repo.settlements) != 1 {
		t.Fatalf("settlements=%d", len(repo.settlements))
	}
	settlement := repo.settlements[0]
	if !settlement.ReceiptOnly || settlement.Status != "" || settlement.GeneratedCount != 0 || settlement.ProviderCode != task.APIConfig.ProviderCode || settlement.PreDispatchFailure {
		t.Fatalf("unsafe receipt settlement: %+v", settlement)
	}
	var payload map[string]interface{}
	if json.Unmarshal(settlement.ResultPayload, &payload) != nil || payload["external_task_id"] != "provider-job-1" || payload["external_status"] != "pending" {
		t.Fatalf("external receipt missing from durable payload: %s", settlement.ResultPayload)
	}
}

func checkAgentDrawDeadline(t *testing.T, r *http.Request, want time.Duration) {
	t.Helper()
	deadline, ok := r.Context().Deadline()
	if got := time.Until(deadline); !ok || got < want-time.Second || got > want {
		t.Fatalf("agent request deadline in %v, expected %v", got, want)
	}
}

func TestAgentDrawHTTPRespectsPerOperationTimeout(t *testing.T) {
	pool := &RequestPool{}
	client := pool.agentHTTPClient()
	headerTimeout := client.Transport.(*http.Transport).ResponseHeaderTimeout
	if headerTimeout > 0 && headerTimeout < 540*time.Second || client.Timeout > 0 && client.Timeout < 540*time.Second {
		t.Errorf("agent transport cuts off image requests early, header=%v client=%v", headerTimeout, client.Timeout)
	}
	for _, timeout := range []time.Duration{540 * time.Second, 45 * time.Second, 25 * time.Second} {
		pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
			checkAgentDrawDeadline(t, r, timeout)
			return agentDrawHTTPResponse(200, nil), nil
		})}
		if _, _, err := pool.agentDo(context.Background(), &HTTPRequest{URL: laoZhangImageGenerationEndpoint, Timeout: timeout}, 1); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentDrawLaoZhangStopsBeforeShortDispatchWindow(t *testing.T) {
	for _, afterFirst := range []bool{false, true} {
		pool, task, _ := agentDrawFixture(t)
		task.APIConfig.APIEndpoint = laoZhangImageGenerationEndpoint
		task.APIConfig.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(agentWebImageModel, "", false)
		task.agentTask.RequestedCount = 2
		shortenBudget := func() {
			ctx, cancel := context.WithTimeout(task.ctx, 2*time.Minute)
			t.Cleanup(cancel)
			task.ctx = ctx
		}
		if !afterFirst {
			shortenBudget()
		}
		calls, dispatches := 0, 0
		task.agentDispatch = func(context.Context) error { dispatches++; return nil }
		pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) {
			calls++
			shortenBudget()
			return agentDrawHTTPResponse(200, agentDrawImageResponse(agentDrawPNG(t, 20))), nil
		})}
		result := pool.executeAITask(task)
		if !afterFirst && (calls != 0 || dispatches != 0 || !result.PreDispatchFailure || result.AgentOutcome != "failed") {
			t.Fatalf("short queue deadline reached paid dispatch, calls=%d dispatches=%d", calls, dispatches)
		}
		if afterFirst && (!result.Success || calls != 1 || dispatches != 1 || len(result.AgentManifest.Images) != 1) {
			t.Fatalf("partial delivery lost or short second slot dispatched, calls=%d dispatches=%d", calls, dispatches)
		}
	}
}

func TestAgentDrawGeminiSkipsThoughtImages(t *testing.T) {
	pool := &RequestPool{}
	const draft = `{"thought":true,"inline_data":{"data":"ZHJhZnQ="}}`
	body := []byte(`{"candidates":[{"content":{"parts":[` + draft + `,{"inlineData":{"data":"ZmluYWw="}}]}}]}`)
	images, err := pool.agentResponseImages(context.Background(), body, 1)
	if err != nil || len(images) != 1 || string(images[0]) != "final" {
		t.Fatal("intermediate images must be ignored before validating the requested count")
	}
	body = []byte(`{"candidates":[{"content":{"parts":[` + draft + `]}}]}`)
	if images, err := pool.agentResponseImages(context.Background(), body, 1); err == nil || len(images) != 0 {
		t.Fatal("an intermediate image must never be delivered as the final result")
	}
}

func TestAgentDrawDoesNotReplayRedirectedPOST(t *testing.T) {
	pool, task, _ := agentDrawFixture(t)
	requests := 0
	pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(*http.Request) (*http.Response, error) {
		requests++
		if requests > 1 {
			return agentDrawHTTPResponse(http.StatusOK, agentDrawImageResponse(agentDrawPNG(t, 20))), nil
		}
		resp := agentDrawHTTPResponse(http.StatusTemporaryRedirect, nil)
		resp.Header.Set("Location", "https://images.example.test/again")
		return resp, nil
	})}
	result := pool.executeAITask(task)
	if requests != 1 || result.AgentOutcome != "uncertain" {
		t.Fatalf("redirect replayed a paid generation, requests=%d state=%s", requests, result.AgentOutcome)
	}
}

func TestAgentDrawNanoBanana4KRejectsSmallResultWithoutReplay(t *testing.T) {
	for _, name := range []string{nanoBanana21, nanoBanana3} {
		t.Run(name, func(t *testing.T) {
			pool, task, storage := agentDrawFixture(t)
			task.APIConfig = (&AITaskProcessor{}).imageConfigFor(name, false)
			task.Payload["quality"] = "uhd"
			task.agentTask.RequestedCount = 2
			var receipt *imageReceipt
			calls := 0
			pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				receipt = currentImageReceipt(r.Context())
				return agentDrawHTTPResponse(http.StatusOK, agentDrawPNG(t, 40)), nil
			})}
			result := pool.executeAITask(task)
			if calls != 1 || result.Success || result.AgentOutcome != "uncertain" || len(storage.objects) != 0 || receipt == nil || receipt.row.Delivered {
				t.Fatalf("undersized output billed as delivered or repeated, calls=%d status=%s stored=%d", calls, result.AgentOutcome, len(storage.objects))
			}
		})
	}
}

func TestAgentColorPlanInvalidLayerStopsBatchWithUndeliveredReceipt(t *testing.T) {
	pool, task, storage := agentDrawFixture(t)
	task.APIConfig = (&AITaskProcessor{}).imageConfigFor("gpt-image-2.5-web", true)
	task.agentTask.RequestedCount = 2
	task.Payload["agent_purpose"] = "color_plan"
	task.Payload["agent_reference_attachment_ids"] = []string{"plan"}
	task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
		return []PrivateReferenceImage{{MIMEType: "image/png", Data: agentDrawPNG(t, 40)}}, nil
	})
	var receipt *imageReceipt
	calls := 0
	pool.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		receipt = currentImageReceipt(r.Context())
		return agentDrawHTTPResponse(http.StatusOK, agentDrawImageResponse([]byte("invalid layer"))), nil
	})}
	result := pool.executeAITask(task)
	if calls != 1 || result.Success || result.AgentOutcome != "uncertain" || result.AgentErrorCode != "provider_result_invalid" || len(storage.objects) != 0 || receipt == nil || !receipt.sent || receipt.row.State != "undelivered" || receipt.row.Delivered {
		t.Fatalf("invalid colour layer: calls=%d state=%s code=%s stored=%d", calls, result.AgentOutcome, result.AgentErrorCode, len(storage.objects))
	}
}
