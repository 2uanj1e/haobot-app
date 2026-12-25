package opus

import (
	"bytes"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

func need(t testing.TB) {
	if !Available {
		if _, err := NewEncoder(pcm.Full); err != ErrNoCodec {
			t.Fatal(err)
		}
		t.Skip("no Opus in this build")
	}
}

// tones is n frames of a voice's pitch and, where the rate has room for it, one
// high note.
func tones(rate, n int, high float64) [][]byte {
	out := make([][]byte, n)
	for f := range out {
		x := make([]int16, rate/50)
		for i := range x {
			at := 2 * math.Pi * float64(f*len(x)+i) / float64(rate)
			x[i] = int16(8000*math.Sin(440*at) + 4000*math.Sin(high*at))
		}
		out[f] = pcm.Encode(x)
	}
	return out
}

func level(p []byte, freq float64) float64 {
	x := pcm.Decode(p)
	var re, im float64
	for i, v := range x {
		s, c := math.Sincos(2 * math.Pi * freq * float64(i) / pcm.Full)
		re, im = re+float64(v)*c, im+float64(v)*s
	}
	return 2 * math.Hypot(re, im) / float64(len(x))
}

func TestRoundTrip(t *testing.T) {
	need(t)
	for _, c := range []struct {
		rate int
		high float64
	}{{pcm.Narrow, 3000}, {pcm.Wide, 6000}, {pcm.Full, 14000}} {
		enc, err := NewEncoder(c.rate)
		if err != nil {
			t.Fatal(err)
		}
		dec, err := NewDecoder()
		if err != nil {
			t.Fatal(err)
		}
		var got []byte
		most, sum := 0, 0
		for _, f := range tones(c.rate, 100, c.high) {
			p, err := enc.Encode(f)
			if err != nil {
				t.Fatal(err)
			}
			most, sum = max(most, len(p)), sum+len(p)
			voice, err := dec.Decode(p)
			if err != nil || len(voice) != pcm.FrameBytes(pcm.Full) {
				t.Fatalf("%d Hz: %d bytes, %v", c.rate, len(voice), err)
			}
			got = append(got, voice...)
		}
		got = got[10*pcm.FrameBytes(pcm.Full):]
		low, high := level(got, 440), level(got, c.high)
		t.Logf("%d Hz: 440 Hz at %.0f, %.0f Hz at %.0f; %d bytes on average, %d at most", c.rate, low, c.high, high, sum/100, most)
		if low < 7600 || low > 8400 || high < 3600 || high > 4400 {
			t.Errorf("%d Hz: 440 Hz at %.0f, %.0f Hz at %.0f", c.rate, low, c.high, high)
		}
		if avg := sum / 100; avg < 140 || avg > 180 {
			t.Errorf("%d Hz: %d bytes a packet", c.rate, avg)
		}
		if _, err := enc.Encode(make([]byte, pcm.FrameBytes(c.rate)-2)); err == nil {
			t.Error("took less than a frame")
		}
		for range 2 {
			enc.Close()
			dec.Close()
		}
		if _, err := enc.Encode(tones(c.rate, 1, 0)[0]); err == nil {
			t.Error("encodes when closed")
		}
		if _, err := dec.Decode([]byte{0xf8}); err == nil {
			t.Error("decodes when closed")
		}
	}
	if _, err := NewEncoder(44100); err == nil {
		t.Error("took 44.1 kHz")
	}
}

// Whatever a client sends, the decoder says no or gives a frame, and goes on
// with the next good packet.
func TestDecodeAnything(t *testing.T) {
	need(t)
	enc, err := NewEncoder(pcm.Full)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	dec, err := NewDecoder()
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	good := make([][]byte, 0, 50)
	for _, f := range tones(pcm.Full, 50, 9000) {
		p, err := enc.Encode(f)
		if err != nil {
			t.Fatal(err)
		}
		good = append(good, p)
	}
	twice := func(p []byte) []byte { return append(append([]byte{p[0] | 1}, p[1:]...), p[1:]...) }
	for name, p := range map[string][]byte{
		"nothing": nil, "too long": make([]byte, maxPacket+1),
		"10 ms": append([]byte{0xf0}, good[0][1:]...), "two frames": twice(good[0]),
		"PCM of 8 kHz": bytes.Repeat([]byte{0x11}, 320), "PCM of 16 kHz": bytes.Repeat([]byte{0x11}, 640),
	} {
		if voice, err := dec.Decode(p); err == nil {
			t.Errorf("%s: %d bytes", name, len(voice))
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		p := bytes.Clone(good[r.IntN(len(good))])
		switch r.IntN(4) {
		case 0:
			p = make([]byte, 1+r.IntN(400))
			for i := range p {
				p[i] = byte(r.Uint32())
			}
		case 1:
			p = p[:1+r.IntN(len(p))]
		case 2:
			p[r.IntN(len(p))] ^= 1 << r.IntN(8)
		}
		if voice, err := dec.Decode(p); err == nil && len(voice) != pcm.FrameBytes(pcm.Full) {
			t.Fatalf("%d bytes from % x", len(voice), p)
		}
	}
	var got []byte
	for _, p := range good {
		voice, err := dec.Decode(p)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, voice...)
	}
	if l := level(got[20*pcm.FrameBytes(pcm.Full):], 440); l < 7600 || l > 8400 {
		t.Errorf("440 Hz at %.0f afterwards", l)
	}
}

func BenchmarkFrame(b *testing.B) {
	need(b)
	enc, _ := NewEncoder(pcm.Full)
	dec, _ := NewDecoder()
	defer enc.Close()
	defer dec.Close()
	in := tones(pcm.Full, 50, 9000)
	for i := 0; b.Loop(); i++ {
		p, err := enc.Encode(in[i%len(in)])
		if err == nil {
			_, err = dec.Decode(p)
		}
		if err != nil {
			b.Fatal(err)
		}
	}
}
