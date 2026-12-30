package media

import (
	"io"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"

	"github.com/f0rmatting/haobot/internal/agent/pcm"
)

func udp(t *testing.T) (net.PacketConn, netip.AddrPort) {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return c, c.LocalAddr().(*net.UDPAddr).AddrPort()
}

var wbFormat = Format{Wideband: true, PT: 104, DTMFPT: 105}
var nbFormat = Format{Wideband: false, PT: 102, DTMFPT: 100}

// pair connects two streams to each other.
func pair(t *testing.T, f Format) (a, b *Stream) { return pairAt(t, f, Rate) }

func pairAt(t *testing.T, f Format, rate int) (a, b *Stream) {
	t.Helper()
	ca, aa := udp(t)
	cb, ab := udp(t)
	var err error
	if a, err = NewStream(ca, ab, f, rate); err != nil {
		if err == ErrNoCodec || err == ErrNoEVS {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	if b, err = NewStream(cb, aa, f, rate); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

func readFrames(t *testing.T, s *Stream, n int) []int16 {
	t.Helper()
	var out []int16
	buf := make([]byte, 4096)
	for i := 0; i < n; i++ {
		k, err := s.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if k != FrameBytes {
			t.Fatalf("read %d bytes", k)
		}
		out = append(out, pcm.Decode(buf[:k])...)
	}
	return out
}

// twoTones is what a wideband call carries whole and a narrowband one only
// the lower half of.
func twoTones(seconds float64) []byte {
	n := int(seconds * Rate)
	low, high := tone(440, Rate, n, 8000), tone(6000, Rate, n, 6000)
	for i := range low {
		low[i] += high[i]
	}
	return pcm.Encode(low)
}

// say writes voice at the pace of a call.
func say(s *Stream, voice []byte) {
	tick := time.NewTicker(frameTime)
	defer tick.Stop()
	for i := 0; i < len(voice); i += FrameBytes {
		<-tick.C
		s.Write(voice[i : i+FrameBytes])
	}
}

// checkTones checks what is heard of twoTones.
func checkTones(t *testing.T, name string, heard []int16, wideband bool) {
	t.Helper()
	if f := dominant(heard, Rate, 300, 600); f < 430 || f > 450 {
		t.Errorf("%s: heard %.0f Hz", name, f)
	}
	low, high := db(power(heard, 440, Rate), 1)/2, db(power(heard, 6000, Rate), 1)/2
	if r := rms(heard); r < 1000 {
		t.Errorf("%s: too quiet (%.0f)", name, r)
	}
	t.Logf("%s: 6 kHz is %.0f dB below 440 Hz", name, low-high)
	// At 12.65 kbit/s AMR-WB keeps a high tone beside a loud low one some 22 dB
	// down.
	if wideband && high < low-30 || !wideband && high > low-50 {
		t.Errorf("%s: 6 kHz is at %.0f dB, 440 Hz at %.0f dB", name, high, low)
	}
}

func TestStreamTone(t *testing.T) {
	for _, format := range []Format{wbFormat, nbFormat} {
		a, b := pair(t, format)
		go say(a, twoTones(1))
		got := readFrames(t, b, 50)
		checkTones(t, map[bool]string{true: "AMR-WB", false: "AMR"}[format.Wideband], got[Rate/5:], format.Wideband)
	}
}

// A stream of 48 kHz has as much of the sound as each codec carries, and stays
// at 48 kHz when the call changes codec.
func TestStreamAtFullRate(t *testing.T) {
	const rate, size = pcm.Full, pcm.Full / 50
	voice := hiss(3*rate/2, 6000)
	start := evsFormat
	if _, err := NewEVS(evsStart, rate); err == ErrNoEVS {
		start = wbFormat
	}
	a, b := pairAt(t, start, rate)
	buf := make([]byte, 4096)
	for _, c := range []struct {
		name        string
		f           Format
		wide, super bool // gets through
	}{{"EVS", evsFormat, true, true}, {"AMR-WB", wbFormat, true, false}, {"AMR", nbFormat, false, false}, {"EVS again", evsFormat, true, true}} {
		if c.f == evsFormat && start != evsFormat {
			continue
		}
		for s, to := range map[*Stream]*Stream{a: b, b: a} {
			if err := s.SetRemote(to.conn.LocalAddr().(*net.UDPAddr).AddrPort(), c.f); err != nil {
				t.Fatal(err)
			}
		}
		go func() {
			tick := time.NewTicker(frameTime)
			defer tick.Stop()
			for i := 0; i < len(voice); i += size {
				<-tick.C
				a.Write(pcm.Encode(voice[i : i+size]))
			}
		}()
		var heard []int16
		for range 70 {
			n, err := b.Read(buf)
			if err != nil || n != 2*size {
				t.Fatalf("%s: read %d bytes, %v", c.name, n, err)
			}
			heard = append(heard, pcm.Decode(buf[:n])...)
		}
		wide, super := bands(heard[30*size:], rate)
		t.Logf("%s: above 4 kHz %.0f dB, above 8 kHz %.0f dB", c.name, wide, super)
		if c.wide != (wide > -15) || c.super != (super > -15) || !c.wide && wide > -35 || !c.super && super > -35 {
			t.Errorf("%s: above 4 kHz %.0f dB, above 8 kHz %.0f dB", c.name, wide, super)
		}
		time.Sleep(200 * time.Millisecond) // for the rest of the voice
	}
}

// A call whose ringback was narrowband goes on wideband once answered, with
// nothing for the reader to notice but the sound.
func TestStreamTurnsWideband(t *testing.T) {
	a, b := pair(t, nbFormat)
	voice := twoTones(3)
	go say(a, voice)
	narrow := readFrames(t, b, 50)
	checkTones(t, "before", narrow[Rate/5:], false)
	for s, to := range map[*Stream]*Stream{a: b, b: a} {
		if err := s.SetRemote(to.conn.LocalAddr().(*net.UDPAddr).AddrPort(), wbFormat); err != nil {
			t.Fatal(err)
		}
	}
	readFrames(t, b, 20)
	checkTones(t, "after", readFrames(t, b, 40), true)
}

func TestStreamKeepsPaceWithoutRTP(t *testing.T) {
	_, b := pair(t, wbFormat)
	// A busy machine may hold up one of the tries, a wrong pace all of them.
	var took time.Duration
	for range 5 {
		start := time.Now()
		got := readFrames(t, b, 55)
		took = time.Since(start)
		for _, v := range got {
			if v != 0 {
				t.Fatal("silence expected")
			}
		}
		if took <= 1400*time.Millisecond { // of 20 ms each
			return
		}
	}
	t.Fatalf("55 frames took %v", took)
}

func TestStreamCloseStopsGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()
	c, _ := udp(t)
	other, addr := udp(t)
	defer other.Close()
	s, err := NewStream(c, addr, nbFormat, Rate)
	if err == ErrNoCodec {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	s.Write(make([]byte, FrameBytes))
	s.SendDTMF('1')
	time.Sleep(50 * time.Millisecond)
	s.Close()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("%d goroutines left, %d before", n, before)
	}
	buf := make([]byte, FrameBytes)
	for {
		if _, err := s.Read(buf); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestStreamDTMF(t *testing.T) {
	a, b := pair(t, wbFormat)
	go func() {
		a.SendDTMF('5')
		a.SendDTMF('#')
	}()
	for _, want := range []byte{'5', '#'} {
		select {
		case got := <-b.DTMF():
			if got != want {
				t.Fatalf("heard %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no %q", want)
		}
	}
	select {
	case extra := <-b.DTMF():
		t.Fatalf("extra key %q", extra)
	case <-time.After(300 * time.Millisecond):
	}
	// An empty or short event packet is ignored.
	ca := a.conn
	for _, body := range [][]byte{nil, {1}} {
		pkt, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 105, SequenceNumber: 9, Timestamp: 9, SSRC: 9}, Payload: body}).Marshal()
		ca.WriteTo(pkt, b.conn.LocalAddr())
	}
	select {
	case extra := <-b.DTMF():
		t.Fatalf("key %q from a short packet", extra)
	case <-time.After(100 * time.Millisecond):
	}
	if err := a.SendDTMF('x'); err == nil {
		t.Fatal("bad key accepted")
	}
}

type fakeCodec struct {
	mu   sync.Mutex
	mode int
	wb   bool
}

func (f *fakeCodec) Encode(pcm []int16) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bits := FrameBits(f.wb, f.mode)
	return append([]byte{byte(f.mode<<3 | 4)}, make([]byte, (bits+7)/8)...), nil
}
func (f *fakeCodec) Decode([]byte) ([]int16, error) { return make([]int16, Samples(f.wb)), nil }
func (f *fakeCodec) SetMode(m int)                  { f.mu.Lock(); f.mode = m; f.mu.Unlock() }
func (f *fakeCodec) Rate() int                      { return 16000 }
func (f *fakeCodec) Close()                         {}

func TestStreamFollowsCMR(t *testing.T) {
	var codecs []*fakeCodec
	var mu sync.Mutex
	newCodec = func(wb bool, mode int) (Codec, error) {
		mu.Lock()
		defer mu.Unlock()
		c := &fakeCodec{mode: mode, wb: wb}
		codecs = append(codecs, c)
		return c, nil
	}
	defer func() { newCodec = NewAMR }()
	c, _ := udp(t)
	peer, peerAddr := udp(t)
	defer peer.Close()
	s, _ := NewStream(c, peerAddr, wbFormat, Rate)
	defer s.Close()

	frame := append([]byte{2<<3 | 4}, make([]byte, (FrameBits(true, 2)+7)/8)...)
	payload, _ := Pack([][]byte{frame}, true, false, 0)
	pkt, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 104, SequenceNumber: 1, Timestamp: 1, SSRC: 9}, Payload: payload}).Marshal()
	peer.WriteTo(pkt, c.LocalAddr())
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		codecs[0].mu.Lock()
		m := codecs[0].mode
		codecs[0].mu.Unlock()
		if m == 0 {
			// The next packet we send uses the requested mode.
			s.Write(make([]byte, FrameBytes))
			buf := make([]byte, 2048)
			peer.SetReadDeadline(time.Now().Add(time.Second))
			n, _, err := peer.ReadFrom(buf)
			if err != nil {
				t.Fatal(err)
			}
			var got rtp.Packet
			if err := got.Unmarshal(buf[:n]); err != nil {
				t.Fatal(err)
			}
			_, frames, _ := Unpack(got.Payload, true, false)
			if ft := frames[0][0] >> 3; ft != 0 {
				t.Fatalf("sent FT %d", ft)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("CMR not followed")
}

// Within a mode-set the encoder starts in the best mode allowed, follows
// the far end's requests only inside it, and moves when an update narrows it.
func TestStreamKeepsToModeSet(t *testing.T) {
	codec := &fakeCodec{wb: true}
	newCodec = func(_ bool, mode int) (Codec, error) { codec.SetMode(mode); return codec, nil }
	defer func() { newCodec = NewAMR }()
	mode := func() int { codec.mu.Lock(); defer codec.mu.Unlock(); return codec.mode }
	c, _ := udp(t)
	peer, peerAddr := udp(t)
	defer peer.Close()
	f := wbFormat
	f.ModeSet = "0,1,4"
	s, err := NewStream(c, peerAddr, f, Rate)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if mode() != 1 {
		t.Fatalf("starts in mode %d", mode())
	}
	frame := append([]byte{2<<3 | 4}, make([]byte, (FrameBits(true, 2)+7)/8)...)
	seq := uint16(0)
	ask := func(cmr int) {
		seq++
		payload, _ := Pack([][]byte{frame}, true, false, cmr)
		pkt, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 104, SequenceNumber: seq, Timestamp: uint32(seq) * 320, SSRC: 9}, Payload: payload}).Marshal()
		peer.WriteTo(pkt, c.LocalAddr())
	}
	ask(8) // not allowed
	ask(4)
	for deadline := time.Now().Add(time.Second); mode() != 4; time.Sleep(5 * time.Millisecond) {
		if mode() == 8 || time.Now().After(deadline) {
			t.Fatalf("mode %d", mode())
		}
	}
	ask(8)
	time.Sleep(50 * time.Millisecond)
	if mode() != 4 {
		t.Fatalf("mode %d outside the set", mode())
	}
	f.ModeSet = "0"
	if err := s.SetRemote(peerAddr, f); err != nil || mode() != 0 {
		t.Fatalf("mode %d after the update, %v", mode(), err)
	}
}

