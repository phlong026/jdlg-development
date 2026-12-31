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
const readDocumentPageEdge = 2560

// RenderDocumentPage keeps measurement imports and read_document on the
// same crop, resolution and page selection. It never transcodes the PNG.
func RenderDocumentPage(ctx context.Context, renderer component.PDFPageRenderer, pdf []byte, sizes []component.PDFPageSize, page int) ([]byte, int, int, error) {
	if page < 1 || page > len(sizes) {
		return nil, 0, 0, component.ErrPDFRenderInvalid
	}
	return renderer.RenderPage(ctx, pdf, page, sizes[page-1], readDocumentPageEdge)
}

// Strict function-calling schemas reject oneOf/anyOf/allOf, so the page
// selector is three nullable fields instead of a union: pages lists explicit
// pages, page_from/page_to give an inclusive range, and leaving all of them
// empty means every page.
const readDocumentParameters = `{
  "type":"object",
  "properties":{
    "attachment_id":{"type":"string"},
    "pages":{"type":["array","null"],"items":{"type":"integer","minimum":1,"maximum":500},"maxItems":20},
    "page_from":{"type":["integer","null"],"minimum":1,"maximum":500},
    "page_to":{"type":["integer","null"],"minimum":1,"maximum":500}
  },
  "required":["attachment_id","pages","page_from","page_to"],
  "additionalProperties":false
}`

const maxReadDocumentPages = 20

// ReadDocumentDefinition describes the document splitter to the model. It
// never accepts a URL, object key or another conversation's attachment.
func ReadDocumentDefinition() ToolDefinition {
	return ToolDefinition{Name: "read_document", Description: "把本次用户上传的 PDF 按页渲染成图片，并提取每页的文字层（文字与坐标）。页码三选一：pages 列出具体页；或 page_from/page_to 给出起止范围；三者都留空表示全部页。最多 20 页。返回的图片是内部引用，供后续识别平面图和出彩平使用；只用于当前会话。PDF 的文字只用于理解内容，不作为绘图参考图。", Parameters: json.RawMessage(readDocumentParameters)}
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
	TotalPages   int                `json:"total_pages"`
	Pages        []readDocumentPage `json:"pages"`
}

type readDocumentSource struct {
	DocumentSHA256 string                   `json:"document_sha256,omitempty"`
	AttachmentID   string                   `json:"attachment_id"`
	TotalPages     int                      `json:"total_pages"`
	Pages          []readDocumentSourcePage `json:"pages"`
}

