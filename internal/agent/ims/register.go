package ims

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

const mmtelRef = `"urn%3Aurn-7%3A3gpp-service.ims.icsi.mmtel"`

// registration is one registration with one P-CSCF. Run's goroutine
// changes it with u.mu held; handlers read it with u.mu held.
type registration struct {
	pcscf   netip.Addr
	callID  string
	fromTag string
	cseq    uint32

	offer offer     // the Security-Client of this exchange
	sec   *secSet   // SAs requests go over; nil before a REGISTER over some was accepted
	next  *secSet   // SAs only the REGISTER that answers a challenge goes over, until it is accepted
	stale []*secSet // superseded SAs, see supersede
	saEnd time.Time // the end of the lifetime of sec, and of those it took over from

	routes    []string  // Service-Route
	impus     []string  // P-Associated-URI
	since     time.Time // when the network last accepted a REGISTER, or zero
	until     time.Time
	told      time.Time // the sooner end a NOTIFY has given since the last REGISTER, or zero
	refreshAt time.Time
	unsure    bool          // a REGISTER that may have registered us got no answer
	over      bool          // the network has ended it since
	leaving   bool          // we are ending it
	sub       *subscription // the latest one, also while asked for and once over
	subAt     time.Time     // when to SUBSCRIBE before refreshAt, or zero
	subHeld   bool          // subAt follows a failure: no SUBSCRIBE goes earlier
	subFails  int           // SUBSCRIBEs in a row that failed or gave a subscription that did not last
	subIDs    []string      // Call-IDs of the latest dialogs, also of refused SUBSCRIBEs
}

type subscription struct {
	callID, fromTag, toTag string
	cseq                   uint32
	target                 string
	routes                 []string
	since, until           time.Time     // when it was accepted and when it runs out; zero before
	asking                 bool          // a SUBSCRIBE in it is on its way
	ended                  bool          // the network ended it
	after                  time.Duration // once ended: how long the network wants no other
}

