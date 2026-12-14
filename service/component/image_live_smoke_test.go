//go:build live_smoke

package component

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"service/config"
)

const liveImageSmokePrompt = "A clean architectural concept sketch of a small modern courtyard house, white background, simple black lines, no text, no logo"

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
	if cfg.AI.LaoZhangImageBaseURL != defaultLaoZhangImageBaseURL {
		t.Fatalf("image gateway safety gate rejected host %q", hostname(cfg.AI.LaoZhangImageBaseURL))
	}
	if cfg.AI.LaoZhangImageModel != config.LaoZhangWebImageModel {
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
	referenceURL := os.Getenv("JDLG_DRAW_SMOKE_REFERENCE")
	hasReference := referenceURL != ""
	kind, prompt := "text-to-image", liveImageSmokePrompt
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
	if runtimeConfig == nil {
		t.Fatal("production image config resolved to nil")
	}

	runtimeConfig, backups := processor.resolveImagePlan(runtimeConfig, hasReference, false, payload, "draw-web-live-smoke")
	if runtimeConfig == nil {
		t.Fatal("image gateway rejected by runtime safety check")
	}
	model := resolveConfiguredModel(runtimeConfig)
	endpointHost := hostname(runtimeConfig.APIEndpoint)
	if endpointHost != "api2.laozhang.ai" || model != config.LaoZhangWebImageModel {
		t.Fatalf("runtime route safety gate rejected model=%q host=%q", model, endpointHost)
	}

	fallbackModels := make([]string, 0, 3)
	for _, fallback := range backups {
		fallbackModels = append(fallbackModels, resolveConfiguredModel(fallback))
	}
	if len(fallbackModels) != 1 || fallbackModels[0] != nanoBanana3 {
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
		// A reference too large to keep its exact ratio is followed approximately.
		if hasReference && ratioDeviation(file.Width, file.Height, source.Width, source.Height) > 0.005 {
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
	const maxImageBytes = int64(32 << 20)
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil || int64(len(data)) > maxImageBytes {
		return liveImageFile{}, fmt.Errorf("unexpected image download size")
	}
	header, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return liveImageFile{}, fmt.Errorf("read image dimensions: %w", err)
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
