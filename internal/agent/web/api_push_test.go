package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/apns"
	"github.com/f0rmatting/haobot/internal/agent/notify"
)

func testPushKey(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// phoneJSON sends a JSON request the way the app does: a bearer token, no cookie.
func phoneJSON(t *testing.T, e *testEnv, method, path, token string, body, out any) int {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, e.ts.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

func pairedPhoneID(t *testing.T, e *testEnv, name string) int64 {
	t.Helper()
	devices, err := e.store.AppDevices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		if d.Name == name {
			return d.ID
		}
	}
	t.Fatalf("phone %s not paired", name)
	return 0
}

type pushRegistration struct {
	AlertToken  string `json:"alertToken"`
	VoIPToken   string `json:"voipToken"`
	Topic       string `json:"topic"`
	Environment string `json:"environment"`
	Key         string `json:"key"`
}

func validRegistration(seed byte) pushRegistration {
	return pushRegistration{
		AlertToken:  strings.Repeat(string("0123456789abcdef"[seed%16]), 64),
		VoIPToken:   strings.Repeat(string("fedcba9876543210"[seed%16]), 64),
		Topic:       "app.phonehandoff.ios",
		Environment: "development",
		Key:         base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{seed}, 32)),
	}
}

func TestRegisterPush(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	token := claimTestPhone(t, e, startTestPairing(t, e), "甲")
	id := pairedPhoneID(t, e, "甲")

	reg := validRegistration(1)
	reg.AlertToken = strings.ToUpper(reg.AlertToken)
	if status := phoneJSON(t, e, "PUT", "/api/app/push", token, reg, nil); status != 200 {
		t.Fatalf("register: HTTP %d", status)
	}
	got, found, err := e.store.AppPushFor(t.Context(), id)
	if err != nil || !found {
		t.Fatalf("registration not stored: found=%v err=%v", found, err)
	}
	if got.AlertToken != strings.ToLower(reg.AlertToken) || got.VoIPToken != reg.VoIPToken ||
		got.Topic != reg.Topic || got.Env != "development" {
		t.Fatalf("stored %+v", got)
	}

	var refused apiError
	if status := e.call(t, "PUT", "/api/app/push", validRegistration(2), &refused); status != 403 ||
		refused.Error != "只有手机能登记推送" {
		t.Fatalf("browser registration: HTTP %d %q", status, refused.Error)
	}

	for name, tc := range map[string]struct {
		edit func(*pushRegistration)
		want string
	}{
		"no tokens":     {func(r *pushRegistration) { r.AlertToken, r.VoIPToken = "", "" }, "缺少推送登记"},
		"not hex":       {func(r *pushRegistration) { r.AlertToken = strings.Repeat("zz", 32) }, "推送登记格式不对"},
		"short":         {func(r *pushRegistration) { r.VoIPToken = strings.Repeat("ab", 31) }, "推送登记格式不对"},
		"too long":      {func(r *pushRegistration) { r.VoIPToken = strings.Repeat("ab", 101) }, "推送登记格式不对"},
		"voip topic":    {func(r *pushRegistration) { r.Topic = "app.phonehandoff.ios.voip" }, "App 标识不对"},
		"path topic":    {func(r *pushRegistration) { r.Topic = "app/phonehandoff" }, "App 标识不对"},
		"environment":   {func(r *pushRegistration) { r.Environment = "staging" }, "推送环境"},
		"short key":     {func(r *pushRegistration) { r.Key = base64.StdEncoding.EncodeToString(make([]byte, 16)) }, "32 字节"},
		"key not b64":   {func(r *pushRegistration) { r.Key = "!!!" }, "32 字节"},
		"missing topic": {func(r *pushRegistration) { r.Topic = "" }, "App 标识不对"},
	} {
		reg := validRegistration(3)
		tc.edit(&reg)
		var res apiError
		status := phoneJSON(t, e, "PUT", "/api/app/push", token, reg, &res)
		if status != http.StatusUnprocessableEntity || !strings.Contains(res.Error, tc.want) {
			t.Errorf("%s: HTTP %d %q, want 422 mentioning %q", name, status, res.Error, tc.want)
		}
	}
	if got2, _, _ := e.store.AppPushFor(t.Context(), id); got2.AlertToken != got.AlertToken {
		t.Fatal("a rejected registration replaced the stored one")
	}
}

type pushStatus struct {
	Configured  bool       `json:"configured"`
	Registered  bool       `json:"registered"`
	LastError   string     `json:"lastError"`
	LastErrorAt *time.Time `json:"lastErrorAt"`
}