// live reports whether the network keeps the subscription.
func (s *subscription) live() bool {
	return s != nil && !s.ended && time.Now().Before(s.until)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// contactURI is our Contact URI on a port.
func (u *UA) contactURI(port uint16) sip.Uri {
	var uri sip.Uri
	sip.ParseUri("sip:"+u.cfg.Identity.IMSI+"@"+sipnet.HostPort(u.st.Addr(), port), &uri)
	return uri
}

// isOurContact reports whether a URI names our protected server port.
func (u *UA) isOurContact(uri sip.Uri, us uint16) bool {
	ap, ok := sipnet.URIAddrPort(uri)
	return ok && ap == netip.AddrPortFrom(u.st.Addr(), us)
}

func parseURI(s string) (sip.Uri, error) {
	var uri sip.Uri
	err := sip.ParseUri(strings.Trim(strings.TrimSpace(s), "<>"), &uri)
	return uri, err
}

func header(m sip.Message, name, value string) { m.AppendHeader(sip.NewHeader(name, value)) }

func (u *UA) trailer(req *sip.Request) {
	if u.cfg.AccessInfo != nil {
		if pani := u.cfg.AccessInfo(); pani != "" {
			header(req, "P-Access-Network-Info", pani)
		}
	}
	header(req, "User-Agent", u.cfg.UserAgent)
}

// path is the SAs the next REGISTER goes over, or nil. Until that is accepted
// everything else stays on the ones before (TS 33.203 7.4.1a).
func (r *registration) path() *secSet {
	if r.next != nil {
		return r.next
	}
	return r.sec
}

// advance makes the SAs of the last authentication the ones in use.
func (r *registration) advance() {
	if r.next == nil {
		return
	}
	if r.sec != nil {
		r.stale = append(r.stale, r.sec)
	}
	r.sec, r.next = r.next, nil
}

// registerRequest builds a REGISTER on the path r currently uses.
func (u *UA) registerRequest(r *registration, expires int, auth string) *sip.Request {
	port, sec := uint16(sipPort), r.path()
	if sec != nil {
		port = sec.us
	}
	r.cseq++
	req := sipnet.NewRequest(sip.REGISTER, sip.Uri{Scheme: "sip", Host: u.domain}, u.impu, u.impu, r.fromTag, "", r.callID, r.cseq)
	c := &sip.ContactHeader{Address: u.contactURI(port), Params: sip.NewParams()}
	c.Params.Add("+sip.instance", `"<`+u.cfg.Identity.Instance()+`>"`)
	c.Params.Add("+g.3gpp.icsi-ref", mmtelRef)
	c.Params.Add("audio", "")
	if u.cfg.SMS != nil {
		c.Params.Add("+g.3gpp.smsip", "") // TS 24.341 5.3.2.2
	}
	if expires == 0 {
		c.Params.Add("expires", "0")
	}
	req.AppendHeader(c)
	header(req, "Expires", strconv.Itoa(expires))
	header(req, "Supported", "path, sec-agree")
	header(req, "Require", "sec-agree")
	header(req, "Proxy-Require", "sec-agree")
	header(req, "Security-Client", r.offer.header())
	if sec != nil {
		for _, v := range sec.verify {
			header(req, "Security-Verify", v)
		}
	}
	header(req, "Authorization", auth)
	u.trailer(req)
	return req
}

// emptyAuth is the Authorization of a REGISTER before any challenge.
func (u *UA) emptyAuth() string {
	return `Digest username="` + u.cfg.Identity.IMPI() + `",realm="` + u.domain + `",nonce="",uri="sip:` + u.domain + `",response=""`
}

// digestAuth answers a challenge with the SIM's RES, for the first time or
// again, or, with AUTS, asks for a resynchronisation.
func (u *UA) digestAuth(ch *challenge, auts []byte) string {
	in := aka.DigestInput{
		Username: u.cfg.Identity.IMPI(), Realm: ch.realm, Nonce: ch.nonce, URI: "sip:" + u.domain, Method: "REGISTER",
		Password: ch.res,
	}
	if ch.qop {
		ch.nc++
		in.Qop, in.NC, in.CNonce = "auth", fmt.Sprintf("%08x", ch.nc), randomHex(8)
	}
	s := `Digest username="` + in.Username + `",realm="` + in.Realm + `",nonce="` + in.Nonce +
		`",uri="` + in.URI + `",response="` + aka.DigestResponse(in) + `",algorithm=AKAv1-MD5`
	if ch.qop {
		s += `,qop=auth,nc=` + in.NC + `,cnonce="` + in.CNonce + `"`
	}
	if ch.opaque != "" {
		s += `,opaque="` + ch.opaque + `"`
	}
	if auts != nil {
		s += `,auts="` + base64.StdEncoding.EncodeToString(auts) + `"`
	}
	return s
}

// sendRegister sends a REGISTER on r's path, in the clear to 5060 before
// there are any SAs.
func (u *UA) sendRegister(ctx context.Context, r *registration, req *sip.Request) (*sip.Response, error) {
	u.mu.Lock()
	sec := r.path()
	u.mu.Unlock()
	if sec == nil {
		return u.transact(ctx, req, unprotected, netip.AddrPortFrom(r.pcscf, sipPort))
	}
	return u.transact(ctx, req, sec.ports(), netip.AddrPortFrom(r.pcscf, sec.server.portS))
}

// registerFresh starts a new registration from scratch.
func (u *UA) registerFresh(ctx context.Context, pcscf netip.Addr) error {
	r := &registration{pcscf: pcscf, callID: randomHex(12), fromTag: sip.GenerateTagN(16)}
	var err error
	if r.offer, err = u.newOffer(r); err != nil {
		return err
	}
	u.mu.Lock()
	u.dropRegistration()
	u.reg = r
	req := u.registerRequest(r, u.cfg.Expires, u.emptyAuth())
	u.mu.Unlock()
	resp, err := u.sendRegister(ctx, r, req)
	if err != nil {
		return err
	}
	return u.answer(ctx, r, resp)
}

// refresh re-registers over the current SAs.
func (u *UA) refresh(ctx context.Context) error {
	u.mu.Lock()
	r := u.reg
	var err error
	if r.offer, err = u.newOffer(r); err != nil {
		u.mu.Unlock()
		return err
	}
	r.told = time.Time{}
	req := u.registerRequest(r, u.cfg.Expires, u.digestAuth(&r.sec.auth, nil))
	u.mu.Unlock()
	resp, err := u.sendRegister(ctx, r, req)
	if err != nil {
		return noAnswer{err}
	}
	return u.answer(ctx, r, resp)
}

// noAnswer is a refresh the network did not answer at all: nothing about
// the registration changed, so it can be tried again.
type noAnswer struct{ error }

func (e noAnswer) Unwrap() error { return e.error }

type challenge struct {
	realm, nonce string
	opaque       string // to send back as it came
	qop          bool   // the network offers qop: answer with qop=auth
	rand, autn   [16]byte

	res []byte // the SIM's answer
	nc  int    // how often it was given, with qop
}

// parseChallenge finds the AKAv1-MD5 challenge of a 401.
func parseChallenge(resp *sip.Response, domain string) (challenge, error) {
	for _, h := range resp.GetHeaders("WWW-Authenticate") {
		c, err := digest.ParseChallenge(h.Value())
		if err != nil || !strings.EqualFold(c.Algorithm, "AKAv1-MD5") {
			continue
		}
		ch := challenge{realm: c.Realm, nonce: c.Nonce}
		// With no qop offered, none may be answered (RFC 2617 3.2.2).
		if offered := strings.FieldsFunc(strings.Join(c.QOP, ","), func(r rune) bool { return r == ',' || r == ' ' }); len(offered) > 0 {
			if ch.qop = slices.ContainsFunc(offered, func(q string) bool { return strings.EqualFold(q, "auth") }); !ch.qop {
				return ch, errors.New("网络要求的鉴权保护（qop）不是 auth，不会应答")
			}
		}
		if !strings.ContainsAny(c.Opaque, "\"\\\r\n") {
			ch.opaque = c.Opaque
		}
		if ch.rand, ch.autn, err = aka.ParseNonce(ch.nonce); err != nil {
			return ch, err
		}
		if ch.realm == "" {
			ch.realm = domain
		}
		return ch, nil
	}
	return challenge{}, errors.New("网络的鉴权要求不是 AKAv1-MD5")
}

// describe says what the answer to a challenge depends on, quoting none
// of it.
func (u *UA) describe(ch challenge) string {
	pick := func(ok bool, yes, no string) string {
		if ok {
			return yes
		}
		return no
	}
	return "realm " + pick(strings.EqualFold(ch.realm, u.domain), "和归属域一样", "和归属域不一样") +
		"，qop " + pick(ch.qop, "有", "无") + "，opaque " + pick(ch.opaque != "", "有", "无")
}

// maxRetryAfter bounds a Retry-After, so a wrong one cannot silence the
// line for good.
const maxRetryAfter = 24 * time.Hour

// refusal is a final answer that turned a request down.
type refusal struct {
	code   int
	reason string
	after  time.Duration // Retry-After, or 0
}

func (e refusal) Error() string {
	return fmt.Sprintf("%d %s", e.code, e.reason) + waitNote(e.after)
}

// waitNote says how long the network wants us to wait, if it does.
func waitNote(after time.Duration) string {
	if after <= 0 {
		return ""
	}
	return fmt.Sprintf("（网络要求 %d 秒后再试）", int(after.Seconds()))
}

func rejected(resp *sip.Response) error {
	return refusal{code: resp.StatusCode, reason: resp.Reason, after: retryAfter(sipnet.Value(resp, "Retry-After"))}
}

// retryAfter reads a Retry-After: 797, or with a comment or parameters
// after the seconds. It is 0 when there is none.
func retryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if i := strings.IndexFunc(v, func(c rune) bool { return c < '0' || c > '9' }); i >= 0 {
		v = v[:i]
	}
	n, err := strconv.ParseUint(v, 10, 31)
	if err != nil {
		return 0
	}
	return min(time.Duration(n)*time.Second, maxRetryAfter)
}

