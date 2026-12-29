package component

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	cos "github.com/tencentyun/cos-go-sdk-v5"
)

type imagePollCase struct {
	name, body string
	deliver    bool
}

// Exercise the real dispatch, polling, result download and save paths without
// contacting a provider or object store. Only the generation may spend a slot.
func TestAsyncImagePollKeepsAcceptedJob(t *testing.T) {
	for _, provider := range []string{"toapis", "runninghub"} {
		id, images := "id", "data"
		if provider == "runninghub" {
			id, images = "taskId", "results"
		}
		success := fmt.Sprintf(`"status":"success","%s":[{"id":"image-1","url":"https://cdn.example.test/image.png"}]`, images)
		cases := []imagePollCase{
			{"conflicting_terminal", `{"status":"failed","data":{"task_id":"job-A","status":"success","url":"https://cdn.example.test/image.png"}}`, false},
			{"failure_with_url", `{"status":"failed","url":"https://cdn.example.test/image.png"}`, false},
			{"failure_with_results", `{"status":"failed","results":[{"url":"https://cdn.example.test/image.png"}]}`, false},
			{"contradictory_result", fmt.Sprintf(`{"result":{"task_id":"job-B","url":"https://cdn.example.test/image.png"},%s}`, success), false},
			{"result_asset_id", fmt.Sprintf(`{"result":{"id":"asset","task_id":"job-A","url":"https://cdn.example.test/image.png"},%s}`, success), true},
			{"contradictory_asset", fmt.Sprintf(`{"status":"success","%s":[{"id":"asset","task_id":"job-B","url":"https://cdn.example.test/image.png"}]}`, images), false},
			{"same_terminal", fmt.Sprintf(`{"status":"success","data":{"task_id":"job-A",%s}}`, success), true},
			{"item_failed_url", fmt.Sprintf(`{"status":"success","%s":[{"task_id":"job-A","status":"failed","url":"https://cdn.example.test/image.png"}]}`, images), false},
			{"item_conflicting_error", fmt.Sprintf(`{"status":"success","%s":[{"error":"corrupt","url":"https://cdn.example.test/image.png"}]}`, images), false},
			{"item_succeeded", fmt.Sprintf(`{"status":"success","%s":[{"task_id":"job-A","id":"img1","status":"SUCCESS","url":"https://cdn.example.test/image.png"}]}`, images), true},
			{"other_success", fmt.Sprintf(`{"%s":"job-B",%s}`, id, success), false},
			{"other_failed", `{"data":{"task_id":"job-B","status":"failed"}}`, false},
			{"conflicting_alias", fmt.Sprintf(`{"%s":"job-A","task_id":"job-B",%s}`, id, success), false},
			{"duplicate_key", fmt.Sprintf(`{"%s":"job-B","%s":"job-A",%s}`, id, id, success), false},
			{"other_pending", `{"data":{"taskId":"job-B","status":"pending"}}`, false},
			{"unverified_redirect", "{" + success + "}", false},
			{"nested_conflict", fmt.Sprintf(`{"%s":"job-A","data":{"task_id":"job-B","status":"failed"}}`, id), false},
			{"trailing_document", "{" + success + "}{}", false},
			{"blank_id", fmt.Sprintf(`{"task_id":"",%s}`, success), false},
			{"invalid_number", fmt.Sprintf(`{"task_id":77,%s}`, success), false},
			{"poll_refused", `{"error":{"code":"rate_limit_exceeded"}}`, false},
			{"poll_timeout", "", false},
			{"same_job_nested", `{"data":{"task_id":"job-A","status":"success","url":"https://cdn.example.test/image.png","results":[{"url":"https://cdn.example.test/image.png"}]}}`, true},
			{"no_echo", "{" + success + "}", true},
			{"same_job", fmt.Sprintf(`{"task_id":"job-A",%s}`, success), true},
		}
		for _, agent := range []bool{false, true} {
			for _, tc := range cases {
				t.Run(fmt.Sprintf("%s/agent_%t/%s", provider, agent, tc.name), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						runAsyncImagePollCase(t, provider, agent, tc)
					})
				})
			}
		}
	}
}