func TestPushStatus(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	token := claimTestPhone(t, e, startTestPairing(t, e), "甲")
	id := pairedPhoneID(t, e, "甲")

	var status pushStatus
	if code := phoneJSON(t, e, "GET", "/api/app/push", token, nil, &status); code != 200 {
		t.Fatalf("status: HTTP %d", code)
	}
	if status != (pushStatus{}) {
		t.Fatalf("fresh status = %+v", status)
	}
	if code := e.call(t, "PUT", "/api/settings/apns", map[string]string{
		"teamId": "TEAM123456", "keyId": "KEY1234567", "key": testPushKey(t)}, nil); code != 200 {
		t.Fatalf("set key: HTTP %d", code)
	}
	if code := phoneJSON(t, e, "PUT", "/api/app/push", token, validRegistration(1), nil); code != 200 {
		t.Fatalf("register: HTTP %d", code)
	}
	phoneJSON(t, e, "GET", "/api/app/push", token, nil, &status)
	if !status.Configured || !status.Registered || status.LastError != "" || status.LastErrorAt != nil {
		t.Fatalf("registered status = %+v", status)
	}
	at := time.Unix(1800000000, 0)
	if err := e.store.SetAppPushError(t.Context(), id, "苹果推送拒绝了请求（BadTopic）", at); err != nil {
		t.Fatal(err)
	}
	phoneJSON(t, e, "GET", "/api/app/push", token, nil, &status)
	if status.LastError != "苹果推送拒绝了请求（BadTopic）" || status.LastErrorAt == nil || !status.LastErrorAt.Equal(at) {
		t.Fatalf("status after a failure = %+v", status)
	}
	var refused apiError
	if code := e.call(t, "GET", "/api/app/push", nil, &refused); code != 403 {
		t.Fatalf("browser status: HTTP %d", code)
	}
}

func TestUnpairForgetsPush(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	first := claimTestPhone(t, e, startTestPairing(t, e), "甲")
	second := claimTestPhone(t, e, startTestPairing(t, e), "乙")
	a, b := pairedPhoneID(t, e, "甲"), pairedPhoneID(t, e, "乙")
	for i, token := range []string{first, second} {
		if code := phoneJSON(t, e, "PUT", "/api/app/push", token, validRegistration(byte(i+1)), nil); code != 200 {
			t.Fatalf("register %d: HTTP %d", i, code)
		}
	}
	if code := e.call(t, "DELETE", "/api/app/devices/"+itoa(a), nil, nil); code != 200 {
		t.Fatalf("remove: HTTP %d", code)
	}
	if _, found, _ := e.store.AppPushFor(t.Context(), a); found {
		t.Fatal("a phone removed on the web page kept its push registration")
	}
	if code := phoneJSON(t, e, "POST", "/api/app/unpair", second, map[string]string{}, nil); code != 200 {
		t.Fatalf("unpair: HTTP %d", code)
	}
	if _, found, _ := e.store.AppPushFor(t.Context(), b); found {
		t.Fatal("a phone that signed out kept its push registration")
	}
}

type apnsSettings struct {
	Configured bool   `json:"configured"`
	TeamID     string `json:"teamId"`
	KeyID      string `json:"keyId"`
	Phones     []struct {
		ID          int64      `json:"id"`
		Name        string     `json:"name"`
		Registered  bool       `json:"registered"`
		Environment string     `json:"environment"`
		LastError   string     `json:"lastError"`
		LastErrorAt *time.Time `json:"lastErrorAt"`
	} `json:"phones"`
}

