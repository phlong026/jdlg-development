package component

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"service/model"
)

// executeAgentDrawTask uses the existing queue, selected provider and template,
// but deliberately does not enter legacy retries or diagnostic body logging.
// A dispatch marker represents the entire bounded generation plan. It is never
// replayed, including after a partially successful batch or local storage error.
func (p *RequestPool) executeAgentDrawTask(task *AITaskContext) (result *AITaskResult) {
	started := time.Now()
	result = &AITaskResult{TaskID: task.TaskID, TaskNo: task.TaskNo, AgentOutcome: "failed", PreDispatchFailure: true}
	sent := false
	defer func() {
		if recover() != nil {
			result.Success = false
			result.AgentErrorCode = "execution_unavailable"
			result.AgentOutcome = "failed"
			if sent {
				result.AgentOutcome = "uncertain"
			}
		}
		result.Duration = time.Since(started)
		if result.AgentErrorCode != "" {
			result.Error = "绘图任务暂未完成，请稍后查看"
		}
		// The raw bytes are needed only by this live execution, never its journal.
		task.agentImages = nil
	}()
	fail := func(err error) *AITaskResult {
		var safe *agentDrawError
		result.AgentErrorCode = "execution_unavailable"
		if result.AgentOutcome != "unchanged" {
			result.AgentOutcome = "failed"
			if sent {
				result.AgentOutcome = "uncertain"
			}
		}
		if errors.As(err, &safe) {
			result.AgentErrorCode = safe.code
			if result.AgentOutcome != "unchanged" {
				result.AgentOutcome = "failed"
				if safe.uncertain {
					result.AgentOutcome = "uncertain"
				}
			}
		}
		if result.AgentOutcome == "" {
			result.AgentOutcome = "failed"
		}
		return result
	}
	if task.agentTask == nil || task.agentTask.AgentRunID == nil || task.agentTask.ExecutionID == "" || task.TaskNo != model.AgentDrawTaskNo(task.agentTask.ExecutionID) || task.UserID != task.agentTask.UserID || task.TaskType != "ai_draw" || task.agentDispatch == nil {
		return fail(&agentDrawError{code: "agent_binding_invalid"})
	}
	if task.ctx == nil || task.ctx.Err() != nil {
		return fail(&agentDrawError{code: "request_expired"})
	}
	if err := p.agentOutputReady(task); err != nil {
		return fail(err)
	}
	if err := p.materializeAgentReferences(task); err != nil {
		return fail(err)
	}
	targetReferenceIndex, err := agentTargetReferenceIndex(task)
	if err != nil {
		return fail(err)
	}
	var colorPlanLineArt []byte
	if task.Payload["agent_target_kind"] == "color_plan" && task.Payload["agent_purpose"] != "color_plan" {
		return fail(&agentDrawError{code: "reference_invalid"})
	}
	if purpose, _ := task.Payload["agent_purpose"].(string); purpose == "color_plan" {
		if targetReferenceIndex < 0 || targetReferenceIndex >= len(task.agentImages) {
			return fail(&agentDrawError{code: "reference_invalid"})
		}
		colorPlanLineArt = append([]byte(nil), task.agentImages[targetReferenceIndex].Data...)
		if task.Payload["agent_target_kind"] == "color_plan" {
			if _, _, e := planGeometry(nil, colorPlanLineArt, true); e != nil {
				return fail(&agentDrawError{code: "reference_invalid"})
			}
		}
	}
	request, err := p.buildAgentDrawRequest(task)
	if err != nil {
		return fail(err)
	}
	count := task.agentTask.RequestedCount
	if count < 1 || count > 3 {
		return fail(&agentDrawError{code: "generation_count_invalid"})
	}
	result.UsedModel = resolveConfiguredModel(task.APIConfig)
	u, _ := url.Parse(request.URL)
	result.APIEndpoint = u.Scheme + "://" + u.Host + u.EscapedPath() // never persist credential query parameters
	result.ProviderCode = task.APIConfig.ProviderCode
	result.ProviderName = task.APIConfig.ProviderName
	result.ProtocolType = task.APIConfig.ProtocolType
	if isLaoZhangImageRoute(task.APIConfig) && !hasImageAttemptBudget(task.ctx) {
		return fail(&agentDrawError{code: "request_expired"})
	}
	if err := task.agentDispatch(task.ctx); err != nil {
		// Cancellation has already settled atomically, or another worker may be
		// executing this request. Neither condition authorizes a second settle.
		result.AgentOutcome = "unchanged"
		return fail(&agentDrawError{code: "dispatch_not_acquired"})
	}
	sent = true
	result.PreDispatchFailure = false
	manifest := &AgentImageManifest{Version: 1, Images: []AgentStoredImage{}}
	result.AgentManifest = manifest
	planned := int(count)
	if request.native {
		planned = 1
	}
	knownFailures := 0
	for slot := 0; slot < planned; slot++ {
		// Agent slots are serial. Do not spend on a new image when the task
		// deadline would cut it short. Preserve any images already stored.
		if isLaoZhangImageRoute(task.APIConfig) && !hasImageAttemptBudget(task.ctx) {
			if len(manifest.Images) == 0 {
				return fail(&agentDrawError{code: "request_expired"})
			}
			break
		}
		if err := p.executeAgentDrawSlot(task, request, result, slot, colorPlanLineArt); err != nil {
			var safe *agentDrawError
			if errors.As(err, &safe) && !safe.uncertain {
				knownFailures++
				continue
			}
			return fail(err)
		}
	}
	if len(manifest.Images) == 0 && knownFailures > 0 {
		return fail(&agentDrawError{code: "provider_rejected"})
	}
	if len(manifest.Images) == 0 {
		return fail(&agentDrawError{code: "provider_result_invalid", uncertain: true})
	}
	result.Success, result.AgentOutcome = true, "success"
	return result
}

