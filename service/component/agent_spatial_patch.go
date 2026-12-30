package component

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	"service/config"
	"service/model"
)

// Allow small differences caused by the provider's pixel alignment. Larger
// changes in framing make the location of a percentage mask unreliable.
func compatibleRepairCanvas(a, b drawCanvasSize) bool {
	x, y := int64(a.width)*int64(b.height), int64(a.height)*int64(b.width)
	return min(x, y) > 0 && 100*max(x, y) <= 102*min(x, y)
}

func repairCanvas(data []byte) (drawCanvasSize, error) {
	if len(data) == 0 || len(data) > AgentDrawMaxImageBytes {
		return drawCanvasSize{}, ErrComposeInvalid
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" && format != "png" && format != "webp" ||
		cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > AgentDrawMaxPixels {
		return drawCanvasSize{}, ErrComposeInvalid
	}
	return drawCanvasSize{cfg.Width, cfg.Height}, nil
}

// The source artifact is the first private image. Correct the provider's
// request copy only, leaving the original billing and replay payload intact.
func setRepairCanvas(clean *AITaskContext) (string, error) {
	source, err := repairCanvas(clean.agentImages[0].Data)
	if err != nil {
		return "", err
	}
	var requested drawCanvasSize
	var ratio, pixels string
	cfg := clean.APIConfig
	name := resolveConfiguredModel(cfg)
	if isGPTImage2VipConfig(cfg) && (name == agentWebImageModel || name == config.LaoZhangConfiguredWebImageModel || name == config.LaoZhangVIPFallbackImageModel || name == "gpt-image-2.5-flare-vip") {
		_, edge := drawSourceQuality(imageSizePayload(clean))
		requested = drawSourceProviderSize(source.aspect(), edge)
		pixels = fmt.Sprintf("%dx%d", requested.width, requested.height)
		aspect := requested.aspect()
		ratio = fmt.Sprintf("%d:%d", aspect.width, aspect.height)
	} else {
		presets := drawSourceFallbackAspects
		if isGPTImage2VipConfig(cfg) {
			presets = drawSourceLegacyGPTAspects
		} else if isNanoBananaConfig(cfg) {
			presets = nanoBananaAspects
		}
		ratio = closestDrawAspect(source, presets)
		if _, err := fmt.Sscanf(ratio, "%d:%d", &requested.width, &requested.height); err != nil || !supportedAspectRatios[ratio] {
			return "", ErrComposeInvalid
		}
	}
	if !compatibleRepairCanvas(source, requested) {
		return "", ErrComposeInvalid
	}
	previous := GetAspectRatioFromPayload(clean.Payload)
	clean.Prompt = strings.Replace(clean.Prompt, "\n画面比例："+previous, "\n画面比例："+ratio, 1)
	clean.Payload["aspect_ratio"] = ratio
	return pixels, nil
}

// The provider returns a complete edit. Clip its contribution to the detected
// defect. Coordinates belong to the existing rendering, not the PDF plan.
func composeRoomRepair(original, edit []byte, box model.AgentImageRegion) ([]byte, error) {
	if !box.Valid() || box.Width*box.Height > 5000 {
		return nil, ErrComposeInvalid
	}
	a, err := repairCanvas(original)
	if err != nil {
		return nil, err
	}
	b, err := repairCanvas(edit)
	if err != nil || !compatibleRepairCanvas(a, b) || box.Width*float64(b.width) < 100 || box.Height*float64(b.height) < 100 {
		return nil, ErrComposeInvalid
	}
	old, _, err := image.Decode(bytes.NewReader(original))
	if err != nil || old.Bounds() != image.Rect(0, 0, a.width, a.height) {
		return nil, ErrComposeInvalid
	}
	fresh, _, err := image.Decode(bytes.NewReader(edit))
	if err != nil || fresh.Bounds() != image.Rect(0, 0, b.width, b.height) {
		return nil, ErrComposeInvalid
	}
	x := func(v float64) int { return int(v * float64(a.width) / 100) }
	y := func(v float64) int { return int(v * float64(a.height) / 100) }
	dst := image.Rect(x(box.X), y(box.Y), x(box.X+box.Width), y(box.Y+box.Height))
	if dst.Empty() {
		return nil, ErrComposeInvalid
	}
	out := image.NewNRGBA(old.Bounds())
	draw.Draw(out, out.Bounds(), old, old.Bounds().Min, draw.Src)
	// One uniform transform, clipped to the target rectangle. This centers
	// rounding differences without stretching either axis or painting outside.
	scale := max(float64(a.width)/float64(b.width), float64(a.height)/float64(b.height))
	dx := (float64(a.width) - scale*float64(b.width)) / 2
	dy := (float64(a.height) - scale*float64(b.height)) / 2
	xdraw.BiLinear.Transform(out.SubImage(dst).(*image.NRGBA), f64.Aff3{scale, 0, dx, 0, scale, dy}, fresh, fresh.Bounds(), draw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil || buf.Len() > AgentDrawMaxImageBytes {
		return nil, ErrComposeInvalid
	}
	return buf.Bytes(), nil
}

func repairRegion(task *AITaskContext) (*model.AgentImageRegion, error) {
	raw, exists := task.Payload["agent_repair_box"]
	if !exists {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	var box model.AgentImageRegion
	index, indexErr := agentTargetReferenceIndex(task)
	if err != nil || indexErr != nil || index != 1 || len(task.agentImages) != 2 || json.Unmarshal(data, &box) != nil || !box.Valid() || box.Width*box.Height > 5000 {
		return nil, &agentDrawError{code: "reference_invalid"}
	}
	return &box, nil
}
