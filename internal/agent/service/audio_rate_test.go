package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/store"
)

// tones is a second of 440 Hz, which every rate carries, of 6 kHz, which 8 kHz
// cannot, and of 13 kHz, which only 48 kHz can.
func tones(rate int) []byte {
	x := make([]int16, rate)
	for i := range x {
		at := 2 * math.Pi * float64(i) / float64(rate)
		v := 8000 * math.Sin(440*at)
		if rate >= pcm.Wide {
			v += 6000 * math.Sin(6000*at)
		}
		if rate == pcm.Full {
			v += 5000 * math.Sin(13000*at)
		}
		x[i] = int16(v)
	}
	return pcm.Encode(x)
}

// level is the amplitude of one frequency in p.
func level(p []byte, freq float64, rate int) float64 {
	x := pcm.Decode(p)
	var re, im float64
	for i, v := range x {
		s, c := math.Sincos(2 * math.Pi * freq * float64(i) / float64(rate))
		re, im = re+float64(v)*c, im+float64(v)*s
	}
	return 2 * math.Hypot(re, im) / float64(len(x))
}

// checkTones checks that p, at rate, is tones by way of the rate least. 2 and
// 3 kHz are where 6 and 13 kHz would turn up had their samples been thinned out
// without a filter; 220, 880, 147 and 1320 Hz are where 440 would if a rate was
// wrong.
func checkTones(t *testing.T, name string, p []byte, rate, least int) {
	t.Helper()
	if l := level(p, 440, rate); l < 7500 || l > 8500 {
		t.Errorf("%s: 440 Hz at %.0f, want 8000", name, l)
	}
	for _, freq := range []float64{147, 220, 880, 1320, 2000, 3000} {
		if l := level(p, freq, rate); l > 100 {
			t.Errorf("%s: %.0f Hz at %.0f", name, freq, l)
		}
	}
	for _, c := range []struct {
		needs      int
		freq, want float64
	}{{pcm.Wide, 6000, 6000}, {pcm.Full, 13000, 5000}} {
		if rate < c.needs {
			continue
		}
		if l := level(p, c.freq, rate); least >= c.needs && math.Abs(l-c.want) > 500 || least < c.needs && l > 100 {
			t.Errorf("%s: %.0f Hz at %.0f", name, c.freq, l)
		}
	}
}

// rateBench is a call of any rate with its far end.
type rateBench struct {
	svc  *Service
	far  net.Conn
	rate int
	said chan []byte // frames the far end gets
}

func newRateBench(t *testing.T, rate int, opts Options) (*rateBench, *fakeLine, *healthModem) {
	t.Helper()
	far, near := net.Pipe()
	t.Cleanup(func() { far.Close() })
	line := newFakeLine()
	line.audio, line.rate = near, rate
	if rate != pcm.Narrow {
		opts.HostVoice = func(context.Context, HostVoiceEnv) (HostVoice, error) { return line, nil }
	} else {
		opts.OpenAudio = func() (io.ReadWriteCloser, error) { return near, nil }
	}
	svc, _, fake, _ := healthService(t, opts)
	b := &rateBench{svc: svc, far: far, rate: rate, said: make(chan []byte, 1000)}
	go func() {
		for {
			f := make([]byte, pcm.FrameBytes(rate))
			if _, err := io.ReadFull(far, f); err != nil {
				return
			}
			b.said <- f
		}
	}()
	return b, line, fake
}

func answered(t *testing.T, rate int) *rateBench {
	t.Helper()
	b, line, fake := newRateBench(t, rate, Options{})
	if err := b.svc.Dial(context.Background(), "13900000000"); err != nil {
		t.Fatal(err)
	}
	if rate != pcm.Narrow {
		line.set(func(f *fakeLine) { f.calls[0].State = modem.CallActive })
	} else {
		fake.set(func(f *healthModem) { f.calls[0].State = modem.CallActive })
	}
	waitFor(t, "audio", func() bool { return b.svc.Snapshot().Audio.Active })
	if got := b.svc.Snapshot().Audio.Rate; got != rate {
		t.Fatalf("the snapshot says %d Hz", got)
	}
	return b
}

func (b *rateBench) attach(best int) *AudioStream {
	b.svc.audioMu.Lock()
	defer b.svc.audioMu.Unlock()
	return b.svc.attachLocked(CallTarget{}, true, best)
}

var callRates = []int{pcm.Narrow, pcm.Wide, pcm.Full}

