package component

import (
	"fmt"
	"math"
	"testing"
)

func ratioDeviation(width, height, sourceWidth, sourceHeight int) float64 {
	return math.Abs(math.Log(float64(width*sourceHeight) / float64(height*sourceWidth)))
}

func assertLegalDrawProviderSize(t *testing.T, provider drawCanvasSize) {
	t.Helper()
	pixels := provider.width * provider.height
	if provider.width%16 != 0 || provider.height%16 != 0 ||
		max(provider.width, provider.height) > 3840 ||
		max(provider.width, provider.height) > 3*min(provider.width, provider.height) ||
		pixels < 655_360 || pixels > 8_294_400 {
		t.Fatalf("invalid upstream size: %+v", provider)
	}
}

func TestDrawRequestFollowsUploadedCanvas(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		want          string
	}{
		{"4:3", 1200, 900, "2048x1536"},
		{"26:17", 1300, 850, "1664x1088"},
		{"manual square", 1300, 850, "2048x2048"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canvas := "source"
			if tc.name == "manual square" {
				canvas = "1:1"
			}
			for _, model := range []string{"gpt-image-2.6-web", "gpt-image-2.5-sunburst-vip"} {
				payload := map[string]interface{}{
					"canvas": canvas, "quality": "hd",
					"source_width": tc.width, "source_height": tc.height,
				}
				ctx := &AITaskContext{
					TaskType: "ai_draw", Prompt: "preserve the main image",
					APIConfig: &AIAPIConfigData{
						ProviderCode: "gpt-image-2-vip", APIEndpoint: laoZhangImageGenerationEndpoint,
						BodyTemplate: getLaoZhangGPTImage2VipDrawBodyTemplate(model, "high", true),
					},
					Payload:   payload,
					ImageURLs: []string{"https://example.com/main.png", "https://example.com/style.png"},
				}
				body, err := (&RequestPool{}).buildRequestBody(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if body["size"] != tc.want {
					t.Errorf("%s size = %v, want %s", model, body["size"], tc.want)
				}
				images, ok := body["image"].([]interface{})
				if !ok || len(images) != 2 || images[0] != ctx.ImageURLs[0] || images[1] != ctx.ImageURLs[1] {
					t.Errorf("reference order changed: %v", body["image"])
				}
				for _, internal := range []string{"source_width", "source_height"} {
					if _, exists := body[internal]; exists {
						t.Errorf("internal field %s was sent to upstream", internal)
					}
				}
			}
		})
	}
}

func TestDrawSourcePlanUsesLegalProviderSizeAndExactOutputRatio(t *testing.T) {
	for _, tc := range []struct {
		name    string
		width   int
		height  int
		quality string
	}{
		{"non-aligned landscape", 1301, 853, "hd"},
		{"non-aligned portrait", 853, 1301, "hd"},
		{"panorama outside provider range", 1200, 120, "standard"},
		{"square ultra HD", 3000, 3000, "uhd"},
		{"4:3 phone photo", 8000, 6000, "uhd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]interface{}{
				"canvas": DrawCanvasFollowSource, "quality": tc.quality,
				"source_width": float64(tc.width), "source_height": float64(tc.height),
			}
			aspect, err := readDrawSourceAspect(payload)
			if err != nil {
				t.Fatal(err)
			}
			_, preferred := drawSourceQuality(payload)
			provider := drawSourceProviderSize(aspect, preferred)
			assertLegalDrawProviderSize(t, provider)
			target := aspect.outputSize(preferred)
			if !validDrawSourceOutputSize(target.width, target.height) ||
				target.width*tc.height != target.height*tc.width {
				t.Fatalf("target %+v does not keep %d:%d", target, tc.width, tc.height)
			}
		})
	}
}

func TestReadDrawSourceAspectKeepsRatioOfLargeIndivisibleSource(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
	}{
		{"render export", 7777, 6008},
		{"near square", 16000, 16001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			aspect, err := readDrawSourceAspect(map[string]interface{}{
				"source_width": float64(tc.width), "source_height": float64(tc.height),
			})
			if err != nil {
				t.Fatalf("readDrawSourceAspect error = %v", err)
			}
			if !validDrawSourceOutputSize(aspect.width, aspect.height) {
				t.Fatalf("reduced ratio %d:%d exceeds the output canvas limit", aspect.width, aspect.height)
			}
			if deviation := ratioDeviation(aspect.width, aspect.height, tc.width, tc.height); deviation > 0.005 {
				t.Fatalf("reduced ratio %d:%d drifts %.2f%% from %d:%d", aspect.width, aspect.height, deviation*100, tc.width, tc.height)
			}
		})
	}
}

