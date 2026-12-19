package notify

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

const (
	barkTestKey    = "AbCdEfGh12345678ijklMN"
	barkTestSecret = "1234567890123456"
	barkTestLink   = "https://h.example.com:8443"
	barkTestSMS    = "【银行】验证码 654321，5 分钟内有效"
)

// TestParseBarkTarget checks bare keys and the example URLs copied from the app.
func TestParseBarkTarget(t *testing.T) {
	for _, tc := range []struct{ input, server, key string }{
		{barkTestKey, "", barkTestKey},
		{"https://api.day.app/AbCdEfGh12345678ijklMN/这里改成你自己的推送内容", "https://api.day.app", barkTestKey},
		{" https://bark.example.com:8443/abc123/ ", "https://bark.example.com:8443", "abc123"},
	} {
		server, key, err := ParseBarkTarget(tc.input)
		if err != nil || server != tc.server || key != tc.key {
			t.Errorf("ParseBarkTarget(%q) = %q, %q, %v", tc.input, server, key, err)
		}
	}
	if _, _, err := ParseBarkTarget("https://api.day.app/"); err == nil || err.Error() != "地址里没有设备码" {
		t.Fatalf("empty path: %v", err)
	}
	if _, _, err := ParseBarkTarget("https://%zz/" + barkTestKey); err == nil || strings.Contains(err.Error(), barkTestKey) {
		t.Errorf("malformed target: %v", err)
	}
}

// TestBarkValidate checks the settings accepted for saving and for sending.
func TestBarkValidate(t *testing.T) {
	for _, tc := range []struct {
		cfg       BarkConfig
		wantError string
	}{
		{BarkConfig{}, ""},
		{BarkConfig{CallSound: "Bell"}, "来电铃声"},
		{BarkConfig{SMSSound: "bell "}, "短信铃声"},
		{BarkConfig{Enabled: true}, "请填写 Bark 设备码"},
		{BarkConfig{Key: "k", Secret: strings.Repeat("a", 15)}, "加密密钥要 16、24 或 32 位字母数字，并和 Bark App「推送加密」里填的一致"},
		{BarkConfig{Key: "k", Secret: strings.Repeat("汉", 8)}, "16"},
		{BarkConfig{Key: "k", Server: "http://api.day.app"}, "https://"},
		{BarkConfig{Key: "k", Server: "https://api.day.app/x"}, "地址"},
		{BarkConfig{Key: "k", Link: barkTestLink}, ""},
		{BarkConfig{Key: "k", Link: barkTestLink + "/admin"}, ""},
		{BarkConfig{Key: "k", Link: barkTestLink + "?"}, "地址"},
		{BarkConfig{Key: "k", Link: "http://h.example.com"}, "地址"},
		{BarkConfig{Key: "k", Server: "https://:8443"}, "地址"},
		{BarkConfig{Key: "k", Server: "https://api.day.app/?a=b"}, "地址"},
		{BarkConfig{Server: "https://user:pass@api.day.app"}, "账号密码"},
		{BarkConfig{Server: "https://user@api.day.app"}, "账号密码"},
		{BarkConfig{Server: "https://api.day.app/#x"}, "账号密码"},
		{BarkConfig{Server: "https://api.day.app#"}, "账号密码"},
		{BarkConfig{Link: "https://user:pass@h.example.com"}, "账号密码"},
		{BarkConfig{Link: "https://h.example.com/admin#x"}, "账号密码"},
		{BarkConfig{Key: "a b"}, "设备码"},
		{BarkConfig{Key: "电话"}, "设备码"},
		{BarkConfig{Key: "aB_0-9", Secret: "0123456789+ /:&!"}, ""},
	} {
		err := tc.cfg.Validate()
		if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
			t.Errorf("Validate() = %v, want %q", err, tc.wantError)
		}
	}
	for _, size := range []int{16, 24, 32} {
		if err := (BarkConfig{Key: "k", Secret: strings.Repeat("a", size)}).Validate(); err != nil {
			t.Errorf("%d-byte key: %v", size, err)
		}
	}
	for _, cfg := range []BarkConfig{{}, {Enabled: true}, {Key: "k"}, {Enabled: true, Key: "k"}} {
		got := Config{Bark: cfg}
		want := cfg.Enabled && cfg.Key != ""
		if cfg.Ready() != want || got.Ready(KindBark) != want || got.Any() != want {
			t.Errorf("readiness for %+v, want %t", cfg, want)
		}
	}
	raw, err := json.Marshal(BarkConfig{Key: barkTestKey, Secret: barkTestSecret})
	if err != nil || bytes.Contains(raw, []byte(barkTestKey)) || bytes.Contains(raw, []byte(barkTestSecret)) {
		t.Fatal("Bark config credentials must be omitted from JSON")
	}
}

