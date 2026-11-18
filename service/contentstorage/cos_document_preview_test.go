package contentstorage

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRenderDocumentPageUsesAuthenticatedPrivateObject(t *testing.T) {
	jpegData := previewJPEG(t)
	var requested bool
	auth := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requested = true
		if req.Header.Get("Authorization") == "" {
			t.Fatal("document preview request is unsigned")
		}
		if strings.Contains(req.URL.Path, "tenant-a") || !strings.HasSuffix(req.URL.Path, "/"+testAssetID) {
			t.Fatalf("document preview path = %q", req.URL.Path)
		}
		want := map[string]string{
			"ci-process": "doc-preview",
			"srcType":    "pdf",
			"page":       "2",
			"dstType":    "jpg",
		}
		for key, value := range want {
			if got := req.URL.Query().Get(key); got != value {
				t.Errorf("query %s = %q, want %q", key, got, value)
			}
		}
		headers := make(http.Header)
		headers.Set("Content-Type", "image/jpeg")
		headers.Set("Content-Length", stringInt(int64(len(jpegData))))
		headers.Set("X-Total-Page", "3")
		return responseWithHeaders(req, http.StatusOK, jpegData, headers), nil
	})
	store := newTestStore(t, auth, nil)
	got, total, err := store.RenderDocumentPage(context.Background(), "tenant-a", testAssetID, "pdf", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !requested || total != 3 || !bytes.Equal(got, jpegData) {
		t.Fatalf("requested=%v total=%d bytes=%d", requested, total, len(got))
	}
}

func TestRenderDocumentPageRejectsInvalidInputBeforeRequest(t *testing.T) {
	calls := 0
	store := newTestStore(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return response(req, http.StatusOK, previewJPEG(t), "image/jpeg"), nil
	}), nil)
	for _, input := range []struct {
		tenant, assetID, sourceType string
		page                        int
	}{
		{"", testAssetID, "pdf", 1},
		{"tenant", "short", "pdf", 1},
		{"tenant", testAssetID, "doc", 1},
		{"tenant", testAssetID, "PDF", 1},
		{"tenant", testAssetID, "pptx", 0},
		{"tenant", testAssetID, "docx", 5001},
	} {
		if _, _, err := store.RenderDocumentPage(context.Background(), input.tenant, input.assetID, input.sourceType, input.page); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("RenderDocumentPage(%+v) error = %v, want ErrInvalidInput", input, err)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid inputs made %d requests", calls)
	}
}

func TestRenderDocumentPageRejectsInvalidOrOversizedImages(t *testing.T) {
	jpegData := previewJPEG(t)
	oversized := append(make([]byte, maxDocumentPreviewPageBytes), 0xff)
	copy(oversized, jpegData)
	for _, tc := range []struct {
		name        string
		data        []byte
		contentType string
		total       string
	}{
		{"wrong content type", jpegData, "image/png", "1"},
		{"invalid jpeg", []byte("not a jpeg"), "image/jpeg", "1"},
		{"oversized", oversized, "image/jpeg", "1"},
		{"missing total", jpegData, "image/jpeg", ""},
		{"invalid total", jpegData, "image/jpeg", "5001"},
		{"page exceeds total", jpegData, "image/jpeg", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				headers := make(http.Header)
				headers.Set("Content-Type", tc.contentType)
				headers.Set("Content-Length", stringInt(int64(len(tc.data))))
				headers.Set("X-Total-Page", tc.total)
				return responseWithHeaders(req, http.StatusOK, tc.data, headers), nil
			}), nil)
			page := 1
			if tc.name == "page exceeds total" {
				page = 2
			}
			if _, _, err := store.RenderDocumentPage(context.Background(), "tenant", testAssetID, "pdf", page); !errors.Is(err, ErrIntegrity) {
				t.Fatalf("error = %v, want ErrIntegrity", err)
			}
		})
	}
}

func TestRenderDocumentPageSanitizesUpstreamFailureAndHonorsCancellation(t *testing.T) {
	secret := "do-not-leak-preview-secret"
	store := newTestStore(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New(secret)
	}), nil)
	if _, _, err := store.RenderDocumentPage(context.Background(), "tenant", testAssetID, "pdf", 1); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), secret) {
		t.Fatalf("upstream error = %q", err)
	}
	store = newTestStore(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return response(req, http.StatusInternalServerError, []byte(secret), "text/plain"), nil
	}), nil)
	if _, _, err := store.RenderDocumentPage(context.Background(), "tenant", testAssetID, "pdf", 1); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), secret) {
		t.Fatalf("non-200 error = %q", err)
	}

	store = newTestStore(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, _, err := store.RenderDocumentPage(ctx, "tenant", testAssetID, "pdf", 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancellation error = %v", err)
	}
}

func TestRenderDocumentPageBoundsStalledResponseBody(t *testing.T) {
	store := newTestStore(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		headers := make(http.Header)
		headers.Set("Content-Type", "image/jpeg")
		headers.Set("X-Total-Page", "1")
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     http.StatusText(http.StatusOK),
			Header:     headers,
			Body:       &contextBlockingBody{ctx: req.Context()},
			Request:    req,
		}, nil
	}), nil)
	store.idleTimeout = 10 * time.Millisecond
	started := time.Now()
	if _, _, err := store.RenderDocumentPage(context.Background(), "tenant", testAssetID, "pdf", 1); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("stalled body error = %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("stalled body took %v", elapsed)
	}
}

func TestRenderDocumentPageRejectsRedirect(t *testing.T) {
	store := newTestStore(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp := response(req, http.StatusFound, nil, "")
		resp.Header.Set("Location", "https://attacker.example/steal")
		return resp, nil
	}), nil)
	if _, _, err := store.RenderDocumentPage(context.Background(), "tenant", testAssetID, "pdf", 1); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("redirect error = %v, want ErrUnavailable", err)
	}
}

func previewJPEG(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

type contextBlockingBody struct {
	ctx context.Context
}

func (b *contextBlockingBody) Read([]byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *contextBlockingBody) Close() error { return nil }
