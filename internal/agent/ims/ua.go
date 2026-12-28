package ims

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// Authenticator runs IMS-AKA on the SIM.
type Authenticator interface {
	Authenticate(ctx context.Context, rand, autn [16]byte) (aka.Result, error)
}

// Config sets up a UA. Zero fields take the defaults noted. SIP timers are
// sipgo's (T1 500 ms), set for the whole program with sip.SetTimers.
type Config struct {
	Identity   Identity
	Net        *imsnet.Stack
	PCSCF      []netip.Addr
	Auth       Authenticator
	UserAgent  string        // "haobot"
	AccessInfo func() string // P-Access-Network-Info, or "" to leave it out
	Expires    int           // requested registration lifetime, 600000 s
	// Ports picks the protected client port for each new set of SAs, and
	// the server port for each new registration: two different ports in
	// 30000–39999 by default.
	Ports func() (uc, us uint16)
	// SPIs picks our two SPIs for each new set of SAs, in
	// 0x1000–0x7fffffff by default.
	SPIs    func() (c, s uint32)
	Backoff []time.Duration // 10 s, 30 s, 60 s, 120 s, 300 s
	Log     *slog.Logger
	// Trace, when set, gets one line per REGISTER, SUBSCRIBE or MESSAGE
	// sent, per final response to them and per NOTIFY or MESSAGE received,
	// and those of a call as calltrace.go has them: the direction and
	// summarize's line, with no identities, addresses, keys or text.
	Trace func(line string)
	// SMS, when set, takes each short message the network sends over IMS,
	// as the hex PDU a module would list in AT+CMGL. Once it returns nil the
	// network forgets the message; after an error it tries again later.
	// Calls can overlap. Without SMS the UA does not say that it takes any,
	// and sends none.
	SMS func(ctx context.Context, pdu string) error
	// SteadyVoice keeps our voice at 12.65 kbit/s in a wideband call, or
	// less if the far end asks for that, instead of going up to 23.85.
	SteadyVoice bool
	// EVS has calls use that codec with phones that have it themselves. The
	// build must have it, see media.EVSReady.
	EVS bool
	// Rate is that of Audio, media.Rate by default. All calls have it.
	Rate int
	// Precheck, when set, runs before every REGISTER except a
	// deregistration: the first one of each registration and each
	// refresh. An error stops it unsent: a fresh registration fails with
	// it and is retried after the backoff, an existing one is deregistered.
	// An Unsure error, a check that could not be made, only puts a refresh
	// off while the registration lasts.
	Precheck func(ctx context.Context) error
	// Waits is what the network asked of this SIM; UAs of one SIM share it.
	// By default the UA starts with none.
	Waits *Waits
	// Once makes Run return the error instead of registering again, when a
	// REGISTER fails or the registration is lost.
	Once bool
	// Scrub, when set, takes the SIM's identities out of the free text the
	// UA logs, traces or puts in State.Err: an ISIM's may look like nothing
	// mask knows.
	Scrub func(string) string
}

// clean takes identities and addresses out of free text. Scrub goes first:
// mask would leave it only the letters of a name with a long number in it.
func (c Config) clean(s string) string {
	if c.Scrub != nil {
		s = c.Scrub(s)
	}
	return mask(s)
}

// State is the registration as the rest of the program sees it.
type State struct {
	Registered bool
	IMPUs      []string
	Until      time.Time // as the last 200 gave it
	Err        string
	Refused    bool // with Err: the network turned the REGISTER down, and not for a busy P-CSCF (503)
}

const sipPort = 5060

// UA is one IMS client on one data connection.
type UA struct {
	cfg    Config
	domain string
	impu   sip.Uri // the public identity to register
	st     *imsnet.Stack
	log    *slog.Logger

	// Set by Run before it sends anything.
	ep     *sipnet.Endpoint
	client *sipgo.Client

	mu         sync.Mutex
	holding    chan struct{} // taken by the one hold, resume or answer under way, see serially
	state      State
	reg        *registration
	ending     Ending
	calls      []*call // at most two calls: active/dialing/held and/or waiting
	callSeq    int
	unanswered int  // most recent unconnected outgoing call, see CanRedial
	stopping   bool // dropCall is ending the calls of a registration that is over
	// The short messages of ours without a report yet, by the Call-ID of
	// their MESSAGE, and the last RP message reference used.
	submissions map[string]*submission
	smsRef      byte
	changes     chan struct{}
	kick        chan kick

	done chan struct{} // closed as Run returns

	plain sync.Once // logs the first request that came unprotected
}

