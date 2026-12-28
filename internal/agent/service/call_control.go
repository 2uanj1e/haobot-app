package service

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

// CallTarget is supplied by the authenticated transport. Generation is
// independent of both the recycled CLCC slot and database availability.
type CallTarget struct {
	Phone                                int64
	Generation, Operation, State, Stream string
}

type targetKey struct{}

func WithCallTarget(ctx context.Context, t CallTarget) context.Context {
	return context.WithValue(ctx, targetKey{}, t)
}

func target(ctx context.Context) CallTarget { v, _ := ctx.Value(targetKey{}).(CallTarget); return v }

func (a CallTarget) sameOwner(b CallTarget) bool {
	return a.Phone == b.Phone && a.Stream == b.Stream
}

func (a CallTarget) matches(c CallInfo) bool {
	if a.Generation != "" {
		return a.Generation == c.Generation
	}
	return a.Operation != "" && a.Operation == c.Operation && a.Phone == c.Owner.Phone
}

var errStaleCall = errors.New("通话已变化，请刷新后重试")

func (s *Service) allowed(ctx context.Context, t *trackedCall, state string) bool {
	a, scoped := ctx.Value(targetKey{}).(CallTarget)
	if !scoped {
		return true
	}
	if t == nil || !a.matches(t.info) || a.State != state {
		return false
	}
	switch state {
	case "ringing":
		return t.info.Incoming && t.info.AnsweredAt.IsZero() && !t.pickup && !t.rejected
	case "assistant":
		return t.byAI && t.aiStarted
	case "owned":
		if t.info.Redial != nil && t.info.AnsweredAt.IsZero() && !a.sameOwner(t.info.Owner) {
			return false
		}
		return !t.byAI && (!t.info.Incoming || t.pickup || !t.info.AnsweredAt.IsZero()) && (a.Phone == 0 && t.info.Owner.Phone == 0 || a.sameOwner(t.info.Owner))
	}
	return false
}

type pendingDial struct {
	target          CallTarget
	cancel          context.CancelFunc
	accepted        bool
	acceptedAt      time.Time
	cancelOnArrival bool
	number          string
}

type dialKey struct {
	phone int64
	id    string
}

// Only the service queue reads pending and spent, including the last check
// after recovery. An End that overtakes its POST consumes the ID too.
func (s *Service) reserveDial(ctx context.Context, number string) (*pendingDial, context.Context, error) {
	child, cancel := context.WithCancel(ctx)
	d := &pendingDial{target: target(ctx), cancel: cancel, number: number}
	err := s.Do(ctx, func(ctx context.Context, _ *modem.Modem) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.spent == nil {
			s.spent = make(map[dialKey]bool)
		}
		if d.target.Operation != "" {
			k := dialKey{d.target.Phone, d.target.Operation}
			if s.spent[k] {
				return errStaleCall
			}
			s.spent[k] = true
		}
		if s.calls.pending != nil || s.calls.redial != nil || len(s.calls.tracked) != 0 {
			return ErrCallBusy
		}
		s.calls.pending = d
		return nil
	})
	if err != nil {
		cancel()
	}
	return d, child, err
}

func (s *Service) finishDial(d *pendingDial) {
	d.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.Do(ctx, func(context.Context, *modem.Modem) error {
		if s.calls.pending == d && !d.accepted {
			s.calls.pending = nil
		}
		return nil
	})
}

// legWait is how long the list of calls may take to show an accepted dial. A
// module lists it late; the host line at once.
const legWait = 5 * time.Second

// dropPending forgets a dial whose call was over before the line ever listed
// it, as when the network refuses it at once. Kept, it would block every later
// one. A redial has its own way, see redialGap.
func (s *Service) dropPending(now time.Time) {
	d := s.calls.pending
	if d == nil || !d.accepted || s.calls.redial != nil || len(s.calls.tracked) != 0 {
		return
	}
	if s.host != nil || now.Sub(d.acceptedAt) >= legWait {
		s.calls.pending = nil
	}
}

func (s *Service) bindDial(t *trackedCall) {
	d := s.calls.pending
	if d == nil || !d.accepted || t.info.Incoming {
		return
	}
	if t.info.Number != "" && t.info.Number != d.number {
		return
	}
	if p := s.calls.redial; p != nil {
		t.info.Generation = p.call.Generation
		t.info.Redial = p.call.Redial
		if d.cancelOnArrival {
			s.calls.redial = nil
		}
	}
	t.cancelOnArrival = d.cancelOnArrival
	t.info.Owner = d.target
	t.info.Operation = d.target.Operation
	s.calls.pending = nil
}

