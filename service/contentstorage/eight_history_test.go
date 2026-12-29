package contentstorage

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// A valid HEAD for a streamable file is not permission to buffer it in memory.
func TestEightOversizeStreamNeverStartsBufferedGet(t *testing.T) {
	for _, hash := range []string{"", strings.Repeat("a", 64)} {
		calls := 0
		s := newTestStore(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != http.MethodHead {
				t.Fatalf("unexpected data transfer: %s", r.Method)
			}
			h := make(http.Header)
			h.Set("Content-Length", stringInt(MaxObjectSize+1))
			h.Set("Content-Type", "image/png")
			h.Set(sha256MetadataHeader, hash)
			return responseWithHeaders(r, http.StatusOK, nil, h), nil
		}), nil)
		want := ErrInvalidInput
		if hash == "" {
			want = ErrIntegrity
		}
		b, mime, err := s.Get(t.Context(), "tenant", testAssetID, MaxObjectSize)
		if !errors.Is(err, want) || len(b) != 0 || mime != "" || calls != 1 {
			t.Fatalf("buffered read: err=%v len=%d mime=%q requests=%d", err, len(b), mime, calls)
		}
	}
}
