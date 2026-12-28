package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

func TestStalePhoneActions(t *testing.T) {
	s, d := phoneCallServer(t)
	ctx := t.Context()
	svc := s.Devices.Device(d.IMEI())
	if err := d.IncomingCall("101"); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
	gen := svc.Snapshot().Calls[0].Generation
	if gen == "" {
		t.Error("missing call generation")
	}
	if err := d.RemoteHangup(); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 0 })
	if err := d.IncomingCall("102"); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
	for _, action := range []string{"assistant/skip", "answer", "decline", "hangup", "assistant", "takeover", "dtmf"} {
		req := httptest.NewRequestWithContext(ctx, "POST", "/api/devices/"+d.IMEI()+"/call/"+action, strings.NewReader(`{"key":"1"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer test-phone")
		req.Header.Set("X-Call-Generation", gen)
		req.Header.Set("X-Call-State", "ringing")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		if w.Code == 200 {
			t.Errorf("stale %s accepted", action)
		}
	}
	if calls := svc.Snapshot().Calls; len(calls) != 1 || calls[0].Number != "102" || !calls[0].AnsweredAt.IsZero() {
		t.Error("replacement affected")
	}
}

func TestRuleCallbackAPI(t *testing.T) {
	s, d := phoneCallServer(t)
	ctx := t.Context()
	for _, n := range []string{"101", "102"} {
		c, err := s.Store.StartCall(ctx, store.CallRecord{DeviceID: d.IMEI(), Number: n, Direction: "in", Status: "rejected", StartedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if n == "101" {
			s.Store.SetCallHandler(ctx, c.ID, "rule")
		}
	}
	w := httptest.NewRecorder()
	s.callbacks(w, httptest.NewRequest("GET", "/api/calls/callbacks", nil))
	if strings.Contains(w.Body.String(), `"number":"101"`) || !strings.Contains(w.Body.String(), `"number":"102"`) {
		t.Fatal("incorrect callbacks")
	}
}

func TestLiveQuietDecision(t *testing.T) {
	s, d := phoneCallServer(t)
	svc := s.Devices.Device(d.IMEI())
	if err := d.IncomingCall("101"); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
	cfg := callrules.DefaultConfig()
	cfg.Quiet.Enabled = true
	s.Calls = func(context.Context) (callrules.Config, error) { return callrules.Config{}, context.DeadlineExceeded }
	unavailable, err := s.devices(httptest.NewRequest("GET", "/api/status", nil), nil)
	if err != nil || !unavailable[0].Calls[0].Silent {
		t.Fatal("rules failure must stay silent")
	}
	s.Calls = func(context.Context) (callrules.Config, error) { return cfg, nil }
	for _, enabled := range []bool{true, false} {
		cfg.Quiet.Enabled = enabled
		now := time.Now().In(callrules.Zone)
		cfg.Quiet.From = now.Add(-time.Hour).Format("15:04")
		cfg.Quiet.To = now.Add(time.Hour).Format("15:04")
		devs, err := s.devices(httptest.NewRequest("GET", "/api/status", nil), nil)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(devs)
		if !strings.Contains(string(data), fmt.Sprintf(`"silent":%t`, enabled)) {
			t.Error("wrong gateway quiet decision")
		}
	}
}

func TestUnpairDuringAudio(t *testing.T) {
	s, d := phoneCallServer(t)
	svc := s.Devices.Device(d.IMEI())
	if err := d.IncomingCall("10010"); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
	if err := svc.AnswerWithAssistant(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return svc.Snapshot().Assistant.Active })
	phones, err := s.Store.AppDevices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	a := service.CallTarget{Phone: phones[0].ID, Generation: svc.Snapshot().Calls[0].Generation, State: "assistant"}
	stream, err := svc.AttachCallAudio(a, pcm.Narrow)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := phoneAction(t, s.Handler(), "/api/app/unpair", "{}"); code != 200 {
		t.Fatal(code)
	}
	select {
	case <-stream.Done():
	default:
		t.Fatal("socket survived unpair")
	}
	if svc.Snapshot().Audio.Listeners != 0 {
		t.Fatal("listener not detached")
	}
	if _, err := svc.AttachCallAudio(a, pcm.Narrow); err == nil {
		t.Fatal("revoked phone reconnected")
	}
}

func TestPhoneDialOperation(t *testing.T) {
	s, d := phoneCallServer(t)
	h := s.Handler()
	request := func(action, operation string, want int) string {
		t.Helper()
		body := "{}"
		if action == "dial" {
			body = `{"to":"13900000000"}`
		}
		req := httptest.NewRequest("POST", "/api/devices/"+d.IMEI()+"/call/"+action, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-phone")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Call-Operation", operation)
		req.Header.Set("X-Call-Stream", "page")
		req.Header.Set("X-Call-State", "owned")
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s status %d, expected %d", action, res.Code, want)
		}
		return res.Body.String()
	}
	// End may arrive before Dial on another connection.
	request("hangup", "late", 200)
	request("dial", "late", 422)
	request("dial", "only", 200)
	if !strings.Contains(request("dial-status", "only", 200), "placed") {
		t.Fatal("accepted leg not found")
	}
	request("hangup", "only", 200)
	if !strings.Contains(request("dial-status", "only", 200), "ended") {
		t.Fatal("leg not ended")
	}
	request("dial", "only", 422)
	if len(s.Devices.Device(d.IMEI()).Snapshot().Calls) != 0 {
		t.Fatal("unexpected redial")
	}
}

// The page may neither hold nor end a phone's call, so it has to know of it.
func TestOnlyThePageSeesAPhonesCallMarked(t *testing.T) {
	s, d := phoneCallServer(t)
	svc := s.Devices.Device(d.IMEI())
	if err := d.IncomingCall("101"); err != nil {
		t.Fatal(err)
	}
	awaitCall(t, func() bool { return len(svc.Snapshot().Calls) == 1 })
	gen := svc.Snapshot().Calls[0].Generation
	status := func(ctx context.Context) string {
		t.Helper()
		devices, err := s.devices(httptest.NewRequestWithContext(ctx, "GET", "/api/status", nil), nil)
		if err != nil || len(devices[0].Calls) != 1 {
			t.Fatal("no call in the status:", err)
		}
		data, _ := json.Marshal(devices)
		return string(data)
	}
	page := func() string { return status(t.Context()) }
	if strings.Contains(page(), "onPhone") {
		t.Error("marked while it rings")
	}
	if w := postPhoneCall(t, s, d.IMEI(), "answer", gen, "ringing", "{}"); w.Code != 200 {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	if strings.Contains(page(), "unowned") {
		t.Error("a phone's call is offered to the page")
	}
	if !strings.Contains(page(), `"onPhone":true`) {
		t.Error("the page is not told that a phone has the call")
	}
	own := svc.Snapshot().Calls[0].Owner.Phone
	for _, phone := range []int64{own, own + 1} {
		if strings.Contains(status(context.WithValue(t.Context(), phoneIDKey{}, phone)), "onPhone") {
			t.Error("a phone's status changed")
		}
	}
}
