//go:build live_smoke

package component

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "golang.org/x/image/webp"

	"service/config"
)

const liveImageSmokePrompt = "Render this simple house as an architectural sketch. Keep the 4:3 composition, door and window positions. No text or logos."

// Generate the same non-customer reference for both tiers. Only its GET is
// served in memory; generation, storage and both result reads use real services.
func liveImageSmokeReference(t *testing.T) ([]byte, image.Point) {
	t.Helper()
	house := image.NewGray(image.Rect(0, 0, 800, 600))
	fill := func(r image.Rectangle, c image.Image) {
		draw.Draw(house, r, c, image.Point{}, draw.Src)
	}
	fill(house.Bounds(), image.White)
	fill(image.Rect(150, 240, 650, 500), image.Black)
	fill(image.Rect(158, 248, 642, 492), image.White)
	for y := 90; y < 250; y++ {
		dx := (y - 90) * 2
		fill(image.Rect(400-dx, y, 401+dx, y+1), image.Black)
	}
	fill(image.Rect(220, 295, 385, 410), image.Black)
	fill(image.Rect(470, 295, 570, 500), image.Black)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, house, nil); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes(), house.Bounds().Size()
}

type liveImageSmokeSummary struct {
	Model            string   `json:"model"`
	EndpointHost     string   `json:"endpoint_host"`
	GeneratedCount   int      `json:"generated_count"`
	Kind             string   `json:"kind"`
	Width            int      `json:"width"`
	Height           int      `json:"height"`
	RawWidth         int      `json:"raw_width"`
	RawHeight        int      `json:"raw_height"`
	SourceWidth      int      `json:"source_width,omitempty"`
	SourceHeight     int      `json:"source_height,omitempty"`
	RequestedSize    string   `json:"requested_size"`
	FallbackModels   []string `json:"fallback_models"`
	ImageBytes       int64    `json:"image_bytes"`
	StorageHost      string   `json:"storage_host"`
	StorageGETStatus int      `json:"storage_get_status"`
}

