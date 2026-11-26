package agent

import (
	"context"
	"errors"
	"hash/crc64"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
	"service/config"
)

const agentCOSRelativeTestKey = "agent/attachments/41/att_0123456789abcdef0123456789abcdef.pdf"

type agentCOSRoundTripper func(*http.Request) (*http.Response, error)

func (f agentCOSRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func newAgentCOSFixture(t *testing.T, prefix string, roundTrip agentCOSRoundTripper) (*COSAttachmentStorage, *config.Config) {
	t.Helper()
	cfg := &config.Config{COS: config.COSConfig{
		Bucket:    "agent-test-only-1250000000",
		Region:    "ap-shanghai",
		SecretID:  "test-secret-id",
		SecretKey: "test-secret-key",
		Domain:    "https://public-cdn.example.invalid",
		Prefix:    prefix,
	}}
	bucket, err := url.Parse("https://" + cfg.COS.Bucket + ".cos." + cfg.COS.Region + ".myqcloud.com")
	if err != nil {
		t.Fatal(err)
	}
	// This concrete transport also exposes test credentials to SDK URL signing.
	// Every HTTP operation terminates in the in-memory RoundTripper.
	transport := &cos.AuthorizationTransport{
		SecretID:     cfg.COS.SecretID,
		SecretKey:    cfg.COS.SecretKey,
		SessionToken: "test-session-token",
		Transport:    roundTrip,
	}
	client := cos.NewClient(&cos.BaseURL{BucketURL: bucket}, &http.Client{Transport: transport})
	storage := NewCOSAttachmentStorage(client, cfg)
	if !storage.Ready() {
		t.Fatal("test COS configuration is not ready")
	}
	return storage, cfg
}

func agentCOSResponse(request *http.Request, status int, body io.ReadCloser) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: body, ContentLength: -1, Request: request}
}

func TestAgentCOSUploadUsesPrivateACLAndSafeDownloadHeaders(t *testing.T) {
	for _, test := range []struct{ extension, contentType, disposition string }{
		{"pdf", "application/pdf", "attachment"},
		{"md", "text/plain; charset=utf-8", "attachment"},
		{"png", "image/png", "inline"},
	} {
		t.Run(test.extension, func(t *testing.T) {
			calls := 0
			payload := []byte("validated attachment bytes")
			storage, cfg := newAgentCOSFixture(t, "ai_assets/", func(request *http.Request) (*http.Response, error) {
				calls++
				if request.Method != http.MethodPut || request.URL.Scheme != "https" || strings.Contains(request.URL.Host, "example.invalid") {
					t.Fatalf("unsafe COS upload destination: %s %s", request.Method, request.URL)
				}
				if !strings.HasPrefix(request.URL.Path, "/ai_assets/agent/attachments/41/") {
					t.Fatalf("configured prefix missing or applied twice: %s", request.URL.Path)
				}
				if request.Header.Get("x-cos-acl") != "private" || request.Header.Get("Cache-Control") != "private, no-store" || request.Header.Get("Content-Type") != test.contentType {
					t.Fatalf("unsafe object headers: %v", request.Header)
				}
				disposition, params, err := mime.ParseMediaType(request.Header.Get("Content-Disposition"))
				if err != nil || disposition != test.disposition || params["filename"] != path.Base(request.URL.Path) {
					t.Fatalf("unsafe content disposition: %q err=%v", request.Header.Get("Content-Disposition"), err)
				}
				data, err := io.ReadAll(request.Body)
				if err != nil || string(data) != string(payload) || request.ContentLength != int64(len(payload)) {
					t.Fatalf("upload bytes changed: data=%q length=%d err=%v", data, request.ContentLength, err)
				}
				if _, ok := request.Context().Deadline(); !ok {
					t.Error("COS upload has no request deadline")
				}
				if request.Header.Get("Authorization") == "" {
					t.Error("SDK request is unsigned")
				}
				response := agentCOSResponse(request, http.StatusOK, io.NopCloser(strings.NewReader("")))
				response.Header.Set("x-cos-hash-crc64ecma", strconv.FormatUint(crc64.Checksum(data, crc64.MakeTable(crc64.ECMA)), 10))
				return response, nil
			})
			key, err := storage.ObjectKey(strings.TrimSuffix(agentCOSRelativeTestKey, ".pdf") + "." + test.extension)
			if err != nil {
				t.Fatal(err)
			}
			if err := storage.Put(context.Background(), key, test.contentType, payload); err != nil || calls != 1 {
				t.Fatalf("Put error=%v calls=%d prefix=%q", err, calls, cfg.COS.Prefix)
			}
		})
	}
}