// The bandwidth of each mode is as TS 26.114 tables 6.7 and 6.8 have it.
func TestFormatRate(t *testing.T) {
	for _, c := range []struct {
		f      Format
		mode   int
		v6, v4 int
	}{
		{wbFormat, 0, 32, 24}, {wbFormat, 2, 38, 30}, {wbFormat, 7, 48, 40}, {wbFormat, 8, 49, 41},
		{Format{Wideband: true, OctetAligned: true}, 2, 38, 30}, {Format{Wideband: true, OctetAligned: true}, 8, 49, 41},
		{nbFormat, 7, 37, 29},
	} {
		if v6, v4 := c.f.rate(c.mode, false), c.f.rate(c.mode, true); v6 != c.v6 || v4 != c.v4 {
			t.Errorf("wideband %v octet-aligned %v mode %d: %d and %d, want %d and %d", c.f.Wideband, c.f.OctetAligned, c.mode, v6, v4, c.v6, c.v4)
		}
	}
}

// The encoder starts at 12.65 kbit/s and goes up one mode every 30 frames,
// as far as the far end's modes, bandwidth and requests let it.
func TestStreamClimbs(t *testing.T) {
	defer func() { newCodec = NewAMR }()
	any := func(from int) []int { // 30 frames in each mode, the best one last
		var out []int
		for m := from; m <= 8; m++ {
			out = append(out, m)
		}
		return out
	}
	for _, c := range []struct {
		name  string
		f     func(*Format)
		cmrs  map[int]int // before the nth block of 30 frames
		modes []int       // of each block
	}{
		{"free", nil, nil, append(any(2), 8, 8)},
		{"steady", func(f *Format) { f.Steady = true }, nil, []int{2, 2, 2}},
		{"steady, asked for better", func(f *Format) { f.Steady = true }, map[int]int{1: 8, 2: FTNoData}, []int{2, 2, 2, 2}},
		{"steady, asked for less for a while", func(f *Format) { f.Steady = true }, map[int]int{1: 0, 2: FTNoData}, []int{2, 0, 1, 2, 2}},
		{"modes", func(f *Format) { f.ModeSet = "0,1,2,5,8" }, nil, []int{2, 5, 8, 8}},
		{"low modes", func(f *Format) { f.ModeSet = "0,1,2" }, nil, []int{2, 2, 2}},
		{"bandwidth of 23.85", func(f *Format) { f.MaxRate = 41 }, nil, append(any(2), 8)}, // the test runs over IPv4
		{"bandwidth of 15.85", func(f *Format) { f.MaxRate = 33 }, nil, []int{2, 3, 4, 4}},
		{"no bandwidth", func(f *Format) { f.MaxRate = 10 }, nil, []int{2, 2}},
		{"asked for less", nil, map[int]int{2: 1}, []int{2, 3, 1, 1, 1}},
		{"asked for some", nil, map[int]int{1: 4}, []int{2, 4, 4}},
		{"asked for all", nil, map[int]int{1: 8}, []int{2, 8, 8}},
		{"asked for all, without the bandwidth", func(f *Format) { f.MaxRate = 33 }, map[int]int{1: 8}, []int{2, 4, 4}},
		{"free again", nil, map[int]int{1: 1, 3: FTNoData}, []int{2, 1, 1, 2, 3}},
	} {
		t.Run(c.name, func(t *testing.T) {
			codec := &fakeCodec{wb: true}
			newCodec = func(_ bool, mode int) (Codec, error) { codec.SetMode(mode); return codec, nil }
			conn, _ := udp(t)
			peer, peerAddr := udp(t)
			defer peer.Close()
			f := wbFormat
			if c.f != nil {
				c.f(&f)
			}
			s, err := NewStream(conn, peerAddr, f, Rate)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var want [12]int
			for i, m := range c.modes {
				if cmr, ok := c.cmrs[i]; ok {
					s.mu.Lock()
					s.asked(cmr)
					s.mu.Unlock()
				}
				for range climb {
					if _, err := s.Write(make([]byte, FrameBytes)); err != nil {
						t.Fatal(err)
					}
				}
				want[m] += climb
				if got := s.Counts().Said[1]; got != want {
					t.Fatalf("after block %d sent %v by mode, want %v", i, got, want)
				}
			}
		})
	}
}

