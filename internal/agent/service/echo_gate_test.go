package service

import (
	"bytes"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

// sound is n frames of a tone at db below full scale.
func sound(rate, n int, freq, db float64) []byte {
	x := make([]int16, n*rate/50)
	amp := math.Sqrt2 * 32768 * math.Pow(10, db/20)
	for i := range x {
		x[i] = int16(math.Round(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate))))
	}
	return pcm.Encode(x)
}

// voice has the low notes of one, chirp has not, as with an echo's remains or
// an s.
func voice(rate, n int, db float64) []byte { return sound(rate, n, 200, db) }
func chirp(rate, n int, db float64) []byte { return sound(rate, n, 1500, db) }

func silence(rate, n int) []byte { return make([]byte, n*pcm.FrameBytes(rate)) }

func join(p ...[]byte) []byte { return bytes.Join(p, nil) }

func TestEchoGate(t *testing.T) {
	for _, rate := range callRates {
		n := pcm.FrameBytes(rate)
		// run has both directions pass, and returns what is left of ours.
		run := func(far, near []byte) []byte {
			var g echoGate
			var out []byte
			for i := 0; i < len(near); i += n {
				if i < len(far) {
					g.heard(far[i : i+n])
				} else {
					g.heard(make([]byte, n))
				}
				out = append(out, g.pass(bytes.Clone(near[i:i+n]), 0)...)
			}
			return out
		}
		peak := func(p []byte) float64 {
			top := -200.0
			for i := 0; i < len(p); i += n {
				top = max(top, loudness(p[i:i+n]))
			}
			return top
		}

		// What two real calls had: the far end at -12 dB, and 400 ms later
		// what was left of it in our microphone, at -46.
		for _, late := range []int{14, 20, 24} {
			far := join(silence(rate, 10), voice(rate, 25, -12))
			echo := join(silence(rate, 10+late), chirp(rate, 25, -46), silence(rate, 10))
			got := run(far, echo)
			// The gate takes 5 ms to shut.
			if l := loudness(got[(10+late)*n:][:n]); l > -54 {
				t.Errorf("%d Hz: an echo %d ms late starts at %.0f dB", rate, 20*late, l)
			}
			if l := peak(got[(11+late)*n:]); l > -68 {
				t.Errorf("%d Hz: an echo %d ms late is still at %.0f dB", rate, 20*late, l)
			}
		}

		// One that waited 500 ms longer in the queue is found all the same.
		var slow echoGate
		for i := range 110 {
			slow.heard(voice(rate, 1, map[bool]float64{true: -12, false: -90}[i >= 10 && i < 35]))
			if i >= 55 && i < 80 {
				if f := slow.pass(chirp(rate, 1, -46), 25); i > 56 && loudness(f) > -68 {
					t.Errorf("%d Hz: frame %d of a late echo is at %.0f dB", rate, i, loudness(f))
				}
			} else {
				slow.pass(silence(rate, 1), 25)
			}
		}

		// Whatever is no echo passes as it came.
		pause := silence(rate, 40)
		for _, tc := range []struct {
			name      string
			far, near []byte
		}{
			{"our voice over the far end's", voice(rate, 50, -12), voice(rate, 50, -25)},
			{"our quiet voice over the far end's", voice(rate, 90, -12), join(pause, voice(rate, 50, -50))},
			{"the end of a word", voice(rate, 65, -12), join(pause, voice(rate, 25, -25), chirp(rate, 8, -48))},
			{"the s an answer starts with", voice(rate, 40, -12), join(pause, silence(rate, 30), chirp(rate, 5, -50), voice(rate, 20, -25))},
			{"a soft sound when nobody has spoken", nil, join(pause, chirp(rate, 50, -65))},
			{"a soft sound after a far end that is quiet too", voice(rate, 40, -48), join(pause, chirp(rate, 20, -80))},
			{"steady noise on our side", join(pause, voice(rate, 50, -12)), chirp(rate, 150, -50)},
		} {
			if got := run(tc.far, tc.near); !bytes.Equal(got, tc.near) {
				t.Errorf("%d Hz: %s was changed", rate, tc.name)
			}
		}

		// Our own voice lets an echo through no longer than it takes to fade.
		got := run(voice(rate, 100, -12), join(pause, voice(rate, 5, -25), chirp(rate, 20, -46)))
		if l := peak(got[(40+5+echoHold+1)*n:]); l > -68 {
			t.Errorf("%d Hz: after our voice the echo stays at %.0f dB", rate, l)
		}

		// The echo of a sound that goes on is not taken for noise on our side.
		got = run(join(pause, voice(rate, 260, -12)), join(pause, silence(rate, 20), chirp(rate, 240, -46)))
		if l := peak(got[61*n:]); l > -68 {
			t.Errorf("%d Hz: the echo of a long sound is at %.0f dB", rate, l)
		}

		// Someone else's room has its own noise, which is left alone too.
		var g echoGate
		other, noise := &AudioStream{}, chirp(rate, 1, -50)
		for i := range 200 {
			g.heard(voice(rate, 1, map[bool]float64{true: -12, false: -90}[i%100 > 50]))
			if i < 100 {
				g.from(nil)
				g.pass(silence(rate, 1), 0)
				continue
			}
			g.from(other)
			if f := g.pass(bytes.Clone(noise), 0); !bytes.Equal(f, noise) {
				t.Errorf("%d Hz: frame %d of another microphone's noise was changed", rate, i)
				break
			}
		}

		// The gate moves without a click, and our voice is back at once.
		far, near := voice(rate, 60, -12), join(pause, chirp(rate, 60, -46))
		got = run(far, near)
		in, out := pcm.Decode(near), pcm.Decode(got)
		last, lowest := 1.0, 1.0
		for i, v := range in {
			if v < 100 && v > -100 {
				continue
			}
			gain := float64(out[i]) / float64(v)
			if math.Abs(gain-last) > 0.15 {
				t.Errorf("%d Hz: the gain jumps from %.2f to %.2f at sample %d", rate, last, gain, i)
				break
			}
			last, lowest = gain, min(lowest, gain)
		}
		if lowest > 0.08 || last != 1 {
			t.Errorf("%d Hz: the gain went to %.2f and back to %.2f", rate, lowest, last)
		}
		got = run(voice(rate, 100, -12), join(pause, chirp(rate, 10, -46), voice(rate, 10, -25)))
		if l := loudness(got[50*n : 51*n]); l < -27 {
			t.Errorf("%d Hz: the first frame of our voice is at %.0f dB", rate, l)
		}
	}
}