// DialStatus is a barrier against an earlier, possibly lost POST. Seal an
// unknown ID before reporting ended, so a delayed POST cannot dial later.
func (s *Service) DialStatus(ctx context.Context) (string, error) {
	a := target(ctx)
	if a.Operation == "" {
		return "", errStaleCall
	}
	result := make(chan string, 1)
	err := s.Do(ctx, func(context.Context, *modem.Modem) error {
		state := "ended"
		if s.spent == nil {
			s.spent = make(map[dialKey]bool)
		}
		s.spent[dialKey{a.Phone, a.Operation}] = true
		if p := s.calls.pending; p != nil && p.target.Operation == a.Operation && a.sameOwner(p.target) {
			state = "pending"
		}
		if p := s.calls.redial; p != nil && a.matches(p.call) && a.sameOwner(p.call.Owner) {
			state = "placed"
		}
		for _, t := range s.calls.tracked {
			if a.matches(t.info) && a.sameOwner(t.info.Owner) {
				state = "placed"
			}
		}
		result <- state
		return nil
	})
	if err != nil {
		return "", err
	}
	return <-result, nil
}

func (s *Service) endTarget(ctx context.Context, m *modem.Modem) error {
	a, scoped := ctx.Value(targetKey{}).(CallTarget)
	if a.Operation != "" {
		if s.spent == nil {
			s.spent = make(map[dialKey]bool)
		}
		s.spent[dialKey{a.Phone, a.Operation}] = true
	}
	if s.cancelRedial(ctx) {
		return nil
	}
	if p := s.calls.pending; p != nil && (!scoped || a.Operation != "" && a.Operation == p.target.Operation && a.sameOwner(p.target)) {
		p.cancel()
		if !p.accepted {
			s.calls.pending = nil
			return nil
		}
		// ATD has already succeeded but CLCC has not reported its leg.
		// Remember End until we can prove which outgoing leg to terminate.
		p.cancelOnArrival = true
		return s.updateCalls(ctx, m)
	}
	if scoped {
		if err := s.refreshTarget(ctx, m); err != nil {
			return err
		}
		if a.Operation != "" && a.Generation == "" && len(s.calls.tracked) == 0 {
			return nil
		}
		for _, t := range s.calls.tracked {
			if s.allowed(ctx, t, a.State) {
				if len(s.calls.tracked) > 1 {
					hl, err := s.holdLine(m)
					if err != nil {
						return err
					}
					if t.info.Incoming && t.info.AnsweredAt.IsZero() {
						t.rejected, t.aiAt = true, time.Time{}
					}
					if err := hl.HangupCall(ctx, t.info.ID); err != nil {
						return friendly(err)
					}
					return s.updateCalls(ctx, m)
				}
				return s.hangupNow(ctx, m)
			}
		}
		return errStaleCall
	}
	return s.hangupNow(ctx, m)
}

func (s *Service) hangupNow(ctx context.Context, m *modem.Modem) error {
	for _, t := range s.calls.tracked {
		if t.info.Incoming && t.info.AnsweredAt.IsZero() {
			t.rejected, t.aiAt = true, time.Time{}
		}
	}
	if err := s.line(m).Hangup(ctx); err != nil { // handoff: host voice, see host_voice.go
		return friendly(err)
	}
	return s.updateCalls(ctx, m)
}

func newGeneration() string { return rand.Text() }

// A slot may be reused without an intervening empty poll.
func sameSlot(old CallInfo, live modem.Call) bool {
	if old.Incoming != live.Incoming {
		return false
	}
	if !old.Incoming {
		return true
	}
	if !old.AnsweredAt.IsZero() && (live.State == modem.CallIncoming || live.State == modem.CallWaiting) {
		return false
	}
	return old.Number == "" || live.Number == "" || old.Number == live.Number
}

func (s *Service) refreshTarget(ctx context.Context, m *modem.Modem) error {
	if _, ok := ctx.Value(targetKey{}).(CallTarget); !ok {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.updateCalls(ctx, m)
}
