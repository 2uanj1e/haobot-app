package simims

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/pcm"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

var (
	// ErrNoCall: the number has no call the action fits.
	ErrNoCall = errors.New("没有可执行此操作的通话")
	// ErrNotRegistered: the number's UE is not registered.
	ErrNotRegistered = errors.New("没有登记到模拟核心网")
)

// simCall is a call between a subscriber's UE and the network. Core.mu
// guards the fields that change.
type simCall struct {
	s      *subscriber
	fromUE bool   // the UE called out; else the network called the UE
	state  string // as the UE sees it: "dialing" (its call out rings), "ringing" (a call to it rings), "active"
	dlg    sipnet.Dialog

	ended   chan struct{}
	endOnce sync.Once

	// Media.
	conn    net.PacketConn
	port    int
	local   *media.SDP
	remote  netip.AddrPort
	reports netip.AddrPort // where RTCP goes
	format  media.Format
	stream  *media.Stream
	held    bool   // the UE put this call on hold
	route   string // the Route its requests in this call must have, if we gave it one

	// A call from the UE: the core answers.
	rel     sipnet.Reliable
	answer  chan struct{} // Answer for numbers ending 0000
	ansOnce sync.Once
	decline chan struct{} // Hangup while it rings
	decOnce sync.Once
	sentSDP bool
	gotACK  chan struct{} // the UE's ACK to our 200
	ackOnce sync.Once
	reACKs  map[uint32]chan struct{} // the UE's ACKs to our 200s to its re-INVITEs, by CSeq

	// A call to the UE.
	invite    *sip.Request
	inviteSeq uint32
	heard     chan struct{}
	heardOnce sync.Once
	lastRSeq  uint32
	updated   bool   // the UPDATE with our resources in place went out
	version   uint64 // of the UE's last SDP
	acked     bool
}

func newSimCall(s *subscriber, fromUE bool, state string) *simCall {
	return &simCall{
		s: s, fromUE: fromUE, state: state,
		ended: make(chan struct{}), answer: make(chan struct{}), decline: make(chan struct{}), heard: make(chan struct{}),
		gotACK: make(chan struct{}),
	}
}

// EVSUse is how the network's side of calls has EVS.
type EVSUse int32

const (
	NoEVS        EVSUse = iota
	EVSByPhone          // the other phone has it: first in its offers, and taken when the UE offers it
	EVSByNetwork        // the network puts it at the end of the offers of phones that do not
	EVSByGateway        // the network makes AMR-WB of it for such a phone, and answers that it is to be AMR-WB inside EVS
)

// What China Mobile's network was seen to write (2026-12-23): the second part
// is for the answer to repeat.
const evsPlain, evsOffered = ";mode-change-capability=2", ";cmr=0;dtx=0;ch-aw-recv=-1"

// SetEVS changes the calls from now on. The build must have EVS for a call to
// have sound with it.
func (c *Core) SetEVS(use EVSUse) { c.evs.Store(int32(use)) }

// LineUse is how the calls' voice gets from the network to the UE.
type LineUse int32

const (
	LineGood  LineUse = iota
	LineLossy         // one packet in eight is lost
	LineDead          // nothing comes any more, and nobody ends the call
)

// SetLine changes the calls there are and those to come.
func (c *Core) SetLine(use LineUse) { c.line.Store(int32(use)) }

// lineConn is a call's socket on the network's side, for RTP or for RTCP.
type lineConn struct {
	net.PacketConn
	use     *atomic.Int32 // a LineUse
	reports bool
	n       atomic.Uint32
}

func (l *lineConn) WriteTo(b []byte, to net.Addr) (int, error) {
	use := LineUse(l.use.Load())
	if use == LineDead || use == LineLossy && !l.reports && l.n.Add(1)%8 == 0 {
		return len(b), nil
	}
	return l.PacketConn.WriteTo(b, to)
}

// SetHoldQoS toggles whether incoming calls hold their QoS resources update.
func (c *Core) SetHoldQoS(hold bool) {
	c.mu.Lock()
	c.cfg.HoldQoS = hold
	c.mu.Unlock()
}

// SetWrapWaitingMultipart wraps waiting incoming INVITE offers in a 3GPP
// TS 24.615 multipart/mixed body containing application/sdp and
// application/vnd.3gpp.cw+xml.
func (c *Core) SetWrapWaitingMultipart(wrap bool) {
	c.mu.Lock()
	c.wrapWaiting = wrap
	c.mu.Unlock()
}

func (c *Core) hasEVS() bool { return EVSUse(c.evs.Load()) != NoEVS }

// numberOf is the subscriber number in an IMPU: +86 and parameters off.
func numberOf(u sip.Uri) string {
	n := u.User
	if strings.EqualFold(u.Scheme, "tel") {
		n, _, _ = strings.Cut(u.Raw(), ";")
	}
	return strings.TrimPrefix(n, "+86")
}

// dialed is the number a Request-URI calls, without parameters.
func dialed(u sip.Uri) string {
	if strings.EqualFold(u.Scheme, "tel") {
		n, _, _ := strings.Cut(u.Raw(), ";")
		return n
	}
	return u.User
}

func how(esp bool) string {
	if esp {
		return "esp"
	}
	return "plain"
}

// logRequest records a request from a subscriber's UE; c.mu is held.
func logRequest(s *subscriber, method sip.RequestMethod, esp bool) {
	s.requests = append(s.requests, string(method)+" "+how(esp))
}