// answer follows a REGISTER's response through challenges until the
// registration is accepted or fails.
func (u *UA) answer(ctx context.Context, r *registration, resp *sip.Response) error {
	for round := 0; ; round++ {
		switch {
		case resp.IsSuccess():
			return u.accepted(ctx, r, resp)
		case resp.StatusCode != 401:
			return fmt.Errorf("IMS 登记被拒：%w", rejected(resp))
		case round >= 4:
			return errors.New("IMS 鉴权来回次数太多")
		}
		req, resync, err := u.challenged(ctx, r, resp, u.cfg.Expires)
		if err != nil {
			return err
		}
		if resync {
			resp, err = u.sendRegister(ctx, r, req)
		} else {
			// The network may register us on this one: a UA stopped now
			// waits for the answer all the same, so it can deregister.
			longer, done := outlast(ctx)
			resp, err = u.sendRegister(longer, r, req)
			done()
			u.mu.Lock()
			r.unsure = err != nil && !errors.As(err, new(notSent))
			u.mu.Unlock()
		}
		if err != nil {
			return err
		}
		if resp.StatusCode == 401 && !resync {
			// Challenged again over the new SAs: the next ones need fresh
			// SPIs and ports.
			u.mu.Lock()
			r.offer, err = u.newOffer(r)
			u.mu.Unlock()
			if err != nil {
				return err
			}
		}
	}
}

