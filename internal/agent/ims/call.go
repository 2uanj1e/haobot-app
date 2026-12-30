package ims

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/media"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// CallState is where a call is, in the terms the module uses.
type CallState int

const (
	Dialing  CallState = iota // our INVITE is out, no ringing heard yet
	Alerting                  // the other side rings (180 or 183)
	Incoming                  // a call to us rings
	Active                    // answered
	Held                      // answered and held by us
	Waiting                   // a call to us rings while another call is up
)

// Call is a call as the rest of the program sees it.
type Call struct {
	ID       int
	Incoming bool
	State    CallState
	Number   string
	// Codec and Rate are what its voice comes in, see media.Stream.Sound;
	// empty and 0 before there is any.
	Codec string
	Rate  int
	// SuperWideband says that the other side can hear more than 8 kHz of sound
	// from us. A call to us has it as soon as it rings.
	SuperWideband bool
	// Quality is how the voice of a call that is up gets through; zero as long
	// as nothing can be said about it.
	Quality media.Quality
}

var (
	ErrNotRegistered = errors.New("IMS 还没有登记")
	ErrBusy          = errors.New("已经有一通电话")
	ErrNoCall        = errors.New("没有通话")
	errNoAudio       = errors.New("通话还没有声音")
)

const (
	allowed      = "INVITE, ACK, CANCEL, BYE, PRACK, UPDATE, NOTIFY, OPTIONS, MESSAGE"
	allowedShort = "INVITE,ACK,CANCEL,BYE,PRACK,UPDATE" // in a 183, best kept to one packet over UDP
	mmtelService = "urn:urn-7:3gpp-service.ims.icsi.mmtel"
)

// call is the UA's one call. The UA's mutex guards the fields that change.
type call struct {
	Call
	dlg sipnet.Dialog

	ended      chan struct{}
	endOnce    sync.Once
	active     chan struct{}
	activeOnce sync.Once

	// Media. The stream owns conn once it starts.
	conn      net.PacketConn
	port      int
	local     *media.SDP // what we last sent
	remote    netip.AddrPort
	reports   netip.AddrPort // where our RTCP goes, see media.SDP.RemoteRTCP
	oneWay    bool           // the far end said it sends no voice, or maybe only music on hold
	format    media.Format
	stream    *media.Stream
	streamErr error

	// A call we make.
	invite    *sip.Request
	inviteSeq uint32
	inviteTCP bool
	reset     func()        // ends the TCP connection it went over
	heard     chan struct{} // closed at the first provisional response
	heardOnce sync.Once
	cancelled bool
	ringing   bool // last progress was a 180, not just a 183 with SDP
	lastRSeq  uint32
	acked     bool

	// A call to us.
	decide     chan int // 200 to answer, 603 to decline
	answered   bool     // media may start
	localHeld  bool     // we put the call on hold
	remoteHeld bool     // the far end takes no voice (sendonly or inactive)
	rel        sipnet.Reliable
	qos        chan struct{} // closed once the caller's resources are in place
	qosOnce    sync.Once
	sentSDP    bool // our answer went out in a reliable provisional response

	acks map[uint32]*pendingACK // of the 2xx we sent to INVITEs, by CSeq

	offer     *media.SDP   // of our re-INVITE that waits for its answer
	refresh   *time.Ticker // of keepSession, while it runs
	refreshIn int          // the session interval it keeps to, in seconds
	minSE     int          // the shortest one the network takes, once it said so
}

// pendingACK is the ACK a 2xx of ours waits for.
type pendingACK struct {
	came    chan struct{} // closed when it does
	offered bool          // the 2xx carried our offer, so the ACK has the answer
}

func newCall(id int, incoming bool, state CallState, number string) *call {
	return &call{
		Call:   Call{ID: id, Incoming: incoming, State: state, Number: number},
		ended:  make(chan struct{}),
		active: make(chan struct{}),
		heard:  make(chan struct{}),
		decide: make(chan int, 1),
		qos:    make(chan struct{}),
	}
}

func (c *call) qosReady() { c.qosOnce.Do(func() { close(c.qos) }) }

// Calls lists all calls, ordered as they began.
func (u *UA) Calls() []Call {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.calls) == 0 {
		return nil
	}
	out := make([]Call, 0, len(u.calls))
	for _, x := range u.calls {
		c := x.Call
		c.SuperWideband = x.format.SuperWideband()
		if x.stream != nil {
			c.Codec, c.Rate = x.stream.Sound()
			c.Quality = x.stream.Quality(x.State == Active && !x.localHeld && !x.oneWay)
		}
		out = append(out, c)
	}
	return out
}

// callByID returns the call with id; u.mu is held.
func (u *UA) callByID(id int) *call {
	for _, c := range u.calls {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// activeCall returns the active call, if any; u.mu is held.
func (u *UA) activeCall() *call {
	for _, c := range u.calls {
		if c.State == Active {
			return c
		}
	}
	return nil
}

// ringingCall returns the ringing/waiting call, if any; u.mu is held.
func (u *UA) ringingCall() *call {
	for _, c := range u.calls {
		if c.State == Incoming || c.State == Waiting {
			return c
		}
	}
	return nil
}

// firstCall returns the earliest call, if any; u.mu is held.
func (u *UA) firstCall() *call {
	if len(u.calls) == 0 {
		return nil
	}
	return u.calls[0]
}

// hasCall reports whether c is still tracked; u.mu is held.
func (u *UA) hasCall(c *call) bool {
	return slices.Contains(u.calls, c)
}

// callFor is the call an in-dialog request belongs to; u.mu is held.
func (u *UA) callFor(req *sip.Request) *call {
	if req.CallID() == nil {
		return nil
	}
	callID := req.CallID().Value()
	toTag := ""
	if to := req.To(); to != nil {
		toTag, _ = to.Params.Get("tag")
	}
	for _, c := range u.calls {
		if c.dlg.CallID == callID && (toTag == "" || c.dlg.LocalTag == toTag) {
			return c
		}
	}
	return nil
}

func (u *UA) setState(c *call, s CallState) {
	u.mu.Lock()
	changed := u.hasCall(c) && c.State != s
	if changed {
		c.State = s
	}
	u.mu.Unlock()
	if changed {
		u.notify()
	}
}

func (u *UA) activate(c *call) {
	u.mu.Lock()
	if c.stream != nil && c.State != Active && c.State != Held {
		c.stream.ResetSound()
	}
	u.mu.Unlock()
	u.setState(c, Active)
	c.activeOnce.Do(func() { close(c.active) })
}

// CanRedial is false after an answered call even when its activation and BYE
// coalesced into a single change notification. A new registration starts fresh.
func (u *UA) CanRedial() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return !u.stopping && len(u.calls) == 0 && u.unanswered != 0 && u.unanswered == u.callSeq
}

// Only a busy line, temporary unavailability or an unanswered INVITE can
// trigger another attempt. A provider refusal, a Retry-After, a local CANCEL
// and a rapid answer followed by BYE must all end the operation.
func (u *UA) unansweredInvite(c *call, res *sip.Response) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if c.Incoming || c.acked || c.cancelled || !u.hasCall(c) || (c.State != Alerting && c.State != Dialing) {
		return
	}
	if res == nil {
		if c.State == Alerting {
			u.unanswered = c.ID
		}
		return
	}
	if sipnet.Value(res, "Retry-After") != "" {
		return
	}
	switch res.StatusCode {
	case 408, 480, 486, 487, 504, 600:
		u.unanswered = c.ID
	}
}

