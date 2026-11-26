package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"service/model"
	"service/tracking"
)

var ErrModelUnavailable = errors.New("agent model unavailable")
var ErrModelInvalid = errors.New("invalid agent model configuration")
var ErrModelCapability = errors.New("agent model does not support this input")

var providerCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
var secretReferencePattern = regexp.MustCompile(`^env:AGENT_PROVIDER_KEY_[A-Z0-9_]{1,64}$`)

type ProviderInput struct {
	ID           int64             `json:"id"`
	ProviderCode string            `json:"provider_code"`
	DisplayName  string            `json:"display_name"`
	Endpoint     string            `json:"endpoint"`
	SecretRef    string            `json:"secret_ref"`
	Enabled      bool              `json:"enabled"`
	Headers      map[string]string `json:"headers"`
}

// ProviderView contains deployment reference metadata, never the credential.
type ProviderView struct {
	ProviderInput
	SecretConfigured bool `json:"secret_configured"`
}

func boundedCleanText(value string, maxRunes int) bool {
	return value != "" && strings.TrimSpace(value) == value && utf8.ValidString(value) && utf8.RuneCountInString(value) <= maxRunes && strings.IndexFunc(value, unicode.IsControl) < 0
}

func normalizeResponsesEndpoint(raw string) (string, error) {
	if len(raw) > 512 || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\\\r\n") {
		return "", ErrModelInvalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Port() != "" && u.Port() != "443") {
		return "", ErrModelInvalid
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") || strings.HasSuffix(host, ".") || strings.ContainsAny(host, "%:_") {
		return "", ErrModelInvalid
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", ErrModelInvalid
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", ErrModelInvalid
			}
		}
	}
	// Configurations may contain the complete endpoint or an explicit API base.
	path := strings.TrimSuffix(u.Path, "/")
	if strings.HasSuffix(path, "/responses") {
		path = strings.TrimSuffix(path, "/responses")
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return "", ErrModelInvalid
		}
	}
	if strings.Contains(path, "//") || strings.ContainsAny(path, " %?#") {
		return "", ErrModelInvalid
	}
	u.Host = host
	u.Path = path + "/"
	return u.String(), nil
}

func providerHeaders(raw string) (http.Header, error) {
	headers := make(http.Header)
	if raw == "" {
		return headers, nil
	}
	var values map[string]string
	if len(raw) > 2048 || json.Unmarshal([]byte(raw), &values) != nil || len(values) > 2 {
		return nil, ErrModelInvalid
	}
	for key, value := range values {
		canonical := http.CanonicalHeaderKey(key)
		if (canonical != "Openai-Organization" && canonical != "Openai-Project") || !boundedCleanText(value, 200) || headers.Get(canonical) != "" {
			return nil, ErrModelInvalid
		}
		headers.Set(canonical, value)
	}
	return headers, nil
}

func providerRecord(input ProviderInput) (*model.AIAPIConfig, error) {
	if input.ID < 0 || !providerCodePattern.MatchString(input.ProviderCode) || !boundedCleanText(input.DisplayName, 64) || !secretReferencePattern.MatchString(input.SecretRef) {
		return nil, ErrModelInvalid
	}
	base, err := normalizeResponsesEndpoint(input.Endpoint)
	if err != nil {
		return nil, err
	}
	headers, err := json.Marshal(input.Headers)
	if err != nil {
		return nil, ErrModelInvalid
	}
	if _, err = providerHeaders(string(headers)); err != nil {
		return nil, err
	}
	return &model.AIAPIConfig{ID: input.ID, TaskType: "ai_agent", ProviderCode: input.ProviderCode, ProviderName: input.DisplayName, ProtocolType: "openai_responses", IsActive: input.Enabled, APIEndpoint: base + "responses", Method: "POST", APIKey: input.SecretRef, APIKeyLocation: "header_bearer", APIKeyName: "Authorization", Headers: string(headers)}, nil
}

func validProviderRecord(cfg *model.AIAPIConfig) (string, http.Header, error) {
	if cfg == nil || cfg.ID <= 0 || cfg.TaskType != "ai_agent" || cfg.ProtocolType != "openai_responses" || !cfg.IsActive || cfg.Method != "POST" || !providerCodePattern.MatchString(cfg.ProviderCode) || !secretReferencePattern.MatchString(cfg.APIKey) || cfg.APIKeyLocation != "header_bearer" || cfg.APIKeyName != "Authorization" || cfg.BodyTemplate != "" {
		return "", nil, ErrModelUnavailable
	}
	base, err := normalizeResponsesEndpoint(cfg.APIEndpoint)
	if err != nil {
		return "", nil, ErrModelUnavailable
	}
	headers, err := providerHeaders(cfg.Headers)
	if err != nil {
		return "", nil, ErrModelUnavailable
	}
	return base, headers, nil
}

// Check the actual resolved socket address. Checking DNS in advance alone would
// allow rebinding; proxies and redirects could also bypass that check.
func agentPublicSocket(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrModelUnavailable
	}
	ip, err := netip.ParseAddr(host)
	ip = ip.Unmap()
	if err != nil || !ip.IsGlobalUnicast() || !tracking.IsPublicImportAddress(ip) || netip.MustParsePrefix("0.0.0.0/8").Contains(ip) || ip.Is6() && (!netip.MustParsePrefix("2000::/3").Contains(ip) || netip.MustParsePrefix("2001::/32").Contains(ip) || netip.MustParsePrefix("2002::/16").Contains(ip)) {
		return ErrModelUnavailable
	}
	return nil
}

func newAgentProviderHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: agentPublicSocket}
	transport := &http.Transport{Proxy: nil, DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 8, MaxIdleConnsPerHost: 2, MaxConnsPerHost: 4, DisableCompression: true}
	return &http.Client{Transport: transport, Timeout: 5 * time.Minute, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

func credentialFromReference(ref string, lookup func(string) (string, bool)) (string, error) {
	if lookup == nil || !secretReferencePattern.MatchString(ref) {
		return "", ErrModelUnavailable
	}
	key, exists := lookup(strings.TrimPrefix(ref, "env:"))
	if !exists || len(key) < 8 || len(key) > 4096 || !boundedCleanText(key, 4096) || strings.ContainsAny(key, " \t") {
		return "", ErrModelUnavailable
	}
	return key, nil
}

// Satisfies context-aware repository interfaces without coupling the transport
// to any global OpenAI client or default process API credential.
type ProviderRepository interface {
	Get(context.Context, *int64, string) (*model.AIAPIConfig, error)
	List(context.Context) ([]model.AIAPIConfig, error)
	Save(context.Context, *model.AIAPIConfig) error
}
