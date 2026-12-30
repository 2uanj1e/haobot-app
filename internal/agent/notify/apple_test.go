package notify

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/f0rmatting/haobot/internal/agent/apns"
	"github.com/f0rmatting/haobot/internal/agent/classify"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

const (
	testCard  = "866000000001001"
	testTopic = "com.example.handoff"
)

var cst = time.FixedZone("CST", 8*3600)

// fakeAPNs records every push and answers with fail, when set.
type fakeAPNs struct {
	mu        sync.Mutex
	pushes    []apns.Push
	deadlines []time.Time
	fail      func(apns.Push) error
}

func (f *fakeAPNs) Send(ctx context.Context, cred apns.Credentials, p apns.Push) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cred.TeamID != "TEAM123456" {
		return fmt.Errorf("credentials %+v", cred)
	}
	f.pushes = append(f.pushes, p)
	deadline, _ := ctx.Deadline()
	f.deadlines = append(f.deadlines, deadline)
	if f.fail != nil {
		return f.fail(p)
	}
	return nil
}

func (f *fakeAPNs) sent() []apns.Push {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pushes)
}

func (f *fakeAPNs) setFail(fail func(apns.Push) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = fail
}

func testPhone(id int64) ApplePhone {
	return ApplePhone{
		ID: id, Name: fmt.Sprintf("手机%d", id), Topic: testTopic, Env: apns.Development,
		AlertToken: strings.Repeat(fmt.Sprintf("a%d", id), 32),
		VoIPToken:  strings.Repeat(fmt.Sprintf("b%d", id), 32),
		Key:        bytes.Repeat([]byte{byte(id)}, 32),
	}
}

// appleLog keeps what Apple reported back about each phone.
type appleLog struct {
	mu     sync.Mutex
	forgot []string
	failed map[int64]error
}

func (l *appleLog) failure(id int64) (error, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	err, ok := l.failed[id]
	return err, ok
}

func newApple(f *fakeAPNs, phones ...ApplePhone) (*Apple, *appleLog) {
	l := &appleLog{failed: map[int64]error{}}
	return &Apple{
		Client: f,
		Credentials: func(context.Context) (apns.Credentials, bool, error) {
			return apns.Credentials{TeamID: "TEAM123456", KeyID: "KEY1234567"}, true, nil
		},
		Phones: func(context.Context) ([]ApplePhone, error) { return slices.Clone(phones), nil },
		Forget: func(_ context.Context, id int64, voip bool, token string) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.forgot = append(l.forgot, fmt.Sprint(id, voip, token))
		},
		Failed: func(_ context.Context, id int64, err error) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.failed[id] = err
		},
		Cards:  func() int { return 2 },
		Sounds: func(context.Context) (string, string) { return "bell", "glass" },
	}, l
}

func appleNotifier(a *Apple, cfg *Config) *Notifier {
	n := &Notifier{
		Config: func(context.Context) (Config, error) { return *cfg, nil },
		Apple:  a, Log: slog.New(slog.DiscardHandler),
		Name: func(peer string) string {
			if peer == "13800001001" {
				return "张师傅"
			}
			return ""
		},
	}
	n.init() // inspect the queues without delivery workers
	return n
}