// endCall forgets the call and stops its media. If it was active and another
// call is held by us, that call is resumed automatically.
func (u *UA) endCall(c *call) {
	c.endOnce.Do(func() {
		close(c.ended)
		u.mu.Lock()
		wasState := c.State
		for i, x := range u.calls {
			if x == c {
				u.calls = append(u.calls[:i:i], u.calls[i+1:]...)
				break
			}
		}
		var resume *call
		if len(u.calls) == 1 && !u.stopping {
			rem := u.calls[0]
			if rem.State == Waiting {
				rem.State = Incoming
			}
			if wasState == Active && rem.State == Held && rem.localHeld {
				resume = rem
			}
		}
		stream, conn := c.stream, c.conn
		c.stream, c.conn = nil, nil
		u.mu.Unlock()
		sound, line := "没有开始", ""
		if stream != nil {
			stream.Close()
			sound, line = stream.Counts().String(), stream.LineReport()
		} else if conn != nil {
			conn.Close()
		}
		u.notify()
		u.log.Info("通话结束", "id", c.ID, "rtp", sound, "line", line)
		if resume != nil {
			go u.autoResume(resume)
		}
	})
}

func (u *UA) autoResume(c *call) {
	// Two re-INVITEs may be ahead of it, as when the user swaps the calls just
	// then. Giving up sooner would leave the caller on hold with no one there.
	ctx, cancel := context.WithTimeout(context.Background(), 2*64*sip.T1)
	defer cancel()
	if err := u.HoldCall(ctx, c.ID, false); err != nil && !errors.Is(err, ErrNoCall) {
		u.log.Warn("自动恢复保持通话失败", "id", c.ID, "err", err)
	}
}

// openRTP opens an even port in 40000–40998 for RTP and the next for RTCP.
func (u *UA) openRTP() (net.PacketConn, int, error) {
	conn, port, err := media.ListenPair(func(port uint16) (net.PacketConn, error) { return u.st.ListenUDP(port) }, 40000, 500)
	if err != nil {
		return nil, 0, fmt.Errorf("挑不出空闲的语音端口：%w", err)
	}
	return conn, port, nil
}

// startMedia sends RTP to remote in format f, starting the stream the
// first time.
func (u *UA) startMedia(c *call, remote netip.AddrPort, f media.Format) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f.Steady = u.cfg.SteadyVoice
	if c.stream != nil {
		if remote != c.remote || f != c.format {
			if err := c.stream.SetRemote(remote, f); err != nil {
				u.log.Warn("改不了通话声音格式", "err", err)
				return
			}
		}
		c.stream.SetReports(c.reports)
		c.remote, c.format = remote, f
		return
	}
	if c.Incoming && !c.answered {
		c.remote, c.format = remote, f // starts at the answer
		return
	}
	if c.conn == nil || c.streamErr != nil {
		return
	}
	s, err := media.NewStream(c.conn, remote, f, cmp.Or(u.cfg.Rate, media.Rate))
	if err != nil {
		c.streamErr = err
		u.log.Warn("通话没有声音", "err", err)
		return
	}
	s.SetReports(c.reports)
	c.stream, c.conn, c.remote, c.format = s, nil, remote, f
}

// takeSDP starts or moves the media after an SDP answer. Only one in an ACK
// can mute us, as when a hold goes on: we send to a called party whatever
// direction it gives, as unwanted voice does less harm than silence.
func (u *UA) takeSDP(c *call, m sip.Message) {
	sdp := sdpBody(m)
	if len(sdp) == 0 {
		return
	}
	s, err := media.ParseSDP(sdp, u.cfg.EVS)
	if err != nil || len(s.Formats) == 0 {
		u.log.Warn("对方的 SDP 用不了", "err", err)
		return
	}
	f := s.Formats[0]
	if f.EVS.Unmet {
		u.log.Warn("对方应答里的 EVS 参数我们做不到，按最接近的来")
	}
	u.mu.Lock()
	c.described(s)
	if _, ack := m.(*sip.Request); !ack {
		c.oneWay = false
	} else {
		c.remoteHeld = s.Mute()
		f.Mute = c.localHeld || s.Mute()
	}
	u.mu.Unlock()
	u.startMedia(c, s.RemoteRTP(), f)
}

// described takes in what an SDP says besides where its voice goes and what it
// is in; u.mu is held.
func (c *call) described(s *media.SDP) { c.reports, c.oneWay = s.RemoteRTCP(), s.Direction != "" }

// ProgressFor is the receive-only path before answer. A 183 may provide
// announcements but must never, by itself, be presented as ringing (RFC 3960).
func (u *UA) ProgressFor(id int) (stream *media.Stream, ring, live bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	c := u.callByID(id)
	if c == nil || c.Incoming || c.State != Alerting || c.acked || c.cancelled || u.stopping {
		return nil, false, false
	}
	return c.stream, c.ringing, true
}

// AudioFor returns the media stream for call id (or the active/first call when
// id is 0). The caller must not close it unless ending the call.
func (u *UA) AudioFor(id int) (*media.Stream, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	var c *call
	if id != 0 {
		c = u.callByID(id)
	} else if c = u.activeCall(); c == nil {
		c = u.firstCall()
	}
	switch {
	case c == nil:
		return nil, ErrNoCall
	case c.stream != nil:
		return c.stream, nil
	case c.streamErr != nil:
		return nil, c.streamErr
	default:
		return nil, errNoAudio
	}
}

// Audio is the active call's voice: 16-bit PCM at Config.Rate in 20 ms frames.
// Closing it ends the call's media.
func (u *UA) Audio() (io.ReadWriteCloser, error) {
	return u.AudioFor(0)
}

// SendDTMF sends key presses over RFC 4733 on the active call.
func (u *UA) SendDTMF(ctx context.Context, keys string) error {
	return u.SendDTMFFor(ctx, 0, keys)
}

// SendDTMFFor binds an automatic key to a specific active call. Verify
// ownership and select its RTP stream under the same lock.
func (u *UA) SendDTMFFor(ctx context.Context, id int, keys string) error {
	u.mu.Lock()
	c := u.activeCall()
	if id != 0 && (c == nil || c.ID != id || len(u.calls) != 1) {
		u.mu.Unlock()
		return ErrNoCall
	}
	var s *media.Stream
	if c != nil {
		s = c.stream
	}
	u.mu.Unlock()
	if c == nil {
		return ErrNoCall
	}
	if s == nil {
		return errNoAudio
	}
	for i := 0; i < len(keys); i++ {
		if err := s.SendDTMF(keys[i]); err != nil {
			return err
		}
	}
	return nil
}

// toNetwork adds what every request over the SAs carries (RFC 3329 2.3.1).
func (u *UA) toNetwork(req *sip.Request, r *registration) {
	header(req, "Require", "sec-agree")
	header(req, "Proxy-Require", "sec-agree")
	for _, v := range r.sec.verify {
		header(req, "Security-Verify", v)
	}
	u.trailer(req)
}

