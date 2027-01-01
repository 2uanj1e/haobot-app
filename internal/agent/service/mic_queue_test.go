package service

import (
	"encoding/binary"
	"math/rand/v2"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/quality"
)

// wirePort is a line that keeps the numbers of the microphone frames it is given.
type wirePort struct{ got []int } // 0 is silence

func (*wirePort) Read(b []byte) (int, error) {
	time.Sleep(frameTime)
	return copy(b, make([]byte, audioFrame)), nil
}
func (p *wirePort) Write(b []byte) (int, error) {
	p.got = append(p.got, int(binary.LittleEndian.Uint16(b)))
	return len(b), nil
}
func (*wirePort) Close() error { return nil }

// arrival says when a lump comes that is due at a time.
type arrival func(due time.Duration) time.Duration

// late is up to so much later.
func late(most time.Duration) arrival {
	dice := rand.New(rand.NewPCG(1, 2))
	return func(due time.Duration) time.Duration { return due + time.Duration(dice.Int64N(int64(most)+1)) }
}

// breaks has the network stand still for the first stop of every 3 s.
func breaks(stop time.Duration) arrival {
	a := late(60 * time.Millisecond)
	return func(due time.Duration) time.Duration {
		at := a(due)
		return at + max(0, stop-at%(3*time.Second))
	}
}

// speakInLumps has a phone say frames 1 to n, size at a time.
func speakInLumps(t *testing.T, n, size int, comes arrival) (got []int, level quality.Level, cut int) {
	synctest.Test(t, func(t *testing.T) {
		port := &wirePort{}
		b := &audioBridge{
			rate: pcm.Narrow, frame: audioFrame, port: newPacedPort(port, audioFrame),
			done: make(chan struct{}), phone: quality.Meter{Limits: quality.AMR},
		}
		s := &Service{audio: b, hub: NewHub()}
		a := &AudioStream{svc: s}
		s.speaker = a
		go func() {
			for buf := make([]byte, audioFrame); ; {
				select {
				case <-b.done:
					return
				default:
					b.port.Read(buf)
				}
			}
		}()
		go s.paceUplink(b)
		time.Sleep(time.Second)
		start := time.Now()
		for i := 0; i < n; i += size {
			time.Sleep(time.Until(start.Add(comes(time.Duration(i+size) * frameTime))))
			for j := range size {
				frame := make([]byte, audioFrame)
				binary.LittleEndian.PutUint16(frame, uint16(i+j+1))
				a.Write(frame)
			}
		}
		b.mu.Lock()
		level = b.phone.Level(time.Now())
		b.mu.Unlock()
		time.Sleep(time.Second)
		close(b.done)
		b.port.Close()
		time.Sleep(time.Second)
		synctest.Wait()
		got, cut = port.got, b.up.cut
	})
	return got, level, cut
}

// A page sends 20 ms at a time, an iPhone 100, and one with a headset up to 400.
func TestLumpsLoseNothing(t *testing.T) {
	for _, size := range []int{1, 5, 10, 15, 20} {
		got, level, cut := speakInLumps(t, 1500, size, late(150*time.Millisecond))
		next, silent := 1, 0
		for _, v := range got {
			switch {
			case v == next:
				next++
			case v != 0:
				t.Fatalf("lumps of %d: frame %d where %d is due", size, v, next)
			case next > 1 && next <= 1500:
				silent++
			}
		}
		if next != 1501 || silent > micLate+1 || cut != 0 || level != quality.Good {
			t.Errorf("lumps of %d: %d came, %d silent in between, %d cut, %v", size, next-1, silent, cut, level)
		}
	}
}

// What the queue makes up for does not show, and what it cannot does.
func TestBreaksAreGraded(t *testing.T) {
	for _, c := range []struct {
		stop time.Duration
		want quality.Level
	}{{300 * time.Millisecond, quality.Good}, {800 * time.Millisecond, quality.Poor}, {time.Second, quality.Poor}} {
		if _, level, _ := speakInLumps(t, 1500, 5, breaks(c.stop)); level != c.want {
			t.Errorf("%v missing of every 3 s is %v, want %v", c.stop, level, c.want)
		}
	}
}

