// Package simims is a stand-in for an operator's IMS core: one P-CSCF and
// S-CSCF that does IMS-AKA, IPsec sec-agree, registration, reg-event, calls
// and SMS to the phone, for tests and the simulated modems.
package simims

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// Config sets up the core. Zero fields take the defaults noted. SIP timers
// are sipgo's, set for the whole program with sip.SetTimers.
type Config struct {
	PCSCF        netip.Addr    // fd8a:1::1
	PortC, PortS uint16        // 5100, 5102; further sets of SAs take client ports after port-s
	Expires      int           // registration lifetime given out, 600000 s
	AutoAnswer   time.Duration // outgoing calls are answered after this, 2 s
	// SessionExpires is the session timer of calls (RFC 4028), with the
	// caller refreshing; 0 for none.
	SessionExpires int
	// DropACKs is how many ACKs to the UE's 2xx answers are not sent, and
	// IgnoreACKs how many ACKs from the UE are taken as lost, to test
	// resending on both sides.
	DropACKs   int
	IgnoreACKs int
	// SlowReinvite is how long the UE's re-INVITEs wait for their answer.
	SlowReinvite time.Duration
	// RefuseReinvite, when set, gives the status code that refuses a re-INVITE
	// of the UE, 0 to take it.
	RefuseReinvite func(req *sip.Request) int
	// AnswerUpdate, when set, gets the answer to an UPDATE of the UE before it
	// goes, and gives the one to send.
	AnswerUpdate func(req *sip.Request, res *sip.Response) *sip.Response
	// How callers to the UE use preconditions. By default they say that their
	// resources are up in an UPDATE, and only when the 183 asks them to: it
	// requires the precondition tag and wants a confirmation (TS 24.229
	// 5.1.3.1, 6.1.3). With QoSUp the INVITE says they are up, with HoldQoS
	// they never come up, with QoSInPRACK the PRACK says they did, and with
	// UntaggedQoS preconditions stand in the SDP but the INVITE has no tag for
	// them.
	QoSUp       bool
	HoldQoS     bool
	QoSInPRACK  bool
	UntaggedQoS bool
	SameBranch  bool   // its ACK of the UE's 200 has the INVITE's branch, as no ACK of a 2xx should
	ACKOffer    bool   // and its SDP once more, narrowband first
	NoPRACK     bool   // the UE's 183 never gets its PRACK, as if it were lost
	VideoCall   bool   // callers to the UE offer video before the audio
	Need100rel  bool   // callers to the UE require 100rel, not only support it
	ModeSet     string // the modes callers to the UE allow, all when empty

	NoQOP    bool // challenges offer no qop
	NoOpaque bool // challenges have no opaque
	NullEnc  bool // of what the UE offers the first algorithms are taken, not the first that encrypt
	Reauth   bool // every REGISTER but a deregistration is challenged, refreshes too
	// ReportExpires, when set, is the time left that NOTIFYs give a
	// registration, whatever its 200 said.
	ReportExpires int
	// RefuseResubscribe answers a refresh of the reg-event subscription
	// with 403 and still sends NOTIFYs in its dialog.
	RefuseResubscribe bool
	// SubscribeExpires is the lifetime of reg-event subscriptions, by
	// default as long as a registration's.
	SubscribeExpires int
	// SAGrace is how much longer than the registration SAs last, by default
	// 30 s (TS 24.229 5.2.2.2).
	SAGrace time.Duration
	// FirstNotify, when set, decides the NOTIFY that follows the nth
	// SUBSCRIBE of a UE (from 1).
	FirstNotify func(n int) Notify
	// Rport has the P-CSCF use rport (RFC 3581): it answers the UE's UDP
	// requests at the port they came from, and wants the same for its own. By
	// default answers go from port-c to the port in the Via, the UE's
	// protected server port (TS 33.203 7.1).
	Rport bool
	// LongUDP sends the UE requests over UDP however long they are, and
	// makes the NOTIFYs too long for one packet.
	LongUDP bool
	TCP     bool // the UE gets every request over TCP
	// NoAsserted leaves P-Asserted-Identity out of MESSAGEs to the UE: From
	// names the gateway.
	NoAsserted bool
	// Bindings, when set, writes the Contact values of the 200 to a REGISTER,
	// given the UE's own binding and its lifetime.
	Bindings func(contact string, expires int) []string
	// Submitted, when set, gets the TPDU of each short message a UE sent and
	// the service centre took, before the UE hears of it.
	Submitted func(number string, tpdu []byte)
	Log       *slog.Logger
}