type readDocumentSourcePage struct {
	DimensionChains   int                       `json:"dimension_chains,omitempty"`
	DimensionConflict bool                      `json:"dimension_conflict,omitempty"`
	Width             int                       `json:"width,omitempty"`
	Height            int                       `json:"height,omitempty"`
	Page              int                       `json:"page"`
	Reference         model.AgentInternalObject `json:"reference"`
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
	if err != nil || len(obj) != 4 || in.Call.Name != "read_document" {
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
	limit := int64(max(totalPages, 1))
	pageNumber := func(name string) (int64, bool, error) {
		value, exists := obj[name]
		if !exists {
			return 0, false, ErrImageToolInvalid
		}
		if value == nil {
			return 0, false, nil
		}
		n, ok := value.(json.Number)
		if !ok {
			return 0, false, ErrImageToolInvalid
		}
		page, err := n.Int64()
		if err != nil || page < 1 || page > 500 || page > limit {
			return 0, false, ErrImageToolInvalid
		}
		return page, true, nil
	}
	first, hasFirst, err := pageNumber("page_from")
	if err != nil {
		return out, err
	}
	last, hasLast, err := pageNumber("page_to")
	if err != nil {
		return out, err
	}
	switch rawPages := obj["pages"].(type) {
	case nil:
		// Range form: both bounds required together; neither means every page.
		if hasFirst != hasLast {
			return out, ErrImageToolInvalid
		}
		if hasFirst {
			if last < first || last-first+1 > maxReadDocumentPages {
				return out, ErrImageToolInvalid
			}
			for page := first; page <= last; page++ {
				out.pages = append(out.pages, int(page))
			}
			return out, nil
		}
		for page := int64(1); page <= limit && len(out.pages) < maxReadDocumentPages; page++ {
			out.pages = append(out.pages, int(page))
		}
		return out, nil
	case []any:
		if hasFirst || hasLast {
			return out, ErrImageToolInvalid
		}
		seen := map[int]bool{}
		for _, item := range rawPages {
			n, ok := item.(json.Number)
			if !ok {
				return out, ErrImageToolInvalid
			}
			page, err := n.Int64()
			if err != nil || page < 1 || page > limit || seen[int(page)] || len(out.pages) >= maxReadDocumentPages {
				return out, ErrImageToolInvalid
			}
			seen[int(page)] = true
			out.pages = append(out.pages, int(page))
		}
		if len(out.pages) == 0 {
			for page := int64(1); page <= limit && len(out.pages) < maxReadDocumentPages; page++ {
				out.pages = append(out.pages, int(page))
			}
		}
		return out, nil
	default:
		return out, ErrImageToolInvalid
	}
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
	if err != nil || len(sizes) == 0 {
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
	out := readDocumentOutput{AttachmentID: input.attachmentID, TotalPages: len(sizes), Pages: make([]readDocumentPage, 0, len(input.pages))}
	images := make([]model.AgentInternalObject, 0, len(input.pages))
	for _, page := range input.pages {
		data, width, height, err := RenderDocumentPage(ctx, t.Renderer, attachment.Data, sizes, page)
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
		// Retain print resolution for the selected page. Only the thumbnail enters
		// the model context. Old low-resolution references remain readable.
		if (width > thumbnailLongEdge || height > thumbnailLongEdge || len(data) != len(preview)) && len(data) <= model.AgentInternalMaxBytes {
			ref, err = store.Put(ctx, run.UserID, run.ConversationID, "image/png", data)
			if err != nil {
				return readDocumentFailure("internal_assets_unavailable"), nil
			}
		}
		spans, err := t.Renderer.TextLayer(ctx, attachment.Data, page)
		if err != nil {
			return readDocumentFailure("pdf_unavailable"), nil
		}
		record := readDocumentPage{Page: page, Width: width, Height: height, Reference: ref}
		// txtwrite reports PDF points even when the preview was downscaled.
		pageSize := sizes[page-1]
		var labels []string
		for _, span := range spans {
			text := strings.TrimSpace(span.Text)
			if text == "" || pageSize.Width <= 0 || pageSize.Height <= 0 {
				continue
			}
			cx, cy := span.Center()
			layer := readDocumentTextSpan{Text: text,
				CX: round1(cx / pageSize.Width * 100), CY: round1(cy / pageSize.Height * 100)}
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
	if in.Tasks != nil {
		source := readDocumentSource{DocumentSHA256: bookHash(attachment.Data), AttachmentID: out.AttachmentID, TotalPages: out.TotalPages, Pages: make([]readDocumentSourcePage, 0, len(out.Pages))}
		for _, page := range out.Pages {
			chains, conflict := checkPlanDimensions(page.Layer)
			source.Pages = append(source.Pages, readDocumentSourcePage{Page: page.Page, Reference: page.Reference, Width: page.Width, Height: page.Height, DimensionChains: chains, DimensionConflict: conflict})
		}
		if _, err := in.Tasks.Update(ctx, in.TaskClaim, func(state *model.AgentTaskState) error {
			plan := struct {
				Sources []readDocumentSource `json:"sources,omitempty"`
				Pages   []json.RawMessage    `json:"pages,omitempty"`
				Images  []json.RawMessage    `json:"images,omitempty"`
			}{}
			if len(state.Plan) > 0 && json.Unmarshal(state.Plan, &plan) != nil {
				return ErrToolResultInvalid
			}
			for i := range plan.Sources {
				if plan.Sources[i].AttachmentID == source.AttachmentID {
					plan.Sources[i] = mergeReadDocumentSource(plan.Sources[i], source)
					encoded, err := json.Marshal(plan)
					if err != nil {
						return err
					}
					state.Plan = encoded
					return nil
				}
			}
			plan.Sources = append(plan.Sources, source)
			encoded, err := json.Marshal(plan)
			if err != nil {
				return err
			}
			state.Plan = encoded
			return nil
		}); err != nil {
			return ToolOutcome{}, err
		}
	}
	payload, err := json.Marshal(out)
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: payload, Images: images}, nil
}

// mergeReadDocumentSource makes page-range reads additive. Re-reading an
// existing page replaces only that page's opaque reference; it never removes
// pages produced by an earlier call for the same PDF.
func mergeReadDocumentSource(existing, added readDocumentSource) readDocumentSource {
	if existing.AttachmentID != added.AttachmentID || existing.DocumentSHA256 != added.DocumentSHA256 {
		return added
	}
	merged := existing
	merged.TotalPages = added.TotalPages
	byPage := make(map[int]int, len(merged.Pages))
	for i, page := range merged.Pages {
		byPage[page.Page] = i
	}
	for _, page := range added.Pages {
		if index, ok := byPage[page.Page]; ok {
			merged.Pages[index] = page
			continue
		}
		byPage[page.Page] = len(merged.Pages)
		merged.Pages = append(merged.Pages, page)
	}
	return merged
}
