package agent

import (
	"context"
	"errors"
	"service/model"
	"testing"
	"time"
)

func TestAgentHomePolicyUsesConfiguredPairOnly(t *testing.T) {
	s, f := agentCatalogTestService()
	ctx := context.Background()
	first := f.entries[0]
	first.ModelID = "gpt-5.5"
	first.ReasoningEffort = "high"
	f.entries[0] = first
	alt := first
	alt.ModelCode = "alternative"
	alt.IsDefault = false
	alt.ReasoningEffort = ""
	f.entries = append(f.entries, alt)
	selection, err := s.Resolve(ctx, "", nil)
	if err != nil || selection.Catalog.ModelCode != first.ModelCode || selection.ReasoningEffort != "high" || selection.Catalog.ReasoningEffort != "" || selection.Catalog.ReasoningEffortsJSON != "" {
		t.Fatalf("home selection: %+v %v", selection, err)
	}
	models, err := s.Models(ctx)
	if err != nil || len(models.Models) != 1 || models.DefaultModelCode != first.ModelCode {
		t.Fatalf("public models: %+v %v", models, err)
	}
	f.entries[0].IsEnabled = false
	if _, err = s.Resolve(ctx, "", nil); !errors.Is(err, ErrModelUnavailable) {
		t.Fatal("silently substituted disabled selection")
	}
	f.entries[0].IsDefault = false
	if _, err = s.Resolve(ctx, "", nil); !errors.Is(err, ErrModelUnavailable) {
		t.Fatal("silently selected unconfigured model")
	}
}

