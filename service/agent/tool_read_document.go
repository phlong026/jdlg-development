package agent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"service/component"
	"service/model"
)

// A page is sent to the model as a thumbnail in the stored-file channel, not
// as bytes in the tool output. The recognition tool can read a bigger version
// from the same reference later.
const readDocumentPageEdge = 1024

const readDocumentParameters = `{
  "type":"object",
  "properties":{
    "attachment_id":{"type":"string"},
    "pages":{
      "oneOf":[
        {"type":"array","items":{"type":"integer","minimum":1,"maximum":500},"maxItems":20},
        {"type":"object","properties":{"from":{"type":"integer","minimum":1,"maximum":500},"to":{"type":"integer","minimum":1,"maximum":500}},"required":["from","to"],"additionalProperties":false}
      ]
    }
  },
  "required":["attachment_id","pages"],
  "additionalProperties":false
}`

const maxReadDocumentPages = 20

// ReadDocumentDefinition describes the document splitter to the model. It
// never accepts a URL, object key or another conversation's attachment.
func ReadDocumentDefinition() ToolDefinition {
	return ToolDefinition{Name: "read_document", Description: "把本次用户上传的 PDF 按页渲染成图片，并提取每页的文字层（文字与坐标）。页码可指定数组或从 from 到 to 的范围；空数组表示全部页，最多 20 页。返回的图片是内部引用，供后续识别平面图和出彩平使用；只用于当前会话。PDF 的文字只用于理解内容，不作为绘图参考图。", Parameters: json.RawMessage(readDocumentParameters)}
}

type readDocumentToolInput struct {
	attachmentID string
	pages        []int
}

type readDocumentTextSpan struct {
	Text string  `json:"text"`
	CX   float64 `json:"cx"` // centre X as a percentage of page width
	CY   float64 `json:"cy"` // centre Y as a percentage of page height
}

type readDocumentPage struct {
	Page      int                    `json:"page"`
	Width     int                    `json:"width"`
	Height    int                    `json:"height"`
	TextSpans int                    `json:"text_spans"`
	Text      string                 `json:"text,omitempty"`
	Layer     []readDocumentTextSpan `json:"text_layer,omitempty"`
	// Reference is the opaque handle for this page image. The model passes
	// it verbatim to analyze_plan/generate_image; code validates ownership.
	Reference model.AgentInternalObject `json:"reference"`
}

type readDocumentOutput struct {
	AttachmentID string             `json:"attachment_id"`
	Pages        []readDocumentPage `json:"pages"`
}

// ReadDocumentTool splits an uploaded PDF with a server-owned renderer. The
// byte reader and asset store are injected so the tool has no direct database
// or COS dependency.
type ReadDocumentTool struct {
	Renderer component.PDFPageRenderer
	// PDF resolves the requested attachment as this run's user.
	PDF func(context.Context, int64, string) (AttachmentInput, error)
	// Assets overrides the run's store in tests; nil uses ToolInvocation.Assets.
	Assets InternalAssetStore
}

func NewReadDocumentTool(renderer component.PDFPageRenderer) *ReadDocumentTool {
	return &ReadDocumentTool{Renderer: renderer}
}

// ReadDocumentToolSpec registers the splitter with a generous but bounded
// timeout: Ghostscript renders five plan pages in well under a second.
func ReadDocumentToolSpec() ToolSpec {
	return ToolSpec{Label: "拆分文档", Timeout: 2 * time.Minute}
}

func (*ReadDocumentTool) Definitions() []ToolDefinition {
	return []ToolDefinition{ReadDocumentDefinition()}
}

func (t *ReadDocumentTool) parse(in ToolInvocation, totalPages int) (readDocumentToolInput, error) {
	var out readDocumentToolInput
	obj, err := responsesJSONObject(in.Call.Arguments, 16<<10)
	if err != nil || len(obj) != 2 || in.Call.Name != "read_document" {
		return out, ErrImageToolInvalid
	}
	id, ok := obj["attachment_id"].(string)
	if !ok || !runAttachmentID.MatchString(id) {
		return out, ErrImageToolInvalid
	}
	allowed := false
	for _, candidate := range in.AttachmentIDs {
		if candidate == id {
			allowed = true
			break
		}
	}
	if !allowed {
		return out, ErrImageToolInvalid
	}
	out.attachmentID = id
	switch value := obj["pages"].(type) {
	case []any:
		seen := map[int]bool{}
		for _, item := range value {
			n, ok := item.(json.Number)
			if !ok {
				return out, ErrImageToolInvalid
			}
			page, err := n.Int64()
			if err != nil || page < 1 || page > int64(max(totalPages, 1)) || page > 500 || seen[int(page)] || len(out.pages) >= maxReadDocumentPages {
				return out, ErrImageToolInvalid
			}
			seen[int(page)] = true
			out.pages = append(out.pages, int(page))
		}
	case map[string]any:
		if len(value) != 2 {
			return out, ErrImageToolInvalid
		}
		from, okFrom := value["from"].(json.Number)
		to, okTo := value["to"].(json.Number)
		if !okFrom || !okTo {
			return out, ErrImageToolInvalid
		}
		first, err1 := from.Int64()
		last, err2 := to.Int64()
		// last must fit this PDF too: a 5-page PDF asked for pages 1-20 must
		// be refused here, or the render loop below indexes past sizes.
		if err1 != nil || err2 != nil || first < 1 || last < first || last-first+1 > maxReadDocumentPages || last > 500 || first > int64(totalPages) || last > int64(totalPages) {
			return out, ErrImageToolInvalid
		}
		for page := first; page <= last; page++ {
			out.pages = append(out.pages, int(page))
		}
	default:
		return out, ErrImageToolInvalid
	}
	return out, nil
}

