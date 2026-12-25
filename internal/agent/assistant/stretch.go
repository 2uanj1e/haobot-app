package assistant

import (
	"math"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// stretcher speeds speech up without raising its pitch (WSOLA: windowed
// overlap-add of input segments chosen to line up with the previous one).
// The realtime models have no speech-rate setting, so the assistant's speech
// goes through this before the phone line.
type stretcher struct {
	speed float64
	rate  int // of the speech, in Hz
	hop   int // output advances by this per frame
	tol   int // how far to look either way for the best-matching segment
	win   []float64

	in   []float64 // input not yet consumed; in[0] is input sample base
	base int       // absolute index of in[0]
	ana  float64   // absolute analysis position of the next frame
	prev int       // absolute start of the previous frame; -1 before the first
	tail []float64 // second half of the last frame, still to be overlapped
}

func newStretcher(speed float64, rate int) *stretcher {
	s := &stretcher{speed: speed, rate: rate, hop: rate * 15 / 1000, tol: rate * 75 / 10000, prev: -1} // 15 ms, ±7.5 ms
	s.win = make([]float64, 2*s.hop)
	for i := range s.win {
		// Periodic Hann: overlapping halves sum to exactly 1.
		s.win[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(len(s.win)))
	}
	s.tail = make([]float64, s.hop)
	return s
}

func (s *stretcher) active() bool { return s.speed > 1.001 || s.speed < 0.999 }

// process takes 16-bit PCM and returns what is ready of the faster speech.
func (s *stretcher) process(speech []byte) []byte {
	if !s.active() {
		return speech
	}
	for _, v := range pcm.Decode(speech) {
		s.in = append(s.in, float64(v))
	}
	var out []float64
	for {
		target := int(math.Round(s.ana))
		need := target + s.tol + len(s.win)
		if s.prev >= 0 {
			need = max(need, s.prev+s.hop+len(s.win))
		}
		if need > s.base+len(s.in) {
			break
		}
		start := target
		if s.prev >= 0 {
			start = s.bestMatch(target)
		}
		seg := s.in[start-s.base : start-s.base+len(s.win)]
		for i := 0; i < s.hop; i++ {
			out = append(out, s.tail[i]+seg[i]*s.win[i])
		}
		for i := 0; i < s.hop; i++ {
			s.tail[i] = seg[s.hop+i] * s.win[s.hop+i]
		}
		s.prev = start
		s.ana += float64(s.hop) * s.speed
		s.trim()
	}
	return toPCM(out)
}

// bestMatch picks the start near target whose segment best continues the
// previous one.
func (s *stretcher) bestMatch(target int) int {
	natural := s.in[s.prev+s.hop-s.base:]
	best, bestScore := target, math.Inf(-1)
	lo := max(target-s.tol, s.base)
	for p := lo; p <= target+s.tol; p++ {
		cand := s.in[p-s.base:]
		score := 0.0
		for i := 0; i < s.hop; i += s.rate / 4000 { // every other one at 8 kHz is plenty
			score += natural[i] * cand[i]
		}
		if score > bestScore {
			best, bestScore = p, score
		}
	}
	return best
}

// trim drops input that no future frame can reach.
func (s *stretcher) trim() {
	keep := min(int(s.ana)-s.tol, s.prev+s.hop)
	if drop := keep - s.base; drop > 4096 {
		s.in = append(s.in[:0], s.in[drop:]...)
		s.base += drop
	}
}

// flush returns the remaining speech at the end of a response, unstretched.
func (s *stretcher) flush() []byte {
	if !s.active() {
		return nil
	}
	// The pending tail plus the rest of the previous frame's rising half add
	// up to the plain input from where that frame's second half begins.
	out := s.in
	if s.prev >= 0 {
		out = s.in[s.prev+s.hop-s.base:]
	}
	rest := toPCM(out)
	s.reset()
	return rest
}

// reset forgets everything, when the caller interrupts.
func (s *stretcher) reset() {
	*s = *newStretcher(s.speed, s.rate)
}

func toPCM(samples []float64) []byte {
	x := make([]int16, len(samples))
	for i, v := range samples {
		x[i] = int16(max(math.MinInt16, min(math.MaxInt16, math.Round(v))))
	}
	return pcm.Encode(x)
}