// challenged has the SIM answer a 401 and builds the REGISTER that says so:
// over the new SAs, or, when the SIM's sequence number is ahead, on the same
// path to have the network catch up.
func (u *UA) challenged(ctx context.Context, r *registration, resp *sip.Response, expires int) (req *sip.Request, resync bool, err error) {
	ch, err := parseChallenge(resp, u.domain)
	if err != nil {
		return nil, false, err
	}
	if u.cfg.Trace != nil { // before the SIM's part, which may fail
		u.cfg.Trace("· 挑战：" + u.describe(ch))
	}
	res, err := u.cfg.Auth.Authenticate(ctx, ch.rand, ch.autn)
	if errors.Is(err, aka.ErrMACFailure) {
		if u.cfg.Identity.FromISIM() {
			return nil, false, errors.New("SIM 认为网络的鉴权数据不对（登记用的是 ISIM 的身份，鉴权是 USIM 算的，两边的密钥可能不一样）")
		}
		return nil, false, errors.New("SIM 认为网络的鉴权数据不对")
	}
	if err != nil {
		return nil, false, fmt.Errorf("SIM 鉴权：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err // stopped, and nothing is registered yet
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if res.AUTS != nil {
		// Out of sync: tell the network our SQN on the same path. The
		// P-CSCF may have set up SAs for the last offer already, so this
		// one is new (TS 24.229 5.1.1.5.3).
		if r.offer, err = u.newOffer(r); err != nil {
			return nil, false, err
		}
		return u.registerRequest(r, expires, u.digestAuth(&ch, res.AUTS)), true, nil
	}
	server := headerValues(resp, "Security-Server")
	mech, a, e, err := choose(parseMechanisms(server))
	if err != nil {
		return nil, false, err
	}
	ch.res = res.RES
	sec := &secSet{offer: r.offer, server: mech, pcscf: r.pcscf, verify: server, auth: ch}
	for _, port := range []uint16{sec.uc, sec.us} { // us may be open already
		if err := u.ep.Listen(port); err != nil {
			u.ep.Unlisten(sec.uc)
			return nil, false, err
		}
	}
	if err := sec.install(u.st.SADB(), u.st.Addr(), res, a, e); err != nil {
		u.dropSecSet(sec)
		return nil, false, err
	}
	if r.next != nil { // challenged again over them
		r.stale = append(r.stale, r.next)
	}
	r.next = sec
	return u.registerRequest(r, expires, u.digestAuth(&sec.auth, nil)), false, nil
}

// headerValues returns the values of every line of a header, as sent.
func headerValues(m sip.Message, name string) []string {
	var out []string
	for _, h := range m.GetHeaders(name) {
		out = append(out, strings.TrimSpace(h.Value()))
	}
	return out
}

// granted is how many seconds a 200 OK to REGISTER gives the binding with
// our protected server port us. It may list others of ours, such as the one
// the module made before, or not repeat our URI as we wrote it: then the
// one with our instance ID counts. A binding without expires has the
// Expires header's (RFC 3261 10.2.4).
func (u *UA) granted(resp *sip.Response, us uint16) int {
	header, same := u.cfg.Expires, -1
	if n, err := strconv.Atoi(sipnet.Value(resp, "Expires")); err == nil {
		header = n
	}
	for _, v := range sipnet.Values(resp, "Contact") {
		na, err := sipnet.ParseNameAddr(v)
		if err != nil {
			continue
		}
		life := header
		if e, ok := na.Param("expires"); ok {
			if n, err := strconv.Atoi(e); err == nil {
				life = n
			}
		}
		if u.isOurContact(na.URI, us) {
			return life
		}
		if inst, _ := na.Param("+sip.instance"); strings.EqualFold(inst, "<"+u.cfg.Identity.Instance()+">") {
			same = life
		}
	}
	if same >= 0 {
		return same
	}
	return header
}

// accepted takes in a 200 OK to REGISTER. When it cannot be used, the
// network may hold us registered all the same: unsure.
func (u *UA) accepted(ctx context.Context, r *registration, resp *sip.Response) error {
	u.mu.Lock()
	r.unsure = true
	r.advance()
	if r.sec == nil {
		u.mu.Unlock()
		return errors.New("网络没有要求 IPsec 就接受了登记")
	}
	us := r.sec.us
	u.mu.Unlock()
	expires := u.granted(resp, us)
	if expires <= 0 {
		return errors.New("网络给的登记有效期是 0")
	}
	var impus []string
	for _, v := range sipnet.Values(resp, "P-Associated-URI") {
		if na, err := sipnet.ParseNameAddr(v); err == nil {
			impus = append(impus, na.URI.String())
		}
	}
	routes := sipnet.Values(resp, "Service-Route")

	now := time.Now()
	u.mu.Lock()
	r.since, r.until, r.over, r.unsure = now, now.Add(time.Duration(expires)*time.Second), false, false
	r.refreshAt = refreshTime(now, r.until)
	if !r.told.IsZero() { // the NOTIFY overtook this 200
		r.shorten(r.told)
	}
	u.ending = NothingLeft
	r.impus, r.routes = impus, routes
	u.ep.Divert(us, r.sec.answers())
	// The SAs in use before last as long as the new ones, and none ends sooner
	// than was once set, whatever the network says of the registration later
	// (TS 24.229 5.1.1.4.2, 5.2.2.2; TS 33.203 7.4.1a).
	if end := now.Add(time.Duration(expires)*time.Second + saGrace); end.After(r.saEnd) {
		r.saEnd = end
	}
	r.sec.worked = true
	u.supersede(r)
	resubscribe := ctx.Err() == nil && !r.subHeld &&
		(!r.sub.live() || r.sub.until.Before(r.refreshAt.Add(time.Second)))
	u.state = State{Registered: true, IMPUs: slices.Clone(impus), Until: r.until}
	u.mu.Unlock()
	u.notify()
	u.log.Info("IMS 已登记", "有效期秒", expires)
	if resubscribe {
		u.subscribe(ctx, r)
	}
	return nil
}

// supersede sets when r's old SAs go, now that a REGISTER over the new ones
// was accepted. The P-CSCF keeps sending over the old ones until something
// else of ours comes over the new ones, or the old ones are about to end (TS
// 33.203 7.4.1a, 7.4.2a): so they go at r.saEnd, or pendingFor after heard
// sees it has gone over. SAs that no REGISTER was accepted over go at once.
// u.mu is held.
func (u *UA) supersede(r *registration) {
	r.stale = slices.DeleteFunc(r.stale, func(s *secSet) bool {
		if !s.worked {
			u.dropSecSet(s)
		}
		return !s.worked
	})
	for _, s := range r.stale {
		if s.drop != nil {
			continue
		}
		s.drop = time.AfterFunc(time.Until(r.saEnd), func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			if i := slices.Index(r.stale, s); i >= 0 {
				r.stale = slices.Delete(r.stale, i, i+1)
				u.dropSecSet(s)
			}
		})
	}
}

// heard is told of every message that came in. One over the newest SAs shows
// that the P-CSCF sends over them now.
func (u *UA) heard(local, remote net.Addr) {
	l, err := netip.ParseAddrPort(local.String())
	from, err2 := netip.ParseAddrPort(remote.String())
	if err != nil || err2 != nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	r := u.reg
	if r == nil || r.sec == nil || !(l.Port() == r.sec.uc || l.Port() == r.sec.us && from.Port() == r.sec.server.portC) {
		return
	}
	for _, s := range r.stale {
		if s.drop != nil && !s.moved && s.drop.Stop() {
			s.moved = true
			s.drop.Reset(pendingFor)
		}
	}
}

// refreshTime is when to refresh a registration that lasts until until:
// 600 s before, or half way when it is short (TS 24.229 5.1.1.4.1).
func refreshTime(now, until time.Time) time.Time {
	if life := until.Sub(now); life <= 1200*time.Second {
		return now.Add(life / 2)
	}
	return until.Add(-600 * time.Second)
}

// shorten takes in that the network lets the registration end at until. It
// reports false, and changes nothing, unless that is sooner than we thought
// by more than the time a NOTIFY is under way. The refresh moves up to its
// usual time before the end, as TS 34.229-1 clause 11 wants, but stays
// lasting/2 behind the last one: a network that says so after every
// REGISTER must not keep us sending them. u.mu is held.
func (r *registration) shorten(until time.Time) bool {
	if !until.Before(r.until.Add(-5 * time.Second)) {
		return false
	}
	r.until, r.told = until, until
	at := refreshTime(time.Now(), until)
	if first := r.since.Add(lasting / 2); at.Before(first) {
		at = first
	}
	if at.Before(r.refreshAt) {
		r.refreshAt = at
	}
	return true
}

// subscribeBackoff is how long after a failed SUBSCRIBE, or a subscription
// that did not last, the next one goes.
var subscribeBackoff = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour}