// logInDialog records a request in a call, and that it left out the route set
// the call began with (RFC 3261 12.2.1.1); c.mu is held.
func logInDialog(call *simCall, req *sip.Request, esp bool) {
	logRequest(call.s, req.Method, esp)
	if got := strings.Join(sipnet.Values(req, "Route"), ","); got != call.route {
		call.s.strayed = append(call.s.strayed, string(req.Method))
	}
}

// callByID finds the call a request in a dialog belongs to; c.mu is held.
func (c *Core) callByID(req *sip.Request) *simCall {
	if req.CallID() == nil {
		return nil
	}
	id := req.CallID().Value()
	for _, s := range c.subs {
		for _, call := range s.calls {
			if call.dlg.CallID == id {
				return call
			}
		}
	}
	return nil
}

// firstCall is the subscriber's first call; c.mu is held.
func (s *subscriber) firstCall() *simCall {
	if len(s.calls) == 0 {
		return nil
	}
	return s.calls[0]
}

func (c *Core) contact(s *subscriber) string {
	return "<sip:" + netip.AddrPortFrom(c.cfg.PCSCF, c.cfg.PortS).String() + ";transport=udp>"
}

// endCall forgets a call and stops its media.
func (c *Core) endCall(call *simCall) {
	call.endOnce.Do(func() {
		close(call.ended)
		c.mu.Lock()
		s := call.s
		for i, x := range s.calls {
			if x == call {
				s.calls = append(s.calls[:i:i], s.calls[i+1:]...)
				break
			}
		}
		stream, conn := call.stream, call.conn
		call.stream, call.conn = nil, nil
		c.mu.Unlock()
		if stream != nil {
			stream.Close()
		} else if conn != nil {
			conn.Close()
		}
	})
}

func (c *Core) openRTP() (net.PacketConn, int, error) {
	return media.ListenPair(func(port uint16) (net.PacketConn, error) {
		conn, err := c.st.ListenUDP(port)
		return &lineConn{PacketConn: conn, use: &c.line, reports: port%2 == 1}, err
	}, 50000, 500)
}

// startMedia plays 1 s of 440 Hz and, fainter, 6 kHz, which only a wideband
// call can carry, and 11 kHz, which takes super-wideband, then echoes what it
// hears about 1 s later, and records key presses.
func (c *Core) startMedia(call *simCall) {
	c.mu.Lock()
	if call.stream != nil || call.conn == nil || !call.remote.IsValid() {
		c.mu.Unlock()
		return
	}
	const rate = pcm.Full
	size := pcm.FrameBytes(rate)
	st, err := media.NewStream(call.conn, call.remote, call.format, rate)
	if err != nil {
		c.mu.Unlock()
		c.log.Warn("simims: no media", "err", err)
		return
	}
	st.SetReports(call.reports)
	call.stream, call.conn = st, nil
	s := call.s
	c.mu.Unlock()

	go func() {
		for {
			select {
			case k := <-st.DTMF():
				c.mu.Lock()
				s.dtmf = append(s.dtmf, k)
				c.mu.Unlock()
			case <-call.ended:
				return
			}
		}
	}()
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		frame := make([]byte, size)
		for i := range 50 {
			select {
			case <-tick.C:
			case <-call.ended:
				return
			}
			for j := range size / 2 {
				at := 2 * math.Pi * float64(i*size/2+j) / rate
				v := int16(8000*math.Sin(440*at) + 3000*math.Sin(6000*at) + 3000*math.Sin(11000*at))
				binary.LittleEndian.PutUint16(frame[2*j:], uint16(v))
			}
			if _, err := st.Write(frame); err != nil {
				return
			}
		}
		var delay [][]byte
		for {
			f := make([]byte, size)
			if _, err := readFull(st, f); err != nil {
				return
			}
			delay = append(delay, f)
			if len(delay) > 50 {
				if _, err := st.Write(delay[0]); err != nil {
					return
				}
				delay = delay[1:]
			}
		}
	}()
}