// The dispatch fence covers the whole child. Each image still has its own
// receipt, finalized only after the private output and preview are stored.
func (p *RequestPool) executeAgentDrawSlot(task *AITaskContext, request *agentDrawRequest, result *AITaskResult, slot int, colorPlanLineArt []byte) (err error) {
	ctx := task.ctx
	delivered := false
	if isLaoZhangImageRoute(task.APIConfig) {
		var finish func(bool, error)
		ctx, finish, err = beginImageAttempt(task, slot+1, 1)
		if err != nil {
			return err
		}
		defer func() {
			finish(delivered, err)
			// The provider may have generated an image even when the receipt
			// could not be committed. Keep any private output for review.
			if receipt := currentImageReceipt(ctx); receipt != nil && (receipt.reserveUnknown || receipt.finishUnknown) {
				err = &agentDrawError{code: "provider_outcome_unknown", uncertain: true}
			}
		}()
		recordImageSize(ctx, request.size)
	}

	status, body, err := p.agentDo(ctx, request.HTTPRequest, agentDrawResponseLimit)
	if err = agentDrawHTTPFailure(ctx, status, body, err); err != nil {
		return err
	}
	if isToAPIsAsyncConfig(task.APIConfig) || isRunningHubAsyncConfig(task.APIConfig) {
		body, err = p.agentPollResult(task, request.HTTPRequest, body, result)
		if err != nil {
			return err
		}
	}
	remaining := 1
	if request.native {
		remaining = int(task.agentTask.RequestedCount)
	}
	images, responseErr := p.agentResponseImages(task.ctx, body, remaining)
	if responseErr != nil && (!request.native || len(images) == 0) {
		return responseErr
	}
	// One accepted native request covers all its outputs. A gap is not
	// evidence of rejection. Keep valid private objects at their own index.
	partial := responseErr != nil || len(images) != remaining
	for i, data := range images {
		if len(data) == 0 {
			partial = true
			continue
		}
		if saveErr := p.storeAgentDrawOutput(task, result.AgentManifest, slot+i, data, colorPlanLineArt); saveErr != nil {
			if !request.native {
				return saveErr
			}
			partial = true
		}
	}
	if partial {
		return &agentDrawError{code: "provider_result_invalid", uncertain: true}
	}
	delivered = true
	return nil
}

