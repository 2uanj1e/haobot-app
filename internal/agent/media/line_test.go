package media

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"

	"github.com/f0rmatting/haobot/internal/agent/quality"
)

// talker is a far end whose packets a line gets, at times of our choosing.
type talker struct {
	l    line
	now  time.Time
	ssrc uint32
	seq  uint16
	ts   uint32
}

func newTalker(f Format) *talker {
	k := &talker{l: newLine(f), now: time.Unix(1e9, 0), ssrc: 7, seq: 65000, ts: 1<<32 - 9000}
	k.l.quality(true, k.now)
	return k
}

// send has the next packet arrive, unless it is lost, and waits.
func (k *talker) send(quiet, lost bool, wait time.Duration) {
	if !lost {
		before := k.l.heard
		k.l.packet(&rtp.Header{SSRC: k.ssrc, SequenceNumber: k.seq, Timestamp: k.ts}, k.now)
		k.l.voice(k.ts, 16000, quiet, before, k.now)
	}
	k.seq++
	k.ts += uint32(wait.Seconds() * 16000)
	k.now = k.now.Add(wait)
}

// speak sends n frames of speech; every lose'th is lost.
func (k *talker) speak(n, lose int) {
	for i := range n {
		k.send(false, lose > 0 && i%lose == lose-1, frameTime)
	}
}

func (k *talker) hush(n int, every time.Duration) {
	for range n {
		k.send(true, false, every)
	}
}

func (k *talker) check(what string, level quality.Level, gone bool) {
	if got, want := k.l.quality(true, k.now), (Quality{level, gone}); got != want {
		panic(what + ": " + got.Level.String() + ", want " + want.Level.String() + map[bool]string{got.Gone: "", !got.Gone: "; gone is wrong"}[gone])
	}
}

func (k *talker) wait(d time.Duration) { k.now = k.now.Add(d) }

func TestLineLoss(t *testing.T) {
	k := newTalker(wbFormat)
	k.speak(1000, 0) // over the end of the sequence numbers and of the timestamps
	k.check("whole", quality.Good, false)
	if k.l.missing != 0 || k.l.due != 1000 || k.l.jitter > 1 {
		t.Fatalf("missing %d of %d, jitter %v", k.l.missing, k.l.due, k.l.jitter)
	}
	k.speak(400, 8)
	k.check("one in eight lost", quality.Poor, false)
	k.speak(1000, 0)
	k.check("whole again", quality.Good, false)

	// Silence is not loss, however little comes.
	k.hush(200, 160*time.Millisecond)
	k.check("silence", quality.Good, false)

	// Somebody else, who counts from elsewhere, is not either.
	missing := k.l.missing
	k.ssrc, k.seq, k.ts = 8, 100, 5
	k.speak(300, 0)
	k.seq = 40000
	k.speak(300, 0)
	k.check("another source", quality.Good, false)
	if k.l.missing != missing {
		t.Fatalf("%d more lost", k.l.missing-missing)
	}
}

func TestLineOutOfOrder(t *testing.T) {
	k := newTalker(wbFormat)
	k.speak(10, 0)
	at := func(seq uint16) { k.l.packet(&rtp.Header{SSRC: k.ssrc, SequenceNumber: seq}, k.now) }
	at(k.seq + 1)
	if k.l.missing != 1 {
		t.Fatal(k.l.missing)
	}
	at(k.seq)
	if k.l.missing != 0 || k.l.due != 12 {
		t.Fatalf("%d of %d missing", k.l.missing, k.l.due)
	}
	// One that comes twice, the second time too late to be played, as take has it.
	at(k.seq)
	k.l.late(1, k.now)
	if k.l.missing != 0 {
		t.Fatal(k.l.missing)
	}
}