// An update that leaves less bandwidth takes the encoder down, to what fits;
// one that leaves enough changes nothing.
func TestStreamKeepsToBandwidth(t *testing.T) {
	codec := &fakeCodec{wb: true}
	newCodec = func(_ bool, mode int) (Codec, error) { codec.SetMode(mode); return codec, nil }
	defer func() { newCodec = NewAMR }()
	conn, _ := udp(t)
	peer, peerAddr := udp(t)
	defer peer.Close()
	f := wbFormat
	s, err := NewStream(conn, peerAddr, f, Rate)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.mu.Lock()
	s.asked(8)
	s.mu.Unlock()
	for _, c := range []struct{ maxRate, mode int }{
		{49, 8}, {90, 8}, {33, 4}, {32, 3}, {90, 3}, {10, 2}, {0, 2},
	} {
		f.MaxRate = c.maxRate
		if err := s.SetRemote(peerAddr, f); err != nil {
			t.Fatal(err)
		}
		if codec.mode != c.mode {
			t.Fatalf("mode %d with %d kbit/s, want %d", codec.mode, c.maxRate, c.mode)
		}
	}
	s.mu.Lock()
	s.asked(0)
	s.mu.Unlock()
	f.MaxRate = 88
	if err := s.SetRemote(peerAddr, f); err != nil {
		t.Fatal(err)
	}
	for range 2 * climb {
		if _, err := s.Write(make([]byte, FrameBytes)); err != nil {
			t.Fatal(err)
		}
	}
	if codec.mode != 0 {
		t.Fatalf("mode %d: what the far end asked for is forgotten", codec.mode)
	}
}