func (p *RequestPool) storeAgentDrawOutput(task *AITaskContext, manifest *AgentImageManifest, index int, data, colorPlanLineArt []byte) error {
	if err := validateNanoBanana4K(task, data); err != nil {
		return &agentDrawError{code: "provider_result_invalid", uncertain: true}
	}
	if len(colorPlanLineArt) != 0 {
		// Bound the provider layer before decoding it for composition.
		// A paid request may have succeeded even if local composition fails.
		if _, _, err := validateAgentDrawImage(data); err != nil {
			return &agentDrawError{code: "provider_result_invalid", uncertain: true}
		}
		var composed []byte
		var err error
		if task.Payload["agent_target_kind"] == "color_plan" {
			composed, _, err = LockPlanGeometry(data, colorPlanLineArt)
		} else {
			composed, err = ComposeColorPlan(data, colorPlanLineArt, 11)
		}
		if err != nil {
			return &agentDrawError{code: "provider_result_invalid", uncertain: true}
		}
		data = composed
	}
	if box, boxErr := repairRegion(task); boxErr != nil {
		return &agentDrawError{code: "provider_result_invalid", uncertain: true}
	} else if box != nil {
		data, boxErr = composeRoomRepair(task.agentImages[0].Data, data, *box)
		if boxErr != nil {
			return &agentDrawError{code: "provider_result_invalid", uncertain: true}
		}
	}
	stored, storeErr := p.agentStoreImage(task.ctx, task, index, data)
	if stored.Raw.ObjectKey != "" {
		manifest.Images = append(manifest.Images, stored)
	}
	return storeErr
}

// agentReferenceCount is how many private images a stored Agent request
// names: its uploads, its chosen source and the files tools stored for it.
func agentReferenceCount(payload map[string]interface{}) int {
	count := 0
	switch refs := payload["agent_reference_attachment_ids"].(type) {
	case []interface{}:
		count += len(refs)
	case []string:
		count += len(refs)
	}
	if objects, ok := payload["agent_reference_objects"].([]interface{}); ok {
		count += len(objects)
	}
	if source, ok := payload["agent_source_artifact_id"].(string); ok && source != "" {
		count++
	}
	return count
}

func (p *RequestPool) materializeAgentReferences(task *AITaskContext) error {
	expected := agentReferenceCount(task.Payload)
	control, err := agentPlanControl(task.Payload, expected)
	if err != nil {
		return err
	}
	if expected > 5 {
		return &agentDrawError{code: "reference_invalid"}
	}
	if expected == 0 {
		return nil
	}
	if task.privateResolver == nil {
		return &agentDrawError{code: "reference_unavailable"}
	}
	ctx, cancel := context.WithTimeout(task.ctx, 90*time.Second)
	defer cancel()
	images, err := task.privateResolver.Resolve(ctx, task.TaskNo, task.UserID)
	if err != nil || len(images) != expected {
		return &agentDrawError{code: "reference_unavailable"}
	}
	total := 0
	for _, img := range images {
		if len(img.Data) > AgentDrawMaxInputBytes-total {
			return &agentDrawError{code: "reference_invalid"}
		}
		contentType, _, err := validateAgentDrawImage(img.Data)
		if err != nil || contentType != img.MIMEType {
			return &agentDrawError{code: "reference_invalid"}
		}
		total += len(img.Data)
		task.agentImages = append(task.agentImages, PrivateReferenceImage{MIMEType: contentType, Data: append([]byte(nil), img.Data...)})
	}
	if box, ok := task.Payload["agent_crop_box"].(map[string]interface{}); ok && len(task.agentImages) > 0 {
		x, xok := numberPayload(box["x"])
		y, yok := numberPayload(box["y"])
		w, wok := numberPayload(box["width"])
		h, hok := numberPayload(box["height"])
		if !xok || !yok || !wok || !hok {
			return &agentDrawError{code: "reference_invalid"}
		}
		targetReferenceIndex, err := agentTargetReferenceIndex(task)
		if err != nil || targetReferenceIndex < 0 || targetReferenceIndex >= len(task.agentImages) {
			return &agentDrawError{code: "reference_invalid"}
		}
		source := task.agentImages[targetReferenceIndex].Data
		cropped, err := CropImagePercent(source, x, y, w, h)
		if err == nil && control != nil {
			cropped, err = markAgentPlanCrop(source, cropped, model.AgentImageRegion{X: x, Y: y, Width: w, Height: h}, *control)
		}
		if err != nil {
			return &agentDrawError{code: "reference_invalid"}
		}
		task.agentImages[targetReferenceIndex].Data = cropped
		// CropImagePercent always encodes PNG. Keep the MIME paired with the
		// transformed bytes so every provider path (data URL and multipart)
		// receives an honest content type.
		task.agentImages[targetReferenceIndex].MIMEType = "image/png"
	}
	return nil
}

