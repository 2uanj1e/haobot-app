package main

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/secret"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// TestApplePushWiring: what Apple reports back lands on the phone's
// registration, as the settings page shows it.
func TestApplePushWiring(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	st, err := store.Open(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secret.Load(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	conf := settings.New(st, box)
	if err := st.AddAppDevice(ctx, "甲", "hash", time.Now()); err != nil {
		t.Fatal(err)
	}
	phones, err := st.AppDevices(ctx)
	if err != nil || len(phones) != 1 {
		t.Fatal(phones, err)
	}
	id := phones[0].ID
	voip := strings.Repeat("b1", 32)
	if err := conf.SavePhonePush(ctx, store.AppPush{DeviceID: id, AlertToken: strings.Repeat("a1", 32), VoIPToken: voip,
		Topic: "com.example.handoff", Env: "development"}, bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	a := applePush(conf, st, slog.New(slog.DiscardHandler))
	if _, ok, err := a.Credentials(ctx); ok || err != nil {
		t.Fatalf("credentials without a key: %v, %v", ok, err)
	}
	if got, err := a.Phones(ctx); err != nil || len(got) != 1 || got[0].VoIPToken != voip || len(got[0].Key) != 32 {
		t.Fatalf("phones = %+v, %v", got, err)
	}
	if a.Cards() != 0 {
		t.Fatalf("%d cards", a.Cards())
	}

	a.Failed(ctx, id, errors.New("苹果推送服务器暂时不可用（ServiceUnavailable）"))
	if p, _, _ := st.AppPushFor(ctx, id); !strings.Contains(p.LastError, "ServiceUnavailable") || p.LastErrorAt.IsZero() {
		t.Fatalf("failure not recorded: %+v", p)
	}
	a.Failed(ctx, id, nil)
	if p, _, _ := st.AppPushFor(ctx, id); p.LastError != "" {
		t.Fatalf("success did not clear %q", p.LastError)
	}
	a.Forget(ctx, id, true, voip)
	if p, _, _ := st.AppPushFor(ctx, id); p.VoIPToken != "" || p.AlertToken == "" {
		t.Fatalf("after forgetting the call registration: %+v", p)
	}
}
