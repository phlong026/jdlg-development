package main

import (
	"context"
	"strings"
	"testing"
)

func TestReconcileRequiresExactIdentityAndAmount(t *testing.T) {
	for _, tc := range []struct {
		input string
		valid bool
	}{
		{"request_id,model,usd_micros\nreq-1,gpt-image-2.6-web,30000\n", true},
		{"request_id,model,usd_micros\nreq-1,gpt-image-2.6-web,0\n", true},
		{"request_id,model,usd_micros\n,gpt-image-2.6-web,30000\n", false},
		{"request_id,model,usd_micros\nreq-1,gpt-image-2.6-web,-30000\n", false},
		{"request_id,model,usd\nreq-1,gpt-image-2.6-web,0.03\n", false},
	} {
		count := 0
		err := importCharges(context.Background(), strings.NewReader(tc.input), func(_ context.Context, id, name string, micros int64) error {
			count++
			if id != "req-1" || name != "gpt-image-2.6-web" || (micros != 30000 && micros != 0) {
				t.Fatal("charge mutated")
			}
			return nil
		})
		if (err == nil) != tc.valid || (count == 1) != tc.valid {
			t.Fatalf("valid=%t count=%d error=%v", tc.valid, count, err)
		}
	}
}
