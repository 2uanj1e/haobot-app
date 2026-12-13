package settings

import (
	"context"
	"encoding/json"

	"github.com/f0rmatting/haobot/internal/agent/assistant"
)

// The old image ignores keepForever but unconditionally subtracts keepDays.
const legacyMaxDays = 3650

type storedAssistant struct {
	assistant.Config
	Forever bool `json:"keepForever,omitempty"`
}

func (s *Settings) readAssistant(ctx context.Context) (assistant.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := storedAssistant{Config: assistant.DefaultConfig()}
	if _, err := s.getJSON(ctx, keyAssistant, &stored); err != nil {
		return stored.Config, err
	}
	if stored.KeepDays == assistant.KeepForever {
		// Also runs on startup via the recording sweeper. Preserve unknown fields.
		var fields map[string]json.RawMessage
		if _, err := s.getJSON(ctx, keyAssistant, &fields); err != nil {
			return stored.Config, err
		}
		fields["keepDays"], _ = json.Marshal(legacyMaxDays)
		fields["keepForever"] = json.RawMessage("true")
		if err := s.setJSON(ctx, keyAssistant, fields); err != nil {
			return stored.Config, err
		}
	}
	if stored.Forever {
		stored.KeepDays = assistant.KeepForever
	}
	return stored.Config, nil
}

func (s *Settings) writeAssistant(ctx context.Context, cfg assistant.Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := storedAssistant{Config: cfg, Forever: cfg.KeepDays == assistant.KeepForever}
	if stored.Forever {
		stored.KeepDays = legacyMaxDays
	}
	return s.setJSON(ctx, keyAssistant, stored)
}
