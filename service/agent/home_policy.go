package agent

import (
	"context"
	"encoding/json"
	"slices"

	"service/model"
)

// Model/provider aliases are not evidence of reasoning support. Administrators
// may explicitly provision the supported subset on that catalog entry. Only
// exact documented IDs have built-in options; unknown models default to no knob.
func reasoningOptions(entry model.AgentModelCatalog) ([]string, error) {
	if entry.ReasoningEffortsJSON != "" {
		var declared []string
		if err := json.Unmarshal([]byte(entry.ReasoningEffortsJSON), &declared); err != nil || declared == nil || len(declared) > 7 {
			return nil, ErrModelInvalid
		}
		allowed := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
		for i, v := range declared {
			if !slices.Contains(allowed, v) || slices.Contains(declared[:i], v) {
				return nil, ErrModelInvalid
			}
		}
		return declared, nil
	}
	switch entry.ModelID {
	case "gpt-5.5", "gpt-5.5-2026-04-23", "gpt-5.2", "gpt-5.2-2025-12-11":
		return []string{"none", "low", "medium", "high", "xhigh"}, nil
	case "gpt-5.2-pro", "gpt-5.2-pro-2025-12-11":
		return []string{"medium", "high", "xhigh"}, nil
	case "o3", "o3-2025-04-16":
		return []string{"low", "medium", "high"}, nil
	}
	return []string{}, nil
}

type HomePolicyInput struct {
	ModelCode       string `json:"model_code"`
	ReasoningEffort string `json:"reasoning_effort"`
}
type HomeModelOption struct {
	ModelID          string   `json:"model_id"`
	ModelCode        string   `json:"model_code"`
	DisplayName      string   `json:"display_name"`
	ReasoningEfforts []string `json:"reasoning_efforts"`
	Capabilities     []string `json:"capabilities"`
}
type HomePolicyView struct {
	HomePolicyInput
	Options []HomeModelOption `json:"options"`
}

func (s *CatalogService) homeSelection(ctx context.Context) (ModelSelection, error) {
	var empty ModelSelection
	entries, err := s.catalog.List(ctx, false)
	if err != nil || len(entries) > 100 {
		return empty, ErrModelUnavailable
	}
	var chosen *model.AgentModelCatalog
	for i := range entries {
		if entries[i].IsDefault {
			if chosen != nil {
				return empty, ErrModelUnavailable
			}
			chosen = &entries[i]
		}
	}
	if chosen == nil {
		return empty, ErrModelUnavailable
	} // Never substitute an arbitrary paid model.
	selection, err := s.selectEntry(ctx, chosen)
	if err != nil {
		return empty, err
	}
	efforts, err := reasoningOptions(*chosen)
	if err != nil || (chosen.ReasoningEffort != "" && !slices.Contains(efforts, chosen.ReasoningEffort)) {
		return empty, ErrModelUnavailable
	}
	selection.ReasoningEffort = chosen.ReasoningEffort
	return selection, nil
}

func (s *CatalogService) HomePolicy(ctx context.Context) (HomePolicyView, error) {
	out := HomePolicyView{Options: []HomeModelOption{}}
	entries, err := s.catalog.List(ctx, false)
	if err != nil || len(entries) > 100 {
		return out, ErrModelUnavailable
	}
	for i := range entries {
		entry := &entries[i]
		if entry.IsDefault {
			if out.ModelCode != "" {
				return HomePolicyView{}, ErrModelUnavailable
			}
			out.HomePolicyInput = HomePolicyInput{entry.ModelCode, entry.ReasoningEffort}
		}
		selection, err := s.selectEntry(ctx, entry)
		if err != nil {
			continue
		}
		levels, err := reasoningOptions(*entry)
		if err != nil {
			continue
		}
		out.Options = append(out.Options, HomeModelOption{ModelID: entry.ModelID, ModelCode: entry.ModelCode, DisplayName: entry.DisplayName, ReasoningEfforts: levels, Capabilities: selection.Capabilities})
	}
	if ctx.Err() != nil {
		return HomePolicyView{}, ErrModelUnavailable
	}
	return out, nil
}

func (s *CatalogService) SetHomePolicy(ctx context.Context, in HomePolicyInput) (HomePolicyView, error) {
	var empty HomePolicyView
	if !modelCodePattern.MatchString(in.ModelCode) {
		return empty, ErrModelInvalid
	}
	entry, err := s.catalog.Get(ctx, in.ModelCode)
	if err != nil {
		return empty, ErrModelUnavailable
	}
	if _, err = s.selectEntry(ctx, entry); err != nil {
		return empty, err
	}
	levels, err := reasoningOptions(*entry)
	if err != nil || in.ReasoningEffort != "" && !slices.Contains(levels, in.ReasoningEffort) {
		return empty, ErrModelInvalid
	}
	if err = s.catalog.SetHome(ctx, *entry, in.ReasoningEffort); err != nil {
		return empty, ErrModelUnavailable
	}
	return s.HomePolicy(ctx)
}
