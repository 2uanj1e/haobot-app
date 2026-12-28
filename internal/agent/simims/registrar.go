package simims

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

type subscriber struct {
	imsi, number, domain string
	impi                 string   // the private identity the UE must use
	impus                []string // lower case: the public ones it may register; nil allows any
	k, opc               [16]byte
	sqn                  uint64

	requests    []string
	last        *sip.Request // the latest REGISTER, for tests
	pending     *pendingAuth
	authed      *pendingAuth // the challenge last answered well
	nc          uint64       // the last nonce count used with it
	registered  bool
	forceReauth bool
	expires     int
	contact     string         // the UE's Contact URI
	ue          netip.AddrPort // where requests to the UE go: its protected server port
	current     *saSet
	old         *saSet // the ones before current: in use until moved or their end, and there until the next
	moved       bool
	saEnd       time.Time // the end of the lifetime of both
	from        uint16    // the UE's port of its last REGISTER, which says what SAs the answer goes over
	sub         *regSub
	subscribes  int // SUBSCRIBEs accepted
	notifyCSeq  uint32
	version     int

	calls        []*simCall // the first is the one the test methods act on
	responses    []string   // what the UE answered the network's requests
	lastResponse int        // the UE's last final answer to an INVITE
	busyInvites  int        // remaining outgoing INVITEs to answer with 486
	strayed      []string   // the UE's requests in calls without the call's route set
	inviteURI    string     // Request-URI of the UE's last INVITE
	byeURI       string     // and of its last BYE
	dtmf         []byte
	updContact   string // Contact of the UE's last UPDATE
	updRefresher string // who it said refreshes the session: "uac", the UE, or "uas"

	transfers map[string]*transfer // MESSAGEs the UE has yet to report on, by Call-ID
}

type pendingAuth struct {
	rand   [16]byte
	xres   []byte
	nonce  string
	opaque string
	server string // Security-Server we sent
	client string // the Security-Client we answered
	callID string
	cseq   uint32
	portC  uint16 // the UE's uc
	again  bool   // the challenge went over SAs
	sas    *saSet
}

type regSub struct {
	callID, ueTag, ourTag string
	contact               sip.Uri        // the UE's Contact in its last SUBSCRIBE,
	ue                    netip.AddrPort // and the address and port in it: where NOTIFYs go
}

// saSet is the core's side of the four SAs with a UE.
type saSet struct {
	ue     netip.Addr
	mech   ueMech // what the UE offered for them
	portC  uint16 // ours
	server string // Security-Server we sent for them
	keys   [][2]uint32
}

// renews reports whether what the UE offers can replace the SAs in use: with
// new SPIs and another client port, but the same server port (TS 33.203
// 7.4).
func (s *saSet) renews(ue ueMech) error {
	switch old := s.mech; {
	case ue.portS != old.portS:
		return fmt.Errorf("登记期间换了 port-us（TS 33.203 7.4）")
	case ue.portC == old.portC || ue.spiC == old.spiC || ue.spiS == old.spiS:
		return fmt.Errorf("Security-Client 的 port-uc 或 SPI 还是正在用的（TS 33.203 7.4）")
	}
	return nil
}

func (s *saSet) add(db *imsnet.SADB, list []imsnet.SA) {
	for _, sa := range list {
		if err := db.Add(sa); err == nil {
			in := uint32(0)
			if sa.Inbound {
				in = 1
			}
			s.keys = append(s.keys, [2]uint32{sa.SPI, in})
		}
	}
}

// dropSet removes a set of SAs and closes its client port; c.mu is held.
func (c *Core) dropSet(s *saSet) {
	if s == nil {
		return
	}
	for _, k := range s.keys {
		c.st.SADB().Remove(k[0], k[1] == 1)
	}
	s.keys = nil
	c.ep.Unlisten(s.portC)
}

// ueMech is the UE's Security-Client entry we use.
type ueMech struct {
	alg, ealg    string
	spiC, spiS   uint32
	portC, portS uint16
}