// speak has write take p in frames at the pace of a call.
func speak(p []byte, frame int, write func([]byte)) {
	tick := time.NewTicker(frameTime)
	defer tick.Stop()
	for i := 0; i < len(p); i += frame {
		<-tick.C
		write(p[i : i+frame])
	}
}

// speakOn repeats p until stop.
func speakOn(stop <-chan struct{}, p []byte, frame int, write func([]byte)) {
	tick := time.NewTicker(frameTime)
	defer tick.Stop()
	for i := 0; ; i = (i + frame) % len(p) {
		select {
		case <-stop:
			return
		case <-tick.C:
			write(p[i : i+frame])
		}
	}
}

func TestListenersGetARateTheyKnow(t *testing.T) {
	for _, rate := range callRates {
		synctest.Test(t, func(t *testing.T) {
			b := answered(t, rate)
			type heard struct {
				name  string
				rate  int
				voice []byte
			}
			done := make(chan heard, len(callRates))
			for _, best := range callRates {
				s := b.attach(best)
				name, rate := fmt.Sprintf("%d Hz call, one that knows %d", b.rate, best), min(b.rate, best)
				go func() {
					var got []byte
					for range 45 {
						select {
						case f := <-s.Frames():
							if len(f) != pcm.FrameBytes(rate) {
								t.Errorf("%s: a frame of %d bytes", name, len(f))
							}
							got = append(got, f...)
						case <-time.After(2 * time.Second):
							t.Errorf("%s: no more sound", name)
						}
					}
					done <- heard{name, rate, got}
				}()
			}
			speak(tones(rate), pcm.FrameBytes(rate), func(f []byte) { b.far.Write(f) })
			for range callRates {
				h := <-done
				// Without the filter's start.
				checkTones(t, h.name, h.voice[len(h.voice)/9:], h.rate, h.rate)
			}
		})
	}
}

func TestSpeakersAreConverted(t *testing.T) {
	for _, rate := range callRates {
		for _, best := range callRates {
			for _, speaks := range callRates {
				if speaks > best {
					continue
				}
				name := fmt.Sprintf("%d Hz call, one that knows %d and speaks %d", rate, best, speaks)
				synctest.Test(t, func(t *testing.T) {
					b := answered(t, rate)
					stop := make(chan struct{})
					var speakers sync.WaitGroup
					speakers.Go(func() { // the uplink follows it
						speakOn(stop, make([]byte, 2*rate), pcm.FrameBytes(rate), func(f []byte) { b.far.Write(f) })
					})
					s := b.attach(best)
					speakers.Go(func() { speakOn(stop, tones(speaks), pcm.FrameBytes(speaks), func(f []byte) { s.Write(f) }) })
					var got []byte
					for silent := 0; len(got) < 30*pcm.FrameBytes(rate); {
						select {
						case f := <-b.said:
							if bytes.Equal(f, make([]byte, len(f))) {
								if silent++; silent > 60 {
									t.Fatalf("%s: nothing but silence", name)
								}
								got = nil // a gap: the tone starts over
								continue
							}
							got = append(got, f...)
						case <-time.After(2 * time.Second):
							t.Fatalf("%s: no sound", name)
						}
					}
					close(stop)
					speakers.Wait()
					checkTones(t, name, got[2*pcm.FrameBytes(rate):], rate, min(rate, speaks))
					s.Close()
				})
			}
		}
	}
}

// A listener that only knows less must not have what it cannot say taken for
// something else.
func TestFramesOfAnUnknownRate(t *testing.T) {
	r := streamRates{best: pcm.Wide}
	if f := r.toCall(pcm.Narrow, make([]byte, pcm.FrameBytes(pcm.Full))); len(f) != pcm.FrameBytes(pcm.Full) {
		t.Fatalf("%d bytes", len(f)) // as ever: 8 kHz unless it is a frame of 16
	}
}

// flat says whether p is, but for a filter's start and end, v throughout.
func flat(p []byte, v int16) bool {
	x := pcm.Decode(p)
	for _, s := range x[len(x)/4 : len(x)*3/4] {
		if d := int(s) - int(v); d < -60 || d > 60 {
			return false
		}
	}
	return true
}