// callContact is our Contact in calls: the protected server port and the
// MMTEL service.
func (u *UA) callContact(r *registration) *sip.ContactHeader {
	c := &sip.ContactHeader{Address: u.contactURI(r.sec.us), Params: sip.NewParams()}
	c.Params.Add("+g.3gpp.icsi-ref", mmtelRef)
	return c
}

// inDialog sends a request in c's dialog over the current SAs and waits
// for the final response.
func (u *UA) inDialog(ctx context.Context, c *call, method sip.RequestMethod, build func(*sip.Request)) (*sip.Response, error) {
	u.mu.Lock()
	r := u.reg
	if r == nil || r.sec == nil {
		u.mu.Unlock()
		return nil, ErrNotRegistered
	}
	req := c.dlg.Request(method)
	if method == sip.UPDATE {
		req.AppendHeader(u.callContact(r)) // a target refresh request (RFC 3311)
	}
	if build != nil {
		build(req)
	}
	u.toNetwork(req, r)
	ports, to := r.sec.ports(), netip.AddrPortFrom(r.pcscf, r.sec.server.portS)
	u.mu.Unlock()
	return u.transact(ctx, req, ports, to)
}

func timeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 64*sip.T1)
}

// Dial calls a number.
func (u *UA) Dial(ctx context.Context, number string) error {
	target, err := dialURI(number, u.domain)
	if err != nil {
		return err
	}
	conn, port, err := u.openRTP()
	if err != nil {
		return err
	}
	u.mu.Lock()
	r := u.reg
	if r == nil || r.sec == nil || !u.state.Registered {
		u.mu.Unlock()
		conn.Close()
		return ErrNotRegistered
	}
	if len(u.calls) > 0 {
		u.mu.Unlock()
		conn.Close()
		return ErrBusy
	}
	me := u.impu
	if len(r.impus) > 0 {
		if uri, err := parseURI(r.impus[0]); err == nil {
			me = uri
		}
	}
	u.callSeq++
	c := newCall(u.callSeq, false, Dialing, number)
	c.conn, c.port = conn, port
	c.dlg = sipnet.Dialog{CallID: randomHex(12), LocalURI: me, LocalTag: sip.GenerateTagN(16), RemoteURI: target, Target: target, Routes: r.preloaded()}
	c.local = media.Offer(u.st.Addr(), port, true, u.cfg.EVS)
	req := c.dlg.Request(sip.INVITE)
	c.inviteSeq = c.dlg.LocalSeq
	req.AppendHeader(u.callContact(r))
	header(req, "P-Preferred-Identity", "<"+me.String()+">")
	header(req, "P-Preferred-Service", mmtelService)
	header(req, "Accept-Contact", "*;+g.3gpp.icsi-ref="+mmtelRef)
	header(req, "Supported", "100rel, precondition, timer")
	header(req, "Allow", allowed)
	u.toNetwork(req, r)
	ct := sip.ContentTypeHeader("application/sdp")
	req.AppendHeader(&ct)
	req.SetBody(c.local.Bytes())
	ports, to := r.sec.ports(), netip.AddrPortFrom(r.pcscf, r.sec.server.portS)
	c.invite = req
	u.calls = append(u.calls, c)
	u.mu.Unlock()
	u.notify()

	tx, reset, err := u.begin(ctx, req, ports, to, sipnet.MaxUDP(u.st.MTU()))
	if err != nil {
		u.endCall(c)
		return fmt.Errorf("拨号：%w", err)
	}
	u.traceCall("→", req, req.Transport())
	u.mu.Lock()
	c.inviteTCP, c.reset = req.Transport() == "TCP", reset
	u.mu.Unlock()
	tx.OnRetransmission(func(res *sip.Response) {
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			go u.ack(c) // the 2xx came again: our ACK was lost (RFC 3261 13.2.2.4)
		}
	})
	u.log.Info("呼出", "id", c.ID)
	go u.outgoing(c, tx)
	return nil
}

// outgoing follows the responses to our INVITE.
func (u *UA) outgoing(c *call, tx sip.ClientTransaction) {
	defer tx.Terminate()
	heard := false
	for {
		select {
		case res := <-tx.Responses():
			heard = true
			u.inviteResponse(c, res)
		case <-tx.Done():
			for drained := false; !drained; {
				select {
				case res := <-tx.Responses():
					heard = true
					u.inviteResponse(c, res)
				default:
					drained = true
				}
			}
			u.mu.Lock()
			acked := c.acked
			u.mu.Unlock()
			if !heard {
				c.reset() // before endCall, or the next request may still go over it
			}
			if !acked {
				u.unansweredInvite(c, nil)
				u.log.Info("呼出没有接通", "err", tx.Err())
				u.endCall(c)
			}
			return
		case <-c.ended:
			return
		}
	}
}

func (u *UA) inviteResponse(c *call, res *sip.Response) {
	u.traceCall("←", res, res.Transport())
	code := res.StatusCode
	if code < 300 {
		c.heardOnce.Do(func() { close(c.heard) }) // a CANCEL may go now
	}
	if code == 100 {
		return
	}
	if code < 300 {
		u.mu.Lock()
		if code >= 200 || c.dlg.RemoteTag == "" {
			c.dlg.Answered(res)
		}
		u.mu.Unlock()
	}
	switch {
	case code < 200:
		if code == 180 || code == 183 {
			u.mu.Lock()
			dialing := c.State == Dialing
			c.ringing = code == 180 && sipnet.Value(res, "Reason") == ""
			u.mu.Unlock()
			if dialing {
				u.setState(c, Alerting)
			}
		}
		u.takeSDP(c, res)
		if n, ok := sipnet.RSeq(res); ok {
			u.mu.Lock()
			fresh := n > c.lastRSeq
			if fresh {
				c.lastRSeq = n
			}
			u.mu.Unlock()
			if fresh {
				go u.prack(c, n, c.inviteSeq)
			}
		}
	case code < 300:
		u.takeSDP(c, res)
		u.ack(c)
		u.mu.Lock()
		first, hungUp := !c.acked, c.cancelled
		c.acked = true
		u.mu.Unlock()
		if !first {
			return
		}
		u.activate(c)
		if hungUp {
			go u.bye(context.Background(), c) // answered as we hung up
			return
		}
		if secs, refresher := sipnet.SessionExpires(res); secs > 0 && refresher == "uac" {
			u.refreshSession(c, secs)
		}
	default:
		u.unansweredInvite(c, res)
		u.log.Info("呼出被拒", "status", code, "reason", res.Reason)
		u.endCall(c)
	}
}

// prack acknowledges a reliable provisional response to our INVITE with CSeq
// seq (RFC 3262).
func (u *UA) prack(c *call, n, seq uint32) {
	ctx, cancel := timeout()
	defer cancel()
	_, err := u.inDialog(ctx, c, sip.PRACK, func(req *sip.Request) {
		header(req, "RAck", fmt.Sprintf("%d %d INVITE", n, seq))
	})
	if err != nil {
		u.log.Warn("PRACK 没有回应", "err", err)
	}
}

// ack acknowledges a 2xx to our INVITE.
func (u *UA) ack(c *call) {
	u.ackSeq(c, c.inviteSeq)
}

