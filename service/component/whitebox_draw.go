package component

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"service/model"
)

// WhiteboxDraw describes a single local evaluation of a frozen camera.
// Only the immutable request bytes prepared here reach the private edit route.
// No database, customer account, public upload, fallback or retries.
type WhiteboxDraw struct {
	Model       string  `json:"model"`
	Size        string  `json:"size"`
	Aspect      string  `json:"aspect_ratio"`
	EstimateUSD float64 `json:"estimate_usd"`
	task        *AITaskContext
	pool        *RequestPool
	request     *agentDrawRequest
	source      drawCanvasSize
}

type WhiteboxResult struct {
	RequestID   string `json:"request_id,omitempty"`
	HTTPStatus  int    `json:"http_status,omitempty"`
	Extension   string `json:"extension,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	AspectMatch bool   `json:"aspect_match"`
	Data        []byte `json:"-"`
}

// PrepareWhiteboxDraw is offline. Keep the supplied structural prompt verbatim,
// bypassing any prompt optimizer or default inspiration-only prefix.
func PrepareWhiteboxDraw(prompt string, source []byte) (*WhiteboxDraw, error) {
	if strings.TrimSpace(prompt) == "" || len(prompt) > 64<<10 || strings.Contains(prompt, "{{") {
		return nil, errors.New("invalid whitebox prompt")
	}
	mime, _, err := validateAgentDrawImage(source)
	if err != nil || mime != "image/png" {
		return nil, errors.New("invalid whitebox PNG")
	}
	size, err := repairCanvas(source)
	if err != nil {
		return nil, err
	}
	ratio := size.aspect()
	aspect := fmt.Sprintf("%d:%d", ratio.width, ratio.height)
	if !supportedAspectRatios[aspect] {
		return nil, errors.New("unsupported whitebox ratio")
	}
	cfg := (&AITaskProcessor{}).imageConfigFor(agentWebImageModel, true)
	task := &AITaskContext{TaskType: "ai_draw", APIConfig: cfg, Prompt: prompt,
		Payload:     map[string]interface{}{"aspect_ratio": aspect, "image_size": "2K", "generate_count": 1},
		agentTask:   &model.AIDrawTask{RequestedCount: 1},
		agentImages: []PrivateReferenceImage{{MIMEType: mime, Data: source}}}
	pool := &RequestPool{}
	req, err := pool.buildAgentDrawRequest(task)
	if err != nil {
		return nil, err
	}
	if req.URL != defaultLaoZhangImageBaseURL+"/v1/images/edits" || req.native || req.size == "" || !strings.HasPrefix(req.ContentType, "multipart/form-data;") {
		return nil, errors.New("expected a single private edit")
	}
	return &WhiteboxDraw{Model: agentWebImageModel, Size: req.size, Aspect: aspect, EstimateUSD: model.ImageEstimateUSD(agentWebImageModel, "2K", 1),
		request: req, pool: pool, task: task, source: size}, nil
}

// Send consumes this single-use request. The command durably reserves the
// shot before calling Send, even if the result later becomes indeterminate.
func (d *WhiteboxDraw) Send(ctx context.Context, key string) (out WhiteboxResult, err error) {
	if ctx == nil || d == nil || d.request == nil || strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") {
		return out, errors.New("unavailable whitebox request")
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	task := *d.task
	task.ctx = ctx
	ctx, finish, err := beginImageAttempt(&task, 1, 1)
	if err != nil {
		return out, err
	}
	defer func() {
		receipt := currentImageReceipt(ctx)
		finish(err == nil, err)
		out.RequestID = receipt.row.RequestID
		out.HTTPStatus = receipt.row.HTTPStatus
	}()
	req := d.request
	d.request = nil
	req.Headers["Authorization"] = "Bearer " + key
	recordImageSize(ctx, req.size)
	status, body, err := d.pool.agentDo(ctx, req.HTTPRequest, agentDrawResponseLimit)
	if err = agentDrawHTTPFailure(ctx, status, body, err); err != nil {
		return out, err
	}
	images, err := d.pool.agentResponseImages(ctx, body, 1)
	if err != nil || len(images) != 1 {
		return out, errors.New("expected one provider image")
	}
	_, ext, err := validateAgentDrawImage(images[0])
	if err != nil {
		return out, err
	}
	size, err := repairCanvas(images[0])
	if err != nil {
		return out, err
	}
	out.Extension, out.Width, out.Height = ext, size.width, size.height
	out.AspectMatch = d.source.aspect() == size.aspect()
	out.Data = images[0]
	return out, nil
}