// subscribe subscribes to our registration state, or refreshes the
// subscription, and sets when to do so next. Without one the network could
// end the registration unnoticed, so a failure is retried and does not wait
// for the next REGISTER, which may be days away.
func (u *UA) subscribe(ctx context.Context, r *registration) {
	err := u.sendSubscribe(ctx, r)
	u.mu.Lock()
	defer u.mu.Unlock()
	sub, now := r.sub, time.Now()
	sub.asking = false
	r.subAt, r.subHeld = time.Time{}, false
	life := sub.until.Sub(now)
	switch {
	case err != nil:
	case sub.ended:
		err = errors.New("网络马上结束了订阅")
	case life < lasting/2:
		err = errors.New("网络给的订阅时间太短")
	default:
		if now.Sub(sub.since) >= lasting {
			r.subFails = 0
		}
		if sub.until.Before(r.refreshAt) { // shorter than the registration
			r.subAt = now.Add(max(life/2, life-600*time.Second))
		}
		return
	}
	var no refusal
	errors.As(err, &no)
	r.subscribeLater(max(no.after, sub.after))
	if ctx.Err() == nil {
		u.log.Warn("订阅登记状态失败，稍后再试", "err", err, "秒", int(time.Until(r.subAt).Seconds()))
	}
}

// subscribeLater puts the next SUBSCRIBE off by the next backoff step, and
// by after at least; u.mu is held.
func (r *registration) subscribeLater(after time.Duration) {
	wait := max(subscribeBackoff[min(r.subFails, len(subscribeBackoff)-1)], after)
	r.subFails++
	r.subAt, r.subHeld = time.Now().Add(wait), true
}

