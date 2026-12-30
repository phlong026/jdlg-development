package route

import (
	"testing"

	"service/component"
	"service/config"
)

func TestAIOverviewUsesConfiguredImageRoutes(t *testing.T) {
	routes := component.ImageRoutes()
	if len(routes) != 4 {
		t.Fatalf("got %d image routes, want regular and agent routes for 2K and 4K", len(routes))
	}
	want := []struct {
		quality string
		agent   bool
	}{
		{"2K", false},
		{"4K", false},
		{"2K", true},
		{"4K", true},
	}
	for i, expected := range want {
		route := routes[i]
		if route.Quality != expected.quality || route.Agent != expected.agent {
			t.Errorf("route %d = quality=%q agent=%t, want quality=%q agent=%t", i, route.Quality, route.Agent, expected.quality, expected.agent)
		}
		model := "gpt-image-2.5-web"
		if expected.quality == "4K" {
			model = "gemini-nano-banana-3"
		}
		if route.Primary != model || route.RolloutPercent != 100 || route.Manual != "" || route.Secondary != "" || route.LegacyModel != "" {
			t.Errorf("unexpected route: %+v", route)
		}
	}
	chain := aiDrawSupplierChain(routes)
	if len(chain) != 2 || chain[0].Model != "gpt-image-2.5-web" || chain[1].Model != "gemini-nano-banana-3" || chain[0].Role != "primary" || chain[1].Role != "primary" {
		t.Fatalf("expected two fixed primary models, got %+v", chain)
	}
}

func TestAIDrawSupplierChain(t *testing.T) {
	tests := []struct {
		primary string
		models  []string
	}{
		{
			primary: "gpt-image-2.6-web",
			models: []string{
				"gpt-image-2.6-web", "gpt-image-2.5-sunburst-vip", "gemini-3-pro-image-preview", "seedream-4-5-251128",
			},
		},
		{
			primary: "gpt-image-2.5-sunburst-vip",
			models: []string{
				"gpt-image-2.5-sunburst-vip", "gemini-3-pro-image-preview", "seedream-4-5-251128",
			},
		},
	}
	roles := []string{"primary", "fallback_1", "fallback_2", "fallback_3"}
	for _, tt := range tests {
		t.Run(tt.primary, func(t *testing.T) {
			chain := configuredDrawSupplierChain(tt.primary)
			if len(chain) != len(tt.models) {
				t.Fatalf("got %d suppliers, want %d", len(chain), len(tt.models))
			}
			for i, node := range chain {
				if node.Model != tt.models[i] || node.Role != roles[i] {
					t.Errorf("supplier %d = (%q, %q), want (%q, %q)", i, node.Model, node.Role, tt.models[i], roles[i])
				}
			}
		})
	}
}

func TestAIOverviewDeduplicatesSharedModelsAndKeepsAgentRoutes(t *testing.T) {
	for _, tc := range []struct {
		model   string
		enabled bool
		want    int
	}{
		{"gpt-image-2.6-web", false, 2},
		{"gpt-image-2.6-web", true, 6},
		{"gpt-image-2.5-web", true, 4},
	} {
		routes, nodes := activeImageSuppliers(config.AIConfig{LaoZhangImageModel: tc.model, LaoZhangConfiguredChain: tc.enabled})
		seen := map[string]bool{}
		for _, node := range nodes {
			if seen[node.Model] {
				t.Errorf("dashboard counted shared model %s twice", node.Model)
			}
			seen[node.Model] = true
		}
		if len(nodes) != tc.want || !seen["gpt-image-2.5-web"] || !seen["gemini-nano-banana-3"] {
			t.Errorf("unexpected supplier list for %s (configured=%v): %d models", tc.model, tc.enabled, len(nodes))
		}
		for _, route := range routes {
			if route.Agent || !tc.enabled {
				want := "gpt-image-2.5-web"
				if route.Quality == "4K" {
					want = "gemini-nano-banana-3"
				}
				if route.Primary != want || route.Secondary != "" {
					t.Errorf("fixed route changed %+v", route)
				}
			} else if route.Primary != tc.model || route.Secondary == "" {
				t.Errorf("explicit chain hidden %+v", route)
			}
		}
	}
}
