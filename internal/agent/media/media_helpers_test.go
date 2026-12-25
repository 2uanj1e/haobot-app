package media

import (
	"math"
	"math/rand/v2"
	"testing"
)

func tone(freq float64, rate, n int, amp float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return out
}

// power is the strength of one frequency (Goertzel).
func power(x []int16, freq float64, rate int) float64 {
	w := 2 * math.Pi * freq / float64(rate)
	c := 2 * math.Cos(w)
	var s1, s2 float64
	for _, v := range x {
		s0 := float64(v) + c*s1 - s2
		s2, s1 = s1, s0
	}
	return s1*s1 + s2*s2 - c*s1*s2
}

// dominant finds the strongest frequency between lo and hi Hz.
func dominant(x []int16, rate int, lo, hi float64) float64 {
	best, bestF := -1.0, 0.0
	for f := lo; f <= hi; f += 2 {
		if p := power(x, f, rate); p > best {
			best, bestF = p, f
		}
	}
	return bestF
}

// hiss is noise as strong at every frequency, the same each time.
func hiss(n int, amp float64) []int16 {
	r := rand.New(rand.NewPCG(3, 4))
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amp * (2*r.Float64() - 1))
	}
	return out
}

// bands is how strong x is from 4.5 to 6.5 kHz and from 9 to 13 kHz beside 0.5
// to 3 kHz, in dB. Codecs make up the sound above some 8 kHz from a rough
// description, so a tone there does not come back as one.
func bands(x []int16, rate int) (wide, super float64) {
	mean := func(lo, hi float64) float64 {
		sum, n := 0.0, 0.0
		for f := lo; f < hi; f += 53 {
			sum += power(x, f, rate)
			n++
		}
		return sum / n
	}
	base := mean(500, 3000)
	return db(mean(4500, 6500), base) / 2, db(mean(9000, 13000), base) / 2
}

func rms(x []int16) float64 {
	sum := 0.0
	for _, v := range x {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(max(len(x), 1)))
}

func db(a, b float64) float64 { return 20 * math.Log10(a/b) }

func needCodec(t *testing.T, wideband bool, mode int) Codec {
	t.Helper()
	c, err := NewAMR(wideband, mode)
	if err == ErrNoCodec {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
