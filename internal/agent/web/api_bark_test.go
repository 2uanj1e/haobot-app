package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/secret"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

const retypeBarkMessage = "服务器换了：为了防止已保存的设备码被发到别的服务器，请重新填写设备码"

// TestBarkSettingsAPI checks the authenticated routes, update semantics and public fields.
func TestBarkSettingsAPI(t *testing.T) {
	const base = "/api/settings/notify"
	const key = "AbCdEfGh12345678ijklMN"
	const secret = "exampleSecret123"
	e := newTestEnv(t)
	e.login(t)
	put := func(body any) {
		t.Helper()
		var reply map[string]any
		if code := e.call(t, "PUT", base+"/bark", body, &reply); code != 200 {
			t.Fatalf("PUT bark status %d, want 200", code)
		}
		if !reflect.DeepEqual(reply, map[string]any{"ok": true}) {
			t.Fatal("unexpected Bark save response")
		}
	}
	check := func(want map[string]any) {
		t.Helper()
		var raw json.RawMessage
		if code := e.call(t, "GET", base, nil, &raw); code != 200 {
			t.Fatalf("GET notify status %d", code)
		}
		for _, hidden := range []string{key, secret, "12345678" /* short key */} {
			if strings.Contains(string(raw), hidden) {
				t.Fatal("GET notify exposed a credential")
			}
		}
		var got struct{ Bark map[string]any }
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Bark, want) {
			t.Fatal("unexpected public Bark fields or values")
		}
	}

	put(map[string]any{"enabled": true, "key": "https://api.day.app/" + key + "/这里改成你自己的推送内容"})
	want := map[string]any{
		"enabled": true, "openApp": false, "server": "https://api.day.app", "link": "", "hasKey": true, "keyHint": "klMN", "hasSecret": false,
		"callSound": "multiwayinvitation", "smsSound": "", "sounds": []any{
			"alarm", "anticipate", "bell", "birdsong", "bloom", "calypso", "chime", "choo",
			"descent", "electronic", "fanfare", "glass", "gotosleep", "healthnotification", "horn", "ladder",
			"mailsent", "minuet", "multiwayinvitation", "newmail", "newsflash", "noir", "paymentsuccess", "shake",
			"sherwoodforest", "silence", "spell", "suspense", "telegraph", "tiptoes", "typewriters", "update",
		},
	}
	check(want)
	var invalid apiError
	if code := e.call(t, "PUT", base+"/bark", map[string]any{"enabled": true, "secret": "123456789012345"}, &invalid); code != 400 || !strings.Contains(invalid.Error, "16") {
		t.Fatalf("invalid encryption key status %d, want 400 mentioning 16", code)
	}
	check(want)
	link := "https://admin.example.test"
	put(map[string]any{"enabled": true, "server": "https://ignored.example.test", "link": link, "openApp": true,
		"key": "  https://push.example.test/" + key + "/message  ", "secret": "  " + secret + "  "})
	want["openApp"] = true
	want["server"], want["link"], want["hasSecret"] = "https://push.example.test", link, true
	check(want)
	if code := e.call(t, "PUT", base+"/bark", map[string]any{"enabled": true, "key": nil, "secret": nil}, &invalid); code != 422 || invalid.Error != retypeBarkMessage {
		t.Fatalf("reset server with stored key: status %d, want 422 with the retype message", code)
	}
	check(want)
	put(map[string]any{"enabled": true, "server": "https://push.example.test", "key": nil, "secret": nil})
	want["openApp"] = false
	want["link"] = ""
	check(want)
	put(map[string]any{"enabled": true, "key": "  12345678  "})
	want["server"], want["keyHint"] = notify.DefaultBarkServer, ""
	check(want)
	put(map[string]any{"enabled": false, "key": "", "secret": ""})
	want["enabled"], want["hasKey"], want["hasSecret"] = false, false, false
	check(want)

	hook := map[string]any{"enabled": true, "url": "https://open.feishu.cn/open-apis/bot/v2/hook/example"}
	if code := e.call(t, "PUT", base+"/feishu", hook, nil); code != 200 {
		t.Fatalf("PUT feishu status %d", code)
	}
	if code := e.call(t, "PUT", base+"/nosuch", hook, nil); code != 404 {
		t.Fatalf("PUT nosuch status %d", code)
	}
	empty := newTestEnv(t)
	empty.login(t)
	if code := empty.call(t, "POST", base+"/bark/test", nil, nil); code != 400 {
		t.Fatalf("test without a stored key status %d", code)
	}
}

func barkTestRoutes(t *testing.T, client *http.Client, hidden ...string) (*Server, func(method, suffix, body string, status int) json.RawMessage) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "bark.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secret.Load(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{Deps: Deps{Store: st, Settings: settings.New(st, box), Log: log,
		Devices:  service.NewManager(service.Options{}, nil, "sim", st, log),
		Notifier: &notify.Notifier{Bark: notify.Bark{Client: client}},
	}}
	mux := http.NewServeMux()
	s.routeNotify(func(pattern string, handler http.HandlerFunc) { mux.HandleFunc(pattern, handler) })
	call := func(method, suffix, body string, status int) json.RawMessage {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/api/settings/notify/bark"+suffix, strings.NewReader(body))
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s bark%s status %d, want %d", method, suffix, w.Code, status)
		}
		for _, credential := range hidden {
			if strings.Contains(w.Body.String(), credential) {
				t.Fatal("Bark response exposed a credential")
			}
		}
		return w.Body.Bytes()
	}
	return s, call
}

