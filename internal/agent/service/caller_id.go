package service

import (
	"context"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

// A blank first CLCC result can precede CLIP. Don't publish a ringing
// snapshot or warm the assistant until the number is resolved.
func (s *Service) identifyCaller(ctx context.Context, m *modem.Modem, t *trackedCall, c modem.Call, now time.Time, lone bool) bool {
	if t.identified {
		return false
	}
	if c.Number == "" && now.Sub(t.info.StartedAt) < 2*time.Second && c.State != modem.CallActive {
		return false
	}
	if t.info.Number == "" && c.Number != "" {
		t.info.Number = c.Number
		if err := s.store.ResolveCaller(ctx, t.info.RecordID, c.Number); err != nil {
			s.log.Warn("caller ID update failed")
		}
	}
	t.identified = true
	s.matchFlashes(now) // handoff: see flash.go; a rejected call takes its own along
	if c.State != modem.CallIncoming && c.State != modem.CallWaiting {
		return false
	}
	if s.rejectByRule(ctx, m, t) {
		return true
	}
	s.note(ctx, "info", "来电："+displayNumber(t.info.Number))
	s.scheduleAssistant(ctx, t)
	s.callEventAt(ctx, CallEventRinging, t.info.RecordID, t.aiAt, s.flashesOf(t.info.Generation))
	s.hub.Publish(TopicCalls)
	return false
}
