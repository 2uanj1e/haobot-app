package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/assistant"
	"github.com/f0rmatting/haobot/internal/agent/callrules"
	"github.com/f0rmatting/haobot/internal/agent/secret"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

type cardTestAssistant struct {
	ctx            context.Context
	device, number string
	rates          service.AssistantRates
	answers        int
	ready          string
	handled        *service.AssistantCall
}

func (a *cardTestAssistant) AnswerAfter(ctx context.Context, device, number string, rates service.AssistantRates) (time.Duration, bool) {
	a.ctx, a.device, a.number, a.rates = ctx, device, number, rates
	a.answers++
	return 12 * time.Second, true
}

func (a *cardTestAssistant) Ready(device string) (bool, error) {
	a.ready = device
	return true, nil
}

func (a *cardTestAssistant) Handle(ctx context.Context, call *service.AssistantCall) {
	a.ctx, a.handled = ctx, call
}

func TestPerCard(t *testing.T) {
	inner := &cardTestAssistant{}
	ctx := t.Context()
	a := screen{Assistant: inner, on: func(got context.Context, device string) bool {
		if got != ctx {
			t.Fatal("card lookup lost request context")
		}
		return device == "on"
	}, rules: func(context.Context) (callrules.Config, error) { return callrules.DefaultConfig(), nil }, now: time.Now, busy: func(string) bool { return false }}
	if delay, ok := a.AnswerAfter(ctx, "off", "100", service.AssistantRates{}); delay != 0 || ok || inner.answers != 0 {
		t.Fatal("disabled card should skip automatic pick-up before consulting the assistant")
	}
	if delay, ok := a.AnswerAfter(ctx, "on", "123", service.AssistantRates{Hears: 16000, Speaks: 24000}); delay != 12*time.Second || !ok || inner.answers != 1 || inner.ctx != ctx || inner.device != "on" || inner.number != "123" || inner.rates != (service.AssistantRates{Hears: 16000, Speaks: 24000}) {
		t.Fatal("enabled card should forward the original call and delay")
	}
	if ok, err := a.Ready("off"); !ok || err != nil || inner.ready != "off" {
		t.Fatal("manual handoff should check the inner assistant")
	}
	call := &service.AssistantCall{DeviceID: "off"}
	inner.ctx = nil
	a.Handle(ctx, call)
	if inner.handled != call || inner.ctx != ctx {
		t.Fatal("manual handoff should reach the inner assistant")
	}
}

type timedTestAssistant struct {
	cardTestAssistant
	allow bool
}

func (a *timedTestAssistant) AnswerAfter(context.Context, string, string, service.AssistantRates) (time.Duration, bool) {
	a.answers++
	if !a.allow {
		return 0, false
	}
	return 20 * time.Second, true
}

func TestScreenAnswerAfter(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		action                       callrules.Action
		off, quiet, busy, deny, fail bool
		delay                        time.Duration
		ok, asked                    bool
	}{
		{name: "card disabled", off: true}, {name: "ring before busy", action: callrules.Ring, busy: true}, {name: "hangup", action: callrules.Hangup},
		{name: "assistant", action: callrules.Assistant, ok: true, asked: true}, {name: "limit", action: callrules.Assistant, deny: true, asked: true},
		{name: "quiet", quiet: true, ok: true, asked: true}, {name: "busy", busy: true, ok: true, asked: true},
		{name: "quiet limit", quiet: true, deny: true, asked: true}, {name: "busy limit", busy: true, deny: true, asked: true},
		{name: "default", delay: 20 * time.Second, ok: true, asked: true}, {name: "read error", fail: true, delay: 20 * time.Second, ok: true, asked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := callrules.DefaultConfig()
			cfg.Quiet.Enabled = tc.quiet
			if tc.action != "" {
				cfg.Rules = []callrules.Rule{{Number: "100", Action: tc.action}}
			}
			inner := &timedTestAssistant{allow: !tc.deny}
			s := screen{Assistant: inner, on: func(context.Context, string) bool { return !tc.off }, rules: func(context.Context) (callrules.Config, error) {
				if tc.fail {
					return callrules.Config{}, errors.New("read failed")
				}
				return cfg, nil
			}, now: func() time.Time { return time.Date(2026, 12, 14, 3, 0, 0, 0, callrules.Zone) }, busy: func(string) bool { return tc.busy }}
			delay, ok := s.AnswerAfter(t.Context(), "card", "100", service.AssistantRates{})
			if delay != tc.delay || ok != tc.ok || (inner.answers == 1) != tc.asked {
				t.Fatalf("delay %v ok %v calls %d", delay, ok, inner.answers)
			}
			if s.Reject(t.Context(), "card", "100") != (tc.action == callrules.Hangup) {
				t.Fatal("reject decision")
			}
		})
	}
}