func TestLiveImageSmoke(t *testing.T) {
	if os.Getenv("JDLG_LIVE_IMAGE_SMOKE") != "1" {
		t.Skip("set JDLG_LIVE_IMAGE_SMOKE=1 to run the charged production smoke test")
	}

	cfg := config.Init()
	wantConfiguredModel := config.LaoZhangWebImageModel
	if cfg.AI.LaoZhangConfiguredChain {
		wantConfiguredModel = config.LaoZhangConfiguredWebImageModel
	}
	tier := os.Getenv("JDLG_DRAW_SMOKE_TIER")
	quality, wantModel, wantPath := "hd", "gpt-image-2.5-web", "/v1/images/generations"
	if !cfg.AI.LaoZhangConfiguredChain {
		switch tier {
		case "2K":
		case "4K":
			quality, wantModel, wantPath = "uhd", "gemini-nano-banana-3", "/v1beta/models/gemini-nano-banana-3:generateContent"
		default:
			t.Fatal("set JDLG_DRAW_SMOKE_TIER to exactly one of 2K or 4K")
		}

	}
	if cfg.AI.LaoZhangImageBaseURL != defaultLaoZhangImageBaseURL {
		t.Fatalf("image gateway safety gate rejected host %q", hostname(cfg.AI.LaoZhangImageBaseURL))
	}
	if cfg.AI.LaoZhangImageModel != wantConfiguredModel {
		t.Fatalf("image model safety gate rejected %q", cfg.AI.LaoZhangImageModel)
	}
	if strings.TrimSpace(cfg.AI.LaoZhangAPIKey) == "" {
		t.Fatal("LAOZHANG_API_KEY is not configured")
	}

	db, err := sql.Open("mysql", cfg.MySQL.DSN)
	if err != nil {
		t.Fatalf("open production database: %v", err)
	}
	defer db.Close()

	dbCtx, cancelDB := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelDB()
	tx, err := db.BeginTx(dbCtx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read-only config transaction: %v", err)
	}
	defer tx.Rollback()

	dbConfig, err := readLiveImageConfig(dbCtx, tx)
	if err != nil {
		t.Fatalf("read production image config: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("close read-only config transaction: %v", err)
	}
	cancelDB()

	processor := NewAITaskProcessor(nil, nil, nil, nil, nil, nil, nil, nil, cfg)
	if cfg.AI.LaoZhangConfiguredChain {
		liveConfiguredImageSmoke(t, cfg, processor, dbConfig)
		return
	}
	const referenceURL = "https://reference.example.test/house.jpg"
	reference, source := liveImageSmokeReference(t)
	payload := map[string]interface{}{
		"generate_count": 1, "quality": quality, "canvas": DrawCanvasFollowSource,
		"original_image_url": referenceURL, "source_width": source.X, "source_height": source.Y,
	}
	runtimeConfig := processor.applyRuntimeAIDrawProviderDefaults(dbConfig, "ai_draw", true)
	runtimeConfig = processor.normalizeRuntimeAIConfigData(runtimeConfig, "ai_draw", true)
	runtimeConfig, backups := processor.resolveImagePlan(runtimeConfig, true, false, payload)
	if runtimeConfig == nil || len(backups) != 0 || runtimeConfig.APIEndpoint != defaultLaoZhangImageBaseURL+wantPath ||
		resolveConfiguredModel(runtimeConfig) != wantModel || runtimeConfig.APIKey != cfg.AI.LaoZhangAPIKey {
		t.Fatalf("runtime safety gate rejected %s route or fallback configuration", tier)
	}

	cosClient, err := InitCOSClient(cfg, nil)
	if err != nil {
		t.Fatalf("initialize COS client: %v", err)
	}
	pool := &RequestPool{cfg: cfg, cosClient: cosClient}
	var receipt *imageReceipt
	client := *pool.agentHTTPClient()
	transport := client.Transport
	client.Transport = agentDrawRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != referenceURL {
			return transport.RoundTrip(r)
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || receipt != nil {
			return nil, fmt.Errorf("unexpected or repeated synthetic reference request")
		}
		receipt = currentImageReceipt(r.Context())
		if receipt == nil {
			return nil, fmt.Errorf("missing generation receipt")
		}
		return agentDrawHTTPResponse(http.StatusOK, reference), nil
	})
	pool.AgentHTTPClient = &client
	taskCtx := CreateAITaskContext(
		fmt.Sprintf("draw-live-smoke-%s-%d", tier, time.Now().UnixNano()),
		0,
		"ai_draw",
		runtimeConfig,
		nil,
		payload,
		liveImageSmokePrompt,
		referenceURL,
		nil,
	)
	defer taskCtx.Cancel()

	result := pool.executeAITask(taskCtx)
	if !result.Success {
		t.Fatalf("image pipeline failed; inspect the private smoke log")
	}
	if receipt == nil || !receipt.row.Delivered || receipt.row.HTTPStatus != http.StatusOK || receipt.row.Quality != tier ||
		result.UsedModel != wantModel || len(result.AttemptedModels) != 1 || len(result.ImageModels) != 1 {
		t.Fatalf("unexpected delivery receipt for %s", tier)
	}
	if len(result.ResultURLs) != 1 || result.ResultURL == "" || result.ResultURLRaw == "" || result.ResultURLRaw == result.ResultURL {
		t.Fatalf("expected exactly one generated image, got %d", len(result.ResultURLs))
	}

	preview, err := readLiveImageFile(taskCtx.ctx, result.ResultURL)
	if err != nil {
		t.Fatalf("read stored preview: %v", err)
	}
	raw, err := readLiveImageFile(taskCtx.ctx, result.ResultURLRaw)
	if err != nil {
		t.Fatalf("read stored original: %v", err)
	}
	for _, file := range []liveImageFile{preview, raw} {
		if ratioDeviation(file.Width, file.Height, source.X, source.Y) > 0.005 {
			t.Fatalf("stored dimensions %dx%d differ from reference ratio %d:%d", file.Width, file.Height, source.X, source.Y)
		}
	}
	if tier == "4K" && (raw.Width < 3840 || raw.Width*raw.Height < 3840*2160) {
		t.Fatalf("stored 4K original too small: %dx%d", raw.Width, raw.Height)
	}
	if tier == "2K" && (raw.Width != 2048 || raw.Height != 1536) {
		t.Fatalf("stored 2K original %dx%d, want 2048x1536", raw.Width, raw.Height)
	}

	summaryJSON, err := json.Marshal(liveImageSmokeSummary{
		Model:            result.UsedModel,
		EndpointHost:     hostname(result.APIEndpoint),
		GeneratedCount:   len(result.ResultURLs),
		Kind:             "image-to-image",
		Width:            preview.Width,
		Height:           preview.Height,
		RawWidth:         raw.Width,
		RawHeight:        raw.Height,
		SourceWidth:      source.X,
		SourceHeight:     source.Y,
		RequestedSize:    receipt.row.RequestedSize,
		FallbackModels:   []string{},
		ImageBytes:       preview.Bytes,
		StorageHost:      preview.Host,
		StorageGETStatus: preview.Status,
	})
	if err != nil {
		t.Fatalf("marshal smoke summary: %v", err)
	}
	fmt.Printf("LIVE_IMAGE_SMOKE_RESULT %s\n", summaryJSON)
}

