package service

import (
	"context"
	"errors"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/callrules"
	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// CallEventAssistant marks the assistant answering a ringing call.
const CallEventAssistant = "assistant"

// rejectByRule runs on the modem's service goroutine. CHUP ends the entire
// line, so when another call is present it requires CallHoldLine to reject
// only the waiting call.
func (s *Service) rejectByRule(ctx context.Context, m *modem.Modem, t *trackedCall) bool {
	if s.opts.Screen == nil || !s.opts.Screen(ctx, s.DeviceID(), t.info.Number) {
		return false
	}
	var err error
	if len(s.calls.tracked) > 1 {
		hl, ok := s.line(m).(CallHoldLine)
		if !ok {
			return false
		}
		err = hl.HangupCall(ctx, t.info.ID)
	} else {
		err = s.line(m).Hangup(ctx) // handoff: host voice, see host_voice.go
	}
	if err != nil {
		s.note(ctx, "warn", "按规则挂断失败")
		return false
	}
	t.rejected = true
	if err := s.store.SetCallHandler(ctx, t.info.RecordID, callrules.HandledByRule); err != nil {
		s.log.Warn("save rule handler", "error", err)
	}
	// The owner can see the number in the local event history.
	if err := s.store.AddEvent(ctx, "info", "按规则挂断："+displayNumber(t.info.Number)); err != nil {
		s.log.Warn("save rule event", "error", err)
	}
	s.hub.Publish(TopicEvents)
	return true
}

// Decline resolves the ringing call and any fallback hangup on the same
// service goroutine. A stale decline must never hang up an answered call.
func (s *Service) Decline(ctx context.Context, toAssistant bool) (string, error) {
	toAssistant = toAssistant && s.opts.Assistant != nil
	operate := s.Do
	if toAssistant {
		operate = s.doPickup
	}
	handled := "rejected"
	err := operate(ctx, func(ctx context.Context, m *modem.Modem) error {
		if !toAssistant {
			if err := s.refreshTarget(ctx, m); err != nil {
				return err
			}
		}
		t := s.ringingTarget(ctx)
		if t == nil || !s.allowed(ctx, t, "ringing") || t.rejected || t.byAI {
			return errors.New("没有正在响铃的来电")
		}
		if len(s.calls.tracked) > 1 {
			hl, err := s.holdLine(m)
			if err != nil {
				return err
			}
			if err := hl.HangupCall(ctx, t.info.ID); err != nil {
				return friendly(err)
			}
			t.rejected = true
			t.aiAt = time.Time{}
			return s.updateCalls(ctx, m)
		}
		if toAssistant {
			err := s.assistantAnswer(ctx, m, t)
			if t.byAI {
				handled = store.HandledByAssistant
				return err
			}
		}
		if err := s.line(m).Hangup(ctx); err != nil { // handoff: host voice, see host_voice.go
			return friendly(err)
		}
		t.rejected = true
		t.aiAt = time.Time{}
		return s.updateCalls(ctx, m)
	})
	if err != nil {
		return "", err
	}
	return handled, nil
}
