package agent

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
)

// Only an administrator-configured search gateway receives the keywords.
// Neither the model nor a source can select an endpoint or trigger a page fetch.
type sourceWebSearch struct {
	endpoint string
	client   *http.Client
}

func NewRunSourceService() *RunSourceService {
	return &RunSourceService{Web: newSourceWebSearch(os.Getenv("AGENT_SEARXNG_URL"))}
}

func newSourceWebSearch(endpoint string) *sourceWebSearch {
	endpoint = strings.TrimSpace(endpoint)
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.Path != "/search" {
		return nil
	}
	return &sourceWebSearch{endpoint: endpoint, client: &http.Client{
		Timeout:       4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type sourceWebHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
}

func validSourceURL(raw string) bool {
	if len(raw) > 512 || strings.IndexFunc(raw, unicode.IsSpace) >= 0 || strings.Contains(raw, "\\") {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" || parsed.Fragment != "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if !strings.Contains(host, ".") || strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" ||
		net.ParseIP(host) != nil || strings.Trim(host, "0123456789.") == "" || strings.HasSuffix(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".localhost") {
		return false
	}
	params, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return false
	}
	for key := range params {
		key = strings.ToLower(key)
		for _, sensitive := range []string{"key", "token", "secret", "auth", "sign", "password", "session", "credential", "cookie"} {
			if strings.Contains(key, sensitive) {
				return false
			}
		}
	}
	return true
}

func sourceText(v string, limit int) string {
	v = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, v)
	runes := []rune(strings.Join(strings.Fields(v), " "))
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return string(runes)
}

func (s *sourceWebSearch) search(ctx context.Context, query string) ([]sourceWebHit, string) {
	if s == nil || s.client == nil || query == "" {
		return nil, "unavailable"
	}
	values := url.Values{"q": {query}, "format": {"json"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, "unavailable"
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return nil, "unavailable"
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, "unavailable"
	}
	const maxBytes = 512 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	var data struct {
		Results      []sourceWebHit    `json:"results"`
		Unresponsive []json.RawMessage `json:"unresponsive_engines"`
	}
	if err != nil || len(raw) > maxBytes || json.Unmarshal(raw, &data) != nil || data.Results == nil {
		return nil, "unavailable"
	}
	if len(data.Results) == 0 && len(data.Unresponsive) > 0 {
		return nil, "unavailable"
	}
	var out []sourceWebHit
	seen := map[string]bool{}
	for _, hit := range data.Results {
		if seen[hit.URL] || !validSourceURL(hit.URL) {
			continue
		}
		hit.Title = sourceText(hit.Title, 80)
		hit.Content = sourceText(hit.Content, 180)
		if hit.Title == "" || hit.Content == "" {
			continue
		}
		seen[hit.URL] = true
		out = append(out, hit)
		if len(out) >= 3 {
			break
		}
	}
	if len(out) == 0 {
		return nil, "empty"
	}
	return out, "ok"
}
