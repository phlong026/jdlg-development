package contentstorage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestMaterialHistoryPrivateReadRechecksACL(t *testing.T) {
	data := []byte("%PDF-synthetic")
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	for _, publicProbe := range []int{0, 1, 4} {
		calls := 0
		get := 0
		auth := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodHead {
				return metadataResponse(r, data, "application/pdf", hash), nil
			}
			if r.Method != http.MethodGet || r.Header.Get("Authorization") == "" {
				t.Fatal("wrong request", r.Method)
			}
			get++
			return response(r, http.StatusOK, data, "application/pdf"), nil
		})
		anon := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatal("anonymous probe authenticated")
			}
			status := http.StatusForbidden
			if calls == publicProbe {
				status = http.StatusOK
			}
			return response(r, status, nil, ""), nil
		})
		got, mime, err := newTestStore(t, auth, anon).GetPrivate(context.Background(), "synthetic", testAssetID, 1024)
		if publicProbe == 0 {
			if err != nil || mime != "application/pdf" || !bytes.Equal(got, data) || calls != 4 || get != 1 {
				t.Fatal("private object missing", err, calls, get)
			}
		} else if !errors.Is(err, ErrPublicObject) || len(got) > 0 || (publicProbe == 1 && get != 0) {
			t.Fatal("public policy drift did not fail closed", err, calls, get)
		}
	}
}
