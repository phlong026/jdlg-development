package route

import "testing"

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
			chain := aiDrawSupplierChain(tt.primary)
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