// On hold no voice goes out; once it is over, the voice starts again as a
// new talk spurt.
func TestStreamMute(t *testing.T) {
	newCodec = func(bool, int) (Codec, error) { return &fakeCodec{wb: true}, nil }
	defer func() { newCodec = NewAMR }()
	c, _ := udp(t)
	peer, peerAddr := udp(t)
	defer peer.Close()
	s, err := NewStream(c, peerAddr, wbFormat, Rate)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	next := func(wait time.Duration) *rtp.Packet {
		buf := make([]byte, 1500)
		peer.SetReadDeadline(time.Now().Add(wait))
		n, _, err := peer.ReadFrom(buf)
		if err != nil {
			return nil
		}
		var p rtp.Packet
		if err := p.Unmarshal(buf[:n]); err != nil {
			t.Fatal(err)
		}
		return &p
	}
	say := func(f Format, frames int) {
		t.Helper()
		if err := s.SetRemote(peerAddr, f); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Write(make([]byte, frames*FrameBytes)); err != nil {
			t.Fatal(err)
		}
	}
	held := wbFormat
	held.Mute = true
	say(wbFormat, 2)
	first, second := next(time.Second), next(time.Second)
	if first == nil || !first.Marker || second == nil || second.Marker {
		t.Fatalf("got %v, %v", first, second)
	}
	say(held, 3)
	if p := next(50 * time.Millisecond); p != nil {
		t.Fatalf("voice on hold: %v", p)
	}
	say(wbFormat, 1)
	p := next(time.Second)
	if p == nil || !p.Marker || p.SequenceNumber != second.SequenceNumber+1 || p.Timestamp != second.Timestamp+4*320 {
		t.Fatalf("got %v after %v", p, second)
	}
}