// ackSeq acknowledges a 2xx for the INVITE with CSeq seq.
func (u *UA) ackSeq(c *call, seq uint32) {
	u.mu.Lock()
	r := u.reg
	if r == nil || r.sec == nil {
		u.mu.Unlock()
		return
	}
	req := c.dlg.RequestSeq(sip.ACK, seq)
	u.toNetwork(req, r)
	ports, to := r.sec.ports(), netip.AddrPortFrom(r.pcscf, r.sec.server.portS)
	u.mu.Unlock()
	req.SetBody(nil)
	ctx, cancel := timeout()
	defer cancel()
	if err := u.ep.Route(ctx, req, ports, to, sipnet.MaxUDP(u.st.MTU())); err != nil {
		u.log.Warn("发不出 ACK", "err", err)
		return
	}
	if _, err := u.ep.Send(req, func() error { return u.client.WriteRequest(req, prebuilt) }); err != nil {
		u.log.Warn("发不出 ACK", "err", err)
		return
	}
	u.traceCall("→", req, req.Transport())
}

// serially runs op, which sends re-INVITEs or answers, once those before it are
// done. A re-INVITE cannot be taken back and a second one must wait for it (RFC
// 3261 14.1), so op goes on to its end when the caller stops waiting; the
// call's state then follows what was agreed.
func (u *UA) serially(ctx context.Context, op func() error) error {
	select {
	case u.holding <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	result := make(chan error, 1)
	go func() {
		defer func() { <-u.holding }()
		result <- op()
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// reinviteOut offers the other side of c a hold or its end, and moves the media
// when it takes it. It runs within serially.
func (u *UA) reinviteOut(c *call, held bool) error {
	const maxGlareRetries = 2
	for attempt := 0; ; attempt++ {
		final, seq, err := u.sendReinvite(c, held)
		if err != nil {
			return err
		}
		code := final.StatusCode
		if code < 300 {
			u.reinvited(c, final, seq, held)
			return nil
		}
		if code == 491 && attempt < maxGlareRetries {
			select {
			case <-time.After(time.Duration(200+randUint32()%300) * time.Millisecond):
				continue
			case <-c.ended:
				return ErrNoCall
			}
		}
		if code == 481 || code == 408 {
			u.loseCall(c)
		}
		return fmt.Errorf("re-INVITE 被拒：%d %s", code, final.Reason)
	}
}

// sendReinvite sends one re-INVITE and waits for its final response, up to a
// transaction's time. With none the call is over (RFC 3261 14.1).
func (u *UA) sendReinvite(c *call, held bool) (final *sip.Response, seq uint32, err error) {
	u.mu.Lock()
	r := u.reg
	if !u.hasCall(c) {
		u.mu.Unlock()
		return nil, 0, ErrNoCall
	}
	if r == nil || r.sec == nil {
		u.mu.Unlock()
		return nil, 0, ErrNotRegistered
	}
	req := c.dlg.Request(sip.INVITE)
	seq = req.CSeq().SeqNo
	req.AppendHeader(u.callContact(r))
	header(req, "Supported", "100rel, precondition, timer")
	header(req, "Allow", allowed)
	u.toNetwork(req, r)
	// Not the offer of the try before: the other side may have changed the
	// session since, and what we answered took its version (RFC 3264 8).
	dir := ""
	if held {
		if c.stream != nil {
			c.stream.SetMuted(true) // at once, not when the other side agrees
		}
		dir = "sendonly"
		if c.remoteHeld {
			dir = "inactive"
		}
	}
	c.offer = c.local.Hold(dir)
	setSDP(req, c.offer)
	ports, to := r.sec.ports(), netip.AddrPortFrom(r.pcscf, r.sec.server.portS)
	u.mu.Unlock()
	defer func() {
		if final == nil || final.StatusCode >= 300 { // else hold clears it, with the new state
			u.mu.Lock()
			c.offer = nil
			u.mu.Unlock()
		}
	}()

	// Not ended with this function: the transaction outlives it, see linger.
	tx, reset, err := u.begin(context.Background(), req, ports, to, sipnet.MaxUDP(u.st.MTU()))
	if err != nil {
		return nil, 0, err
	}
	u.traceCall("→", req, req.Transport())
	tx.OnRetransmission(func(res *sip.Response) {
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			go u.ackSeq(c, seq) // our ACK was lost
		}
	})
	deadline := time.NewTimer(64 * sip.T1)
	defer deadline.Stop()
	heard, lastRSeq := false, uint32(0)
	for {
		select {
		case res := <-tx.Responses():
			heard = true
			u.traceCall("←", res, res.Transport())
			if res.StatusCode >= 200 {
				go linger(c, tx)
				return res, seq, nil
			}
			if n, ok := sipnet.RSeq(res); ok && n > lastRSeq {
				lastRSeq = n
				go u.prack(c, n, seq)
			}
			continue
		case <-c.ended:
			tx.Terminate()
			return nil, 0, ErrNoCall
		case <-tx.Done():
		case <-deadline.C:
		}
		err := cmp.Or(tx.Err(), sip.ErrTransactionTimeout)
		tx.Terminate()
		if !heard {
			reset()
		}
		u.loseCall(c)
		return nil, 0, fmt.Errorf("re-INVITE 没有回应：%w", err)
	}
}

// linger keeps the transaction of an answered re-INVITE for as long as its
// final response may come again, so that it is acknowledged each time.
func linger(c *call, tx sip.ClientTransaction) {
	defer tx.Terminate()
	for {
		select {
		case <-tx.Responses():
		case <-tx.Done():
			return
		case <-c.ended:
			return
		}
	}
}

// loseCall ends a call whose other side no longer answers for it. It still gets
// a BYE: it may be there, and count the call as going on.
func (u *UA) loseCall(c *call) {
	u.endCall(c)
	go u.bye(context.Background(), c)
}

// reinvited takes in the 2xx to our re-INVITE.
func (u *UA) reinvited(c *call, res *sip.Response, seq uint32, localHeld bool) {
	u.mu.Lock()
	c.dlg.Refreshed(res)
	c.local = c.offer
	u.mu.Unlock()
	u.ackSeq(c, seq)
	if secs, refresher := sipnet.SessionExpires(res); secs > 0 && refresher == "uac" {
		u.refreshSession(c, secs) // the network now leaves it to us
	}
	sdp := sdpBody(res)
	if len(sdp) == 0 {
		return
	}
	ans, err := media.ParseSDP(sdp, u.cfg.EVS)
	if err != nil || len(ans.Formats) == 0 {
		u.log.Warn("re-INVITE 应答的 SDP 用不了", "err", err)
		return
	}
	f := ans.Formats[0]
	u.mu.Lock()
	c.described(ans)
	c.remoteHeld = ans.Mute()
	f.Mute = localHeld || ans.Mute()
	u.mu.Unlock()
	u.startMedia(c, ans.RemoteRTP(), f)
}

// HoldCall puts call id on hold (held=true) or resumes it (held=false),
// holding any other active call first when resuming.
func (u *UA) HoldCall(ctx context.Context, id int, held bool) error {
	return u.serially(ctx, func() error {
		u.mu.Lock()
		c := u.callByID(id)
		u.mu.Unlock()
		if c == nil {
			return ErrNoCall
		}
		return u.hold(c, held)
	})
}

// hold is HoldCall within serially.
func (u *UA) hold(c *call, held bool) error {
	u.mu.Lock()
	if !u.hasCall(c) || (c.State != Active && c.State != Held) {
		u.mu.Unlock()
		return ErrNoCall
	}
	if held && c.localHeld && c.State == Held || !held && !c.localHeld && c.State == Active {
		u.mu.Unlock()
		return nil
	}
	var other *call
	if !held {
		for _, x := range u.calls {
			if x != c && x.State == Active {
				other = x
				break
			}
		}
	}
	u.mu.Unlock()

	if other != nil {
		if err := u.hold(other, true); errors.Is(err, ErrNoCall) {
			other = nil // gone meanwhile is as good as held
		} else if err != nil {
			return err
		}
	}
	err := u.offerHold(c, held)
	if err != nil && other != nil {
		u.takeBack(other)
	}
	return err
}

// takeBack resumes a call we put on hold for something that then failed, or
// whoever is on it would be left there. It does not need the caller any more,
// and ends by itself: a re-INVITE without an answer is over after 64*T1.
func (u *UA) takeBack(c *call) {
	if err := u.hold(c, false); err != nil && !errors.Is(err, ErrNoCall) {
		u.log.Warn("原来的通话没能恢复", "id", c.ID, "err", err)
	}
}

// offerHold has the other side of c agree to a hold or its end. The error is an
// ErrNoCall if the call turns out to be over.
func (u *UA) offerHold(c *call, held bool) error {
	u.mu.Lock()
	if !u.hasCall(c) || (c.State != Active && c.State != Held) {
		u.mu.Unlock()
		return ErrNoCall
	}
	u.mu.Unlock()

	err := u.reinviteOut(c, held)

	u.mu.Lock()
	c.offer = nil
	if !u.hasCall(c) {
		u.mu.Unlock()
		if err == nil || errors.Is(err, ErrNoCall) {
			return ErrNoCall
		}
		u.log.Warn("保持或恢复时发现通话已断", "id", c.ID, "err", err)
		return fmt.Errorf("%w：%w", ErrNoCall, err)
	}
	if err == nil {
		c.localHeld, c.State = held, Active
		if held {
			c.State = Held
		}
	}
	if c.stream != nil {
		// Whether it failed, or worked with no SDP in the answer to say so.
		c.format.Mute = c.localHeld || c.remoteHeld
		c.stream.SetMuted(c.format.Mute)
		if err == nil && !held {
			c.stream.Drain()
		}
	}
	u.mu.Unlock()
	if err != nil {
		return err
	}
	u.notify()
	return nil
}

// cancel withdraws our INVITE (RFC 3261 9.1), once something has come
// back for it.
func (u *UA) cancel(ctx context.Context, c *call) {
	select {
	case <-c.heard:
	case <-c.ended:
		return
	case <-ctx.Done():
		u.mu.Lock()
		reset := c.reset
		u.mu.Unlock()
		if reset != nil {
			reset()
		}
		return
	}
	u.mu.Lock()
	r := u.reg
	if r == nil || r.sec == nil {
		u.mu.Unlock()
		return
	}
	if c.acked {
		u.mu.Unlock()
		u.bye(ctx, c) // answered before the CANCEL could go
		return
	}
	c.cancelled = true
	inv := c.invite
	req := sipnet.NewRequest(sip.CANCEL, inv.Recipient, c.dlg.LocalURI, inv.To().Address, c.dlg.LocalTag, "", c.dlg.CallID, c.inviteSeq)
	req.PrependHeader(inv.Via().Clone())
	for _, h := range inv.GetHeaders("Route") {
		header(req, "Route", h.Value())
	}
	u.trailer(req)
	ports, to := r.sec.ports(), netip.AddrPortFrom(r.pcscf, r.sec.server.portS)
	maxUDP := sipnet.MaxUDP(u.st.MTU())
	if c.inviteTCP {
		maxUDP = 0 // the same way as the INVITE
	}
	u.mu.Unlock()
	req.SetBody(nil)
	tx, _, err := u.begin(ctx, req, ports, to, maxUDP)
	if err != nil {
		u.log.Warn("发不出 CANCEL", "err", err)
		return
	}
	u.traceCall("→", req, req.Transport())
	defer tx.Terminate()
	ended := c.ended
	for {
		select {
		case res := <-tx.Responses():
			u.traceCall("←", res, res.Transport())
			if !res.IsProvisional() {
				return
			}
		case <-tx.Done():
			return
		case <-ended:
			// The 487 to the INVITE came first: for the trace, wait a little for
			// the CANCEL's own answer.
			ended = nil
			var stop context.CancelFunc
			ctx, stop = context.WithTimeout(ctx, sip.T1)
			defer stop()
		case <-ctx.Done():
			return
		}
	}
}

// bye ends an answered call, waiting for the BYE's answer no longer than
// ctx allows (and at most a transaction's time).
func (u *UA) bye(ctx context.Context, c *call) {
	ctx, cancel := context.WithTimeout(ctx, 64*sip.T1)
	defer cancel()
	if _, err := u.inDialog(ctx, c, sip.BYE, nil); err != nil {
		u.log.Warn("BYE 没有回应", "err", err)
	}
	u.endCall(c)
}

// Hangup ends the active call (or the earliest call if none is active).
func (u *UA) Hangup(ctx context.Context) error {
	return u.HangupCall(ctx, 0)
}

// HangupCall ends only call id (or the active/earliest call when id is 0):
// CANCEL while ours rings, 603 to one ringing here, BYE once answered.
func (u *UA) HangupCall(ctx context.Context, id int) error {
	u.mu.Lock()
	var c *call
	if id != 0 {
		c = u.callByID(id)
	} else if c = u.activeCall(); c == nil {
		c = u.firstCall()
	}
	u.mu.Unlock()
	if c == nil {
		return ErrNoCall
	}
	return u.hangupCall(ctx, c)
}

func (u *UA) hangupCall(ctx context.Context, c *call) error {
	u.mu.Lock()
	incoming, state, acked := c.Incoming, c.State, c.acked
	u.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 64*sip.T1)
	defer cancel()
	switch {
	case incoming && (state == Incoming || state == Waiting):
		select {
		case <-c.decide: // an answer not yet taken gives way
		default:
		}
		select {
		case c.decide <- 603:
		default:
		}
		select {
		case <-c.ended:
		case <-c.active:
			u.bye(ctx, c) // it was answered as we declined
		case <-ctx.Done():
			u.endCall(c)
		}
		return nil
	case !incoming && !acked:
		u.cancel(ctx, c)
	default:
		u.bye(ctx, c)
	}
	select {
	case <-c.ended:
	case <-ctx.Done():
		u.endCall(c)
	}
	return nil
}

// Answer picks up the ringing call, holding any other active call.
func (u *UA) Answer(ctx context.Context) error {
	return u.AnswerCall(ctx, 0, true)
}

// AnswerCall picks up ringing call id (or the only ringing call when id is 0).
// If another call is active, holdOthers puts it on hold (resuming it if the
// ringing call ends before answering); otherwise the other call is hung up.
// Unanswered outgoing calls are always hung up.
func (u *UA) AnswerCall(ctx context.Context, id int, holdOthers bool) error {
	return u.serially(ctx, func() error { return u.answerCall(ctx, id, holdOthers) })
}

// answerCall is AnswerCall within serially. ctx only says whether whoever
// answered still waits.
func (u *UA) answerCall(ctx context.Context, id int, holdOthers bool) error {
	u.mu.Lock()
	var c, other *call
	if id != 0 {
		c = u.callByID(id)
		if c != nil && c.State != Incoming && c.State != Waiting {
			c = nil
		}
	} else {
		c = u.ringingCall()
	}
	if c == nil {
		u.mu.Unlock()
		return ErrNoCall
	}
	var state CallState
	for _, x := range u.calls {
		if x != c {
			other, state = x, x.State
			break
		}
	}
	u.mu.Unlock()

	var held *call // by us, for this
	switch {
	case other == nil:
	case state == Active && holdOthers:
		if err := u.hold(other, true); err == nil {
			held = other
		} else if !errors.Is(err, ErrNoCall) {
			return err
		}
	case state != Held || !holdOthers:
		if err := u.hangupCall(context.Background(), other); err != nil {
			return err
		}
	}
	back := func(err error) error {
		if held != nil {
			u.takeBack(held)
		}
		return err
	}

	select {
	case <-c.ended:
		return back(errors.New("来电已经结束"))
	default:
	}
	if err := ctx.Err(); err != nil {
		return back(err) // holding took too long: do not connect a caller to no one
	}
	select {
	case c.decide <- 200:
	default:
	}
	select {
	case <-c.active:
		return nil
	case <-c.ended:
		return back(errors.New("来电已经结束"))
	}
}

func setSDP(m sip.Message, s *media.SDP) {
	ct := sip.ContentTypeHeader("application/sdp")
	m.AppendHeader(&ct)
	m.SetBody(s.Bytes())
}

// handleInvite takes a call to us, or a re-INVITE in our call.
func (u *UA) handleInvite(req *sip.Request, tx sip.ServerTransaction) {
	reject := func(code int, reason string) {
		tx.Respond(sip.NewResponseFromRequest(req, code, reason, nil))
	}
	if to := req.To(); to != nil {
		if _, ok := to.Params.Get("tag"); ok {
			u.reinvite(req, tx)
			return
		}
	}
	u.mu.Lock()
	busy := len(u.calls) >= 2 || u.ringingCall() != nil
	registered := u.reg != nil && u.reg.sec != nil && u.state.Registered
	u.mu.Unlock()
	sdp := sdpBody(req)
	switch {
	case !registered:
		reject(480, "Temporarily Unavailable")
		return
	case busy:
		reject(486, "Busy Here")
		return
	case len(sdp) == 0:
		u.log.Warn("来电没有 SDP，回 488")
		reject(488, "Not Acceptable Here")
		return
	}
	offer, err := media.ParseSDP(sdp, u.cfg.EVS)
	if err != nil {
		u.log.Warn("来电的 SDP 用不了，回 488", "err", err)
		reject(488, "Not Acceptable Here")
		return
	}
	conn, port, err := u.openRTP()
	if err != nil {
		u.log.Warn("通话声音的端口打不开，来电回 500", "err", err)
		reject(500, "Server Internal Error")
		return
	}
	if !sipnet.Uses(req, "precondition") || !sipnet.Uses(req, "100rel") {
		offer.Precondition = false // whatever its SDP says (TS 24.229 5.1.4.1, RFC 3312 11)
	}
	answer, f, err := media.Answer(offer, u.st.Addr(), port)
	if err != nil {
		conn.Close()
		u.log.Warn("来电的 SDP 用不了，回 488", "err", err)
		reject(488, "Not Acceptable Here")
		return
	}

	u.mu.Lock()
	r := u.reg
	if len(u.calls) >= 2 || u.ringingCall() != nil || r == nil || r.sec == nil {
		u.mu.Unlock()
		conn.Close()
		reject(486, "Busy Here")
		return
	}
	state := Incoming
	if len(u.calls) > 0 {
		state = Waiting
	}
	u.callSeq++
	c := newCall(u.callSeq, true, state, callerNumber(req))
	c.dlg = sipnet.UASDialog(req, sip.GenerateTagN(8)) // short for the 183, 45 random bits
	c.conn, c.port, c.local, c.remote, c.format = conn, port, answer, offer.RemoteRTP(), f
	c.described(offer)
	if offer.Ready() {
		c.qosReady()
	}
	contact := u.callContact(r)
	u.calls = append(u.calls, c)
	u.mu.Unlock()
	u.notify()
	u.log.Info("来电", "id", c.ID)
	u.ring(c, req, tx, offer, contact)
}

// ring answers an INVITE to us as TS 24.229 has it: with preconditions a
// reliable 183 with our SDP, wait for the caller's resources, then 180;
// then 200 or 603 as the user decides. A CANCEL ends it with 487. A caller
// that does not say its resources are up is not waited for long: a phone that
// never rings is worse than one that rings a little early.
func (u *UA) ring(c *call, req *sip.Request, tx sip.ServerTransaction, offer *media.SDP, contact *sip.ContactHeader) {
	cancelled := make(chan struct{})
	var once sync.Once
	if !tx.OnCancel(func(cancel *sip.Request) {
		u.traceCall("←", cancel, cancel.Transport())
		u.trace("· sipgo 对 CANCEL 回 200，对 INVITE 回 487")
		once.Do(func() { close(cancelled) })
	}) {
		u.trace("· 来电还没处理就取消了")
		u.endCall(c)
		return
	}
	response := func(code int, reason string) *sip.Response {
		res := sip.NewResponseFromRequest(req, code, reason, nil)
		if to := res.To(); to != nil {
			to.Params.Add("tag", c.dlg.LocalTag)
		}
		res.AppendHeader(contact)
		if code == 183 {
			header(res, "Allow", allowedShort) // the caller may look for UPDATE here (RFC 3311 4)
		} else {
			header(res, "Allow", allowed)
		}
		return res
	}
	stop := func() bool {
		select {
		case <-cancelled:
		case <-c.ended:
		default:
			return false
		}
		return true
	}

	decline := func() {
		tx.Respond(response(603, "Decline"))
		u.endCall(c)
	}

	tx.Respond(sip.NewResponseFromRequest(req, 100, "Trying", nil))
	decided := 0
	if offer.Precondition {
		res := response(183, "Session Progress")
		sipnet.Require(res, "precondition")
		u.mu.Lock()
		setSDP(res, c.local)
		u.mu.Unlock()
		if !c.rel.Send(tx, res, u.stopRinging(c, cancelled)) {
			u.giveUp(c, tx, response, cancelled, "183 没等到 PRACK")
			return
		}
		u.mu.Lock()
		c.sentSDP = true
		u.mu.Unlock()
		deadline := time.NewTimer(8 * sip.T1)
		defer deadline.Stop()
	resources:
		for {
			select {
			case <-c.qos:
				break resources
			case decided = <-c.decide:
				if decided != 200 {
					decline() // at once, not after the caller's resources
					return
				}
				// Answered early: the 200 goes once the resources are up.
			case <-cancelled:
				break resources
			case <-c.ended:
				break resources
			case <-deadline.C:
				u.log.Warn("来电方的资源一直没说就绪，先响铃")
				break resources
			}
		}
		if stop() {
			u.giveUp(c, tx, response, cancelled, "")
			return
		}
	}
	ringing := response(180, "Ringing")
	u.mu.Lock()
	waiting := c.State == Waiting
	u.mu.Unlock()
	if waiting {
		header(ringing, "Alert-Info", "<urn:alert:service:call-waiting>")
	}
	if sipnet.HasOption(req, "Require", "100rel") {
		go c.rel.Start(tx, ringing)(u.stopRinging(c, cancelled)) // it goes now, before any 200
	} else {
		tx.Respond(ringing)
	}

	if decided == 200 {
		select {
		case decided = <-c.decide: // hung up since answering early
		default:
		}
	}
	if decided == 0 {
		select {
		case decided = <-c.decide:
		case <-cancelled:
			u.endCall(c) // sipgo answered the CANCEL and the INVITE with 487
			return
		case <-c.ended:
			u.giveUp(c, tx, response, cancelled, "")
			return
		}
	}
	if decided != 200 {
		decline()
		return
	}
	res := response(200, "OK")
	header(res, "Supported", "100rel, precondition, timer")
	u.mu.Lock()
	if !c.sentSDP {
		setSDP(res, c.local)
	}
	u.mu.Unlock()
	secs, refresher := sipnet.SessionExpires(req)
	if secs > 0 {
		if refresher != "uas" {
			refresher = "uac"
		}
		header(res, "Session-Expires", strconv.Itoa(secs)+";refresher="+refresher)
		sipnet.Require(res, "timer")
	}
	untilACK, err := u.sendOK(c, tx, res, false)
	if err != nil {
		u.log.Warn("接听的 200 发不出去", "err", err)
		u.endCall(c)
		return
	}
	u.mu.Lock()
	c.answered = true
	remote, f := c.remote, c.format
	u.mu.Unlock()
	u.startMedia(c, remote, f)
	u.activate(c)
	if secs > 0 && refresher == "uas" {
		u.refreshSession(c, secs)
	}
	untilACK()
}

// sendOK sends a 2xx to an INVITE and, as the transaction no longer does
// (RFC 6026), has untilACK resend it from T1 doubling to T2 until the ACK
// comes. With no ACK in 64*T1 the call ends with a BYE (RFC 3261 13.3.1.4).
// The INVITE's handler calls untilACK before it returns: over TCP sipgo ends
// the transaction then, and every 200 after that comes back as an error.
// offered says that the 2xx carries our offer.
func (u *UA) sendOK(c *call, tx sip.ServerTransaction, res *sip.Response, offered bool) (untilACK func(), err error) {
	seq := res.CSeq().SeqNo
	ack := &pendingACK{came: make(chan struct{}), offered: offered}
	u.mu.Lock()
	if c.acks == nil {
		c.acks = map[uint32]*pendingACK{}
	}
	c.acks[seq] = ack // before the 2xx goes, so an early ACK is not lost
	u.mu.Unlock()
	if err := tx.Respond(res); err != nil {
		u.forgetACK(c, seq)
		return nil, err
	}
	return func() {
		defer u.forgetACK(c, seq)
		interval := sip.T1
		resend := time.NewTimer(interval)
		defer resend.Stop()
		deadline := time.NewTimer(64 * sip.T1)
		defer deadline.Stop()
		for {
			select {
			case <-ack.came:
				return
			case req := <-tx.Acks():
				// It has the INVITE's branch, against RFC 3261 13.2.2.4, so sipgo
				// takes it for the ACK of a refusal.
				u.traceCall("←", req, req.Transport())
				u.handleAck(req, nil)
			case <-c.ended:
				return
			case <-resend.C:
				tx.Respond(res)
				interval = min(2*interval, sip.T2)
				resend.Reset(interval)
			case <-deadline.C:
				u.log.Warn("接听的 200 没等到 ACK，挂断")
				u.bye(context.Background(), c)
				return
			}
		}
	}, nil
}

func (u *UA) forgetACK(c *call, seq uint32) {
	u.mu.Lock()
	delete(c.acks, seq)
	u.mu.Unlock()
}

// handleAck takes the ACK of a 2xx we sent. It carries the answer when the
// 2xx carried our offer.
func (u *UA) handleAck(req *sip.Request, _ sip.ServerTransaction) {
	u.mu.Lock()
	c := u.callFor(req)
	answers := false
	if c != nil && req.CSeq() != nil {
		if ack := c.acks[req.CSeq().SeqNo]; ack != nil {
			close(ack.came)
			delete(c.acks, req.CSeq().SeqNo)
			answers = ack.offered
		}
	}
	u.mu.Unlock()
	if answers {
		u.takeSDP(c, req)
	}
}

// giveUp ends a call to us that was not answered; why is for the log when
// neither side ended it.
func (u *UA) giveUp(c *call, tx sip.ServerTransaction, response func(int, string) *sip.Response, cancelled chan struct{}, why string) {
	select {
	case <-cancelled:
	default:
		select {
		case <-c.ended:
		default:
			u.log.Warn("来电没接成，回 480", "reason", why)
		}
		tx.Respond(response(480, "Temporarily Unavailable"))
	}
	u.endCall(c)
}

// stopRinging closes once a call to us is cancelled, ended or answered.
func (u *UA) stopRinging(c *call, cancelled <-chan struct{}) <-chan struct{} {
	stop := make(chan struct{})
	go func() {
		select {
		case <-cancelled:
		case <-c.ended:
		case <-c.active:
		}
		close(stop)
	}()
	return stop
}

// handlePrack takes the PRACK of one of our reliable provisional
// responses. It may carry a new offer (RFC 3262 5), such as the caller's
// resources coming up.
func (u *UA) handlePrack(req *sip.Request, tx sip.ServerTransaction) {
	u.mu.Lock()
	c := u.callFor(req)
	u.mu.Unlock()
	var release func()
	ok := c != nil
	if ok {
		release, ok = c.rel.PRACK(req)
	}
	if !ok {
		tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		return
	}
	defer release()
	res, ready := sip.NewResponseFromRequest(req, 200, "OK", nil), false
	if len(req.Body()) > 0 {
		if res, ready, ok = u.offerAnswer(c, req); !ok {
			res = sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil)
		}
	}
	tx.Respond(res)
	if ready {
		c.qosReady()
	}
}