// pickClient prefers hmac-sha-1-96 with aes-cbc, then whatever comes first.
func (c *Core) pickClient(values []string) (ueMech, bool) {
	var all []ueMech
	for _, v := range values {
		for _, entry := range sipnet.SplitList(v) {
			name, rest, _ := strings.Cut(entry, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "ipsec-3gpp") {
				continue
			}
			p := sipnet.HeaderParams(rest)
			get := func(k string, bits int) uint64 {
				s, _ := p.Get(k)
				n, _ := sipnet.Uint(s, bits)
				return n
			}
			m := ueMech{spiC: uint32(get("spi-c", 32)), spiS: uint32(get("spi-s", 32)), portC: uint16(get("port-c", 16)), portS: uint16(get("port-s", 16))}
			m.alg, _ = p.Get("alg")
			m.ealg, _ = p.Get("ealg")
			if _, _, err := imsnet.ParseAlgs(m.alg, m.ealg); err != nil || m.spiC == 0 || m.spiS == 0 || m.portC == 0 || m.portS == 0 {
				continue
			}
			all = append(all, m)
		}
	}
	for _, m := range all {
		if !c.cfg.NullEnc && m.alg == "hmac-sha-1-96" && m.ealg == "aes-cbc" {
			return m, true
		}
	}
	if len(all) > 0 {
		return all[0], true
	}
	return ueMech{}, false
}

func headerValues(m sip.Message, name string) []string {
	var out []string
	for _, h := range m.GetHeaders(name) {
		out = append(out, strings.TrimSpace(h.Value()))
	}
	return out
}

func compact(s string) string { return strings.Join(strings.Fields(s), "") }

// authParams reads the parameters of a Digest Authorization header,
// including auts, which digest.ParseCredentials leaves out.
func authParams(v string) map[string]string {
	v, _ = digest.CutPrefix(v)
	out := map[string]string{}
	for _, item := range sipnet.SplitList(v) {
		k, val, _ := strings.Cut(item, "=")
		out[strings.ToLower(strings.TrimSpace(k))] = sipnet.Unquote(val)
	}
	return out
}

// rejectReason is the reason phrase for RejectRegister's codes.
func rejectReason(code int) string {
	switch code {
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 500:
		return "Server Internal Error"
	case 503:
		return "Service Unavailable"
	}
	return "Rejected"
}

// respond answers with a To tag of ours and extra headers.
func (c *Core) respond(req *sip.Request, tx sip.ServerTransaction, status int, reason string, extra ...[2]string) {
	c.respondTag(req, tx, status, reason, sip.GenerateTagN(16), extra...)
}

func (c *Core) respondTag(req *sip.Request, tx sip.ServerTransaction, status int, reason, tag string, extra ...[2]string) {
	r := sip.NewResponseFromRequest(req, status, reason, nil)
	if to := r.To(); to != nil {
		if _, ok := to.Params.Get("tag"); !ok {
			to.Params.Add("tag", tag)
		}
	}
	for _, h := range extra {
		r.AppendHeader(sip.NewHeader(h[0], h[1]))
	}
	tx.Respond(r)
}

