package settings

import (
	"context"
	"slices"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
)

func (s *Settings) Calls(ctx context.Context) (callrules.Config, error) {
	cfg := callrules.DefaultConfig()
	_, err := s.getJSON(ctx, "calls", &cfg)
	return cfg, err
}

func (s *Settings) SetCalls(ctx context.Context, cfg callrules.Config) error {
	cfg.Rules = slices.Clone(cfg.Rules)
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	return s.setJSON(ctx, "calls", cfg)
}