type barkRequest struct {
	raw    []byte
	fields map[string]string
}

type barkTransport func(*http.Request) (*http.Response, error)

// RoundTrip handles a request without contacting the public Bark server.
func (f barkTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func barkServer(t *testing.T) (BarkConfig, <-chan barkRequest) {
	t.Helper()
	requests := make(chan barkRequest, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/push" || r.Header.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Errorf("unexpected Bark request: %s %s %s", r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"))
		}
		raw, err := io.ReadAll(r.Body)
		var fields map[string]string
		if err != nil || json.Unmarshal(raw, &fields) != nil {
			t.Errorf("invalid Bark request JSON: %q, %v", raw, err)
		}
		requests <- barkRequest{raw, fields}
		io.WriteString(w, `{"code":200}`)
	}))
	t.Cleanup(srv.Close)
	return BarkConfig{Enabled: true, Server: srv.URL, Key: barkTestKey, Link: barkTestLink}, requests
}

func smsForBark(mask bool) Note {
	return MessageNote(store.Message{Sender: "95588", Body: barkTestSMS, Complete: true}, "", "", mask)
}

func sendBark(t *testing.T, cfg BarkConfig, n Note, requests <-chan barkRequest) barkRequest {
	t.Helper()
	if err := (&Bark{}).Send(t.Context(), cfg, n); err != nil {
		t.Fatal(err)
	}
	return nextBarkRequest(t, requests)
}

func nextBarkRequest(t *testing.T, requests <-chan barkRequest) barkRequest {
	t.Helper()
	select {
	case req := <-requests:
		return req
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Bark request")
		return barkRequest{}
	}
}

func absentBarkFields(t *testing.T, fields map[string]string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, ok := fields[name]; ok {
			t.Errorf("unexpected Bark field %q", name)
		}
	}
}

func TestBarkVerificationCopy(t *testing.T) {
	const mobile = "(验证密码)123456，尊敬的用户，您正在登录中国移动 APP，该验证码5分钟内有效。请勿泄露或转发他人，谨防被骗。【中国移动】"
	const loose = "本次登录请使用 012345，5 分钟内有效"
	for _, tc := range []struct{ body, category, want string }{
		{mobile, "", "123456"},
		{loose, classify.Verification, "012345"},
		{loose, "", ""},
		{loose, classify.Notice, ""},
		{"本次支付 123456 元", classify.Verification, ""},
	} {
		m := store.Message{Kind: store.KindSMS, Body: tc.body, Category: tc.category, Complete: true}
		for _, secret := range []string{"", barkTestSecret} {
			for _, mask := range []bool{false, true} {
				fields, err := barkPayload(BarkConfig{Secret: secret}, MessageNote(m, "", "", mask))
				if err != nil {
					t.Fatal(err)
				}
				if secret != "" {
					absentBarkFields(t, fields, "copy", "autoCopy")
					fields, _ = decryptBark(t, fields, secret)
				}
				if mask || tc.want == "" {
					absentBarkFields(t, fields, "copy", "autoCopy")
					if tc.want != "" && strings.Contains(fields["body"], tc.want) {
						t.Error("masked Bark body exposed the code")
					}
				} else if fields["copy"] != tc.want || fields["autoCopy"] != "1" {
					t.Errorf("wrong copy fields for %q, category %q, encrypted %t", tc.body, tc.category, secret != "")
				}
			}
		}
	}
}

