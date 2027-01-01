package service

import (
	"math"
	"slices"
	"sync"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// handoff: what a phone's echo canceller leaves of the far end's voice comes
// back up some 400 ms later, 35 dB weaker and without its low notes: a faint
// electric chirp after each thing the far end says, for it to hear and in the
// recording. The gateway turns it down, as the non-linear processor of a
// network's echo canceller does (ITU-T G.168). It must not touch the owner's
// voice, which can be as weak: at the start of a word, or all through a quiet
// call. So a frame counts as echo only when everything says so, and one that
// comes at another time than expected is left alone. What remains is that a word
// begun while the far end is still talking may lose some of a soft s or h.

const (
	// An echo is this many frames late: 240 to 520 ms. An answer comes later,
	// as the owner hears the far end stop when its echo does, or nearly.
	echoFirst, echoLast = 12, 26

	echoBelow = 30.0  // dB it is at least weaker than the voice it is of
	echoTop   = -42.0 // dB below full scale; anything louder is the owner's voice
	echoFrom  = -45.0 // the far end's level that can leave an echo to speak of
	echoLow   = -8.0  // dB of it at most that lie below 400 Hz; a voice has 0 to -5
	echoHold  = 10    // frames (200 ms) the owner's voice has to fade out in
	echoGain  = 0.06  // -24 dB, so that a soft word taken for an echo is not lost
	echoFloor = 100   // frames (2 s) the noise on the owner's side is judged by
)

// echoGate is one call's. The two directions use it from their own goroutines.
type echoGate struct {
	mu   sync.Mutex
	far  [echoLast + micMost + 1]float64 // how loud the far end's last frames were
	seen int                             // frames in all
	mic  *AudioStream                    // whose voice pass gets
	anew bool                            // that is someone else's than before

	// Only for pass.
	hold  int
	quiet float64 // dB the last frame was turned down by; 0 is not at all
	low   lowPass
	near  [echoFloor]float64 // how loud our last frames were that hold no echo
	sent  int
}

// decibels is a mean square as a level below full scale.
func decibels(square float64) float64 { return 10 * math.Log10(max(square/(32768*32768), 1e-20)) }

// loudness is a frame's level in dB below full scale.
func loudness(frame []byte) float64 {
	x, sum := pcm.Decode(frame), 0.0
	for _, v := range x {
		sum += float64(v) * float64(v)
	}
	return decibels(sum / float64(max(len(x), 1)))
}

// heard takes note of a frame of the far end's.
func (g *echoGate) heard(frame []byte) {
	l := loudness(frame)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.far[g.seen%len(g.far)] = l
	g.seen++
}

// from notes whose microphone the next frames are of.
func (g *echoGate) from(mic *AudioStream) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if mic != g.mic {
		g.mic, g.anew = mic, true
	}
}

// source is how loud the far end was when it said what may now come back, and
// whether the microphone is another one now. Our voice waited here late frames
// longer than usual, see mic_queue.go.
func (g *echoGate) source(late int) (l float64, anew bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	anew, g.anew = g.anew, false
	l = math.Inf(-1)
	for ago := echoFirst + late; ago <= min(echoLast+late, g.seen-1); ago++ {
		l = max(l, g.far[(g.seen-1-ago)%len(g.far)])
	}
	return l, anew
}

// floor is the noise on the owner's side, below which nothing is turned down:
// or the far end would hear it go and come back with each thing it says. Until
// the far end has been quiet once it is not known, and nothing is turned down.
func (g *echoGate) floor() float64 {
	if g.sent == 0 {
		return math.Inf(1)
	}
	sorted := slices.Clone(g.near[:min(g.sent, echoFloor)])
	slices.Sort(sorted)
	return sorted[len(sorted)/5]
}

// pass returns our frame, turned down in place if all it holds is echo.
func (g *echoGate) pass(frame []byte, late int) []byte {
	far, anew := g.source(late)
	if anew {
		g.hold, g.sent, g.low = 0, 0, lowPass{}
	}
	near, lows := loudness(frame), g.low.loudness(frame)
	if far <= echoFrom {
		g.near[g.sent%echoFloor] = near
		g.sent++
	}
	echo := far > echoFrom && near < echoTop && near < far-echoBelow && lows < near+echoLow
	if near >= echoTop {
		g.hold = echoHold
	} else if g.hold > 0 {
		g.hold--
		echo = false
	}
	from, to := g.quiet, 0.0
	if echo {
		to = min(0, max(20*math.Log10(echoGain), g.floor()+3-near))
	}
	g.quiet = to
	if from == 0 && to == 0 {
		return frame
	}
	x := pcm.Decode(frame)
	a, b := math.Pow(10, from/20), math.Pow(10, to/20)
	ramp := len(x) / 4 // 5 ms, so that it does not click
	for i, v := range x {
		gain := b
		if i < ramp {
			gain = a + (b-a)*float64(i)/float64(ramp)
		}
		x[i] = int16(math.Round(float64(v) * gain))
	}
	copy(frame, pcm.Encode(x))
	return frame
}

// lowPass keeps what lies below 400 Hz (a second-order Butterworth filter).
type lowPass struct {
	rate   int
	b, a   [3]float64
	x1, x2 float64
	y1, y2 float64
}

// loudness is the level of a frame's low notes.
func (f *lowPass) loudness(frame []byte) float64 {
	x := pcm.Decode(frame)
	if rate := len(x) * 50; rate != f.rate {
		*f = lowPass{rate: rate}
		w := math.Tan(math.Pi * 400 / float64(max(rate, 1000)))
		n := 1 / (1 + math.Sqrt2*w + w*w)
		f.b = [3]float64{w * w * n, 2 * w * w * n, w * w * n}
		f.a = [3]float64{1, 2 * (w*w - 1) * n, (1 - math.Sqrt2*w + w*w) * n}
	}
	sum := 0.0
	for _, v := range x {
		in := float64(v)
		out := f.b[0]*in + f.b[1]*f.x1 + f.b[2]*f.x2 - f.a[1]*f.y1 - f.a[2]*f.y2
		f.x1, f.x2, f.y1, f.y2 = in, f.x1, out, f.y1
		sum += out * out
	}
	return decibels(sum / float64(max(len(x), 1)))
}