// agentTargetReferenceIndex selects the document page bound to a design
// target. Legacy requests have no target field and keep index zero.
func agentTargetReferenceIndex(task *AITaskContext) (int, error) {
	if task == nil || task.Payload == nil {
		return 0, &agentDrawError{code: "reference_invalid"}
	}
	value, exists := task.Payload["agent_target_reference_index"]
	if !exists {
		return 0, nil
	}
	index, ok := numberPayload(value)
	if !ok || index < 0 || index != float64(int(index)) {
		return 0, &agentDrawError{code: "reference_invalid"}
	}
	return int(index), nil
}

func numberPayload(value interface{}) (float64, bool) {
	switch n := value.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	default:
		return 0, false
	}
}

type agentDrawRequest struct {
	*HTTPRequest
	native bool
	size   string
}

func (p *RequestPool) buildAgentDrawRequest(task *AITaskContext) (*agentDrawRequest, error) {
	if task.APIConfig == nil {
		return nil, &agentDrawError{code: "provider_config_invalid"}
	}
	if _, err := agentDrawURL(task.APIConfig.APIEndpoint); err != nil {
		return nil, err
	}
	if strings.TrimSpace(task.APIConfig.Method) != "" && !strings.EqualFold(task.APIConfig.Method, http.MethodPost) {
		return nil, &agentDrawError{code: "provider_config_invalid"}
	}
	// Body construction sees only controlled drawing settings. Private IDs,
	// billing metadata and arbitrary payload fields never reach the provider.
	clean := *task
	clean.ImageURL, clean.ImageURLs = "", nil
	clean.Payload = make(map[string]interface{})
	for _, key := range []string{"aspect_ratio", "canvas", "quality", "image_size", "resolution", "style", "generate_count", "width", "height", "batch_size"} {
		if value, ok := task.Payload[key]; ok {
			clean.Payload[key] = value
		}
	}
	clean.APIConfig = cloneAIAPIConfigData(task.APIConfig)
	if isRunningHubAsyncConfig(clean.APIConfig) && len(task.agentImages) > 0 {
		// This protocol needs a provider-specific binary media upload. Do not
		// replace private references with public URLs or omit them on failure.
		return nil, &agentDrawError{code: "provider_reference_unsupported"}
	}
	var repairPixels string
	if box, err := repairRegion(task); err != nil {
		return nil, err
	} else if box != nil {
		repairPixels, err = setRepairCanvas(&clean)
		if err != nil {
			return nil, &agentDrawError{code: "reference_invalid"}
		}
	}
	body, err := p.buildRequestBody(&clean)
	if err != nil {
		return nil, &agentDrawError{code: "provider_config_invalid"}
	}
	if repairPixels != "" {
		body["size"] = repairPixels
	}
	editEndpoint := ""
	if len(task.agentImages) > 0 {
		editEndpoint = laoZhangAgentEditEndpoint(task.APIConfig)
	}
	if editEndpoint == "" {
		if err := injectAgentImages(body, task.APIConfig, task.agentImages); err != nil {
			return nil, err
		}
	}
	seedreamBatch := canUseNativeBatchImageRequest(task, int(task.agentTask.RequestedCount))
	native := isRunningHubAsyncConfig(task.APIConfig) || seedreamBatch
	if seedreamBatch {
		enableNativeImageBatch(body, int(task.agentTask.RequestedCount))
	} else if !isRunningHubAsyncConfig(task.APIConfig) && !isGeminiGenerateContentConfig(task.APIConfig) && body["messages"] == nil {
		body["n"] = 1
	}
	headers, err := p.parseHeaders(task.APIConfig.Headers)
	if err != nil {
		return nil, &agentDrawError{code: "provider_config_invalid"}
	}
	endpoint := task.APIConfig.APIEndpoint
	key := task.APIConfig.APIKey
	if key != "" && task.APIConfig.APIKeyLocation != "none" {
		switch task.APIConfig.APIKeyLocation {
		case "header_bearer":
			headers["Authorization"] = "Bearer " + key
		case "header_custom":
			name := task.APIConfig.APIKeyName
			if name == "" {
				name = "X-API-Key"
			}
			headers[name] = key
		case "query":
			u, _ := url.Parse(endpoint)
			q := u.Query()
			name := task.APIConfig.APIKeyName
			if name == "" {
				name = "api_key"
			}
			q.Set(name, key)
			u.RawQuery = q.Encode()
			endpoint = u.String()
		case "body":
			name := task.APIConfig.APIKeyName
			if name == "" {
				name = "api_key"
			}
			body[name] = key
		default:
			return nil, &agentDrawError{code: "provider_config_invalid"}
		}
	}
	for name, value := range headers {
		if strings.EqualFold(name, "Host") || strings.EqualFold(name, "Content-Length") || strings.ContainsAny(name+value, "\r\n") {
			return nil, &agentDrawError{code: "provider_config_invalid"}
		}
	}
	var encoded []byte
	contentType := "application/json"
	if editEndpoint != "" {
		if task.APIConfig.APIKeyLocation != "header_bearer" {
			return nil, &agentDrawError{code: "provider_config_invalid"}
		}
		endpoint = editEndpoint
		encoded, contentType, err = encodeAgentImageEdit(body, task.agentImages)
	} else {
		encoded, err = json.Marshal(body)
	}
	if err != nil || len(encoded) > 64<<20 {
		return nil, &agentDrawError{code: "provider_input_invalid"}
	}
	timeout := resolveAIRequestTimeout(task)
	if isLaoZhangImageRoute(task.APIConfig) {
		timeout = imageAttemptTimeout(imageTaskQuality(task.Payload), len(task.agentImages))
	}
	size, _ := body["size"].(string)
	if isGeminiGenerateContentConfig(task.APIConfig) {
		size = imageTaskQuality(clean.Payload) + " " + GetAspectRatioFromPayload(clean.Payload)
	}
	return &agentDrawRequest{
		HTTPRequest: &HTTPRequest{URL: endpoint, Method: http.MethodPost, Body: encoded, Headers: headers, Timeout: timeout, ContentType: contentType},
		native:      native,
		size:        size,
	}, nil
}