// publicID is the IMPU we use as ourselves: the first sip: one, else the
// first, else the one registered.
func (r *registration) publicID(fallback string) string {
	for _, p := range r.impus {
		if strings.HasPrefix(strings.ToLower(p), "sip:") {
			return p
		}
	}
	if len(r.impus) > 0 {
		return r.impus[0]
	}
	return fallback
}

// self is publicID as a URI; u.mu is held.
func (u *UA) self(r *registration) sip.Uri {
	uri, err := parseURI(r.publicID(u.cfg.Identity.IMPU()))
	if err != nil {
		return u.impu
	}
	return uri
}

// preloaded is the route set of a request outside a dialog: the P-CSCF's
// protected server port, then the Service-Route (TS 24.229 5.1.2A.1.1).
// u.mu is held.
func (r *registration) preloaded() []string {
	pcscf := "<sip:" + sipnet.HostPort(r.pcscf, r.sec.server.portS) + ";lr>"
	return append([]string{pcscf}, r.routes...)
}

// sendSubscribe sends one SUBSCRIBE (TS 24.229 5.1.1.3), in the dialog of
// the subscription while there is one.
func (u *UA) sendSubscribe(ctx context.Context, r *registration) error {
	u.mu.Lock()
	impu := u.self(r)
	sub := r.sub
	if !sub.live() {
		sub = &subscription{callID: randomHex(12), fromTag: sip.GenerateTagN(16), target: impu.String(), routes: r.preloaded()}
		r.sub = sub
		r.subIDs = append(r.subIDs, sub.callID)
		r.subIDs = r.subIDs[max(0, len(r.subIDs)-8):]
	}
	sub.cseq++
	sub.asking = true
	target, err := parseURI(sub.target)
	if err != nil {
		u.mu.Unlock()
		return errors.New("订阅目标不是合法的 SIP 地址") // the target is our IMPU: keep it out of errors
	}
	req := sipnet.NewRequest(sip.SUBSCRIBE, target, impu, impu, sub.fromTag, sub.toTag, sub.callID, sub.cseq)
	for _, rt := range sub.routes {
		header(req, "Route", rt)
	}
	req.AppendHeader(&sip.ContactHeader{Address: u.contactURI(r.sec.us)})
	header(req, "Event", "reg")
	header(req, "Expires", strconv.Itoa(u.cfg.Expires))
	header(req, "Accept", "application/reginfo+xml")
	u.toNetwork(req, r)
	to := netip.AddrPortFrom(r.pcscf, r.sec.server.portS)
	ports := r.sec.ports()
	u.mu.Unlock()

	resp, err := u.transact(ctx, req, ports, to)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		// Only a 481 ends the subscription; after any other answer it lasts
		// as long as it had left.
		u.mu.Lock()
		sub.ended = sub.ended || resp.StatusCode == 481
		u.mu.Unlock()
		return rejected(resp)
	}
	expires, err := strconv.Atoi(sipnet.Value(resp, "Expires"))
	if err != nil {
		expires = u.cfg.Expires
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if sub.toTag == "" {
		if t := resp.To(); t != nil {
			sub.toTag, _ = t.Params.Get("tag")
		}
		if c := resp.Contact(); c != nil {
			sub.target = c.Address.String()
		}
		if rr := sipnet.Values(resp, "Record-Route"); len(rr) > 0 {
			slices.Reverse(rr)
			sub.routes = rr
		}
	}
	now := time.Now()
	if sub.since.IsZero() {
		sub.since = now
	}
	sub.until = now.Add(time.Duration(expires) * time.Second)
	return nil
}

