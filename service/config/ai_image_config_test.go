package config

import "testing"

func TestLaoZhangImageConfigDefaults(t *testing.T) {
	t.Setenv("LAOZHANG_IMAGE_ROUTE_POLICY", "")
	t.Setenv("LAOZHANG_IMAGE_BASE_URL", "")
	t.Setenv("LAOZHANG_IMAGE_MODEL", "")

	cfg := Init()
	if cfg.AI.LaoZhangImageBaseURL != "https://api2.laozhang.ai" {
		t.Fatalf("LaoZhangImageBaseURL = %q, want production image gateway", cfg.AI.LaoZhangImageBaseURL)
	}
	if cfg.AI.LaoZhangImageModel != "gpt-image-2.5-web" {
		t.Fatalf("LaoZhangImageModel = %q, want production image model", cfg.AI.LaoZhangImageModel)
	}
}

func TestLaoZhangImageConfigNormalizesDeploymentValues(t *testing.T) {
	t.Setenv("LAOZHANG_IMAGE_ROUTE_POLICY", "")
	t.Setenv("LAOZHANG_IMAGE_BASE_URL", "  https://images.example.com///  ")
	t.Setenv("LAOZHANG_IMAGE_MODEL", "  custom-image-model  ")

	cfg := Init()
	if cfg.AI.LaoZhangImageBaseURL != "https://images.example.com" {
		t.Fatalf("LaoZhangImageBaseURL = %q, want trimmed base URL", cfg.AI.LaoZhangImageBaseURL)
	}
	if cfg.AI.LaoZhangImageModel != "custom-image-model" {
		t.Fatalf("LaoZhangImageModel = %q, want trimmed model", cfg.AI.LaoZhangImageModel)
	}
}

func TestLaoZhangImageConfigWhitespaceFallsBack(t *testing.T) {
	t.Setenv("LAOZHANG_IMAGE_ROUTE_POLICY", "")
	t.Setenv("LAOZHANG_IMAGE_BASE_URL", "   ")
	t.Setenv("LAOZHANG_IMAGE_MODEL", "   ")

	cfg := Init()
	if cfg.AI.LaoZhangImageBaseURL != "https://api2.laozhang.ai" {
		t.Fatalf("LaoZhangImageBaseURL = %q, want safe default", cfg.AI.LaoZhangImageBaseURL)
	}
	if cfg.AI.LaoZhangImageModel != "gpt-image-2.5-web" {
		t.Fatalf("LaoZhangImageModel = %q, want safe default", cfg.AI.LaoZhangImageModel)
	}
}

func TestLaoZhangImagePolicyRequiresExplicitOptIn(t *testing.T) {
	t.Setenv("LAOZHANG_IMAGE_BASE_URL", "")
	for _, value := range []string{"", "   "} {
		t.Setenv("LAOZHANG_IMAGE_MODEL", value)
		for _, policy := range []string{"", "fixed", "custom", "Configured", " configured", "configured"} {
			t.Setenv("LAOZHANG_IMAGE_ROUTE_POLICY", policy)
			cfg := Init().AI
			want := "gpt-image-2.5-web"
			if policy == "configured" {
				want = "gpt-image-2-vip"
			}
			if cfg.LaoZhangConfiguredChain != (policy == "configured") || cfg.LaoZhangImageModel != want || cfg.LaoZhangImageBaseURL != "https://api2.laozhang.ai" {
				t.Errorf("policy %q with %q got %s, want %s", policy, value, cfg.LaoZhangImageModel, want)
			}
		}
	}
}