func runAsyncImagePollCase(t *testing.T, provider string, agent bool, tc imagePollCase) {
	t.Helper()
	id, pending := "id", "pending"
	query, method := "https://images.example.test/v1/images/generations/job-A", http.MethodGet
	if provider == "runninghub" {
		id, pending = "taskId", "PENDING"
		query, method = runningHubQueryEndpoint, http.MethodPost
	}
	p, task, storage := agentDrawFixture(t)
	task.APIConfig.ProviderCode, task.APIConfig.ProtocolType = provider, provider+"_async"
	task.FallbackConfigs = []*AIAPIConfigData{dispatchFixtureConfig("https://fallback.example.test", "/vip", "vip")}
	creates, polls, receipts, downloads, uploads := 0, 0, 0, 0, 0
	task.agentReceipt = func(_ context.Context, ids []string, status string) error {
		receipts++
		if !slices.Equal(ids, []string{"job-A"}) || status != pending || creates != 1 || polls != 0 {
			t.Fatalf("receipt ids=%v status=%s creates=%d polls=%d", ids, status, creates, polls)
		}
		return nil
	}
	transport := agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.String() == task.APIConfig.APIEndpoint && r.Method == http.MethodPost:
			creates++
			return agentDrawHTTPResponse(200, []byte(fmt.Sprintf(`{"%s":"job-A","status":"pending"}`, id))), nil
		case r.URL.String() == query && r.Method == method:
			polls++
			if polls > 1 {
				t.Error("repoll after terminal or uncertain result")
				return nil, context.Canceled
			}
			if method == http.MethodPost {
				var q map[string]string
				if json.NewDecoder(r.Body).Decode(&q) != nil || q["taskId"] != "job-A" {
					t.Error("incorrect polling identity")
					return nil, context.Canceled
				}
			}
			if tc.name == "poll_timeout" {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			if tc.name == "unverified_redirect" {
				redirect := agentDrawHTTPResponse(302, []byte(tc.body))
				redirect.Header.Set("Location", "https://images.example.test/other")
				return redirect, nil
			}
			if tc.name == "poll_refused" {
				return agentDrawHTTPResponse(429, []byte(tc.body)), nil
			}
			return agentDrawHTTPResponse(200, []byte(tc.body)), nil
		case r.URL.Path == "/other":
			t.Error("followed an unverified job redirect")
			return agentDrawHTTPResponse(200, []byte(tc.body)), nil
		case r.Method == http.MethodGet && r.URL.String() == "https://cdn.example.test/image.png":
			downloads++
			resp := agentDrawHTTPResponse(200, agentDrawPNG(t, 110))
			resp.Header.Set("Content-Type", "image/png")
			return resp, nil
		case r.Method == http.MethodPut && r.URL.Host == "bucket.example.test":
			uploads++
			return agentDrawHTTPResponse(200, nil), nil
		default:
			t.Errorf("unexpected network call %s %s", r.Method, r.URL)
			return nil, context.Canceled
		}
	})
	p.AgentHTTPClient = &http.Client{Transport: transport}
	if !agent {
		task.agentTask = nil
		old := http.DefaultTransport
		http.DefaultTransport = transport
		defer func() { http.DefaultTransport = old }()
		bucket := &url.URL{Scheme: "https", Host: "bucket.example.test"}
		p.cfg.COS.Domain = bucket.String()
		p.cosClient = cos.NewClient(&cos.BaseURL{BucketURL: bucket}, &http.Client{Transport: transport})
		p.cosClient.Conf.EnableCRC = false
	}
	got := p.executeAITask(task)
	if creates != 1 || polls != 1 || got.ExternalTaskID != "job-A" || got.Success != tc.deliver {
		t.Fatalf("creates=%d polls=%d id=%q success=%t code=%q err=%q", creates, polls, got.ExternalTaskID, got.Success, got.AgentErrorCode, got.Error)
	}
	if agent && (receipts != 1 || !slices.Equal(got.agentReceiptIDs, []string{"job-A"})) {
		t.Fatalf("agent receipts=%d ids=%v", receipts, got.agentReceiptIDs)
	}
	if !agent && !slices.Equal(got.imageTaskIDs, []string{"job-A"}) {
		t.Fatalf("image receipts=%v", got.imageTaskIDs)
	}
	if tc.deliver {
		if downloads != 1 || (agent && len(storage.objects) == 0) || (!agent && uploads == 0) {
			t.Fatalf("downloads=%d agent saved=%d uploads=%d", downloads, len(storage.objects), uploads)
		}
		return
	}
	if downloads+uploads+len(storage.objects) > 0 || len(got.ResultURLs) != 0 {
		t.Fatal("accessed unverified result")
	}
	if agent && (got.AgentOutcome != "uncertain" || got.ExternalStatus != pending || got.AgentErrorCode != "provider_outcome_unknown") {
		t.Fatalf("outcome=%q status=%q code=%q", got.AgentOutcome, got.ExternalStatus, got.AgentErrorCode)
	}
	if !agent && !slices.Equal(got.pendingImageSlots, []int{1}) {
		t.Fatalf("refundable or replayable slot, pending=%v", got.pendingImageSlots)
	}
}

