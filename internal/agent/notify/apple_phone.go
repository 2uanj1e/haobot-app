package notify

import "github.com/f0rmatting/haobot/internal/agent/apns"

// ApplePhone is a paired phone that registered for Apple pushes, with its
// content key opened. Either token may be empty.
type ApplePhone struct {
	ID         int64
	Name       string
	AlertToken string // notifications
	VoIPToken  string // incoming calls
	Topic      string // the app's bundle ID
	Env        apns.Env
	Key        []byte // 32 bytes; seals what Apple carries to this phone
}
