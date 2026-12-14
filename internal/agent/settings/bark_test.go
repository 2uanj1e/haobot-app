package settings

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/secret"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestBarkKeyStaysWithItsServer(t *testing.T) {
	ctx := t.Context()
	s, st := open(t)
	key := "stored-device-key"
	a := notify.BarkConfig{Enabled: true, Server: "https://push-a.example.test"}
	b := notify.BarkConfig{Enabled: true, Server: "https://push-b.example.test"}
	if err := s.SetBark(ctx, a, &key, nil); err != nil {
		t.Fatal(err)
	}
	check := func(want notify.BarkConfig) {
		t.Helper()
		// Read from disk too, so the cache cannot hide a partial update.
		for _, reader := range []*Settings{s, New(st, s.box)} {
			got, err := reader.Notify(ctx)
			if err != nil || got.Bark != want {
				t.Fatalf("stored Bark settings differ from expected, error = %v", err)
			}
		}
	}
	a.Key = key
	check(a)
	for _, server := range []string{b.Server, ""} {
		if err := s.SetBark(ctx, notify.BarkConfig{Enabled: true, Server: server}, nil, nil); !errors.Is(err, ErrRetypeBarkKey) {
			t.Fatalf("keep key on server %q: got %v, want ErrRetypeBarkKey", server, err)
		}
		check(a)
	}
	same := notify.BarkConfig{Enabled: true, Server: "https://PUSH-A.example.test:8443"}
	if err := s.SetBark(ctx, same, nil, nil); err != nil {
		t.Fatal(err)
	}
	same.Key = key
	check(same)
	if err := s.SetBark(ctx, b, &key, nil); err != nil {
		t.Fatal(err)
	}
	b.Key = key
	check(b)

	fresh, _ := open(t)
	if err := fresh.SetBark(ctx, notify.BarkConfig{Server: b.Server}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := fresh.SetBark(ctx, notify.BarkConfig{Enabled: true}, &key, nil); err != nil {
		t.Fatal(err)
	}
	explicit := notify.BarkConfig{Enabled: true, Server: "https://api.day.app"}
	if err := fresh.SetBark(ctx, explicit, nil, nil); err != nil {
		t.Fatal(err)
	}
	explicit.Key = key
	got, err := fresh.Notify(ctx)
	if err != nil || got.Bark != explicit {
		t.Fatal("explicit default server did not keep the stored key")
	}
}

