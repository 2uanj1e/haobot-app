package service

import (
	"context"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// RedialInfo is immutable once published, like the rest of a Snapshot.
type RedialInfo struct {
	Attempt int        `json:"attempt"`
	NextAt  *time.Time `json:"nextAt,omitempty"`
}

// A redial lives only on the session goroutine. Each physical leg gets its own
// history row, but the client owns one continuous call until answer or cancel.
// In between legs the call exists only in the snapshot, never in CLCC.
type redialPlan struct {
	number string
	call   CallInfo
}

func (s *Service) Redial(ctx context.Context, number string) error {
	a := target(ctx)
	if a.Operation == "" || a.Stream == "" || a.Generation != "" {
		return errStaleCall
	}
	return s.dial(ctx, number, true)
}

func newRedial(d *pendingDial) *redialPlan {
	return &redialPlan{number: d.number, call: CallInfo{
		Generation: newGeneration(), Operation: d.target.Operation, Owner: d.target,
		Number: d.number, StartedAt: time.Now(), State: modem.CallDialing,
		Redial: &RedialInfo{Attempt: 1},
	}}
}

// Do not keep calling for a browser that has closed or a phone that has
// disconnected or lost access. A brief reconnect during the wait is fine.
func (s *Service) ownerListening(c CallInfo) bool {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	return s.speaker != nil && s.speaker.target.Generation == c.Generation &&
		c.Owner.sameOwner(s.speaker.target) && !s.revoked[c.Owner.Phone]
}

func (s *Service) retryAfter(c CallInfo, idle bool, now time.Time) bool {
	p := s.calls.redial
	if p == nil || c.Generation != p.call.Generation {
		return false
	}
	if !idle || !c.AnsweredAt.IsZero() {
		s.calls.redial = nil
		return false
	}
	next := now
	if s.calls.quietUntil.After(next) {
		next = s.calls.quietUntil
	}
	p.call = c
	p.call.State = modem.CallDialing
	p.call.Redial = &RedialInfo{Attempt: c.Redial.Attempt, NextAt: &next}
	return true
}

// Called after each successful line poll, including the one following Dial.
// A busy IMS peer may release the leg before we ever see it. Give CLCC time
// to catch up, and never issue another dial while an earlier leg is pending.
func (s *Service) redialGap(ctx context.Context, now time.Time) *CallInfo {
	p := s.calls.redial
	if p == nil {
		return nil
	}
	if len(s.calls.tracked) != 0 {
		for _, t := range s.calls.tracked {
			if t.info.Generation == p.call.Generation {
				if len(s.calls.tracked) != 1 || !t.info.AnsweredAt.IsZero() || t.info.State == modem.CallHeld {
					s.calls.redial = nil
				}
				return nil
			}
		}
		// A different call arrived in the gap. Do not apply a delayed
		// cancellation to it, even on a modem that reuses the slot ID.
		s.cancelGap()
		return nil
	}
	if d := s.calls.pending; d != nil && (s.host != nil || now.Sub(p.call.StartedAt) >= 5*time.Second) {
		s.calls.pending = nil
		// A very fast 486 can beat our first poll. The IMS line knows that
		// this attempt really was unanswered, so include it in the log.
		if line, ok := s.host.(redialOutcome); ok && line.CanRedial() {
			rec, err := s.store.StartCall(ctx, store.CallRecord{DeviceID: s.DeviceID(), Number: p.number,
				Direction: store.DirectionOut, Status: store.CallDialing, StartedAt: p.call.StartedAt})
			if err == nil {
				p.call.RecordID = rec.ID
				s.store.EndCall(ctx, rec.ID, store.CallCanceled, now)
				s.hub.Publish(TopicCalls)
			}
		}
		if d.cancelOnArrival || !s.retryAfter(p.call, true, now) {
			s.calls.redial = nil
			s.closeGeneration(p.call.Generation)
			return nil
		}
	}
	return &p.call
}

func (s *Service) cancelGap() {
	if p := s.calls.redial; p != nil {
		s.calls.redial = nil
		s.calls.pending = nil
		s.closeGeneration(p.call.Generation)
	}
}

// An End is a cancellation barrier even if the remote leg disappeared just
// before the poll performed by endTarget. Never hang up the next caller.
func (s *Service) cancelRedial(ctx context.Context) (gap bool) {
	p := s.calls.redial
	if p == nil {
		return false
	}
	a, scoped := ctx.Value(targetKey{}).(CallTarget)
	if scoped && (!a.matches(p.call) || !a.sameOwner(p.call.Owner) || a.State != "owned") {
		return false
	}
	if p.call.Redial.NextAt != nil {
		s.cancelGap()
		s.update(func(v *Snapshot) { v.Calls = nil })
		return true
	}
	if d := s.calls.pending; d != nil {
		d.cancelOnArrival = true
		return true
	}
	s.calls.redial = nil
	return false
}

type redialOutcome interface{ CanRedial() bool }

// Run on line changes and the normal poll tick, after a fresh empty poll.
// HTTP operations, including a hangup refreshing the line, never trigger one.
func (s *Service) redialTick(ctx context.Context, m *modem.Modem) {
	p := s.calls.redial
	if p == nil || p.call.Redial.NextAt == nil {
		return
	}
	next := *p.call.Redial.NextAt
	if time.Now().Before(next) || time.Now().Before(s.calls.quietUntil) {
		return
	}
	// A busy reply can arrive before the dial POST has even returned. Allow
	// the original client to open its audio socket, but never dial without it.
	listening := s.ownerListening(p.call)
	if !listening && time.Since(next) < 8*time.Second {
		return
	}
	// IMS can answer and hang up between two snapshots. Only the line
	// itself knows the outcome in that case.
	line, knowsOutcome := s.host.(redialOutcome)
	if ctx.Err() != nil || s.canCall() != nil || !listening || (knowsOutcome && !line.CanRedial()) ||
		s.calls.pending != nil || len(s.calls.tracked) != 0 {
		s.cancelGap()
		s.update(func(v *Snapshot) { v.Calls = nil })
		return
	}
	s.enableVoice(ctx, m)
	if err := s.line(m).Dial(ctx, p.number); err != nil {
		s.cancelGap()
		s.update(func(v *Snapshot) { v.Calls = nil })
		return
	}
	p.call.Redial = &RedialInfo{Attempt: p.call.Redial.Attempt + 1}
	p.call.StartedAt = time.Now()
	p.call.ID, p.call.RecordID = 0, 0
	s.calls.pending = &pendingDial{target: p.call.Owner, number: p.number, accepted: true, cancel: func() {}}
	s.startAudioFor(ctx, m, nil)
	if err := s.updateCalls(ctx, m); err != nil {
		s.calls.check = true
	}
}

// Keep the existing client audio path alive while no modem port is open.
// Reading media under audioMu also stops this worker on replacement or End.
func (s *Service) redialSilence(gen string, next *time.Time, rate int) {
	tick := time.NewTicker(frameTime)
	defer tick.Stop()
	silence := make([]byte, pcm.FrameBytes(rate))
	for range tick.C {
		s.audioMu.Lock()
		c := s.media
		if c.Generation != gen || c.Redial == nil || c.Redial.NextAt != next {
			s.audioMu.Unlock()
			return
		}
		for l := range s.listeners {
			select {
			case l.frames <- l.rates.fromCall(rate, silence):
			default:
			}
		}
		s.audioMu.Unlock()
	}
}