func openH(t *testing.T, key []byte, h string) map[string]any {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(h)
	if err != nil || len(raw) < 28 {
		t.Fatalf("h = %q: %v", h, err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gcm.Open(nil, raw[:12], raw[12:], nil)
	if err != nil {
		t.Fatal("cannot open h:", err)
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// outside is what Apple sees of a push, and the contents opened with key.
func outside(t *testing.T, p apns.Push, key []byte) (map[string]any, map[string]any) {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(p.Payload, &out); err != nil {
		t.Fatal(err)
	}
	h, _ := out["h"].(string)
	return out, openH(t, key, h)
}

func ringEvent(started, answerAt time.Time) service.CallEvent {
	return service.CallEvent{Kind: service.CallEventRinging, DeviceName: "主号", AnswerAt: answerAt,
		Record: store.CallRecord{ID: 42, DeviceID: testCard, Peer: "13800001001", Number: "13800001001", StartedAt: started}}
}

func byToken(pushes []apns.Push) map[string]apns.Push {
	out := map[string]apns.Push{}
	for _, p := range pushes {
		out[p.Token] = p
	}
	return out
}

func TestRingPush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeAPNs{}
		quiet := testPhone(2)
		quiet.VoIPToken = "" // registered for notifications only
		a, _ := newApple(f, testPhone(1), quiet, testPhone(3))
		cfg := Config{Rules: DefaultRules(), Apple: AppleConfig{Configured: true}, Telegram: testConfig("")}
		cfg.Rules.Ringing = true
		n := appleNotifier(a, &cfg)
		started := time.Now().In(cst)
		answerAt := started.Add(20 * time.Second)
		n.Call(ringEvent(started, answerAt))
		synctest.Wait()

		pushes := byToken(f.sent())
		if len(pushes) != 2 {
			t.Fatalf("%d pushes, want one per phone with an incoming-call registration", len(pushes))
		}
		want := map[string]any{
			"v": 1.0, "t": "ring", "card": testCard, "cardName": "主号", "record": 42.0,
			"number": "13800001001", "name": "张师傅", "sound": "bell",
			"startedAt": started.Format(time.RFC3339), "until": answerAt.Format(time.RFC3339),
		}
		for _, phone := range []ApplePhone{testPhone(1), testPhone(3)} {
			p, ok := pushes[phone.VoIPToken]
			if !ok {
				t.Fatalf("no push for %s", phone.Name)
			}
			if p.Topic != testTopic+".voip" || !p.VoIP || p.Priority != 10 || !p.Expiration.Equal(answerAt) ||
				p.Env != apns.Development || p.CollapseID != "" {
				t.Fatalf("push = %+v", p)
			}
			out, plain := outside(t, p, phone.Key)
			if len(out) != 1 {
				t.Fatalf("Apple sees %v, want only h", slices.Collect(maps.Keys(out)))
			}
			if !reflect.DeepEqual(plain, want) {
				t.Fatalf("contents = %v\nwant %v", plain, want)
			}
		}
		if len(n.queues[KindApple]) != 0 || len(n.queues[KindTelegram]) != 1 {
			t.Fatal("ringing should reach the other channels but not Apple's notification queue")
		}
	})
}

func TestRingIgnoresRingingRule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeAPNs{}
		a, _ := newApple(f, testPhone(1))
		cfg := Config{Rules: DefaultRules(), Apple: AppleConfig{Configured: true}, Telegram: testConfig("")}
		cfg.Rules.Ringing = false
		n := appleNotifier(a, &cfg)
		started := time.Now()
		n.Call(ringEvent(started, started.Add(20*time.Second)))
		synctest.Wait()
		if len(f.sent()) != 1 || len(n.queues[KindTelegram]) != 0 || len(n.queues[KindApple]) != 0 {
			t.Fatalf("%d incoming-call pushes, want 1 and nothing queued", len(f.sent()))
		}
	})
}

