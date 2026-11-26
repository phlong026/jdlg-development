package component

import "testing"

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
			pixels := provider.width * provider.height
			if provider.width%16 != 0 || provider.height%16 != 0 ||
				max(provider.width, provider.height) > 3840 ||
				max(provider.width, provider.height) > 3*min(provider.width, provider.height) ||
				pixels < 655_360 || pixels > 8_294_400 {
				t.Fatalf("invalid upstream size: %+v", provider)
			}
			target := aspect.outputSize(preferred)
			if !validDrawSourceOutputSize(target.width, target.height) ||
				target.width*tc.height != target.height*tc.width {
				t.Fatalf("target %+v does not keep %d:%d", target, tc.width, tc.height)
			}
		})
	}
}