func TestLineGone(t *testing.T) {
	const sec = time.Second
	k := newTalker(wbFormat)
	k.wait(9 * sec)
	k.check("9 s after the answer", quality.Unknown, false)
	k.wait(2 * sec)
	k.check("11 s after the answer", quality.Unknown, true)
	k.speak(200, 0)
	k.check("it speaks", quality.Good, false)

	k = newTalker(wbFormat)
	k.speak(200, 0)
	k.wait(5 * sec)
	k.check("5 s after speech", quality.Good, false)
	k.wait(2 * sec)
	k.check("7 s after speech", quality.Good, true)
	k.speak(1, 0)
	k.check("back", quality.Good, false)
	k.wait(9 * sec)
	k.check("it has done that before", quality.Good, false)
	k.wait(4 * sec)
	k.check("but not for so long", quality.Good, true)

	// Silence described once, after which some gateways send nothing.
	k = newTalker(wbFormat)
	k.speak(200, 0)
	k.hush(1, 160*time.Millisecond)
	k.wait(14 * sec)
	k.check("14 s of silence", quality.Good, false)
	k.wait(2 * sec)
	k.check("16 s of silence", quality.Good, true)

	// One who describes it all the time, as every phone does, is gone sooner.
	for name, every := range map[string]time.Duration{"AMR": 160 * time.Millisecond, "EVS": 2 * sec} {
		k = newTalker(wbFormat)
		k.speak(200, 0)
		k.hush(10, every)
		k.wait(5*sec - every)
		k.check(name+": 5 s after silence", k.l.in.Level(k.now), false)
		k.wait(2 * sec)
		k.check(name+": 7 s after silence", k.l.in.Level(k.now), true)
	}

	// Its reports still come.
	k = newTalker(wbFormat)
	k.speak(200, 0)
	k.wait(5 * sec)
	k.l.told = k.now
	k.wait(5 * sec)
	k.check("10 s, with a report", quality.Good, false)
	k.wait(6 * sec)
	k.check("16 s, with a report", quality.Good, true)

	// One that comes too late for that does not take the alarm back, but the
	// voice does; from then on it has more time.
	k = newTalker(wbFormat)
	k.speak(200, 0)
	k.wait(7 * sec)
	k.check("7 s", quality.Good, true)
	k.l.told = k.now
	k.wait(1 * sec)
	k.check("8 s, with a report", quality.Good, true)
	k.speak(1, 0)
	k.check("its voice", quality.Good, false)
	k.wait(9 * sec)
	k.check("9 s more", quality.Good, false)

	// One whose voice got lost for a while was not silent, and gets no more time.
	k = newTalker(wbFormat)
	k.speak(200, 0)
	k.seq += 350
	k.wait(7 * sec)
	k.check("7 s of loss", quality.Good, true)
	k.speak(50, 0)
	k.wait(7 * sec)
	k.check("7 s again", quality.Poor, true)

	// One who describes every silence twice at its beginning is not taken for
	// one who does so all the time.
	k = newTalker(wbFormat)
	for i := range 5 {
		k.speak(200, 0)
		k.hush(2, 60*time.Millisecond)
		k.wait(14 * sec)
		k.check(fmt.Sprintf("pause %d", i), k.l.in.Level(k.now), false)
	}
	// Nor when its first pauses are too short to tell.
	k = newTalker(wbFormat)
	for range 4 {
		k.speak(100, 0)
		k.hush(2, 60*time.Millisecond)
		k.wait(1 * sec)
	}
	k.speak(100, 0)
	k.hush(2, 60*time.Millisecond)
	k.wait(14 * sec)
	k.check("a long pause after short ones", k.l.in.Level(k.now), false)

	// That we put it on hold does not mean that it leaves off.
	k = newTalker(wbFormat)
	k.speak(100, 0)
	k.hush(5, 160*time.Millisecond)
	k.l.quality(false, k.now)
	k.now = k.now.Add(30 * sec)
	k.l.quality(true, k.now)
	k.now = k.now.Add(20 * time.Millisecond)
	k.speak(100, 0)
	k.hush(5, 160*time.Millisecond)
	k.wait(7 * sec)
	k.check("dead after a hold", k.l.in.Level(k.now), true)

	// Nothing came at all.
	k = newTalker(wbFormat)
	k.wait(12 * sec)
	k.l.waited(k.now)
	if k.l.longest < 11*sec {
		t.Errorf("only %v without a packet", k.l.longest)
	}

	// Nobody is missed on hold, and there is time again after it.
	if q := k.l.quality(false, k.now); q != (Quality{}) {
		t.Fatalf("on hold: %+v", q)
	}
	k.wait(60 * sec)
	k.check("back from hold", quality.Unknown, false)
	k.wait(9 * sec)
	k.check("9 s after it", quality.Unknown, false)
}