func TestAPNsSettingsAPI(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	token := claimTestPhone(t, e, startTestPairing(t, e), "甲")
	id := pairedPhoneID(t, e, "甲")

	var cfg apnsSettings
	if code := e.call(t, "GET", "/api/settings/apns", nil, &cfg); code != 200 {
		t.Fatalf("get: HTTP %d", code)
	}
	if cfg.Configured || len(cfg.Phones) != 1 || cfg.Phones[0].ID != id || cfg.Phones[0].Name != "甲" || cfg.Phones[0].Registered {
		t.Fatalf("fresh settings = %+v", cfg)
	}

	var refused apiError
	if code := e.call(t, "PUT", "/api/settings/apns", map[string]string{"teamId": "TEAM123456", "keyId": "KEY1234567"}, &refused); code != 422 ||
		!strings.Contains(refused.Error, "请上传推送密钥文件") {
		t.Fatalf("save without a file: HTTP %d %q", code, refused.Error)
	}
	if code := e.call(t, "PUT", "/api/settings/apns", map[string]string{"teamId": "team", "keyId": "KEY1234567", "key": testPushKey(t)}, &refused); code != 422 ||
		!strings.Contains(refused.Error, "团队编号") {
		t.Fatalf("bad team: HTTP %d %q", code, refused.Error)
	}

	p8 := testPushKey(t)
	var raw json.RawMessage
	if code := e.call(t, "PUT", "/api/settings/apns", map[string]string{"teamId": "TEAM123456", "keyId": "KEY1234567", "key": p8}, &raw); code != 200 {
		t.Fatalf("save: HTTP %d", code)
	}
	body := strings.Split(strings.TrimSpace(p8), "\n")[1]
	check := func(raw json.RawMessage) apnsSettings {
		t.Helper()
		if text := string(raw); strings.Contains(text, "PRIVATE") || strings.Contains(text, body) {
			t.Fatalf("the answer contains the key: %s", text)
		}
		var got apnsSettings
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if cfg = check(raw); !cfg.Configured || cfg.TeamID != "TEAM123456" || cfg.KeyID != "KEY1234567" {
		t.Fatalf("after save = %+v", cfg)
	}
	appleOn := func() bool {
		t.Helper()
		var n struct {
			Apple struct {
				Configured bool `json:"configured"`
			} `json:"apple"`
		}
		if code := e.call(t, "GET", "/api/settings/notify", nil, &n); code != 200 {
			t.Fatalf("notify settings: HTTP %d", code)
		}
		return n.Apple.Configured
	}
	if !appleOn() {
		t.Fatal("the channel list does not show Apple as set up")
	}

	if code := phoneJSON(t, e, "PUT", "/api/app/push", token, validRegistration(1), nil); code != 200 {
		t.Fatalf("register: HTTP %d", code)
	}
	at := time.Unix(1800000000, 0)
	if err := e.store.SetAppPushError(t.Context(), id, "这台手机的推送登记已失效（Unregistered）", at); err != nil {
		t.Fatal(err)
	}
	e.call(t, "GET", "/api/settings/apns", nil, &raw)
	cfg = check(raw)
	if p := cfg.Phones[0]; !p.Registered || p.Environment != "development" || !strings.Contains(p.LastError, "Unregistered") ||
		p.LastErrorAt == nil || !p.LastErrorAt.Equal(at) {
		t.Fatalf("phone row = %+v", p)
	}

	if code := e.call(t, "PUT", "/api/settings/apns", map[string]string{"teamId": "TEAM123456", "keyId": "KEY7654321"}, &raw); code != 200 {
		t.Fatalf("change key ID: HTTP %d", code)
	}
	if cfg = check(raw); !cfg.Configured || cfg.KeyID != "KEY7654321" {
		t.Fatalf("after changing the key ID = %+v", cfg)
	}

	for _, route := range []string{"GET /api/settings/apns", "PUT /api/settings/apns", "DELETE /api/settings/apns", "POST /api/settings/apns/test"} {
		if code, _ := appCall(t, e.ts.Client(), e.ts.URL, route, "Bearer "+token); code != 403 {
			t.Errorf("phone %s: HTTP %d, want 403", route, code)
		}
	}

	if code := e.call(t, "DELETE", "/api/settings/apns", nil, &raw); code != 200 {
		t.Fatalf("delete: HTTP %d", code)
	}
	if cfg = check(raw); cfg.Configured || cfg.TeamID != "" || !cfg.Phones[0].Registered {
		t.Fatalf("after delete = %+v", cfg)
	}
	if appleOn() {
		t.Fatal("the channel list still shows Apple after delete")
	}
}

type pushSenderFunc func(apns.Push) error

func (f pushSenderFunc) Send(_ context.Context, _ apns.Credentials, p apns.Push) error { return f(p) }

func TestAPNsTestButton(t *testing.T) {
	phone := func(id int64, name, token string) notify.ApplePhone {
		return notify.ApplePhone{ID: id, Name: name, AlertToken: strings.Repeat(token, 64), Topic: "com.example.handoff",
			Env: apns.Development, Key: make([]byte, 32)}
	}
	phones := []notify.ApplePhone{phone(1, "甲", "a"), phone(2, "乙", "b")}
	configured := false
	apple := &notify.Apple{
		Client: pushSenderFunc(func(p apns.Push) error {
			if p.Token == phones[1].AlertToken {
				return &apns.Error{Status: 400, Reason: "BadTopic"}
			}
			return nil
		}),
		Credentials: func(context.Context) (apns.Credentials, bool, error) {
			return apns.Credentials{TeamID: "TEAM123456", KeyID: "KEY1234567"}, configured, nil
		},
		Phones: func(context.Context) ([]notify.ApplePhone, error) { return phones, nil },
	}
	s := &Server{Deps: Deps{Log: slog.New(slog.DiscardHandler), Notifier: &notify.Notifier{Apple: apple}}}
	mux := http.NewServeMux()
	s.routePush(func(pattern string, handler http.HandlerFunc) { mux.HandleFunc(pattern, handler) })
	press := func(status int, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/settings/apns/test", nil))
		if w.Code != status {
			t.Fatalf("HTTP %d, want %d: %s", w.Code, status, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}

	var refused apiError
	if press(400, &refused); !strings.Contains(refused.Error, "请先保存苹果推送密钥") {
		t.Fatalf("without a key: %q", refused.Error)
	}

	configured = true
	var got struct {
		Sent   int `json:"sent"`
		Failed []struct {
			Name  string `json:"name"`
			Error string `json:"error"`
		} `json:"failed"`
	}
	if press(200, &got); got.Sent != 1 || len(got.Failed) != 1 || got.Failed[0].Name != "乙" || !strings.Contains(got.Failed[0].Error, "BadTopic") {
		t.Fatalf("answer = %+v", got)
	}

	phones = nil
	if press(400, &refused); !strings.Contains(refused.Error, "还没有手机登记推送") {
		t.Fatalf("without phones: %q", refused.Error)
	}
}
