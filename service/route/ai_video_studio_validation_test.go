package route

import (
	"math"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/model"
)

func validStudioDraft() aiVideoStudioDraftInput {
	return aiVideoStudioDraftInput{
		Name:       "庭院漫游",
		Mode:       "text",
		Prompt:     "清晨的现代庭院，镜头缓慢向前",
		Ratio:      "16:9",
		Resolution: "768p",
		Duration:   8,
		Quantity:   1,
	}
}

func TestValidateAIVideoStudioDraftModes(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*aiVideoStudioDraftInput)
		wantErr bool
	}{
		{name: "text", mutate: func(*aiVideoStudioDraftInput) {}},
		{name: "first frame", mutate: func(in *aiVideoStudioDraftInput) {
			in.Mode = "first_frame"
			in.Ratio = "adaptive"
			in.FirstFrameMediaID = "media-11"
		}},
		{name: "first and last", mutate: func(in *aiVideoStudioDraftInput) {
			in.Mode = "first_last_frame"
			in.Ratio = "adaptive"
			in.FirstFrameMediaID = "media-11"
			in.LastFrameMediaID = "media-12"
		}},
		{name: "reference", mutate: func(in *aiVideoStudioDraftInput) {
			in.Mode = "reference"
			in.ReferencePrompt = "以图片主体和空间关系生成连续镜头"
			in.References = []aiVideoStudioReferenceInput{{MediaID: "media-21", MediaType: "image", Position: 1}}
		}},
		{name: "pure last frame rejected", mutate: func(in *aiVideoStudioDraftInput) {
			in.Mode = "first_last_frame"
			in.Ratio = "adaptive"
			in.LastFrameMediaID = "media-12"
		}, wantErr: true},
		{name: "reference cannot carry frame", mutate: func(in *aiVideoStudioDraftInput) {
			in.Mode = "reference"
			in.FirstFrameMediaID = "media-11"
			in.References = []aiVideoStudioReferenceInput{{MediaID: "media-21", MediaType: "image", Position: 1}}
		}, wantErr: true},
		{name: "text cannot carry media", mutate: func(in *aiVideoStudioDraftInput) { in.FirstFrameMediaID = "media-11" }, wantErr: true},
		{name: "768p maximum duration", mutate: func(in *aiVideoStudioDraftInput) { in.Duration = 30 }},
		{name: "768p over maximum", mutate: func(in *aiVideoStudioDraftInput) { in.Duration = 31 }, wantErr: true},
		{name: "2k maximum duration", mutate: func(in *aiVideoStudioDraftInput) { in.Resolution = "2k"; in.Duration = 15 }},
		{name: "2k duration capped", mutate: func(in *aiVideoStudioDraftInput) { in.Resolution = "2k"; in.Duration = 16 }, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := validStudioDraft()
			tt.mutate(&in)
			err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits())
			if (err != nil) != tt.wantErr {
				t.Fatalf("validate error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestStudioDurationAvailabilityFollowsConfiguredPrices(t *testing.T) {
	unit := int64(2)
	config := model.AIVideoStudioConfig{
		Enabled: false, ProviderConfigured: true,
		Modes:  map[string]bool{"text": true},
		Limits: map[string]int{"max_concurrency": 1, "timeout_seconds": 900, "max_quantity": 1, "max_duration_768p": 30, "max_duration_2k": 15, "max_reference_images": 8, "max_reference_videos": 3, "max_reference_audios": 3, "max_reference_total": 12},
		Prices: completeStudioPrices(unit),
	}
	config.Prices[1].Enabled = true
	if err := validateAIVideoStudioConfig(config); err != nil {
		t.Fatalf("disabled config should preserve delivery limits without inventing a long-tier price: %v", err)
	}
	if _, ok := studioPrice(config.Prices, "768p", 15); !ok {
		t.Fatal("configured 768p base tier is unavailable at 15 seconds")
	}
	if _, ok := studioPrice(config.Prices, "768p", 16); ok {
		t.Fatal("unpriced 768p long tier became available")
	}
	config.Enabled = true
	if err := validateAIVideoStudioConfig(config); err == nil {
		t.Fatal("enabled 30-second config accepted without a long-tier price")
	}
	state := studioReadiness(config, &model.AIVideoStudioStore{Ready: true}, nil)
	if state.BillingReady || state.NewTasksReady {
		t.Fatalf("invalid persisted runtime config exposed capabilities: %+v", state)
	}
	config.Limits["max_duration_768p"] = 15
	config.Limits["max_duration_2k"] = 10
	if err := validateAIVideoStudioConfig(config); err != nil {
		t.Fatalf("enabled persisted lower duration limits should not require a long-tier price: %v", err)
	}
	config.Limits["max_duration_768p"] = 30
	config.Limits["max_duration_2k"] = 15
	config.Prices[3].Enabled = true
	if err := validateAIVideoStudioConfig(config); err != nil {
		t.Fatalf("enabled 30-second config with its own positive price should pass: %v", err)
	}
	if _, ok := studioPrice(config.Prices, "768p", 30); !ok {
		t.Fatal("configured 768p long tier is unavailable at 30 seconds")
	}
}

func TestStudioDurationCapabilitiesFailClosedForInvalidRuntimeConfig(t *testing.T) {
	unit := int64(2)
	config := model.AIVideoStudioConfig{
		Enabled: true, ProviderConfigured: true,
		Modes:  map[string]bool{"text": true},
		Limits: map[string]int{"max_concurrency": 1, "timeout_seconds": 900, "max_quantity": 1, "max_duration_768p": 30, "max_duration_2k": 15, "max_reference_images": 8, "max_reference_videos": 3, "max_reference_audios": 3, "max_reference_total": 12},
		Prices: completeStudioPrices(unit),
	}
	config.Prices[1].Enabled = true
	readiness := studioReadiness(config, &model.AIVideoStudioStore{Ready: true}, nil)
	resolutions, durations := studioDurationCapabilities(config, readiness)
	if len(resolutions) != 0 || len(durations) != 0 {
		t.Fatalf("invalid runtime config leaked duration capabilities: resolutions=%v durations=%v", resolutions, durations)
	}
	config.Prices[3].Enabled = true
	readiness = studioReadiness(config, &model.AIVideoStudioStore{Ready: true}, nil)
	resolutions, durations = studioDurationCapabilities(config, readiness)
	if len(resolutions) != 1 || resolutions[0] != "768p" || len(durations["768p"].([]int)) == 0 {
		t.Fatalf("valid priced duration capabilities missing: resolutions=%v durations=%v", resolutions, durations)
	}
}

func TestValidateAIVideoStudioReferences(t *testing.T) {
	in := validStudioDraft()
	in.Mode = "reference"
	in.ReferencePrompt = "按素材编号组织画面"
	for i := 0; i < 8; i++ {
		in.References = append(in.References, aiVideoStudioReferenceInput{MediaID: "image-" + string(rune('a'+i)), MediaType: "image", Position: i + 1})
	}
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err != nil {
		t.Fatalf("boundary references should pass: %v", err)
	}
	in.References = append(in.References, aiVideoStudioReferenceInput{MediaID: "image-over", MediaType: "image", Position: 9})
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err == nil {
		t.Fatal("image reference over limit should fail")
	}
}

func TestValidateAIVideoStudioReferencesRejectDuplicateAndBrokenOrder(t *testing.T) {
	in := validStudioDraft()
	in.Mode = "reference"
	in.References = []aiVideoStudioReferenceInput{
		{MediaID: "video-7", MediaType: "video", DurationSeconds: 5, Position: 1},
		{MediaID: "video-7", MediaType: "video", DurationSeconds: 5, Position: 2},
	}
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err == nil {
		t.Fatal("duplicate media should fail")
	}
	in.References = []aiVideoStudioReferenceInput{{MediaID: "audio-7", MediaType: "audio", DurationSeconds: 5, Position: 2}}
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err == nil {
		t.Fatal("non-contiguous positions should fail")
	}
}

func TestValidateAIVideoStudioDraftSaveAllowsIncompleteCreation(t *testing.T) {
	in := validStudioDraft()
	in.Name = ""
	in.Mode = "reference"
	in.Prompt = ""
	in.References = nil
	if err := validateAIVideoStudioDraftSave(in, defaultAIVideoStudioLimits()); err != nil {
		t.Fatalf("incomplete draft should remain saveable: %v", err)
	}
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err == nil {
		t.Fatal("incomplete draft must not be quotable")
	}
}

func TestValidateAIVideoStudioConfigFailsClosed(t *testing.T) {
	price := int64(2)
	config := model.AIVideoStudioConfig{
		Enabled: true, ProviderConfigured: false,
		Modes:  map[string]bool{"text": true},
		Limits: map[string]int{"max_concurrency": 1, "timeout_seconds": 900, "max_quantity": 1, "max_duration_768p": 15, "max_duration_2k": 15, "max_reference_images": 8, "max_reference_videos": 3, "max_reference_audios": 3, "max_reference_total": 12},
		Prices: completeStudioPrices(price),
	}
	config.Prices[1].Enabled = true
	if err := validateAIVideoStudioConfig(config); err != nil {
		t.Fatalf("provider readiness must not block saving operational intent: %v", err)
	}
	config.ProviderConfigured = true
	if err := validateAIVideoStudioConfig(config); err != nil {
		t.Fatalf("complete config should pass: %v", err)
	}
	config.Limits["max_duration_2k"] = 16
	if err := validateAIVideoStudioConfig(config); err == nil {
		t.Fatal("2K over 15 seconds must reject")
	}
}

func TestAIVideoStudioGenerationReadinessFailsClosed(t *testing.T) {
	if studioExecutionReady() || studioAccountingReady() {
		t.Fatal("generation must remain closed until execution and accounting are durably integrated")
	}
}

func TestAIVideoStudioManagementAcceptsWorkerBatchStates(t *testing.T) {
	for _, status := range []string{"", "queued", "submitting", "submitted", "running", "uncertain", "completed", "partial_success", "failed", "cancelled"} {
		if !validStudioBatchStatus(status) {
			t.Errorf("worker/client batch state rejected by management: %q", status)
		}
	}
	for _, status := range []string{"retain_failed", "reconciliation_required", "unknown", "completed OR 1=1"} {
		if validStudioBatchStatus(status) {
			t.Errorf("unimplemented or invalid batch filter accepted: %q", status)
		}
	}
}

func completeStudioPrices(unit int64) []model.AIVideoStudioPrice {
	return []model.AIVideoStudioPrice{
		{Code: "ai_video_studio_prompt_optimize", Label: "提示词优化", BillingUnit: "per_request", UnitStones: &unit},
		{Code: "ai_video_studio_768p", Label: "768P", BillingUnit: "per_second", UnitStones: &unit},
		{Code: "ai_video_studio_2k", Label: "2K", BillingUnit: "per_second", UnitStones: &unit},
		{Code: "ai_video_studio_768p_long", Label: "768P长视频", BillingUnit: "per_second", UnitStones: &unit},
	}
}

func TestValidateAIVideoStudioConfigRejectsDuplicateOrMissingPrices(t *testing.T) {
	unit := int64(2)
	config := model.AIVideoStudioConfig{
		Modes:  map[string]bool{"text": true},
		Limits: map[string]int{"max_concurrency": 1, "timeout_seconds": 900, "max_quantity": 1, "max_duration_768p": 15, "max_duration_2k": 15, "max_reference_images": 8, "max_reference_videos": 3, "max_reference_audios": 3, "max_reference_total": 12},
		Prices: completeStudioPrices(unit),
	}
	config.Prices[1].Enabled = true
	config.Prices = append(config.Prices, config.Prices[1])
	if err := validateAIVideoStudioConfig(config); err == nil {
		t.Fatal("duplicate price code must fail closed")
	}
	config.Prices = completeStudioPrices(unit)[:3]
	if err := validateAIVideoStudioConfig(config); err == nil {
		t.Fatal("missing required price code must fail closed")
	}
	config.Prices = completeStudioPrices(unit)
	if _, ok := studioPrice(append(config.Prices, config.Prices[1]), "768p", 8); ok {
		t.Fatal("ambiguous persisted price must not be selected")
	}
}

func TestCalculateAIVideoStudioQuoteTotalRejectsOverflowAndUnsafeValues(t *testing.T) {
	if _, _, err := calculateAIVideoStudioQuoteTotal(math.MaxInt64, 30, 10, "per_second"); err == nil {
		t.Fatal("overflowing quote must fail")
	}
	if _, _, err := calculateAIVideoStudioQuoteTotal(1, 30, 0, "per_second"); err == nil {
		t.Fatal("zero quantity must fail")
	}
	units, total, err := calculateAIVideoStudioQuoteTotal(2, 8, 3, "per_second")
	if err != nil || units != 24 || total != 48 {
		t.Fatalf("units=%d total=%d err=%v", units, total, err)
	}
}

func TestValidateAIVideoStudioPromptLengthBoundary(t *testing.T) {
	in := validStudioDraft()
	in.Prompt = strings.Repeat("画", 7000)
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err != nil {
		t.Fatalf("7000 rune prompt should pass: %v", err)
	}
	in.Prompt += "面"
	if err := validateAIVideoStudioDraftSave(in, defaultAIVideoStudioLimits()); err == nil {
		t.Fatal("7001 rune prompt must fail")
	}
	in = validStudioDraft()
	in.Mode = "reference"
	in.Prompt = ""
	in.ReferencePrompt = strings.Repeat("参", 7000)
	in.References = []aiVideoStudioReferenceInput{{MediaID: "image-1", MediaType: "image", Position: 1}}
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err != nil {
		t.Fatalf("7000 rune reference prompt without purpose should pass: %v", err)
	}
	in.References[0].Purpose = "控制庭院风格"
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err == nil {
		t.Fatal("reference prompt plus provider-visible purpose over 7000 runes must fail before quote")
	}
	in.ReferencePrompt = "庭院镜头"
	in.References[0].Purpose = strings.Repeat("用", 121)
	if err := validateAIVideoStudioDraft(in, defaultAIVideoStudioLimits()); err == nil {
		t.Fatal("purpose over 120 runes must fail before quote")
	}
}

func TestStudioLimitsPreserveExplicitZeroReferenceLimits(t *testing.T) {
	limits := studioLimitsFromConfig(model.AIVideoStudioConfig{Limits: map[string]int{
		"max_quantity": 1, "max_duration_768p": 15, "max_duration_2k": 10,
		"max_reference_images": 0, "max_reference_videos": 0,
		"max_reference_audios": 0, "max_reference_total": 0,
	}})
	if limits.ImageMax != 0 || limits.VideoMax != 0 || limits.AudioMax != 0 || limits.TotalMax != 0 {
		t.Fatalf("explicit zero limits restored defaults: %+v", limits)
	}
	if limits.MaxDuration768p != 15 || limits.MaxDuration2k != 10 {
		t.Fatalf("explicit persisted duration limits restored defaults: %+v", limits)
	}
}

func TestStudioReadinessRequiresAnActuallyBillableDuration(t *testing.T) {
	unit := int64(2)
	config := model.AIVideoStudioConfig{
		Enabled: true, ProviderConfigured: true,
		Modes:  map[string]bool{"text": true},
		Limits: map[string]int{"max_concurrency": 3, "timeout_seconds": 900, "max_quantity": 1, "max_duration_768p": 15, "max_duration_2k": 15, "max_reference_images": 8, "max_reference_videos": 3, "max_reference_audios": 3, "max_reference_total": 12},
		Prices: completeStudioPrices(unit),
	}
	config.Prices[3].Enabled = true // 768p_long only, but configured duration stops at 15s.
	state := studioReadiness(config, &model.AIVideoStudioStore{Ready: true}, nil)
	if state.BillingReady || state.NewTasksReady {
		t.Fatalf("unreachable price tier reported ready: %+v", state)
	}
}

func TestStudioReadinessClosesReferenceModeWithZeroCapacity(t *testing.T) {
	unit := int64(2)
	config := model.AIVideoStudioConfig{
		Enabled: true, ProviderConfigured: true,
		Modes:  map[string]bool{"reference": true},
		Limits: map[string]int{"max_concurrency": 3, "timeout_seconds": 900, "max_quantity": 1, "max_duration_768p": 15, "max_duration_2k": 15, "max_reference_images": 0, "max_reference_videos": 0, "max_reference_audios": 0, "max_reference_total": 0},
		Prices: completeStudioPrices(unit),
	}
	config.Prices[1].Enabled = true
	state := studioReadiness(config, &model.AIVideoStudioStore{Ready: true}, nil)
	if state.ModeReadiness["reference"]["enabled"] == true || state.ModeReadiness["reference"]["disabled_reason"] != "参考素材上限未开放" || state.NewTasksReady {
		t.Fatalf("zero-capacity reference mode reported ready: %+v", state)
	}
}

func TestStudioReadyPriceFailsClosedForModeAndTier(t *testing.T) {
	unit := int64(2)
	config := model.AIVideoStudioConfig{
		Limits: map[string]int{"max_duration_768p": 30, "max_duration_2k": 15},
		Prices: completeStudioPrices(unit),
	}
	config.Prices[1].Enabled = true
	draft := model.AIVideoStudioDraft{Mode: "text", Resolution: "768p", Duration: 8}
	closed := aiVideoStudioReadiness{ModeReadiness: map[string]gin.H{"text": {"enabled": false, "disabled_reason": "素材依赖未就绪"}}}
	if _, _, ok := studioReadyPrice(config, closed, draft); ok {
		t.Fatal("closed mode accepted for a new quote or batch")
	}
	open := aiVideoStudioReadiness{ModeReadiness: map[string]gin.H{"text": {"enabled": true, "disabled_reason": ""}}}
	draft.Resolution = "2k"
	if _, _, ok := studioReadyPrice(config, open, draft); ok {
		t.Fatal("unpriced tier accepted for a new quote or batch")
	}
	config.Prices[2].Enabled = true
	draft.Duration = 16
	if _, _, ok := studioReadyPrice(config, open, draft); ok {
		t.Fatal("previously quoted 2K duration accepted after its configured limit was lowered")
	}
	config.Prices[3].Enabled = true
	draft.Resolution = "768p"
	draft.Duration = 30
	config.Limits["max_duration_768p"] = 15
	if _, _, ok := studioReadyPrice(config, open, draft); ok {
		t.Fatal("previously quoted 768P long duration accepted after its configured limit was lowered")
	}
}