// The assistant's words last as long and its recording plays as fast on a
// call of the host line as on one of 8 kHz. It hears 16 kHz whatever the call
// has, speaks at 24 where that can be heard, and an owner who listens in hears both
// sides.
func TestAssistantOnHostCall(t *testing.T) {
	for _, c := range []struct {
		rate          int
		superWideband bool
		speaks        int
	}{
		{pcm.Wide, false, pcm.Wide}, {pcm.Wide, true, pcm.Wide},
		{pcm.Full, false, pcm.Wide}, {pcm.Full, true, pcm.Speech},
	} {
		rate := c.rate
		ai := &fakeAssistant{heard: make(chan []byte, 1), done: make(chan struct{})}
		dir := t.TempDir()
		b, line, _ := newRateBench(t, rate, Options{
			Assistant: ai, RecordingDir: dir, KeepRecording: func(context.Context, string, bool) bool { return true },
		})
		startDownlink(t, b.far, bytes.Repeat([]byte{0x00, 0x08}, rate/50))
		b.svc.audioMu.Lock()
		owner := b.svc.attachLocked(CallTarget{}, false, pcm.Full)
		b.svc.audioMu.Unlock()
		both := make(chan bool, 1)
		go func() {
			for {
				select {
				case f := <-owner.Frames():
					if len(f) != pcm.FrameBytes(rate) {
						t.Errorf("%d Hz: the owner gets a frame of %d bytes", rate, len(f))
					}
					if flat(f, 0x0800+0x1122) {
						both <- true
						return
					}
				case <-owner.Done():
					both <- false
					return
				}
			}
		}()
		line.set(func(f *fakeLine) {
			f.calls = []modem.Call{{ID: 4, Incoming: true, State: modem.CallIncoming, Number: "13900000002", SuperWideband: c.superWideband}}
		})
		select {
		case f := <-ai.heard:
			if x := pcm.Decode(f); len(f) != 640 || x[319] < 0x0800-60 || x[319] > 0x0800+60 {
				t.Fatalf("%d Hz: the assistant heard a frame of %d bytes that ends in %d", rate, len(f), x[len(x)-1])
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the assistant heard nothing")
		}
		for spoke := false; !spoke; {
			select {
			case f := <-b.said:
				spoke = flat(f, 0x1122)
			case <-time.After(2 * time.Second):
				t.Fatalf("%d Hz: the assistant's words did not come", rate)
			}
		}
		<-ai.done
		calls, _, err := b.svc.store.ListCalls(context.Background(), "", "", 10, 0)
		if err != nil || len(calls) != 1 {
			t.Fatalf("calls %v, %v", calls, err)
		}
		waitFor(t, "recording", func() bool {
			c, _ := b.svc.store.GetCall(context.Background(), calls[0].ID)
			calls[0] = c
			return c.Recording != ""
		})
		wav, err := os.ReadFile(filepath.Join(dir, calls[0].Recording))
		if err != nil {
			t.Fatal(err)
		}
		if got := binary.LittleEndian.Uint32(wav[24:]); got != 16000 || ai.rates.Load() != (AssistantRates{16000, c.speaks}) {
			t.Fatalf("%d Hz, %v: the recording says %d Hz, the assistant was told %v", rate, c.superWideband, got, ai.rates.Load())
		}
		// It was on the call for the 1.5 s it waits before it hangs up, and a bit.
		if s := float64(len(wav)-44) / 32000; s < 1.4 || s > 4 {
			t.Fatalf("%d Hz: %.1f s recorded", rate, s)
		}
		owner.Close()
		if !<-both {
			t.Errorf("%d Hz: the owner did not hear both sides at once", rate)
		}
	}
}

// What an answered call's voice comes in is kept with it, as it gets better,
// and nothing is said of one that was not answered.
func TestCallSound(t *testing.T) {
	ctx := context.Background()
	last := func(s *Service) store.CallRecord {
		calls, _, err := s.store.ListCalls(ctx, "", "", 1, 0)
		if err != nil || len(calls) != 1 {
			t.Fatalf("%v, %v", calls, err)
		}
		return calls[0]
	}
	is := func(s *Service, codec string, rate int) {
		t.Helper()
		waitFor(t, fmt.Sprintf("%s at %d", codec, rate), func() bool { c := last(s); return c.Codec == codec && c.Rate == rate })
		// The call shows it a moment after its record has it.
		waitFor(t, fmt.Sprintf("the call to show %s at %d", codec, rate), func() bool {
			c := s.Snapshot().Calls
			return len(c) != 1 || c[0].Codec == codec && c[0].Rate == rate
		})
	}
	b, line, _ := newRateBench(t, pcm.Full, Options{})
	sounds := func(state modem.CallState, codec string, rate int) {
		line.set(func(f *fakeLine) { f.calls[0].State, f.calls[0].Codec, f.calls[0].Rate = state, codec, rate })
	}
	if err := b.svc.Dial(ctx, "13900000000"); err != nil {
		t.Fatal(err)
	}
	sounds(modem.CallAlerting, "AMR", pcm.Narrow) // the network's ringback
	waitFor(t, "ringing", func() bool { return len(b.svc.Snapshot().Calls) == 1 })
	is(b.svc, "", 0)
	sounds(modem.CallActive, "EVS", 0)
	is(b.svc, "EVS", 0)
	sounds(modem.CallActive, "EVS", pcm.Wide)
	is(b.svc, "EVS", pcm.Wide)
	sounds(modem.CallActive, "EVS", 32000)
	is(b.svc, "EVS", 32000)
	line.set(func(f *fakeLine) { f.calls = nil })
	// Or the call still shown would pass for the next one.
	waitFor(t, "end", func() bool { return last(b.svc).Status == store.CallCompleted && len(b.svc.Snapshot().Calls) == 0 })
	is(b.svc, "EVS", 32000)

	line.set(func(f *fakeLine) {
		f.calls = []modem.Call{{ID: 5, Incoming: true, State: modem.CallIncoming, Number: "13900000002", Codec: "EVS", Rate: 32000}}
	})
	waitFor(t, "ringing", func() bool { return len(b.svc.Snapshot().Calls) == 1 })
	line.set(func(f *fakeLine) { f.calls = nil })
	waitFor(t, "missed", func() bool { return last(b.svc).Status == store.CallMissed })
	is(b.svc, "", 0)

	is(answered(t, pcm.Narrow).svc, "", pcm.Narrow) // a module's
}

// In an EVS call the other side gets what the assistant says above 8 kHz.
func TestAssistantSpeaksUpTo12kHz(t *testing.T) {
	b := answered(t, pcm.Full)
	go speak(make([]byte, 4*pcm.Full), pcm.FrameBytes(pcm.Full), func(f []byte) { b.far.Write(f) }) // the uplink follows it
	x := make([]int16, pcm.Speech)
	for i := range x {
		at := 2 * math.Pi * float64(i) / pcm.Speech
		x[i] = int16(8000*math.Sin(440*at) + 6000*math.Sin(9000*at))
	}
	c := &AssistantCall{svc: b.svc, rates: assistantRates(pcm.Full, true), in: make(chan []byte, 100), done: make(chan struct{})}
	c.Play(pcm.Encode(x))
	c.EndSpeech()
	b.svc.audioMu.Lock()
	b.svc.ai = c
	b.svc.audioMu.Unlock()
	var got []byte
	for len(got) < 30*pcm.FrameBytes(pcm.Full) {
		select {
		case f := <-b.said:
			if got = append(got, f...); bytes.Equal(f, make([]byte, len(f))) {
				got = nil
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no sound")
		}
	}
	got = got[2*pcm.FrameBytes(pcm.Full):] // without the filter's start
	for freq, want := range map[float64]float64{440: 8000, 9000: 6000, 15000: 0, 2000: 0, 880: 0} {
		if l := level(got, freq, pcm.Full); math.Abs(l-want) > 500 {
			t.Errorf("%.0f Hz at %.0f, want %.0f", freq, l, want)
		}
	}
	select {
	case f := <-c.Frames():
		if len(f) != pcm.FrameBytes(pcm.Wide) {
			t.Errorf("it hears frames of %d bytes", len(f))
		}
	default:
		t.Error("it hears nothing")
	}
}

func TestAssistantTimesByRate(t *testing.T) {
	for _, rate := range []int{pcm.Narrow, pcm.Wide, pcm.Speech} {
		c := &AssistantCall{rates: AssistantRates{min(rate, pcm.Wide), rate}}
		c.Play(make([]byte, 2*rate))
		if got := c.Queued(); got != time.Second {
			t.Errorf("%d Hz: a second lasts %v", rate, got)
		}
		if f := c.next(); len(f) != pcm.FrameBytes(rate) {
			t.Errorf("%d Hz: a frame of %d bytes", rate, len(f))
		}
	}
}

func TestRecorder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		read := func(r *recorder) (rate int, x []int16) {
			t.Helper()
			var b bytes.Buffer
			if err := r.writeWAV(&b); err != nil {
				t.Fatal(err)
			}
			p := b.Bytes()
			if n := int(binary.LittleEndian.Uint32(p[40:])); n != len(p)-44 || int(binary.LittleEndian.Uint32(p[4:])) != len(p)-8 {
				t.Fatalf("the header says %d bytes, there are %d", n, len(p)-44)
			}
			if br := binary.LittleEndian.Uint32(p[28:]); br != 2*binary.LittleEndian.Uint32(p[24:]) {
				t.Fatalf("%d bytes a second", br)
			}
			return int(binary.LittleEndian.Uint32(p[24:])), pcm.Decode(p[44:])
		}
		frame := func(rate int, v int16) []byte { return pcm.Encode(slices.Repeat([]int16{v}, rate/50)) }
		for _, rate := range []int{pcm.Narrow, pcm.Wide} {
			// The two sides add up, and stop at the loudest there is.
			r := newRecorder(rate)
			r.add(trackDown, frame(rate, 1000))
			r.add(trackDown, frame(rate, 30000))
			r.add(trackUp, frame(rate, -300))
			r.add(trackUp, frame(rate, 30000))
			got, x := read(r)
			n := rate / 50
			if want := append(slices.Repeat([]int16{700}, n), slices.Repeat([]int16{math.MaxInt16}, n)...); got != rate || !slices.Equal(x, want) {
				t.Fatalf("%d Hz, %d samples: %d, %d", got, len(x), x[0], x[len(x)-1])
			}
			if r.length() != 40*time.Millisecond {
				t.Fatalf("lasts %v", r.length())
			}

			// One side was gone for 25 s: silence, over more than one chunk.
			r = newRecorder(rate)
			r.add(trackDown, frame(rate, 1000))
			r.start = r.start.Add(-25 * time.Second)
			r.add(trackDown, frame(rate, 2000))
			if d := r.length(); d < 25*time.Second || d > 25*time.Second+200*time.Millisecond {
				t.Fatalf("lasts %v", d)
			}
			_, x = read(r)
			if x[0] != 1000 || x[len(x)-1] != 2000 || slices.ContainsFunc(x[n:len(x)-n], func(v int16) bool { return v != 0 }) {
				t.Fatal("the gap is not silence")
			}
			// Half a sample from a client is nothing, not a place in the file.
			was := r.length()
			r.start = r.start.Add(-25 * time.Second)
			r.add(trackUp, []byte{1})
			if _, x = read(r); r.length() != was || len(x) != r.samples(was) {
				t.Fatalf("lasts %v, was %v", r.length(), was)
			}

			// After an hour it stops, however long the call goes on.
			r = newRecorder(rate)
			r.start = r.start.Add(-maxRecording + 5*time.Second)
			r.add(trackUp, frame(rate, 3000))
			kept := r.length()
			r.start = r.start.Add(-time.Hour)
			for range 3 {
				r.add(trackUp, frame(rate, 4000))
				r.add(trackDown, frame(rate, 4000))
			}
			if _, x = read(r); r.length() != kept || kept > maxRecording || len(x) == 0 || x[len(x)-1] != 3000 {
				t.Fatalf("lasts %v after %v, %d samples", r.length(), kept, len(x))
			}
		}
	})
}