// handleUpdate takes an UPDATE (RFC 3311): a new offer, such as the other
// side's resources coming up, or a session refresh.
func (u *UA) handleUpdate(req *sip.Request, tx sip.ServerTransaction) {
	u.mu.Lock()
	c := u.callFor(req)
	glare := c != nil && c.offer != nil && len(req.Body()) > 0
	u.mu.Unlock()
	if c == nil {
		tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		return
	}
	if glare { // two offers at once (RFC 3311 5.2)
		tx.Respond(sip.NewResponseFromRequest(req, 491, "Request Pending", nil))
		return
	}
	res, ready, ok := u.offerAnswer(c, req)
	if !ok {
		tx.Respond(sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil))
		return
	}
	u.targetRefreshed(c, req)
	tx.Respond(res)
	if ready {
		c.qosReady() // not before the answer went: the 180 is next
	}
}

// reinvite takes a re-INVITE in our call: a new offer or a session
// refresh.
func (u *UA) reinvite(req *sip.Request, tx sip.ServerTransaction) {
	u.mu.Lock()
	c := u.callFor(req)
	glare := c != nil && c.offer != nil
	u.mu.Unlock()
	if c == nil {
		tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		return
	}
	if glare { // both sides asked at once (RFC 3261 14.2)
		tx.Respond(sip.NewResponseFromRequest(req, 491, "Request Pending", nil))
		return
	}
	res, _, ok := u.offerAnswer(c, req)
	if !ok {
		tx.Respond(sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil))
		return
	}
	u.targetRefreshed(c, req)
	offered := len(res.Body()) == 0
	if offered {
		// An offerless re-INVITE gets our offer: the call as it is, preserving
		// local hold if we put it on hold.
		u.mu.Lock()
		c.local = c.local.Renew()
		if c.localHeld {
			if c.remoteHeld {
				c.local.Direction = "inactive"
			} else {
				c.local.Direction = "sendonly"
			}
		}
		setSDP(res, c.local)
		u.mu.Unlock()
	}
	untilACK, err := u.sendOK(c, tx, res, offered)
	if err != nil {
		u.log.Warn("回 re-INVITE 的 200 发不出去", "err", err)
		return
	}
	untilACK()
}

