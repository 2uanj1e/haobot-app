// Package pcm converts call audio, 16-bit little-endian mono PCM, between
// sample rates: 8 kHz of a module, 16 or 48 kHz of the host line, and the rates
// the assistant's model speaks at.
package pcm

import "math"

const (
	Narrow = 8000  // the module's rate
	Wide   = 16000 // the host line's rate, and at most that of recordings and of what the assistant hears
	Speech = 24000 // what the assistant's model speaks at when left to choose
	Full   = 48000 // the host line's rate when its calls may have more than 8 kHz of sound
)

// FrameBytes is the size of 20 ms at rate.
func FrameBytes(rate int) int { return rate / 50 * 2 }

// Resampler converts between two rates with one low-pass filter, a windowed
// sinc cut off just below half the lower rate. It keeps its state between
// calls, so the pieces of a stream join without a seam. Use one per stream.
type Resampler struct {
	up, down int       // out/in in lowest terms
	taps     []float64 // at in*up Hz
	hist     []float64 // the last samples of the input so far
	at       int       // of the next output, in taps after the first new sample
	odd      []byte    // half a sample left over from the last piece
}

// NewResampler converts from in to out Hz.
func NewResampler(in, out int) *Resampler {
	g := gcd(in, out)
	r := &Resampler{up: out / g, down: in / g}
	if r.up == r.down {
		return r
	}
	n := 32*max(r.up, r.down) + 1
	cut := 0.45 * float64(min(in, out)) / float64(in*r.up)
	r.taps = make([]float64, n)
	sum := 0.0
	for k := range r.taps {
		x := float64(k) - float64(n-1)/2
		h := 2 * cut
		if x != 0 {
			h = math.Sin(2*math.Pi*cut*x) / (math.Pi * x)
		}
		w := 2 * math.Pi * float64(k) / float64(n-1)
		r.taps[k] = h * (0.42 - 0.5*math.Cos(w) + 0.08*math.Cos(2*w)) // Blackman
		sum += r.taps[k]
	}
	for k := range r.taps {
		r.taps[k] *= float64(r.up) / sum // unity gain at DC
	}
	r.hist = make([]float64, (n-1)/r.up)
	return r
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// Samples converts the next piece of a stream. Pieces that are a whole number
// of 20 ms frames give as many frames back.
func (r *Resampler) Samples(in []int16) []int16 {
	if r.taps == nil {
		return append([]int16(nil), in...)
	}
	old := len(r.hist)
	buf := make([]float64, old, old+len(in))
	copy(buf, r.hist)
	for _, v := range in {
		buf = append(buf, float64(v))
	}
	out := make([]int16, 0, len(in)*r.up/r.down+1)
	for ; r.at < len(in)*r.up; r.at += r.down {
		// Between the samples of the input lie up-1 zeros, which are skipped.
		newest, acc := old+r.at/r.up, 0.0
		for k, i := r.at%r.up, newest; k < len(r.taps); k, i = k+r.up, i-1 {
			acc += r.taps[k] * buf[i]
		}
		out = append(out, int16(max(math.MinInt16, min(math.MaxInt16, math.Round(acc)))))
	}
	r.at -= len(in) * r.up
	copy(r.hist, buf[len(buf)-old:])
	return out
}

// Bytes is Samples for bytes, in pieces of any size.
func (r *Resampler) Bytes(p []byte) []byte {
	if len(r.odd) > 0 {
		p = append(r.odd, p...)
		r.odd = nil
	}
	if len(p)%2 == 1 {
		r.odd = []byte{p[len(p)-1]}
	}
	return Encode(r.Samples(Decode(p)))
}

// Decode reads samples from bytes; an odd last byte is left out.
func Decode(p []byte) []int16 {
	x := make([]int16, len(p)/2)
	for i := range x {
		x[i] = int16(uint16(p[2*i]) | uint16(p[2*i+1])<<8)
	}
	return x
}

// Encode writes samples as bytes.
func Encode(x []int16) []byte {
	p := make([]byte, 2*len(x))
	for i, v := range x {
		p[2*i], p[2*i+1] = byte(v), byte(uint16(v)>>8)
	}
	return p
}