func TestBarkQueuesOnceBeforeClassification(t *testing.T) {
	st, ctx, now := openStore(t), t.Context(), time.Now()
	if _, err := st.SaveSegment(ctx, store.Segment{PDUHash: "sms", PDU: "p", Sender: "10086", SentAt: now,
		ReceivedAt: now, Total: 1, Seq: 1, Body: "(验证密码)123456，5分钟内有效"}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.AssemblePending(ctx, now, time.Hour, nil)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	cfg := Config{Rules: DefaultRules(), Bark: BarkConfig{Enabled: true, Key: barkTestKey}, Telegram: testConfig("")}
	n := Notifier{Store: st, Config: func(context.Context) (Config, error) { return cfg, nil },
		ClassifierReady: func(context.Context) bool { return true }}
	n.init() // Inspect the queues without starting any delivery workers.
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.pushMessage(ctx, rows[0].ID)
	}()
	select {
	case note := <-n.queues[KindBark]:
		if note.Code != "123456" || len(n.queues[KindTelegram]) != 0 {
			t.Fatal("missing code or other channel pushed early")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Bark waited for classification")
	}
	if err := st.SetCategory(ctx, rows[0].ID, classify.Verification, classify.SourceLLM, now); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if len(n.queues[KindBark]) != 0 || len(n.queues[KindTelegram]) != 1 {
			t.Fatal("duplicate Bark or missed the other channel")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("notification still pending")
	}
}

// TestBarkRequestFields checks the plaintext payload, masking and links.
func TestBarkRequestFields(t *testing.T) {
	cfg, requests := barkServer(t)
	fields := sendBark(t, cfg, smsForBark(false), requests).fields
	want := map[string]string{
		"device_key": barkTestKey, "copy": "654321", "autoCopy": "1", "title": "💬 短信",
		"body": "来自 95588 · 01-01 00:00\n\n" + barkTestSMS, "url": barkTestLink + "/messages", "group": "短信",
	}
	if !maps.Equal(fields, want) {
		t.Errorf("SMS fields = %#v, want %#v", fields, want)
	}
	cfg.Link = ""
	fields = sendBark(t, cfg, smsForBark(true), requests).fields
	absentBarkFields(t, fields, "copy", "autoCopy", "url")
	if strings.Contains(fields["body"], "654321") || !strings.Contains(fields["body"], "••••••") {
		t.Errorf("masked body = %q", fields["body"])
	}
	cfg.Link = barkTestLink + "/admin/"
	fields = sendBark(t, cfg, TestNote(KindBark), requests).fields
	if fields["group"] != "号小助" || !strings.Contains(fields["body"], "Bark") || fields["url"] != cfg.Link {
		t.Errorf("test fields = %#v", fields)
	}
	full := Note{Event: EventSMS, Meta: []Span{{Text: "A "}, {Text: "<B>"}}, Headline: "headline", Body: "body", Fields: [][2]string{{"甲", "一"}, {"乙", "二"}}, Footnote: "foot"}
	fields = sendBark(t, cfg, full, requests).fields
	if fields["body"] != "A <B>\n\nheadline\n\nbody\n\n甲：一\n乙：二\n\nfoot" || fields["url"] != barkTestLink+"/admin/messages" {
		t.Errorf("plain text or link = %#v", fields)
	}
}

// TestBarkRingingThenMissedShareID exercises the notifier's ordered call delivery.
func TestBarkRingingThenMissedShareID(t *testing.T) {
	bark, requests := barkServer(t)
	cfg := Config{Rules: DefaultRules(), Bark: bark}
	cfg.Rules.Ringing = true
	n := &Notifier{
		Config: func(context.Context) (Config, error) { return cfg, nil },
		Note: func(ctx context.Context, _, msg string) {
			if ctx.Err() == nil {
				t.Error(msg)
			}
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	rec := store.CallRecord{ID: 7}
	n.Call(service.CallEvent{Kind: service.CallEventRinging, Record: rec})
	n.Call(service.CallEvent{Kind: service.CallEventMissed, Record: rec})
	ring := nextBarkRequest(t, requests).fields
	if ring["call"] != "1" || ring["level"] != "timeSensitive" || ring["id"] != "call-7" || ring["url"] != barkTestLink+"/calls" || ring["group"] != "来电" {
		t.Errorf("ringing = %#v", ring)
	}
	missed := nextBarkRequest(t, requests).fields
	if missed["id"] != "call-7" || missed["group"] != "来电" || missed["url"] != barkTestLink+"/calls" {
		t.Errorf("missed = %#v", missed)
	}
	absentBarkFields(t, missed, "call", "level")
	rec.ID = 0
	n.Call(service.CallEvent{Kind: service.CallEventRinging, Record: rec})
	absentBarkFields(t, nextBarkRequest(t, requests).fields, "id")
}

// TestBarkUrgentSummary checks the interruption level of AI summaries.
func TestBarkUrgentSummary(t *testing.T) {
	cfg, requests := barkServer(t)
	for _, urgency := range []string{"高", "低"} {
		n := CallNote(service.CallEvent{Kind: service.CallEventNote, Record: store.CallRecord{ID: 7, Summary: `{"urgency":"` + urgency + `"}`}}, "")
		fields := sendBark(t, cfg, n, requests).fields
		if fields["url"] != barkTestLink+"/calls" || fields["group"] != "来电" || fields["id"] != "call-7" {
			t.Errorf("summary = %#v", fields)
		}
		absentBarkFields(t, fields, "call")
		if urgency == "高" {
			if fields["level"] != "timeSensitive" {
				t.Errorf("urgent level = %q", fields["level"])
			}
		} else {
			absentBarkFields(t, fields, "level")
		}
	}
}

func decryptBark(t *testing.T, fields map[string]string, secret string) (map[string]string, string) {
	t.Helper()
	iv := fields["iv"]
	if !regexp.MustCompile(`^[A-Za-z0-9]{16}$`).MatchString(iv) {
		t.Fatalf("invalid IV %q", iv)
	}
	data, err := base64.StdEncoding.DecodeString(fields["ciphertext"])
	if err != nil || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		t.Fatalf("invalid ciphertext: %v", err)
	}
	block, err := aes.NewCipher([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	cipher.NewCBCDecrypter(block, []byte(iv)).CryptBlocks(data, data)
	pad := int(data[len(data)-1])
	if pad < 1 || pad > aes.BlockSize || !bytes.Equal(data[len(data)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		t.Fatal("invalid PKCS7 padding")
	}
	plain := data[:len(data)-pad]
	var inner map[string]string
	if err := json.Unmarshal(plain, &inner); err != nil {
		t.Fatal(err)
	}
	return inner, string(plain)
}

func TestBarkSoundsByEvent(t *testing.T) {
	for _, tc := range []struct {
		event           Event
		call, sms, want string
	}{
		{EventRinging, "", "chime", "multiwayinvitation"},
		{EventRinging, "bell", "chime", "bell"},
		{EventSMS, "bell", "", ""},
		{EventSMS, "bell", "chime", "chime"},
		{EventMissed, "bell", "chime", ""},
		{EventSummary, "bell", "chime", ""},
		{EventAssistant, "bell", "chime", ""},
		{EventTest, "bell", "chime", ""},
	} {
		for _, secret := range []string{"", barkTestSecret} {
			cfg := BarkConfig{CallSound: tc.call, SMSSound: tc.sms, Secret: secret}
			fields, err := barkPayload(cfg, Note{Event: tc.event, Urgent: true})
			if err != nil {
				t.Fatal(err)
			}
			if secret != "" {
				fields, _ = decryptBark(t, fields, secret)
			}
			if sound, ok := fields["sound"]; sound != tc.want || ok != (tc.want != "") {
				t.Errorf("%s, encrypted %t: sound = %q (present %t), want %q", tc.event, secret != "", sound, ok, tc.want)
			}
		}
	}
}

func TestBarkQuietRinging(t *testing.T) {
	cfg := Config{
		Rules: DefaultRules(), Telegram: testConfig(""),
		Bark: BarkConfig{Enabled: true, Key: barkTestKey, CallSound: "bell", OpenApp: true},
	}
	n := Notifier{Config: func(context.Context) (Config, error) { return cfg, nil }}
	n.init()
	event := service.CallEvent{Kind: service.CallEventRinging, Quiet: true, Record: store.CallRecord{ID: 7}}
	n.Call(event)
	if len(n.queues[KindBark]) != 0 {
		t.Fatal("quiet ringing bypassed the disabled ringing rule")
	}
	cfg.Rules.Ringing = true
	n.Call(event)
	if len(n.queues[KindBark]) != 1 || len(n.queues[KindTelegram]) != 0 {
		t.Fatal("quiet ringing should reach only Bark")
	}
	quiet := <-n.queues[KindBark]
	event.Quiet = false
	n.Call(event)
	if len(n.queues[KindBark]) != 1 || len(n.queues[KindTelegram]) != 1 {
		t.Fatal("normal ringing should reach both enabled channels")
	}
	normal := <-n.queues[KindBark]

	for _, secret := range []string{"", barkTestSecret} {
		cfg.Bark.Secret = secret
		for _, tc := range []struct {
			note  Note
			level string
		}{{quiet, "passive"}, {normal, "timeSensitive"}} {
			fields, err := barkPayload(cfg.Bark, tc.note)
			if err != nil {
				t.Fatal(err)
			}
			check := func(f map[string]string) {
				t.Helper()
				if f["level"] != tc.level || f["group"] != "来电" || f["id"] != "call-7" {
					t.Fatalf("level = %q, want %q with call group and identifier", f["level"], tc.level)
				}
				if tc.level == "passive" {
					absentBarkFields(t, f, "call", "sound")
				} else if f["call"] != "1" || f["sound"] != "bell" {
					t.Error("normal ringing lost its sound or call flag")
				}
			}
			check(fields)
			if secret != "" {
				fields, _ = decryptBark(t, fields, secret)
				check(fields)
			}
			if fields["url"] != "phonehandoff://calls" || fields["title"] != "📞 来电" {
				t.Error("lost call link or title")
			}
		}
	}
}

func TestBarkEncryptedRinging(t *testing.T) {
	cfg := BarkConfig{Key: barkTestKey, Secret: barkTestSecret, OpenApp: true}
	n := CallNote(service.CallEvent{Kind: service.CallEventRinging, Record: store.CallRecord{ID: 7}}, "")
	outer, err := barkPayload(cfg, n)
	if err != nil {
		t.Fatal(err)
	}
	absentBarkFields(t, outer, "title", "body", "url")
	inner, _ := decryptBark(t, outer, cfg.Secret)
	absentBarkFields(t, inner, "device_key", "iv", "ciphertext")
	for key, want := range map[string]string{
		"call": "1", "level": "timeSensitive", "group": "来电", "sound": "multiwayinvitation", "id": "call-7",
	} {
		if inner[key] != want || outer[key] != want {
			t.Errorf("%s: encrypted = %q, outer = %q, want %q", key, inner[key], outer[key], want)
		}
	}
	cfg.Secret = ""
	plain, err := barkPayload(cfg, n)
	if err != nil {
		t.Fatal(err)
	}
	delete(plain, "device_key")
	if !maps.Equal(inner, plain) {
		t.Error("decrypted notification does not match the plaintext app fields")
	}
}

// TestBarkEncrypts verifies the encrypted fields, fresh IVs and OpenSSL vector.
func TestBarkEncrypts(t *testing.T) {
	// printf '%s' '{"body": "test", "sound": "birdsong"}' | openssl enc -aes-128-cbc -K 31323334353637383930313233343536 -iv 31323334353637383930313233343536 | base64
	const answer = "+aPt5cwN9GbTLLSFri60l3h1X00u/9j1FENfWiTxhNHVLGU+XoJ15JJG5W/d/yf0"
	got, err := encryptBark([]byte(`{"body": "test", "sound": "birdsong"}`), barkTestSecret, barkTestSecret)
	if err != nil || got != answer {
		t.Fatalf("OpenSSL vector: %q, %v", got, err)
	}
	cfg, requests := barkServer(t)
	n := smsForBark(false)
	n.Tags = []string{"<手机>&"}
	prevIV := ""
	for _, secret := range []string{barkTestSecret, barkTestSecret, strings.Repeat("A", 24), strings.Repeat("B", 32)} {
		cfg.Secret = secret
		req := sendBark(t, cfg, n, requests)
		absentBarkFields(t, req.fields, "title", "body", "copy", "autoCopy", "url")
		if bytes.Contains(req.raw, []byte("654321")) || req.fields["device_key"] != barkTestKey || req.fields["group"] != "短信" {
			t.Errorf("encrypted envelope = %s", req.raw)
		}
		if req.fields["iv"] == prevIV {
			t.Error("IV was reused")
		}
		prevIV = req.fields["iv"]
		plain, raw := decryptBark(t, req.fields, secret)
		if plain["copy"] != "654321" || plain["autoCopy"] != "1" || !strings.Contains(plain["body"], "654321") ||
			plain["title"] != n.heading() || plain["url"] != barkTestLink+"/messages" || !strings.Contains(raw, "<手机>&") {
			t.Errorf("decrypted payload = %s", raw)
		}
	}
}

// TestBarkBodyFitsPayload checks the UTF-8 byte limit before and after encryption.
func TestBarkBodyFitsPayload(t *testing.T) {
	cfg, requests := barkServer(t)
	n := MessageNote(store.Message{Body: strings.Repeat("汉", 2000), Complete: true}, "", "", false)
	for _, secret := range []string{"", barkTestSecret} {
		cfg.Secret = secret
		req := sendBark(t, cfg, n, requests)
		fields := req.fields
		if secret != "" {
			if len(req.raw) > 3500 {
				t.Errorf("encrypted request is %d bytes", len(req.raw))
			}
			fields, _ = decryptBark(t, fields, secret)
		}
		body := fields["body"]
		if len(body) > 1203 || !utf8.ValidString(body) || !strings.HasSuffix(body, "…") || strings.ContainsRune(body, utf8.RuneError) {
			t.Errorf("bad UTF-8 truncation (%d bytes)", len(body))
		}
	}
	cfg.Secret = ""
	prefix := strings.Repeat("a", 1199)
	for _, tc := range []struct{ body, want string }{{prefix + "a", prefix + "a"}, {prefix + "界", prefix + "…"}} {
		got := sendBark(t, cfg, Note{Body: tc.body}, requests).fields["body"]
		if got != tc.want {
			t.Errorf("last rune at the limit: got %d bytes, want %d", len(got), len(tc.want))
		}
	}
}

func TestBarkReplyMessageLimit(t *testing.T) {
	filler := strings.Repeat("x", 195)
	for _, tc := range []struct{ name, message, want string }{
		{"long UTF-8", strings.Repeat("汉", 5000), strings.Repeat("汉", 66) + "…"},
		{"credential across limit", filler + barkTestKey, filler + "•…"},
		{"exact limit", strings.Repeat("x", 200), strings.Repeat("x", 200)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"code": 400, "message": tc.message})
			if err != nil {
				t.Fatal(err)
			}
			resp := &http.Response{StatusCode: 400, Body: io.NopCloser(bytes.NewReader(body))}
			err = barkReply(resp, BarkConfig{Key: barkTestKey})
			if err == nil {
				t.Fatal("expected Bark rejection")
			}
			text := err.Error()
			if !utf8.ValidString(text) || len(text) >= 400 || !strings.HasSuffix(text, "（"+tc.want+"）") {
				t.Errorf("incorrect message boundary in %d-byte diagnostic", len(text))
			}
			if strings.Contains(text, barkTestKey[:8]) {
				t.Error("diagnostic exposed part of the device key")
			}
		})
	}
}

// TestBarkErrorsScrubbedAndClassified checks retry decisions and credential redaction.
func TestBarkErrorsScrubbedAndClassified(t *testing.T) {
	const secret = "0123456789+ /:&!"
	for _, tc := range []struct {
		name           string
		status         int
		reply, text    string
		retry, limited bool
	}{
		{"bad request", 400, `{"code":400,"message":"failed to get [AbCdEfGh12345678ijklMN] device token"}`, "设备码无效或请求被拒绝，请到 Bark App 核对", false, false},
		{"application rejection", 200, `{"code":400,"message":"encoded %41bCdEfGh12345678ijklMN ` + url.QueryEscape(secret) + `"}`, "encoded ••• •••", false, false},
		{"escaped diagnostic", 400, `{"message":"path /%2F/%41bCdEfGh12345678ijklMN"}`, "path /%2F/•••", false, false},
		{"bad request without JSON", 400, "invalid", "设备码无效或请求被拒绝，请到 Bark App 核对", false, false},
		{"wrong host", 404, "missing", "Bark 服务器地址不对", false, false},
		{"limited", 429, "busy", "", true, true},
		{"server failure", 500, `{"code":200,"message":"` + secret + `"}`, "•••", true, false},
		{"invalid JSON", 200, "invalid", "", true, false},
		{"missing code", 200, `{}`, "", true, false},
		{"wrong HTTP success", 201, `{"code":200}`, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.reply)
			}))
			defer srv.Close()
			err := (&Bark{}).Send(t.Context(), BarkConfig{Server: srv.URL, Key: barkTestKey, Secret: secret}, TestNote(KindBark))
			var bot *botError
			if !errors.As(err, &bot) {
				t.Fatalf("expected botError, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.text) || strings.Contains(err.Error(), barkTestKey) || strings.Contains(err.Error(), secret) {
				t.Errorf("unexpected error: %v", err)
			}
			if tc.name == "bad request" && !strings.Contains(err.Error(), "failed to get [•••] device token") {
				t.Errorf("missing scrubbed server message: %v", err)
			}
			if wait, retry := retryable(err, 0); retry != tc.retry || tc.limited && wait < time.Minute {
				t.Errorf("retryable = %s, %t", wait, retry)
			}
		})
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	cfg := BarkConfig{Server: srv.URL + "/%41bCdEfGh12345678ijklMN/" + url.PathEscape(secret), Key: barkTestKey, Secret: secret}
	err := (&Bark{}).Send(t.Context(), cfg, TestNote(KindBark))
	if err == nil || !strings.Contains(err.Error(), "连接 Bark 失败：") || strings.Count(err.Error(), "•••") < 2 || strings.Contains(err.Error(), barkTestKey) || strings.Contains(err.Error(), url.PathEscape(secret)) {
		t.Fatalf("connection error = %v", err)
	}
	if _, again := retryable(err, 0); !again {
		t.Error("connection failure should retry")
	}
	b := Bark{Client: &http.Client{Transport: barkTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://api.day.app/push" {
			t.Errorf("default endpoint = %s", r.URL)
		}
		return nil, errors.New("gateway: " + cfg.Key + " " + url.QueryEscape(cfg.Secret))
	})}}
	cfg.Server = ""
	err = b.Send(t.Context(), cfg, TestNote(KindBark))
	if err == nil || !strings.Contains(err.Error(), "gateway: ••• •••") {
		t.Errorf("wrapped transport error = %v", err)
	}
	t.Run("numeric key in reply code", func(t *testing.T) {
		cfg := BarkConfig{Key: "987654"}
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":987654}`))}
		err := barkReply(resp, cfg)
		if err == nil || strings.Contains(err.Error(), cfg.Key) || !strings.Contains(err.Error(), "•••") {
			t.Errorf("unexpected reply code diagnostic: %v", err)
		}
	})
}

