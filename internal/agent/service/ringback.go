package service

import (
	"math"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// A host IMS line can supply early media independently of the normal
// two-way call port. Modules already generate their own call progress.
type progressLine interface {
	PlayProgress(id int, stop <-chan struct{}, play func(frame []byte, ring bool))
}

type callProgress struct {
	call       *trackedCall
	stop, done chan struct{}
}

// The session goroutine joins the early reader before starting the normal
// audio bridge. Never leave two readers competing for the same RTP frames.
func (s *Service) stopProgress() {
	if p := s.calls.progress; p != nil {
		close(p.stop)
		<-p.done
		s.calls.progress = nil
	}
}

func (s *Service) updateProgress(t *trackedCall) {
	line, supported := s.host.(progressLine)
	if !supported || t == nil || t.info.Incoming || t.info.State != modem.CallAlerting {
		s.stopProgress()
		return
	}
	if p := s.calls.progress; p != nil && p.call == t {
		return
	}
	s.stopProgress()
	p := &callProgress{call: t, stop: make(chan struct{}), done: make(chan struct{})}
	s.calls.progress = p
	rate, id, generation := s.audioRate(), t.info.ID, t.info.Generation
	go func() {
		defer close(p.done)
		var tone ringback
		line.PlayProgress(id, p.stop, func(frame []byte, ring bool) {
			s.audioMu.Lock()
			defer s.audioMu.Unlock()
			if s.media.Generation != generation || s.media.ID != id || s.media.State != modem.CallAlerting ||
				s.audio != nil || s.ai != nil || len(s.listeners) == 0 {
				return
			}
			// Only listeners hear the fallback. It never enters the recorder,
			// speech recognizer, microphone buffer or the far end's RTP.
			frame = tone.frame(rate, frame, ring)
			if len(frame) != pcm.FrameBytes(rate) {
				return
			}
			for l := range s.listeners {
				select {
				case l.frames <- l.rates.fromCall(rate, frame):
				default:
				}
			}
		})
	}()
}

// The clock is the 20 ms playout tick. Give carrier audio 180 ms to arrive,
// then use 450 Hz, one second on and four seconds off, with 5 ms ramps.
type ringback struct {
	ticks         int
	silence, wave []byte
}

func (r *ringback) frame(rate int, network []byte, ring bool) []byte {
	if !ring {
		r.ticks = 0
		return network
	}
	if r.wave == nil {
		n := rate / 50
		samples := make([]int16, n)
		for i := range samples {
			samples[i] = int16(3200 * math.Sin(2*math.Pi*450*float64(i)/float64(rate)))
		}
		r.wave = pcm.Encode(samples)
		r.silence = make([]byte, len(r.wave))
	}
	i := r.ticks - 9
	r.ticks++
	if i < 0 || i%250 >= 50 {
		return r.silence
	}
	if i%250 != 0 && i%250 != 49 {
		return r.wave
	}
	samples := pcm.Decode(r.wave)
	for j := range rate / 200 {
		k := j
		if i%250 == 49 {
			k = len(samples) - 1 - j
		}
		samples[k] = int16(int(samples[k]) * j / (rate / 200))
	}
	return pcm.Encode(samples)
}