// Verify the complete configured plan, but never send a paid fallback from a smoke test.
func liveConfiguredImageSmoke(t *testing.T, cfg *config.Config, processor *AITaskProcessor, dbConfig *AIAPIConfigData) {
	t.Helper()
	var err error
	referenceURL := os.Getenv("JDLG_DRAW_SMOKE_REFERENCE")
	hasReference := referenceURL != ""
	kind, prompt := "text-to-image", "A clean architectural concept sketch of a small modern courtyard house, white background, simple black lines, no text, no logo"
	payload := map[string]interface{}{"generate_count": 1, "canvas": "1:1", "quality": "hd"}
	var source liveImageFile
	if hasReference {
		source, err = readLiveImageFile(context.Background(), referenceURL)
		if err != nil {
			t.Fatalf("read synthetic reference dimensions: %v", err)
		}
		kind = "image-to-image"
		payload["canvas"] = DrawCanvasFollowSource
		payload["original_image_url"] = referenceURL
		payload["source_width"], payload["source_height"] = source.Width, source.Height
		prompt = "Use the attached reference. Keep its background, aspect ratio and central lettering. Add a small thin outline circle in the upper left corner."
	}
	runtimeConfig := processor.applyRuntimeAIDrawProviderDefaults(dbConfig, "ai_draw", hasReference)
	runtimeConfig = processor.normalizeRuntimeAIConfigData(runtimeConfig, "ai_draw", hasReference)
	runtimeConfig, backups := processor.resolveImagePlan(runtimeConfig, hasReference, false, payload)
	if runtimeConfig == nil {
		t.Fatal("production image config resolved to nil")
	}

	model := resolveConfiguredModel(runtimeConfig)
	endpointHost := hostname(runtimeConfig.APIEndpoint)
	if endpointHost != "api2.laozhang.ai" || model != config.LaoZhangConfiguredWebImageModel || runtimeConfig.APIEndpoint != laoZhangImageGenerationEndpoint || runtimeConfig.APIKey != cfg.AI.LaoZhangAPIKey {
		t.Fatalf("runtime route safety gate rejected model=%q host=%q", model, endpointHost)
	}

	fallbackModels := make([]string, 0, 3)
	for _, fallback := range backups {
		fallbackModels = append(fallbackModels, resolveConfiguredModel(fallback))
	}
	if len(fallbackModels) != 3 || fallbackModels[0] != config.LaoZhangVIPFallbackImageModel ||
		fallbackModels[1] != "gemini-3-pro-image-preview" || fallbackModels[2] != "seedream-4-5-251128" {
		t.Fatalf("unexpected configured fallback chain %v", fallbackModels)
	}

	cosClient, err := InitCOSClient(cfg, nil)
	if err != nil {
		t.Fatalf("initialize COS client: %v", err)
	}
	pool := &RequestPool{cfg: cfg, cosClient: cosClient}
	taskCtx := CreateAITaskContext(
		fmt.Sprintf("draw-web-live-smoke-%d", time.Now().UnixNano()),
		0,
		"ai_draw",
		runtimeConfig,
		nil,
		payload,
		prompt,
		referenceURL,
		nil,
	)
	defer taskCtx.Cancel()

	body, err := pool.buildRequestBody(taskCtx)
	if err != nil {
		t.Fatalf("build live smoke request: %v", err)
	}
	requestedSize, _ := body["size"].(string)
	result := pool.executeAITask(taskCtx)
	if !result.Success {
		t.Fatalf("image pipeline failed; inspect the private smoke log")
	}
	if len(result.ResultURLs) != 1 || result.ResultURL == "" {
		t.Fatalf("expected exactly one generated image, got %d", len(result.ResultURLs))
	}

	preview, err := readLiveImageFile(taskCtx.ctx, result.ResultURL)
	if err != nil {
		t.Fatalf("read stored preview: %v", err)
	}
	raw, err := readLiveImageFile(taskCtx.ctx, result.ResultURLRaw)
	if err != nil {
		t.Fatalf("read stored original: %v", err)
	}
	for _, file := range []liveImageFile{preview, raw} {
		if hasReference && file.Width*source.Height != file.Height*source.Width {
			t.Fatalf("stored dimensions %dx%d differ from reference ratio %d:%d", file.Width, file.Height, source.Width, source.Height)
		}
		if !hasReference && (file.Width != 2048 || file.Height != 2048) {
			t.Fatalf("stored text-to-image dimensions %dx%d, want 2048x2048", file.Width, file.Height)
		}
	}

	summaryJSON, err := json.Marshal(liveImageSmokeSummary{
		Model:            result.UsedModel,
		EndpointHost:     hostname(result.APIEndpoint),
		GeneratedCount:   len(result.ResultURLs),
		Kind:             kind,
		Width:            preview.Width,
		Height:           preview.Height,
		RawWidth:         raw.Width,
		RawHeight:        raw.Height,
		SourceWidth:      source.Width,
		SourceHeight:     source.Height,
		RequestedSize:    requestedSize,
		FallbackModels:   fallbackModels,
		ImageBytes:       preview.Bytes,
		StorageHost:      preview.Host,
		StorageGETStatus: preview.Status,
	})
	if err != nil {
		t.Fatalf("marshal smoke summary: %v", err)
	}
	fmt.Printf("LIVE_IMAGE_SMOKE_RESULT %s\n", summaryJSON)
}

