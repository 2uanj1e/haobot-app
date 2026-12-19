package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/apns"
	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// applePush wires Apple pushes to the uploaded key, the phones'
// registrations and the SIM cards.
func applePush(conf *settings.Settings, st *store.Store, log *slog.Logger) *notify.Apple {
	return &notify.Apple{
		Client:      &apns.Client{},
		Credentials: conf.AppleCredentials,
		Phones:      conf.PhonePushes,
		Forget: func(ctx context.Context, id int64, voip bool, token string) {
			if err := st.ForgetAppPushToken(ctx, id, voip, token); err != nil {
				log.Warn("forget push registration", "phone", id, "error", err)
			}
		},
		Failed: func(ctx context.Context, id int64, err error) {
			var msg string
			if err != nil {
				msg = err.Error()
			}
			if err := st.SetAppPushError(ctx, id, msg, time.Now()); err != nil {
				log.Warn("record push result", "phone", id, "error", err)
			}
		},
		Cards: func() int {
			cards, _ := st.Devices(context.Background())
			return len(cards)
		},
		Sounds: conf.PushSounds,
		Log:    log,
	}
}