func TestRingUntil(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeAPNs{}
		a, _ := newApple(f, testPhone(1))
		cfg := Config{Rules: DefaultRules(), Apple: AppleConfig{Configured: true}}
		n := appleNotifier(a, &cfg)
		started := time.Now().In(cst)

		// Nobody will pick up: the phone rings as long as the network lets it.
		n.Call(ringEvent(started, time.Time{}))
		synctest.Wait()
		pushes := f.sent()
		if len(pushes) != 1 {
			t.Fatalf("%d pushes", len(pushes))
		}
		until := started.Add(90 * time.Second)
		if _, plain := outside(t, pushes[0], testPhone(1).Key); plain["until"] != until.Format(time.RFC3339) {
			t.Fatalf("until = %v, want %v", plain["until"], until)
		}
		if !pushes[0].Expiration.Equal(until) || !f.deadlines[0].Equal(until) {
			t.Fatalf("expiration %v, deadline %v, want %v", pushes[0].Expiration, f.deadlines[0], until)
		}

		// The assistant picks up in two seconds: not worth waking the phone.
		n.Call(ringEvent(started, started.Add(2*time.Second)))
		// A call that started long ago is over.
		n.Call(ringEvent(started.Add(-100*time.Second), time.Time{}))
		synctest.Wait()
		if len(f.sent()) != 1 {
			t.Fatalf("%d pushes, want no more", len(f.sent()))
		}
	})
}

func TestRingNeedsApple(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeAPNs{}
		a, _ := newApple(f, testPhone(1))
		cfg := Config{Rules: DefaultRules()}
		n := appleNotifier(a, &cfg)
		n.Call(ringEvent(time.Now(), time.Time{}))
		n.Apple = nil
		cfg.Apple.Configured = true
		n.Call(ringEvent(time.Now(), time.Time{}))
		synctest.Wait()
		if len(f.sent()) != 0 {
			t.Fatal("pushed without an Apple push setup")
		}
	})
}

func TestRingRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tries := 0
		f := &fakeAPNs{fail: func(apns.Push) error {
			if tries++; tries == 1 {
				return &apns.Error{Status: 503, Reason: "ServiceUnavailable"}
			}
			return nil
		}}
		a, l := newApple(f, testPhone(1))
		started := time.Now()
		r := Ring{CardID: testCard, RecordID: 42, Number: "13800001001", StartedAt: started, Until: started.Add(20 * time.Second)}
		ctx, cancel := context.WithDeadline(t.Context(), r.Until)
		defer cancel()
		if err := a.Ring(ctx, r); err != nil || len(f.sent()) != 2 {
			t.Fatalf("err %v after %d tries", err, len(f.sent()))
		}
		if err, ok := l.failure(1); !ok || err != nil {
			t.Fatalf("phone 1 left as failed: %v", err)
		}

		// Apple stays down: give up by the time the call stops ringing.
		f.setFail(func(apns.Push) error { return &apns.Error{Status: 503, Reason: "ServiceUnavailable"} })
		if err := a.Ring(ctx, r); err == nil || time.Now().After(r.Until) {
			t.Fatalf("err %v at %v, want an error by %v", err, time.Now(), r.Until)
		}
		if err, _ := l.failure(1); err == nil {
			t.Fatal("failure not recorded")
		}
	})
}

func TestQuietRing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeAPNs{}
		a, _ := newApple(f, testPhone(1))
		cfg := Config{Rules: DefaultRules(), Apple: AppleConfig{Configured: true}, Telegram: testConfig("")}
		cfg.Rules.Ringing = false
		n := appleNotifier(a, &cfg)
		event := ringEvent(time.Now(), time.Time{})
		event.Quiet = true
		n.Call(event)
		synctest.Wait()
		if len(f.sent()) != 0 || len(n.queues[KindApple]) != 0 {
			t.Fatal("quiet ringing bypassed the disabled ringing rule")
		}

		cfg.Rules.Ringing = true
		n.Call(event)
		synctest.Wait()
		if len(f.sent()) != 0 || len(n.queues[KindApple]) != 1 || len(n.queues[KindTelegram]) != 0 {
			t.Fatal("quiet ringing should be one queued Apple notification and no incoming-call push")
		}
		if err := a.Send(t.Context(), <-n.queues[KindApple]); err != nil {
			t.Fatal(err)
		}
		p := f.sent()[0]
		out, plain := outside(t, p, testPhone(1).Key)
		aps := out["aps"].(map[string]any)
		if p.VoIP || p.Priority != 5 || aps["interruption-level"] != "passive" || aps["sound"] != nil {
			t.Fatalf("push %+v, aps %v", p, aps)
		}
		want := map[string]any{"v": 1.0, "t": "quiet", "title": "来电（免打扰）", "subtitle": "主号", "body": "张师傅",
			"open": "phonehandoff://calls?record=42", "thread": "calls"}
		if !reflect.DeepEqual(plain, want) {
			t.Fatalf("contents = %v\nwant %v", plain, want)
		}
	})
}

