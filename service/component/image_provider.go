package component

import (
	"bytes"
	"fmt"
	"image"
)

var nanoBananaAspects = []drawCanvasSize{
	{1, 1}, {4, 3}, {3, 4}, {3, 2}, {2, 3}, {16, 9}, {9, 16}, {21, 9},
	{4, 5}, {5, 4}, {4, 1}, {1, 4}, {8, 1}, {1, 8},
}

func isNanoBananaConfig(cfg *AIAPIConfigData) bool {
	if !isGeminiGenerateContentConfig(cfg) {
		return false
	}
	switch extractModelFromEndpoint(cfg.APIEndpoint) {
	case nanoBanana21, nanoBanana3:
		return true
	}
	return false
}

// Check the original bytes before any canvas fitting. A 2K panorama can
// exceed 3840 on one side while still having only about four megapixels.
func validateNanoBanana4K(task *AITaskContext, data []byte) error {
	if task == nil || !isNanoBananaConfig(task.APIConfig) || imageTaskQuality(task.Payload) != "4K" {
		return nil
	}
	header, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !validDrawGeneratedImageSize(header.Width, header.Height) || max(header.Width, header.Height) < 3840 || header.Width*header.Height < 3840*2160 {
		return fmt.Errorf("上游未返回符合 4K 档要求的图片，已停止自动补发")
	}
	return nil
}

// Keep provider dimensions and the final canvas on the same tier as routing.
func imageSizePayload(task *AITaskContext) map[string]interface{} {
	if task.agentTask == nil || !isLaoZhangImageRoute(task.APIConfig) {
		return task.Payload
	}
	return map[string]interface{}{"image_size": imageTaskQuality(task.Payload), "aspect_ratio": GetAspectRatioFromPayload(task.Payload)}
}
