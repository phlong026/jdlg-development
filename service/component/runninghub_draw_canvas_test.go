package component

import (
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	cos "github.com/tencentyun/cos-go-sdk-v5"

	"service/config"
)

func TestRunningHubStoredImagesUseSelectedCanvas(t *testing.T) {
	origin := encodeDrawSourceFixture(t, image.NewRGBA(image.Rect(0, 0, 64, 32)), false)
	for _, tc := range []struct {
		name    string
		payload map[string]interface{}
		want    image.Point
	}{
		{"follow source 4:3", map[string]interface{}{
			"tool_code": "new_minnan_tool", "canvas": DrawCanvasFollowSource,
			"source_width": 1200.0, "source_height": 900.0,
		}, image.Pt(2048, 1536)},
		{"follow source 26:17", map[string]interface{}{
			"tool_code": "new_minnan_tool", "canvas": DrawCanvasFollowSource,
			"source_width": 1300.0, "source_height": 850.0,
		}, image.Pt(2028, 1326)},
		{"manual same ratio", map[string]interface{}{
			"tool_code": "new_minnan_tool", "canvas": DrawCanvasManualSize,
			"width": 128, "height": 64,
		}, image.Pt(128, 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type file struct {
				body        []byte
				contentType string
			}
			files := make(map[string]file)
			var filesMu sync.Mutex
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodGet && req.URL.Path == "/provider.png" {
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(origin)
					return
				}
				filesMu.Lock()
				defer filesMu.Unlock()
				if req.Method == http.MethodPut {
					data, err := io.ReadAll(req.Body)
					if err != nil {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					files[req.URL.Path] = file{data, req.Header.Get("Content-Type")}
					w.WriteHeader(http.StatusOK)
					return
				}
				data, exists := files[req.URL.Path]
				if req.Method != http.MethodGet || !exists {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", data.contentType)
				_, _ = w.Write(data.body)
			}))
			defer server.Close()

			bucketURL, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			client := cos.NewClient(&cos.BaseURL{BucketURL: bucketURL}, server.Client())
			client.Conf.EnableCRC = false
			pool := &RequestPool{cosClient: client, cfg: &config.Config{COS: config.COSConfig{Domain: server.URL}}}
			task := CreateAITaskContext("runninghub-canvas-test", 1, "ai_draw", &AIAPIConfigData{
				ProtocolType: "runninghub_async",
			}, nil, tc.payload, "", "", nil)
			defer task.Cancel()
			providerResponse := map[string]interface{}{
				"results": []interface{}{map[string]interface{}{"url": server.URL + "/provider.png"}},
			}
			_, preview, raw, err := pool.processRunningHubSuccessResponse(task, providerResponse, "demo-task", "SUCCESS", 1)
			if err != nil || len(preview) != 1 || len(raw) != 1 {
				t.Fatalf("expected stored preview and raw image, got %v, %v, %v", preview, raw, err)
			}
			for _, result := range []string{preview[0], raw[0]} {
				response, err := server.Client().Get(result)
				if err != nil {
					t.Fatal(err)
				}
				header, _, decodeErr := image.DecodeConfig(response.Body)
				response.Body.Close()
				if response.StatusCode != http.StatusOK || decodeErr != nil || image.Pt(header.Width, header.Height) != tc.want {
					t.Fatalf("stored image dimensions = %dx%d, HTTP %d, error = %v, want %v", header.Width, header.Height, response.StatusCode, decodeErr, tc.want)
				}
			}
		})
	}
}