// A summary written in quiet mode is as silent as the ringing before it;
// one the assistant rated urgent still alerts.
func TestQuietSummary(t *testing.T) {
	for _, tc := range []struct {
		urgency, level string
		priority       int
		sound          any
	}{
		{"低", "passive", 5, nil},
		{"高", "time-sensitive", 10, "default"},
	} {
		f := &fakeAPNs{}
		a, _ := newApple(f, testPhone(1))
		r := store.CallRecord{ID: 42, DeviceID: testCard, Peer: "13800001001", Number: "13800001001",
			HandledBy: store.HandledByAssistant, Summary: `{"brief":"快递放门口了","urgency":"` + tc.urgency + `"}`}
		note := CallNote(service.CallEvent{Kind: service.CallEventNote, Record: r, Quiet: true}, "张师傅")
		if err := a.Send(t.Context(), note); err != nil {
			t.Fatal(err)
		}
		p := f.sent()[0]
		out, _ := outside(t, p, testPhone(1).Key)
		aps := out["aps"].(map[string]any)
		if p.Priority != tc.priority || aps["interruption-level"] != tc.level || aps["sound"] != tc.sound {
			t.Errorf("urgency %s: push %+v, aps %v", tc.urgency, p, aps)
		}
	}
}

// A call missed in quiet mode never rang, and its note doesn't sound either.
func TestQuietMissed(t *testing.T) {
	for _, tc := range []struct {
		quiet    bool
		level    string
		priority int
		sound    any
	}{
		{true, "passive", 5, nil},
		{false, "active", 10, "default"},
	} {
		f := &fakeAPNs{}
		a, _ := newApple(f, testPhone(1))
		r := store.CallRecord{ID: 42, DeviceID: testCard, Peer: "13800001001", Number: "13800001001"}
		note := CallNote(service.CallEvent{Kind: service.CallEventMissed, Record: r, Quiet: tc.quiet}, "张师傅")
		if err := a.Send(t.Context(), note); err != nil {
			t.Fatal(err)
		}
		p := f.sent()[0]
		out, _ := outside(t, p, testPhone(1).Key)
		aps := out["aps"].(map[string]any)
		if p.Priority != tc.priority || aps["interruption-level"] != tc.level || aps["sound"] != tc.sound {
			t.Errorf("quiet %v: push %+v, aps %v", tc.quiet, p, aps)
		}
	}
}

const testSMS = "您正在登录网银，验证码 384921，5 分钟内有效。"

type alertCase struct {
	name     string
	note     Note
	want     map[string]any
	level    string
	sound    string // "" when there is none
	collapse string
}

