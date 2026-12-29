package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"

	"service/model"
)

type CatalogRepository interface {
	List(context.Context, bool) ([]model.AgentModelCatalog, error)
	Get(context.Context, string) (*model.AgentModelCatalog, error)
	Save(context.Context, *model.AgentModelCatalog) error
	SetHome(context.Context, model.AgentModelCatalog, string) error
}

type ModelView struct {
	ModelCode    string   `json:"model_code"`
	DisplayName  string   `json:"display_name"`
	Capabilities []string `json:"capabilities"`
}

type ModelList struct {
	Models           []ModelView `json:"models"`
	DefaultModelCode string      `json:"default_model_code"`
}

type ModelInput struct {
	ReasoningEfforts           []string `json:"reasoning_efforts"`
	ID                         int64    `json:"id"`
	ModelCode                  string   `json:"model_code"`
	DisplayName                string   `json:"display_name"`
	ProviderCode               string   `json:"provider_code"`
	APIConfigID                *int64   `json:"api_config_id"`
	ModelID                    string   `json:"model_id"`
	Capabilities               []string `json:"capabilities"`
	IsEnabled                  bool     `json:"is_enabled"`
	IsDefault                  bool     `json:"is_default"`
	SortOrder                  int      `json:"sort_order"`
	InputPricePerMillion       uint64   `json:"input_price_per_million"`
	CachedInputPricePerMillion uint64   `json:"cached_input_price_per_million"`
	OutputPricePerMillion      uint64   `json:"output_price_per_million"`
}

// ModelSelection is a non-secret, immutable execution snapshot. A04 encrypts
// it with the run context. Never expose it through the mini-program API.
type ModelSelection struct {
	ReasoningEffort     string                  `json:"reasoning_effort,omitempty"`
	Catalog             model.AgentModelCatalog `json:"catalog"`
	Capabilities        []string                `json:"capabilities"`
	ProviderFingerprint string                  `json:"provider_fingerprint"`
}

func (s ModelSelection) Supports(capability string) bool {
	for _, value := range s.Capabilities {
		if value == capability {
			return true
		}
	}
	return false
}

type CatalogService struct {
	catalog   CatalogRepository
	providers ProviderRepository
	lookup    func(string) (string, bool)
}

func NewCatalogService(catalog CatalogRepository, providers ProviderRepository) *CatalogService {
	return &CatalogService{catalog: catalog, providers: providers, lookup: os.LookupEnv}
}

var modelCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

func parseModelCapabilities(raw string) ([]string, error) {
	var values []string
	if len(raw) > 512 || json.Unmarshal([]byte(raw), &values) != nil || len(values) == 0 || len(values) > 4 {
		return nil, ErrModelInvalid
	}
	seen := map[string]bool{}
	for _, value := range values {
		if seen[value] || (value != "text" && value != "image_input" && value != "pdf_input" && value != "function_call") {
			return nil, ErrModelInvalid
		}
		seen[value] = true
	}
	if !seen["text"] || seen["pdf_input"] && !seen["image_input"] {
		return nil, ErrModelInvalid
	}
	return values, nil
}

func validateCatalogEntry(entry *model.AgentModelCatalog) ([]string, error) {
	if entry == nil || entry.ID < 0 || !modelCodePattern.MatchString(entry.ModelCode) || !boundedCleanText(entry.DisplayName, 64) || !providerCodePattern.MatchString(entry.ProviderCode) || !boundedCleanText(entry.ModelID, 128) || strings.ContainsAny(entry.ModelID, " \t") || entry.APIConfigID != nil && *entry.APIConfigID <= 0 || entry.IsDefault && !entry.IsEnabled || entry.Currency != "USD" || entry.SortOrder < -10000 || entry.SortOrder > 10000 || entry.InputPricePerMillion > 1_000_000_000_000 || entry.CachedInputPricePerMillion > 1_000_000_000_000 || entry.OutputPricePerMillion > 1_000_000_000_000 {
		return nil, ErrModelInvalid
	}
	return parseModelCapabilities(entry.CapabilityJSON)
}

