package component

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

const (
	DrawCanvasFollowSource = "source"
	DrawCanvasManualSize   = "manual"

	drawProviderSizeStep  = 16
	drawProviderMaxEdge   = 3840
	drawProviderMinPixels = 655_360
	drawProviderMaxPixels = 8_294_400
)

type drawCanvasSize struct {
	width, height int
}

func isDrawCanvasFollowSource(payload map[string]interface{}) bool {
	canvas, _ := payload["canvas"].(string)
	return strings.TrimSpace(canvas) == DrawCanvasFollowSource
}

func ValidateDrawSourceCanvas(payload map[string]interface{}) error {
	if !isDrawCanvasFollowSource(payload) {
		return nil
	}
	_, err := readDrawSourceAspect(payload)
	return err
}

func readDrawSourceAspect(payload map[string]interface{}) (drawCanvasSize, error) {
	width := drawSourceDimension(payload["source_width"])
	height := drawSourceDimension(payload["source_height"])
	if width == 0 || height == 0 {
		return drawCanvasSize{}, fmt.Errorf("无法识别主图尺寸，请重新上传或手动选择画面比例")
	}
	// The output canvas is a whole-number multiple of the reduced ratio, so a
	// large photo whose sides share no divisor would need a canvas at least as
	// large as the photo itself. Shrink the ratio until that canvas fits; the
	// difference of a pixel or two is padded when the result is stored.
	aspect := drawCanvasSize{width, height}.aspect()
	for divisor := 2; !validDrawSourceOutputSize(aspect.width, aspect.height); divisor++ {
		aspect = drawCanvasSize{(width + divisor - 1) / divisor, (height + divisor - 1) / divisor}.aspect()
	}
	return aspect, nil
}

// ValidateDrawManualSize validates explicit output dimensions before a task is charged.
func ValidateDrawManualSize(payload map[string]interface{}) error {
	_, err := readDrawManualSize(payload)
	return err
}

func readDrawManualSize(payload map[string]interface{}) (drawCanvasSize, error) {
	size := drawCanvasSize{drawSourceDimension(payload["width"]), drawSourceDimension(payload["height"])}
	if !validDrawSourceOutputSize(size.width, size.height) {
		return drawCanvasSize{}, fmt.Errorf("请输入有效的自定义画布尺寸")
	}
	return size, nil
}

func isNewMinnanManualCanvas(payload map[string]interface{}) bool {
	canvas, _ := payload["canvas"].(string)
	return payload["tool_code"] == "new_minnan_tool" && strings.TrimSpace(canvas) == DrawCanvasManualSize
}

func (size drawCanvasSize) aspect() drawCanvasSize {
	divisor := greatestCommonDivisor(size.width, size.height)
	return drawCanvasSize{size.width / divisor, size.height / divisor}
}

func drawSourceDimension(value interface{}) int {
	// Requests and queued task JSON decode numbers as float64.
	var dimension float64
	switch v := value.(type) {
	case float64:
		dimension = v
	case int:
		dimension = float64(v)
	case int64:
		dimension = float64(v)
	case json.Number:
		dimension, _ = v.Float64()
	}
	if !(dimension >= 1 && dimension <= maxDrawSourceOutputEdge) || math.Trunc(dimension) != dimension {
		return 0
	}
	return int(dimension)
}

func greatestCommonDivisor(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func drawSourceQuality(payload map[string]interface{}) (tier string, preferredLongEdge int) {
	switch strings.ToUpper(GetImageSizeFromPayload(payload)) {
	case "1K":
		return "1K", 1280
	case "4K":
		return "4K", 3840
	default:
		return "2K", 2048
	}
}

func drawSourceProviderSize(aspect drawCanvasSize, preferredLongEdge int) drawCanvasSize {
	longRatio, shortRatio := max(aspect.width, aspect.height), min(aspect.width, aspect.height)
	if longRatio <= 3*shortRatio {
		// Both reduced sides multiplied by a multiple of 16 meet the pixel
		// alignment rule. Favor the largest legal exact size at this tier.
		for scale := preferredLongEdge / longRatio / drawProviderSizeStep * drawProviderSizeStep; scale >= drawProviderSizeStep; scale -= drawProviderSizeStep {
			width, height := aspect.width*scale, aspect.height*scale
			pixels := width * height
			if pixels >= drawProviderMinPixels && pixels <= drawProviderMaxPixels {
				return drawCanvasSize{width, height}
			}
		}
	}

	// No aligned canvas at this tier can represent the source ratio exactly.
	// Find a legal upstream size around the requested edge. Storage restores
	// the exact ratio with padding if the returned image needs it.
	for distance := 0; distance <= drawProviderMaxEdge; distance += drawProviderSizeStep {
		for _, longEdge := range []int{preferredLongEdge - distance, preferredLongEdge + distance} {
			if longEdge < drawProviderSizeStep || longEdge > drawProviderMaxEdge {
				continue
			}
			minShort := max(
				roundUpDrawProviderStep((drawProviderMinPixels+longEdge-1)/longEdge),
				roundUpDrawProviderStep((longEdge+2)/3),
			)
			maxShort := min(longEdge, drawProviderMaxPixels/longEdge/drawProviderSizeStep*drawProviderSizeStep)
			if minShort > maxShort {
				continue
			}
			fitted := int(math.Round(float64(longEdge*shortRatio)/float64(longRatio*drawProviderSizeStep))) * drawProviderSizeStep
			if fitted > maxShort {
				// The pixel cap leaves too few rows for this ratio at this edge.
				// A shorter long edge keeps the picture whole instead of padded.
				continue
			}
			shortEdge := max(fitted, minShort)
			if aspect.width >= aspect.height {
				return drawCanvasSize{longEdge, shortEdge}
			}
			return drawCanvasSize{shortEdge, longEdge}
		}
	}
	// The documented ranges always include a 1024x1024 square.
	return drawCanvasSize{1024, 1024}
}

func roundUpDrawProviderStep(value int) int {
	return (value + drawProviderSizeStep - 1) / drawProviderSizeStep * drawProviderSizeStep
}

func (aspect drawCanvasSize) outputSize(preferredLongEdge int) drawCanvasSize {
	scale := max(1, preferredLongEdge/max(aspect.width, aspect.height))
	for aspect.width*aspect.height*scale*scale > maxDrawSourceOutputPixels {
		scale--
	}
	return drawCanvasSize{aspect.width * scale, aspect.height * scale}
}

func closestDrawAspect(aspect drawCanvasSize, presets []drawCanvasSize) string {
	ratio := float64(aspect.width) / float64(aspect.height)
	best := presets[0]
	bestDistance := math.Inf(1)
	for _, candidate := range presets {
		distance := math.Abs(math.Log(ratio * float64(candidate.height) / float64(candidate.width)))
		if distance < bestDistance {
			best, bestDistance = candidate, distance
		}
	}
	return fmt.Sprintf("%d:%d", best.width, best.height)
}

var drawSourceFallbackAspects = []drawCanvasSize{
	{1, 1}, {4, 3}, {3, 4}, {3, 2}, {2, 3}, {16, 9}, {9, 16}, {21, 9},
}

var drawSourceLegacyGPTAspects = []drawCanvasSize{{1, 1}, {16, 9}, {9, 16}}