func readFull(st *media.Stream, p []byte) (int, error) {
	n := 0
	for n < len(p) {
		m, err := st.Read(p[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// setMedia takes in the UE's SDP; c.mu is held.
func setMedia(call *simCall, sdp *media.SDP) {
	if len(sdp.Formats) > 0 {
		call.remote, call.reports, call.format = sdp.RemoteRTP(), sdp.RemoteRTCP(), sdp.Formats[0]
	}
}

func setSDP(m sip.Message, s *media.SDP) {
	ct := sip.ContentTypeHeader("application/sdp")
	m.AppendHeader(&ct)
	m.SetBody(s.Bytes())
}

// sendToUE sends a request the network starts, from port-c to the UE's
// protected server port, and waits for its final response, which it
// records.
func (c *Core) sendToUE(ctx context.Context, s *subscriber, req *sip.Request) (*sip.Response, error) {
	c.mu.Lock()
	ue := s.ue
	c.mu.Unlock()
	if req.Body() == nil {
		req.SetBody(nil)
	}
	tx, err := c.begin(ctx, req, ue)
	if err != nil {
		return nil, err
	}
	defer tx.Terminate()
	for {
		select {
		case res := <-tx.Responses():
			if res.StatusCode >= 200 {
				c.logResponse(s, res, false)
				return res, nil
			}
		case <-tx.Done():
			return nil, fmt.Errorf("%s: %w", req.Method, tx.Err())
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (c *Core) begin(ctx context.Context, req *sip.Request, ue netip.AddrPort) (sip.ClientTransaction, error) {
	if err := c.route(ctx, req, ue); err != nil {
		return nil, err
	}
	var tx sip.ClientTransaction
	_, err := c.ep.Send(req, func() (err error) {
		tx, err = c.client.TransactionRequest(ctx, req, prebuilt)
		return err
	})
	return tx, err
}

func (c *Core) logResponse(s *subscriber, res *sip.Response, reliable bool) {
	entry := strconv.Itoa(res.StatusCode) + " " + string(res.CSeq().MethodName)
	if reliable {
		entry += " rel"
	}
	c.mu.Lock()
	s.responses = append(s.responses, entry)
	c.mu.Unlock()
}

// timeout is how long a transaction may last, with some more for tests that
// have T1 short and the machine slow.
func timeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), max(64*sip.T1, 5*time.Second))
}

// inDialog sends a request in call's dialog to the UE.
func (c *Core) inDialog(call *simCall, method sip.RequestMethod, build func(*sip.Request)) (*sip.Response, error) {
	c.mu.Lock()
	req := call.dlg.Request(method)
	if build != nil {
		build(req)
	}
	c.mu.Unlock()
	ctx, cancel := timeout()
	defer cancel()
	return c.sendToUE(ctx, call.s, req)
}

// The UE calls out.

func (c *Core) onInvite(req *sip.Request, tx sip.ServerTransaction) {
	if to := req.To(); to != nil {
		if _, ok := to.Params.Get("tag"); ok {
			c.reinvite(req, tx)
			return
		}
	}
	esp := protected(tx)
	var from sip.Uri
	if f := req.From(); f != nil {
		from = f.Address
	}
	c.mu.Lock()
	s := c.byNumber(numberOf(from))
	if s == nil {
		c.mu.Unlock()
		c.respond(req, tx, 404, "Not Found")
		return
	}
	logRequest(s, sip.INVITE, esp)
	s.inviteURI = req.Recipient.String()
	ok, signed, routed, busy := esp && s.registered, agreed(req, s), c.routed(req, s), len(s.calls) > 0
	if s.busyInvites > 0 {
		s.busyInvites--
		busy = true
	}
	c.mu.Unlock()
	switch {
	case !ok:
		c.respond(req, tx, 403, "Forbidden")
		return
	case !signed:
		c.respond(req, tx, 494, "Security Agreement Required")
		return
	case !routed:
		c.respond(req, tx, 400, "Bad Route")
		return
	case busy:
		c.respond(req, tx, 486, "Busy Here")
		return
	}
	offer, err := media.ParseSDP(req.Body(), c.hasEVS())
	if err != nil {
		c.respond(req, tx, 488, "Not Acceptable Here")
		return
	}
	conn, port, err := c.openRTP()
	if err != nil {
		c.respond(req, tx, 500, "Server Internal Error")
		return
	}
	answer, f, err := media.Answer(offer, c.cfg.PCSCF, port)
	if err != nil {
		conn.Close()
		c.respond(req, tx, 488, "Not Acceptable Here")
		return
	}
	if EVSUse(c.evs.Load()) == EVSByGateway && f.EVS.To != 0 {
		f.EVS.InIO, f.EVS.Repeat = true, ";evs-mode-switch=1"
		answer.Formats[0].EVS = f.EVS
	}
	call := newSimCall(s, true, "dialing")
	call.dlg = sipnet.UASDialog(req, sip.GenerateTagN(16))
	call.conn, call.port, call.local = conn, port, answer
	setMedia(call, offer)
	call.format = f
	c.mu.Lock()
	s.calls = append(s.calls, call)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		active := call.state == "active"
		c.mu.Unlock()
		if !active {
			c.endCall(call)
		}
	}()

	cancelled := make(chan struct{})
	if !tx.OnCancel(func(*sip.Request) {
		c.mu.Lock()
		logRequest(s, sip.CANCEL, esp)
		c.mu.Unlock()
		close(cancelled)
	}) {
		return
	}
	stop := make(chan struct{})
	go func() {
		select {
		case <-cancelled:
		case <-call.ended:
		case <-call.decline:
		}
		close(stop)
	}()
	response := func(code int, reason string) *sip.Response {
		res := sip.NewResponseFromRequest(req, code, reason, nil)
		if to := res.To(); to != nil {
			to.Params.Add("tag", call.dlg.LocalTag)
		}
		res.AppendHeader(sip.NewHeader("Contact", c.contact(s)))
		return res
	}

	tx.Respond(sip.NewResponseFromRequest(req, 100, "Trying", nil))
	if offer.Precondition && sipnet.HasOption(req, "Supported", "100rel") {
		res := response(183, "Session Progress")
		sipnet.Require(res, "precondition")
		c.mu.Lock()
		setSDP(res, call.local)
		call.sentSDP = true
		c.mu.Unlock()
		if !call.rel.Send(tx, res, stop) {
			c.giveUp(req, tx, response, cancelled)
			return
		}
		// Our resources are up: offer the session again saying so.
		c.mu.Lock()
		upd := *call.local
		upd.Version++
		upd.LocalQoS, upd.RemoteQoS = "sendrecv", offer.LocalQoS
		call.local = &upd
		c.mu.Unlock()
		res2, err := c.inDialog(call, sip.UPDATE, func(r *sip.Request) { setSDP(r, &upd) })
		if err == nil && res2.StatusCode == 200 {
			if a, err := media.ParseSDP(res2.Body(), c.hasEVS()); err == nil {
				c.mu.Lock()
				setMedia(call, a)
				c.mu.Unlock()
			}
		}
	}
	tx.Respond(response(180, "Ringing"))

	wait := time.After(c.cfg.AutoAnswer)
	if strings.HasSuffix(dialed(req.Recipient), "0000") {
		wait = nil
	}
	select {
	case <-wait:
	case <-call.answer:
	case <-call.decline:
		tx.Respond(response(603, "Decline"))
		return
	case <-cancelled:
		return // sipgo answered the CANCEL and the INVITE with 487
	case <-call.ended:
		return
	}
	res := response(200, "OK")
	res.AppendHeader(sip.NewHeader("Supported", "100rel, precondition, timer"))
	if n := c.cfg.SessionExpires; n > 0 {
		res.AppendHeader(sip.NewHeader("Session-Expires", strconv.Itoa(n)+";refresher=uac"))
		res.AppendHeader(sip.NewHeader("Require", "timer"))
	}
	c.mu.Lock()
	if !call.sentSDP {
		setSDP(res, call.local)
	}
	call.state = "active"
	c.mu.Unlock()
	if err := tx.Respond(res); err != nil {
		c.endCall(call)
		return
	}
	go c.resendOK(call, tx, res, call.gotACK)
	c.startMedia(call)
}

func (c *Core) giveUp(req *sip.Request, tx sip.ServerTransaction, response func(int, string) *sip.Response, cancelled chan struct{}) {
	select {
	case <-cancelled:
	default:
		tx.Respond(response(480, "Temporarily Unavailable"))
	}
}

func (c *Core) reinvite(req *sip.Request, tx sip.ServerTransaction) {
	c.mu.Lock()
	call := c.callByID(req)
	if call != nil {
		logInDialog(call, req, protected(tx))
	}
	c.mu.Unlock()
	if call == nil {
		c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
		return
	}
	if d := c.cfg.SlowReinvite; d > 0 {
		tx.Respond(sip.NewResponseFromRequest(req, 100, "Trying", nil))
		select {
		case <-time.After(d):
		case <-call.ended:
		}
	}
	if c.cfg.RefuseReinvite != nil {
		if code := c.cfg.RefuseReinvite(req); code != 0 {
			tx.Respond(sip.NewResponseFromRequest(req, code, "Refused", nil))
			return
		}
	}
	res := c.offerAnswer(call, req)
	if res.StatusCode >= 300 {
		tx.Respond(res)
		return
	}
	got := make(chan struct{})
	c.mu.Lock()
	if call.reACKs == nil {
		call.reACKs = map[uint32]chan struct{}{}
	}
	call.reACKs[req.CSeq().SeqNo] = got
	c.mu.Unlock()
	tx.Respond(res)
	c.resendOK(call, tx, res, got)
}

// offerAnswer answers an UPDATE or re-INVITE.
func (c *Core) offerAnswer(call *simCall, req *sip.Request) *sip.Response {
	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	if n, refresher := sipnet.SessionExpires(req); n > 0 {
		if refresher == "" {
			refresher = "uac"
		}
		res.AppendHeader(sip.NewHeader("Session-Expires", strconv.Itoa(n)+";refresher="+refresher))
		res.AppendHeader(sip.NewHeader("Require", "timer"))
	}
	if len(req.Body()) == 0 {
		return res
	}
	offer, err := media.ParseSDP(req.Body(), c.hasEVS())
	if err != nil {
		return sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	answer, f, err := media.Answer(offer, c.cfg.PCSCF, call.port)
	if err != nil {
		return sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil)
	}
	answer.ID, answer.Version = call.local.ID, call.local.Version+1
	call.local = answer
	call.held = offer.Mute()
	setMedia(call, offer)
	call.format = f
	if call.stream != nil {
		call.stream.SetRemote(call.remote, f)
	}
	setSDP(res, answer)
	return res
}

func (c *Core) onPrack(req *sip.Request, tx sip.ServerTransaction) {
	c.mu.Lock()
	call := c.callByID(req)
	if call != nil {
		logInDialog(call, req, protected(tx))
	}
	c.mu.Unlock()
	var release func()
	ok := call != nil
	if ok {
		release, ok = call.rel.PRACK(req)
	}
	if !ok {
		c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
		return
	}
	c.respond(req, tx, 200, "OK")
	release()
}

func (c *Core) onUpdate(req *sip.Request, tx sip.ServerTransaction) {
	c.mu.Lock()
	call := c.callByID(req)
	if call != nil {
		logInDialog(call, req, protected(tx))
		if h := req.Contact(); h != nil {
			call.s.updContact = h.Value()
		}
		_, call.s.updRefresher = sipnet.SessionExpires(req)
	}
	c.mu.Unlock()
	if call == nil {
		c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
		return
	}
	res := c.offerAnswer(call, req)
	if c.cfg.AnswerUpdate != nil {
		res = c.cfg.AnswerUpdate(req, res)
	}
	tx.Respond(res)
}

func (c *Core) onBye(req *sip.Request, tx sip.ServerTransaction) {
	c.mu.Lock()
	call := c.callByID(req)
	if call != nil {
		logInDialog(call, req, protected(tx))
		call.s.byeURI = req.Recipient.String()
	}
	c.mu.Unlock()
	if call == nil {
		c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
		return
	}
	c.respond(req, tx, 200, "OK")
	c.endCall(call)
}

func (c *Core) onAck(req *sip.Request, tx sip.ServerTransaction) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if call := c.callByID(req); call != nil {
		logInDialog(call, req, tx == nil || protected(tx))
		if c.ignored < c.cfg.IgnoreACKs {
			c.ignored++
			return
		}
		if h := req.CSeq(); h != nil && call.reACKs[h.SeqNo] != nil {
			close(call.reACKs[h.SeqNo])
			delete(call.reACKs, h.SeqNo)
			return
		}
		call.ackOnce.Do(func() { close(call.gotACK) })
	}
}

// Strayed are the requests in calls that did not have the call's route set.
func (c *Core) Strayed(number string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return slices.Clone(s.strayed)
	}
	return nil
}

// IgnoredACKs is how many ACKs from the UE the core took as lost
// (Config.IgnoreACKs).
func (c *Core) IgnoredACKs() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ignored
}

