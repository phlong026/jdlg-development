package component

import (
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
)

func dispatchFixtureConfig(server, path, model string) *AIAPIConfigData {
	return &AIAPIConfigData{
		TaskType: "ai_draw", ProviderCode: "gpt-image-2-vip", ProtocolType: "openai_image_sync",
		Method: http.MethodPost, APIEndpoint: server + path,
		BodyTemplate: getLaoZhangGPTImage2VipDrawBodyTemplate(model, "", false),
	}
}

func TestImageAttemptsDoNotReplayUnknownOutcome(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		truncated bool
		fallbacks int32
	}{
		{"capacity", 503, `{"error":{"code":"model_not_available"}}`, false, 1},
		{"image", 503, `{"url":"https://example.test/a","error":{"code":"model_not_available"}}`, false, 0},
		{"inline", 503, `{"b64_json":"data","error":{"code":"model_not_available"}}`, false, 0},
		{"choices", 429, `{"choices":[{}],"error":{"code":"rate_limit_error"}}`, false, 0},
		{"job_in_error", 429, `{"error":{"task_id":"job1","code":"rate_limit_error"}}`, false, 0},
		{"accepted_note", 503, `{"error":{"code":"model_not_available","message":"generation accepted"}}`, false, 0},
		{"null_error", 400, `{"error":null}`, false, 0},
		{"mixed_errors", 429, `{"error":{"code":"timeout"},"error":{"code":"rate_limit_error"}}`, false, 0},
		{"conflicting_codes", 503, `{"error":{"code":"timeout","code":"model_not_available"}}`, false, 0},
		{"truncated", 503, `{"error":{"code":"model_not_available"}}`, true, 0},
		{"disconnected", 0, "", false, 0},
		{"upstream_timeout", 504, "", false, 0},
		{"ambiguous_503", 503, `{"error":{"message":"unknown"}}`, false, 0},
		{"empty_success", 200, `{}`, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var primary, fallback atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("unexpected method %s", r.Method)
				}
				if r.URL.Path == "/vip" {
					fallback.Add(1)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if r.URL.Path != "/web" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				primary.Add(1)
				if tc.status == 0 {
					panic(http.ErrAbortHandler)
				}
				if tc.truncated {
					w.Header().Set("Content-Length", "1024")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			web := dispatchFixtureConfig(s.URL, "/web", config.LaoZhangWebImageModel)
			vip := dispatchFixtureConfig(s.URL, "/vip", config.LaoZhangVIPFallbackImageModel)
			task := CreateAITaskContext("attempt", 1, "ai_draw", web, []*AIAPIConfigData{vip}, nil, "draw", "", nil)
			defer task.Cancel()
			result := (&RequestPool{}).executeAITask(task)
			if result.Success || primary.Load() != 1 || fallback.Load() != tc.fallbacks {
				t.Fatalf("success=%t web=%d vip=%d, want false/1/%d", result.Success, primary.Load(), fallback.Load(), tc.fallbacks)
			}
		})
	}
}

func TestImageFallbackDoesNotReplayUncertainOrCompletedSlot(t *testing.T) {
	img := encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 64, 64)), false)
	var primary, fallback, other atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			w.WriteHeader(http.StatusOK)
			return
		}
		switch r.URL.Path {
		case "/web":
			switch primary.Add(1) {
			case 1:
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded"}}`)
				return
			case 2:
				panic(http.ErrAbortHandler)
			}
		case "/vip":
			fallback.Add(1)
		default:
			other.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(img)
	}))
	defer s.Close()
	bucket, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := cos.NewClient(&cos.BaseURL{BucketURL: bucket}, s.Client())
	client.Conf.EnableCRC = false
	pool := &RequestPool{cosClient: client, cfg: &config.Config{COS: config.COSConfig{Domain: s.URL}}}
	web := dispatchFixtureConfig(s.URL, "/web", config.LaoZhangWebImageModel)
	vip := dispatchFixtureConfig(s.URL, "/vip", config.LaoZhangVIPFallbackImageModel)
	task := CreateAITaskContext("partial", 1, "ai_draw", web, []*AIAPIConfigData{vip, dispatchFixtureConfig(s.URL, "/last", "next")}, map[string]interface{}{"generate_count": 3}, "draw", "", nil)
	defer task.Cancel()
	result := pool.executeAITask(task)
	if primary.Load() != 3 || fallback.Load() != 1 || other.Load() != 0 || len(result.ResultURLs) != 2 || !result.Success {
		t.Fatalf("web=%d vip=%d other=%d delivered=%d success=%t, want 3/1/0/2/true", primary.Load(), fallback.Load(), other.Load(), len(result.ResultURLs), result.Success)
	}
}