// offerAnswer builds the 200 to a PRACK, UPDATE or re-INVITE: our answer if
// it carries an offer, and its Session-Expires back. ready reports an offer
// that says the other side's resources are up.
func (u *UA) offerAnswer(c *call, req *sip.Request) (res *sip.Response, ready, ok bool) {
	res = sip.NewResponseFromRequest(req, 200, "OK", nil)
	u.mu.Lock()
	if r := u.reg; r != nil && r.sec != nil && req.Method != sip.PRACK {
		res.AppendHeader(u.callContact(r)) // the answer to a target refresh (RFC 3261 12.2.2)
	}
	u.mu.Unlock()
	if secs, refresher := sipnet.SessionExpires(req); secs > 0 {
		if refresher == "" {
			refresher = "uac"
		}
		header(res, "Session-Expires", strconv.Itoa(secs)+";refresher="+refresher)
		sipnet.Require(res, "timer")
	}
	sdp := sdpBody(req)
	if len(sdp) == 0 {
		return res, false, true
	}
	offer, err := media.ParseSDP(sdp, u.cfg.EVS)
	if err != nil {
		u.log.Warn("对方改通话的 SDP 用不了，回 488", "method", string(req.Method), "err", err)
		return nil, false, false
	}
	u.mu.Lock()
	answer, f, err := media.Answer(offer, u.st.Addr(), c.port)
	if err != nil {
		u.mu.Unlock()
		u.log.Warn("对方改通话的 SDP 用不了，回 488", "method", string(req.Method), "err", err)
		return nil, false, false
	}
	if answer.Precondition && sipnet.Uses(req, "precondition") {
		sipnet.Require(res, "precondition")
	}
	answer.Follow(c.local)
	c.described(offer)
	c.remoteHeld = offer.Mute()
	if c.localHeld {
		if offer.Mute() {
			answer.Direction = "inactive"
		} else {
			answer.Direction = "sendonly"
		}
		f.Mute = true
	}
	c.local = answer
	setSDP(res, answer)
	u.mu.Unlock()
	u.startMedia(c, offer.RemoteRTP(), f)
	return res, offer.Ready(), true
}