// Notify is the NOTIFY that follows a SUBSCRIBE.
type Notify struct {
	State string // Subscription-State, by default active
	Event string // ends the registration as well, with this event of its contact (RFC 3680)
	After int    // with Event: the contact's retry-after, unless 0
	Early bool   // comes, and is answered, before the answer to the SUBSCRIBE
}

const sipPort = 5060

// Core is the simulated network side.
type Core struct {
	cfg    Config
	st     *imsnet.Stack
	ua     *sipgo.UserAgent
	ep     *sipnet.Endpoint
	client *sipgo.Client
	log    *slog.Logger

	mu        sync.Mutex
	subs      map[string]*subscriber // by IMSI
	reject    int                    // status code every REGISTER gets, or 0
	rejectFor time.Duration          // its Retry-After, or 0
	rejectSay string                 // its reason phrase, or empty for the usual one
	slow      time.Duration          // how long the 200 to a REGISTER is held back
	dropped   int                    // ACKs not sent, of cfg.DropACKs
	ignored   int                    // ACKs taken as lost, of cfg.IgnoreACKs
	sets      uint16                 // sets of SAs made so far
	smsRef    byte                   // the last RP message reference used
	onSubmit  func(number string, s Submission) Outcome

	evs  atomic.Int32 // an EVSUse
	line atomic.Int32 // a LineUse

	wrapWaiting  bool
	challengeEnd bool
}

