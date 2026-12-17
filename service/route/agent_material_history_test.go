package route

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"service/config"
)

func TestMaterialHistoryDefaultsAndConfiguration(t *testing.T) {
	cfg := &config.Config{COS: config.COSConfig{Bucket: "generic-12345678"}}
	settings := map[string]string{
		"AGENT_MATERIAL_HISTORY_BUCKET":             "history-12345678",
		"AGENT_MATERIAL_HISTORY_REGION":             "ap-guangzhou",
		"AGENT_MATERIAL_HISTORY_CURSOR_KEY":         strings.Repeat("01", 32),
		"AGENT_MATERIAL_HISTORY_VERSIONS_PER_OWNER": "32",
		"AGENT_MATERIAL_HISTORY_BYTES_PER_OWNER":    "67108864",
	}
	get := func(k string) string { return settings[k] }
	if _, ok := getMaterialHistoryConfig(get, cfg); ok {
		t.Fatal("configured bucket enabled history without mode")
	}
	for _, mode := range []string{"read-only", "write"} {
		settings["AGENT_MATERIAL_HISTORY_MODE"] = mode
		c, ok := getMaterialHistoryConfig(get, cfg)
		if !ok || (mode == "write") != c.write {
			t.Fatal("explicit mode not respected")
		}
		for k, bad := range map[string]string{
			"AGENT_MATERIAL_HISTORY_BUCKET":             "generic-12345678",
			"AGENT_MATERIAL_HISTORY_REGION":             "",
			"AGENT_MATERIAL_HISTORY_CURSOR_KEY":         "123",
			"AGENT_MATERIAL_HISTORY_VERSIONS_PER_OWNER": "65",
			"AGENT_MATERIAL_HISTORY_BYTES_PER_OWNER":    "1",
			"CONTENT_MEDIA_COS_BUCKET":                  "history-12345678",
		} {
			prior := settings[k]
			settings[k] = bad
			if _, ok := getMaterialHistoryConfig(get, cfg); ok {
				t.Fatal("incomplete or shared configuration accepted", k)
			}
			settings[k] = prior
		}
	}
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{"", "true", "write"} {
		t.Setenv("AGENT_MATERIAL_HISTORY_MODE", mode)
		r := gin.New()
		registerConfiguredMaterialHistory(r.Group(queryTestBase), nil, nil, cfg)
		if len(r.Routes()) != 0 {
			t.Fatal("registered incomplete config", mode)
		}
	}
	for _, writes := range []bool{false, true} {
		r := gin.New()
		registerAgentMaterialHistory(r.Group(queryTestBase), nil, writes)
		if len(r.Routes()) != (map[bool]int{false: 3, true: 4})[writes] {
			t.Fatal("unexpected route availability")
		}
		for _, route := range r.Routes() {
			if isMiniprogramProfilePublicTransport(route.Method, route.Path) || isMiniprogramProfileAuthOnly(route.Method, route.Path) {
				t.Fatal("history opened public or bypassed profile", route.Method, route.Path)
			}
		}
	}
}
