package component

import (
	"context"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
)

func drawTestConfig(host, name string) *AIAPIConfigData {
	return &AIAPIConfigData{TaskType: "ai_draw", ProviderCode: "gpt-image-2-vip", ProtocolType: "openai_image_sync", Method: "POST", APIEndpoint: host + "/" + name,
		BodyTemplate: getLaoZhangGPTImage2VipDrawBodyTemplate("gpt-image-2.6-web", "", false)}
}

func TestImageUncertainOrPermanentFailureNeverResends(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"connection lost", 0, ""}, {"upstream timeout", 504, ""}, {"invalid input", 400, ""}, {"auth", 401, ""}, {"moderation", 451, ""},
		{"quota", 429, "insufficient_user_quota"}, {"gateway timeout", 408, ""}, {"empty success", 200, "{}"}, {"result storage failed", 200, `{"data":[{"b64_json":"YQ=="}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var primary, fallback atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/first" {
					fallback.Add(1)
					w.WriteHeader(503)
					return
				}
				primary.Add(1)
				if tc.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			secondary := drawTestConfig(s.URL, "second")
			secondary.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(sunburst26, "", false)
			task := CreateAITaskContext("no-replay", 1, "ai_draw", drawTestConfig(s.URL, "first"), []*AIAPIConfigData{secondary}, map[string]interface{}{"generate_count": 2}, "draw", "", nil)
			defer task.Cancel()
			result := (&RequestPool{}).executeAITask(task)
			if result.Success || primary.Load() != 2 || fallback.Load() != 0 {
				t.Fatalf("success=%t primary=%d fallback=%d; want exactly two primary sends and no replay", result.Success, primary.Load(), fallback.Load())
			}
		})
	}
}

func TestImageFallbackOnlyForRejectedSlot(t *testing.T) {
	img := encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 64, 64)), false)
	var primary, fallback, third atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			w.WriteHeader(200)
			return
		}
		switch r.URL.Path {
		case "/first":
			switch primary.Add(1) {
			case 1:
				w.WriteHeader(429)
				fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
				return
			case 2:
				panic(http.ErrAbortHandler)
			}
		case "/second":
			fallback.Add(1)
		default:
			third.Add(1)
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(img)
	}))
	defer s.Close()
	bucket, _ := url.Parse(s.URL)
	client := cos.NewClient(&cos.BaseURL{BucketURL: bucket}, s.Client())
	client.Conf.EnableCRC = false
	pool := &RequestPool{cosClient: client, cfg: &config.Config{COS: config.COSConfig{Domain: s.URL}}}
	second := drawTestConfig(s.URL, "second")
	second.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate("gpt-image-2.6-sunburst", "", false)
	task := CreateAITaskContext("partial", 1, "ai_draw", drawTestConfig(s.URL, "first"), []*AIAPIConfigData{second, drawTestConfig(s.URL, "third")}, map[string]interface{}{"generate_count": 3}, "draw", "", nil)
	defer task.Cancel()
	result := pool.executeAITask(task)
	if primary.Load() != 3 || fallback.Load() != 1 || third.Load() != 0 || len(result.ResultURLs) != 2 || !result.Success {
		t.Fatalf("primary=%d secondary=%d third=%d delivered=%d", primary.Load(), fallback.Load(), third.Load(), len(result.ResultURLs))
	}
}

func TestImageProviderTimeoutDoesNotReplay(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(503)
	}))
	defer s.Close()
	task := CreateAITaskContext("deadline", 1, "ai_draw", drawTestConfig(s.URL, "first"), []*AIAPIConfigData{drawTestConfig(s.URL, "second")}, nil, "draw", "", nil)
	defer task.Cancel()
	var cancel context.CancelFunc
	task.ctx, cancel = context.WithTimeout(task.ctx, 50*time.Millisecond)
	defer cancel()
	out := (&RequestPool{}).executeAITask(task)
	if out.Success || calls.Load() != 0 || len(out.AttemptedEndpoints) != 0 {
		t.Fatalf("attempts=%d endpoints=%v", calls.Load(), out.AttemptedEndpoints)
	}
}

func TestImageCapacityRequiresPositiveEvidence(t *testing.T) {
	for _, tc := range []struct {
		status int
		text   string
		allow  bool
	}{
		{503, "", false}, {503, "<html>gateway connection lost</html>", false},
		{503, `{"error":{"code":"upstream_reset"}}`, false},
		{429, `{"error":{"code":"insufficient_user_quota"}}`, false},
		{429, `{"error":{"code":"rate_limit_exceeded","message":"insufficient balance"}}`, false},
		{429, `{"error":{"code":"rate_limit_exceeded"}}`, true},
		{503, `{"error":{"code":"no_available_channel"}}`, true},
		{504, `{"error":{"code":"no_available_channel"}}`, false},
	} {
		if canSwitchImageProvider(imageProviderFailure(tc.status, []byte(tc.text), fmt.Errorf("failure"))) != tc.allow {
			t.Errorf("unsafe classification %d %s", tc.status, tc.text)
		}
	}
}

func TestImageAttemptsStopAfterSecondaryAndDuringUncertainRead(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if truncated {
				w.Header().Set("Content-Length", "1024")
			}
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":{"code":"model_not_available"}}`)
		}))
		second := drawTestConfig(srv.URL, "second")
		second.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(sunburst26, "", false)
		task := CreateAITaskContext("max-two", 1, "ai_draw", drawTestConfig(srv.URL, "first"), []*AIAPIConfigData{second, drawTestConfig(srv.URL, "third")}, nil, "test", "", nil)
		out := (&RequestPool{}).executeAITask(task)
		task.Cancel()
		srv.Close()
		want := int32(2)
		if truncated {
			want = 1
		}
		if out.Success || calls.Load() != want {
			t.Fatalf("truncated=%v got=%d, want=%d", truncated, calls.Load(), want)
		}
	}
}