// A listener's echo of the far end reaches neither the far end nor the
// recording; its voice does.
func TestEchoIsTakenOutOfTheCall(t *testing.T) {
	for _, rate := range callRates {
		synctest.Test(t, func(t *testing.T) {
			b := answered(t, rate)
			s := b.attach(rate)
			n := pcm.FrameBytes(rate)
			echoes := 0 // frames in which it is still to be heard
			var speakers sync.WaitGroup
			speakers.Go(func() {
				speak(join(silence(rate, 10), voice(rate, 25, -12), silence(rate, 100)), n, func(f []byte) { b.far.Write(f) })
			})
			speakers.Go(func() {
				speak(join(silence(rate, 30), chirp(rate, 20, -46), silence(rate, 20), voice(rate, 20, -25)), n, func(f []byte) { s.Write(f) })
			})
			came := false
			for deadline := time.After(4 * time.Second); !came; {
				select {
				case f := <-b.said:
					if l := loudness(f); l > -30 {
						came = true
					} else if l > -65 {
						echoes++
					}
				case <-deadline:
					t.Fatalf("%d Hz: our voice did not come through", rate)
				}
			}
			if echoes > 2 { // while the gate shuts, and the start of our voice
				t.Errorf("%d Hz: the far end gets %d frames of its echo", rate, echoes)
			}
			speakers.Wait()
			s.Close()
		})
	}
}
