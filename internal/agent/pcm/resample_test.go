package pcm

import (
	"math"
	"slices"
	"testing"
)

func tone(freq float64, rate, n int, amp float64) []int16 {
	x := make([]int16, n)
	for i := range x {
		x[i] = int16(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return x
}

// level is how loud one frequency is in x: the amplitude of its sine.
func level(x []int16, freq float64, rate int) float64 {
	var re, im float64
	for i, v := range x {
		s, c := math.Sincos(2 * math.Pi * freq * float64(i) / float64(rate))
		re, im = re+float64(v)*c, im+float64(v)*s
	}
	return 2 * math.Hypot(re, im) / float64(len(x))
}

func rms(x []int16) float64 {
	sum := 0.0
	for _, v := range x {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(x)))
}

var rates = [][2]int{{8000, 16000}, {16000, 8000}, {24000, 8000}, {24000, 16000}, {48000, 8000}, {48000, 16000}, {8000, 24000}}

func TestResamplerKeepsSpeechAndDropsTheRest(t *testing.T) {
	for _, r := range rates {
		in, out := r[0], r[1]
		low := min(in, out)
		// One second, less the filter's start.
		run := func(freq float64) []int16 {
			got := NewResampler(in, out).Samples(tone(freq, in, in, 10000))
			if len(got) != out {
				t.Fatalf("%d→%d: 1 s became %d samples", in, out, len(got))
			}
			return got[out/10:]
		}
		for _, freq := range []float64{100, 440, 0.35 * float64(low)} {
			got := run(freq)
			if l := level(got, freq, out); l < 9400 || l > 10600 {
				t.Errorf("%d→%d: %.0f Hz came out at %.0f, want 10000", in, out, freq, l)
			}
			// Nothing else came out with it, such as its image.
			if noise := rms(got)*math.Sqrt2 - level(got, freq, out); noise > 60 {
				t.Errorf("%d→%d: %.0f Hz brought %.0f of something else", in, out, freq, noise)
			}
		}
		if in > out {
			// It would come back as another tone.
			if got := rms(run(0.6 * float64(out))); got > 30 {
				t.Errorf("%d→%d: %.0f Hz leaked at %.0f", in, out, 0.6*float64(out), got)
			}
		}
	}
}

func TestResamplerPiecesJoin(t *testing.T) {
	for _, r := range rates {
		in, out := r[0], r[1]
		x := tone(440, in, in, 10000)
		whole := NewResampler(in, out).Samples(x)

		frames := NewResampler(in, out)
		var byFrame []int16
		for i := 0; i < len(x); i += in / 50 {
			f := frames.Samples(x[i : i+in/50])
			if len(f) != out/50 {
				t.Fatalf("%d→%d: a frame became %d samples, want %d", in, out, len(f), out/50)
			}
			byFrame = append(byFrame, f...)
		}
		if !slices.Equal(byFrame, whole) {
			t.Errorf("%d→%d: frames differ from the whole", in, out)
		}

		odd, b := NewResampler(in, out), Encode(x)
		var byBytes []byte
		for i := 0; i < len(b); i += 961 {
			byBytes = append(byBytes, odd.Bytes(b[i:min(i+961, len(b))])...)
		}
		if !slices.Equal(Decode(byBytes), whole) {
			t.Errorf("%d→%d: odd pieces differ from the whole", in, out)
		}
	}
}

func TestResamplerLimits(t *testing.T) {
	loud := make([]int16, 1600)
	for i := range loud {
		loud[i] = math.MaxInt16
		if i/40%2 == 1 {
			loud[i] = math.MinInt16
		}
	}
	// The filter overshoots after each edge; that must not wrap around.
	out, checked := NewResampler(16000, 8000).Samples(loud), 0
	for i := 40; i < len(out); i++ {
		at := 2*i - 32 // the filter's delay
		if before, after := loud[at-4], loud[at+4]; before == after {
			if checked++; int32(out[i])*int32(before) < 0 {
				t.Fatalf("sample %d is %d where the input is %d", i, out[i], before)
			}
		}
	}
	if checked < 400 {
		t.Fatalf("only %d samples checked", checked)
	}
	x := []int16{1, -2, 3}
	if got := NewResampler(16000, 16000).Samples(x); !slices.Equal(got, x) {
		t.Fatalf("equal rates gave %v", got)
	}
	if FrameBytes(Narrow) != 320 || FrameBytes(Wide) != 640 {
		t.Fatal(FrameBytes(Narrow), FrameBytes(Wide))
	}
}