func laoZhangAgentEditEndpoint(cfg *AIAPIConfigData) string {
	if !isGPTImage2VipConfig(cfg) {
		return ""
	}
	u, err := agentDrawURL(cfg.APIEndpoint)
	if err != nil || u.EscapedPath() != "/v1/images/generations" || u.RawQuery != "" || u.ForceQuery {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.laozhang.ai", "api2.laozhang.ai":
		u.Path = "/v1/images/edits"
		return u.String()
	default:
		return ""
	}
}

// LaoZhang's Images API accepts private references as multipart file bytes on edits.
// Keep the filenames synthetic and forward only fields documented for this operation.
func encodeAgentImageEdit(body map[string]interface{}, images []PrivateReferenceImage) ([]byte, string, error) {
	var raw bytes.Buffer
	form := multipart.NewWriter(&raw)
	for _, name := range []string{"model", "prompt", "size", "quality"} {
		value, _ := body[name].(string)
		if value == "" || name == "quality" && body["model"] == agentWebImageModel {
			continue
		}
		if err := form.WriteField(name, value); err != nil {
			return nil, "", err
		}
	}
	if err := form.WriteField("n", "1"); err != nil {
		return nil, "", err
	}
	for _, image := range images {
		extension := map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp"}[image.MIMEType]
		if extension == "" {
			return nil, "", &agentDrawError{code: "reference_invalid"}
		}
		header := make(textproto.MIMEHeader, 2)
		header.Set("Content-Disposition", `form-data; name="image[]"; filename="reference.`+extension+`"`)
		header.Set("Content-Type", image.MIMEType)
		part, err := form.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(image.Data); err != nil {
			return nil, "", err
		}
	}
	if err := form.Close(); err != nil {
		return nil, "", err
	}
	return raw.Bytes(), form.FormDataContentType(), nil
}