// New starts the core on link.
func New(cfg Config, link imsnet.PacketLink) (*Core, error) {
	if !cfg.PCSCF.IsValid() {
		cfg.PCSCF = netip.MustParseAddr("fd8a:1::1")
	}
	if cfg.PortC == 0 {
		cfg.PortC = 5100
	}
	if cfg.PortS == 0 {
		cfg.PortS = 5102
	}
	if cfg.Expires <= 0 {
		cfg.Expires = 600000
	}
	if cfg.SAGrace <= 0 {
		cfg.SAGrace = 30 * time.Second
	}
	if cfg.AutoAnswer <= 0 {
		cfg.AutoAnswer = 2 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	st, err := imsnet.New(link, imsnet.Config{Addr: cfg.PCSCF, MTU: 1400})
	if err != nil {
		return nil, err
	}
	c := &Core{cfg: cfg, st: st, log: cfg.Log, subs: make(map[string]*subscriber)}
	if err := c.start(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Core) start() error {
	var err error
	if c.ua, c.ep, err = sipnet.New(c.st, c.cfg.PCSCF, c.read, sipgo.WithUserAgent("simims")); err != nil {
		return err
	}
	for _, p := range []uint16{sipPort, c.cfg.PortS} {
		if err := c.ep.Listen(p); err != nil {
			return err
		}
	}
	if !c.cfg.Rport {
		c.ep.Divert(c.cfg.PortS, func(b []byte, to netip.AddrPort) (uint16, netip.AddrPort) {
			if m, err := sip.ParseMessage(b); err == nil && m.CSeq() != nil && m.CSeq().MethodName == sip.REGISTER {
				if port, ok := c.registerPort(to.Addr()); ok {
					return port, to
				}
			}
			return c.clientPort(to.Addr()), to
		})
	}
	if c.client, err = sipgo.NewClient(c.ua); err != nil {
		return err
	}
	srv, err := sipgo.NewServer(c.ua)
	if err != nil {
		return err
	}
	srv.OnRegister(c.register)
	srv.OnSubscribe(c.subscribe)
	srv.OnMessage(c.onMessage)
	srv.OnInvite(c.onInvite)
	srv.OnAck(c.onAck)
	srv.OnPrack(c.onPrack)
	srv.OnUpdate(c.onUpdate)
	srv.OnBye(c.onBye)
	srv.OnCancel(func(req *sip.Request, tx sip.ServerTransaction) {
		if tx != nil {
			c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
		}
	})
	srv.OnNoRoute(func(req *sip.Request, tx sip.ServerTransaction) {
		if tx != nil && !req.IsAck() {
			c.respond(req, tx, 501, "Not Implemented")
		}
	})
	return nil
}

// newPort is the protected client port of the next set of SAs: each has its
// own (TS 33.203 7.4), and none comes twice, as TCP may still know the last
// connection from it. c.mu is held.
func (c *Core) newPort() uint16 {
	port := c.cfg.PortC
	if c.sets > 0 {
		port = max(c.cfg.PortC, c.cfg.PortS) + c.sets
	}
	c.sets++
	return port
}

// clientPort is the one of the SAs in use with the UE at addr, or of those
// being set up when there are none.
func (c *Core) clientPort(addr netip.Addr) uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	port := c.cfg.PortC
	for _, s := range c.subs {
		if s.current != nil && s.current.ue == addr {
			// Until they are about to expire (TS 24.229 5.2.2.2).
			if s.old != nil && !s.moved && time.Until(s.saEnd) >= 64*sip.T1 {
				return s.old.portC
			}
			return s.current.portC
		}
		if s.pending != nil && s.pending.sas.ue == addr {
			port = s.pending.sas.portC
		}
	}
	return port
}

// registerPort is the client port of the SAs that the last REGISTER of the UE
// at addr came over: its answer goes over the same ones, also when nothing
// else goes over them yet (TS 33.203 7.4.2a).
func (c *Core) registerPort(addr netip.Addr) (uint16, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.subs {
		sets := []*saSet{s.current, s.old}
		if s.pending != nil {
			sets = append(sets, s.pending.sas)
		}
		for _, set := range sets {
			if set != nil && set.ue == addr && set.mech.portC == s.from {
				return set.portC, true
			}
		}
	}
	return 0, false
}

// read is the core's read filter. What the UE sends over new SAs after their
// 200 is what makes the core use them too (TS 33.203 7.4.2a). Without Rport
// it is also a P-CSCF that goes by 7.1 alone: it does not look at rport in
// the UE's requests, and takes answers over UDP at port-s only.
func (c *Core) read(info sip.TransportReadProps, data []byte) ([]byte, error) {
	if from, err := netip.ParseAddrPort(info.RemoteAddr.String()); err == nil {
		c.mu.Lock()
		for _, s := range c.subs {
			if s.old != nil && s.current.ue == from.Addr() && s.current.mech.portC == from.Port() {
				s.moved = true
			}
		}
		c.mu.Unlock()
	}
	a, ok := info.LocalAddr.(*net.UDPAddr)
	switch {
	case !ok || c.cfg.Rport:
	case a.Port == int(c.cfg.PortS):
		data = bytes.Replace(data, []byte(";rport"), nil, 1)
	case a.Port != sipPort && bytes.HasPrefix(data, []byte("SIP/2.0 ")):
		return nil, nil
	}
	return data, nil
}

// route makes req leave from port-c for the UE's protected server port. Its
// Via names port-s, where the UE's answers over UDP must go (TS 33.203 7.1)
// unless there is an rport.
func (c *Core) route(ctx context.Context, req *sip.Request, ue netip.AddrPort) error {
	if req.Via() == nil {
		via := &sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Params: sip.NewParams()}
		via.Params.Add("branch", sip.GenerateBranch())
		if c.cfg.Rport {
			via.Params.Add("rport", "")
		}
		req.PrependHeader(via)
	}
	maxUDP := sipnet.MaxUDP(1400)
	if c.cfg.LongUDP {
		maxUDP = 65000
	}
	if c.cfg.TCP {
		maxUDP = 0
	}
	portC := c.clientPort(ue.Addr())
	return c.ep.Route(ctx, req, sipnet.Ports{UDP: portC, TCP: portC, Via: c.cfg.PortS}, ue, maxUDP)
}