// kick makes keep look at registration r again now: to start over when
// full, after a wait when later and not before after has passed, else only
// at its times.
type kick struct {
	r           *registration
	full, later bool
	after       time.Duration
}

func randUint32() uint32 {
	var b [4]byte
	rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

func defaultPorts() (uint16, uint16) {
	uc := uint16(30000 + randUint32()%10000)
	us := uc
	for us == uc {
		us = uint16(30000 + randUint32()%10000)
	}
	return uc, us
}

func defaultSPIs() (uint32, uint32) {
	pick := func() uint32 { return 0x1000 + randUint32()%(0x7fffffff-0x1000+1) }
	c, s := pick(), pick()
	for s == c {
		s = pick()
	}
	return c, s
}

// New checks the configuration. Nothing is sent until Run.
func New(cfg Config) (*UA, error) {
	if err := cfg.Identity.check(); err != nil {
		return nil, err
	}
	switch {
	case cfg.Net == nil:
		return nil, errors.New("没有主机网络")
	case len(cfg.PCSCF) == 0:
		return nil, errors.New("网络没给 P-CSCF 地址")
	case cfg.Auth == nil:
		return nil, errors.New("没有 SIM 鉴权")
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "haobot"
	}
	if cfg.Expires <= 0 {
		cfg.Expires = 600000
	}
	if cfg.Ports == nil {
		cfg.Ports = defaultPorts
	}
	if cfg.SPIs == nil {
		cfg.SPIs = defaultSPIs
	}
	if len(cfg.Backoff) == 0 {
		cfg.Backoff = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Waits == nil {
		cfg.Waits = &Waits{}
	}
	// Errors can carry addresses, URIs and identities: from the network's
	// reason phrases, sipgo's and the network stack's own errors.
	cfg.Log = slog.New(maskedErrs{cfg.Log.Handler(), cfg.clean})
	u := &UA{
		cfg: cfg, domain: cfg.Identity.Domain(), st: cfg.Net, log: cfg.Log,
		changes: make(chan struct{}, 1), kick: make(chan kick, 1), holding: make(chan struct{}, 1),
		// Not from 0 again: a report to the last UA of this SIM may be late.
		smsRef: byte(randUint32()), done: make(chan struct{}),
	}
	if err := sip.ParseUri(cfg.Identity.IMPU(), &u.impu); err != nil {
		return nil, errors.New("登记用的公有身份格式不对") // the error quotes it
	}
	return u, nil
}

// State returns the current registration state.
func (u *UA) State() State {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.state
	s.IMPUs = append([]string(nil), s.IMPUs...)
	return s
}

// Changes signals that State or the calls changed. Signals coalesce.
func (u *UA) Changes() <-chan struct{} { return u.changes }

func (u *UA) notify() {
	select {
	case u.changes <- struct{}{}:
	default:
	}
}

// trigger hands Run a kick, joined with one it has not taken yet.
func (u *UA) trigger(k kick) {
	for {
		select {
		case u.kick <- k:
			return
		default:
		}
		select {
		case old := <-u.kick:
			if old.r == k.r {
				k.full, k.later, k.after = k.full || old.full, k.later || old.later, max(k.after, old.after)
			}
		default:
		}
	}
}

// read is the read filter of the UA's transports.
func (u *UA) read(info sip.TransportReadProps, data []byte) ([]byte, error) {
	kept, err := dropPlain(info, data)
	if len(kept) > 0 && info.LocalAddr != nil && info.RemoteAddr != nil {
		u.heard(info.LocalAddr, info.RemoteAddr)
	}
	if method, _, ok := bytes.Cut(data, []byte(" sip:")); ok && len(kept) == 0 && len(method) < 20 {
		u.plain.Do(func() {
			u.log.Warn("丢掉了一个没加密的请求（只记第一次）", "method", u.cfg.clean(string(method)))
		})
	}
	return kept, err
}

// dropPlain takes out what came unprotected. Over port 5060 only
// the answers to the unprotected REGISTERs may come, over UDP or on the TCP
// connections those REGISTERs opened from other ports; requests come over
// IPsec to the protected ports (TS 33.203 7.1). Anything else reaching 5060
// is dropped unanswered, as if lost.
func dropPlain(info sip.TransportReadProps, data []byte) ([]byte, error) {
	if info.LocalAddr == nil {
		return data, nil
	}
	local, err := netip.ParseAddrPort(info.LocalAddr.String())
	if err != nil || local.Port() != sipPort {
		return data, nil
	}
	if strings.EqualFold(info.Transport, "udp") && bytes.HasPrefix(data, []byte("SIP/2.0 ")) {
		return data, nil
	}
	return nil, nil
}

// lasting is how long a registration or subscription must have held to
// count as having worked: one that ends sooner takes the next backoff step
// like one refused, or the UA could go round without a pause.
var lasting = time.Minute

// stopWait is how long a UA being stopped waits for each answer to a
// REGISTER.
var stopWait = 2 * time.Second

// outlast is a context that ends stopWait after ctx does.
func outlast(ctx context.Context) (context.Context, context.CancelFunc) {
	longer, cancel := context.WithCancel(context.WithoutCancel(ctx))
	wait := stopWait
	stop := context.AfterFunc(ctx, func() {
		if pause(longer, wait) {
			cancel()
		}
	})
	return longer, func() { stop(); cancel() }
}

// Ending is how a UA's last registration ended.
type Ending int

const (
	NothingLeft  Ending = iota // never accepted, or ended by the network
	Deregistered               // by us, and the network confirmed it
	Unconfirmed                // the network may hold it until it expires
)

// Ending tells, once Run has returned, what is left at the network.
func (u *UA) Ending() Ending {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.ending
}

// Run registers and keeps the registration until ctx ends, retrying with
// backoff. On the way out it deregisters. That takes stopWait at most, as
// long again when the network challenges it, as long again when ctx ends
// while the network decides on a REGISTER, and a second more for a call that
// is up. A UA runs once.
func (u *UA) Run(ctx context.Context) error {
	defer close(u.done)
	ua, ep, err := sipnet.New(u.st, u.st.Addr(), u.read, sipgo.WithUserAgent(u.cfg.UserAgent))
	if err != nil {
		return fmt.Errorf("建立 SIP：%w", err)
	}
	defer ua.Close()
	defer ep.Close()
	if err := ep.Listen(sipPort); err != nil {
		return fmt.Errorf("打开 IMS 端口：%w", err)
	}
	client, err := sipgo.NewClient(ua)
	if err != nil {
		return err
	}
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		return err
	}
	srv.OnNotify(u.handleNotify)
	srv.OnOptions(func(req *sip.Request, tx sip.ServerTransaction) {
		tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	})
	srv.OnInvite(u.inCall(u.handleInvite))
	srv.OnAck(u.inCall(u.handleAck))
	srv.OnPrack(u.inCall(u.handlePrack))
	srv.OnUpdate(u.inCall(u.handleUpdate))
	srv.OnBye(u.inCall(u.handleBye))
	srv.OnCancel(u.inCall(func(req *sip.Request, tx sip.ServerTransaction) {
		if tx != nil { // a CANCEL for an INVITE we no longer have
			tx.Respond(sip.NewResponseFromRequest(req, 481, "Call/Transaction Does Not Exist", nil))
		}
	}))
	if u.cfg.SMS != nil {
		srv.OnMessage(func(req *sip.Request, tx sip.ServerTransaction) { u.handleMessage(ctx, req, tx) })
	}
	srv.OnNoRoute(func(req *sip.Request, tx sip.ServerTransaction) {
		if tx != nil && !req.IsAck() {
			u.log.Warn("网络发来不支持的请求，回了 501", "summary", summarize(req, u.cfg.clean))
			tx.Respond(sip.NewResponseFromRequest(req, 501, "Not Implemented", nil))
		}
	})
	u.ep, u.client = ep, client
	defer func() {
		u.dropCall()
		u.mu.Lock()
		u.dropRegistration()
		u.state = State{}
		u.mu.Unlock()
		u.notify()
	}()

	failures := 0 // registrations in a row that failed or did not last
	at, free := u.cfg.Waits.pick(u.cfg.PCSCF)
	if time.Now().Before(free) {
		u.lose(State{Err: "网络要求过一阵再登记"})
		if !pause(ctx, time.Until(free)) {
			return nil
		}
	}
	for {
		u.mu.Lock()
		u.stopping, u.unanswered = false, 0 // dropCall was for the last registration's calls
		u.mu.Unlock()
		err := u.precheck(ctx)
		if err == nil {
			err = u.registerFresh(ctx, at)
		}
		if err == nil {
			u.cfg.Waits.worked()
			since := time.Now()
			for err == nil {
				err = u.keep(ctx)
			}
			if time.Since(since) >= lasting {
				failures = 0 // a loss after a while starts the backoff over
			}
		}
		if ctx.Err() != nil {
			u.dropCall()
			u.unregister()
			return nil
		}
		var restart errRestart
		ended := errors.As(err, &restart)
		if !ended { // the network may still hold the registration
			u.dropCall()
			u.unregister()
		}
		if ended && !restart.later && failures == 0 && !u.cfg.Once {
			// The network ended the registration: start over at once, but
			// not again and again.
			failures++
			u.dropCall() // the network dropped it with the registration
			continue
		}
		u.log.Warn("IMS 登记失败", "err", err)
		if u.cfg.Once {
			return err
		}
		u.cfg.Waits.failed(at, err)
		at, free = u.cfg.Waits.pick(u.cfg.PCSCF)
		wait := max(u.cfg.Backoff[min(failures, len(u.cfg.Backoff)-1)], time.Until(free))
		failures++
		var no refusal
		u.lose(State{Err: u.cfg.clean(err.Error()), Refused: errors.As(err, &no) && no.code != 503})
		u.dropCall()
		if !pause(ctx, wait) {
			return nil
		}
	}
}

// lose gives up the registration, if any, and reports s.
func (u *UA) lose(s State) {
	u.mu.Lock()
	u.dropRegistration()
	u.state = s
	u.mu.Unlock()
	u.notify()
}

// pause waits for d and reports false when ctx ends first.
func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Unsure is a Precheck error that means the check could not be made, not
// that it failed.
type Unsure struct{ Err error }

func (e Unsure) Error() string { return e.Err.Error() }
func (e Unsure) Unwrap() error { return e.Err }

// precheck runs Config.Precheck, if set.
func (u *UA) precheck(ctx context.Context) error {
	if u.cfg.Precheck == nil {
		return nil
	}
	return u.cfg.Precheck(ctx)
}

// errRestart ends a registration the network has ended, so Run starts a
// fresh one: without waiting unless later, and not before after has passed.
type errRestart struct {
	why   string
	later bool
	after time.Duration
}

func (e errRestart) Error() string { return e.why + waitNote(e.after) }

// dropRegistration forgets the registration, its SAs and ports; u.mu is
// held.
func (u *UA) dropRegistration() {
	if r := u.reg; r != nil {
		sets := append(r.stale, r.sec, r.next)
		u.reg, r.sec, r.next, r.stale = nil, nil, nil, nil
		for _, s := range sets {
			u.dropSecSet(s)
		}
		u.ep.Unlisten(r.offer.us)
	}
}

// dropSecSet removes a set of SAs, and closes its client port and the TCP
// connection the P-CSCF made over it. u.mu is held.
func (u *UA) dropSecSet(s *secSet) {
	if s == nil {
		return
	}
	if s.drop != nil {
		s.drop.Stop()
	}
	s.remove(u.st.SADB())
	u.ep.Unlisten(s.uc)
	shares := func(o *secSet) bool { return o != nil && o != s && o.server.portC == s.server.portC }
	if r := u.reg; r == nil || !shares(r.sec) && !shares(r.next) {
		u.ep.HangUp(netip.AddrPortFrom(s.pcscf, s.server.portC))
	}
}

// newOffer picks the SPIs and the client port of the next Security-Client,
// none that r's SAs use or its last offer named, and the server port if r
// has none yet. With an error comes r's last offer.
func (u *UA) newOffer(r *registration) (offer, error) {
	c, s := u.cfg.SPIs()
	taken := map[uint16]bool{sipPort: true, r.offer.uc: true, r.offer.us: true}
	for _, set := range append(slices.Clone(r.stale), r.sec, r.next) {
		if set != nil {
			taken[set.uc] = true
		}
	}
	for range 20 {
		uc, us := u.cfg.Ports()
		if r.offer.us != 0 {
			us = r.offer.us
		} else if taken[us] {
			continue
		}
		if uc != us && !taken[uc] {
			return offer{spiC: c, spiS: s, uc: uc, us: us}, nil
		}
	}
	return r.offer, errors.New("挑不出可用的 IMS 保护端口")
}

// keep waits for the time to refresh the registration or its reg-event
// subscription, or a kick, and does what is due. It returns an error when
// the registration is lost.
func (u *UA) keep(ctx context.Context) error {
	u.mu.Lock()
	r := u.reg
	if r == nil {
		u.mu.Unlock()
		return errRestart{why: "登记已失效"}
	}
	at := r.refreshAt
	subscribe := !r.subAt.IsZero() && r.subAt.Before(at)
	if subscribe {
		at = r.subAt
	}
	u.mu.Unlock()
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case k := <-u.kick:
		switch {
		case k.r != r: // about a registration given up since
			return nil
		case k.full:
			return errRestart{why: "网络通知登记已注销", later: k.later, after: k.after}
		}
		return nil
	case <-timer.C:
		if subscribe {
			u.subscribe(ctx, r)
			return nil
		}
	}
	if err := u.precheck(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // closing: Run deregisters
		}
		var unsure Unsure
		if errors.As(err, &unsure) {
			u.mu.Lock()
			retry := u.reg == r && time.Until(r.until) > 2*refreshRetry
			if retry {
				r.refreshAt = time.Now().Add(refreshRetry)
			}
			u.mu.Unlock()
			if retry {
				u.log.Warn("登记刷新前没查成，稍后再试", "err", err)
				return nil
			}
		}
		return err
	}
	err := u.refresh(ctx)
	var na noAnswer
	if errors.As(err, &na) && ctx.Err() == nil {
		// One lost refresh need not end the registration and its call:
		// try again while it lasts.
		u.mu.Lock()
		retry := u.reg == r && time.Until(r.until) > 2*refreshRetry
		if retry {
			r.refreshAt = time.Now().Add(refreshRetry)
		}
		u.mu.Unlock()
		if retry {
			u.log.Warn("登记刷新没有回应，稍后再试", "err", err)
			return nil
		}
	}
	return err
}

