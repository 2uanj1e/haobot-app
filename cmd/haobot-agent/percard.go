package main

import (
	"context"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
	"github.com/f0rmatting/haobot/internal/agent/service"
	"github.com/f0rmatting/haobot/internal/agent/settings"
)

// screen applies the owner's preferences before the assistant warms a model or answers.
type screen struct {
	service.Assistant
	on     func(context.Context, string) bool
	rules  func(context.Context) (callrules.Config, error)
	busy   func(string) bool
	usable func(context.Context) bool
	now    func() time.Time
}

func (s screen) decision(ctx context.Context, number string) callrules.Decision {
	cfg, err := s.rules(ctx)
	if err != nil {
		return callrules.Decision{}
	}
	return cfg.Decide(number, s.now())
}

func (s screen) AnswerAfter(ctx context.Context, deviceID, number string, rates service.AssistantRates) (time.Duration, bool) {
	if !s.on(ctx, deviceID) {
		return 0, false
	}
	action := s.decision(ctx, number).Action
	if action == callrules.Ring || action == callrules.Hangup {
		return 0, false
	}
	delay, ok := s.Assistant.AnswerAfter(ctx, deviceID, number, rates)
	if ok && (action == callrules.Assistant || (s.busy != nil && s.busy(deviceID))) {
		return 0, true
	}
	return delay, ok
}

func (s screen) Reject(ctx context.Context, deviceID, number string) bool {
	return s.decision(ctx, number).Action == callrules.Hangup
}

// notification applies the current rules once, before the event is queued.
func (s screen) notification(e service.CallEvent) (service.CallEvent, bool) {
	if e.Kind == service.CallEventNote || e.Kind == service.CallEventMissed {
		// A note or missed call in quiet mode stays as quiet as the ringing was.
		e.Quiet = s.decision(context.Background(), e.Record.Number).Quiet
		return e, true
	}
	if e.Kind != service.CallEventRinging && e.Kind != service.CallEventAssistant {
		return e, true
	}
	d := s.decision(context.Background(), e.Record.Number)
	if d.Action == callrules.Hangup {
		return e, false
	}
	// Quiet mode defaults to Assistant. Still deliver the passive ringing
	// notification, but keep the subsequent assistant alert suppressed.
	if d.Quiet {
		e.Quiet = true
		return e, e.Kind == service.CallEventRinging
	}
	return e, d.Action != callrules.Assistant
}

func (s screen) assistantUsable(ctx context.Context, deviceID string) bool {
	return s.on(ctx, deviceID) && s.usable(ctx)
}

func assistantConfigured(ctx context.Context, conf *settings.Settings) bool {
	cfg, err := conf.Assistant(ctx)
	if err != nil || !cfg.Enabled || cfg.Validate() != nil {
		return false
	}
	llm, err := conf.LLM(ctx)
	if err != nil || cfg.Key(llm) == "" {
		return false
	}
	_, err = cfg.Endpoint(llm)
	return err == nil
}

func otherCardBusy(devices *service.Manager, id string) bool {
	for _, svc := range devices.Services() {
		snap := svc.Snapshot()
		if snap.Device.ID == id || snap.Assistant.Active {
			continue
		}
		for _, call := range snap.Calls {
			if !call.AnsweredAt.IsZero() {
				return true
			}
		}
	}
	return false
}
