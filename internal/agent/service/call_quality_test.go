package service

import (
	"context"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/modem"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/quality"
)

func TestReceptionWeak(t *testing.T) {
	cell := func(rsrp, rsrq, sinr int) modem.ServingCell {
		return modem.ServingCell{Valid: true, RAT: "LTE", RSRP: rsrp, RSRQ: rsrq, SINR: sinr}
	}
	for _, c := range []struct {
		name        string
		cell        modem.ServingCell
		weak, known bool
	}{
		{"good", cell(-85, -10, 20), false, true},
		{"far but clear", cell(-108, -11, 9), false, true},
		{"far", cell(-118, -13, 4), true, true},
		{"disturbed", cell(-90, -13, -3), true, true},
		{"a SINR too low for the module to tell", cell(-100, -19, 30), true, true},
		{"searching", modem.ServingCell{State: "SEARCH"}, true, true},
		{"no service on a strong cell", modem.ServingCell{Valid: true, State: "LIMSRV", RAT: "LTE", RSRP: -80, RSRQ: -9, SINR: 20}, true, true},
		{"GSM", modem.ServingCell{State: "NOCONN", RAT: "GSM"}, false, false},
		{"no answer", modem.ServingCell{}, false, false},
	} {
		if weak, known := (&reception{cell: c.cell}).weak(); weak != c.weak || known != c.known {
			t.Errorf("%s: weak %v, known %v", c.name, weak, known)
		}
	}
}

// The blame does not go to and fro with the reception.
func TestBlameStays(t *testing.T) {
	const strong, weak, silent, none = "strong", "weak", "", "none"
	cells := map[string]modem.ServingCell{strong: {Valid: true, RSRP: -90, RSRQ: -10, SINR: 6}, weak: {Valid: true, RSRP: -90, RSRQ: -10, SINR: 0}, none: {State: "SEARCH"}}
	for _, c := range []struct {
		name  string
		reads []string // while the voice is bad
		gone  []string // and then while there is none
		want  Side
	}{
		{"one weak moment", []string{strong, weak, strong, weak}, nil, SidePeer},
		{"weak twice", []string{strong, weak, weak, strong}, nil, SideHome},
		{"weak from the start", []string{weak, strong, strong}, nil, SideHome},
		{"no answer later", []string{strong, silent}, nil, SidePeer},
		{"never an answer", []string{silent}, []string{silent}, ""},
		{"gone, with a weak moment later", nil, []string{strong, weak, weak, weak}, SidePeer},
		{"weak when it goes", []string{strong}, []string{weak, strong}, SideHome},
		{"no service after a while", nil, []string{strong, none}, SideHome},
		{"an answer after a while", nil, []string{silent, strong}, SidePeer},
	} {
		var r reception
		var was CallQuality
		for i, name := range append(c.reads, c.gone...) {
			r.cell = cells[name]
			if weak, _ := r.weak(); weak {
				r.row++
			} else {
				r.row = 0
			}
			gone := i >= len(c.reads)
			was = CallQuality{Line: quality.Poor, Side: r.side(was, gone), Gone: gone}
		}
		if was.Side != c.want {
			t.Errorf("%s: %q, want %q", c.name, was.Side, c.want)
		}
	}
}

// qualityCall is a call that is up on a host line, whose far end is silent.
func qualityCall(t *testing.T, cell string) (*Service, *fakeLine, *healthModem, *AudioStream) {
	t.Helper()
	line := newFakeLine()
	ours, theirs := net.Pipe()
	t.Cleanup(func() { theirs.Close() })
	line.audio = ours
	svc, fake, _, _ := hostService(t, line)
	fake.set(func(f *healthModem) { f.cell = cell })
	go io.Copy(io.Discard, theirs)
	go func() {
		for {
			if _, err := theirs.Write(make([]byte, pcm.FrameBytes(pcm.Wide))); err != nil {
				return
			}
			time.Sleep(frameTime)
		}
	}()
	if err := svc.Dial(context.Background(), "13900000000"); err != nil {
		t.Fatal(err)
	}
	line.set(func(f *fakeLine) { f.calls[0].State = modem.CallActive })
	waitFor(t, "audio", func() bool { return svc.Snapshot().Audio.Active })
	stream := svc.AttachAudio()
	t.Cleanup(stream.Close)
	return svc, line, fake, stream
}