// refreshRetry is how long after an unanswered refresh the next one goes.
var refreshRetry = 30 * time.Second

// prebuilt tells sipgo the request is complete: it adds no headers, which
// would change the size Route measured.
var prebuilt sipgo.ClientRequestOption = func(*sipgo.Client, *sip.Request) error { return nil }

// unprotected is where requests leave before there are SAs: UDP from 5060,
// or TCP from any free port when too long for UDP.
var unprotected = sipnet.Ports{UDP: sipPort, Via: sipPort}

// begin sends a complete request from ports to to, over UDP when no
// longer than maxUDP, and returns its transaction, and what ends the TCP
// connection it went over when nothing comes back: the P-CSCF may no longer
// know it. The error is a notSent when there was no way to the network.
func (u *UA) begin(ctx context.Context, req *sip.Request, ports sipnet.Ports, to netip.AddrPort, maxUDP int) (tx sip.ClientTransaction, reset func(), err error) {
	if req.Body() == nil {
		req.SetBody(nil) // Content-Length: 0, before Route measures the request
	}
	// A TCP connection is given as long as a transaction (64*T1).
	rctx, cancel := context.WithTimeout(ctx, 64*sip.T1)
	err = u.ep.Route(rctx, req, ports, to, maxUDP)
	cancel()
	if err != nil {
		return nil, nil, notSent{err}
	}
	reset, err = u.ep.Send(req, func() (err error) {
		tx, err = u.client.TransactionRequest(ctx, req, prebuilt)
		return err
	})
	return tx, reset, err
}

