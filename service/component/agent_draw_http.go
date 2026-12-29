package component

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"service/tracking"
)

const agentDrawResponseLimit = 90 << 20

func agentDrawPublicSocket(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return &agentDrawError{code: "network_address_invalid"}
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !agentDrawPublicIP(ip) {
		return &agentDrawError{code: "network_address_invalid"}
	}
	return nil
}

func agentDrawPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.IsGlobalUnicast() && tracking.IsPublicImportAddress(ip) &&
		!netip.MustParsePrefix("0.0.0.0/8").Contains(ip) &&
		(!ip.Is6() || netip.MustParsePrefix("2000::/3").Contains(ip) && !netip.MustParsePrefix("2001::/32").Contains(ip) && !netip.MustParsePrefix("2002::/16").Contains(ip))
}

func agentDrawURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Hostname() == "" || (u.Port() != "" && u.Port() != "443") || strings.ContainsAny(raw, "\r\n\\") {
		return nil, &agentDrawError{code: "network_address_invalid"}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || !strings.Contains(host, ".") {
		return nil, &agentDrawError{code: "network_address_invalid"}
	}
	if ip, err := netip.ParseAddr(host); err == nil && !agentDrawPublicIP(ip) {
		return nil, &agentDrawError{code: "network_address_invalid"}
	}
	return u, nil
}

func (p *RequestPool) agentHTTPClient() *http.Client {
	if p.AgentHTTPClient != nil {
		// Keep injected transports subject to the same no-redirect rule.
		client := *p.AgentHTTPClient
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return &client
	}
	p.agentClientOnce.Do(func() {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: agentDrawPublicSocket}
		// Synchronous generation may send no headers until the image is ready.
		// agentDo applies a separate deadline to each generation, poll and download.
		transport := &http.Transport{Proxy: nil, DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout: 30 * time.Second, MaxIdleConns: 8, MaxIdleConnsPerHost: 2, MaxConnsPerHost: 4, DisableCompression: true}
		p.agentClient = &http.Client{Transport: transport, Timeout: aiTaskContextTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	})
	return p.agentClient
}

func agentDrawRead(body io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, &agentDrawError{code: "provider_response_invalid", uncertain: true}
	}
	return data, nil
}

// This transport never logs URLs or bodies. Socket validation, no proxy and no
// redirects apply to both the provider and provider-returned result URLs.
func (p *RequestPool) agentDo(ctx context.Context, request *HTTPRequest, limit int64) (int, []byte, error) {
	if request == nil {
		return 0, nil, &agentDrawError{code: "provider_config_invalid"}
	}
	if _, err := agentDrawURL(request.URL); err != nil {
		return 0, nil, err
	}
	var body []byte
	if request.Body != nil {
		var err error
		switch value := request.Body.(type) {
		case []byte:
			body = value
		case string:
			body = []byte(value)
		default:
			body, err = json.Marshal(value)
		}
		if err != nil || len(body) > 64<<20 {
			return 0, nil, &agentDrawError{code: "provider_input_invalid"}
		}
	}
	timeout := request.Timeout
	if timeout <= 0 {
		timeout = defaultAIRequestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, imageNetworkTimeout(ctx, min(timeout, aiTaskContextTimeout)))
	defer cancel()
	method := request.Method
	if method == "" {
		method = http.MethodPost
	}
	r, err := http.NewRequestWithContext(ctx, method, request.URL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, &agentDrawError{code: "provider_config_invalid"}
	}
	r.Header.Set("Content-Type", "application/json")
	for key, value := range request.Headers {
		if strings.EqualFold(key, "Host") || strings.EqualFold(key, "Content-Length") || strings.ContainsAny(key+value, "\r\n") {
			return 0, nil, &agentDrawError{code: "provider_config_invalid"}
		}
		r.Header.Set(key, value)
	}
	if request.ContentType != "" {
		r.Header.Set("Content-Type", request.ContentType)
	}
	client := p.agentHTTPClient()
	if method == http.MethodPost {
		// Do not let a redirect or a custom transport replay private images.
		r.GetBody = nil
		if err := markImageDispatched(ctx); err != nil {
			return 0, nil, err
		}
	}
	response, err := client.Do(r)
	if err != nil {
		return 0, nil, &agentDrawError{code: "provider_outcome_unknown", uncertain: true}
	}
	defer response.Body.Close()
	if method == http.MethodPost {
		recordImageResponse(ctx, response)
	}
	data, err := agentDrawRead(response.Body, limit)
	if method == http.MethodPost && err == nil && response.StatusCode >= 400 && response.StatusCode < 500 {
		if _, ok := imageRefusalFields(response.StatusCode, data); !ok {
			return response.StatusCode, nil, &agentDrawError{code: "provider_outcome_unknown", uncertain: true}
		}
		if receipt := currentImageReceipt(ctx); receipt != nil {
			receipt.rejected = knownAgentDrawRefusal(response.StatusCode)
		}
	}
	return response.StatusCode, data, err
}

func agentDrawHTTPFailure(status int, err error) error {
	if err != nil {
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	return &agentDrawError{code: "provider_rejected", uncertain: !knownAgentDrawRefusal(status)}
}

func knownAgentDrawRefusal(status int) bool {
	return status == 400 || status == 401 || status == 403 || status == 404 || status == 405 || status == 413 || status == 415 || status == 422 || status == 429
}

func (p *RequestPool) agentFetchImage(ctx context.Context, rawURL string) ([]byte, error) {
	status, data, err := p.agentDo(ctx, &HTTPRequest{URL: rawURL, Method: http.MethodGet, Timeout: 45 * time.Second}, AgentDrawMaxImageBytes)
	if err != nil || status != http.StatusOK {
		return nil, &agentDrawError{code: "result_download_failed", uncertain: true}
	}
	return data, nil
}