func (r catalogFixtureRepo) SetHome(ctx context.Context, original model.AgentModelCatalog, effort string) error {
	if r.f.err != nil {
		return r.f.err
	}
	found := false
	for _, entry := range r.f.entries {
		if entry.ModelCode == original.ModelCode && entry.IsEnabled {
			found = true
		}
	}
	if !found {
		return model.ErrAgentCatalogConflict
	}
	for i := range r.f.entries {
		e := &r.f.entries[i]
		e.IsDefault = e.ModelCode == original.ModelCode
		if e.IsDefault {
			e.ReasoningEffort = effort
		}
	}
	return nil
}
func TestAgentHomePolicyValidatesBeforeAtomicChange(t *testing.T) {
	s, f := agentCatalogTestService()
	ctx := context.Background()
	first := f.entries[0]
	first.ModelID = "gpt-5.5"
	f.entries[0] = first
	alt := first
	alt.ID = 2
	alt.ModelCode = "light"
	alt.ModelID = "custom_alias"
	alt.IsDefault = false
	f.entries = append(f.entries, alt)
	before, err := s.HomePolicy(ctx)
	if err != nil || len(before.Options) != 2 || len(before.Options[0].Capabilities) != 4 || before.Options[0].ModelID != "gpt-5.5" {
		t.Fatal(before, err)
	}
	if _, err = s.SetHomePolicy(ctx, HomePolicyInput{ModelCode: "light", ReasoningEffort: "high"}); !errors.Is(err, ErrModelInvalid) || !f.entries[0].IsDefault {
		t.Fatal("unsupported alias mutated policy")
	}
	if _, err = s.SetHomePolicy(ctx, HomePolicyInput{ModelCode: "design_pro", ReasoningEffort: "ultra"}); !errors.Is(err, ErrModelInvalid) {
		t.Fatal("unknown effort accepted")
	}
	got, err := s.SetHomePolicy(ctx, HomePolicyInput{ModelCode: "design_pro", ReasoningEffort: "medium"})
	if err != nil || got.ReasoningEffort != "medium" {
		t.Fatal(got, err)
	}
	old, err := s.Resolve(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err = s.SetHomePolicy(ctx, HomePolicyInput{ModelCode: "light"})
	if err != nil || got.ModelCode != "light" || got.ReasoningEffort != "" {
		t.Fatal(got, err)
	}
	if old.Catalog.ModelCode != "design_pro" || old.ReasoningEffort != "medium" {
		t.Fatal("existing snapshot mutated")
	}
}

func TestAgentDeclaredReasoningLevelsScopeToActualModel(t *testing.T) {
	s, f := agentCatalogTestService()
	ctx := context.Background()
	f.entries[0].ModelID = "custom_alias"
	f.entries[0].ReasoningEffortsJSON = `["low","high"]`
	got, err := s.SetHomePolicy(ctx, HomePolicyInput{ModelCode: "design_pro", ReasoningEffort: "high"})
	if err != nil || got.ReasoningEffort != "high" {
		t.Fatal(got, err)
	}
	f.entries[0].ReasoningEffortsJSON = `[]`
	if _, err = s.Resolve(ctx, "", nil); err == nil {
		t.Fatal("no longer supported effort still sent")
	}
	for _, raw := range []string{`["high","high"]`, `["ultra"]`, `{}`, `null`} {
		if _, err := reasoningOptions(model.AgentModelCatalog{ReasoningEffortsJSON: raw}); err == nil {
			t.Fatal("unsafe declaration", raw)
		}
	}
}

func TestAgentHomePolicyCatalogRoundTripPreservesInheritedLevels(t *testing.T) {
	s, f := agentCatalogTestService()
	f.entries[0].ModelID = "gpt-5.5"
	f.entries[0].ReasoningEffort = "high"
	rows, err := s.Catalog(context.Background())
	if err != nil || len(rows) != 1 || rows[0].ReasoningEfforts != nil {
		t.Fatalf("read inferred defaults as explicit metadata: %+v, %v", rows, err)
	}
	policy, err := s.HomePolicy(context.Background())
	if err != nil || len(policy.Options[0].ReasoningEfforts) == 0 || policy.ReasoningEffort != "high" {
		t.Fatal(policy, err)
	}
	in := rows[0]
	in.DisplayName = "更新名称"
	in.InputPricePerMillion++
	if _, err = s.SaveModel(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if f.entries[len(f.entries)-1].ReasoningEffortsJSON != "" {
		t.Fatal("catalog round-trip wrote a new declaration")
	}
	f.entries[0].ReasoningEffortsJSON = "[]"
	rows, err = s.Catalog(context.Background())
	if err != nil || rows[0].ReasoningEfforts == nil || len(rows[0].ReasoningEfforts) != 0 {
		t.Fatal("explicit no supported effort confused with inherited declaration")
	}
}

func TestAgentHomePolicyMySQLReadModifyWrite(t *testing.T) {
	// This test exercises real catalog persistence, not drawing. Use its
	// own schema without acquiring the process-wide acceptance request pool.
	db := runProcessorMySQLDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	if err := model.NewAIAPIConfigModel(db, nil).InitTable(); err != nil {
		t.Fatal(err)
	}
	providers := model.NewAgentProviderModel(db)
	provider := &model.AIAPIConfig{TaskType: "ai_agent", ProviderCode: "acceptance", ProviderName: "Acceptance", ProtocolType: "openai_responses", IsActive: true,
		APIEndpoint: "https://model.acceptance.example.test/v1/responses", Method: "POST", APIKey: "env:AGENT_PROVIDER_KEY_ACCEPTANCE", APIKeyLocation: "header_bearer", APIKeyName: "Authorization", Headers: "{}"}
	if err := providers.Save(ctx, provider); err != nil {
		t.Fatal(err)
	}
	models := model.NewAgentCatalogModel(db)
	entry := &model.AgentModelCatalog{ModelCode: "acceptance_design", DisplayName: "验收设计模型", ProviderCode: provider.ProviderCode, APIConfigID: &provider.ID, ModelID: "acceptance-private-model",
		CapabilityJSON: `["text","image_input","pdf_input","function_call"]`, Currency: "USD", IsEnabled: true, IsDefault: true,
		InputPricePerMillion: 1000000, CachedInputPricePerMillion: 200000, OutputPricePerMillion: 4000000}
	if err := models.Save(ctx, entry); err != nil {
		t.Fatal(err)
	}
	s := NewCatalogService(models, providers)
	s.lookup = func(name string) (string, bool) {
		return "acceptance-model-credential", name == "AGENT_PROVIDER_KEY_ACCEPTANCE"
	}
	rows, err := s.Catalog(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	in := rows[0]
	in.ModelID = "gpt-5.5"
	if _, err = s.SaveModel(ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetHomePolicy(ctx, HomePolicyInput{ModelCode: in.ModelCode, ReasoningEffort: "high"}); err != nil {
		t.Fatal(err)
	}
	rows, err = s.Catalog(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	in = rows[0]
	in.DisplayName = "新显示名称"
	in.InputPricePerMillion += 1
	if _, err = s.SaveModel(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := s.HomePolicy(ctx)
	if err != nil || got.ReasoningEffort != "high" || got.Options[0].DisplayName != in.DisplayName {
		t.Fatalf("unrelated edit changed policy: %+v %v", got, err)
	}
	in.ReasoningEfforts = []string{"medium"}
	if _, err = s.SaveModel(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err = s.HomePolicy(ctx)
	if err != nil || got.ReasoningEffort != "" {
		t.Fatalf("removed effort still selected: %+v %v", got, err)
	}
}
