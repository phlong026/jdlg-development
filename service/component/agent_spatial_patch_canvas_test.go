package component

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Use the actual dispatch fence and provider encoder. The second reference is
// the plan crop, which must never determine the aspect of the existing view.
func TestSpatialPatchFollowsSourceOnWire(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, ratio, size string
		width, height, outW, outH   int
		want                        string
	}{
		{"legacy_landscape", "legacy", "16:9", "2048x1152", 320, 180, 640, 360, "success"},
		{"portrait", "gemini", "9:16", "", 180, 320, 360, 640, "success"},
		{"wide_preset", "gemini", "21:9", "", 420, 180, 840, 360, "success"},
		{"rounded_landscape", "gemini", "16:9", "", 344, 192, 320, 180, "success"},
		{"custom_pixels", "pixels", "8:5", "2048x1280", 320, 200, 640, 400, "success"},
		{"unsupported_legacy", "legacy", "", "", 320, 240, 320, 240, "failed"},
		{"wrong_reply_shape", "legacy", "16:9", "2048x1152", 320, 180, 320, 240, "uncertain"},
		{"one_pixel_reply", "legacy", "1:1", "2048x2048", 250, 250, 1, 1, "uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, task, storage := agentDrawFixture(t)
			task.Prompt = "原房间\n画面比例：4:3\n风格卡名称：自然"
			task.Payload = map[string]any{
				"agent_purpose": "room_render", "agent_source_artifact_id": "art_old", "agent_reference_objects": []any{"page"}, "agent_target_reference_index": 1,
				"agent_crop_box":   map[string]any{"x": 10, "y": 10, "width": 20, "height": 20},
				"agent_repair_box": map[string]any{"x": 25, "y": 20, "width": 30, "height": 40},
				"aspect_ratio":     "4:3", "image_size": "2K",
			}
			switch tc.protocol {
			case "gemini":
				task.APIConfig.ProviderCode = "gemini"
				task.APIConfig.ProtocolType = "gemini_sync"
				task.APIConfig.APIEndpoint = "https://images.example.test/v1beta/models/gemini-image:generateContent"
				task.APIConfig.BodyTemplate = getGeminiDrawBodyTemplate(true)
			case "pixels":
				task.APIConfig.APIEndpoint = "https://api2.laozhang.ai/v1/images/generations"
				task.APIConfig.BodyTemplate = getLaoZhangGPTImage2VipDrawBodyTemplate(agentWebImageModel, "", true)
			}
			old := agentDrawSizedPNG(t, tc.width, tc.height, 10)
			page := agentDrawSizedPNG(t, 250, 250, 35)
			task.privateResolver = agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
				return []PrivateReferenceImage{{MIMEType: "image/png", Data: old}, {MIMEType: "image/png", Data: page}}, nil
			})
			dispatch, requests := 0, 0
			task.agentDispatch = func(context.Context) error { dispatch++; return nil }
			p.AgentHTTPClient = &http.Client{Transport: agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				var prompt, size string
				if tc.protocol == "pixels" {
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Fatal(err)
					}
					defer r.MultipartForm.RemoveAll()
					prompt, size = r.FormValue("prompt"), r.FormValue("size")
				} else {
					b, err := io.ReadAll(r.Body)
					if err != nil {
						t.Fatal(err)
					}
					var body map[string]any
					if err = json.Unmarshal(b, &body); err != nil {
						t.Fatal(err)
					}
					if tc.protocol == "gemini" {
						if !bytes.Contains(b, []byte(`"aspectRatio":"`+tc.ratio+`"`)) {
							t.Errorf("missing requested aspect %s", tc.ratio)
						}
						prompt = string(b)
					} else {
						prompt, _ = body["prompt"].(string)
						size, _ = body["size"].(string)
					}
				}
				if size != tc.size || !strings.Contains(prompt, "画面比例："+tc.ratio) || strings.Contains(prompt, "画面比例：4:3") || !strings.Contains(prompt, "风格卡名称：自然") {
					t.Errorf("request uses incorrect canvas: size=%s want %s, ratio=%s", size, tc.size, tc.ratio)
				}
				return agentDrawHTTPResponse(200, agentDrawImageResponse(agentDrawSizedPNG(t, tc.outW, tc.outH, 180))), nil
			})}
			result := p.executeAgentDrawTask(task)
			if result.AgentOutcome != tc.want || dispatch != requests || requests > 1 || result.PreDispatchFailure != (tc.want == "failed") || result.Success != (tc.want == "success") {
				t.Fatalf("outcome=%s err=%s dispatched=%d requests=%d", result.AgentOutcome, result.AgentErrorCode, dispatch, requests)
			}
			if tc.want != "success" {
				if len(storage.objects) != 0 || tc.want == "failed" && dispatch != 0 {
					t.Fatal("invalid canvas was sent or stored")
				}
				return
			}
			if len(storage.objects) == 0 || dispatch != 1 {
				t.Fatal("missing result")
			}
			got, err := png.Decode(bytes.NewReader(storage.objects[0].data))
			if err != nil || got.Bounds() != image.Rect(0, 0, tc.width, tc.height) {
				t.Fatal("original canvas changed", err)
			}
			pixel := func(x, y int) uint8 { return color.NRGBAModel.Convert(got.At(x, y)).(color.NRGBA).R }
			if pixel(3, 3) != 10 || pixel(tc.width*4/10, tc.height*4/10) != 180 {
				t.Fatal("patch did not respect original pixel mask")
			}
		})
	}
}
