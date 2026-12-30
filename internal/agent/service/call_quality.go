package service

import (
	"context"
	"math"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/quality"
)

// handoff: how a call's voice gets through, and on whose side it is bad. There
// are three ways it takes. The host line counts what is lost between the far
// end and the module, and the module's own reception tells the module's side
// from the far end's. What whoever speaks here sends us we count ourselves;
// what we send them only they can judge.

// Side is the end of a call whose reception is bad.
type Side string

const (
	SideHome Side = "home" // the module's
	SidePeer Side = "peer" // the far end's, or the network's between the two
)

// CallQuality is how the voice of a call that is up gets through. A module's
// call has only Phone, as it tells nothing of the rest.
type CallQuality struct {
	Line quality.Level
	// Side is whose reception is to blame for a Line that is not good, or for
	// Gone; empty when the module does not say how its own is.
	Side Side
	// Gone says that nothing has come from the far end for longer than any
	// silence takes, though nobody hung up.
	Gone bool
	// Phone is how the voice of the phone or page that has the call gets here.
	Phone quality.Level
}

// cellEvery is how often a bad line has the module's reception read. Replaced in
// tests.
var cellEvery = 5 * time.Second

// reception is what the module last said about its cell.
type reception struct {
	cell modem.ServingCell
	at   time.Time
	row  int // the last so many answers all said that it is weak
}

func (r *reception) read(ctx context.Context, m *modem.Modem, now time.Time) {
	r.cell, r.at = m.ReadCell(ctx), now
	if weak, _ := r.weak(); weak {
		r.row++
	} else {
		r.row = 0
	}
}

// none says that the module has no service at all.
func (r *reception) none() bool { return r.cell.State == "SEARCH" || r.cell.State == "LIMSRV" }

// weak says whether the module's reception is so bad that voice may get lost;
// known is false when it did not tell. EC20 gives a SINR below -12 dB as if it
// were a good one, so the RSRQ counts too.
func (r *reception) weak() (weak, known bool) {
	c := r.cell
	if r.none() || !c.Valid {
		return r.none(), r.none()
	}
	return c.RSRP <= -110 || c.SINR <= 0 || c.RSRQ <= -16, true
}

// side says whose reception is to blame for a line that is bad or gone, after
// was. Reception goes up and down, so the blame stays as long as the trouble:
// the module's own always, the far end's unless ours is weak twice in a row,
// and once nothing comes any more also then.
func (r *reception) side(was CallQuality, gone bool) Side {
	weak, known := r.weak()
	switch {
	case r.none():
		return SideHome
	case was.Side == SideHome, !known, was.Gone && was.Side != "":
		return was.Side
	case !weak:
		return SidePeer
	case was.Side == "", gone && !was.Gone, r.row >= 2:
		return SideHome
	}
	return was.Side
}

// judgeLine takes in what the host line says about a call's voice.
func (s *Service) judgeLine(ctx context.Context, m *modem.Modem, t *trackedCall, c modem.Call, now time.Time) {
	was := t.info.Quality
	q := CallQuality{Line: c.Quality, Gone: c.Gone}
	if q.Gone || q.Line == quality.Poor || q.Line == quality.Fair {
		r := &s.calls.reception
		if now.Sub(r.at) >= cellEvery || q.Gone && !was.Gone {
			r.read(ctx, m, now)
		}
		q.Side = r.side(was, q.Gone)
	}
	b := s.bridgeOf(t)
	if b != nil {
		b.mu.Lock()
		q.Phone = b.phone.Level(now)
		b.mu.Unlock()
	}
	t.info.Quality = q
	if q == was {
		return
	}
	if q.Gone != was.Gone && b != nil {
		s.audioMu.Lock()
		b.warning = nil // nobody may have listened yet, and it is back
		if q.Gone {
			b.warning = goneTone(b.rate)
		}
		s.audioMu.Unlock()
	}
	cell := s.calls.reception.cell
	s.log.Info("通话声音的好坏变了", "id", t.info.ID, "line", q.Line.String(), "side", string(q.Side), "gone", q.Gone, "phone", q.Phone.String(),
		"rsrp", cell.RSRP, "rsrq", cell.RSRQ, "sinr", cell.SINR)
}

// bridgeOf is the audio bridge if it has this call and the owner speaks on it,
// and not the assistant.
func (s *Service) bridgeOf(t *trackedCall) *audioBridge {
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	if s.audio == nil || s.ai != nil || s.audio.generation != t.info.Generation {
		return nil
	}
	return s.audio
}

// goneTone tells those who hold the phone to their ear and do not see the
// screen: two beeps of 160 ms, with 5 ms ramps, in frames of 20 ms. Only the
// listeners get it, not the far end, the recording or the assistant.
func goneTone(rate int) [][]byte {
	const beep, pause = 8, 5 // frames
	size, ramp := rate/50, rate/200
	var out [][]byte
	for i := range 2*beep + pause {
		samples := make([]int16, size)
		if at := i % (beep + pause); at < beep {
			for j := range samples {
				n := at*size + j
				loud := min(1, float64(n)/float64(ramp), float64(beep*size-1-n)/float64(ramp))
				samples[j] = int16(3200 * loud * math.Sin(2*math.Pi*800*float64(n)/float64(rate)))
			}
		}
		out = append(out, pcm.Encode(samples))
	}
	return out
}