func injectAgentImages(body map[string]interface{}, cfg *AIAPIConfigData, images []PrivateReferenceImage) error {
	if contents, ok := body["contents"].([]interface{}); ok && len(contents) > 0 {
		content, ok := contents[0].(map[string]interface{})
		if !ok {
			return &agentDrawError{code: "provider_config_invalid"}
		}
		parts, _ := content["parts"].([]interface{})
		clean := make([]interface{}, 0, len(parts)+len(images))
		for _, part := range parts {
			if !isImagePlaceholderPart(part) {
				clean = append(clean, part)
			}
		}
		for _, img := range images {
			clean = append(clean, map[string]interface{}{"inline_data": map[string]interface{}{"mime_type": img.MIMEType, "data": base64.StdEncoding.EncodeToString(img.Data)}})
		}
		content["parts"] = clean
		return nil
	}
	urls := make([]string, 0, len(images))
	for _, img := range images {
		urls = append(urls, "data:"+img.MIMEType+";base64,"+base64.StdEncoding.EncodeToString(img.Data))
	}
	if messages, ok := body["messages"].([]interface{}); ok && len(messages) > 0 {
		message, ok := messages[0].(map[string]interface{})
		if !ok {
			return &agentDrawError{code: "provider_config_invalid"}
		}
		var parts []interface{}
		switch value := message["content"].(type) {
		case string:
			parts = []interface{}{map[string]interface{}{"type": "text", "text": value}}
		case []interface{}:
			parts = value
		}
		clean := make([]interface{}, 0, len(parts)+len(images))
		for _, part := range parts {
			obj, _ := part.(map[string]interface{})
			if obj["type"] != "image_url" {
				clean = append(clean, part)
			}
		}
		for _, imageURL := range urls {
			clean = append(clean, map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": imageURL}})
		}
		message["content"] = clean
		return nil
	}
	if isToAPIsAsyncConfig(cfg) {
		setToAPIsReferenceImagePayload(body, cfg, urls)
		return nil
	}
	if len(urls) == 0 {
		delete(body, "image")
		return nil
	}
	if len(urls) == 1 {
		body["image"] = urls[0]
	} else {
		body["image"] = urls
	}
	return nil
}

func (p *RequestPool) agentPollResult(task *AITaskContext, original *HTTPRequest, body []byte, result *AITaskResult) ([]byte, error) {
	runningHub := isRunningHubAsyncConfig(task.APIConfig)
	data, err := parseImageJobReply(body, "", runningHub)
	if err != nil {
		return nil, &agentDrawError{code: "provider_response_invalid", uncertain: true}
	}
	id, status := extractToAPIsTaskID(data), extractToAPIsStatus(data)
	if runningHub {
		id, status = extractRunningHubTaskID(data), extractRunningHubStatus(data)
	}
	if !model.ValidAgentDrawExternalID(id) {
		return nil, &agentDrawError{code: "provider_response_invalid", uncertain: true}
	}
	consistent := validateImageJobOutputs(data, runningHub)
	if !consistent {
		status = "uncertain"
	}
	result.agentReceiptIDs = append(result.agentReceiptIDs, id)
	result.ExternalTaskID = id
	result.ExternalStatus = status
	// The creation response is the first durable identity for an asynchronous
	// provider job. Persist it before waiting or issuing a poll: after this call
	// a local interruption can resume by the same provider receipt, never by
	// sending another paid generation request.
	if task.agentReceipt == nil || task.agentReceipt(task.ctx, result.agentReceiptIDs, status) != nil || !consistent {
		return nil, &agentDrawError{code: "provider_outcome_unknown", uncertain: true}
	}
	deadline := time.Now().Add(toapisMaxWait)
	if runningHub {
		deadline = time.Now().Add(p.runningHubMaxWait())
	}
	interval := p.AgentPollInterval
	if interval <= 0 || interval > 10*time.Second {
		interval = 3 * time.Second
	}
	for {
		result.ExternalStatus = status
		success, failed, pending := isToAPIsSuccessStatus(status), isToAPIsFailedStatus(status), isToAPIsPendingStatus(status)
		if runningHub {
			success, failed, pending = isRunningHubSuccessStatus(status), isRunningHubFailedStatus(status), !isRunningHubSuccessStatus(status) && !isRunningHubFailedStatus(status)
		}
		if success {
			if runningHub {
				return json.Marshal(map[string]interface{}{"data": extractRunningHubResults(data)})
			}
			return json.Marshal(normalizeToAPIsImageResponse(data, id, status))
		}
		if failed {
			return nil, &agentDrawError{code: "provider_job_failed"}
		}
		if !pending || time.Now().After(deadline) {
			return nil, &agentDrawError{code: "provider_outcome_unknown", uncertain: true}
		}
		timer := time.NewTimer(interval)
		select {
		case <-task.ctx.Done():
			timer.Stop()
			return nil, &agentDrawError{code: "provider_outcome_unknown", uncertain: true}
		case <-timer.C:
		}
		poll := &HTTPRequest{URL: buildToAPIsStatusEndpoint(original.URL, id), Method: http.MethodGet, Headers: original.Headers, Timeout: 25 * time.Second}
		if runningHub {
			poll.URL, poll.Method, poll.Body = runningHubQueryEndpoint, http.MethodPost, map[string]interface{}{"taskId": id}
		}
		httpStatus, next, err := p.agentDo(task.ctx, poll, 4<<20)
		if err != nil || httpStatus < 200 || httpStatus >= 300 {
			return nil, &agentDrawError{code: "provider_outcome_unknown", uncertain: true}
		}
		data, err = parseImagePollReply(next, id, runningHub)
		if err != nil {
			return nil, &agentDrawError{code: "provider_outcome_unknown", uncertain: true}
		}
		status = extractToAPIsStatus(data)
		if runningHub {
			status = extractRunningHubStatus(data)
		}
	}
}

func (p *RequestPool) agentResponseImages(ctx context.Context, body []byte, limit int) ([][]byte, error) {
	bad := func() ([][]byte, error) {
		return nil, &agentDrawError{code: "provider_result_invalid", uncertain: true}
	}
	if limit < 1 || limit > 3 {
		return bad()
	}
	if strings.HasPrefix(http.DetectContentType(body), "image/") {
		if len(body) > AgentDrawMaxImageBytes {
			return bad()
		}
		return [][]byte{body}, nil
	}
	var data map[string]interface{}
	if json.Unmarshal(body, &data) != nil || !syncImageOutputOK(data) {
		return bad()
	}
	type imageSource struct{ encoded, url string }
	var sources []imageSource
	if items, ok := data["data"].([]interface{}); ok {
		for _, item := range items {
			obj, _ := item.(map[string]interface{})
			if !syncImageOutputOK(obj) {
				sources = append(sources, imageSource{})
				continue
			}
			b64, _ := obj["b64_json"].(string)
			rawURL, _ := obj["url"].(string)
			sources = append(sources, imageSource{encoded: b64, url: rawURL})
		}
	}
	if candidates, ok := data["candidates"].([]interface{}); ok {
		for _, candidate := range candidates {
			obj, _ := candidate.(map[string]interface{})
			content, _ := obj["content"].(map[string]interface{})
			parts, _ := content["parts"].([]interface{})
			for _, part := range parts {
				p, _ := part.(map[string]interface{})
				if thought, _ := p["thought"].(bool); thought {
					continue
				}
				inline, _ := p["inlineData"].(map[string]interface{})
				if inline == nil {
					inline, _ = p["inline_data"].(map[string]interface{})
				}
				if value, _ := inline["data"].(string); value != "" {
					sources = append(sources, imageSource{encoded: value})
				}
			}
		}
	}
	if len(sources) == 0 {
		choices, _ := data["choices"].([]interface{})
		if len(choices) > 0 {
			first, _ := choices[0].(map[string]interface{})
			message, _ := first["message"].(map[string]interface{})
			content, _ := message["content"].(string)
			for _, marker := range []string{"![image](", "![Image]("} {
				if start := strings.Index(content, marker); start >= 0 {
					value := content[start+len(marker):]
					if end := strings.Index(value, ")"); end >= 0 {
						value = value[:end]
						if strings.HasPrefix(value, "https://") {
							sources = append(sources, imageSource{url: value})
						} else {
							if strings.HasPrefix(value, "data:image/") {
								if comma := strings.IndexByte(value, ','); comma >= 0 {
									value = value[comma+1:]
								}
							}
							sources = append(sources, imageSource{encoded: value})
						}
					}
					break
				}
			}
		}
	}
	if len(sources) == 0 || len(sources) > limit {
		return bad()
	}
	images := make([][]byte, len(sources))
	var partial error
	for i, source := range sources {
		var data []byte
		var err error
		switch {
		case source.encoded != "":
			if len(source.encoded) <= base64.StdEncoding.EncodedLen(AgentDrawMaxImageBytes) {
				data, err = base64.StdEncoding.Strict().DecodeString(source.encoded)
			}
		case source.url != "":
			data, err = p.agentFetchImage(ctx, source.url)
		}
		if err != nil || len(data) == 0 || len(data) > AgentDrawMaxImageBytes {
			if limit == 1 {
				if err != nil && source.encoded == "" {
					return nil, err
				}
				return bad()
			}
			_, partial = bad()
			continue
		}
		images[i] = data
	}
	return images, partial
}