// resendOK resends our 200 to the UE's INVITE until its ACK comes, and
// ends the call with a BYE if none does (RFC 3261 13.3.1.4).
func (c *Core) resendOK(call *simCall, tx sip.ServerTransaction, res *sip.Response, gotACK <-chan struct{}) {
	interval := sip.T1
	resend := time.NewTimer(interval)
	defer resend.Stop()
	deadline := time.NewTimer(64 * sip.T1)
	defer deadline.Stop()
	for {
		select {
		case <-gotACK:
			return
		case <-call.ended:
			return
		case <-resend.C:
			tx.Respond(res)
			interval = min(2*interval, sip.T2)
			resend.Reset(interval)
		case <-deadline.C:
			c.inDialog(call, sip.BYE, nil)
			c.endCall(call)
			return
		}
	}
}

// The network calls the UE.

// Invite calls the number's UE from another number, with preconditions.
func (c *Core) Invite(number, from string) error { return c.callUE(number, from, true) }

// InviteNoSDP calls the number's UE with no offer in the INVITE.
func (c *Core) InviteNoSDP(number, from string) error { return c.callUE(number, from, false) }

func (c *Core) callUE(number, from string, withSDP bool) error {
	var caller sip.Uri
	if err := sip.ParseUri("tel:"+from, &caller); err != nil {
		return err
	}
	c.mu.Lock()
	s := c.byNumber(number)
	if s == nil || !s.registered {
		c.mu.Unlock()
		return ErrNotRegistered
	}
	var target, callee sip.Uri
	if err := sip.ParseUri(s.contact, &target); err != nil {
		c.mu.Unlock()
		return err
	}
	if err := sip.ParseUri("sip:+86"+s.number+"@"+s.domain, &callee); err != nil {
		c.mu.Unlock()
		return err
	}
	c.mu.Unlock()
	conn, port, err := c.openRTP()
	if err != nil {
		return err
	}
	call := newSimCall(s, false, "ringing")
	call.conn, call.port = conn, port
	call.dlg = sipnet.Dialog{CallID: sip.GenerateTagN(24), LocalURI: caller, LocalTag: sip.GenerateTagN(16), RemoteURI: callee, Target: target}
	call.local = media.Offer(c.cfg.PCSCF, port, true, c.hasEVS())
	if EVSUse(c.evs.Load()) == EVSByNetwork {
		f := call.local.Formats
		f[0].EVS.To, f[0].EVS.Repeat = 64000, evsPlain+evsOffered
		call.local.Formats = append(f[1:], f[0])
	}
	if !c.cfg.QoSUp {
		call.local.LocalQoS = "none" // the caller's resources come up later
	}
	for i := range call.local.Formats {
		call.local.Formats[i].ModeSet = c.cfg.ModeSet
	}
	req := call.dlg.Request(sip.INVITE)
	call.inviteSeq = call.dlg.LocalSeq
	call.route = "<sip:" + netip.AddrPortFrom(c.cfg.PCSCF, c.cfg.PortS).String() + ";lr>"
	req.AppendHeader(sip.NewHeader("Record-Route", call.route))
	req.AppendHeader(sip.NewHeader("Contact", c.contact(s)))
	req.AppendHeader(sip.NewHeader("P-Asserted-Identity", "<tel:"+from+">"))
	if c.cfg.Need100rel {
		req.AppendHeader(sip.NewHeader("Require", "100rel"))
	}
	if c.cfg.UntaggedQoS {
		req.AppendHeader(sip.NewHeader("Supported", "100rel, timer"))
	} else {
		req.AppendHeader(sip.NewHeader("Supported", "100rel, precondition, timer"))
	}
	req.AppendHeader(sip.NewHeader("Allow", "INVITE, ACK, CANCEL, BYE, PRACK, UPDATE"))
	if n := c.cfg.SessionExpires; n > 0 {
		req.AppendHeader(sip.NewHeader("Session-Expires", strconv.Itoa(n)+";refresher=uac"))
	}
	if withSDP {
		c.mu.Lock()
		wrap := c.wrapWaiting && len(s.calls) > 0
		c.mu.Unlock()
		if wrap {
			const boundary = "zte-cw"
			sdp := string(call.local.Bytes())
			body := "--" + boundary + "\r\n" +
				"Content-Type: application/sdp\r\n" +
				"Content-Disposition: session\r\n\r\n" +
				sdp + "\r\n--" + boundary + "\r\n" +
				"Content-Type: application/vnd.3gpp.cw+xml\r\n" +
				"Content-Disposition: signal;handling=optional\r\n\r\n" +
				"<?xml version=\"1.0\" encoding=\"UTF-8\"?><cw-info/>" +
				"\r\n--" + boundary + "--\r\n"
			ct := sip.ContentTypeHeader("multipart/mixed; boundary=\"" + boundary + "\"")
			req.AppendHeader(&ct)
			req.SetBody([]byte(body))
		} else {
			c.offer(req, call.local)
		}
	} else {
		req.SetBody(nil)
	}
	call.invite = req
	c.mu.Lock()
	s.calls = append(s.calls, call)
	ue := s.ue
	c.mu.Unlock()

	ctx, cancel := timeout()
	tx, err := c.begin(ctx, req, ue)
	cancel()
	if err != nil {
		c.endCall(call)
		return err
	}
	tx.OnRetransmission(func(res *sip.Response) {
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			go c.ack(call) // the UE resends its 200: our ACK was lost
		}
	})
	go c.followInvite(call, tx)
	return nil
}