// TestBarkSealed checks secret storage, partial updates and validation before saving.
func TestBarkSealed(t *testing.T) {
	s, st := open(t)
	ctx := t.Context()
	cfg := notify.BarkConfig{Enabled: true, OpenApp: true, CallSound: "alarm", SMSSound: "bell"}
	key, secret := "example-device-key", "exampleSecret123"
	empty := ""

	check := func(reader *Settings, want notify.BarkConfig, ready bool) {
		t.Helper()
		all, err := reader.Notify(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if all.Bark != want || all.Ready(notify.KindBark) != ready {
			t.Fatal("stored Bark settings or readiness differ from expected")
		}
	}
	raw := func(name string) string {
		t.Helper()
		value, err := st.Setting(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	check(s, notify.BarkConfig{}, false) // Warm the cache before the first save.
	if err := s.SetBark(ctx, cfg, &key, &secret); err != nil {
		t.Fatal(err)
	}
	want := cfg
	want.Key, want.Secret = key, secret
	check(s, want, true)
	for name, plain := range map[string]string{"notify.bark.key": key, "notify.bark.secret": secret} {
		sealed := raw(name)
		opened, err := s.box.Open(sealed)
		if sealed == "" || strings.Contains(sealed, plain) || err != nil || opened != plain {
			t.Fatalf("%s is not sealed with the local box", name)
		}
	}
	var public map[string]any
	if err := json.Unmarshal([]byte(raw("notify.bark")), &public); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(public, map[string]any{
		"enabled": true, "server": "", "link": "", "openApp": true, "callSound": "alarm", "smsSound": "bell",
	}) {
		t.Fatal("unexpected public Bark settings")
	}

	cfg.Link = "https://admin.example.test"
	want.Link = cfg.Link
	if err := s.SetBark(ctx, cfg, nil, nil); err != nil {
		t.Fatal(err)
	}
	check(s, want, true)
	if err := s.SetBark(ctx, cfg, &empty, nil); err == nil || !strings.Contains(err.Error(), "设备码") {
		t.Fatalf("clearing an enabled device key: %v", err)
	}
	check(New(st, s.box), want, true)
	other := notify.BarkConfig{Server: "https://bark.example.test"}
	replacement, invalid := "different-device-key", "123456789012345"
	if err := s.SetBark(ctx, other, &replacement, &invalid); err == nil || !strings.Contains(err.Error(), "16") {
		t.Fatalf("saving a 15-character secret: %v", err)
	}
	check(New(st, s.box), want, true)
	cfg.Enabled = false
	if err := s.SetBark(ctx, cfg, &empty, nil); err != nil {
		t.Fatal(err)
	}
	want.Enabled, want.Key = false, ""
	check(s, want, false)
	if raw("notify.bark.key") != "" {
		t.Fatal("cleared device key still stored")
	}
}

// TestBarkRestoresAfterFailedWrite injects a failure after the credential writes.
func TestBarkRestoresAfterFailedWrite(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "bark.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secret.Load(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	s := New(st, box)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	failWrites := func(on bool) {
		t.Helper()
		for _, op := range []string{"INSERT", "UPDATE"} {
			name := "fail_bark_" + op
			query := "DROP TRIGGER " + name
			if on {
				query = "CREATE TRIGGER " + name + " BEFORE " + op + " ON settings WHEN NEW.key = 'notify.bark' BEGIN SELECT RAISE(ABORT, 'injected Bark write failure'); END"
			}
			if _, err := db.ExecContext(ctx, query); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows := func() [3]string {
		t.Helper()
		var values [3]string
		for i, name := range []string{keyBarkDevice, keyBarkSecret, keyBark} {
			value, err := st.Setting(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			values[i] = value
		}
		return values
	}
	checkConfig := func(want notify.BarkConfig) {
		t.Helper()
		got, err := s.Notify(ctx)
		if err != nil || got.Bark != want {
			t.Error("Notify did not return the expected Bark configuration")
		}
	}
	k1, s1 := "first-device-key", "firstSecret00001"
	k2, s2 := "second-device-key", "secondSecret0002"
	checkFailure := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "injected Bark write failure") {
			t.Fatal("expected the public settings write to fail at the trigger")
		}
		for _, credential := range []string{k1, s1, k2, s2} {
			if strings.Contains(err.Error(), credential) {
				t.Error("write failure exposed a credential")
			}
		}
	}

	old := notify.BarkConfig{Enabled: true, Link: "https://old.example.test"}
	failWrites(true)
	checkFailure(s.SetBark(ctx, old, &k1, &s1))
	if rows() != ([3]string{}) {
		t.Error("failed first save left stored rows")
	}
	checkConfig(notify.BarkConfig{})

	failWrites(false)
	if err := s.SetBark(ctx, old, &k1, &s1); err != nil {
		t.Fatal(err)
	}
	old.Key, old.Secret = k1, s1
	checkConfig(old)
	before := rows()
	next := notify.BarkConfig{Enabled: true, Link: "https://new.example.test"}
	failWrites(true)
	checkFailure(s.SetBark(ctx, next, &k2, &s2))
	if rows() != before {
		t.Error("replacing both credentials changed stored bytes after failure")
	}
	checkConfig(old)
	checkFailure(s.SetBark(ctx, next, nil, &s2))
	if rows() != before {
		t.Error("replacing only the secret changed stored bytes after failure")
	}
	checkConfig(old)

	failWrites(false)
	if err := s.SetBark(ctx, next, &k2, &s2); err != nil {
		t.Fatal(err)
	}
	next.Key, next.Secret = k2, s2
	checkConfig(next)
}
