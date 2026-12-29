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

func TestMaterialHistoryArchiveKeepsReservedObject(t *testing.T) {
	data := []byte("%PDF-synthetic")
	for _, archive := range []bool{false, true} {
		puts, deletes := 0, 0
		auth := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.Method {
			case http.MethodHead:
				if puts == 0 {
					return response(r, http.StatusNotFound, nil, ""), nil
				}
				return metadataResponse(r, data, "application/pdf", fmt.Sprintf("%x", sha256.Sum256(data))), nil
			case http.MethodPut:
				puts++
				return successfulPutResponse(r, data), nil
			case http.MethodDelete:
				deletes++
				return response(r, http.StatusNoContent, nil, ""), nil
			default:
				t.Fatal("unexpected request", r.Method)
				return nil, ErrUnavailable
			}
		})
		anon := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			// A failed final proof can't distinguish a transient transport
			// failure from a true configuration issue. It is not a delete grant.
			return response(r, http.StatusServiceUnavailable, nil, ""), nil
		})
		store := newTestStore(t, auth, anon)
		put := store.Put
		if archive {
			put = store.PutPrivateArchive
		}
		e := put(context.Background(), "synthetic", testAssetID, data, "application/pdf")
		if !errors.Is(e, ErrUnavailable) || puts != 1 || (archive && deletes != 0) || (!archive && deletes != 1) {
			t.Fatal("unexpected cleanup policy", archive, e, puts, deletes)
		}
	}
}
