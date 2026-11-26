package route

import (
	"fmt"
	"strings"

	"service/component"
)

func designCanvasPayload(canvas, mainURL string, width, height int) (map[string]interface{}, error) {
	canvas = strings.TrimSpace(canvas)
	if canvas == "" {
		return nil, nil
	}
	fields := map[string]interface{}{"canvas": canvas}
	if canvas != component.DrawCanvasFollowSource {
		return fields, nil
	}
	mainURL = strings.TrimSpace(mainURL)
	if mainURL == "" {
		return nil, fmt.Errorf("请先上传主图，或手动选择画面比例")
	}
	fields["original_image_url"] = mainURL
	fields["source_width"] = width
	fields["source_height"] = height
	if err := component.ValidateDrawSourceCanvas(fields); err != nil {
		return nil, err
	}
	return fields, nil
}
