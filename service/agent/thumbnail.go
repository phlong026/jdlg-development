package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"
	xdraw "golang.org/x/image/draw"
)

// thumbnailLongEdge is the longest side, in pixels, of the preview that
// replaces an uploaded image in the model's context. The drawing pipeline
// always receives the original.
const thumbnailLongEdge = 1024

const responsesThumbnailText = "用户上传的图片（预览用缩略图，长边不超过 1024 像素；生成图片时使用的是原图）："

// thumbnailImage returns a preview whose long edge is at most thumbnailLongEdge.
// An image already within the bound is returned unchanged. Decoding follows
// the upload boundary's, so an accepted upload can always be previewed.
func thumbnailImage(data []byte, mime string) ([]byte, string, error) {
	return thumbnailAtEdge(data, mime, thumbnailLongEdge)
}

func thumbnailAtEdge(data []byte, mime string, edge int) ([]byte, string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if cfg.Width <= edge && cfg.Height <= edge {
		return data, mime, nil
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	width, height := cfg.Width, cfg.Height
	if width >= height {
		height = max(1, height*edge/width)
		width = edge
	} else {
		width = max(1, width*edge/height)
		height = edge
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	// A resampling kernel keeps thin lines (plan drawings) legible; nearest or
	// plain bilinear sampling would alias them away on large reductions.
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	var buf bytes.Buffer
	if mime == "image/jpeg" {
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	}
	if err := png.Encode(&buf, dst); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/png", nil
}

// BuildResponsesThumbnailMessage wraps uploaded images as one message of
// previews. An image that cannot be previewed is sent as is, so previewing can
// never make a run fail.
func BuildResponsesThumbnailMessage(images []AttachmentInput) (json.RawMessage, error) {
	bad := func(code string) (json.RawMessage, error) { return nil, &ResponsesError{Code: code} }
	if len(images) == 0 || len(images) > ResponsesMaxAttachments {
		return bad("invalid_input")
	}
	content := responses.ResponseInputMessageContentListParam{responses.ResponseInputContentParamOfInputText(responsesThumbnailText)}
	for _, a := range images {
		if a.FileKind != "image" || a.Status != "ready" || len(a.Data) == 0 || a.FileSize != int64(len(a.Data)) {
			return bad("invalid_input")
		}
		preview, mime := a.Data, a.MIMEType
		if shrunk, previewMime, err := thumbnailImage(a.Data, a.MIMEType); err == nil {
			preview, mime = shrunk, previewMime
		}
		if len(preview) > attachmentImageLimit {
			return bad("input_too_large")
		}
		content = append(content, responses.ResponseInputContentUnionParam{OfInputImage: &responses.ResponseInputImageParam{
			Detail:   responses.ResponseInputImageDetailAuto,
			ImageURL: openai.String("data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(preview)),
		}})
	}
	item := responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleUser)
	data, err := json.Marshal(item)
	if err != nil || len(data) > ResponsesMaxRequestBytes {
		return bad("input_too_large")
	}
	return data, nil
}
