package function

import (
	"context"
	"errors"
	"testing"
)

func TestCertificationSessionCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Code2SessionContext(ctx, "fixture-app", "fixture-secret", "fixture-code"); !errors.Is(err, context.Canceled) || err.Error() != context.Canceled.Error() {
		t.Error("cancelled code exchange must not expose a request URL")
	}
}