// The counts tell a call without sound from a good one, and why.
func TestStreamCounts(t *testing.T) {
	newCodec = func(bool, int) (Codec, error) { return &fakeCodec{wb: true}, nil }
	defer func() { newCodec = NewAMR }()
	c, addr := udp(t)
	peer, peerAddr := udp(t)
	defer peer.Close()
	s, err := NewStream(c, peerAddr, wbFormat, Rate)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	frame := append([]byte{2<<3 | 4}, make([]byte, (FrameBits(true, 2)+7)/8)...)
	voice, _ := Pack([][]byte{frame}, true, false, FTNoData)
	send := func(pt uint8, payload []byte) {
		t.Helper()
		pkt, err := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: pt, SSRC: 9}, Payload: payload}).Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := peer.WriteTo(pkt, net.UDPAddrFromAddrPort(addr)); err != nil {
			t.Fatal(err)
		}
	}
	send(104, voice)
	send(104, voice)
	send(105, dtmfPayload(5, false, 10, 320))
	send(96, voice)
	send(104, []byte{0xF0})
	peer.WriteTo([]byte("not RTP"), net.UDPAddrFromAddrPort(addr))
	want := Counts{Voice: 2, Keys: 1, OtherType: 1, Unusable: 2}
	want.Heard[1][2] = 2
	for deadline := time.Now().Add(time.Second); s.Counts() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("got %+v, want %+v", s.Counts(), want)
		}
	}
	s.Write(make([]byte, 3*FrameBytes))
	held := wbFormat
	held.Mute = true
	if err := s.SetRemote(peerAddr, held); err != nil {
		t.Fatal(err)
	}
	s.Write(make([]byte, 2*FrameBytes))
	want.Sent, want.Held, want.Said[1][0] = 3, 2, 3 // the codec here is in mode 0
	if got := s.Counts(); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	// From now on the far end is somewhere else.
	if err := s.SetRemote(netip.MustParseAddrPort("127.0.0.2:4000"), wbFormat); err != nil {
		t.Fatal(err)
	}
	send(104, voice)
	want.OtherAddr = 1
	for deadline := time.Now().Add(time.Second); s.Counts() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("got %+v, want %+v", s.Counts(), want)
		}
	}
	s.Close()
	const text = "收到语音 2 包（其中静音 0）、按键 1 包，丢掉 4 包（地址不符 1，类型不符 1，读不懂 2）；发出语音 3 包，对方不收时没发 2 帧，出错 0 帧；收到的码率 AMR-WB 12.65×2；发出的码率 AMR-WB 6.60×3"
	if got := s.Counts().String(); got != text {
		t.Fatalf("got  %s\nwant %s", got, text)
	}
}

// A frame that Close cuts off is not a fault.
func TestCloseIsNotAFailure(t *testing.T) {
	newCodec = func(bool, int) (Codec, error) { return &fakeCodec{wb: true}, nil }
	defer func() { newCodec = NewAMR }()
	c, _ := udp(t)
	_, peerAddr := udp(t)
	s, err := NewStream(c, peerAddr, wbFormat, Rate)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock() // Write is past its first look at done, and waits here
	wrote := make(chan error, 1)
	go func() { _, err := s.Write(make([]byte, FrameBytes)); wrote <- err }()
	time.Sleep(50 * time.Millisecond)
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	<-s.done
	time.Sleep(50 * time.Millisecond)
	s.mu.Unlock()
	if err := <-wrote; err == nil {
		t.Fatal("wrote on a closed socket")
	}
	<-closed
	if n := s.Counts().Failed; n != 0 {
		t.Fatalf("%d failed", n)
	}
}
