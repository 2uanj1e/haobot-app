//go:build evs && cgo

package media

import (
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

func evsCodec(t testing.TB, mode int) Codec { return evsCodecAt(t, mode, Rate) }

func evsCodecAt(t testing.TB, mode, rate int) Codec {
	t.Helper()
	c, err := NewEVS(mode, rate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

// through is what comes out of a decoder for a tone, a second of it.
func through(t *testing.T, enc, dec Codec, freq float64) []int16 {
	t.Helper()
	in := tone(freq, Rate, Rate, 8000)
	var out []int16
	for i := 0; i < len(in); i += 320 {
		f, err := enc.Encode(in[i : i+320])
		if err != nil {
			t.Fatal(err)
		}
		x, err := dec.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, x...)
	}
	return out
}

func TestEVSRoundTrip(t *testing.T) {
	for _, mode := range []int{3, 4, 5, 6, evsIO + 2, evsIO + 8} {
		c := evsCodec(t, mode)
		for _, freq := range []float64{440, 3000} {
			out := through(t, c, c, freq)[Rate/2:]
			if f := dominant(out, Rate, 100, 7900); f < freq-4 || f > freq+4 {
				t.Errorf("mode %#x: %v Hz comes out as %v", mode, freq, f)
			}
			if d := db(rms(out), rms(tone(freq, Rate, Rate/2, 8000))); d < -3 || d > 3 {
				t.Errorf("mode %#x: %v Hz comes out %.1f dB louder", mode, freq, d)
			}
		}
		if b := c.(*evs).Band(); b != 1 {
			t.Errorf("mode %#x: band %d of a 16 kHz voice", mode, b)
		}
	}
}

// At 48 kHz an EVS call has sound above 8 kHz, unless the far end wants only
// wideband, and AMR-WB inside it has not. All of that may change with any frame.
func TestEVSSuperWideband(t *testing.T) {
	const rate, size = pcm.Full, pcm.Full / 50
	voice := hiss(rate, 6000)
	modes := []int{4, 3, 6 | evsPlain, 6, evsIO + 8, 5, 3 | evsPlain, 4 | evsPlain, evsIO + 2, 4}
	c := evsCodecAt(t, modes[0], rate)
	for i, mode := range modes {
		check := func(name string, c Codec) {
			var heard []int16
			for i := 0; i < len(voice); i += size {
				f, err := c.Encode(voice[i : i+size])
				if err != nil || int(f[0]&^evsGood) != mode&^evsPlain {
					t.Fatalf("%s: mode %#x: frame %x, %v", name, mode, f, err)
				}
				x, err := c.Decode(f)
				if err != nil || len(x) != size {
					t.Fatalf("%s: mode %#x: %d samples, %v", name, mode, len(x), err)
				}
				heard = append(heard, x...)
			}
			heard = heard[rate/2:]
			band := 2
			if mode&^evsPlain >= evsIO || mode&evsPlain != 0 {
				band = 1
			}
			if b := c.(*evs).Band(); b != band {
				t.Errorf("%s: mode %#x: band %d", name, mode, b)
			}
			wide, super := bands(heard, rate)
			t.Logf("%s: mode %#x: above 4 kHz %.0f dB, above 8 kHz %.0f dB", name, mode, wide, super)
			if wide < -15 || band == 2 && super < -15 || band == 1 && super > -35 {
				t.Errorf("%s: mode %#x: above 4 kHz %.0f dB, above 8 kHz %.0f dB", name, mode, wide, super)
			}
		}
		if i > 0 {
			c.SetMode(mode)
		}
		check("changed to", c)
		check("opened in", evsCodecAt(t, mode, rate))
	}
}

// A voice without anything above 8 kHz, as from a headset, is no 32 kHz even
// though the encoder says so for its first seconds; one with it is.
func TestEVSRateOfAVoice(t *testing.T) {
	const size = pcm.Full / 50
	for _, from := range []int{Rate, pcm.Full} {
		voice := pcm.NewResampler(from, pcm.Full).Samples(hiss(from, 6000))
		c := evsCodecAt(t, 6, pcm.Full)
		s, first := &Stream{rate: pcm.Full, format: evsFormat}, -1
		for range 8 {
			for i := 0; i+size <= len(voice); i += size {
				f, err := c.Encode(voice[i : i+size])
				if err != nil {
					t.Fatal(err)
				}
				if _, err := c.Decode(f); err != nil {
					t.Fatal(err)
				}
				s.hears(c.(*evs).Band())
				if first < 0 {
					_, first = s.Sound()
				}
			}
		}
		want := min(from, 32000)
		if _, rate := s.Sound(); first != 32000 || rate != want {
			t.Errorf("a voice of %d Hz begins as %d and is %d, want %d", from, first, rate, want)
		}
	}
}

// AMR-WB inside EVS is AMR-WB: its own decoder makes the same of it.
func TestEVSTakesAMRWB(t *testing.T) {
	wb := needCodec(t, true, 8)
	c := evsCodec(t, 4)
	in := tone(440, Rate, Rate, 8000)
	var a, b []int16
	for i := 0; i < len(in); i += 320 {
		f, _ := wb.Encode(in[i : i+320])
		x, _ := wb.Decode(f)
		f[0] = byte(evsIO | evsGood | frameType(f))
		y, err := c.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		a, b = append(a, x...), append(b, y...)
	}
	if d := db(rms(b[Rate/2:]), rms(a[Rate/2:])); d < -1 || d > 1 {
		t.Errorf("%.1f dB louder than from AMR-WB's decoder", d)
	}
}

// The rate changes with the next frame, and going to AMR-WB and back leaves
// both ends working.
func TestEVSChangesMode(t *testing.T) {
	c := evsCodec(t, 4)
	for _, mode := range []int{4, 6, 3, evsIO + 4, evsIO + 8, 5, 4} {
		c.SetMode(mode)
		f, err := c.Encode(make([]int16, 320))
		if err != nil || int(f[0]&^evsGood) != mode || len(f) != 1+(evsFrameBits(f[0])+7)/8 {
			t.Fatalf("mode %#x: frame %x, %v", mode, f, err)
		}
		if out := through(t, c, c, 440)[Rate/2:]; dominant(out, Rate, 100, 1000) != 440 {
			t.Fatalf("mode %#x: no tone", mode)
		}
	}
}

// A decoder that begins with a description of silence, or has lost everything
// before it, is not loud; nor is it later in the pause.
func TestEVSStartsQuiet(t *testing.T) {
	bytes := func(s string) []byte { b, _ := hex.DecodeString(s); return b }
	for name, first := range map[string][]byte{
		"AMR-WB's":       append([]byte{evsIO | evsGood | ftSIDWB}, bytes("e3df3de012")...),
		"AMR-WB's first": append([]byte{evsIO | evsGood | ftSIDWB}, bytes("0000000002")...),
		"EVS":            append([]byte{evsSID}, bytes("478f910a5022")...), // of noise at -82 dB
	} {
		for before := range 4 {
			c := evsCodec(t, 4)
			for i := range before + comfortEVS {
				var f []byte
				if i == before {
					f = first
				}
				x, err := c.Decode(f)
				if err != nil {
					t.Fatal(err)
				}
				if l := level(x); l > -60 {
					t.Fatalf("%s after %d lost: frame %d at %.0f dB", name, before, i, l)
				}
			}
		}
	}
}

// Lost frames fade out and speech comes back.
func TestEVSConceals(t *testing.T) {
	c := evsCodec(t, 6)
	through(t, c, c, 440)
	var last []int16
	for range 50 {
		x, err := c.Decode(nil)
		if err != nil {
			t.Fatal(err)
		}
		last = x
	}
	if l := level(last); l > -40 {
		t.Errorf("a second after the last frame at %.0f dB", l)
	}
	if out := through(t, c, c, 440)[Rate/2:]; dominant(out, Rate, 100, 1000) != 440 {
		t.Error("speech does not come back")
	}
}

// Damaged and made up frames of every kind, in any order, may sound like
// anything but must not end the program or leave the decoder unusable.
func TestEVSSurvivesNoise(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	c, enc := evsCodec(t, 4), evsCodec(t, 4)
	failed := 0
	for i := range 20000 {
		toc := byte(r.IntN(evsTop + 1))
		if r.IntN(8) == 0 {
			toc = evsSID
		} else if r.IntN(3) == 0 {
			toc = byte(evsIO | r.IntN(2)<<4 | r.IntN(10))
		}
		f := make([]byte, 1+(evsFrameBits(toc)+7)/8)
		for j := range f {
			f[j] = byte(r.Uint32())
		}
		if r.IntN(4) == 0 { // as AMR-WB's first description of silence
			clear(f)
		}
		f[0] = toc
		if i%3 == 0 { // one that is right but for a few bits
			enc.SetMode([]int{3, 4, 5, 6, evsIO + 2, evsIO + 8}[r.IntN(6)])
			f, _ = enc.Encode(tone(300+r.Float64()*5000, Rate, 320, 6000))
			for range r.IntN(4) {
				f[1+r.IntN(len(f)-1)] ^= 1 << r.IntN(8)
			}
		}
		if i%17 == 0 {
			f = nil
		}
		if _, err := c.Decode(f); err != nil {
			failed++
		}
	}
	t.Logf("%d of 20000 refused", failed)
	if out := through(t, evsCodec(t, 4), c, 440)[Rate/2:]; dominant(out, Rate, 100, 1000) != 440 {
		t.Error("no speech after the noise")
	}
}

// Whoever calls the decoder, it takes no frame above the rates agreed on.
func TestEVSDecodesNoHighRates(t *testing.T) {
	c := evsCodec(t, 4)
	through(t, c, c, 440)
	for toc := byte(evsTop + 1); toc < evsSID; toc++ {
		if _, err := c.Decode(evsFrame(toc)); err == nil {
			t.Errorf("type %d decoded", toc)
		}
		if _, err := c.Decode([]byte{evsIO | evsGood | ftSIDWB, 0, 0, 0, 0, 0}); err != nil {
			t.Error(err)
		}
	}
	if out := through(t, c, c, 440)[Rate/2:]; dominant(out, Rate, 100, 1000) != 440 {
		t.Error("no speech afterwards")
	}
}

// Calls of two cards at once do not get into each other's way.
func TestEVSAtOnce(t *testing.T) {
	want := through(t, evsCodec(t, 4), evsCodec(t, 4), 440)
	var wg sync.WaitGroup
	for i := range 8 {
		enc, dec := evsCodec(t, 4), evsCodec(t, 4)
		wg.Go(func() {
			for j, v := range through(t, enc, dec, 440) {
				if v != want[j] {
					t.Errorf("call %d differs from sample %d", i, j)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestEVSClosed(t *testing.T) {
	for _, mode := range []int{-1, 0, evsSID, evsIO - 1, evsIO + 9} {
		if c, err := NewEVS(mode, Rate); err == nil {
			c.Close()
			t.Errorf("opens in mode %#x", mode)
		}
	}
	c, _ := NewEVS(4, Rate)
	c.Close()
	c.Close()
	c.SetMode(6)
	if _, err := c.Encode(make([]int16, 320)); err == nil {
		t.Error("encodes when closed")
	}
	if _, err := c.Decode(nil); err == nil {
		t.Error("decodes when closed")
	}
}

func BenchmarkEVS(b *testing.B) {
	for _, mode := range []int{4, 6} {
		b.Run(fmt.Sprint(kbits[inEVS][mode]), func(b *testing.B) {
			c, in := evsCodec(b, mode), tone(440, Rate, 320, 8000)
			for b.Loop() {
				f, _ := c.Encode(in)
				c.Decode(f)
			}
		})
	}
	b.Run("24.4 SWB", func(b *testing.B) {
		c, in := evsCodecAt(b, 6, pcm.Full), tone(11000, pcm.Full, pcm.Full/50, 8000)
		for b.Loop() {
			f, _ := c.Encode(in)
			c.Decode(f)
		}
	})
}