// register is the P-CSCF and S-CSCF's handling of REGISTER.
func (c *Core) register(req *sip.Request, tx sip.ServerTransaction) {
	auth := authParams(sipnet.Value(req, "Authorization"))
	esp := protected(tx)
	c.mu.Lock()
	s := c.byIMPI(auth["username"])
	if s == nil {
		c.mu.Unlock()
		c.respond(req, tx, 403, "Forbidden")
		return
	}
	how := "plain"
	if esp {
		how = "esp"
	}
	s.requests = append(s.requests, "REGISTER "+how)
	s.last = req.Clone()
	if src, ok := sipnet.Source(req); ok {
		s.from = src.Port()
	}
	if code := c.reject; code != 0 {
		extra := [][2]string{{"Warning", `399 sim "rejected for test"`}}
		if c.rejectFor > 0 {
			extra = append(extra, [2]string{"Retry-After", strconv.Itoa(int(c.rejectFor.Seconds()))})
		}
		reason := c.rejectSay
		if reason == "" {
			reason = rejectReason(code)
		}
		// Refused, new SAs are no more, and the UE is to go on with the ones
		// before (TS 24.229 5.1.1.5.1).
		if p := s.pending; esp && p != nil && auth["nonce"] == p.nonce {
			s.pending = nil
			time.AfterFunc(64*sip.T1, func() {
				c.mu.Lock()
				defer c.mu.Unlock()
				c.dropSet(p.sas)
			})
		}
		c.mu.Unlock()
		c.respond(req, tx, code, reason, extra...)
		return
	}
	expires := c.cfg.Expires
	if n, err := strconv.Atoi(sipnet.Value(req, "Expires")); err == nil && n < expires {
		expires = n
	}

	if !esp && (len(req.GetHeaders("Security-Client")) == 0 || !slices.ContainsFunc(sipnet.Values(req, "Require"), func(t string) bool { return strings.EqualFold(t, "sec-agree") })) {
		c.mu.Unlock()
		c.respond(req, tx, 494, "Security Agreement Required", [2]string{"Security-Server", fmt.Sprintf("ipsec-3gpp;q=0.1;alg=hmac-sha-1-96;ealg=aes-cbc;spi-c=1;spi-s=1;port-c=%d;port-s=%d", c.cfg.PortC, c.cfg.PortS)})
		return
	}
	nonce := auth["nonce"]
	p := s.pending
	if auts, ok := auth["auts"]; ok && p != nil && nonce == p.nonce {
		b, err := base64.StdEncoding.DecodeString(auts)
		sqn, err2 := aka.ResyncSQN(s.k, s.opc, p.rand, b)
		client := compact(strings.Join(headerValues(req, "Security-Client"), ","))
		if err != nil || err2 != nil || client == p.client || !digestOK(auth, nil) {
			c.mu.Unlock()
			c.log.Warn("模拟核心网拒绝重新同步", "换了 Security-Client", client != p.client)
			c.respond(req, tx, 403, "Forbidden")
			return
		}
		s.sqn = sqn
		c.challenge(req, tx, s) // unlocks
		return
	}
	switch {
	case esp && p != nil && nonce != "" && nonce == p.nonce:
		if err := c.checkAnswer(req, tx, s, auth); err != nil {
			c.mu.Unlock()
			c.log.Warn("模拟核心网拒绝登记", "err", err)
			c.respond(req, tx, 403, "Forbidden")
			return
		}
		if to := req.To(); s.impus != nil && (to == nil || !slices.Contains(s.impus, strings.ToLower(to.Address.String()))) {
			// What a real network answered to an identity it does not
			// register: the challenge goes well, then this.
			c.mu.Unlock()
			c.respond(req, tx, 404, "Not Found", [2]string{"Retry-After", "797"}, [2]string{"Warning", `399 sim "Server Internal Error"`})
			return
		}
		c.dropSet(s.old)
		if s.old, s.moved = s.current, false; !p.again {
			c.dropSet(s.old)
			s.old, s.saEnd = nil, time.Time{}
		}
		s.current, s.pending = p.sas, nil
		s.authed = p
		s.nc, _ = strconv.ParseUint(auth["nc"], 16, 32)
		s.forceReauth = false
		if expires == 0 {
			c.release(req, tx, s) // unlocks
			return
		}
		c.accept(req, tx, s, expires) // unlocks
	case esp && s.registered && !s.forceReauth && !(c.cfg.Reauth && expires > 0) && !(c.challengeEnd && expires == 0):
		if err := c.checkRepeat(req, s, auth); err != nil {
			c.mu.Unlock()
			c.log.Warn("模拟核心网拒绝刷新登记", "err", err)
			c.respond(req, tx, 403, "Forbidden")
			return
		}
		if expires == 0 {
			c.release(req, tx, s) // unlocks
			return
		}
		c.accept(req, tx, s, expires) // unlocks
	default:
		c.challenge(req, tx, s) // unlocks
	}
}

// release answers a good deregistration; c.mu is held on entry and released.
// The NOTIFY that the registration has ended goes to the UE first, if it
// takes that at once.
func (c *Core) release(req *sip.Request, tx sip.ServerTransaction, s *subscriber) {
	s.registered = false
	contact, sub := s.contact, s.sub
	s.sub = nil
	c.mu.Unlock()
	if sub != nil {
		told := make(chan struct{})
		go func() {
			defer close(told)
			c.notifyReg(s, sub, Notify{State: "terminated;reason=noresource", Event: "unregistered"})
		}()
		select {
		case <-told:
		case <-time.After(100 * time.Millisecond):
		}
	}
	c.respond(req, tx, 200, "OK", [2]string{"Contact", "<" + contact + ">;expires=0"})
}

