package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openPushStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "push.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func addPushPhone(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	ctx := t.Context()
	if err := s.AddAppDevice(ctx, name, "hash-"+name, time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	devices, err := s.AppDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		if d.Name == name {
			return d.ID
		}
	}
	t.Fatalf("phone %s not found", name)
	return 0
}

var (
	alertA = strings.Repeat("a1", 32)
	voipA  = strings.Repeat("b2", 32)
	alertB = strings.Repeat("c3", 32)
	voipB  = strings.Repeat("d4", 32)
)

func TestAppPush(t *testing.T) {
	ctx := t.Context()
	s := openPushStore(t)
	a, b := addPushPhone(t, s, "甲"), addPushPhone(t, s, "乙")
	now := time.Unix(1800000000, 0)

	if _, found, err := s.AppPushFor(ctx, a); err != nil || found {
		t.Fatalf("before registering: found=%v err=%v", found, err)
	}
	first := AppPush{DeviceID: a, AlertToken: alertA, VoIPToken: voipA, Topic: "app.phonehandoff.ios",
		Env: "development", SealedKey: "sealed-a", UpdatedAt: now}
	if err := s.SaveAppPush(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAppPush(ctx, AppPush{DeviceID: b, AlertToken: alertB, VoIPToken: voipB,
		Topic: "app.phonehandoff.ios", Env: "production", SealedKey: "sealed-b", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.AppPushFor(ctx, a)
	if err != nil || !found {
		t.Fatalf("AppPushFor: found=%v err=%v", found, err)
	}
	first.Name = "甲"
	if got != first {
		t.Fatalf("AppPushFor = %+v, want %+v", got, first)
	}

	// An error shows until the phone registers again.
	failedAt := now.Add(time.Minute)
	if err := s.SetAppPushError(ctx, a, "苹果推送拒绝了请求（BadTopic）", failedAt); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.AppPushFor(ctx, a)
	if got.LastError != "苹果推送拒绝了请求（BadTopic）" || !got.LastErrorAt.Equal(failedAt) {
		t.Fatalf("after SetAppPushError: %q at %v", got.LastError, got.LastErrorAt)
	}
	if err := s.SetAppPushError(ctx, a, "", failedAt); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = s.AppPushFor(ctx, a); got.LastError != "" || !got.LastErrorAt.IsZero() {
		t.Fatalf("clearing the error left %q at %v", got.LastError, got.LastErrorAt)
	}
	if err := s.SetAppPushError(ctx, a, "又失败了", failedAt); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAppPush(ctx, first); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = s.AppPushFor(ctx, a); got.LastError != "" {
		t.Fatal("registering again kept the old error")
	}

	// A token is cleared only while it is still the one that failed.
	if err := s.ForgetAppPushToken(ctx, a, true, voipB); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = s.AppPushFor(ctx, a); got.VoIPToken != voipA {
		t.Fatal("forgetting another phone's token cleared this one")
	}
	if err := s.ForgetAppPushToken(ctx, a, true, voipA); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = s.AppPushFor(ctx, a); got.VoIPToken != "" || got.AlertToken != alertA {
		t.Fatalf("after forgetting the call token: voip=%q alert=%q", got.VoIPToken, got.AlertToken)
	}
	if err := s.ForgetAppPushToken(ctx, a, false, alertA); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = s.AppPushFor(ctx, a); got.AlertToken != "" {
		t.Fatal("the notification token was not forgotten")
	}

	all, err := s.AppPushes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].DeviceID != a || all[1].DeviceID != b || all[1].Name != "乙" {
		t.Fatalf("AppPushes = %+v", all)
	}
}

// TestRepairedPhoneReplacesItsOldRegistration: scanning a new code adds a new
// phone record, but the app keeps its push tokens. The old record must stop
// receiving pushes, or every notification would arrive twice.
func TestRepairedPhoneReplacesItsOldRegistration(t *testing.T) {
	ctx := t.Context()
	s := openPushStore(t)
	old, fresh, other := addPushPhone(t, s, "旧"), addPushPhone(t, s, "新"), addPushPhone(t, s, "别人")
	save := func(id int64, alert, voip string) {
		t.Helper()
		if err := s.SaveAppPush(ctx, AppPush{DeviceID: id, AlertToken: alert, VoIPToken: voip,
			Topic: "app.phonehandoff.ios", Env: "production", SealedKey: "k", UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	save(old, alertA, voipA)
	save(other, alertB, voipB)
	save(fresh, alertA, "")
	if _, found, _ := s.AppPushFor(ctx, old); found {
		t.Fatal("the old registration with the same notification token survived")
	}
	save(old, "", voipB)
	if _, found, _ := s.AppPushFor(ctx, other); found {
		t.Fatal("the registration with the same call token survived")
	}
	if _, found, _ := s.AppPushFor(ctx, fresh); !found {
		t.Fatal("an unrelated registration was removed")
	}
}

func TestAppPushNeedsPhone(t *testing.T) {
	ctx := t.Context()
	s := openPushStore(t)
	err := s.SaveAppPush(ctx, AppPush{DeviceID: 99, AlertToken: alertA, Topic: "t", Env: "production", SealedKey: "k"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("registering for a missing phone: %v, want ErrNotFound", err)
	}
	id := addPushPhone(t, s, "甲")
	if err := s.SaveAppPush(ctx, AppPush{DeviceID: id, AlertToken: alertA, Topic: "t", Env: "production", SealedKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteAppDeviceReturningName(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := s.AppPushFor(ctx, id); found {
		t.Fatal("removing the phone kept its push registration")
	}
	all, err := s.AppPushes(ctx)
	if err != nil || len(all) != 0 {
		t.Fatalf("AppPushes after removal = %v, %v", all, err)
	}
}