func TestScreenNotification(t *testing.T) {
	cfg := callrules.DefaultConfig()
	s := screen{rules: func(context.Context) (callrules.Config, error) { return cfg, nil }, now: func() time.Time { return time.Date(2026, 12, 14, 3, 0, 0, 0, callrules.Zone) }}
	for _, tc := range []struct {
		kind        string
		action      callrules.Action
		quiet, send bool
	}{
		{service.CallEventRinging, "", true, true},
		{service.CallEventRinging, callrules.Ring, true, true},
		{service.CallEventRinging, callrules.Hangup, true, false},
		{service.CallEventAssistant, "", true, false},
		{service.CallEventRinging, callrules.Assistant, false, false},
		{service.CallEventRinging, callrules.Hangup, false, false},
		{service.CallEventAssistant, callrules.Assistant, false, false},
		{service.CallEventRinging, callrules.Ring, false, true},
		{service.CallEventAssistant, "", false, true},
		{service.CallEventMissed, "", true, true},
		{service.CallEventNote, "", true, true},
	} {
		cfg.Rules = nil
		if tc.action != "" {
			cfg.Rules = []callrules.Rule{{Number: "100", Action: tc.action}}
		}
		cfg.Quiet.Enabled = tc.quiet
		e, send := s.notification(service.CallEvent{Kind: tc.kind, Record: store.CallRecord{Number: "100"}})
		quiet := tc.quiet && tc.kind != service.CallEventAssistant
		if send != tc.send || send && e.Quiet != quiet {
			t.Errorf("%+v: send %v, quiet %v", tc, send, e.Quiet)
		}
	}
}

func TestScreenFocusRinging(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, callrules.Zone)
	cfg := callrules.DefaultConfig()
	cfg.Quiet.Override, cfg.Quiet.Source, cfg.Quiet.Until = "on", "focus", now.Add(time.Hour).Format(time.RFC3339)
	s := screen{
		rules: func(context.Context) (callrules.Config, error) { return cfg, nil },
		now:   func() time.Time { return now },
	}
	ring := service.CallEvent{Kind: service.CallEventRinging}
	during, send := s.notification(ring)
	if !send || !during.Quiet {
		t.Fatal("active Focus must deliver a quiet ringing notification even with the schedule disabled")
	}
	now = now.Add(time.Hour)
	after, send := s.notification(ring)
	if !send || after.Quiet {
		t.Fatal("ringing should return to normal when Focus expires")
	}
}

func TestScreenAssistantUsable(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "config.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box, err := secret.Load(filepath.Join(dir, "local.key"))
	if err != nil {
		t.Fatal(err)
	}
	conf := settings.New(st, box)
	s := screen{on: conf.AssistantOn, usable: func(ctx context.Context) bool { return assistantConfigured(ctx, conf) }}
	cfg := assistant.DefaultConfig()
	cfg.URL = "wss://example.test"
	cfg.Enabled = true
	if err := conf.SetAssistant(ctx, cfg, nil); err != nil {
		t.Fatal(err)
	}
	if s.assistantUsable(ctx, "one") {
		t.Fatal("missing key accepted")
	}
	key := "test-value"
	if err := conf.SetAssistant(ctx, cfg, &key); err != nil {
		t.Fatal(err)
	}
	if !s.assistantUsable(ctx, "one") {
		t.Fatal("configured assistant unavailable")
	}
	if err := conf.SetAssistantOn(ctx, "two", false); err != nil {
		t.Fatal(err)
	}
	if s.assistantUsable(ctx, "two") {
		t.Fatal("disabled card accepted")
	}
	cfg.Enabled = false
	if err := conf.SetAssistant(ctx, cfg, nil); err != nil {
		t.Fatal(err)
	}
	if s.assistantUsable(ctx, "one") {
		t.Fatal("global off accepted")
	}
}