func providerFingerprint(cfg *model.AIAPIConfig) string {
	// The reference is metadata; the underlying credential is deliberately absent
	// so normal Secret rotation does not invalidate an in-flight run.
	encoded, _ := json.Marshal([]any{cfg.ID, cfg.ProviderCode, cfg.APIEndpoint, cfg.APIKey, cfg.Headers, cfg.ProtocolType})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func (s *CatalogService) selectEntry(ctx context.Context, entry *model.AgentModelCatalog) (ModelSelection, error) {
	var out ModelSelection
	capabilities, err := validateCatalogEntry(entry)
	if err != nil || !entry.IsEnabled || s == nil || s.providers == nil {
		return out, ErrModelUnavailable
	}
	provider, err := s.providers.Get(ctx, entry.APIConfigID, entry.ProviderCode)
	if err != nil {
		return out, ErrModelUnavailable
	}
	if _, _, err = validProviderRecord(provider); err != nil {
		return out, err
	}
	if _, err = credentialFromReference(provider.APIKey, s.lookup); err != nil {
		return out, err
	}
	snapshot := *entry
	// Catalog declarations belong to the management API. Freeze the exercised
	// effort once (on ModelSelection), not an editable list of possible values.
	// Default-effort snapshots therefore retain the old wire shape.
	snapshot.ReasoningEffortsJSON, snapshot.ReasoningEffort = "", ""
	id := provider.ID
	snapshot.APIConfigID = &id // Freeze an explicit ID, including provider-code resolution.
	out = ModelSelection{Catalog: snapshot, Capabilities: capabilities, ProviderFingerprint: providerFingerprint(provider)}
	return out, nil
}

func (s *CatalogService) Models(ctx context.Context) (ModelList, error) {
	out := ModelList{Models: make([]ModelView, 0)}
	if s == nil || s.catalog == nil {
		return out, ErrModelUnavailable
	}
	selected, err := s.homeSelection(ctx)
	if err != nil {
		return out, err
	}
	out.Models = append(out.Models, ModelView{selected.Catalog.ModelCode, selected.Catalog.DisplayName, selected.Capabilities})
	out.DefaultModelCode = selected.Catalog.ModelCode
	return out, nil
}

func (s *CatalogService) Resolve(ctx context.Context, code string, required []string) (ModelSelection, error) {
	var empty ModelSelection
	if s == nil || s.catalog == nil {
		return empty, ErrModelUnavailable
	}
	var selection ModelSelection
	var err error
	if code == "" {
		selection, err = s.homeSelection(ctx)
	} else {
		if !modelCodePattern.MatchString(code) {
			return empty, ErrModelUnavailable
		}
		var entry *model.AgentModelCatalog
		entry, err = s.catalog.Get(ctx, code)
		if err != nil {
			return empty, ErrModelUnavailable
		}
		selection, err = s.selectEntry(ctx, entry)
	}
	if err != nil {
		return empty, err
	}
	for _, capability := range required {
		if !selection.Supports(capability) {
			return empty, ErrModelCapability
		}
	}
	return selection, nil
}

func (s *CatalogService) Connection(ctx context.Context, selection ModelSelection) (ResponsesConnection, error) {
	var empty ResponsesConnection
	if s == nil || s.providers == nil || selection.Catalog.APIConfigID == nil {
		return empty, ErrModelUnavailable
	}
	provider, err := s.providers.Get(ctx, selection.Catalog.APIConfigID, selection.Catalog.ProviderCode)
	if err != nil || provider == nil || providerFingerprint(provider) != selection.ProviderFingerprint {
		return empty, ErrModelUnavailable
	}
	base, headers, err := validProviderRecord(provider)
	if err != nil {
		return empty, err
	}
	key, err := credentialFromReference(provider.APIKey, s.lookup)
	if err != nil {
		return empty, err
	}
	return ResponsesConnection{BaseURL: base, APIKey: key, Headers: headers, HTTPClient: newAgentProviderHTTPClient()}, nil
}

func (s *CatalogService) Catalog(ctx context.Context) ([]ModelInput, error) {
	entries, err := s.catalog.List(ctx, false)
	if err != nil || len(entries) > 100 {
		return nil, ErrModelUnavailable
	}
	out := make([]ModelInput, 0, len(entries))
	for _, entry := range entries {
		capabilities, _ := parseModelCapabilities(entry.CapabilityJSON)
		// This endpoint is read/write catalog metadata. Do not turn inferred
		// model defaults into a new declaration when an administrator edits price/name.
		var declared []string
		if entry.ReasoningEffortsJSON != "" {
			_ = json.Unmarshal([]byte(entry.ReasoningEffortsJSON), &declared)
		}
		out = append(out, ModelInput{ReasoningEfforts: declared, ID: entry.ID, ModelCode: entry.ModelCode, DisplayName: entry.DisplayName, ProviderCode: entry.ProviderCode, APIConfigID: entry.APIConfigID, ModelID: entry.ModelID, Capabilities: capabilities, IsEnabled: entry.IsEnabled, IsDefault: entry.IsDefault, SortOrder: entry.SortOrder, InputPricePerMillion: entry.InputPricePerMillion, CachedInputPricePerMillion: entry.CachedInputPricePerMillion, OutputPricePerMillion: entry.OutputPricePerMillion})
	}
	return out, nil
}

func (s *CatalogService) SaveModel(ctx context.Context, in ModelInput) (ModelInput, error) {
	capabilities, _ := json.Marshal(in.Capabilities)
	entry := &model.AgentModelCatalog{ID: in.ID, ModelCode: in.ModelCode, DisplayName: in.DisplayName, ProviderCode: in.ProviderCode, APIConfigID: in.APIConfigID, ModelID: in.ModelID, CapabilityJSON: string(capabilities), IsEnabled: in.IsEnabled, IsDefault: in.IsDefault, SortOrder: in.SortOrder, InputPricePerMillion: in.InputPricePerMillion, CachedInputPricePerMillion: in.CachedInputPricePerMillion, OutputPricePerMillion: in.OutputPricePerMillion, Currency: "USD"}
	if in.ReasoningEfforts != nil {
		raw, _ := json.Marshal(in.ReasoningEfforts)
		entry.ReasoningEffortsJSON = string(raw)
		if _, err := reasoningOptions(*entry); err != nil {
			return ModelInput{}, err
		}
	}
	if _, err := validateCatalogEntry(entry); err != nil {
		return ModelInput{}, err
	}
	if in.IsEnabled {
		if _, err := s.selectEntry(ctx, entry); err != nil {
			return ModelInput{}, err
		}
	}
	if err := s.catalog.Save(ctx, entry); err != nil {
		return ModelInput{}, ErrModelUnavailable
	}
	in.ID = entry.ID
	return in, nil
}

func (s *CatalogService) Providers(ctx context.Context) ([]ProviderView, error) {
	entries, err := s.providers.List(ctx)
	if err != nil {
		return nil, ErrModelUnavailable
	}
	out := make([]ProviderView, 0, len(entries))
	for _, entry := range entries {
		headers := map[string]string{}
		if safeHeaders, headerErr := providerHeaders(entry.Headers); headerErr == nil {
			for name := range safeHeaders {
				headers[name] = safeHeaders.Get(name)
			}
		}
		_, keyErr := credentialFromReference(entry.APIKey, s.lookup)
		// No plaintext or legacy credential can escape, even if manually inserted.
		ref := ""
		if secretReferencePattern.MatchString(entry.APIKey) {
			ref = entry.APIKey
		}
		out = append(out, ProviderView{ProviderInput{entry.ID, entry.ProviderCode, entry.ProviderName, entry.APIEndpoint, ref, entry.IsActive, headers}, keyErr == nil})
	}
	return out, nil
}

func (s *CatalogService) SaveProvider(ctx context.Context, in ProviderInput) (ProviderView, error) {
	entry, err := providerRecord(in)
	if err != nil {
		return ProviderView{}, err
	}
	_, keyErr := credentialFromReference(entry.APIKey, s.lookup)
	if in.Enabled && keyErr != nil {
		return ProviderView{}, ErrModelUnavailable
	}
	if err = s.providers.Save(ctx, entry); err != nil {
		return ProviderView{}, ErrModelUnavailable
	}
	in.ID, in.Endpoint = entry.ID, entry.APIEndpoint
	return ProviderView{in, keyErr == nil}, nil
}

// RequiredInputCapabilities derives support from validated file kinds, never
// from a client-provided capability flag.
func RequiredInputCapabilities(inputs []AttachmentInput) []string {
	set := map[string]bool{"text": true}
	for _, input := range inputs {
		switch input.FileKind {
		case "image":
			set["image_input"] = true
		case "pdf":
			set["pdf_input"], set["image_input"] = true, true
		}
	}
	result := make([]string, 0, len(set))
	for key := range set {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}