// reginfo is the body of a reg-event NOTIFY (RFC 3680).
type reginfo struct {
	Registrations []struct {
		AOR      string `xml:"aor,attr"`
		State    string `xml:"state,attr"`
		Contacts []struct {
			State      string `xml:"state,attr"`
			Event      string `xml:"event,attr"`
			Expires    string `xml:"expires,attr"`
			RetryAfter string `xml:"retry-after,attr"`
			URI        string `xml:"uri"`
		} `xml:"contact"`
	} `xml:"registration"`
}

func token(v string) string {
	t, _, _ := strings.Cut(v, ";")
	return strings.ToLower(strings.TrimSpace(t))
}

// subscriptionOver reads a Subscription-State: whether it ends the
// subscription, and how long the network wants no other (RFC 6665 4.1.3).
// After the reasons that ask for none at all we still try, at the longest
// step: without a subscription a lost registration goes unnoticed.
func subscriptionOver(v string) (over bool, after time.Duration) {
	state, params, _ := strings.Cut(v, ";")
	if token(state) != "terminated" {
		return false, 0
	}
	for p := range strings.SplitSeq(params, ";") {
		k, v, _ := strings.Cut(p, "=")
		switch token(k) {
		case "retry-after":
			after = max(after, retryAfter(v))
		case "reason":
			switch token(v) {
			case "rejected", "noresource", "invariant":
				after = max(after, subscribeBackoff[len(subscribeBackoff)-1])
			}
		}
	}
	return true, after
}