func (c *Core) followInvite(call *simCall, tx sip.ClientTransaction) {
	defer tx.Terminate()
	for {
		select {
		case res := <-tx.Responses():
			c.inviteResponse(call, res)
		case <-tx.Done():
			for drained := false; !drained; {
				select {
				case res := <-tx.Responses():
					c.inviteResponse(call, res)
				default:
					drained = true
				}
			}
			c.mu.Lock()
			acked := call.acked
			c.mu.Unlock()
			if !acked {
				c.endCall(call)
			}
			return
		case <-call.ended:
			return
		}
	}
}

func (c *Core) inviteResponse(call *simCall, res *sip.Response) {
	s, code := call.s, res.StatusCode
	if code < 300 {
		call.heardOnce.Do(func() { close(call.heard) })
	}
	if code == 100 {
		return
	}
	n, reliable := sipnet.RSeq(res)
	c.mu.Lock()
	fresh := !reliable || n > call.lastRSeq
	if reliable && fresh {
		call.lastRSeq = n
	}
	if code < 300 && (code >= 200 || call.dlg.RemoteTag == "") {
		call.dlg.Answered(res)
	}
	asked, broken := false, false
	if fresh && code < 300 && len(res.Body()) > 0 {
		a, err := media.ParseSDP(res.Body(), c.hasEVS())
		broken = err != nil || !c.answers(call, a)
		if err == nil {
			setMedia(call, a)
			asked = a.Confirm && sipnet.HasOption(res, "Require", "precondition") && sipnet.HasOption(res, "Allow", "UPDATE")
		}
	}
	c.mu.Unlock()
	if !fresh {
		return // a retransmission
	}
	if code < 200 || code >= 300 || !call.acked {
		c.logResponse(s, res, reliable)
	}
	switch {
	case code < 200:
		switch {
		case broken:
			go c.cancel(call)
		case reliable && !c.cfg.NoPRACK:
			go c.prackAndUpdate(call, n, asked)
		}
	case code < 300 && broken:
		c.ack(call)
		c.inDialog(call, sip.BYE, nil)
		c.endCall(call)
	case code < 300:
		c.ack(call)
		c.mu.Lock()
		first := !call.acked
		call.acked = true
		if first {
			call.state = "active"
			s.lastResponse = code
		}
		c.mu.Unlock()
		if first {
			c.startMedia(call)
		}
	default:
		c.mu.Lock()
		s.lastResponse = code
		c.mu.Unlock()
		c.endCall(call)
	}
}