// checkAnswer checks the REGISTER that answers a challenge; c.mu is held.
func (c *Core) checkAnswer(req *sip.Request, tx sip.ServerTransaction, s *subscriber, auth map[string]string) error {
	p := s.pending
	src, _ := sipnet.Source(req)
	if local := sipnet.LocalPort(tx); local != c.cfg.PortS || src.Port() != p.portC {
		return fmt.Errorf("应答没有从 UE 的 port-c 发到 port-s（%d → %d）", src.Port(), local)
	}
	if compact(strings.Join(headerValues(req, "Security-Verify"), ",")) != compact(p.server) {
		return fmt.Errorf("Security-Verify 和 Security-Server 不一致")
	}
	// What a strict S-CSCF and P-CSCF compare with the challenged REGISTER
	// (TS 24.229 5.4.1.2.2, 5.2.2.2) before looking at the digest.
	switch {
	case req.CallID() == nil || req.CallID().Value() != p.callID:
		return fmt.Errorf("Call-ID 换了")
	case req.CSeq() == nil || req.CSeq().SeqNo <= p.cseq:
		return fmt.Errorf("CSeq 没有增大")
	case compact(strings.Join(headerValues(req, "Security-Client"), ",")) != p.client:
		return fmt.Errorf("Security-Client 和第一个 REGISTER 不一致")
	case !strings.EqualFold(auth["algorithm"], "AKAv1-MD5"):
		return fmt.Errorf("algorithm 不对")
	case auth["realm"] != s.domain || auth["opaque"] != p.opaque:
		return fmt.Errorf("realm 或 opaque 和挑战不一致")
	case auth["uri"] != "sip:"+req.Recipient.Host:
		return fmt.Errorf("摘要里的 uri 和请求地址不一致")
	case c.cfg.NoQOP != (auth["qop"] == "") || c.cfg.NoQOP != (auth["cnonce"] == ""):
		return fmt.Errorf("qop 和挑战不一致")
	}
	if !digestOK(auth, p.xres) {
		return fmt.Errorf("摘要应答不对")
	}
	return nil
}

func digestOK(auth map[string]string, password []byte) bool {
	return auth["response"] == aka.DigestResponse(aka.DigestInput{
		Username: auth["username"], Realm: auth["realm"], Nonce: auth["nonce"], URI: auth["uri"], Method: "REGISTER",
		Qop: auth["qop"], NC: auth["nc"], CNonce: auth["cnonce"], Password: password,
	})
}

// checkRepeat checks a refresh or deregistration, which answers the last
// challenge again; c.mu is held. A real S-CSCF need not look, since the SAs
// vouch for it.
func (c *Core) checkRepeat(req *sip.Request, s *subscriber, auth map[string]string) error {
	p := s.authed
	nc, _ := strconv.ParseUint(auth["nc"], 16, 32)
	switch {
	case p == nil || auth["nonce"] != p.nonce || auth["opaque"] != p.opaque:
		return fmt.Errorf("nonce 或 opaque 不是上次挑战的")
	case compact(strings.Join(headerValues(req, "Security-Verify"), ",")) != compact(p.server):
		return fmt.Errorf("Security-Verify 和 Security-Server 不一致")
	case c.cfg.NoQOP != (auth["qop"] == ""), !c.cfg.NoQOP && nc <= s.nc:
		return fmt.Errorf("qop 和挑战不一致，或者 nc 没有增大")
	case !digestOK(auth, p.xres):
		return fmt.Errorf("摘要应答不对")
	}
	s.nc = nc
	ue, _ := c.pickClient(headerValues(req, "Security-Client"))
	return s.current.renews(ue)
}