func TestWhoseSignal(t *testing.T) {
	defer func(d time.Duration) { cellEvery = d }(cellEvery)
	cellEvery = 0
	const good, weak = "-85,-10,-65,20", "-119,-18,-95,-4"
	svc, line, fake, _ := qualityCall(t, good)
	step := func(what string, l quality.Level, gone bool, want CallQuality) {
		t.Helper()
		line.set(func(f *fakeLine) { f.calls[0].Quality, f.calls[0].Gone = l, gone })
		waitFor(t, what, func() bool { c := currentCalls(svc); return len(c) == 1 && c[0].Quality == want })
	}
	step("a good line", quality.Good, false, CallQuality{Line: quality.Good})
	before := fake.count("AT+QENG")
	step("the far end's fault", quality.Poor, false, CallQuality{Line: quality.Poor, Side: SidePeer})
	if fake.count("AT+QENG") == before {
		t.Fatal("the module was not asked")
	}
	fake.set(func(f *healthModem) { f.cell = weak })
	step("the module's", quality.Fair, false, CallQuality{Line: quality.Fair, Side: SideHome})
	fake.set(func(f *healthModem) { f.cell = good })
	step("still the module's", quality.Poor, true, CallQuality{Line: quality.Poor, Side: SideHome, Gone: true})
	step("good again", quality.Good, false, CallQuality{Line: quality.Good})
	fake.set(func(f *healthModem) { f.cell = "" })
	step("nobody knows", quality.Poor, false, CallQuality{Line: quality.Poor})
	fake.set(func(f *healthModem) { f.cell = good })
	step("gone, with a good line until then", quality.Good, true, CallQuality{Line: quality.Good, Side: SidePeer, Gone: true})
}

// Whoever has the phone at their ear hears that the far end is gone, once.
func TestGoneIsHeard(t *testing.T) {
	_, line, _, stream := qualityCall(t, "")
	loud := func(f []byte) bool {
		for _, v := range pcm.Decode(f) {
			if v > 1000 {
				return true
			}
		}
		return false
	}
	for range 10 {
		if loud(<-stream.Frames()) {
			t.Fatal("sound before anything happened")
		}
	}
	line.set(func(f *fakeLine) { f.calls[0].Gone = true })
	n, stop := 0, time.After(3*time.Second)
	for ended := false; !ended; {
		select {
		case f := <-stream.Frames():
			if loud(f) {
				n++
			}
		case <-stop: // the line said so three times by now
			ended = true
		}
	}
	if n != 16 {
		t.Fatalf("%d frames of beeps, want 16", n)
	}
}

func TestGoneTone(t *testing.T) {
	for _, rate := range []int{pcm.Narrow, pcm.Wide, pcm.Full} {
		var all []int16
		for _, f := range goneTone(rate) {
			if len(f) != pcm.FrameBytes(rate) {
				t.Fatalf("a frame of %d bytes at %d", len(f), rate)
			}
			all = append(all, pcm.Decode(f)...)
		}
		most := 0
		for i := 1; i < len(all); i++ { // no clicks: no step larger than the tone's own
			most = max(most, int(all[i])-int(all[i-1]), int(all[i-1])-int(all[i]))
		}
		if limit := 3200 * 6.3 * 800 / float64(rate); float64(most) > limit || all[0] != 0 || all[len(all)-1] != 0 {
			t.Fatalf("at %d: a step of %d, limit %.0f; ends %d and %d", rate, most, limit, all[0], all[len(all)-1])
		}
	}
}

// A phone whose voice gets here in bursts is told; one that is muted is not.
func TestPhoneArrivesInBursts(t *testing.T) {
	svc, _, _, stream := qualityCall(t, "")
	phone := func() quality.Level { return currentCalls(svc)[0].Quality.Phone }
	frame := make([]byte, audioFrame)
	deadline := time.Now().Add(8 * time.Second)
	for phone() != quality.Poor {
		if time.Now().After(deadline) {
			t.Fatalf("it is %v", phone())
		}
		for range 50 {
			stream.Write(frame)
		}
		time.Sleep(time.Second)
	}
	time.Sleep(3 * time.Second) // muted
	if got := phone(); got != quality.Poor {
		t.Fatalf("silence made it %v", got)
	}
}

// stuckPort delivers voice, but takes none.
type stuckPort struct{}

func (stuckPort) Read(b []byte) (int, error) {
	time.Sleep(frameTime)
	return copy(b, make([]byte, audioFrame)), nil
}
func (stuckPort) Write([]byte) (int, error) {
	time.Sleep(5 * frameTime)
	return 0, os.ErrDeadlineExceeded
}
func (stuckPort) Close() error { return nil }

// Frames that a module's stuck voice port does not take say nothing about the
// phone.
func TestStuckModemIsNotThePhone(t *testing.T) {
	b := &audioBridge{
		rate: pcm.Narrow, frame: audioFrame, port: newPacedPort(stuckPort{}, audioFrame),
		done: make(chan struct{}), up: make(chan []byte, 10), phone: quality.Meter{Limits: quality.AMR},
	}
	s := &Service{audio: b, hub: NewHub()}
	a := &AudioStream{svc: s}
	s.speaker = a
	defer b.port.Close()
	defer close(b.done)
	go s.paceUplink(b)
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
	for range 200 {
		a.Write(make([]byte, audioFrame))
		time.Sleep(frameTime)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stats.Dropped < 50 || b.stats.WriteFails < 5 {
		t.Fatalf("%d dropped, %d writes failed", b.stats.Dropped, b.stats.WriteFails)
	}
	if l, w := b.phone.Level(time.Now()), b.phone.Worst(); l != quality.Good || w != 0 {
		t.Fatalf("it is %v, with %v of them missed", l, w)
	}
}