// Voice that was held up and then comes all at once is mostly too late.
func TestLineBursts(t *testing.T) {
	s := &Stream{line: newLine(wbFormat), jit: newJitter(jitterTarget, jitterMax)}
	seq, played := uint16(0), 0
	for range 5 {
		for tick := range 100 { // the first half second of every two all at its end
			n := 1
			if tick < 24 {
				n = 0
			} else if tick == 24 {
				n = 25
			}
			for range n {
				s.jit.push(seq, [][]byte{{1}})
				seq++
			}
			if _, ok := s.jit.pop(); ok {
				played++
			}
		}
	}
	if lost := s.jit.spilled; lost < 50 || played+lost < 480 {
		t.Fatalf("%d played, %d dropped of 500", played, lost)
	}
}

// A round trip as in RFC 3550 6.4.1, figure 2.
func TestLineRoundTrip(t *testing.T) {
	l := newLine(wbFormat)
	now := time.Unix(0xb710-2208988800+(1<<16)*40000, 5e8)
	if got := ntpMiddle(now); got != 0xb7108000 {
		t.Fatalf("%x", got)
	}
	l.report(rtcp.ReceptionReport{LastSenderReport: 0xb7052000, Delay: 0x00054000}, now)
	if l.rtt != 6125*time.Millisecond {
		t.Fatal(l.rtt)
	}
	l.report(rtcp.ReceptionReport{LastSenderReport: 0xb7118000}, now) // from the future
	if l.rtt != 6125*time.Millisecond {
		t.Fatal(l.rtt)
	}
}

// What the far end says it did not get counts like what we did not.
func TestLineTheirReports(t *testing.T) {
	k := newTalker(wbFormat)
	high, lost := uint32(65500), uint32(0xfffffe) // two came twice: -2
	for i := range 6 {
		k.speak(250, 0)
		k.l.report(rtcp.ReceptionReport{LastSequenceNumber: high, TotalLost: lost & 0xffffff}, k.now)
		if i == 2 {
			k.check("they get all", quality.Good, false)
		}
		high += 250
		if i >= 2 {
			lost += 30
		}
	}
	k.wait(2 * time.Second)
	k.check("they do not get 12%", quality.Poor, false)
	if k.l.outDue != 1250 || k.l.outBad != 90 {
		t.Fatalf("%d of %d", k.l.outBad, k.l.outDue)
	}
}

