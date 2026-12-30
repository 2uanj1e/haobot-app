package web

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/store"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

type holdCall struct{}

func (holdCall) AnswerAfter(context.Context, string, string, service.AssistantRates) (time.Duration, bool) {
	return 0, false
}
func (holdCall) Ready(string) (bool, error)                         { return true, nil }
func (holdCall) Handle(_ context.Context, c *service.AssistantCall) { <-c.Done() }

func awaitCall(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !condition() {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("timed out waiting for simulated call state")
		}
	}
}

func phoneCallServer(t *testing.T, change ...func(*service.Options)) (*Server, *simmodem.Device) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "calls.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	conf := settings.New(st, nil)
	prev := simmodem.Default
	simmodem.Default = simmodem.NewHub(1)
	dev := simmodem.Default.Device("sim0")
	log := slog.New(slog.DiscardHandler)
	opts := service.Options{Storage: "ME", PollInterval: time.Hour, Assistant: holdCall{}, VoiceRecovery: time.Millisecond}
	for _, c := range change {
		c(&opts)
	}
	m := service.NewManager(opts, nil, transport.KindSim, st, log)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		awaitCall(t, func() bool { return len(m.Services()) == 0 && !dev.ATOpen() && !dev.AudioOpen() })
		simmodem.Default = prev
	})
	awaitCall(t, func() bool { s := m.Device(dev.IMEI()); return s != nil && s.Snapshot().SMSReady })
	srv, err := New(Deps{Store: st, Settings: conf, Devices: m, Log: log, Calls: conf.Calls})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddAppDevice(ctx, "test", hashToken("test-phone"), time.Now()); err != nil {
		t.Fatal(err)
	}
	return srv, dev
}

func phoneAction(t *testing.T, h http.Handler, path, body string, generation ...string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-phone")
	req.Header.Set("X-Call-Operation", "test-"+path)
	req.Header.Set("X-Call-State", "ringing")
	req.Header.Set("X-Call-Generation", "absent")
	if len(generation) > 0 {
		req.Header.Set("X-Call-Generation", generation[0])
	}
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	return res.Code, strings.TrimSpace(res.Body.String())
}

func TestDecline(t *testing.T) {
	s, dev := phoneCallServer(t)
	h := s.Handler()
	path := "/api/devices/" + dev.IMEI() + "/call/decline"
	svc := s.Devices.Device(dev.IMEI())
	for _, tc := range []struct {
		choice       string
		global, card bool
		want         string
	}{
		{"assistant", true, true, "assistant"}, {"hangup", true, true, "rejected"}, {"assistant", false, true, "rejected"}, {"assistant", true, false, "rejected"},
	} {
		cfg := callrules.DefaultConfig()
		cfg.Decline = tc.choice
		if err := s.Settings.SetCalls(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		s.AssistantUsable = func(ctx context.Context, id string) bool { return id == dev.IMEI() && tc.global && tc.card }
		if err := dev.IncomingCall("13900000002"); err != nil {
			t.Fatal(err)
		}
		awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
		id := svc.Snapshot().Calls[0].RecordID
		code, body := phoneAction(t, h, path, "{}", svc.Snapshot().Calls[0].Generation)
		if code != 200 || body != `{"handledBy":"`+tc.want+`"}` {
			t.Fatalf("%+v: HTTP %d %s", tc, code, body)
		}
		rec, err := s.Store.GetCall(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "assistant" {
			if rec.HandledBy != "assistant" || rec.AnsweredAt.IsZero() {
				t.Fatal("assistant did not answer")
			}
			if code, body := phoneAction(t, h, path, "{}"); code != 422 || !strings.Contains(body, "没有正在响铃的来电") {
				t.Fatalf("active call: %d %s", code, body)
			}
			if err := svc.Hangup(t.Context()); err != nil {
				t.Fatal(err)
			}
		} else if rec.Status != "rejected" || !rec.AnsweredAt.IsZero() || rec.HandledBy == "assistant" {
			t.Fatalf("rejection: %+v", rec)
		}
	}
	code, body := phoneAction(t, h, path, "{}")
	var problem apiError
	if code != 422 || json.Unmarshal([]byte(body), &problem) != nil || problem.Error != "没有正在响铃的来电" {
		t.Fatalf("idle decline: %d %s", code, body)
	}
}

// socketRecorder gives the WebSocket upgrader a real duplex stream without a TCP listener.
type socketRecorder struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w *socketRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

func TestPhoneCalls(t *testing.T) {
	s, dev := phoneCallServer(t)
	h := s.Handler()
	prefix := "/api/devices/" + dev.IMEI() + "/call/"
	for _, action := range []string{"dial", "answer", "hangup", "dtmf", "assistant", "assistant/skip", "takeover", "decline"} {
		code, _ := phoneAction(t, h, prefix+action, "{}")
		if code != 200 && code != 422 {
			t.Errorf("%s: %d", action, code)
		}
	}
	// A valid destination reaches the dial handler, while the incoming call keeps the simulator busy.
	if err := dev.IncomingCall("13900000002"); err != nil {
		t.Fatal(err)
	}
	svc := s.Devices.Device(dev.IMEI())
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
	code, body := phoneAction(t, h, prefix+"dial", `{"to":"13900000002"}`)
	if code != 422 || !strings.Contains(body, "已经有一通电话在进行中") {
		t.Fatalf("busy dial: %d %s", code, body)
	}
	if err := svc.Hangup(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := dev.IncomingCall("13900000003"); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
	if err := svc.AnswerWithAssistant(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return svc.Snapshot().Assistant.Active })
	req := httptest.NewRequestWithContext(t.Context(), "GET", prefix+"audio", nil)
	req.Header = http.Header{"Authorization": {"Bearer test-phone"}, "Connection": {"Upgrade"}, "Upgrade": {"websocket"}, "Sec-Websocket-Version": {"13"}, "Sec-Websocket-Key": {"dGhlIHNhbXBsZSBub25jZQ=="}}
	req.Header.Set("X-Call-Generation", svc.Snapshot().Calls[0].Generation)
	req.Header.Set("X-Call-State", "assistant")
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	w := &socketRecorder{httptest.NewRecorder(), server}
	done := make(chan struct{})
	go func() { defer close(done); h.ServeHTTP(w, req) }()
	awaitCall(t, func() bool {
		select {
		case <-done:
			return true
		default:
			return s.Devices.Device(dev.IMEI()).Snapshot().Audio.Listeners == 1
		}
	})
	client.Close()
	<-done
	if w.Code != 101 || w.Header().Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("websocket upgrade: %d", w.Code)
	}
}