// A call at 48 kHz is recorded at 16, each side through a filter of its own.
func TestRecorderOfAFullRateCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRecorder(pcm.Full)
		down, up := tones(pcm.Full), sound(pcm.Full, 50, 1500, -20)
		n := pcm.FrameBytes(pcm.Full)
		for i := 0; i < len(down); i += n {
			r.add(trackDown, down[i:i+n])
			r.add(trackUp, up[i:i+n])
		}
		if r.rate != pcm.Wide || r.length() != time.Second {
			t.Fatalf("%v at %d Hz", r.length(), r.rate)
		}
		var b bytes.Buffer
		if err := r.writeWAV(&b); err != nil {
			t.Fatal(err)
		}
		p := b.Bytes()[44:]
		checkTones(t, "recording", p[len(p)/10:], pcm.Wide, pcm.Wide)
		if l := level(p[len(p)/10:], 1500, pcm.Wide); l < 4400 || l > 4900 {
			t.Errorf("our side at %.0f", l)
		}
	})
}

func TestRecorderLeavesNoHalfFile(t *testing.T) {
	r := newRecorder(pcm.Wide)
	r.add(trackUp, make([]byte, 640))
	dir := t.TempDir()
	if err := r.save(filepath.Join(dir, "no", "such.wav")); err == nil {
		t.Fatal("saved where there is no folder")
	}
	path := filepath.Join(dir, "a.wav")
	if err := r.save(path); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 || info.Size() != 44+640 {
		t.Fatalf("%v, %v", info, err)
	}
}