func readLiveImageConfig(ctx context.Context, tx *sql.Tx) (*AIAPIConfigData, error) {
	const query = `SELECT
		COALESCE(task_type, ''), COALESCE(provider_code, ''), COALESCE(provider_name, ''),
		COALESCE(protocol_type, ''), COALESCE(api_endpoint, ''), COALESCE(method, ''),
		COALESCE(api_key, ''), COALESCE(api_key_location, ''), COALESCE(api_key_name, ''),
		COALESCE(headers, ''), COALESCE(body_template, ''), enable_prompt_optimization
		FROM ai_api_config
		WHERE task_type = 'ai_draw'
		ORDER BY is_active DESC, id ASC
		LIMIT 1`

	result := &AIAPIConfigData{}
	err := tx.QueryRowContext(ctx, query).Scan(
		&result.TaskType,
		&result.ProviderCode,
		&result.ProviderName,
		&result.ProtocolType,
		&result.APIEndpoint,
		&result.Method,
		&result.APIKey,
		&result.APIKeyLocation,
		&result.APIKeyName,
		&result.Headers,
		&result.BodyTemplate,
		&result.EnablePromptOptimization,
	)
	if err != nil {
		return nil, err
	}
	return result, nil
}

type liveImageFile struct {
	Width, Height int
	Bytes         int64
	Host          string
	Status        int
}

func readLiveImageFile(ctx context.Context, imageURL string) (liveImageFile, error) {
	parsed, err := url.Parse(imageURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return liveImageFile{}, fmt.Errorf("image URL is not HTTPS")
	}
	requestCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, imageURL, nil)
	if err != nil {
		return liveImageFile{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return liveImageFile{}, fmt.Errorf("image download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") {
		return liveImageFile{}, fmt.Errorf("image download returned HTTP %d or non-image content", resp.StatusCode)
	}
	const maxImageBytes = int64(64 << 20)
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil || int64(len(data)) > maxImageBytes {
		return liveImageFile{}, fmt.Errorf("unexpected image download size")
	}
	header, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return liveImageFile{}, fmt.Errorf("read image dimensions: %w", err)
	}
	if !validDrawGeneratedImageSize(header.Width, header.Height) {
		return liveImageFile{}, fmt.Errorf("unexpected stored image dimensions")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return liveImageFile{}, fmt.Errorf("decode stored image: %w", err)
	}
	return liveImageFile{
		Width: header.Width, Height: header.Height, Bytes: int64(len(data)),
		Host: parsed.Hostname(), Status: resp.StatusCode,
	}, nil
}

func hostname(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}