func alertCases(t *testing.T) []alertCase {
	t.Helper()
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, cst)
	msg := store.Message{ID: 9, Sender: "95588", Peer: "95588", DeviceID: testCard, Body: testSMS, ReceivedAt: at,
		Complete: true, Kind: store.KindSMS, Category: classify.Verification}
	call := store.CallRecord{ID: 42, DeviceID: testCard, Peer: "13800001001", Number: "13800001001", StartedAt: at}
	summary := func(note string) store.CallRecord {
		r := call
		r.Summary, r.HandledBy = note, store.HandledByAssistant
		return r
	}
	event := func(kind string, r store.CallRecord) service.CallEvent {
		return service.CallEvent{Kind: kind, Record: r, DeviceName: "主号"}
	}
	hidden := call
	hidden.Number, hidden.Peer = "", ""

	cfg := Config{Rules: DefaultRules(), Apple: AppleConfig{Configured: true}}
	cfg.Rules.Ringing = true
	n := appleNotifier(nil, &cfg)
	n.Call(event(service.CallEventAssistant, call))
	if len(n.queues[KindApple]) != 1 {
		t.Fatal("the assistant's pickup did not reach Apple's queue")
	}
	assistant := <-n.queues[KindApple]

	sms := "phonehandoff://messages?card=" + testCard + "&peer=95588"
	calls := "phonehandoff://calls?record=42"
	return []alertCase{
		{"sms with a code", MessageNote(msg, "某银行", "主号", false), map[string]any{
			"v": 1.0, "t": "sms", "title": "某银行 验证码 384921", "subtitle": "主号", "body": testSMS, "code": "384921",
			"card": testCard, "peer": "95588", "open": sms, "thread": "sms:" + testCard + ":95588",
		}, "active", "glass.caf", ""},
		{"sms with the code hidden", MessageNote(msg, "", "主号", true), map[string]any{
			"v": 1.0, "t": "sms", "title": "95588", "subtitle": "主号", "body": strings.ReplaceAll(testSMS, "384921", "••••••"),
			"card": testCard, "peer": "95588", "open": sms, "thread": "sms:" + testCard + ":95588",
		}, "active", "glass.caf", ""},
		{"missed", CallNote(event(service.CallEventMissed, call), "张师傅"), map[string]any{
			"v": 1.0, "t": "missed", "title": "未接来电", "subtitle": "主号", "body": "张师傅", "open": calls, "thread": "calls",
		}, "active", "default", "call-42"},
		{"missed, number hidden", CallNote(event(service.CallEventMissed, hidden), ""), map[string]any{
			"v": 1.0, "t": "missed", "title": "未接来电", "subtitle": "主号", "body": "未知号码", "open": calls, "thread": "calls",
		}, "active", "default", "call-42"},
		{"urgent summary", CallNote(event(service.CallEventNote, summary(`{"brief":"孩子在学校发烧了","urgency":"高"}`)), "张师傅"), map[string]any{
			"v": 1.0, "t": "summary", "title": "需要回拨 · 张师傅", "subtitle": "主号", "body": "孩子在学校发烧了", "open": calls, "thread": "calls",
		}, "time-sensitive", "default", "call-42"},
		{"summary", CallNote(event(service.CallEventNote, summary(`{"brief":"快递放门口了","urgency":"低"}`)), ""), map[string]any{
			"v": 1.0, "t": "summary", "title": "AI 接完了 · 13800001001", "subtitle": "主号", "body": "快递放门口了", "open": calls, "thread": "calls",
		}, "active", "default", "call-42"},
		{"summary without a brief", CallNote(event(service.CallEventNote, summary(`{}`)), "张师傅"), map[string]any{
			"v": 1.0, "t": "summary", "title": "AI 接完了 · 张师傅", "subtitle": "主号", "body": "没有小结", "open": calls, "thread": "calls",
		}, "active", "default", "call-42"},
		{"assistant picking up", assistant, map[string]any{
			"v": 1.0, "t": "assistant", "title": "AI 正在替你接", "subtitle": "主号", "body": "张师傅", "open": "phonehandoff://assistant", "thread": "calls",
		}, "time-sensitive", "default", "call-42"},
		{"outage", OutageNote(testOutage(at, false), false, at.Add(5*time.Minute)), map[string]any{
			"v": 1.0, "t": "outage", "title": "主号 接不到电话", "card": testCard, "open": "phonehandoff://cards?card=" + testCard, "thread": "outage",
			"body": "从 10:00 开始，已经 5 分钟。主机没登记上，还在重试：连不上运营商。恢复了会再通知你。着急用的话，可以在这张卡的页面里改成走模组。",
		}, "active", "default", "outage-k7"},
		{"outage over", OutageNote(testOutage(at, true), false, at.Add(time.Hour)), map[string]any{
			"v": 1.0, "t": "outage", "title": "主号 电话恢复了", "card": testCard, "open": "phonehandoff://cards?card=" + testCard, "thread": "outage",
			"body": "10:00 到 11:05 接不到电话（1 小时 5 分钟），现在正常了。这期间的来电不会有记录。",
		}, "active", "default", "outage-k7"},
		{"test", TestNote(KindApple), map[string]any{
			"v": 1.0, "t": "test", "title": "号码托管", "body": "推送正常", "open": "phonehandoff://home",
		}, "active", "default", ""},
	}
}