func TestTakeReports(t *testing.T) {
	remote := netip.MustParseAddrPort("[2001:db8::1]:4000")
	s := &Stream{line: newLine(wbFormat), remote: remote, ssrc: 5}
	about := []rtcp.ReceptionReport{{SSRC: 9, TotalLost: 50}, {SSRC: 5, LastSequenceNumber: 300}}
	b, err := rtcp.Marshal([]rtcp.Packet{&rtcp.SenderReport{SSRC: 1, NTPTime: 0x1122334455667788, Reports: about}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.takeReports(b, &net.UDPAddr{IP: net.ParseIP("2001:db8::2"), Port: 4001}, now)
	if !s.line.told.IsZero() {
		t.Fatal("took a stranger's report")
	}
	// The rest of the datagram is no RTCP; another port of theirs is fine.
	junk, _ := hex.DecodeString("81caffff00")
	s.takeReports(append(b, junk...), &net.UDPAddr{IP: net.ParseIP("2001:db8::1"), Port: 999}, now)
	if l := s.line; l.told != now || l.sr != 0x33445566 || l.ourHigh != 300 || l.ourBad != 0 || l.reports != 1 {
		t.Fatalf("%+v", l)
	}
	for n := range len(b) { // cut short anywhere it does no harm
		s.takeReports(b[:n], &net.UDPAddr{IP: net.ParseIP("2001:db8::1"), Port: 999}, now)
	}
}

func TestOurReport(t *testing.T) {
	now := time.Now()
	s := &Stream{line: newLine(wbFormat), format: wbFormat, ssrc: 5}
	if s.ourReport(now, time.Minute) != nil {
		t.Fatal("reported to nowhere")
	}
	s.reportTo = netip.MustParseAddrPort("[2001:db8::1]:4001")
	read := func() rtcp.CompoundPacket {
		t.Helper()
		pkts, err := rtcp.Unmarshal(s.ourReport(now, time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		c := rtcp.CompoundPacket(pkts)
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
		if name, err := c.CNAME(); err != nil || len(name) != 16 {
			t.Fatalf("CNAME %q, %v", name, err)
		}
		return c
	}
	if r, ok := read()[0].(*rtcp.ReceiverReport); !ok || len(r.Reports) != 0 {
		t.Fatalf("before anything came or went: %v", r)
	}
	for i := range 100 {
		if i%4 != 3 {
			s.line.packet(&rtp.Header{SSRC: 77, SequenceNumber: uint16(65500 + i)}, now)
		}
	}
	s.line.sent(1000, 30, now.Add(-time.Second))
	s.line.sr, s.line.srAt = 99, now.Add(-2*time.Second)
	r, ok := read()[0].(*rtcp.SenderReport)
	if !ok || r.PacketCount != 1 || r.OctetCount != 30 || r.RTPTime != 17000 || len(r.Reports) != 1 {
		t.Fatalf("%v", r)
	}
	// The last packet was lost, of which nobody knows yet.
	want := rtcp.ReceptionReport{SSRC: 77, FractionLost: uint8(24 * 256 / 99), TotalLost: 24, LastSequenceNumber: 65598, LastSenderReport: 99, Delay: 2 << 16}
	if r.Reports[0] != want {
		t.Fatalf("%+v\nwant %+v", r.Reports[0], want)
	}
	if r := read()[0].(*rtcp.SenderReport); r.Reports[0].FractionLost != 0 || r.Reports[0].TotalLost != 24 {
		t.Fatalf("nothing more was lost: %+v", r.Reports[0])
	}
}

// lossy loses every eighth packet it is to send.
type lossy struct {
	net.PacketConn
	n int
}

func (l *lossy) WriteTo(b []byte, to net.Addr) (int, error) {
	if l.n++; l.n%8 == 0 {
		return len(b), nil
	}
	return l.PacketConn.WriteTo(b, to)
}

// Two streams tell each other what they got, and each knows of a loss on
// either way.
func TestStreamsReport(t *testing.T) {
	defer func(d time.Duration) { reportEvery = d }(reportEvery)
	reportEvery = 300 * time.Millisecond
	listen := func(port uint16) (net.PacketConn, error) {
		return net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
	}
	open := func(bad bool) (net.PacketConn, netip.AddrPort) {
		c, port, err := ListenPair(listen, 42000, 2000)
		if err != nil {
			t.Fatal(err)
		}
		if p := c.(*ports); bad {
			p.PacketConn = &lossy{PacketConn: p.PacketConn}
		}
		return c, netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port))
	}
	ca, aa := open(true)
	cb, ab := open(false)
	next := func(a netip.AddrPort) netip.AddrPort { return netip.AddrPortFrom(a.Addr(), a.Port()+1) }
	a, err := NewStream(ca, ab, wbFormat, Rate)
	if err == ErrNoCodec {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewStream(cb, aa, wbFormat, Rate)
	if err != nil {
		t.Fatal(err)
	}
	a.SetReports(next(ab))
	b.SetReports(next(aa))
	a.Quality(true)
	b.Quality(true)
	stop := time.After(15 * time.Second)
	for qa, qb := a.Quality(true), b.Quality(true); qa.Level != quality.Poor || qb.Level != quality.Poor; qa, qb = a.Quality(true), b.Quality(true) {
		select {
		case <-stop:
			t.Fatalf("a %v, b %v", qa, qb)
		case <-time.After(frameTime):
			a.Write(make([]byte, FrameBytes))
			b.Write(make([]byte, FrameBytes))
		}
	}
	a.Close()
	b.Close()
	if got := a.LineReport(); !regexp.MustCompile(`^收到的语音丢 0/\d+ 包.*对方的收包报告 [1-9]\d* 份，发出的语音丢 [1-9]\d*/\d+ 包`).MatchString(got) {
		t.Error(got)
	}
	if got := b.LineReport(); !regexp.MustCompile(`^收到的语音丢 [1-9]\d*/\d+ 包.*对方的收包报告 [1-9]\d* 份，发出的语音丢 0/\d+ 包`).MatchString(got) {
		t.Error(got)
	}
}

func TestListenPair(t *testing.T) {
	taken := map[uint16]bool{}
	for p := uint16(100); p < 120; p++ {
		taken[p] = p != 108 && p != 109 && p%4 != 0 // elsewhere only the first of two is free
	}
	open := 0
	listen := func(port uint16) (net.PacketConn, error) {
		if taken[port] {
			return nil, net.ErrClosed
		}
		open++
		return &counted{open: &open}, nil
	}
	c, port, err := ListenPair(listen, 104, 3) // so few that its 50 picks do not all miss 108
	if err != nil || port != 108 || open != 2 {
		t.Fatalf("port %d, %d open, %v", port, open, err)
	}
	if c.Close(); open != 0 {
		t.Fatalf("%d left open", open)
	}
	taken[109] = true
	if _, _, err := ListenPair(listen, 104, 3); err == nil || open != 0 {
		t.Fatalf("%v, %d open", err, open)
	}
}

type counted struct {
	net.PacketConn
	open *int
}

func (c *counted) Close() error { *c.open--; return nil }

func TestRemoteRTCP(t *testing.T) {
	for _, c := range []struct{ session, media, want string }{
		{"", "", "[2001:db8::1]:4001"},
		{"", "a=rtcp:5007", "[2001:db8::1]:5007"},
		{"", "a=rtcp:5007 IN IP6 2001:db8::9", "[2001:db8::9]:5007"},
		{"", "a=rtcp:70000", "[2001:db8::1]:4001"},
		{"", "a=rtcp:5007 IN IP6 host.example", "[2001:db8::1]:4001"},
		{"", "b=RS:0\nb=RR:2500", "[2001:db8::1]:4001"},
		{"", "b=RS:0", "[2001:db8::1]:4001"},
		{"", "b=RS:0\nb=RR:0", "invalid AddrPort"},
		{"b=RS:0\nb=RR:0", "", "invalid AddrPort"},
		{"b=RS:0\nb=RR:0", "b=RS:600\nb=RR:2000", "[2001:db8::1]:4001"},
	} {
		lines := []string{"v=0", "o=- 1 1 IN IP6 2001:db8::1", "s=-", "c=IN IP6 2001:db8::1", c.session, "t=0 0", "m=audio 4000 RTP/AVP 104"}
		b, a := c.media, "a=rtpmap:104 AMR-WB/16000"
		if strings.HasPrefix(b, "a=") {
			b, a = "", a+"\n"+b
		}
		lines = append(lines, b, a, "")
		text := strings.Join(strings.FieldsFunc(strings.Join(lines, "\n"), func(r rune) bool { return r == '\n' }), "\r\n") + "\r\n"
		s, err := ParseSDP([]byte(text), false)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if got := s.RemoteRTCP().String(); got != c.want {
			t.Errorf("%q %q: %s, want %s", c.session, c.media, got, c.want)
		}
	}
}
