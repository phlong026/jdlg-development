package route

import (
	"testing"

	"service/component"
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