// handleBye ends the call at the other side's request.
func (u *UA) handleBye(req *sip.Request, tx sip.ServerTransaction) {
	u.mu.Lock()
	c := u.callFor(req)
	u.mu.Unlock()
	if c == nil {
		tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		return
	}
	tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	u.endCall(c)
}

// targetRefreshed takes in what an UPDATE or re-INVITE that we answer with 200
// changes besides the media: where the other side is now, and that the session
// is ours to refresh from now on.
func (u *UA) targetRefreshed(c *call, req *sip.Request) {
	u.mu.Lock()
	// Another branch of our own INVITE may ask too, before one of them answers.
	if from := req.From(); from != nil {
		if tag, _ := from.Params.Get("tag"); tag == c.dlg.RemoteTag {
			c.dlg.Refreshed(req)
		}
	}
	up := c.State == Active || c.State == Held // before that the INVITE's 200 decides
	u.mu.Unlock()
	if secs, refresher := sipnet.SessionExpires(req); up && secs > 0 && refresher == "uas" {
		u.refreshSession(c, secs)
	}
}

// refreshSession starts keepSession, or has the one that runs keep to a new
// interval.
func (u *UA) refreshSession(c *call, secs int) {
	every := halfSession(secs)
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case c.refresh == nil:
		c.refresh = time.NewTicker(every)
		go u.keepSession(c, c.refresh)
	case c.refreshIn != secs:
		c.refresh.Reset(every)
	}
	c.refreshIn = secs
}