// challenge sends a 401 with a fresh vector and installs the core's four
// SAs for it at once (TS 33.203 7.2). Both sides take new client ports for
// every new set, so these never cover the packets of the SAs in use, which
// carry the 401 itself. c.mu is held on entry and released.
func (c *Core) challenge(req *sip.Request, tx sip.ServerTransaction, s *subscriber) {
	ue, ok := c.pickClient(headerValues(req, "Security-Client"))
	src, ok2 := sipnet.Source(req)
	if !ok || !ok2 {
		c.mu.Unlock()
		c.respond(req, tx, 494, "Security Agreement Required")
		return
	}
	if protected(tx) && s.current != nil {
		if err := s.current.renews(ue); err != nil {
			c.mu.Unlock()
			c.log.Warn("模拟核心网不发挑战", "err", err)
			c.respond(req, tx, 400, "Bad Security-Client")
			return
		}
	}
	portC := c.newPort()
	if err := c.ep.Listen(portC); err != nil {
		c.mu.Unlock()
		c.log.Warn("模拟核心网开不了端口", "err", err)
		c.respond(req, tx, 500, "Server Internal Error")
		return
	}
	var rnd [16]byte
	rand.Read(rnd[:])
	s.sqn++
	amf := [2]byte{0x80, 0x00}
	sqn := aka.SQNBytes(s.sqn)
	v := aka.Milenage(s.k, s.opc, rnd, sqn, amf)
	autn := aka.MakeAUTN(sqn, v.AK, amf, v.MACA)
	nonce := base64.StdEncoding.EncodeToString(append(rnd[:], autn[:]...))

	spiC, spiS := random32()|0x1000, random32()|0x1000
	for spiS == spiC {
		spiS = random32() | 0x1000
	}
	spiC &= 0x7fffffff
	spiS &= 0x7fffffff
	server := fmt.Sprintf("ipsec-3gpp;q=0.1;alg=%s;ealg=%s;spi-c=%d;spi-s=%d;port-c=%d;port-s=%d",
		ue.alg, ue.ealg, spiC, spiS, portC, c.cfg.PortS)
	a, e, _ := imsnet.ParseAlgs(ue.alg, ue.ealg)
	authKey, encKey := imsnet.ESPKeys(v.CK[:], v.IK[:], a, e)
	ueAddr := src.Addr()
	ap := netip.AddrPortFrom
	keyed := func(list []imsnet.SA) []imsnet.SA {
		for i := range list {
			list[i].Auth, list[i].Enc, list[i].AuthKey, list[i].EncKey = a, e, authKey, encKey
		}
		return list
	}
	in := keyed([]imsnet.SA{
		{SPI: spiS, Inbound: true, Local: ap(c.cfg.PCSCF, c.cfg.PortS), Remote: ap(ueAddr, ue.portC)},
		{SPI: spiC, Inbound: true, Local: ap(c.cfg.PCSCF, portC), Remote: ap(ueAddr, ue.portS)},
	})
	out := keyed([]imsnet.SA{
		{SPI: ue.spiC, Local: ap(c.cfg.PCSCF, c.cfg.PortS), Remote: ap(ueAddr, ue.portC)},
		{SPI: ue.spiS, Local: ap(c.cfg.PCSCF, portC), Remote: ap(ueAddr, ue.portS)},
	})
	if s.pending != nil {
		c.dropSet(s.pending.sas)
	}
	set := &saSet{ue: ueAddr, mech: ue, portC: portC, server: server}
	set.add(c.st.SADB(), append(in, out...))
	opaque, withOpaque := fmt.Sprintf("%08x", random32()), ""
	if c.cfg.NoOpaque {
		opaque = ""
	} else {
		withOpaque = `,opaque="` + opaque + `"`
	}
	s.pending = &pendingAuth{
		rand: rnd, xres: v.RES[:], nonce: nonce, opaque: opaque, server: server, portC: ue.portC, again: protected(tx) && s.current != nil, sas: set,
		client: compact(strings.Join(headerValues(req, "Security-Client"), ",")),
	}
	if req.CallID() != nil && req.CSeq() != nil {
		s.pending.callID, s.pending.cseq = req.CallID().Value(), req.CSeq().SeqNo
	}
	qop := `,qop="auth"`
	if c.cfg.NoQOP {
		qop = ""
	}
	s.forceReauth = false
	dom := s.domain
	c.mu.Unlock()
	c.respond(req, tx, 401, "Unauthorized",
		[2]string{"WWW-Authenticate", `Digest realm="` + dom + `",nonce="` + nonce + `",algorithm=AKAv1-MD5` + withOpaque + qop},
		[2]string{"Security-Server", server})
}

// accept answers a good REGISTER with 200 OK; c.mu is held on entry and
// released.
func (c *Core) accept(req *sip.Request, tx sip.ServerTransaction, s *subscriber, expires int) {
	var gone []*simCall
	if ct := req.Contact(); ct != nil {
		// The same phone at another address: its dialogs are over (TS 24.229
		// 5.4.1.2.2).
		if now := ct.Address.String(); now != s.contact {
			if s.registered {
				gone = slices.Clone(s.calls)
			}
			s.contact = now
		}
		if ap, ok := sipnet.URIAddrPort(ct.Address); ok {
			s.ue = ap
		}
	}
	s.registered, s.expires = true, expires
	// Both the SAs in use and the new ones, and never less (TS 24.229 5.2.2.2).
	if end := time.Now().Add(time.Duration(expires)*time.Second + c.cfg.SAGrace); end.After(s.saEnd) {
		s.saEnd = end
	}
	dom, number, contact, slow := s.domain, s.number, s.contact, c.slow
	c.mu.Unlock()
	for _, call := range gone {
		c.endCall(call)
	}
	time.Sleep(slow)
	bindings := []string{"<" + contact + ">;expires=" + strconv.Itoa(expires)}
	if c.cfg.Bindings != nil {
		bindings = c.cfg.Bindings(contact, expires)
	}
	c.respond(req, tx, 200, "OK",
		[2]string{"Contact", strings.Join(bindings, ", ")},
		[2]string{"Service-Route", serviceRoute(dom)},
		[2]string{"P-Associated-URI", "<sip:+86" + number + "@" + dom + ">, <tel:+86" + number + ">"})
}