func TestAgentPollDoesNotCarryStaleImagesBetweenReplies(t *testing.T) {
	for _, provider := range []string{"toapis", "runninghub"} {
		t.Run(provider, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, task, _ := agentDrawFixture(t)
				task.APIConfig.ProviderCode, task.APIConfig.ProtocolType = provider, provider+"_async"
				task.agentReceipt = func(context.Context, []string, string) error { return nil }
				polls := 0
				p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
					polls++
					if polls == 1 {
						return agentDrawHTTPResponse(200, []byte(`{"status":"pending","url":"https://cdn.example.test/stale","results":[{"url":"https://cdn.example.test/stale"}]}`)), nil
					}
					if polls > 2 {
						t.Error("ignored final status")
						return nil, context.Canceled
					}
					return agentDrawHTTPResponse(200, []byte(`{"status":"success"}`)), nil
				})}
				body, err := p.agentPollResult(task, &HTTPRequest{URL: task.APIConfig.APIEndpoint}, []byte(`{"task_id":"job-A","status":"pending","stale":"creation"}`), &AITaskResult{})
				if polls != 2 || err != nil || strings.Contains(string(body), "stale") {
					t.Fatalf("polls=%d body=%s err=%v", polls, body, err)
				}
			})
		})
	}
}

func TestAsyncImageCreationAndSlotIdentity(t *testing.T) {
	for _, provider := range []string{"toapis", "runninghub"} {
		id := "id"
		if provider == "runninghub" {
			id = "taskId"
		}
		for _, agent := range []bool{false, true} {
			cases := map[string]string{
				"state_conflict": fmt.Sprintf(`{"%s":"job-A","status":"failed","data":{"task_id":"job-A","status":"success","url":"https://cdn.example.test/a"}}`, id),
				"state_output":   fmt.Sprintf(`{"%s":"job-A","status":"failed","results":[{"url":"https://cdn.example.test/a"}]}`, id),
				"nested":         fmt.Sprintf(`{"%s":"job-A","data":{"task_id":"job-B","status":"failed"}}`, id),
				"alias":          fmt.Sprintf(`{"%s":"job-A","task_id":"job-B","status":"failed"}`, id),
				"duplicate":      fmt.Sprintf(`{"%s":"job-A","%s":"job-B","status":"failed"}`, id, id),
			}
			group := "data"
			if provider == "runninghub" {
				group = "results"
			}
			cases["state_item"] = fmt.Sprintf(`{"%s":"job-A","status":"success","%s":[{"task_id":"job-A","status":"FAILED","url":"https://cdn.example.test/a"}]}`, id, group)
			if provider == "runninghub" {
				cases["gap_failed_url"] = `{"taskId":"job-A","status":"success","results":[{"url":"https://cdn.example.test/a"},{"status":"FAILED","url":"https://cdn.example.test/b"},{"url":"https://cdn.example.test/c"}]}`
				cases["gap"] = `{"taskId":"job-A","status":"success","results":[{"url":"https://cdn.example.test/a"},{},{"url":"https://cdn.example.test/c"}]}`
			}
			for name, reply := range cases {
				t.Run(fmt.Sprintf("%s/agent_%t/%s", provider, agent, name), func(t *testing.T) {
					p, task, _ := agentDrawFixture(t)
					task.APIConfig.ProviderCode, task.APIConfig.ProtocolType = provider, provider+"_async"
					task.FallbackConfigs = []*AIAPIConfigData{dispatchFixtureConfig("https://fallback.example.test", "/vip", "vip")}
					calls, receipts, downloads := 0, 0, 0
					if strings.HasPrefix(name, "gap") {
						task.agentTask.RequestedCount = 3
						task.Payload["generate_count"] = 3
					}
					task.agentReceipt = func(_ context.Context, ids []string, status string) error { receipts++; return nil }
					transport := agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
						switch {
						case r.URL.String() == task.APIConfig.APIEndpoint && r.Method == "POST":
							calls++
							return agentDrawHTTPResponse(200, []byte(reply)), nil
						case r.Method == "GET" && r.URL.Host == "cdn.example.test":
							downloads++
							res := agentDrawHTTPResponse(200, agentDrawPNG(t, 110))
							res.Header.Set("Content-Type", "image/png")
							return res, nil
						case r.Method == "PUT" && r.URL.Host == "bucket.example.test":
							return agentDrawHTTPResponse(200, nil), nil
						default:
							t.Errorf("unexpected dispatch: %s", r.Method)
							return nil, context.Canceled
						}
					})
					p.AgentHTTPClient = &http.Client{Transport: transport}
					if !agent {
						task.agentTask = nil
						old := http.DefaultTransport
						http.DefaultTransport = transport
						defer func() { http.DefaultTransport = old }()
						bucket := &url.URL{Scheme: "https", Host: "bucket.example.test"}
						p.cfg.COS.Domain = bucket.String()
						p.cosClient = cos.NewClient(&cos.BaseURL{BucketURL: bucket}, &http.Client{Transport: transport})
						p.cosClient.Conf.EnableCRC = false
					}
					got := p.executeAITask(task)
					if calls != 1 {
						t.Fatalf("creates=%d", calls)
					}
					if strings.HasPrefix(name, "gap") {
						if downloads != 2 {
							t.Fatalf("downloads=%d", downloads)
						}
						if agent {
							if got.AgentOutcome != "uncertain" || got.AgentManifest == nil || len(got.AgentManifest.Images) != 2 || got.AgentManifest.Images[0].Index != 0 || got.AgentManifest.Images[1].Index != 2 {
								t.Fatal("lost a native image slot")
							}
						} else if !slices.Equal(got.pendingImageSlots, []int{2}) || len(got.ResultURLs) != 2 {
							t.Fatalf("pending=%v delivered=%d", got.pendingImageSlots, len(got.ResultURLs))
						}
						return
					}
					if strings.HasPrefix(name, "state_") {
						if got.Success || got.ExternalTaskID != "job-A" || downloads != 0 || agent && (got.AgentOutcome != "uncertain" || receipts != 1) || !agent && !slices.Equal(got.pendingImageSlots, []int{1}) {
							t.Fatalf("lost or settled unverified job: outcome=%s id=%s pending=%v", got.AgentOutcome, got.ExternalTaskID, got.pendingImageSlots)
						}
						return
					}
					if receipts != 0 || downloads != 0 || got.Success || got.ExternalTaskID != "" || len(got.imageTaskIDs) != 0 || len(got.agentReceiptIDs) != 0 || agent && got.AgentOutcome != "uncertain" || !agent && !slices.Equal(got.pendingImageSlots, []int{1}) {
						t.Fatalf("accepted conflicting receipt: receipts=%d downloads=%d outcome=%s pending=%v", receipts, downloads, got.AgentOutcome, got.pendingImageSlots)
					}
				})
			}
		}
	}
}