func TestImageMixedCostEstimate(t *testing.T) {
	result := &AITaskResult{UsedModel: "gpt-image-2.6-web", ImageModels: []string{"gpt-image-2.6-web", "gemini-nano-banana-3"}}
	if got := imageTaskEstimateFen(result, 2, "2K", 0); got != 43 {
		t.Errorf("mixed cost=%d", got)
	}
	result.ImageModels = []string{"gemini-nano-banana-2.1", "gemini-nano-banana-3"}
	if got := imageTaskEstimateFen(result, 2, "4K", 0); got != 77 {
		t.Errorf("ultra cost=%d", got)
	}
}

func TestExpiredQueuedDrawSettlesWithoutStarting(t *testing.T) {
	task := CreateAITaskContext("queue-expired", 1, "ai_draw", drawTestConfig("https://example.test", "first"), nil, nil, "", "", nil)
	task.Cancel()
	called := false
	task.agentDispatch = func(ctx context.Context) error { called = true; return ctx.Err() }
	result := (&RequestPool{}).executeAITask(task)
	if called || !result.PreDispatchFailure || result.AgentOutcome == "unchanged" || result.Success {
		t.Fatal("unsent expired drawing must settle/refund without a dispatch mark")
	}
}

func TestImageNetworkLeavesTimeToStoreResult(t *testing.T) {
	task := CreateAITaskContext("tight-4k", 1, "ai_draw", drawTestConfig("https://example.test", "first"), nil, nil, "", "", nil)
	defer task.Cancel()
	ctx, cancel := context.WithTimeout(task.ctx, 400*time.Second)
	defer cancel()
	task.ctx = ctx
	tracked, finish, err := beginImageAttempt(task, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer finish(false, nil)
	got := imageNetworkTimeout(tracked, 540*time.Second)
	if got < 369*time.Second || got > 370*time.Second || imageNetworkTimeout(ctx, 540*time.Second) != 540*time.Second {
		t.Fatalf("timeout=%v", got)
	}
}