// answers reports whether a matches our last offer: stream by stream (RFC
// 3264 6), in its codec modes and in what it says of our resources, with a
// version of its own. c.mu is held.
func (c *Core) answers(call *simCall, a *media.SDP) bool {
	streams := 1
	if c.cfg.VideoCall {
		streams = 2
	}
	newer := a.Version > call.version
	call.version = a.Version
	for _, f := range a.Formats {
		// What an answer has to repeat of an EVS offer (TS 26.445 A.3.3.1).
		if i := slices.IndexFunc(call.local.Formats, func(o media.Format) bool { return o.PT == f.PT }); i < 0 ||
			strings.TrimPrefix(call.local.Formats[i].EVS.Repeat, evsPlain) != f.EVS.Repeat || call.local.Formats[i].EVS.Band != f.EVS.Band {
			return false
		}
	}
	return newer && a.Lines() == streams && len(a.Formats) == 1 && a.Formats[0].ModeSet == c.cfg.ModeSet &&
		(!a.Precondition || a.RemoteQoS == call.local.LocalQoS)
}

// offer puts s in a request to the UE.
func (c *Core) offer(req *sip.Request, s *media.SDP) {
	setSDP(req, s)
	if c.cfg.VideoCall {
		b := string(s.Bytes())
		at := strings.Index(b, "m=audio")
		req.SetBody([]byte(b[:at] + "m=video 50998 RTP/AVP 113\r\nb=AS:512\r\na=rtpmap:113 H264/90000\r\n" + b[at:]))
	}
}

// prackAndUpdate acknowledges a reliable provisional response and, when it
// asked, says once that our resources are up.
func (c *Core) prackAndUpdate(call *simCall, rseq uint32, asked bool) {
	c.mu.Lock()
	upd := *call.local
	upd.Version++
	upd.LocalQoS, upd.RemoteQoS = "sendrecv", "sendrecv"
	tell := asked && !call.updated && !c.cfg.HoldQoS
	if tell {
		call.updated, call.local = true, &upd
	}
	inPRACK := tell && c.cfg.QoSInPRACK
	c.mu.Unlock()
	res, err := c.inDialog(call, sip.PRACK, func(r *sip.Request) {
		r.AppendHeader(sip.NewHeader("RAck", fmt.Sprintf("%d %d INVITE", rseq, call.inviteSeq)))
		if inPRACK {
			r.AppendHeader(sip.NewHeader("Supported", "precondition"))
			c.offer(r, &upd)
		}
	})
	if err != nil {
		return
	}
	if tell && !inPRACK {
		res, err = c.inDialog(call, sip.UPDATE, func(r *sip.Request) {
			r.AppendHeader(sip.NewHeader("Require", "precondition"))
			c.offer(r, &upd)
		})
	}
	if !tell || err != nil {
		return
	}
	a, err := media.ParseSDP(res.Body(), c.hasEVS())
	ok := err == nil && sipnet.HasOption(res, "Require", "precondition")
	c.mu.Lock()
	ok = ok && c.answers(call, a)
	c.mu.Unlock()
	if !ok {
		c.log.Warn("simims: the UE did not answer the offer", "err", err)
		c.cancel(call)
	}
}