func halfSession(secs int) time.Duration { return time.Duration(secs) * time.Second / 2 }

// keepSession keeps the session alive by UPDATE every half interval when
// we are the refresher (RFC 4028). Whoever sends the UPDATE is its "uac": that
// is how it says that this stays so, whichever side the call came from.
func (u *UA) keepSession(c *call, t *time.Ticker) {
	defer t.Stop()
	for {
		select {
		case <-c.ended:
			return
		case <-t.C:
		}
		ctx, cancel := timeout()
		res, err := u.inDialog(ctx, c, sip.UPDATE, func(req *sip.Request) {
			header(req, "Session-Expires", strconv.Itoa(max(c.refreshIn, c.minSE))+";refresher=uac")
			if c.minSE > 0 {
				header(req, "Min-SE", strconv.Itoa(c.minSE))
			}
			header(req, "Supported", "timer")
		})
		cancel()
		if err != nil || res.StatusCode == 481 || res.StatusCode == 408 {
			u.log.Warn("会话刷新失败，挂断", "err", err)
			u.bye(context.Background(), c)
			return
		}
		if !u.refreshed(c, t, res) {
			return
		}
	}
}

// refreshed takes in the answer to our refresh, and sets t to when the next is
// due. It reports false when the other side sees to that from now on.
func (u *UA) refreshed(c *call, t *time.Ticker, res *sip.Response) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if res.StatusCode >= 300 {
		// The session goes on, but still ends when it would have. That is half
		// an interval away: time for three more tries.
		t.Reset(halfSession(c.refreshIn) / 4)
		if res.StatusCode == 422 { // too short for someone on the way (RFC 4028 7.3)
			v, _, _ := strings.Cut(sipnet.Value(res, "Min-SE"), ";")
			n, _ := sipnet.Uint(v, 31)
			c.minSE = max(c.minSE, int(n))
		}
		u.log.Warn("会话刷新被拒，稍后再试", "status", res.StatusCode, "reason", res.Reason)
		return true
	}
	secs, refresher := sipnet.SessionExpires(res)
	if secs > 0 && refresher == "uas" {
		c.refresh = nil
		return false
	}
	if secs > 0 { // else the network keeps no timer, and going on does no harm
		c.refreshIn = secs
	}
	t.Reset(halfSession(c.refreshIn))
	return true
}

// dropCall ends all calls as the UA stops.
func (u *UA) dropCall() {
	u.mu.Lock()
	u.stopping = true
	calls := slices.Clone(u.calls)
	u.mu.Unlock()
	if len(calls) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, c := range calls {
		u.hangupCall(ctx, c)
		u.endCall(c)
	}
}
