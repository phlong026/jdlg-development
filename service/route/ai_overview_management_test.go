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
		if route.Primary == "" || route.RolloutPercent < 0 || route.RolloutPercent > 100 {
			t.Errorf("route %d is not a complete display route: %+v", i, route)
		}
		if route.Agent && route.Secondary != "" {
			t.Errorf("agent route %d must not advertise automatic fallback: %+v", i, route)
		}
		if !route.Agent && route.Manual == "" {
			t.Errorf("regular route %d must name its manual fallback: %+v", i, route)
		}
	}
}

func TestAIOverviewRegular4KUsesNanoBanana3AndManualSunburst(t *testing.T) {
	t.Setenv("LAOZHANG_IMAGE_4K_MODEL", "")
	t.Setenv("LAOZHANG_IMAGE_4K_SECONDARY", "")
	routes := component.ImageRoutes()
	regular := routes[1]
	if regular.Primary != "gemini-nano-banana-3" || regular.Secondary != "gemini-nano-banana-2.1" || regular.Manual != "gpt-image-2.6-sunburst" {
		t.Errorf("unexpected ordinary 4K route: %+v", regular)
	}
	for _, node := range aiDrawSupplierChain(routes) {
		if node.Model == regular.Primary {
			if node.Role != "primary" {
				t.Errorf("4K primary shown as %s because it also backs up 2K", node.Role)
			}
			return
		}
	}
	t.Fatal("missing ordinary 4K primary in supplier overview")
}