// round1 keeps coordinates compact and stable in the tool output.
func round1(value float64) float64 {
	return float64(int(value*10+0.5)) / 10
}

func readDocumentFailure(code string) ToolOutcome {
	return ToolOutcome{Status: "failed", ErrorCode: code, ErrorMessage: runProcessorMessage(code)}
}

func (t *ReadDocumentTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || t.Renderer == nil || t.PDF == nil || ctx == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	run := in.Claim.Run
	if run.UserID <= 0 || run.ConversationID <= 0 {
		return ToolOutcome{}, ErrImageToolInvalid
	}
	// The model may only name an attachment present in this run's input.
	input, err := t.parse(in, 500)
	if err != nil {
		return readDocumentFailure("image_arguments_invalid"), nil
	}
	attachment, err := t.PDF(ctx, run.UserID, input.attachmentID)
	if err != nil || attachment.AttachmentID != input.attachmentID || attachment.MIMEType != "application/pdf" || attachment.FileKind != "pdf" || attachment.Status != "ready" || attachment.FileSize != int64(len(attachment.Data)) {
		return readDocumentFailure("image_reference_unavailable"), nil
	}
	sizes, err := t.Renderer.PageSizes(ctx, attachment.Data)
	if err != nil {
		return readDocumentFailure("pdf_unavailable"), nil
	}
	// Page numbers must fit this particular PDF, not just the format.
	if input, err = t.parse(in, len(sizes)); err != nil {
		return readDocumentFailure("image_arguments_invalid"), nil
	}
	store := t.Assets
	if store == nil {
		store = in.Assets
	}
	if store == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	out := readDocumentOutput{AttachmentID: input.attachmentID, Pages: make([]readDocumentPage, 0, len(input.pages))}
	images := make([]model.AgentInternalObject, 0, len(input.pages))
	for _, page := range input.pages {
		data, width, height, err := t.Renderer.RenderPage(ctx, attachment.Data, page, sizes[page-1], readDocumentPageEdge)
		if err != nil {
			return readDocumentFailure("pdf_unavailable"), nil
		}
		preview, mime, err := thumbnailImage(data, "image/png")
		if err != nil {
			preview, mime = data, "image/png"
		}
		ref, err := store.Put(ctx, run.UserID, run.ConversationID, mime, preview)
		if err != nil {
			return readDocumentFailure("internal_assets_unavailable"), nil
		}
		images = append(images, ref)
		spans, err := t.Renderer.TextLayer(ctx, attachment.Data, page)
		if err != nil {
			return readDocumentFailure("pdf_unavailable"), nil
		}
		record := readDocumentPage{Page: page, Width: width, Height: height, Reference: ref}
		var labels []string
		for _, span := range spans {
			text := strings.TrimSpace(span.Text)
			if text == "" || width <= 0 || height <= 0 {
				continue
			}
			cx, cy := span.Center()
			layer := readDocumentTextSpan{Text: text,
				CX: round1(cx / float64(width) * 100), CY: round1(cy / float64(height) * 100)}
			if layer.CX < 0 || layer.CX > 100 || layer.CY < 0 || layer.CY > 100 || len(layer.Text) > 128 {
				continue
			}
			record.Layer = append(record.Layer, layer)
			labels = append(labels, text)
		}
		record.TextSpans = len(record.Layer)
		record.Text = strings.Join(labels, " ")
		if len(record.Text) > 2048 {
			record.Text = record.Text[:2048]
		}
		out.Pages = append(out.Pages, record)
	}
	payload, err := json.Marshal(out)
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: payload, Images: images}, nil
}