func TestBarkOpensApp(t *testing.T) {
	for _, tc := range []struct {
		event    Event
		app, web string
	}{
		{EventSMS, "messages", "/messages"},
		{EventRinging, "calls", "/calls"},
		{EventMissed, "calls", "/calls"},
		{EventSummary, "calls", "/calls"},
		{EventTest, "home", ""},
	} {
		t.Run(string(tc.event), func(t *testing.T) {
			for _, link := range []string{"", barkTestLink} {
				cfg := BarkConfig{Link: link, OpenApp: true}
				n := Note{Event: tc.event}
				fields, err := barkPayload(cfg, n)
				if err != nil || fields["url"] != "phonehandoff://"+tc.app {
					t.Fatalf("app link = %q, err=%v", fields["url"], err)
				}
				cfg.OpenApp = false
				fields, err = barkPayload(cfg, n)
				got, present := fields["url"]
				if err != nil || present != (link != "") || (present && got != link+tc.web) {
					t.Fatalf("web link = %q, present=%t, err=%v", got, present, err)
				}
			}
		})
	}
}

// TestBarkSystemSound: the phone's own ringtone is an Apple-only choice;
// Bark rings with its default instead.
func TestBarkSystemSound(t *testing.T) {
	cfg := BarkConfig{Enabled: true, Key: barkTestKey, CallSound: CallSoundSystem}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if !ValidCallSound(CallSoundSystem) || ValidBarkSound(CallSoundSystem) {
		t.Fatal("system is a ringtone choice only")
	}
	fields, err := barkPayload(cfg, Note{Event: EventRinging})
	if err != nil || fields["sound"] != DefaultBarkCallSound {
		t.Fatalf("sound = %q, %v", fields["sound"], err)
	}
	cfg.SMSSound = CallSoundSystem
	if cfg.Validate() == nil {
		t.Fatal("system accepted as a message sound")
	}
}
