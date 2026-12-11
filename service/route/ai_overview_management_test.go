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
