package settings

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/apns"
	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func testP8(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestAPNsSettings(t *testing.T) {
	ctx := t.Context()
	s, st := open(t)
	if got, err := s.APNs(ctx); err != nil || got.Key != nil || got.TeamID != "" {
		t.Fatalf("before setup: %+v, %v", got, err)
	}
	if err := s.SetAPNs(ctx, "TEAM123456", "KEY1234567", nil); !errors.Is(err, ErrInvalidAPNs) ||
		!strings.Contains(err.Error(), "请上传推送密钥文件") {
		t.Fatalf("setup without a key: %v", err)
	}

	key, p8 := testP8(t)
	if err := s.SetAPNs(ctx, "TEAM123456", "KEY1234567", &p8); err != nil {
		t.Fatal(err)
	}
	for _, reader := range []*Settings{s, New(st, s.box)} {
		got, err := reader.APNs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got.TeamID != "TEAM123456" || got.KeyID != "KEY1234567" || got.Key == nil || !got.Key.Equal(key) {
			t.Fatalf("APNs() = %+v", got)
		}
	}

	// New IDs without a new file keep the key.
	if err := s.SetAPNs(ctx, "TEAM654321", "KEY7654321", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.APNs(ctx); got.TeamID != "TEAM654321" || got.KeyID != "KEY7654321" || !got.Key.Equal(key) {
		t.Fatalf("after changing IDs: %+v", got)
	}

	bad := "not a key"
	for name, tc := range map[string]struct {
		team, keyID string
		p8          *string
		want        string
	}{
		"short team":  {"TEAM12345", "KEY1234567", nil, "团队编号"},
		"lower team":  {"team123456", "KEY1234567", nil, "团队编号"},
		"short keyID": {"TEAM123456", "KEY123", nil, "密钥编号"},
		"bad file":    {"TEAM123456", "KEY1234567", &bad, "读不出推送密钥"},
	} {
		err := s.SetAPNs(ctx, tc.team, tc.keyID, tc.p8)
		if !errors.Is(err, ErrInvalidAPNs) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want ErrInvalidAPNs mentioning %q", name, err, tc.want)
		}
	}
	if got, _ := s.APNs(ctx); got.TeamID != "TEAM654321" || !got.Key.Equal(key) {
		t.Fatal("a rejected change altered the stored settings")
	}

	if err := s.DeleteAPNs(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.APNs(ctx); err != nil || got.Key != nil || got.TeamID != "" || got.KeyID != "" {
		t.Fatalf("after delete: %+v, %v", got, err)
	}
}

// TestSealedAtRest: neither the .p8 nor a phone's content key may be readable
// from the database file.
func TestSealedAtRest(t *testing.T) {
	ctx := t.Context()
	s, st := open(t)
	_, p8 := testP8(t)
	if err := s.SetAPNs(ctx, "TEAM123456", "KEY1234567", &p8); err != nil {
		t.Fatal(err)
	}
	body := strings.Join(strings.Split(strings.TrimSpace(p8), "\n")[1:3], "")
	for _, name := range []string{keyAPNs, keyAPNsKey} {
		raw, err := st.Setting(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(raw, "PRIVATE") || strings.Contains(raw, body) {
			t.Fatalf("setting %s holds the key in clear", name)
		}
	}

	phoneKey := bytes.Repeat([]byte{0x5a}, 32)
	id := addPhone(t, st, "甲")
	if err := s.SavePhonePush(ctx, pushFor(id), phoneKey); err != nil {
		t.Fatal(err)
	}
	row, found, err := st.AppPushFor(ctx, id)
	if err != nil || !found {
		t.Fatalf("registration: found=%v err=%v", found, err)
	}
	if row.SealedKey == "" || strings.Contains(row.SealedKey, base64.StdEncoding.EncodeToString(phoneKey)) ||
		strings.Contains(row.SealedKey, strings.Repeat("Z", 32)) {
		t.Fatalf("the phone's key is stored in clear: %q", row.SealedKey)
	}
}

func addPhone(t *testing.T, st *store.Store, name string) int64 {
	t.Helper()
	ctx := t.Context()
	if err := st.AddAppDevice(ctx, name, "hash-"+name, time.Now()); err != nil {
		t.Fatal(err)
	}
	devices, err := st.AppDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		if d.Name == name {
			return d.ID
		}
	}
	t.Fatalf("phone %s missing", name)
	return 0
}

func pushFor(id int64) store.AppPush {
	return store.AppPush{DeviceID: id, AlertToken: strings.Repeat("ab", 32), VoIPToken: strings.Repeat("cd", 32),
		Topic: "app.phonehandoff.ios", Env: "development", UpdatedAt: time.Unix(1800000000, 0)}
}

func TestPhonePushes(t *testing.T) {
	ctx := t.Context()
	s, st := open(t)
	a, b := addPhone(t, st, "甲"), addPhone(t, st, "乙")
	keyA, keyB := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	if err := s.SavePhonePush(ctx, pushFor(a), keyA); err != nil {
		t.Fatal(err)
	}
	pb := pushFor(b)
	pb.AlertToken, pb.VoIPToken, pb.Env = strings.Repeat("ef", 32), "", "production"
	if err := s.SavePhonePush(ctx, pb, keyB); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePhonePush(ctx, pushFor(a), make([]byte, 16)); err == nil {
		t.Fatal("a 16-byte content key was accepted")
	}

	phones, err := s.PhonePushes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(phones) != 2 {
		t.Fatalf("PhonePushes returned %d phones", len(phones))
	}
	if p := phones[0]; p.ID != a || p.Name != "甲" || p.Env != apns.Development || p.Topic != "app.phonehandoff.ios" ||
		p.AlertToken != strings.Repeat("ab", 32) || p.VoIPToken != strings.Repeat("cd", 32) || !bytes.Equal(p.Key, keyA) {
		t.Fatalf("phone 甲 = %+v", p)
	}
	if p := phones[1]; p.ID != b || p.Env != apns.Production || p.VoIPToken != "" || !bytes.Equal(p.Key, keyB) {
		t.Fatalf("phone 乙 = %+v", p)
	}

	// A registration whose key cannot be opened is skipped and flagged for the owner.
	row, _, _ := st.AppPushFor(ctx, b)
	row.SealedKey = "not-sealed"
	if err := st.SaveAppPush(ctx, row); err != nil {
		t.Fatal(err)
	}
	phones, err = s.PhonePushes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(phones) != 1 || phones[0].ID != a {
		t.Fatalf("PhonePushes with a damaged registration = %+v", phones)
	}
	if row, _, _ = st.AppPushFor(ctx, b); !strings.Contains(row.LastError, "重新打开") {
		t.Fatalf("damaged registration error = %q", row.LastError)
	}
}

// TestAPNsInNotify: the notification setup knows at once whether Apple
// pushes can go out, and in what form the sender takes the key.
func TestAPNsInNotify(t *testing.T) {
	ctx := t.Context()
	s, _ := open(t)
	configured := func() bool {
		t.Helper()
		cfg, err := s.Notify(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Apple.Configured
	}
	if configured() {
		t.Fatal("configured before a key was uploaded")
	}
	if _, ok, err := s.AppleCredentials(ctx); ok || err != nil {
		t.Fatalf("credentials before setup: %v, %v", ok, err)
	}
	key, p8 := testP8(t)
	if err := s.SetAPNs(ctx, "TEAM123456", "KEY1234567", &p8); err != nil {
		t.Fatal(err)
	}
	if !configured() {
		t.Fatal("not configured after upload")
	}
	cred, ok, err := s.AppleCredentials(ctx)
	if err != nil || !ok || cred.TeamID != "TEAM123456" || cred.KeyID != "KEY1234567" || !cred.Key.Equal(key) {
		t.Fatalf("credentials = %+v, %v, %v", cred, ok, err)
	}
	if err := s.DeleteAPNs(ctx); err != nil {
		t.Fatal(err)
	}
	if configured() {
		t.Fatal("still configured after delete")
	}
}

func TestPushSounds(t *testing.T) {
	ctx := t.Context()
	s, _ := open(t)
	if call, sms := s.PushSounds(ctx); call != "" || sms != "" {
		t.Fatalf("defaults = %q, %q", call, sms)
	}
	call, sms := notify.CallSoundSystem, "glass"
	if err := s.UpdateBark(ctx, BarkUpdate{CallSound: &call, SMSSound: &sms}); err != nil {
		t.Fatal(err)
	}
	if gotCall, gotSMS := s.PushSounds(ctx); gotCall != call || gotSMS != sms {
		t.Fatalf("sounds = %q, %q", gotCall, gotSMS)
	}
}
