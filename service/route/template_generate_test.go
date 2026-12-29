package route

import (
	"math"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"service/model"
)

func TestTemplateGenerateChargeOverflow(t *testing.T) {
	for _, tc := range []struct {
		price, count int64
		want         int64
		valid        bool
	}{
		{6148914691236517206, 3, 0, false}, // Previously wrapped to two stones.
		{math.MaxInt64/3 + 1, 3, 0, false},
		{math.MaxInt64 / 3, 3, math.MaxInt64 / 3 * 3, true},
		{math.MaxInt64, 1, math.MaxInt64, true},
		{-1, 1, 0, false},
		{0, 1, 0, true},
		{20, 10, 60, true},
	} {
		_, charge, err := templateGenerationCharge(&model.AIPricing{Stones: tc.price}, map[string]any{"generate_count": tc.count})
		if (err == nil) != tc.valid || charge != tc.want {
			t.Errorf("%d x %d got charge %d err %v", tc.price, tc.count, charge, err)
		}
	}
}

func TestTemplateGenerateRejectAmbiguousIntent(t *testing.T) {
	for _, tc := range []struct{ contentType, body string }{
		{"multipart/form-data", genKeyBody},
		{"Multipart/Form-Data; boundary=x", genKeyBody},
		{"application/json", `{"idempotency_key":"x","idempotency_key":"y"}`},
		{"application/json", `{"expected_price":12,"expected_price":13}`},
		{"application/json", `{"idempotencyKey":"wrong"}`},
		{"application/json", `{"idempotency_key":"` + strings.Repeat("z", 129) + `"}`},
	} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		ctx.Request.Header.Set("Content-Type", tc.contentType)
		if _, err := parseTemplateGeneration(ctx, 1, 10); err == nil {
			t.Errorf("accepted ambiguous intent %q %q", tc.contentType, tc.body)
		}
	}
}
