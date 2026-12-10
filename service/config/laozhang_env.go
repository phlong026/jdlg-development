package config

import (
	"net/url"
	"strings"
)

// LaoZhangEnvKey keeps the deployment credential on the provider's HTTPS endpoints.
func LaoZhangEnvKey(endpoint, key string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || (parsed.Port() != "" && parsed.Port() != "443") {
		return ""
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "api.laozhang.ai", "api2.laozhang.ai":
		return strings.TrimSpace(key)
	}
	return ""
}
