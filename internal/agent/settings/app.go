package settings

import "context"

// AssistantOn reports whether this card may pick up calls automatically.
func (s *Settings) AssistantOn(ctx context.Context, deviceID string) bool {
	value, err := s.store.Setting(ctx, deviceKey(deviceID, "assistant"))
	return err != nil || value != "off"
}

func (s *Settings) SetAssistantOn(ctx context.Context, deviceID string, on bool) error {
	value := "off"
	if on {
		value = "" // Removing the override restores the default.
	}
	return s.store.SetSetting(ctx, deviceKey(deviceID, "assistant"), value)
}