// notSent is why nothing of a request left the host.
type notSent struct{ error }

func (e notSent) Unwrap() error { return e.error }

func (u *UA) trace(line string) {
	if u.cfg.Trace != nil {
		u.cfg.Trace(line)
	}
}

// transact sends a complete request and waits for its final response.
func (u *UA) transact(ctx context.Context, req *sip.Request, ports sipnet.Ports, to netip.AddrPort) (*sip.Response, error) {
	traced := u.cfg.Trace != nil
	if traced {
		u.cfg.Trace("→ " + summarize(req, u.cfg.clean))
	}
	resp, err := u.exchange(ctx, req, ports, to)
	if traced && req.Transport() != "" { // chosen by the exchange
		u.cfg.Trace(fmt.Sprintf("· %s 走 %s，%d 字节", req.Method, req.Transport(), len(req.String())))
	}
	switch {
	case !traced:
	case err != nil:
		u.cfg.Trace("× " + string(req.Method) + " " + u.cfg.clean(err.Error()))
	default:
		u.cfg.Trace("← " + summarize(resp, u.cfg.clean))
	}
	return resp, err
}

func (u *UA) exchange(ctx context.Context, req *sip.Request, ports sipnet.Ports, to netip.AddrPort) (*sip.Response, error) {
	tx, reset, err := u.begin(ctx, req, ports, to, sipnet.MaxUDP(u.st.MTU()))
	if err != nil {
		return nil, err
	}
	defer tx.Terminate()
	heard := false
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-tx.Responses():
			if r.StatusCode >= 200 {
				return r, nil
			}
			heard = true
		case <-tx.Done():
			if !heard {
				reset()
			}
			if err := tx.Err(); err != nil {
				return nil, fmt.Errorf("%s 没有回应：%w", req.Method, err)
			}
			return nil, errors.New("SIP 事务意外结束")
		}
	}
}