func TestAlertContents(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 5, 0, cst)
	for _, tc := range alertCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAPNs{}
			a, _ := newApple(f, testPhone(1))
			a.Now = func() time.Time { return now }
			if err := a.Send(t.Context(), tc.note); err != nil {
				t.Fatal(err)
			}
			pushes := f.sent()
			if len(pushes) != 1 {
				t.Fatalf("%d pushes", len(pushes))
			}
			p := pushes[0]
			if p.Token != testPhone(1).AlertToken || p.Topic != testTopic || p.VoIP || p.Priority != 10 ||
				p.CollapseID != tc.collapse || !p.Expiration.Equal(now.Add(24*time.Hour)) {
				t.Fatalf("push = %+v", p)
			}
			out, plain := outside(t, p, testPhone(1).Key)
			if !reflect.DeepEqual(plain, tc.want) {
				t.Fatalf("contents = %v\nwant %v", plain, tc.want)
			}
			wantAPS := map[string]any{
				"alert":              map[string]any{"title": "号码托管", "body": "有一条新通知"},
				"mutable-content":    1.0,
				"interruption-level": tc.level,
			}
			if tc.sound != "" {
				wantAPS["sound"] = tc.sound
			}
			if len(out) != 2 || !reflect.DeepEqual(out["aps"], wantAPS) {
				t.Fatalf("Apple sees %v\nwant aps %v and h", out, wantAPS)
			}
			if bytes.Contains(p.Payload, []byte("badge")) {
				t.Fatal("a push carries a badge")
			}
		})
	}
}

func TestNothingPlainOutside(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeAPNs{}
		a, _ := newApple(f, testPhone(1))
		for _, tc := range alertCases(t) {
			if err := a.Send(t.Context(), tc.note); err != nil {
				t.Fatal(err)
			}
		}
		cfg := Config{Rules: DefaultRules(), Apple: AppleConfig{Configured: true}}
		n := appleNotifier(a, &cfg)
		n.Call(ringEvent(time.Now(), time.Time{}))
		synctest.Wait()
		pushes := f.sent()
		if len(pushes) != len(alertCases(t))+1 {
			t.Fatalf("%d pushes", len(pushes))
		}
		for _, p := range pushes {
			seen := string(p.Payload) + p.Topic + p.CollapseID
			for _, private := range []string{"13800001001", "张师傅", "95588", "某银行", "网银", "384921", "发烧", "快递", "主号", testCard} {
				if strings.Contains(seen, private) {
					t.Fatalf("Apple can read %q in %s", private, seen)
				}
			}
		}
	})
}