// handleNotify takes reg-event NOTIFYs: a terminated registration starts
// a fresh one, a shortened lifetime moves the refresh up, a terminated
// subscription starts a new one. One in the dialog of a SUBSCRIBE just
// refused counts too: a network that ends the registration may refuse the
// refresh first and send its NOTIFY after. So does one that comes before
// the answer to its SUBSCRIBE.
func (u *UA) handleNotify(req *sip.Request, tx sip.ServerTransaction) {
	if u.cfg.Trace != nil {
		u.cfg.Trace("← " + summarize(req, u.cfg.clean))
		u.cfg.Trace(fmt.Sprintf("· NOTIFY 从 %s 来，%d 字节", req.Transport(), len(req.String())))
	}
	if token(sipnet.Value(req, "Event")) != "reg" {
		tx.Respond(sip.NewResponseFromRequest(req, 489, "Bad Event", nil))
		return
	}
	tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
	var info reginfo
	if err := xml.Unmarshal(req.Body(), &info); err != nil {
		info = reginfo{}
	}

	u.mu.Lock()
	r := u.reg
	if r == nil || req.CallID() == nil || !slices.Contains(r.subIDs, req.CallID().Value()) {
		u.mu.Unlock()
		return
	}
	k, wake := kick{r: r}, false
	over, after := subscriptionOver(sipnet.Value(req, "Subscription-State"))
	if s := r.sub; over && s.callID == req.CallID().Value() && !s.ended {
		s.ended, s.after = true, after
		wake = !s.asking // for keep to see subAt
		switch {
		case s.asking: // subscribe goes on from here
		case r.subHeld: // a wait has begun already
			if at := time.Now().Add(after); r.subAt.Before(at) {
				r.subAt = at
			}
		default:
			if time.Since(s.since) >= lasting {
				r.subFails = 0
			}
			r.subscribeLater(after)
		}
	}
	ours := map[string]bool{strings.ToLower(u.cfg.Identity.IMPU()): true}
	for _, p := range r.impus {
		ours[strings.ToLower(p)] = true
	}
	until := r.until
	var us uint16
	if r.sec != nil {
		us = r.sec.us
	}
	for _, reg := range info.Registrations {
		if !ours[strings.ToLower(strings.TrimSpace(reg.AOR))] {
			continue
		}
		if strings.EqualFold(reg.State, "terminated") {
			k.full = true
		}
		for _, c := range reg.Contacts {
			uri, err := parseURI(c.URI)
			if err != nil || !u.isOurContact(uri, us) {
				continue
			}
			if strings.EqualFold(c.State, "terminated") {
				k.full = true
				k.after = max(k.after, retryAfter(c.RetryAfter))
				// The other reasons ask for a new registration now, or
				// are not about us (RFC 3680 5.1).
				k.later = k.later || k.after > 0 || strings.EqualFold(c.Event, "rejected") || strings.EqualFold(c.Event, "probation")
			}
			if n, err := strconv.ParseUint(c.Expires, 10, 32); err == nil {
				if at := time.Now().Add(time.Duration(n) * time.Second); at.Before(until) {
					until = at
				}
			}
		}
	}
	r.over = r.over || k.full
	shorter := !k.full && r.shorten(until)
	refreshIn, leaving := time.Until(r.refreshAt), r.leaving
	u.mu.Unlock()
	switch {
	case k.full && leaving:
		u.log.Info("网络通知 IMS 登记已注销")
	case k.full:
		u.log.Warn("网络通知 IMS 登记已注销，重新登记")
		u.trigger(k)
	case shorter:
		u.log.Info("网络缩短了 IMS 登记有效期", "多少秒后刷新", int(refreshIn.Seconds()))
		u.trigger(k)
	case wake:
		u.trigger(k)
	}
}

// unregister removes our registration, also one we only may have, waiting
// stopWait at most. The network may challenge this REGISTER like any other
// (TS 24.229 5.4.1.2.2): the answers get another stopWait in all.
func (u *UA) unregister() {
	u.mu.Lock()
	r := u.reg
	if r == nil || r.over || r.since.IsZero() && !r.unsure {
		u.mu.Unlock()
		return
	}
	u.ending, r.leaving = Unconfirmed, true
	if r.unsure { // over the SAs of the REGISTER that got no answer: it may have been lost, or accepted
		r.advance()
	}
	if r.next != nil { // refused
		r.stale, r.next = append(r.stale, r.next), nil
	}
	if r.sec == nil { // registered without IPsec, which we do not go on with
		u.mu.Unlock()
		return
	}
	// Every REGISTER offers SPIs and a client port not in use, this one too
	// (TS 24.229 5.1.1.6.2). Short of any, the old ones do.
	r.offer, _ = u.newOffer(r)
	req := u.registerRequest(r, 0, u.digestAuth(&r.sec.auth, nil))
	u.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), stopWait)
	defer cancel()
	resp, err := u.sendRegister(ctx, r, req)
	if err == nil && resp.StatusCode == 401 {
		ctx, cancel := context.WithTimeout(context.Background(), stopWait)
		defer cancel()
		// Once more after a resynchronisation.
		for again := true; again && err == nil && resp.StatusCode == 401; {
			if req, again, err = u.challenged(ctx, r, resp, 0); err == nil {
				resp, err = u.sendRegister(ctx, r, req)
			}
		}
	}
	if err == nil && !resp.IsSuccess() {
		err = rejected(resp)
	}
	if err != nil {
		u.log.Warn("IMS 注销没得到确认", "err", err)
		return
	}
	u.mu.Lock()
	u.ending = Deregistered
	u.mu.Unlock()
}
