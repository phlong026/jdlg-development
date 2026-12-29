package agent

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"service/model"
)

// The existing preference key includes the account ID. This reserved scope
// cannot be a tracking project ID and must never pass project authorization.
const personalScope = "@personal"
const personalPreferenceKey = "personal_preference"

func (s *ProjectContextService) PersonalPreferences(ctx context.Context, userID int64) ([]model.AgentProjectPreference, error) {
	if s == nil || s.Store == nil || userID <= 0 {
		return nil, model.ErrAgentRunInvalid
	}
	rows, err := s.Store.Preferences(ctx, userID, personalScope)
	if err != nil {
		return nil, err
	}
	for _, item := range rows {
		if item.Key == personalPreferenceKey && item.Source == "user" {
			return []model.AgentProjectPreference{item}, nil
		}
	}
	return []model.AgentProjectPreference{}, nil
}

func (s *ProjectContextService) SavePersonalPreference(ctx context.Context, userID int64, input ProjectPreferenceInput) (*model.AgentProjectPreference, error) {
	var value map[string]string
	if s == nil || s.Store == nil || userID <= 0 || input.Key != personalPreferenceKey || len(input.Value) > 8<<10 || !utf8.Valid(input.Value) ||
		json.Unmarshal(input.Value, &value) != nil || len(value) != 1 {
		return nil, model.ErrAgentRunInvalid
	}
	text := strings.TrimSpace(value["text"])
	if text == "" || !validProjectText(text, 2<<10) || utf8.RuneCountInString(text) > 512 {
		return nil, model.ErrAgentRunInvalid
	}
	raw, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return nil, model.ErrAgentRunInvalid
	}
	return s.Store.PutPreference(ctx, userID, personalScope, personalPreferenceKey, raw, "user")
}

func (s *ProjectContextService) DeletePersonalPreference(ctx context.Context, userID int64, key string) error {
	if s == nil || s.Store == nil || userID <= 0 || key != personalPreferenceKey {
		return model.ErrAgentRunInvalid
	}
	return s.Store.DeletePreference(ctx, userID, personalScope, key)
}
