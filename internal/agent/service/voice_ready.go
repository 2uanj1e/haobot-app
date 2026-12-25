package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

// On EC20CEFAG R08A03M4G (2026-12-11), enabling voice over USB just before
// ATD usually killed the uplink. Enable it at connect time and check it on
// idle polls and before dialing: a modem still starting up can lose the setting.
//
// When a call ended with unplayed uplink in the modem, the next call still
// stalled at 10.4 s and worked again at 11.1 s, hence the 12 s recovery.
// With no backlog after unanswered calls, all 10 redials at 3.0 s had
// uplink, but 2 of 3 at 2.0 s did not. Allow 4 s after those calls.
// The only measured redial after an answered call had no uplink at 4.1 s,
// so allow the full 12 s after an answered call or a failed uplink write.
// A ringing call can wait out either pause. An unanswered ring starts none.
const (
	voiceRest     = 4 * time.Second
	voiceRecovery = 12 * time.Second
)

// primeVoice turns on voice over USB as soon as the modem is connected.
// On failure, enableVoice retries at the next call and reports any error there.
func (s *Service) primeVoice(ctx context.Context, m *modem.Modem) bool {
	if s.host != nil { // handoff: host voice, see host_voice.go
		return false
	}
	if err := m.SetVoiceOverUSB(ctx, true); err != nil {
		return false
	}
	s.calls.voiceOn = true
	return true
}

// keepVoiceOn turns voice over USB back on when an idle modem has lost it, as
// one does that was still starting up at connect time. Session goroutine only.
func (s *Service) keepVoiceOn(ctx context.Context, m *modem.Modem, status modem.Status) {
	if s.host != nil { // handoff: host voice, see host_voice.go
		return
	}
	if status.SIM != modem.SIMReady || len(s.calls.tracked) > 0 {
		return
	}
	if voiceChannelMode(ctx, m) != "0" {
		return
	}
	s.calls.voiceOn = false
	if !s.primeVoice(ctx, m) {
		return
	}
	mode := voiceChannelMode(ctx, m)
	if mode == "0" {
		s.calls.voiceOn = false
		return
	}
	// An acknowledged enable needs recovery even if its readback was unavailable.
	s.restVoice(voiceRecovery)
	if mode == "1" {
		s.note(ctx, "info", "通话声音通道是关着的，已重新打开")
	}
}

// voiceChannelMode reads the first QPCMV parameter, or returns "" on failure.
func voiceChannelMode(ctx context.Context, m *modem.Modem) string {
	const shortTimeout = 3 * time.Second
	lines, err := m.Raw(ctx, "AT+QPCMV?", shortTimeout)
	// Raw reports a refusal in the last line with a nil error.
	if err != nil || len(lines) == 0 || lines[len(lines)-1] != "OK" {
		return ""
	}
	for _, line := range lines {
		if params, ok := strings.CutPrefix(line, "+QPCMV: "); ok {
			mode, _, _ := strings.Cut(params, ",")
			return mode
		}
	}
	return ""
}

// markVoiceUsed starts the wait after a call with audio ends. Session goroutine only.
func (s *Service) markVoiceUsed(answered bool) {
	if answered {
		s.restVoice(voiceRecovery)
		return
	}
	s.audioMu.Lock()
	b := s.audio
	s.audioMu.Unlock()
	rest := voiceRest
	if b != nil {
		b.mu.Lock()
		if b.stats.WriteFails > 0 {
			// The modem is already refusing uplink and needs the full recovery.
			rest = voiceRecovery
		}
		b.mu.Unlock()
	}
	s.restVoice(rest)
}

// restVoice keeps calls from being dialed or answered for d. Session goroutine only.
func (s *Service) restVoice(d time.Duration) {
	if s.host != nil { // handoff: host voice needs no pause between calls, see host_voice.go
		return
	}
	if s.opts.VoiceRecovery != 0 {
		d = s.opts.VoiceRecovery
	}
	s.calls.quietUntil = time.Now().Add(d)
}

// waitVoiceReady blocks until the modem can take another outgoing call.
func (s *Service) waitVoiceReady(ctx context.Context) error {
	const note = "模组的通话声音还没准备好，约 %.0f 秒后自动拨出"
	return s.waitForRecovery(ctx, 0, note, func(context.Context, *modem.Modem, bool) error {
		if len(s.calls.tracked) > 0 {
			return ErrCallBusy
		}
		return nil
	})
}

// doPickup waits for the modem's voice channel to be ready before answering.
// It cancels the assistant's pickup on the first look so that the assistant
// cannot take the owner's call when the same wait expires.
func (s *Service) doPickup(ctx context.Context, fn func(context.Context, *modem.Modem) error) error {
	const note = "模组的通话声音还没准备好，约 %.0f 秒后自动接听"
	var first *trackedCall
	return s.waitForRecovery(ctx, time.Second, note, func(ctx context.Context, m *modem.Modem, ready bool) error {
		if err := s.refreshTarget(ctx, m); err != nil {
			return err
		}
		t := s.ringingTarget(ctx)
		if t == nil || !s.allowed(ctx, t, "ringing") || (first != nil && t != first) {
			return errors.New("没有正在响铃的来电")
		}
		first = t
		t.aiAt = time.Time{}
		s.update(func(snap *Snapshot) { snap.Assistant.AnswerAt = time.Time{} })
		if ready {
			return fn(ctx, m)
		}
		return nil
	})
}

// waitForRecovery runs look in the session on each check, passing true when
// the modem is ready. A zero interval sleeps until the recovery deadline.
func (s *Service) waitForRecovery(ctx context.Context, interval time.Duration, note string, look func(context.Context, *modem.Modem, bool) error) error {
	noted := false
	for {
		var quietUntil time.Time
		err := s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			s.keepVoiceOn(ctx, m, s.Snapshot().Modem)
			if time.Now().Before(s.calls.quietUntil) {
				quietUntil = s.calls.quietUntil
			}
			return look(ctx, m, quietUntil.IsZero())
		})
		if err != nil || quietUntil.IsZero() {
			return err
		}
		if left := time.Until(quietUntil); left > 0 && !noted {
			s.note(ctx, "info", fmt.Sprintf(note, math.Ceil(left.Seconds())))
			noted = true
		}
		wait := time.Until(quietUntil)
		if interval > 0 {
			wait = min(wait, interval)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}
