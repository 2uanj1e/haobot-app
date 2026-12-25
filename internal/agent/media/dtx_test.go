package media

import (
	"encoding/hex"
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"testing"

	"github.com/pion/rtp"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// What an encoder with DTX sends for silence: SID_FIRST once speech has ended,
// SID_UPDATE two frames later and then every eight; nothing in between.
var sids = map[bool][2]string{
	true:  {"4c0000000002", "4ce3df3de012"},
	false: {"4439f1f36c06", "4426c783681e"},
}

func sid(t *testing.T, wideband, update bool) []byte {
	t.Helper()
	i := 0
	if update {
		i = 1
	}
	b, err := hex.DecodeString(sids[wideband][i])
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// level is a frame's strength in dB below full scale.
func level(x []int16) float64 { return 20 * math.Log10(max(rms(x), 0.01)/32768) }

// A decoder makes comfort noise from the frames before it. One that has had
// few or none must not fill in noise of its own.
func TestDecoderStartsQuiet(t *testing.T) {
	for _, wideband := range []bool{true, false} {
		for before := range 10 {
			t.Run(fmt.Sprintf("wideband=%v,before=%d", wideband, before), func(t *testing.T) {
				c := needCodec(t, wideband, defaultMode(wideband))
				frames := [][]byte{}
				for range before {
					f, err := c.Encode(make([]int16, Samples(wideband)))
					if err != nil {
						t.Fatal(err)
					}
					frames = append(frames, f)
				}
				frames = append(frames, sid(t, wideband, false), nil, nil, sid(t, wideband, true), nil, nil, nil)
				for i, f := range frames {
					voice, err := c.Decode(f)
					if err != nil {
						t.Fatal(err)
					}
					if l := level(voice); l > -70 {
						t.Errorf("frame %d of silence is at %.0f dB", i, l)
					}
				}
			})
		}
	}
}

// The decoders give 14 or 13 bits. Noise weaker than the last of them comes out
// as that bit going on and off, which is to be silence instead. Noise around
// the limit must not come and go, however strong the far end says it is.
func TestFaintNoiseIsSilence(t *testing.T) {
	for _, wideband := range []bool{true, false} {
		first := 28 // bit of the noise's strength in a SID frame
		if !wideband {
			first = 29
		}
		silent := 0
		for strength := range 64 {
			c := needCodec(t, wideband, defaultMode(wideband))
			update := sid(t, wideband, true)
			for i := range 6 {
				at := 8 + first + i
				update[at/8] &^= 0x80 >> (at % 8)
				update[at/8] |= byte(strength>>(5-i)&1) << 7 >> (at % 8)
			}
			quiet, changes, before := 0, 0, false
			const settle, frames = 80, 160
			for i := range settle + frames {
				var f []byte
				if i == 0 {
					f = sid(t, wideband, false)
				} else if i%8 == 3 {
					f = update
				}
				voice, err := c.Decode(f)
				if err != nil {
					t.Fatal(err)
				}
				now := level(voice) < -100
				if i >= settle {
					if now {
						quiet++
					}
					if now != before {
						changes++
					}
				}
				before = now
			}
			if changes > 1 {
				t.Errorf("wideband=%v: noise of strength %d comes and goes %d times", wideband, strength, changes)
			}
			if quiet == frames {
				silent++
			}
		}
		if silent == 0 || silent > 20 {
			t.Errorf("wideband=%v: %d of 64 strengths are silent", wideband, silent)
		}
	}
}

// listener is a codec that notes what it is given to decode.
type listener struct {
	fakeCodec
	got [][]byte
}

func (l *listener) Decode(frame []byte) ([]int16, error) {
	l.got = append(l.got, slices.Clone(frame))
	return l.fakeCodec.Decode(frame)
}

// far is a stream without a socket and without a clock, and the far end that
// sends to it: tick is 20 ms.
type far struct {
	t     *testing.T
	s     *Stream
	heard *listener
	seq   uint16
	spoke int // speech frames sent
}

func newFar(t *testing.T) *far {
	heard := &listener{fakeCodec: fakeCodec{wb: true}}
	return &far{t: t, heard: heard, seq: 65500, s: &Stream{
		format: Format{Wideband: true, PT: 107}, codec: heard, mode: 2, limit: 8, jit: newJitter(jitterTarget, jitterMax), lost: conceal,
		up: pcm.NewResampler(pcm.Narrow, Rate), down: pcm.NewResampler(Rate, pcm.Narrow),
		remote: netip.MustParseAddrPort("[2001:db8::1]:4000"),
	}}
}

// packet makes the next packet in order, to be handed to arrive.
func (f *far) packet(frame []byte) []byte {
	f.t.Helper()
	payload, err := Pack([][]byte{frame}, true, false, FTNoData)
	if err != nil {
		f.t.Fatal(err)
	}
	b, err := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 107, SequenceNumber: f.seq}, Payload: payload}).Marshal()
	if err != nil {
		f.t.Fatal(err)
	}
	f.seq++
	return b
}