type barkRecordingTransport struct {
	requests [][2]string // host, device key
	last     map[string]string
}

func (tr *barkRecordingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	var payload map[string]string
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		return nil, err
	}
	tr.requests = append(tr.requests, [2]string{r.URL.Host, payload["device_key"]})
	tr.last = payload
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":200}`))}, nil
}

func TestBarkSoundSettings(t *testing.T) {
	s, call := barkTestRoutes(t, nil)
	if err := s.Store.SetSetting(t.Context(), "notify.bark", `{"openApp":true}`); err != nil {
		t.Fatal(err)
	}
	check := func(ring, sms string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.writeNotify(w, httptest.NewRequest("GET", "/api/settings/notify", nil))
		var result notifyJSON
		if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != 200 || err != nil {
			t.Fatalf("GET notify: %d, %v", w.Code, err)
		}
		b := result.Bark
		if b.CallSound != ring || b.SMSSound != sms || len(b.Sounds) != 32 || !slices.Equal(b.Sounds, notify.BarkSounds) {
			t.Fatalf("got sounds %q/%q and %d options, want %q/%q and 32", b.CallSound, b.SMSSound, len(b.Sounds), ring, sms)
		}
	}
	check("multiwayinvitation", "")
	call("PUT", "", `{"callSound":"bell","smsSound":"alarm"}`, 200)
	call("PUT", "", `{"openApp":true}`, 200) // Older clients omit both.
	check("bell", "alarm")
	call("PUT", "", `{"smsSound":"silence"}`, 200)
	check("bell", "silence")
	for _, body := range []string{`{"callSound":"Bell","smsSound":""}`, `{"smsSound":"other"}`, `{"smsSound":null}`} {
		call("PUT", "", body, 400)
		check("bell", "silence")
	}
	call("PUT", "", `{"callSound":""}`, 200)
	check("multiwayinvitation", "silence")
	call("PUT", "", `{"smsSound":""}`, 200)
	check("multiwayinvitation", "")
}

func TestBarkSoundPreview(t *testing.T) {
	tr := &barkRecordingTransport{}
	s, call := barkTestRoutes(t, &http.Client{Transport: tr})
	call("POST", "/test", `{"sound":"bell"}`, 400)
	call("PUT", "", `{"key":"stored","callSound":"alarm","smsSound":"chime"}`, 200)
	for _, body := range []string{`{"sound":"bad"}`, `{"sound":null}`, `{"sound":1}`, `{"sound":"bell","call":"yes"}`, `{`} {
		call("POST", "/test", body, 400)
	}
	if len(tr.requests) != 0 {
		t.Fatal("invalid previews sent notifications")
	}
	for _, tc := range []struct{ body, title, sound, call, level string }{
		{`{"sound":"bell","call":true}`, "铃声试听：bell", "bell", "1", "timeSensitive"},
		{`{"sound":"glass","call":false}`, "铃声试听：glass", "glass", "", ""},
		{`{"sound":""}`, "铃声试听：Bark 默认", "", "", ""},
		{"", "✅ 号小助测试消息", "", "", ""},
	} {
		call("POST", "/test", tc.body, 200)
		p := tr.last
		if p["title"] != tc.title || p["device_key"] != "stored" {
			t.Fatalf("wrong preview title or destination for %s", tc.body)
		}
		for field, want := range map[string]string{"sound": tc.sound, "call": tc.call, "level": tc.level} {
			if got, ok := p[field]; got != want || ok != (want != "") {
				t.Errorf("%s: %s = %q, present %t, want %q", tc.body, field, got, ok, want)
			}
		}
	}
	cfg, err := s.Settings.Notify(t.Context())
	if err != nil || cfg.Bark.CallSound != "alarm" || cfg.Bark.SMSSound != "chime" {
		t.Fatal("preview changed the stored sounds")
	}
}

