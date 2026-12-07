package route

import "testing"

func TestValidateAIRequestSourceCanvas(t *testing.T) {
	for _, tc := range []struct {
		name, scene, canvas, main string
		width, height             interface{}
		wantError                 bool
	}{
		{"real main", "ai_draw_multi", "source", "https://example.com/main.png", 1200.0, 900.0, false},
		{"style only", "ai_draw_multi", "source", "", 1200.0, 900.0, true},
		{"missing width", "ai_draw_single", "source", "https://example.com/main.png", nil, 900.0, true},
		{"fractional width", "ai_draw_single", "source", "https://example.com/main.png", 1200.5, 900.0, true},
		{"size outside limit", "ai_draw_single", "source", "https://example.com/main.png", 100000.0, 100000.0, true},
		{"large photo without common divisor", "ai_draw_single", "source", "https://example.com/main.png", 7777.0, 6008.0, false},
		{"manual", "ai_draw_single", "4:3", "", nil, nil, false},
		{"new minnan source", "new_minnan_tool_image_to_image", "source", "https://example.com/main.png", 1200.0, 900.0, false},
		{"new minnan manual exact size", "new_minnan_tool_image_to_image", "manual", "https://example.com/main.png", 1200.0, 900.0, false},
		{"new minnan manual missing height", "new_minnan_tool_image_to_image", "manual", "https://example.com/main.png", 1200.0, nil, true},
		{"new minnan manual too large", "new_minnan_tool_image_to_image", "manual", "https://example.com/main.png", 5000.0, 5000.0, true},
		{"new minnan text source", "new_minnan_tool_text_to_image", "source", "https://example.com/main.png", 1200.0, 900.0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]interface{}{
				"canvas": tc.canvas, "original_image_url": tc.main,
				"source_width": tc.width, "source_height": tc.height, "width": tc.width, "height": tc.height,
				"reference_image_url": "https://example.com/style.png",
			}
			if err := validateAIRequestSourceCanvas(tc.scene, payload); (err != nil) != tc.wantError {
				t.Fatalf("validation error = %v, want error %v", err, tc.wantError)
			}
		})
	}
}