func TestSyncImageOutputEvidence(t *testing.T) {
	image := base64.StdEncoding.EncodeToString(agentDrawPNG(t, 90))
	for _, tc := range []struct {
		name, body string
		allow      bool
	}{
		{"candidate", `{"candidates":[{"content":{"parts":[{"inlineData":{"data":"%s"}}]}}]}`, true},
		{"candidate_failed", `{"candidates":[{"status":"FAILED","content":{"parts":[{"inlineData":{"data":"%s"}}]}}]}`, false},
		{"part_failed", `{"candidates":[{"content":{"parts":[{"success":false,"inlineData":{"data":"%s"}}]}}]}`, false},
		{"inline_failed", `{"candidates":[{"content":{"parts":[{"inlineData":{"error":"blocked","data":"%s"}}]}}]}`, false},
		{"choice", `{"choices":[{"message":{"content":"![image](%s)"}}]}`, true},
		{"choice_failed", `{"choices":[{"success":false,"message":{"content":"![image](%s)"}}]}`, false},
		{"message_failed", `{"choices":[{"message":{"status":"failed","content":"![image](%s)"}}]}`, false},
	} {
		body := []byte(fmt.Sprintf(tc.body, image))
		t.Run(tc.name, func(t *testing.T) {
			p, task, _ := agentDrawFixture(t)
			bucket := &url.URL{Scheme: "https", Host: "bucket.example.test"}
			p.cfg.COS.Domain = bucket.String()
			uploads := 0
			p.cosClient = cos.NewClient(&cos.BaseURL{BucketURL: bucket}, &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Method != "PUT" || r.URL.Host != bucket.Host {
					t.Fatal("unexpected network call")
				}
				uploads++
				return agentDrawHTTPResponse(200, nil), nil
			})})
			p.cosClient.Conf.EnableCRC = false
			images, err := p.agentResponseImages(task.ctx, body, 1)
			if (err == nil) != tc.allow || (len(images) == 1) != tc.allow {
				t.Errorf("agent parsed %d images with err=%v", len(images), err)
			}
			task.agentTask = nil
			_, preview, raw, err := p.processImageHTTPResponse(task, &HTTPResponse{StatusCode: 200, Body: body})
			if (err == nil) != tc.allow || (preview != "") != tc.allow || (raw != "") != tc.allow || (uploads > 0) != tc.allow {
				t.Errorf("normal task uploads=%d err=%v", uploads, err)
			}
		})
	}
}