func TestPhoneBarkSounds(t *testing.T) {
	tr := &barkRecordingTransport{}
	s, call := barkTestRoutes(t, &http.Client{Transport: tr})
	call("PUT", "", `{"enabled":true,"key":"stored","secret":"exampleSecret123","server":"https://push.example.test","openApp":true}`, 200)
	if err := s.Store.AddAppDevice(t.Context(), "phone", hashToken("test-phone"), time.Now()); err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	phone := func(method, suffix, body string, status int) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/settings/notify/bark"+suffix, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test-phone")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s bark%s status %d, want %d", method, suffix, w.Code, status)
		}
	}
	phone("PUT", "", `{"callSound":"bell","smsSound":"glass"}`, 200)
	for _, extra := range []string{`"key":"other"`, `"secret":""`, `"enabled":false`, `"server":"https://other.test"`, `"link":""`, `"openApp":false`} {
		phone("PUT", "", `{"smsSound":"chime",`+extra+`}`, 400)
	}
	phone("POST", "/test", `{"sound":"horn","call":true,"key":"other","secret":""}`, 200)
	if len(tr.requests) != 1 || tr.requests[0] != [2]string{"push.example.test", "stored"} ||
		tr.last["ciphertext"] == "" || tr.last["title"] != "" || tr.last["sound"] != "horn" || tr.last["call"] != "1" || tr.last["level"] != "timeSensitive" {
		t.Fatal("phone preview did not use the saved encrypted destination and ringing options")
	}
	cfg, err := s.Settings.Notify(t.Context())
	if err != nil || !cfg.Bark.Enabled || !cfg.Bark.OpenApp || cfg.Bark.CallSound != "bell" || cfg.Bark.SMSSound != "glass" {
		t.Fatal("phone update did not preserve the channel settings or selected sounds")
	}
}

func TestBarkStoredKeyNeverSentToAnotherServer(t *testing.T) {
	const first = "first-device-key"
	const second = "second-device-key"
	transport := &barkRecordingTransport{}
	_, call := barkTestRoutes(t, &http.Client{Transport: transport}, first, second)
	call("PUT", "", `{"enabled":true,"server":"https://push-a.example.test","key":"`+first+`"}`, 200)
	raw := call("PUT", "", `{"enabled":true,"server":"https://push-b.example.test"}`, 422)
	var reply apiError
	if err := json.Unmarshal(raw, &reply); err != nil || reply.Error != retypeBarkMessage {
		t.Fatal("rejection did not carry the retype message")
	}
	call("POST", "/test", "", 200)
	want := [][2]string{{"push-a.example.test", first}}
	if !slices.Equal(transport.requests, want) {
		t.Fatal("expected one push to the original host with its stored key")
	}
	call("PUT", "", `{"enabled":true,"server":"https://push-b.example.test","key":"`+second+`"}`, 200)
	call("POST", "/test", "", 200)
	want = append(want, [2]string{"push-b.example.test", second})
	if !slices.Equal(transport.requests, want) {
		t.Fatal("expected the second host to receive only its newly entered key")
	}
}

// TestBarkTestDelivery checks a stored test send and redaction on a local server's rejection.
func TestBarkTestDelivery(t *testing.T) {
	const key, encryptionKey = "stored-device-key", "exampleSecret123"
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var fields map[string]string
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			t.Error(err)
		}
		if r.Method != "POST" || r.URL.Path != "/push" || fields["device_key"] != key {
			t.Error("unexpected Bark destination or device")
		}
		if fields["ciphertext"] != "" {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]any{"code": 400, "message": "rejected " + key + " " + encryptionKey})
			return
		}
		if fields["body"] != notify.TestNote(notify.KindBark).Body {
			t.Error("did not receive a Bark test note")
		}
		io.WriteString(w, `{"code":200}`)
	}))
	t.Cleanup(upstream.Close)
	s, call := barkTestRoutes(t, upstream.Client(), key, encryptionKey)
	call("PUT", "", `{"server":"`+upstream.URL+`","key":"`+key+`"}`, 200)
	raw := call("POST", "/test", `{"key":"unsaved-device"}`, 200)
	var reply map[string]int64
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	if latency, ok := reply["latencyMs"]; !ok || latency < 0 || len(reply) != 1 {
		t.Fatal("expected test latency in milliseconds")
	}
	call("PUT", "", `{"server":"`+upstream.URL+`","secret":"`+encryptionKey+`"}`, 200)
	call("POST", "/test", "", 502)
	events, err := s.Store.RecentEvents(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if strings.Contains(event.Text, key) || strings.Contains(event.Text, encryptionKey) {
			t.Fatal("activity log exposed a credential")
		}
	}
}

// TestSystemRingtone: the app can choose the iPhone's own ringtone; the
// settings keep it, and a Bark preview rings with Bark's default.
func TestSystemRingtone(t *testing.T) {
	tr := &barkRecordingTransport{}
	s, call := barkTestRoutes(t, &http.Client{Transport: tr})
	call("PUT", "", `{"enabled":true,"key":"stored","callSound":"system"}`, 200)
	if raw := call("PUT", "", `{"enabled":true,"smsSound":"system"}`, 400); !strings.Contains(string(raw), "短信铃声") {
		t.Fatalf("message sound refused for %s", raw)
	}
	cfg, err := s.Settings.Notify(t.Context())
	if err != nil || cfg.Bark.CallSound != notify.CallSoundSystem || toBarkJSON(cfg.Bark).CallSound != notify.CallSoundSystem {
		t.Fatalf("stored %q, shown %q", cfg.Bark.CallSound, toBarkJSON(cfg.Bark).CallSound)
	}
	call("POST", "/test", `{"sound":"system","call":true}`, 200)
	if tr.last["sound"] != notify.DefaultBarkCallSound {
		t.Fatalf("preview rang %q", tr.last["sound"])
	}
	call("POST", "/test", `{"sound":"system"}`, 400)
}
