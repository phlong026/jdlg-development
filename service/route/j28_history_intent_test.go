package route

import (
	"encoding/json"
	"testing"
)

func TestJ28DrawRepricingRequiresBothInputsAndKeepsTheFirstReceiptMySQL(t *testing.T) {
	f := newGenFixture(t)
	reject := func(body, reason string) {
		t.Helper()
		raw := f.post(t, 1, 10, body, 409)
		var got struct{ Data struct{ Reason string } }
		if err := json.Unmarshal([]byte(raw), &got); err != nil || got.Data.Reason != reason {
			t.Fatalf("reason=%q want %q: %v", got.Data.Reason, reason, err)
		}
	}
	reject(`{"idempotency_key":"once"}`, "confirmation_required")
	reject(`{"expected_price":20}`, "confirmation_required")
	f.exec(t, "UPDATE ai_pricing SET stones=27 WHERE scene='ai_draw_single'")
	reject(genKeyBody, "price_changed")
	f.check(t, 100, 0)
	const updated = `{"expected_price":27,"idempotency_key":"once"}`
	first := f.post(t, 1, 10, updated, 200)
	f.check(t, 73, 1)
	f.exec(t, "UPDATE ai_pricing SET stones=30 WHERE scene='ai_draw_single'")
	reject(`{"idempotency_key":"once","expected_price":30}`, "request_conflict")
	if replay := f.post(t, 1, 10, `{"idempotency_key":"once","expected_price":27}`, 200); replay != first {
		t.Fatal("retry repriced the accepted task")
	}
	f.check(t, 73, 1)
}
