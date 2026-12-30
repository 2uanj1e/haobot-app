package media

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"

	"github.com/f0rmatting/haobot/internal/agent/quality"
)

// handoff: how a call's voice gets through, both ways, and whether the far end
// is still there. What we get is counted by RTP sequence number, what the far
// end gets is in its RTCP reports, if it sends any (RFC 3550; GSMA IR.92 3.2.4
// has phones do so). Its reports may come from a box in the network and not
// from the other phone, so a good one proves little.

// reportEvery is how often we report, on average nearly (RFC 3550 6.2 and
// 6.3.1). Replaced in tests.
var reportEvery = 5 * time.Second

// How long nothing at all may come from the far end before it counts as gone.
const (
	goneFirst  = 10 * time.Second // since the answer
	goneTalk   = 6 * time.Second  // after speech, or from one that describes its silence again and again
	goneQuiet  = 15 * time.Second // after any other silence, which need not be described, or while its reports come
	comfortGap = 2500 * time.Millisecond
)

// ports is a call's RTP socket with that for RTCP, which is on the port after
// it unless the SDP says otherwise (RFC 3550 11, RFC 3605).
type ports struct {
	net.PacketConn
	rtcp net.PacketConn
}

func (p *ports) Close() error {
	p.rtcp.Close()
	return p.PacketConn.Close()
}

// ListenPair opens an even port for RTP from first on, one of n, and the one
// after it for RTCP. NewStream uses both.
func ListenPair(listen func(port uint16) (net.PacketConn, error), first, n int) (net.PacketConn, int, error) {
	err := errors.New("no free RTP port")
	for range 50 {
		port := first + 2*int(random32()%uint32(n))
		conn, e := listen(uint16(port))
		if e != nil {
			err = e
			continue
		}
		reports, e := listen(uint16(port + 1))
		if e != nil {
			conn.Close()
			err = e
			continue
		}
		return &ports{conn, reports}, port, nil
	}
	return nil, 0, err
}

// Quality is how a call's voice gets through.
type Quality struct {
	// Level is that of what we hear, or of what the far end says it hears if
	// that is worse.
	Level quality.Level
	// Gone says that nothing has come from the far end for longer than any
	// silence takes.
	Gone bool
}

// line is what a stream knows about that; the stream's mu guards it.
type line struct {
	in, out quality.Meter

	// The far end's packets, as in RFC 3550 A.1, A.3 and A.8.
	ssrc              uint32
	known             bool
	first, high       uint32 // sequence numbers, with the wraps in the upper half
	got               uint32
	next              bool   // the last packet was the next in order
	dueThen, gotThen  uint32 // at our last report
	transit           float64
	timed             bool
	jitter            float64
	clock             int
	start             time.Time // the time jitter counts from
	due, missing, bad int       // for the log: all packets that should have come, those that did not and those too late
	longest           time.Duration

	// Is it still there?
	talking   bool      // it should be heard now
	since     time.Time // when that began
	heard     time.Time // the last RTP
	told      time.Time // the last RTCP
	quiet     bool      // the last voice only described silence
	described int       // times that came regularly in this silence; below 0 when it leaves off
	gone      bool      // it was silent for longer than we allow, and still is
	patient   bool      // it was, and came back

	// Its reports about us, and ours about it.
	reports         int
	ourHigh, ourBad uint32
	reported        bool
	outDue, outBad  int
	rtt             time.Duration
	sr              uint32 // the middle of its last sender report's time, and when that came
	srAt            time.Time
	packets, octets uint32 // what we sent
	sentAt          time.Time
	sentTS          uint32
	cname           string
}

func newLine(f Format) line {
	l := line{cname: randomName()}
	l.limits(f)
	return l
}

// randomName is a CNAME that tells nobody anything (RFC 7022 4.2).
func randomName() string {
	var b [12]byte
	rand.Read(b[:])
	return base64.StdEncoding.EncodeToString(b[:])
}