func TestDrawSourceProviderSizeKeepsSourceRatioAtUltraHD(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
	}{
		{"near square", 1020, 962},
		{"landscape", 1762, 1179},
		{"portrait", 800, 1067},
		{"coarse wide", 2200, 1288},
		{"non-aligned landscape", 1301, 853},
		{"non-aligned portrait", 853, 1301},
		{"render export", 7777, 6008},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]interface{}{
				"canvas": DrawCanvasFollowSource, "quality": "uhd",
				"source_width": float64(tc.width), "source_height": float64(tc.height),
			}
			aspect, err := readDrawSourceAspect(payload)
			if err != nil {
				t.Fatal(err)
			}
			_, preferred := drawSourceQuality(payload)
			provider := drawSourceProviderSize(aspect, preferred)
			assertLegalDrawProviderSize(t, provider)
			t.Logf("%d:%d at uhd upstream size %dx%d", tc.width, tc.height, provider.width, provider.height)
			// The result is padded into the output canvas, so an upstream size
			// that drifts from the photo leaves white bars around the picture.
			if deviation := ratioDeviation(provider.width, provider.height, tc.width, tc.height); deviation > 0.01 {
				t.Fatalf("upstream size %dx%d drifts %.1f%% from %d:%d", provider.width, provider.height, deviation*100, tc.width, tc.height)
			}
			target := aspect.outputSize(preferred)
			if !validDrawSourceOutputSize(target.width, target.height) {
				t.Fatalf("output canvas %dx%d exceeds the limit for %d:%d", target.width, target.height, tc.width, tc.height)
			}
		})
	}
}

func TestDrawRequestFollowsLargeIndivisibleSource(t *testing.T) {
	const width, height = 7777, 6008
	for _, model := range []string{"gpt-image-2.6-web", "gpt-image-2.5-sunburst-vip"} {
		ctx := &AITaskContext{
			TaskType: "ai_draw", Prompt: "preserve the main image",
			APIConfig: &AIAPIConfigData{
				ProviderCode: "gpt-image-2-vip", APIEndpoint: laoZhangImageGenerationEndpoint,
				BodyTemplate: getLaoZhangGPTImage2VipDrawBodyTemplate(model, "high", true),
			},
			Payload: map[string]interface{}{
				"canvas": DrawCanvasFollowSource, "quality": "uhd",
				"source_width": width, "source_height": height,
			},
			ImageURLs: []string{"https://example.com/main.png"},
		}
		body, err := (&RequestPool{}).buildRequestBody(ctx)
		if err != nil {
			t.Fatalf("%s: %v", model, err)
		}
		size, _ := body["size"].(string)
		var upstreamWidth, upstreamHeight int
		if _, err := fmt.Sscanf(size, "%dx%d", &upstreamWidth, &upstreamHeight); err != nil {
			t.Fatalf("%s size = %v, want WxH", model, body["size"])
		}
		if deviation := ratioDeviation(upstreamWidth, upstreamHeight, width, height); deviation > 0.01 {
			t.Fatalf("%s size = %s, drifts %.1f%% from %d:%d", model, size, deviation*100, width, height)
		}
	}
}

// Upstream sizes requested before tall, coarse ratios were kept whole at ultra
// HD. None of these may change.
func TestDrawSourceProviderSizeKeepsExistingSizes(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		quality, want string
	}{
		{"16:9 standard", 2048, 1152, "standard", "1280x720"},
		{"16:9 hd", 2048, 1152, "hd", "2048x1152"},
		{"16:9 uhd", 2048, 1152, "uhd", "3840x2160"},
		{"4:3 uhd", 4096, 3072, "uhd", "3264x2448"},
		{"3:4 uhd", 1440, 1920, "uhd", "2448x3264"},
		{"3:2 uhd", 6000, 4000, "uhd", "3504x2336"},
		{"square uhd", 3000, 3000, "uhd", "2880x2880"},
		{"coarse 16:9 5000x2797 uhd", 5000, 2797, "uhd", "3840x2144"},
		{"coarse 16:9 5504x3072 uhd", 5504, 3072, "uhd", "3440x1920"},
		{"21:9 uhd", 1512, 680, "uhd", "3024x1360"},
		{"coarse wide 1278x629 uhd", 1278, 629, "uhd", "3840x1888"},
		{"panorama uhd", 1200, 120, "uhd", "3840x1280"},
		{"near square standard", 1020, 962, "standard", "1280x1200"},
		{"near square hd", 1020, 962, "hd", "2048x1936"},
		{"landscape standard", 1762, 1179, "standard", "1280x864"},
		{"landscape hd", 1762, 1179, "hd", "2048x1376"},
		{"portrait standard", 800, 1067, "standard", "960x1280"},
		{"portrait hd", 800, 1067, "hd", "1536x2048"},
		{"coarse wide standard", 2200, 1288, "standard", "1280x752"},
		{"coarse wide hd", 2200, 1288, "hd", "2048x1200"},
		{"non-aligned landscape hd", 1301, 853, "hd", "2048x1344"},
		{"non-aligned portrait hd", 853, 1301, "hd", "1344x2048"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]interface{}{
				"canvas": DrawCanvasFollowSource, "quality": tc.quality,
				"source_width": float64(tc.width), "source_height": float64(tc.height),
			}
			aspect, err := readDrawSourceAspect(payload)
			if err != nil {
				t.Fatal(err)
			}
			_, preferred := drawSourceQuality(payload)
			provider := drawSourceProviderSize(aspect, preferred)
			if got := fmt.Sprintf("%dx%d", provider.width, provider.height); got != tc.want {
				t.Fatalf("upstream size = %s, want %s", got, tc.want)
			}
		})
	}
}