// A frame lost now and then is no bad signal, though the largest lumps leave the
// queue less room.
func TestOneLostFrameIsNotPoor(t *testing.T) {
	little := late(30 * time.Millisecond)
	for _, every := range []time.Duration{2 * time.Second, 4 * time.Second} {
		got, level, _ := speakInLumps(t, 6000, 20, func(due time.Duration) time.Duration {
			if due%every == 0 {
				return due + 260*time.Millisecond
			}
			return little(due)
		})
		came := 0
		for _, v := range got {
			if v != 0 {
				came++
			}
		}
		if came == 6000 || came < 5900 || level != quality.Good {
			t.Errorf("one lump late every %v: %d of 6000 came, and it is %v", every, came, level)
		}
	}
}

func TestDelayGoesAfterABreak(t *testing.T) {
	loud, quiet := voice(pcm.Narrow, 1, -20), silence(pcm.Narrow, 1)
	var q micQueue
	said, sent, missed := 0, 0, 0
	say := func() {
		f := loud
		if said++; said%4 == 0 {
			f = quiet
		}
		q.add(f)
	}
	run := func(seconds int) {
		for range 50 * seconds {
			say()
			switch f, _ := q.next(); {
			case f == nil:
				missed++
			case &f[0] == &loud[0]:
				sent++
			}
		}
	}
	run(10)
	if len(q.waiting) != 0 || missed != 0 || q.cut != 0 {
		t.Fatalf("a voice that comes evenly: %d wait, %d missed, %d cut", len(q.waiting), missed, q.cut)
	}
	for range micMost { // the network stands still, and then all comes at once
		q.next()
	}
	for range micMost {
		say()
	}
	run(3)
	if _, late := q.next(); late < 20 {
		t.Errorf("it is %d frames late, and nobody is told", late)
	}
	run(6)
	if len(q.waiting) > micLate+1 {
		t.Errorf("%d still wait after 9 s", len(q.waiting))
	}
	run(6)
	if len(q.waiting) > micSpare+1 {
		t.Errorf("%d still wait after 15 s", len(q.waiting))
	}
	for q.waiting != nil && len(q.waiting) > 0 { // muted
		if f, _ := q.next(); &f[0] == &loud[0] {
			sent++
		}
	}
	if want := said - said/4; want-sent > 1 || missed != 0 {
		t.Errorf("%d of %d loud frames sent, %d cut", sent, want, q.cut)
	}
}

// Whoever speaks next does not say what the one before had waiting.
func TestNextSpeakerStartsAfresh(t *testing.T) {
	for range 20 { // the listeners are in no order
		b := &audioBridge{rate: pcm.Narrow, frame: audioFrame}
		s := &Service{audio: b, hub: NewHub()}
		call := CallInfo{Generation: "g", Owner: CallTarget{Phone: 1, Stream: "a"}}
		s.audioMu.Lock()
		one := s.attachLocked(CallTarget{Generation: "g", Phone: 1, Stream: "a"}, true, pcm.Narrow)
		s.attachLocked(CallTarget{Generation: "g", Phone: 2, Stream: "b"}, false, pcm.Narrow)
		s.audioMu.Unlock()
		for range 5 {
			one.Write(make([]byte, audioFrame))
		}
		if len(b.up.waiting) != 5 {
			t.Fatalf("%d wait", len(b.up.waiting))
		}
		call.Owner = CallTarget{Phone: 2, Stream: "b"}
		s.publishMedia(call)
		if s.speaker == nil || s.speaker.target.Phone != 2 || len(b.up.waiting) != 0 {
			t.Fatalf("%v speaks, %d of the other's wait", s.speaker, len(b.up.waiting))
		}
	}
}