func (l *line) limits(f Format) {
	limits := quality.AMR
	if f.EVS.on() && !f.EVS.InIO {
		limits = quality.EVS
	}
	l.in.Limits, l.out.Limits = limits, limits
}

// packet takes in one RTP packet of the far end.
func (l *line) packet(h *rtp.Header, now time.Time) {
	if l.talking && l.heard.After(l.since) && now.Sub(l.heard) > l.allowed() {
		l.gone = true
	}
	ahead := int(int16(h.SequenceNumber - uint16(l.high)))
	l.next = l.known && h.SSRC == l.ssrc && ahead == 1
	// If nothing was lost meanwhile, it was only silent.
	l.gone, l.patient = false, l.patient || l.gone && l.next && l.heard.After(l.since)
	l.waited(now)
	l.heard = now
	if !l.known || h.SSRC != l.ssrc || ahead > 3000 || ahead < -100 { // somebody else, or it counts anew
		if h.SSRC != l.ssrc {
			l.described = 0
		}
		l.ssrc, l.known = h.SSRC, true
		l.first, l.high, l.got = uint32(h.SequenceNumber), uint32(h.SequenceNumber), 1
		l.dueThen, l.gotThen, l.timed, l.jitter = 0, 0, false, 0
		l.count(now, 1, 0)
		return
	}
	l.got++
	if ahead > 0 {
		l.high += uint32(ahead)
		l.count(now, ahead, ahead-1)
	} else {
		l.count(now, 0, -1)
	}
}

func (l *line) count(now time.Time, due, missing int) {
	l.due += due
	l.missing += missing
	l.in.Add(now, due, missing)
}

// waited notes how long nothing came, when something should have.
func (l *line) waited(now time.Time) {
	if l.talking {
		l.longest = max(l.longest, now.Sub(later(l.heard, l.since)))
	}
}

// late are packets that came, but not in time to be played.
func (l *line) late(n int, now time.Time) {
	l.bad += n
	l.count(now, 0, n)
}