func TestTokenGoneForgotten(t *testing.T) {
	gone := testPhone(1)
	f := &fakeAPNs{fail: func(p apns.Push) error {
		if p.Token == gone.VoIPToken || p.Token == gone.AlertToken {
			return &apns.Error{Status: 410, Reason: "Unregistered"}
		}
		return nil
	}}
	a, l := newApple(f, gone, testPhone(2))
	r := Ring{CardID: testCard, RecordID: 42, StartedAt: time.Now(), Until: time.Now().Add(20 * time.Second)}
	if err := a.Ring(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if err := a.Send(t.Context(), TestNote(KindApple)); err != nil {
		t.Fatal(err)
	}
	want := []string{fmt.Sprint(1, true, gone.VoIPToken), fmt.Sprint(1, false, gone.AlertToken)}
	if !slices.Equal(l.forgot, want) {
		t.Fatalf("forgot %q, want %q", l.forgot, want)
	}
	sent := byToken(f.sent())
	if _, ok := sent[testPhone(2).VoIPToken]; !ok {
		t.Fatal("phone 2 missed the call")
	}
	if _, ok := sent[testPhone(2).AlertToken]; !ok {
		t.Fatal("phone 2 missed the notification")
	}
	if err, _ := l.failure(1); err == nil {
		t.Fatal("phone 1's failure not recorded")
	}
	if err, ok := l.failure(2); !ok || err != nil {
		t.Fatalf("phone 2 = %v, want recorded as working", err)
	}
}

func TestPartialFailure(t *testing.T) {
	down := &apns.Error{Status: 503, Reason: "ServiceUnavailable"}
	f := &fakeAPNs{fail: func(p apns.Push) error {
		if p.Token == testPhone(1).AlertToken {
			return down
		}
		return nil
	}}
	a, l := newApple(f, testPhone(1), testPhone(2))
	if err := a.Send(t.Context(), TestNote(KindApple)); err != nil {
		t.Fatalf("one phone got it, yet %v", err)
	}
	if err, _ := l.failure(1); err == nil {
		t.Fatal("phone 1's failure not recorded")
	}
	if err, ok := l.failure(2); !ok || err != nil {
		t.Fatalf("phone 2 = %v", err)
	}

	f.setFail(func(apns.Push) error { return down })
	err := a.Send(t.Context(), TestNote(KindApple))
	if _, retry := retryable(err, 0); err == nil || !retry || !strings.Contains(err.Error(), "手机1") || !strings.Contains(err.Error(), "手机2") {
		t.Fatalf("both down: %v, retry %v", err, retry)
	}

	f.setFail(func(apns.Push) error { return &apns.Error{Status: 400, Reason: "BadTopic"} })
	if _, retry := retryable(a.Send(t.Context(), TestNote(KindApple)), 0); retry {
		t.Fatal("retrying a push Apple refused")
	}

	a.Credentials = func(context.Context) (apns.Credentials, bool, error) { return apns.Credentials{}, false, nil }
	if _, retry := retryable(a.Send(t.Context(), TestNote(KindApple)), 0); retry {
		t.Fatal("retrying without a key")
	}
}

func TestTwoCards(t *testing.T) {
	f := &fakeAPNs{}
	a, _ := newApple(f, testPhone(1))
	cases := alertCases(t)
	for _, cards := range []int{1, 2} {
		a.Cards = func() int { return cards }
		if err := a.Send(t.Context(), cases[0].note); err != nil {
			t.Fatal(err)
		}
		_, plain := outside(t, f.sent()[cards-1], testPhone(1).Key)
		if _, has := plain["subtitle"]; has != (cards == 2) {
			t.Fatalf("%d cards: subtitle %v", cards, plain["subtitle"])
		}
	}
}

func TestLongSMSFits(t *testing.T) {
	f := &fakeAPNs{}
	a, _ := newApple(f, testPhone(1))
	body := strings.Repeat("长", 3000)
	if err := a.Send(t.Context(), MessageNote(store.Message{Sender: "95588", Body: body, Complete: true}, "", "", false)); err != nil {
		t.Fatal(err)
	}
	p := f.sent()[0]
	if len(p.Payload) > 4096 {
		t.Fatalf("payload %d bytes, Apple takes 4096", len(p.Payload))
	}
	_, plain := outside(t, p, testPhone(1).Key)
	got := plain["body"].(string)
	if !strings.HasSuffix(got, "…") || !strings.HasPrefix(body, strings.TrimSuffix(got, "…")) || utf8.RuneCountInString(got) < 500 {
		t.Fatalf("body cut to %d characters", utf8.RuneCountInString(got))
	}
}

// TestAppleGetsCodeAtOnce: like Bark, Apple pushes a code without waiting
// for the message's category.
func TestAppleGetsCodeAtOnce(t *testing.T) {
	st, ctx, now := openStore(t), t.Context(), time.Now()
	if _, err := st.SaveSegment(ctx, store.Segment{PDUHash: "sms", PDU: "p", Sender: "10086", SentAt: now,
		ReceivedAt: now, Total: 1, Seq: 1, Body: "(验证密码)123456，5分钟内有效"}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.AssemblePending(ctx, now, time.Hour, nil)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	cfg := Config{Rules: DefaultRules(), Apple: AppleConfig{Configured: true}, Telegram: testConfig("")}
	n := appleNotifier(nil, &cfg)
	n.Store = st
	n.ClassifierReady = func(context.Context) bool { return true }
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.pushMessage(ctx, rows[0].ID)
	}()
	select {
	case note := <-n.queues[KindApple]:
		if note.Code != "123456" || len(n.queues[KindTelegram]) != 0 {
			t.Fatal("missing code or other channel pushed early")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Apple waited for classification")
	}
	if err := st.SetCategory(ctx, rows[0].ID, classify.Verification, classify.SourceLLM, now); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if len(n.queues[KindApple]) != 0 || len(n.queues[KindTelegram]) != 1 {
			t.Fatal("duplicate Apple push or missed the other channel")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("notification still pending")
	}
}

func TestAppleChannel(t *testing.T) {
	if KindApple.Label() != "苹果推送" || Kinds[len(Kinds)-1] != KindApple {
		t.Fatal("Apple should be the last channel, labelled 苹果推送")
	}
	cfg := Config{}
	if cfg.Ready(KindApple) || cfg.Any() {
		t.Fatal("Apple ready without a key")
	}
	cfg.Apple.Configured = true
	if !cfg.Ready(KindApple) || !cfg.Any() {
		t.Fatal("Apple not ready with a key")
	}
	n := &Notifier{}
	if _, retry := retryable(n.Send(t.Context(), KindApple, cfg, TestNote(KindApple)), 0); retry {
		t.Fatal("retrying with Apple not wired up")
	}
}

// The call screen gets the class 0 SMS that came with a call, but never so
// much of it that Apple refuses the push.
func TestRingText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeAPNs{}
		a, _ := newApple(f, testPhone(1))
		cfg := Config{Rules: DefaultRules(), Apple: AppleConfig{Configured: true}}
		n := appleNotifier(a, &cfg)
		e := ringEvent(time.Now(), time.Time{})
		for i, tc := range []struct {
			flash []service.FlashText
			want  any
		}{
			{nil, nil},
			{[]service.FlashText{{Text: "快递到楼下了"}, {Text: "请接一下"}}, "快递到楼下了\n请接一下"},
			{[]service.FlashText{{Text: "【某银行】验证码 384921，稍后来电核实"}}, "【某银行】验证码 ••••••，稍后来电核实"},
			{[]service.FlashText{{Text: strings.Repeat("\x01", 300)}, {Text: "看不到"}}, strings.Repeat("\x01", ringTextLen) + "…"},
		} {
			e.Flash = tc.flash
			n.Call(e)
			synctest.Wait()
			pushes := f.sent()
			if len(pushes) != i+1 {
				t.Fatalf("%d pushes, want %d", len(pushes), i+1)
			}
			if _, plain := outside(t, pushes[i], testPhone(1).Key); plain["text"] != tc.want {
				t.Errorf("text %q, want %q", plain["text"], tc.want)
			}
			if size := len(pushes[i].Payload); size > 5120 {
				t.Errorf("payload of %d bytes", size)
			}
		}
	})
}