// speech is a speech frame that says which it is.
func (f *far) speech() []byte {
	b := make([]byte, 33)
	b[0], b[1], b[2] = 2<<3|1<<2, byte(f.spoke>>8), byte(f.spoke)
	f.spoke++
	return f.packet(b)
}

func (f *far) arrive(b []byte) { f.s.take(b, &net.UDPAddr{IP: net.ParseIP("2001:db8::1"), Port: 4000}) }

func (f *far) tick(n int) {
	for range n {
		f.s.next()
	}
}

// checkHeard wants every speech frame played, once and in order.
func (f *far) checkHeard(what string) {
	f.t.Helper()
	want := 0
	for _, b := range f.heard.got {
		if len(b) == 0 || b[0]>>3 != 2 {
			continue
		}
		if n := int(b[1])<<8 | int(b[2]); n != want {
			f.t.Fatalf("%s: speech frame %d came after %d", what, n, want-1)
		}
		want++
	}
	if want != f.spoke {
		f.t.Fatalf("%s: heard %d of %d speech frames", what, want, f.spoke)
	}
}

// The far end sends nothing while nobody speaks. However long that takes, the
// words after it are heard from the first.
func TestSpeechAfterPause(t *testing.T) {
	for pause := 1; pause <= 60; pause++ {
		f := newFar(t)
		for range 3 { // sentences
			for range 20 {
				f.arrive(f.speech())
				f.tick(1)
			}
			for i := range pause {
				switch {
				case i == 0:
					f.arrive(f.packet(sid(t, true, false)))
				case i%8 == 3:
					f.arrive(f.packet(sid(t, true, true)))
				}
				f.tick(1)
			}
		}
		f.tick(20)
		f.checkHeard(fmt.Sprintf("pause of %d frames", pause))
	}
}

// Packets that are up to 40 ms late, which the buffer is there for, or once
// in a while 100 ms are all heard.
func TestSpeechWithJitter(t *testing.T) {
	for seed := range uint64(50) {
		r := rand.New(rand.NewPCG(seed, 1))
		f := newFar(t)
		due := map[int][][]byte{}
		last := 0
		for i := range 400 {
			late := r.IntN(3)
			if i%97 == 50 {
				late = 5
			}
			last = max(last, i+late) // the network keeps the order
			due[last] = append(due[last], f.speech())
		}
		for i := range 450 {
			for _, b := range due[i] {
				f.arrive(b)
			}
			f.tick(1)
		}
		f.checkHeard(fmt.Sprintf("seed %d", seed))
	}
}

// Between the packets that describe the silence the decoder goes on making it,
// without a break; when they stop coming it ends.
func TestComfortNoiseHasNoGaps(t *testing.T) {
	f := newFar(t)
	for range 20 {
		f.arrive(f.speech())
		f.tick(1)
	}
	f.arrive(f.packet(sid(t, true, false)))
	f.tick(10)
	f.heard.got = nil
	const ticks = 200
	for i := range ticks {
		if i%8 == 0 {
			f.arrive(f.packet(sid(t, true, true)))
		}
		f.tick(1)
	}
	if n := len(f.heard.got); n != ticks {
		t.Errorf("decoded in %d of %d frames", n, ticks)
	}
	f.heard.got = nil
	f.tick(200)
	if n := len(f.heard.got); n > 30 { // from 50 on the AMR-NB decoder is loud
		t.Errorf("made %d frames of noise after the last packet", n)
	}
}
