package component

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"

	xdraw "golang.org/x/image/draw"
)

const (
	maxDrawSourceOutputEdge   = 16384
	maxDrawSourceOutputPixels = 16 << 20
	// The limit for upstream results only guards against runaway images, so it
	// must not reuse the output canvas limit: gemini's 4K 16:9 result is 5504×3072,
	// just above that limit, and rejecting it discarded paid-for results.
	// 32<<20 is 8192×4096, about twice the largest 4K result seen.
	maxDrawGeneratedImagePixels = 32 << 20
)

func validDrawSourceOutputSize(width, height int) bool {
	return width > 0 && height > 0 &&
		width <= maxDrawSourceOutputEdge && height <= maxDrawSourceOutputEdge &&
		width*height <= maxDrawSourceOutputPixels
}

func validDrawGeneratedImageSize(width, height int) bool {
	return width > 0 && height > 0 &&
		width <= maxDrawSourceOutputEdge && height <= maxDrawSourceOutputEdge &&
		width*height <= maxDrawGeneratedImagePixels
}

// normalizeDrawOutput preserves matching images. Explicit dimensions can require
// resizing an image whose aspect ratio already matches.
func normalizeDrawOutput(data []byte, targetWidth, targetHeight int, exactSize bool) ([]byte, error) {
	if !validDrawSourceOutputSize(targetWidth, targetHeight) {
		return nil, fmt.Errorf("目标画布尺寸超出限制: %d×%d", targetWidth, targetHeight)
	}
	header, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("无法读取生成图片的尺寸: %w", err)
	}
	if !validDrawGeneratedImageSize(header.Width, header.Height) {
		return nil, fmt.Errorf("生成图片尺寸超出限制: %d×%d", header.Width, header.Height)
	}

	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("无法解码生成图片: %w", err)
	}
	bounds := source.Bounds()
	sourceWidth, sourceHeight := bounds.Dx(), bounds.Dy()
	if sourceWidth != header.Width || sourceHeight != header.Height {
		return nil, fmt.Errorf("生成图片的实际尺寸与文件头不一致")
	}

	sourceCross := sourceWidth * targetHeight
	targetCross := targetWidth * sourceHeight
	if (sourceWidth == targetWidth && sourceHeight == targetHeight) || (!exactSize && sourceCross == targetCross) {
		return data, nil
	}

	fitWidth, fitHeight := targetWidth, targetHeight
	if sourceCross > targetCross {
		fitHeight = max(1, (sourceHeight*targetWidth+sourceWidth/2)/sourceWidth)
	} else {
		fitWidth = max(1, (sourceWidth*targetHeight+sourceHeight/2)/sourceHeight)
	}
	offset := image.Pt((targetWidth-fitWidth)/2, (targetHeight-fitHeight)/2)
	content := image.Rect(0, 0, fitWidth, fitHeight).Add(offset)
	destination := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	xdraw.Draw(destination, destination.Bounds(), image.White, image.Point{}, xdraw.Src)
	// A bilinear scaler avoids a large full-image intermediate buffer for 4K results.
	xdraw.ApproxBiLinear.Scale(destination, content, source, bounds, xdraw.Over, nil)

	var output bytes.Buffer
	if err := jpeg.Encode(&output, destination, &jpeg.Options{Quality: 95}); err != nil {
		return nil, fmt.Errorf("无法编码补边后的图片: %w", err)
	}
	return output.Bytes(), nil
}