// voice takes in what a voice packet of a clock rate says: its time, and
// whether it only describes silence.
func (l *line) voice(ts uint32, clock int, quiet bool, before, now time.Time) {
	switch {
	case l.quiet && l.next && l.talking && before.After(l.since) && now.Sub(before) >= comfortGap:
		l.described = math.MinInt32 // some gateways describe a silence once or twice, and that is it
	case !quiet:
		l.described = min(l.described, 0)
	case l.quiet:
		l.described++
	}
	l.quiet = quiet
	if l.start.IsZero() || clock != l.clock {
		l.start, l.clock, l.timed = now, clock, false
	}
	transit := now.Sub(l.start).Seconds()*float64(clock) - float64(ts)
	if l.timed {
		// The timestamp wraps, and starts anywhere.
		d := math.Abs(math.Remainder(transit-l.transit, 1<<32))
		if d < float64(5*clock) {
			l.jitter += (d - l.jitter) / 16
		}
	}
	l.transit, l.timed = transit, true
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// allowed is how long the far end may be silent, after what came last.
func (l *line) allowed() time.Duration {
	wait := goneTalk
	if l.quiet && l.described < 3 || l.told.Sub(l.heard) > goneTalk/2 {
		wait = goneQuiet
	}
	if l.patient {
		wait *= 2
	}
	return wait
}

func (l *line) quality(talking bool, now time.Time) Quality {
	if talking != l.talking {
		l.talking, l.since, l.gone = talking, now, false
		l.in.Restart(now)
		l.out.Restart(now)
		l.reported = false
	}
	if !talking {
		return Quality{}
	}
	// Only its voice brings it back, and not a report, which may be the
	// network's.
	if l.heard.After(l.since) {
		l.gone = l.gone || now.Sub(l.heard) > l.allowed()
	} else {
		l.gone = l.gone || now.Sub(l.since) > goneFirst
	}
	return Quality{quality.Worse(l.in.Level(now), l.out.Level(now)), l.gone}
}

// report takes in the far end's report about what it got of us, ssrc.
func (l *line) report(r rtcp.ReceptionReport, now time.Time) {
	if r.LastSenderReport != 0 {
		if rtt := time.Duration(int32(ntpMiddle(now)-r.LastSenderReport-r.Delay)) * time.Second / 65536; rtt >= 0 && rtt < 10*time.Second {
			l.rtt = rtt
		}
	}
	lost := uint32(int32(r.TotalLost<<8) >> 8) // 24 bits, and signed
	due, missing := int(int32(r.LastSequenceNumber-l.ourHigh)), int(int32(lost-l.ourBad))
	if l.reported && due > 0 && due < 1<<16 {
		missing = min(max(missing, -due), due)
		l.outDue += due
		l.outBad += missing
		l.out.Add(now, due, missing)
	}
	l.ourHigh, l.ourBad, l.reported = r.LastSequenceNumber, lost, true
}

// block is our report about what we got of the far end (RFC 3550 6.4.1).
func (l *line) block(now time.Time) rtcp.ReceptionReport {
	due := l.high - l.first + 1
	r := rtcp.ReceptionReport{SSRC: l.ssrc, LastSequenceNumber: l.high, Jitter: uint32(l.jitter)}
	lost := int32(due - l.got)
	r.TotalLost = uint32(min(max(lost, -1<<23), 1<<23-1)) & 0xffffff
	if n, missing := int64(due-l.dueThen), int64(due-l.dueThen)-int64(l.got-l.gotThen); n > 0 && missing > 0 {
		r.FractionLost = uint8(min(missing*256/n, 255))
	}
	l.dueThen, l.gotThen = due, l.got
	if !l.srAt.IsZero() {
		r.LastSenderReport, r.Delay = l.sr, uint32(now.Sub(l.srAt).Seconds()*65536)
	}
	return r
}

// sent counts one of our packets.
func (l *line) sent(ts uint32, payload int, now time.Time) {
	l.packets++
	l.octets += uint32(payload)
	l.sentTS, l.sentAt = ts, now
}

func (l *line) String() string {
	share := func(missing, due int) string {
		return fmt.Sprintf("丢 %d/%d 包", max(0, missing), due)
	}
	perMS := float64(cmp.Or(l.clock, 8000)) / 1000
	s := fmt.Sprintf("收到的语音%s（其中来得太迟 %d），最差的 5 秒丢 %.1f%%，抖动 %.0f 毫秒，最长 %.1f 秒没有包；",
		share(l.missing, l.due), l.bad, 100*l.in.Worst(), l.jitter/perMS, l.longest.Seconds())
	if l.reports == 0 {
		return s + "对方没有发收包报告"
	}
	return s + fmt.Sprintf("对方的收包报告 %d 份，发出的语音%s，最差时丢 %.1f%%，往返 %d 毫秒",
		l.reports, share(l.outBad, l.outDue), 100*l.out.Worst(), l.rtt.Milliseconds())
}

// ntp is a time as RTCP has it: seconds since 1900 in the upper 32 bits.
func ntp(t time.Time) uint64 {
	return uint64(t.Unix()+2208988800)<<32 | uint64(t.Nanosecond())<<32/1e9
}

func ntpMiddle(t time.Time) uint32 { return uint32(ntp(t) >> 16) }

// Quality tells how the voice gets through. talking says whether the far end
// should be heard at present: not before the answer, nor on hold. Each time it
// should again, the judgement begins anew.
func (s *Stream) Quality(talking bool) Quality {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.line.quality(talking, time.Now())
}

// LineReport says for the log what became of the call's packets on the way.
func (s *Stream) LineReport() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.line.waited(time.Now())
	return s.line.String()
}

// SetReports says where the far end takes our reports, see SDP.RemoteRTCP. We
// send none until it is told, or when to is not valid.
func (s *Stream) SetReports(to netip.AddrPort) {
	s.mu.Lock()
	s.reportTo = to
	s.mu.Unlock()
}

