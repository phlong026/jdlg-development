package component

import (
	"bytes"
	"fmt"
	"image"
	"io"
	"log"
	"net/http"
	"strings"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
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
	if !isLaoZhangImageRoute(task.APIConfig) || (task.agentTask == nil && task.APIConfig.ProviderCode != "gpt-image-2-web" && !isNanoBananaConfig(task.APIConfig)) {
		return task.Payload
	}
	return map[string]interface{}{"image_size": imageTaskQuality(task.Payload), "aspect_ratio": GetAspectRatioFromPayload(task.Payload)}
}

func acceptsDrawPixelSize(task *AITaskContext, body map[string]interface{}) bool {
	name := resolveConfiguredModel(task.APIConfig)
	// Explicitly configured legacy templates encode their own quality and
	// dimension contract. Fixed Web never sends a quality field.
	if name == config.LaoZhangWebImageModel && task.agentTask == nil && task.APIConfig.ProviderCode == "gpt-image-2-vip" && body["quality"] != nil {
		return false
	}
	switch name {
	case config.LaoZhangWebImageModel, config.LaoZhangVIPFallbackImageModel, "gpt-image-2.5-flare-vip",
		sunburst26, "gpt-image-2.6-sunburst-vip", "gpt-image-2.6-flare", "gpt-image-2.6-flare-vip":
		return true
	}
	return false
}

// The reference URLs are user-controlled. Reuse the same bounded public HTTPS
// transport as agent downloads. Never generate after dropping a failed input.
func (p *RequestPool) drawReferences(task *AITaskContext, limit int) ([]PrivateReferenceImage, error) {
	urls := task.ImageURLs
	if len(urls) == 0 && task.ImageURL != "" {
		urls = []string{task.ImageURL}
	}
	if len(urls) > limit {
		return nil, fmt.Errorf("参考图不能超过 %d 张", limit)
	}
	images := make([]PrivateReferenceImage, 0, len(urls))
	total := 0
	for i, raw := range urls {
		data, err := p.agentFetchImage(task.ctx, strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("参考图 %d 下载失败: %w", i+1, err)
		}
		total += len(data)
		if total > AgentDrawMaxInputBytes {
			return nil, fmt.Errorf("参考图总大小超过限制")
		}
		mime, _, err := validateAgentDrawImage(data)
		if err != nil {
			return nil, fmt.Errorf("参考图 %d 无效: %w", i+1, err)
		}
		images = append(images, PrivateReferenceImage{MIMEType: mime, Data: data})
	}
	return images, nil
}

// Use the documented edits endpoint and file parts. The public image URLs
// should never become form fields or be copied into the generation prompt.
func (p *RequestPool) prepareWebEdit(task *AITaskContext, request *HTTPRequest, body map[string]interface{}) error {
	if !strings.HasSuffix(request.URL, "/v1/images/generations") {
		return fmt.Errorf("绘图编辑接口配置无效")
	}
	images, err := p.drawReferences(task, 16)
	if err != nil {
		return err
	}
	encoded, contentType, err := encodeAgentImageEdit(body, images)
	if err != nil {
		return fmt.Errorf("编码参考图失败: %w", err)
	}
	request.URL = strings.TrimSuffix(request.URL, "/generations") + "/edits"
	request.Body, request.ContentType = encoded, contentType
	for name := range request.Headers {
		if strings.EqualFold(name, "Content-Type") {
			delete(request.Headers, name)
		}
	}
	return nil
}

// COS retries seekable readers internally. A bounded, non-seekable reader
// keeps the retry budget here and reuses the exact same key and image bytes.
func (p *RequestPool) putDrawObject(task *AITaskContext, key string, data []byte, mime string) error {
	size := int64(len(data))
	opts := &cos.ObjectPutOptions{ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{ContentType: mime, ContentLength: size}}
	put := func() (*cos.Response, error) {
		return p.cosClient.Object.Put(task.ctx, key, io.LimitReader(bytes.NewReader(data), size), opts)
	}
	resp, err := put()
	if err == nil || task.ctx.Err() != nil {
		return err
	}
	if resp != nil && resp.Response != nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
		return err
	}
	log.Printf("[AI任务] 对象上传失败，仅重试保存同一份文件: task=%s", task.TaskNo)
	_, err = put()
	return err
}

// A provider-returned URL is untrusted too. Apply the same HTTPS, socket and
// redirect checks as reference downloads, without forwarding credentials.
func (p *RequestPool) downloadDrawResult(task *AITaskContext, rawURL string) ([]byte, string, string, error) {
	if task.TaskType != "ai_draw" || !isLaoZhangImageRoute(task.APIConfig) {
		return fetchRemoteImage(task.ctx, rawURL)
	}
	status, data, err := p.agentDo(task.ctx, &HTTPRequest{URL: rawURL, Method: http.MethodGet, Timeout: remoteResultDownloadTimeout}, 64<<20)
	if err != nil || status != http.StatusOK {
		return nil, "", "", fmt.Errorf("生图结果下载失败")
	}
	mime := http.DetectContentType(data)
	return data, imageExtFromContentType(mime), mime, nil
}
