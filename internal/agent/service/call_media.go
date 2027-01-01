package service

import (
	"context"
	"errors"
	"slices"

	"github.com/f0rmatting/haobot/internal/agent/modem"
)

func (a *AudioStream) Done() <-chan struct{} { return a.done }

// All stream selection, ownership transfers and revocations happen under
// audioMu, the same lock used by both PCM directions.
func (s *Service) attachLocked(a CallTarget, speak bool, best int) *AudioStream {
	// A path handoff can open a new socket before the old TCP connection
	// observes its close. Keep exactly one registration for this stream.
	if a.Phone != 0 || a.Stream != "" {
		for old := range s.listeners {
			if a.sameOwner(old.target) {
				s.removeListenerLocked(old, true)
			}
		}
	}
	l := &AudioStream{svc: s, target: a, frames: make(chan []byte, 50), done: make(chan struct{}), rates: streamRates{best: best}}
	if s.listeners == nil {
		s.listeners = map[*AudioStream]bool{}
	}
	s.listeners[l] = true
	if speak {
		s.speakLocked(l)
	}
	s.publishListeners()
	return l
}

// speakLocked gives the microphone to l, or to nobody. What the one before had
// said and is not sent yet never is.
func (s *Service) speakLocked(l *AudioStream) {
	if s.speaker != l && s.audio != nil {
		s.audio.up.clear()
	}
	s.speaker = l
}

func (s *Service) publishListeners() {
	s.update(func(v *Snapshot) { v.Audio.Listeners = len(s.listeners) })
}

func (s *Service) dropLocked(l *AudioStream) {
	s.removeListenerLocked(l, false)
}

func (s *Service) removeListenerLocked(l *AudioStream, replacing bool) {
	if !s.listeners[l] {
		return
	}
	delete(s.listeners, l)
	if s.speaker == l {
		s.speakLocked(nil)
		if s.audio != nil {
			// Never resume an automated utterance after losing its owner.
			if !replacing {
				s.audio.greeting = nil
				if q := s.audio.queue; q != nil {
					q.cancel()
				}
			}
		}
	}
	close(l.done)
}

func (s *Service) closeGeneration(g string) {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	if s.media.Generation == g {
		s.media = CallInfo{}
	}
	for l := range s.listeners {
		if l.target.Generation == g {
			s.dropLocked(l)
		}
	}
	s.publishListeners()
}

func (s *Service) publishMedia(c CallInfo) {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	s.media = c
	before := len(s.listeners)
	for l := range s.listeners {
		if l.target.Stream != "" && l.target.Generation == "" {
			if !l.target.matches(c) {
				s.dropLocked(l)
				continue
			}
			l.target.Generation = c.Generation
		} else if l.target.Generation != "" && l.target.Generation != c.Generation {
			s.dropLocked(l)
			continue
		}
		if c.Owner.Phone != 0 || c.Owner.Stream != "" {
			if !c.Owner.sameOwner(l.target) {
				s.dropLocked(l)
			} else if s.ai == nil {
				s.speakLocked(l)
			}
		}
	}
	if before != len(s.listeners) {
		s.publishListeners()
	}
}

func (s *Service) RevokePhone(id int64) {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	if s.revoked == nil {
		s.revoked = map[int64]bool{}
	}
	s.revoked[id] = true
	for l := range s.listeners {
		if l.target.Phone == id {
			s.dropLocked(l)
		}
	}
	s.publishListeners()
}

func (s *Service) PauseSimAudio(pause bool) {
	s.audioMu.Lock()
	s.simAudioPaused = pause
	s.audioMu.Unlock()
	if pause {
		s.CutAudio()
	}
}

// ChokeSimAudio has the call reach the phones and pages in fits and starts, as
// over a bad network of theirs: half of every second is missing.
func (s *Service) ChokeSimAudio(choke bool) {
	s.audioMu.Lock()
	s.simAudioChoked = choke
	s.audioMu.Unlock()
}

func (s *Service) disconnectMedia() {
	s.audioMu.Lock()
	s.media = CallInfo{}
	s.audioMu.Unlock()
	s.CutAudio()
}

func (s *Service) CutAudio() {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	for l := range s.listeners {
		s.dropLocked(l)
	}
	s.publishListeners()
}

// AudioRejection is a fixed, non-identifying wire code. Preserve the
// original error for existing callers and never expose target fields.
type AudioRejection string

func (AudioRejection) Error() string { return errStaleCall.Error() }
func (AudioRejection) Unwrap() error { return errStaleCall }

// AttachCallAudio connects a client to the call it means. best is the highest
// sample rate it knows, 8 kHz at least, see audio_rate.go.
func (s *Service) AttachCallAudio(a CallTarget, best int) (*AudioStream, error) {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	c := s.media
	if s.simAudioPaused {
		return nil, AudioRejection("paused")
	}
	if s.revoked[a.Phone] {
		return nil, AudioRejection("revoked")
	}
	if a.Phone == 0 && a.Stream != "" && a.Operation != "" && a.Generation == "" && c.Generation == "" {
		return s.attachLocked(a, true, best), nil
	}
	if c.Generation == "" {
		if a.Generation != "" {
			return nil, AudioRejection("generation")
		}
		return nil, AudioRejection("pending")
	}
	if !a.matches(c) {
		if a.Generation == "" {
			return nil, AudioRejection("operation")
		}
		return nil, AudioRejection("generation")
	}
	a.Generation = c.Generation
	if s.ai != nil {
		if a.State != "assistant" {
			return nil, AudioRejection("assistant")
		}
		return s.attachLocked(a, false, best), nil
	}
	if (a.State == "assistant" || a.Phone != 0 || c.Owner.Phone != 0 || c.Owner.Stream != "") && !a.sameOwner(c.Owner) {
		if a.Phone != c.Owner.Phone {
			return nil, AudioRejection("owner")
		}
		return nil, AudioRejection("stream")
	}
	return s.attachLocked(a, true, best), nil
}

func (s *Service) takeover(ctx context.Context) error {
	s.audioMu.Lock()
	expected := s.ai
	s.audioMu.Unlock()
	if expected == nil {
		return errors.New("AI 助手没有在通话中")
	}
	return s.Do(ctx, func(ctx context.Context, m *modem.Modem) error {
		if err := s.refreshTarget(ctx, m); err != nil {
			return err
		}
		var t *trackedCall
		for _, v := range s.calls.tracked {
			if v.info.Generation == expected.generation {
				t = v
			}
		}
		if t == nil || !s.allowed(ctx, t, "assistant") {
			return errStaleCall
		}
		a := target(ctx)
		s.audioMu.Lock()
		if s.ai != expected || s.revoked[a.Phone] {
			s.audioMu.Unlock()
			return errStaleCall
		}
		expected.end()
		s.ai = nil
		t.byAI = false
		t.info.Owner = a
		s.media = t.info
		s.speakLocked(nil)
		for l := range s.listeners {
			if a.sameOwner(l.target) {
				s.speakLocked(l)
			} else {
				s.dropLocked(l)
			}
		}
		s.publishListeners()
		s.audioMu.Unlock()
		s.update(func(snap *Snapshot) {
			snap.Assistant = AssistantState{}
			// Only this one changed; another may wait.
			snap.Calls = slices.Clone(snap.Calls)
			for i := range snap.Calls {
				if snap.Calls[i].Generation == t.info.Generation {
					snap.Calls[i] = t.info
				}
			}
		})
		s.note(ctx, "info", "已从 AI 助手接过通话")
		return nil
	})
}