// Reoffer changes the UE's answered call by UPDATE or re-INVITE: direction
// is what the other party offers, "sendonly" to hold it; with "ask" the
// re-INVITE has no offer and the ACK answers the UE's, in the direction that
// follows "ask", if any. extra are more headers; a Contact among them stands
// for the other party having moved. It returns the UE's final response.
func (c *Core) Reoffer(number string, method sip.RequestMethod, direction string, extra ...[2]string) (*sip.Response, error) {
	call := c.currentCall(number)
	if call == nil {
		return nil, ErrNoCall
	}
	c.mu.Lock()
	offer := *call.local
	offer.Version++
	direction, ask := strings.CutPrefix(direction, "ask")
	offer.Direction, offer.Precondition = strings.TrimPrefix(strings.TrimSpace(direction), "sendrecv"), false
	call.local = &offer
	c.mu.Unlock()
	var seq uint32
	res, err := c.inDialog(call, method, func(r *sip.Request) {
		seq = r.CSeq().SeqNo
		for _, h := range extra {
			r.AppendHeader(sip.NewHeader(h[0], h[1]))
		}
		if len(r.GetHeaders("Contact")) == 0 {
			r.AppendHeader(sip.NewHeader("Contact", c.contact(call.s)))
		}
		if !ask {
			c.offer(r, &offer)
		}
	})
	if err != nil || method != sip.INVITE || res.StatusCode >= 300 {
		return res, err
	}
	c.mu.Lock()
	ack := call.dlg.RequestSeq(sip.ACK, seq)
	ue := call.s.ue
	if ask {
		// Whoever is there now takes the first codec it has too.
		theirs, err := media.ParseSDP(res.Body(), c.hasEVS())
		if err != nil {
			c.mu.Unlock()
			return res, err
		}
		answer, f, err := media.Answer(theirs, c.cfg.PCSCF, call.port)
		if err != nil {
			c.mu.Unlock()
			return res, err
		}
		answer.ID, answer.Version, answer.Direction = offer.ID, offer.Version, offer.Direction
		offer = *answer
		setMedia(call, theirs)
		call.format = f
		if call.stream != nil {
			call.stream.SetRemote(call.remote, f)
		}
	}
	c.mu.Unlock()
	ack.SetBody(nil)
	if ask {
		c.offer(ack, &offer)
	}
	ctx, cancel := timeout()
	defer cancel()
	if err := c.route(ctx, ack, ue); err != nil {
		return res, err
	}
	_, err = c.ep.Send(ack, func() error { return c.client.WriteRequest(ack, prebuilt) })
	return res, err
}

func (c *Core) ack(call *simCall) {
	c.mu.Lock()
	if c.dropped < c.cfg.DropACKs {
		c.dropped++
		c.mu.Unlock()
		return
	}
	req := call.dlg.RequestSeq(sip.ACK, call.inviteSeq)
	ue := call.s.ue
	if c.cfg.SameBranch && call.invite != nil {
		req.PrependHeader(call.invite.Via().Clone())
	}
	req.SetBody(nil)
	if c.cfg.ACKOffer {
		again := *call.local
		again.Formats = slices.Clone(again.Formats)
		slices.Reverse(again.Formats)
		c.offer(req, &again)
	}
	c.mu.Unlock()
	ctx, cancel := timeout()
	defer cancel()
	if err := c.route(ctx, req, ue); err != nil {
		return
	}
	c.ep.Send(req, func() error { return c.client.WriteRequest(req, prebuilt) })
}

// cancel withdraws our INVITE to the UE once it has answered anything.
func (c *Core) cancel(call *simCall) {
	select {
	case <-call.heard:
	case <-call.ended:
		return
	case <-time.After(64 * sip.T1):
		return
	}
	c.mu.Lock()
	inv := call.invite
	req := sipnet.NewRequest(sip.CANCEL, inv.Recipient, call.dlg.LocalURI, inv.To().Address, call.dlg.LocalTag, "", call.dlg.CallID, call.inviteSeq)
	req.PrependHeader(inv.Via().Clone())
	ue := call.s.ue
	c.mu.Unlock()
	req.SetBody(nil)
	ctx, cancel := timeout()
	defer cancel()
	tx, err := c.begin(ctx, req, ue)
	if err != nil {
		return
	}
	defer tx.Terminate()
	for {
		select {
		case res := <-tx.Responses():
			if res.StatusCode >= 200 {
				c.logResponse(call.s, res, false)
				return
			}
		case <-tx.Done():
			return
		case <-ctx.Done():
			return
		}
	}
}

// The test's side of calls.

// BusyFor makes the next n outgoing calls from a registered device receive
// Busy Here, before they can start ringing.
func (c *Core) BusyFor(number string, n int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.byNumber(number)
	if s == nil {
		return ErrNoCall
	}
	s.busyInvites = n
	return nil
}