// Close stops the core and its network.
func (c *Core) Close() error {
	if c.ep != nil {
		c.ep.Close()
	}
	if c.ua != nil {
		c.ua.Close()
	}
	return c.st.Close()
}

func random32() uint32 {
	var b [4]byte
	rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

func domain(imsi string) string {
	if len(imsi) < 5 {
		return ""
	}
	mcc, _ := strconv.Atoi(imsi[:3])
	mnc, _ := strconv.Atoi(imsi[3:5])
	return fmt.Sprintf("ims.mnc%03d.mcc%03d.3gppnetwork.org", mnc, mcc)
}

// protected: the SADB drops plain packets to the protected ports, so
// anything that arrived on one came over IPsec.
func protected(tx sip.ServerTransaction) bool { return sipnet.LocalPort(tx) != sipPort }

func (c *Core) byNumber(number string) *subscriber {
	for _, s := range c.subs {
		if s.number == number {
			return s
		}
	}
	return nil
}

// AddSubscriber adds a SIM the core knows.
func (c *Core) AddSubscriber(imsi, number string, k, opc [16]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	dom := domain(imsi)
	c.subs[imsi] = &subscriber{imsi: imsi, number: number, domain: dom, impi: imsi + "@" + dom, k: k, opc: opc}
}

// SetIdentities gives a SIM the identities of its ISIM. The private
// identity derived from the IMSI still gets a challenge, but only impus
// can be registered: another one is answered 404 after the AKA.
func (c *Core) SetIdentities(imsi, impi, domain string, impus []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.subs[imsi]; s != nil {
		s.impi, s.domain, s.impus = impi, domain, []string{}
		for _, p := range impus {
			s.impus = append(s.impus, strings.ToLower(p))
		}
	}
}

// byIMPI finds the SIM with a private identity, its own or the one derived
// from its IMSI; c.mu is held.
func (c *Core) byIMPI(impi string) *subscriber {
	for _, s := range c.subs {
		if impi == s.impi {
			return s
		}
	}
	imsi, dom, _ := strings.Cut(impi, "@")
	if s := c.subs[imsi]; s != nil && dom == domain(imsi) {
		return s
	}
	return nil
}

// SetSQN sets the network's sequence number for a SIM.
func (c *Core) SetSQN(imsi string, sqn uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.subs[imsi]; s != nil {
		s.sqn = sqn
	}
}

// Registered reports whether the number is registered.
func (c *Core) Registered(number string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.byNumber(number)
	return s != nil && s.registered
}

// Requests lists what the number's UE sent, in order: method and whether
// it came over IPsec, as "REGISTER esp" or "REGISTER plain".
func (c *Core) Requests(number string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		return append([]string(nil), s.requests...)
	}
	return nil
}

// RejectRegister makes every REGISTER get code, with a Warning header;
// 0 handles them normally again.
func (c *Core) RejectRegister(code int) { c.RejectRegisterFor(code, 0) }

// RejectRegisterFor is RejectRegister with a Retry-After, unless after is 0.
func (c *Core) RejectRegisterFor(code int, after time.Duration) {
	c.mu.Lock()
	c.reject, c.rejectFor = code, after
	c.mu.Unlock()
}

// RejectSaying sets the reason phrase of the refusals; empty for the usual
// one.
func (c *Core) RejectSaying(reason string) {
	c.mu.Lock()
	c.rejectSay = reason
	c.mu.Unlock()
}

