package simmodem_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/notify"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/simmodem"
)

// TestBarkChainOnSimulator follows a missed call and an SMS to the Bark HTTP request.
func TestBarkChainOnSimulator(t *testing.T) {
	const number, key, link = "13900000003", "test-device-key", "https://h.example.com:8443"
	pushes := make(chan map[string]string, 3)
	events := make(chan service.CallEvent, 2)
	t.Cleanup(func() {
		if len(events) != 0 || len(pushes) != 0 {
			t.Error("received unexpected extra call events or pushes")
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var fields map[string]string
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			t.Error(err)
		}
		select {
		case pushes <- fields:
		default:
			t.Error("received extra Bark pushes")
		}
		io.WriteString(w, `{"code":200}`)
	}))
	t.Cleanup(server.Close)
	cfg := notify.Config{Rules: notify.DefaultRules(), Bark: notify.BarkConfig{
		Enabled: true, Server: server.URL, Key: key, Link: link,
	}}
	cfg.Rules.Ringing = true
	n := &notify.Notifier{Config: func(context.Context) (notify.Config, error) { return cfg, nil }}
	_, m, _ := startSimulator(t, 1, n, func(event service.CallEvent) {
		select {
		case events <- event:
		default:
			t.Error("received extra service call events")
		}
		n.Call(event)
	})
	nextPush := func() map[string]string {
		t.Helper()
		eventually(t, 10*time.Second, func() bool { return len(pushes) > 0 })
		return <-pushes
	}
	nextEvent := func(kind string) service.CallEvent {
		t.Helper()
		eventually(t, 10*time.Second, func() bool { return len(events) > 0 })
		e := <-events
		if e.Kind != kind || e.Record.Number != number || e.Record.ID == 0 {
			t.Fatalf("unexpected %s event, record %d, number %q", e.Kind, e.Record.ID, e.Record.Number)
		}
		return e
	}
	eventually(t, 10*time.Second, func() bool { return online(m) == 1 })
	dev := simmodem.Default.Device("sim0")
	svc := m.Device(dev.IMEI())
	if svc == nil {
		t.Fatal("sim0 missing from the manager")
	}
	requireOK(t, dev.IncomingCall(number))
	ring := nextPush()
	recordID := nextEvent(service.CallEventRinging).Record.ID
	if ring["id"] != fmt.Sprintf("call-%d", recordID) || ring["device_key"] != key ||
		ring["call"] != "1" || ring["level"] != "timeSensitive" || ring["url"] != link+"/calls" {
		t.Fatalf("incorrect ringing push for record %d", recordID)
	}
	eventually(t, 10*time.Second, func() bool {
		calls := svc.Snapshot().Calls
		return len(calls) == 1 && calls[0].Number == number && calls[0].Incoming && calls[0].State == modem.CallIncoming
	})
	requireOK(t, dev.RemoteHangup())
	missed := nextPush()
	if nextEvent(service.CallEventMissed).Record.ID != recordID || missed["id"] != ring["id"] {
		t.Fatalf("missed call did not reuse ringing record %d and its Bark id", recordID)
	}
	if _, ok := missed["call"]; ok {
		t.Error("missed-call push included the call field")
	}

	requireOK(t, dev.ReceiveSMS("10690000", "【测试】验证码 654321，5 分钟内有效。"))
	if sms := nextPush(); sms["copy"] != "654321" || sms["url"] != link+"/messages" {
		t.Error("SMS push did not carry the verification code and messages link")
	}
}