func (c *Core) currentCall(number string) *simCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return s.firstCall()
	}
	return nil
}

// Answer answers the number's call out that rings, for numbers ending
// 0000.
func (c *Core) Answer(number string) error {
	call := c.currentCall(number)
	if call == nil || !call.fromUE {
		return ErrNoCall
	}
	call.ansOnce.Do(func() { close(call.answer) })
	return nil
}

// Hangup ends the number's first call: CANCEL while ours rings at the UE, 603
// to the UE's while it rings here, BYE once answered.
func (c *Core) Hangup(number string) error {
	return c.hangupCall(c.currentCall(number))
}

// HangupIndex ends the number's idx-th call (0-based).
func (c *Core) HangupIndex(number string, idx int) error {
	c.mu.Lock()
	var call *simCall
	if s := c.byNumber(number); s != nil && idx >= 0 && idx < len(s.calls) {
		call = s.calls[idx]
	}
	c.mu.Unlock()
	return c.hangupCall(call)
}

func (c *Core) hangupCall(call *simCall) error {
	if call == nil {
		return ErrNoCall
	}
	c.mu.Lock()
	state := call.state
	c.mu.Unlock()
	switch {
	case state == "active":
		c.inDialog(call, sip.BYE, nil)
		c.endCall(call)
	case call.fromUE:
		call.decOnce.Do(func() { close(call.decline) })
	default:
		c.cancel(call)
	}
	select {
	case <-call.ended:
		return nil
	case <-time.After(64 * sip.T1):
		c.endCall(call)
		return errors.New("call did not end")
	}
}

// CallCount is how many calls the subscriber currently has.
func (c *Core) CallCount(number string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return len(s.calls)
	}
	return 0
}

// CallHeld reports whether the number's idx-th call (0-based) is held by the UE.
func (c *Core) CallHeld(number string, idx int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil && idx >= 0 && idx < len(s.calls) {
		return s.calls[idx].held
	}
	return false
}

// CallState is the number's active call state (or first call's state), in the
// simulated modem's terms: "", "dialing", "ringing" or "active".
func (c *Core) CallState(number string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.byNumber(number)
	if s == nil || len(s.calls) == 0 {
		return ""
	}
	for _, call := range s.calls {
		if call.state == "active" {
			return call.state
		}
	}
	return s.calls[0].state
}

// CallStates returns the states of all calls for number, in creation order.
func (c *Core) CallStates(number string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.byNumber(number)
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.calls))
	for _, call := range s.calls {
		out = append(out, call.state)
	}
	return out
}

// callWith is number's call that involves from (caller or callee), or nil.
func (c *Core) callWith(number, from string) *simCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		want := strings.TrimPrefix(from, "+86")
		for _, call := range s.calls {
			if numberOf(call.dlg.LocalURI) == want || numberOf(call.dlg.RemoteURI) == want {
				return call
			}
		}
	}
	return nil
}

// HangupFrom ends the call for number that involves from (caller or callee),
// or ErrNoCall when none matches.
func (c *Core) HangupFrom(number, from string) error {
	return c.hangupCall(c.callWith(number, from))
}

// Forget ends the same call without telling the UE, as if the BYE were lost.
func (c *Core) Forget(number, from string) error {
	call := c.callWith(number, from)
	if call == nil {
		return ErrNoCall
	}
	c.endCall(call)
	return nil
}

// DTMF is the keys the number's UE has sent in calls.
func (c *Core) DTMF(number string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return string(s.dtmf)
	}
	return ""
}

// LastResponse is the final status the number's UE last gave an INVITE
// from the network, or 0.
func (c *Core) LastResponse(number string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return s.lastResponse
	}
	return 0
}

// DroppedACKs is how many ACKs the core left out (Config.DropACKs).
func (c *Core) DroppedACKs() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropped
}

// Responses lists the responses the number's UE gave to requests from
// the network, in order, as "183 INVITE rel" or "200 UPDATE".
func (c *Core) Responses(number string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return append([]string(nil), s.responses...)
	}
	return nil
}

// InviteURI is the Request-URI of the number's last call out.
func (c *Core) InviteURI(number string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return s.inviteURI
	}
	return ""
}

// ByeURI is the Request-URI of the last BYE from the number's UE.
func (c *Core) ByeURI(number string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return s.byeURI
	}
	return ""
}

// RefreshSession sends a session refresh UPDATE in the number's call and
// returns the UE's answer, nil if none came.
func (c *Core) RefreshSession(number string) *sip.Response {
	call := c.currentCall(number)
	if call == nil {
		return nil
	}
	n := c.cfg.SessionExpires
	if n <= 0 {
		n = 1800
	}
	res, err := c.inDialog(call, sip.UPDATE, func(r *sip.Request) {
		r.AppendHeader(sip.NewHeader("Session-Expires", strconv.Itoa(n)+";refresher=uac"))
		r.AppendHeader(sip.NewHeader("Supported", "timer"))
	})
	if err != nil {
		return nil
	}
	return res
}

// UpdateContact is the Contact of the last UPDATE the number's UE sent.
func (c *Core) UpdateContact(number string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return s.updContact
	}
	return ""
}

// UpdateRefresher is who the last UPDATE from the number's UE said refreshes
// the session: "uac" is the UE itself, "uas" the network.
func (c *Core) UpdateRefresher(number string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return s.updRefresher
	}
	return ""
}