// subscribe accepts the UE's reg-event subscription and sends the first
// NOTIFY.
func (c *Core) subscribe(req *sip.Request, tx sip.ServerTransaction) {
	from := req.From()
	if from == nil || req.To() == nil {
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	number := strings.TrimPrefix(from.Address.User, "+86")
	c.mu.Lock()
	s := c.byNumber(number)
	if s == nil {
		c.mu.Unlock()
		c.respond(req, tx, 404, "Not Found")
		return
	}
	how := "plain"
	if protected(tx) {
		how = "esp"
	}
	s.requests = append(s.requests, "SUBSCRIBE "+how)
	if how != "esp" || !s.registered || (c.cfg.RefuseResubscribe && s.sub != nil) {
		c.mu.Unlock()
		c.respond(req, tx, 403, "Forbidden")
		return
	}
	if !agreed(req, s) {
		c.mu.Unlock()
		c.respond(req, tx, 494, "Security Agreement Required")
		return
	}
	if _, inDialog := req.To().Params.Get("tag"); !inDialog && !c.routed(req, s) {
		c.mu.Unlock()
		c.respond(req, tx, 400, "Bad Route")
		return
	}
	if ev, _, _ := strings.Cut(sipnet.Value(req, "Event"), ";"); !strings.EqualFold(strings.TrimSpace(ev), "reg") {
		c.mu.Unlock()
		c.respond(req, tx, 489, "Bad Event")
		return
	}
	expires := c.cfg.Expires
	if c.cfg.SubscribeExpires > 0 {
		expires = c.cfg.SubscribeExpires
	}
	if n, err := strconv.Atoi(sipnet.Value(req, "Expires")); err == nil && n < expires {
		expires = n
	}
	callID := req.CallID().Value()
	sub := s.sub
	if sub == nil || sub.callID != callID {
		ueTag, _ := from.Params.Get("tag")
		sub = &regSub{callID: callID, ueTag: ueTag, ourTag: sip.GenerateTagN(16)}
	}
	if ct := req.Contact(); ct != nil {
		if ap, ok := sipnet.URIAddrPort(ct.Address); ok {
			sub.contact, sub.ue = ct.Address, ap
		}
	}
	s.sub = sub
	s.subscribes++
	first := Notify{State: "active;expires=" + strconv.Itoa(expires)}
	if c.cfg.FirstNotify != nil {
		if n := c.cfg.FirstNotify(s.subscribes); n.State != "" {
			first = n
		}
	}
	if strings.HasPrefix(first.State, "terminated") {
		s.sub = nil
	}
	if first.Event != "" {
		s.registered = false
	}
	dom := s.domain
	c.mu.Unlock()

	if first.Early {
		c.notifyReg(s, sub, first)
	} else {
		defer func() { go c.notifyReg(s, sub, first) }()
	}
	c.respondTag(req, tx, 200, "OK", sub.ourTag,
		[2]string{"Expires", strconv.Itoa(expires)},
		[2]string{"Contact", "<sip:scscf." + dom + ">"})
}

// agreed reports whether a request over the SAs repeats the agreement made
// for those, as all must (RFC 3329 2.3.1); c.mu is held.
func agreed(req *sip.Request, s *subscriber) bool {
	for _, h := range []string{"Require", "Proxy-Require"} {
		if !slices.ContainsFunc(sipnet.Values(req, h), func(t string) bool { return strings.EqualFold(t, "sec-agree") }) {
			return false
		}
	}
	src, _ := sipnet.Source(req)
	verify := compact(strings.Join(headerValues(req, "Security-Verify"), ","))
	return slices.ContainsFunc([]*saSet{s.current, s.old}, func(set *saSet) bool {
		return set != nil && set.mech.portC == src.Port() && compact(set.server) == verify
	})
}

func serviceRoute(dom string) string { return "<sip:orig@scscf." + dom + ";lr>" }

// routed reports whether a request outside a dialog has the route set the
// registration gave the UE: this P-CSCF's port-s, then the Service-Route (TS
// 24.229 5.1.2A.1.1); c.mu is held.
func (c *Core) routed(req *sip.Request, s *subscriber) bool {
	want := []string{"<sip:" + sipnet.HostPort(c.cfg.PCSCF, c.cfg.PortS) + ";lr>", serviceRoute(s.domain)}
	return slices.Equal(sipnet.Values(req, "Route"), want)
}

// prebuilt tells sipgo the request is complete.
func prebuilt(*sipgo.Client, *sip.Request) error { return nil }

// notifyReg sends a reg-event NOTIFY with the full state from port-c to
// the Contact of the UE's last SUBSCRIBE.
func (c *Core) notifyReg(s *subscriber, sub *regSub, n Notify) {
	c.mu.Lock()
	s.notifyCSeq++
	s.version++
	dom, number, contact, expires := s.domain, s.number, s.contact, s.expires
	if c.cfg.ReportExpires > 0 {
		expires = c.cfg.ReportExpires
	}
	target, ue := sub.contact, sub.ue
	cseq, version := s.notifyCSeq, s.version
	c.mu.Unlock()

	state, event, after := "active", "registered", ""
	if n.Event != "" {
		state, event = "terminated", n.Event
	}
	if n.After > 0 {
		after = fmt.Sprintf(` retry-after="%d"`, n.After)
	}
	impus := []string{"sip:+86" + number + "@" + dom, "tel:+86" + number}
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0"?>`+"\n"+`<reginfo xmlns="urn:ietf:params:xml:ns:reginfo" version="%d" state="full">`+"\n", version)
	for i, impu := range impus {
		fmt.Fprintf(&b, `<registration aor="%s" id="r%d" state="%s">`+"\n", impu, i, state)
		fmt.Fprintf(&b, `<contact id="c%d" state="%s" event="%s" expires="%d"%s><uri>%s</uri></contact>`+"\n", i, state, event, expires, after, contact)
		b.WriteString("</registration>\n")
	}
	if c.cfg.LongUDP {
		b.WriteString("<!-- " + strings.Repeat("many more identities ", 100) + "-->\n")
	}
	b.WriteString("</reginfo>\n")

	var aor sip.Uri
	if !ue.IsValid() || sip.ParseUri(impus[0], &aor) != nil {
		return
	}
	req := sip.NewRequest(sip.NOTIFY, target)
	mf := sip.MaxForwardsHeader(70)
	req.AppendHeader(&mf)
	f := &sip.FromHeader{Address: aor, Params: sip.NewParams()}
	f.Params.Add("tag", sub.ourTag)
	req.AppendHeader(f)
	t := &sip.ToHeader{Address: aor, Params: sip.NewParams()}
	t.Params.Add("tag", sub.ueTag)
	req.AppendHeader(t)
	id := sip.CallIDHeader(sub.callID)
	req.AppendHeader(&id)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: sip.NOTIFY})
	req.AppendHeader(sip.NewHeader("Contact", "<sip:scscf."+dom+">"))
	req.AppendHeader(sip.NewHeader("Event", "reg"))
	req.AppendHeader(sip.NewHeader("Subscription-State", n.State))
	ct := sip.ContentTypeHeader("application/reginfo+xml")
	req.AppendHeader(&ct)
	req.SetBody([]byte(b.String()))

	ctx, cancel := context.WithTimeout(context.Background(), 64*sip.T1)
	defer cancel()
	tx, err := c.begin(ctx, req, ue)
	if err != nil {
		return
	}
	defer tx.Terminate()
	for {
		select {
		case r := <-tx.Responses():
			if r.StatusCode >= 200 {
				c.logResponse(s, r, false)
				return
			}
			continue
		case <-tx.Done():
		case <-ctx.Done():
		}
		// An unanswered NOTIFY ends the subscription (RFC 6665 4.2.2).
		c.mu.Lock()
		s.responses = append(s.responses, "408 NOTIFY")
		if s.sub == sub {
			s.sub = nil
		}
		c.mu.Unlock()
		return
	}
}