// receiveReports reads the far end's RTCP.
func (s *Stream) receiveReports(conn net.PacketConn) {
	defer s.wg.Done()
	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		s.mu.Lock()
		s.takeReports(buf[:n], from, time.Now())
		s.mu.Unlock()
	}
}

// takeReports takes in one datagram of RTCP. One bad packet in it does not
// spoil those before it. s.mu is held.
func (s *Stream) takeReports(b []byte, from net.Addr, now time.Time) {
	if ap, ok := from.(*net.UDPAddr); ok {
		if a := ap.AddrPort().Addr().Unmap(); a != s.remote.Addr() && a != s.reportTo.Addr() {
			return
		}
	}
	for len(b) >= 4 {
		var h rtcp.Header
		size := 4 * (int(binary.BigEndian.Uint16(b[2:])) + 1)
		if h.Unmarshal(b) != nil || size > len(b) {
			return
		}
		var about []rtcp.ReceptionReport
		switch h.Type {
		case rtcp.TypeSenderReport:
			var r rtcp.SenderReport
			if r.Unmarshal(b[:size]) != nil {
				return
			}
			s.line.sr, s.line.srAt = uint32(r.NTPTime>>16), now
			s.line.reports++
			about = r.Reports
		case rtcp.TypeReceiverReport:
			var r rtcp.ReceiverReport
			if r.Unmarshal(b[:size]) != nil {
				return
			}
			s.line.reports++
			about = r.Reports
		}
		s.line.told = now
		for _, r := range about {
			if r.SSRC == s.ssrc {
				s.line.report(r, now)
			}
		}
		b = b[size:]
	}
}

// sendReports reports to the far end as long as the stream lasts, on hold too:
// it tells the network that the call is still up.
func (s *Stream) sendReports(conn net.PacketConn, every time.Duration) {
	defer s.wg.Done()
	next := every / 2 // the first one sooner
	for {
		// Between half and one and a half times that, and a little less to make
		// up for what RFC 3550 6.3.1 calls reconsideration.
		wait := time.NewTimer(time.Duration(float64(next) * (0.5 + float64(random32())/(1<<32)) / 1.21828))
		select {
		case <-s.done:
			wait.Stop()
			return
		case <-wait.C:
		}
		next = every
		s.mu.Lock()
		b, to := s.ourReport(time.Now(), 2*every), s.reportTo
		s.mu.Unlock()
		if b != nil {
			conn.WriteTo(b, net.UDPAddrFromAddrPort(to))
		}
	}
}

// ourReport is a sender report if we sent anything of late, and a receiver
// report otherwise, with the CNAME that has to follow (RFC 3550 6.1). s.mu is
// held.
func (s *Stream) ourReport(now time.Time, recent time.Duration) []byte {
	if !s.reportTo.IsValid() {
		return nil
	}
	l := &s.line
	var about []rtcp.ReceptionReport
	if l.known {
		about = append(about, l.block(now))
	}
	var first rtcp.Packet = &rtcp.ReceiverReport{SSRC: s.ssrc, Reports: about}
	if l.packets > 0 && now.Sub(l.sentAt) < recent {
		// The RTP time of this moment, which need not be that of a packet.
		ts := l.sentTS + uint32(now.Sub(l.sentAt).Seconds()*float64(dtmfRate(s.format.Wideband)))
		first = &rtcp.SenderReport{SSRC: s.ssrc, NTPTime: ntp(now), RTPTime: ts, PacketCount: l.packets, OctetCount: l.octets, Reports: about}
	}
	b, err := rtcp.Marshal([]rtcp.Packet{first, &rtcp.SourceDescription{Chunks: []rtcp.SourceDescriptionChunk{{
		Source: s.ssrc, Items: []rtcp.SourceDescriptionItem{{Type: rtcp.SDESCNAME, Text: l.cname}},
	}}}})
	if err != nil {
		return nil
	}
	return b
}
