package settings

// handoff: which way a card's calls go, see service/voice_line.go.

import (
	"context"
	"time"
)

// The ways a device's calls can go.
const (
	LineHost   = "host"   // the host registers IMS itself
	LineModule = "module" // the module's own VoLTE
)

// VoiceLine is the owner's choice for a device; Line is "" until they make
// one.
type VoiceLine struct {
	Line string    `json:"line"`
	At   time.Time `json:"at"`
}

func (s *Settings) VoiceLine(ctx context.Context, deviceID string) (VoiceLine, error) {
	var v VoiceLine
	_, err := s.getJSON(ctx, deviceKey(deviceID, "voice_line"), &v)
	return v, err
}

func (s *Settings) SetVoiceLine(ctx context.Context, deviceID string, v VoiceLine) error {
	return s.setJSON(ctx, deviceKey(deviceID, "voice_line"), v)
}