func TestAgentCOSPreviewUsesBucketSignatureWithFiveMinuteLifetime(t *testing.T) {
	calls := 0
	storage, cfg := newAgentCOSFixture(t, "ai_assets/", func(request *http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("preview signing must not make HTTP requests")
	})
	key, err := storage.ObjectKey(agentCOSRelativeTestKey)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := storage.PreviewURL(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Scheme != "https" || preview.Host != cfg.COS.Bucket+".cos."+cfg.COS.Region+".myqcloud.com" || preview.Path != "/"+key || strings.Contains(raw, cfg.COS.Domain) {
		t.Fatalf("preview escaped private bucket object: %s", preview)
	}
	query := preview.Query()
	if query.Get("q-signature") == "" || query.Get("q-ak") != "test-secret-id" || query.Get("x-cos-security-token") != "test-session-token" || !strings.Contains(query.Get("q-header-list"), "host") {
		t.Fatalf("preview missing SDK credential/signature properties: %v", query)
	}
	if strings.Contains(raw, "test-secret-key") {
		t.Fatal("signing key exposed in preview URL")
	}
	period := strings.Split(query.Get("q-sign-time"), ";")
	if len(period) != 2 {
		t.Fatalf("invalid signature time window: %q", query.Get("q-sign-time"))
	}
	start, err := strconv.ParseInt(period[0], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	end, err := strconv.ParseInt(period[1], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if end-start != int64((5*time.Minute)/time.Second) || end < time.Now().Unix() || calls != 0 {
		t.Fatalf("preview lifetime or HTTP behavior wrong: start=%d end=%d calls=%d", start, end, calls)
	}
}

type agentCOSObservedBody struct {
	reader    io.Reader
	closed    bool
	bytesRead int
}

func (r *agentCOSObservedBody) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytesRead += n
	return n, err
}

func (r *agentCOSObservedBody) Close() error { r.closed = true; return nil }

type agentCOSFailingReader struct{ err error }

func (r agentCOSFailingReader) Read([]byte) (int, error) { return 0, r.err }

func TestAgentCOSReadBoundsResponseAndClosesBody(t *testing.T) {
	for _, test := range []struct {
		name    string
		reader  io.Reader
		want    string
		wantErr bool
	}{
		{"within limit", strings.NewReader("file"), "file", false},
		{"oversized", strings.NewReader(strings.Repeat("x", 2048)), "", true},
		{"truncated transport", io.MultiReader(strings.NewReader("fi"), agentCOSFailingReader{io.ErrUnexpectedEOF}), "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := &agentCOSObservedBody{reader: test.reader}
			storage, _ := newAgentCOSFixture(t, "", func(request *http.Request) (*http.Response, error) {
				if request.Method != http.MethodGet || request.URL.Path != "/"+agentCOSRelativeTestKey {
					t.Fatalf("unexpected read: %s %s", request.Method, request.URL.Path)
				}
				return agentCOSResponse(request, http.StatusOK, body), nil
			})
			data, err := storage.Get(context.Background(), agentCOSRelativeTestKey, 4)
			if test.wantErr {
				if !errors.Is(err, ErrUnavailable) || len(data) != 0 {
					t.Fatalf("invalid object body returned: data=%q err=%v", data, err)
				}
			} else if err != nil || string(data) != test.want {
				t.Fatalf("valid object body changed: data=%q err=%v", data, err)
			}
			if !body.closed || body.bytesRead > 5 {
				t.Fatalf("response was not closed/bounded: closed=%v bytes=%d", body.closed, body.bytesRead)
			}
		})
	}
}

func TestAgentCOSDeleteAcceptsAlreadyMissingButNotProviderFailures(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusNotFound, http.StatusForbidden} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			calls := 0
			storage, _ := newAgentCOSFixture(t, "", func(request *http.Request) (*http.Response, error) {
				calls++
				if request.Method != http.MethodDelete || request.URL.Path != "/"+agentCOSRelativeTestKey {
					t.Fatalf("wrong deletion target: %s %s", request.Method, request.URL.Path)
				}
				return agentCOSResponse(request, status, io.NopCloser(strings.NewReader("<Error><Code>PrivateProviderCode</Code><Message>private-provider-detail</Message></Error>"))), nil
			})
			err := storage.Delete(context.Background(), agentCOSRelativeTestKey)
			if status == http.StatusForbidden {
				if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "private-provider-detail") {
					t.Fatalf("provider denial was ignored or disclosed: %v", err)
				}
			} else if err != nil {
				t.Fatalf("idempotent deletion failed: %v", err)
			}
			if calls != 1 {
				t.Fatalf("unexpected delete calls=%d", calls)
			}
		})
	}
}

