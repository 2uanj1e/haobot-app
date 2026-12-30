package service

import (
	"slices"
	"strings"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/pdu"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// A class 0 SMS (闪信) usually announces a call: who is calling, and why. It
// comes a moment before the call or while it rings, often from a service
// number rather than the caller's. It is stored like any other SMS; what is
// here only shows it with the call.

const (
	// flashWindow is how long before a call its SMS may come.
	flashWindow = time.Minute
	// flashLate: an SMS sent longer ago waited for us somewhere, and is about
	// no call now. It leaves room for the service centre's clock.
	flashLate = 3 * time.Minute
	flashKept = 20  // at most, whoever sends them
	flashShow = 3   // with one call, the latest
	flashLen  = 300 // characters shown of one; the message list has it all
)

// FlashText is a class 0 SMS that came with a call.
type FlashText struct {
	From string
	Text string
	At   time.Time
}

// flash is a class 0 SMS that came lately, perhaps not all of it yet.
type flash struct {
	from       string
	at         time.Time
	ref, total int
	parts      map[int]string

	call  string // the generation of the call it is shown with, "" for none yet
	match flashMatch
}

// flashMatch is why an SMS is shown with a call. A better reason moves it.
type flashMatch int

const (
	flashTalking flashMatch = iota + 1 // came while the owner talked; the next call to ring may be the one
	flashBefore                        // came before the call was answered
	flashSender                        // the call is with its sender
)

func (f *flash) whole() bool { return len(f.parts) == f.total }

func (f *flash) text() string {
	var b strings.Builder
	for seq := 1; seq <= f.total; seq++ {
		b.WriteString(f.parts[seq])
	}
	text := []rune(strings.TrimSpace(b.String()))
	if len(text) > flashLen {
		return string(text[:flashLen]) + "…"
	}
	return string(text)
}

// keepFlash takes a class 0 SMS that was just stored. Any goroutine.
func (s *Service) keepFlash(seg pdu.Segment, now time.Time) {
	if !seg.Flash || (!seg.SentAt.IsZero() && now.Sub(seg.SentAt) > flashLate) {
		return
	}
	s.flashMu.Lock()
	if seg.SentAt.Before(s.flashFrom) {
		s.flashMu.Unlock()
		return
	}
	i := slices.IndexFunc(s.flashes, func(f *flash) bool {
		_, have := f.parts[seg.Seq]
		return !have && f.total > 1 && f.from == seg.Sender && f.ref == seg.Ref && f.total == seg.Total
	})
	if i < 0 {
		if len(s.flashes) == flashKept {
			s.flashes = slices.Delete(s.flashes, 0, 1)
		}
		i = len(s.flashes)
		s.flashes = append(s.flashes, &flash{from: seg.Sender, at: now, ref: seg.Ref, total: seg.Total, parts: map[int]string{}})
	}
	s.flashes[i].parts[seg.Seq] = seg.Text
	whole := s.flashes[i].whole()
	s.flashMu.Unlock()
	if whole {
		select {
		case s.flashed <- struct{}{}:
		default:
		}
	}
}

// matchFlashes gives each class 0 SMS to the call it came with. Session
// goroutine.
func (s *Service) matchFlashes(now time.Time) {
	s.flashMu.Lock()
	defer s.flashMu.Unlock()
	s.flashes = slices.DeleteFunc(s.flashes, func(f *flash) bool {
		return now.Sub(f.at) > flashWindow && !s.tracks(f.call)
	})
	for _, f := range s.flashes {
		if !f.whole() {
			continue
		}
		if t, match := s.flashCall(f); match > f.match {
			f.call, f.match = t.info.Generation, match
		}
	}
}

// moduleCallsEnded keeps the SMS sent until now from the next call: the
// module's are not read during a call, so they were about one that is over.
func (s *Service) moduleCallsEnded(now time.Time) {
	s.flashMu.Lock()
	s.flashFrom = now
	s.flashMu.Unlock()
}

func (s *Service) tracks(generation string) bool {
	for _, t := range s.calls.tracked {
		if t.info.Generation == generation {
			return true
		}
	}
	return false
}

// flashCall finds the call an SMS fits best, the latest of equals.
func (s *Service) flashCall(f *flash) (best *trackedCall, match flashMatch) {
	peer := store.NormalizePeer(f.from)
	for _, t := range s.calls.tracked {
		c := &t.info
		before := c.StartedAt.Sub(f.at)
		if c.Incoming && (!t.identified || before > flashWindow) || !c.Incoming && before > 0 {
			continue
		}
		m := flashTalking
		switch {
		case peer != "" && peer == store.NormalizePeer(c.Number):
			m = flashSender
		case c.Incoming && (c.AnsweredAt.IsZero() || f.at.Before(c.AnsweredAt)):
			m = flashBefore
		}
		if m > match || m == match && c.StartedAt.After(best.info.StartedAt) {
			best, match = t, m
		}
	}
	return best, match
}

// flashesOf lists the SMS to show with a call, the oldest first.
func (s *Service) flashesOf(generation string) []FlashText {
	s.flashMu.Lock()
	defer s.flashMu.Unlock()
	var out []FlashText
	for _, f := range s.flashes {
		if f.call != generation {
			continue
		}
		if text := f.text(); text != "" {
			out = append(out, FlashText{From: f.from, Text: text, At: f.at})
		}
	}
	return out[max(0, len(out)-flashShow):]
}