// HangUp closes the TCP connection the number's UE made, as a P-CSCF does
// with one that has been idle, and reports whether there was one.
func (c *Core) HangUp(number string) bool {
	c.mu.Lock()
	s := c.byNumber(number)
	if s == nil || s.current == nil {
		c.mu.Unlock()
		return false
	}
	ue := netip.AddrPortFrom(s.current.ue, s.current.mech.portC)
	c.mu.Unlock()
	return c.ep.HangUp(ue)
}

// AnswerSlowly holds back every 200 that registers a UE for d. The UE is
// registered at once all the same.
func (c *Core) AnswerSlowly(d time.Duration) {
	c.mu.Lock()
	c.slow = d
	c.mu.Unlock()
}

// LastRegister returns a copy of the latest REGISTER from the number's UE,
// or nil.
func (c *Core) LastRegister(number string) *sip.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil && s.last != nil {
		return s.last.Clone()
	}
	return nil
}

// ChallengeEnd has deregistrations challenged from now on.
func (c *Core) ChallengeEnd() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.challengeEnd = true
}

// ForceReauth makes the next REGISTER from the number get a new challenge.
func (c *Core) ForceReauth(number string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.byNumber(number); s != nil {
		s.forceReauth = true
	}
}

// Deregister ends the number's registration and tells its UE with a
// reg-event NOTIFY.
func (c *Core) Deregister(number string) {
	c.mu.Lock()
	s := c.byNumber(number)
	if s == nil || !s.registered {
		c.mu.Unlock()
		return
	}
	s.registered = false
	sub := s.sub
	s.sub = nil
	c.mu.Unlock()
	if sub != nil {
		c.notifyReg(s, sub, Notify{State: "terminated;reason=deactivated", Event: "deactivated"})
	}
}

// Shorten tells the number's UE with a reg-event NOTIFY that its
// registration ends in this many seconds.
func (c *Core) Shorten(number string, seconds int) {
	c.mu.Lock()
	s := c.byNumber(number)
	if s == nil || s.sub == nil {
		c.mu.Unlock()
		return
	}
	s.expires = seconds
	sub := s.sub
	c.mu.Unlock()
	c.notifyReg(s, sub, Notify{State: "active"})
}

// EndSubscription ends the number's reg-event subscription with a NOTIFY
// and leaves the registration alone.
func (c *Core) EndSubscription(number string) {
	c.mu.Lock()
	s := c.byNumber(number)
	if s == nil || s.sub == nil {
		c.mu.Unlock()
		return
	}
	sub := s.sub
	s.sub = nil
	c.mu.Unlock()
	c.notifyReg(s, sub, Notify{State: "terminated;reason=timeout"})
}

// SendOptions sends an OPTIONS in the clear from port 5060 to a UE's
// address, over TCP if tcp, as a careless network element might, and
// returns the final response.
func (c *Core) SendOptions(ctx context.Context, to netip.AddrPort, tcp bool) (*sip.Response, error) {
	var target sip.Uri
	if err := sip.ParseUri("sip:"+to.String(), &target); err != nil {
		return nil, err
	}
	req := sip.NewRequest(sip.OPTIONS, target)
	mf := sip.MaxForwardsHeader(70)
	req.AppendHeader(&mf)
	f := &sip.FromHeader{Address: sip.Uri{Scheme: "sip", Host: "pcscf.invalid"}, Params: sip.NewParams()}
	f.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(f)
	req.AppendHeader(&sip.ToHeader{Address: target})
	id := sip.CallIDHeader(sip.GenerateTagN(24))
	req.AppendHeader(&id)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.OPTIONS})
	req.SetBody(nil)
	maxUDP := sipnet.MaxUDP(1400)
	if tcp {
		maxUDP = 0
	}
	if err := c.ep.Route(ctx, req, sipnet.Ports{UDP: sipPort, Via: sipPort}, to, maxUDP); err != nil {
		return nil, err
	}
	return c.client.Do(ctx, req, prebuilt)
}