func TestAgentCOSRejectsUnsafeKeysAndReadLimitsBeforeNetwork(t *testing.T) {
	calls := 0
	storage, _ := newAgentCOSFixture(t, "safe/", func(request *http.Request) (*http.Response, error) {
		calls++
		return agentCOSResponse(request, http.StatusOK, io.NopCloser(strings.NewReader(""))), nil
	})
	for _, key := range []string{
		"",
		"../" + agentCOSRelativeTestKey,
		"/" + agentCOSRelativeTestKey,
		"https://private.example.invalid/" + agentCOSRelativeTestKey,
		strings.Replace(agentCOSRelativeTestKey, "/41/", "/0/", 1),
		strings.Replace(agentCOSRelativeTestKey, ".pdf", ".html", 1),
		agentCOSRelativeTestKey + "?download=1",
	} {
		t.Run(key, func(t *testing.T) {
			if err := storage.Put(context.Background(), key, "application/pdf", []byte("file")); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unsafe Put key accepted: %v", err)
			}
			if _, err := storage.Get(context.Background(), key, 4); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unsafe Get key accepted: %v", err)
			}
			if err := storage.Delete(context.Background(), key); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unsafe Delete key accepted: %v", err)
			}
			if _, err := storage.PreviewURL(context.Background(), key); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unsafe preview key accepted: %v", err)
			}
		})
	}
	for _, limit := range []int64{-1, 0, (20 << 20) + 1} {
		if _, err := storage.Get(context.Background(), agentCOSRelativeTestKey, limit); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("unsafe read limit=%d accepted: %v", limit, err)
		}
	}
	if err := storage.Put(context.Background(), agentCOSRelativeTestKey, "application/pdf", nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("empty upload accepted: %v", err)
	}
	if calls != 0 {
		t.Fatalf("invalid key/limit reached COS: calls=%d", calls)
	}
}

func TestAgentCOSHoldsPersistedKeyAcrossConfiguredPrefixChanges(t *testing.T) {
	calls := 0
	wantPath := "/old_assets/" + agentCOSRelativeTestKey
	storage, cfg := newAgentCOSFixture(t, "old_assets/", func(request *http.Request) (*http.Response, error) {
		calls++
		if request.URL.Path != wantPath {
			t.Fatalf("persisted key was rewritten after prefix change: %s", request.URL.Path)
		}
		body := ""
		if request.Method == http.MethodGet {
			body = "file"
		}
		return agentCOSResponse(request, http.StatusOK, io.NopCloser(strings.NewReader(body))), nil
	})
	persisted, err := storage.ObjectKey(agentCOSRelativeTestKey)
	if err != nil || persisted != strings.TrimPrefix(wantPath, "/") {
		t.Fatalf("initial prefix resolution=%q err=%v", persisted, err)
	}
	if _, err := storage.ObjectKey(persisted); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("already-prefixed key was accepted as relative: %v", err)
	}
	cfg.COS.Prefix = "new_assets/"
	updated := NewCOSAttachmentStorage(storage.client, cfg)
	newKey, err := updated.ObjectKey(agentCOSRelativeTestKey)
	if err != nil || newKey != "new_assets/"+agentCOSRelativeTestKey {
		t.Fatalf("new prefix resolution=%q err=%v", newKey, err)
	}
	if _, err := updated.Get(context.Background(), persisted, 4); err != nil {
		t.Fatal(err)
	}
	if err := updated.Delete(context.Background(), persisted); err != nil {
		t.Fatal(err)
	}
	preview, err := updated.PreviewURL(context.Background(), persisted)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(preview)
	if err != nil || u.Path != wantPath || calls != 2 {
		t.Fatalf("historical prefix preview=%q calls=%d err=%v", preview, calls, err)
	}
}

func TestAgentCOSReadinessRejectsWrongDestinationOrUnsafePrefix(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*COSAttachmentStorage, *config.Config)
	}{
		{"http endpoint", func(s *COSAttachmentStorage, _ *config.Config) { s.client.BaseURL.BucketURL.Scheme = "http" }},
		{"foreign endpoint", func(s *COSAttachmentStorage, _ *config.Config) {
			s.client.BaseURL.BucketURL.Host = "foreign.example.invalid"
		}},
		{"missing credentials", func(_ *COSAttachmentStorage, c *config.Config) { c.COS.SecretKey = "" }},
		{"parent path", func(_ *COSAttachmentStorage, c *config.Config) { c.COS.Prefix = "../private" }},
		{"duplicate path separators", func(_ *COSAttachmentStorage, c *config.Config) { c.COS.Prefix = "assets//private" }},
		{"oversized prefix", func(_ *COSAttachmentStorage, c *config.Config) { c.COS.Prefix = strings.Repeat("a", 401) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			storage, cfg := newAgentCOSFixture(t, "", func(*http.Request) (*http.Response, error) {
				t.Fatal("unready storage attempted a network request")
				return nil, nil
			})
			test.change(storage, cfg)
			if NewCOSAttachmentStorage(storage.client, cfg).Ready() {
				t.Fatal("unsafe COS configuration is ready")
			}
		})
	}
	if NewCOSAttachmentStorage(nil, nil).Ready() {
		t.Fatal("missing COS configuration is ready")
	}
}
