package ims

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"

	"github.com/f0rmatting/haobot/internal/agent/aka"
	"github.com/f0rmatting/haobot/internal/agent/imsnet"
	"github.com/f0rmatting/haobot/internal/agent/simims"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

func TestMain(m *testing.M) {
	sip.SetTimers(20*time.Millisecond, 160*time.Millisecond, 200*time.Millisecond)
	if os.Getenv("SIP_LOG") == "" {
		sip.SetDefaultLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	lasting = 500 * time.Millisecond
	pendingFor, saGrace = 300*time.Millisecond, 200*time.Millisecond
	os.Exit(m.Run())
}

const (
	testIMSI   = "460000000001001"
	testIMEI   = "866000000001001"
	testNumber = "13800001001"
)

var (
	ueAddr    = netip.MustParseAddr("fd8a:2::1")
	pcscfAddr = netip.MustParseAddr("fd8a:1::1")
)

func key(s string) (k [16]byte) {
	b, _ := hex.DecodeString(s)
	copy(k[:], b)
	return k
}

var (
	simK   = key("465b5ce8b199b49faa5f0a2ee238a6bc")
	simOPc = key("cd63cb71954a9f4e48a5994e37a02baf")
)

type softAuth struct{ sim *aka.SoftSIM }

func (s softAuth) Authenticate(_ context.Context, rand, autn [16]byte) (aka.Result, error) {
	return s.sim.Authenticate(rand, autn)
}

// tapped is a plain SIP request the UE sent to port 5060.
type tapped struct {
	req   *sip.Request
	proto string // "UDP" or "TCP"
	size  int
}

// tap copies the plain SIP requests the UE sends to port 5060, over UDP or
// TCP.
type tap struct {
	imsnet.PacketLink
	cut    atomic.Bool  // drops everything the UE sends
	lost   atomic.Bool  // drops what the UE sends over its TCP connections, until it makes a new one; without encryption only
	pieces atomic.Int32 // IPv6 fragments the UE got
	mu     sync.Mutex
	sent   []tapped
	stream map[uint16][]byte // TCP bytes so far, by source port
}

func (t *tap) ReadPacket(b []byte) (int, error) {
	n, err := t.PacketLink.ReadPacket(b)
	if n > 6 && b[6] == 44 {
		t.pieces.Add(1)
	}
	return n, err
}

func (t *tap) WritePacket(pkt []byte) error {
	if t.cut.Load() {
		return nil
	}
	if t.lost.Load() && len(pkt) > 62 && pkt[6] == 50 && pkt[len(pkt)-13] == 6 { // ESP: SPI, sequence number, then TCP
		if pkt[40+8+13] != 2 { // SYN
			return nil
		}
		t.lost.Store(false)
	}
	if len(pkt) > 60 && binary.BigEndian.Uint16(pkt[42:]) == 5060 {
		t.mu.Lock()
		switch pkt[6] {
		case 17:
			t.take(pkt[48:], "UDP")
		case 6:
			if t.stream == nil {
				t.stream = map[uint16][]byte{}
			}
			src := binary.BigEndian.Uint16(pkt[40:])
			buf := append(t.stream[src], pkt[40+int(pkt[52]>>4)*4:]...)
			t.stream[src] = buf
			if t.take(buf, "TCP") {
				delete(t.stream, src)
			}
		}
		t.mu.Unlock()
	}
	return t.PacketLink.WritePacket(pkt)
}

// take records a request if data holds a whole one; t.mu is held.
func (t *tap) take(data []byte, proto string) bool {
	end := bytes.Index(data, []byte("\r\n\r\n"))
	if end < 0 {
		return false
	}
	m, err := sip.ParseMessage(data)
	if err != nil {
		return false
	}
	req, ok := m.(*sip.Request)
	if !ok {
		return true
	}
	if n := req.ContentLength(); n != nil && len(data) < end+4+int(*n) {
		return false
	}
	t.sent = append(t.sent, tapped{req, proto, len(data)})
	return true
}

func (t *tap) Close() error { return t.PacketLink.(io.Closer).Close() }

type env struct {
	ua   *UA
	core *simims.Core
	sim  *aka.SoftSIM
	tap  *tap
	st   *imsnet.Stack
	spis chan [2]uint32
	ctx  context.Context
	stop context.CancelFunc
	done chan error
}

type options struct {
	core   simims.Config
	pcscf  netip.Addr
	sqn    uint64 // SoftSIM's starting SQN
	noRun  bool
	isim   *Identity // the SIM's ISIM identities, used and wanted by the core
	config func(*Config)
	alive  time.Duration // imsnet.Config.KeepAlive
}

func setup(t *testing.T, o options) *env {
	t.Helper()
	ueEnd, coreEnd := imsnet.Pipe()
	if o.core.SAGrace == 0 {
		o.core.SAGrace = saGrace
	}
	core, err := simims.New(o.core, coreEnd)
	if err != nil {
		t.Fatal(err)
	}
	core.AddSubscriber(testIMSI, testNumber, simK, simOPc)
	identity := Identity{IMSI: testIMSI, IMEI: testIMEI}
	if o.isim != nil {
		identity = *o.isim
		core.SetIdentities(testIMSI, identity.IMPI(), identity.Domain(), []string{identity.IMPU()})
	}
	tp := &tap{PacketLink: ueEnd}
	st, err := imsnet.New(tp, imsnet.Config{Addr: ueAddr, MTU: 1400, KeepAlive: o.alive})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{core: core, sim: &aka.SoftSIM{K: simK, OPc: simOPc}, tap: tp, st: st, spis: make(chan [2]uint32, 64), done: make(chan error, 1)}
	e.sim.SetSQN(o.sqn)
	if !o.pcscf.IsValid() {
		o.pcscf = pcscfAddr
	}
	cfg := Config{
		Identity: identity, Net: st, PCSCF: []netip.Addr{o.pcscf},
		Auth: softAuth{e.sim}, Backoff: []time.Duration{50 * time.Millisecond},
		SPIs: func() (uint32, uint32) {
			c, s := defaultSPIs()
			select {
			case e.spis <- [2]uint32{c, s}:
			default:
			}
			return c, s
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if os.Getenv("SIP_LOG") != "" {
		cfg.Log = slog.Default()
	}
	if o.config != nil {
		o.config(&cfg)
	}
	if e.ua, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.ctx, e.stop = ctx, cancel
	if !o.noRun {
		go func() { e.done <- e.ua.Run(ctx) }()
	}
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-e.done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Run did not return")
		}
		st.Close()
		core.Close()
	})
	return e
}

// subscribed reports whether the UA has a subscription.
func (e *env) subscribed() bool {
	e.ua.mu.Lock()
	defer e.ua.mu.Unlock()
	return e.ua.reg != nil && e.ua.reg.sub.live() && !e.ua.reg.sub.asking
}

// subscribeSteps sets the waits after SUBSCRIBEs that failed.
func subscribeSteps(t *testing.T, steps ...time.Duration) {
	saved := subscribeBackoff
	subscribeBackoff = steps
	t.Cleanup(func() { subscribeBackoff = saved })
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func count(list []string, s string) int {
	n := 0
	for _, v := range list {
		if v == s {
			n++
		}
	}
	return n
}

func TestRegisterSucceeds(t *testing.T) {
	e := setup(t, options{})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	st := e.ua.State()
	if !slices.Contains(st.IMPUs, "tel:+8613800001001") || st.Err != "" || time.Until(st.Until) < time.Hour {
		t.Fatalf("state %+v", st)
	}
	waitFor(t, time.Second, "SUBSCRIBE", func() bool { return len(e.core.Requests(testNumber)) >= 3 })
	got := e.core.Requests(testNumber)
	if want := []string{"REGISTER plain", "REGISTER esp", "SUBSCRIBE esp"}; !slices.Equal(got[:3], want) {
		t.Fatalf("requests %q", got)
	}
	if !e.core.Registered(testNumber) {
		t.Fatal("core does not see the registration")
	}
	if n := e.st.SADB().Len(); n != 4 {
		t.Fatalf("%d SAs", n)
	}
}

func TestRejectRegister(t *testing.T) {
	e := setup(t, options{})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	if r := e.core.LastRegister(testNumber); r == nil || r.GetHeader("Authorization") == nil {
		t.Fatalf("last REGISTER %v", r)
	}
	waitFor(t, time.Second, "SUBSCRIBE", func() bool { return len(e.core.Requests(testNumber)) >= 3 }) // or no NOTIFY goes out
	e.core.RejectRegister(403)
	e.core.Deregister(testNumber)
	waitFor(t, 3*time.Second, "the 403", func() bool { return strings.Contains(e.ua.State().Err, "403") })
	e.core.RejectRegister(0)
	waitFor(t, 3*time.Second, "registration again", func() bool { return e.ua.State().Registered })
}

// A SIM with an ISIM registers with its identities, in every place the
// network looks.
func TestRegisterWithISIM(t *testing.T) {
	const home, impi, impu = "gd.ims.example.org", "8613800001001@gd.ims.example.org", "sip:+8613800001001@gd.ims.example.org"
	id, err := Identity{IMSI: testIMSI, IMEI: testIMEI}.WithISIM(impi, home, []string{impu})
	if err != nil {
		t.Fatal(err)
	}
	e := setup(t, options{isim: &id})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	r := e.core.LastRegister(testNumber)
	cred, err := digest.ParseCredentials(sipnet.Value(r, "Authorization"))
	if err != nil || cred.Username != impi || cred.Realm != home || cred.URI != "sip:"+home {
		t.Fatalf("Authorization %+v, %v", cred, err)
	}
	if r.Recipient.String() != "sip:"+home || r.To().Address.String() != impu || r.From().Address.String() != impu {
		t.Fatalf("REGISTER %s from %s to %s", r.Recipient.String(), r.From().Address.String(), r.To().Address.String())
	}
}

// Identities the network does not register: the challenge goes well, then
// 404 with Retry-After, which the UA keeps to.
func TestRetryAfterHonoured(t *testing.T) {
	id, err := Identity{IMSI: testIMSI, IMEI: testIMEI}.WithISIM("a@b.example", "b.example", []string{"sip:a@b.example"})
	if err != nil {
		t.Fatal(err)
	}
	var tr traces
	e := setup(t, options{isim: &id, config: func(c *Config) {
		c.Identity = Identity{IMSI: testIMSI, IMEI: testIMEI}
		c.Trace = tr.add
	}})
	waitFor(t, 3*time.Second, "the 404", func() bool { return strings.Contains(e.ua.State().Err, "404") })
	if got := e.ua.State().Err; !strings.Contains(got, "797 秒后再试") {
		t.Fatalf("error %q", got)
	}
	if d := time.Until(e.ua.cfg.Waits.Until()); d < 790*time.Second || d > 797*time.Second {
		t.Fatalf("retry in %v", d)
	}
	n := len(e.core.Requests(testNumber))
	time.Sleep(300 * time.Millisecond) // the backoff alone is 50 ms
	if got := e.core.Requests(testNumber); n != 2 || len(got) != n {
		t.Fatalf("requests %q", got)
	}
	if !strings.Contains(strings.Join(tr.all(), "\n"), "· 挑战：realm 和归属域不一样，qop 有，opaque 有") {
		t.Fatalf("trace:\n%s", strings.Join(tr.all(), "\n"))
	}
}

func TestRetryAfterForms(t *testing.T) {
	for v, want := range map[string]time.Duration{
		"797": 797 * time.Second, "5 (busy)": 5 * time.Second, "60;duration=10": time.Minute, "2000000000": maxRetryAfter,
		"": 0, "soon": 0, "-3": 0, "99999999999": 0,
	} {
		resp := sip.NewResponse(503, "Service Unavailable")
		if v != "" {
			resp.AppendHeader(sip.NewHeader("Retry-After", v))
		}
		var no refusal
		if err := rejected(resp); !errors.As(err, &no) || no.after != want {
			t.Errorf("%q: %v", v, no.after)
		}
	}
}

func TestChallengeQOP(t *testing.T) {
	nonce := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for qop, want := range map[string]struct{ qop, fails bool }{
		"":                       {},
		`,qop=""`:                {},
		`,qop="auth"`:            {qop: true},
		`,qop=auth`:              {qop: true},
		`,qop="auth-int, auth"`:  {qop: true},
		`,qop="auth-int"`:        {fails: true},
		`,qop="auth,auth-int"`:   {qop: true},
		`,opaque="x",qop="AUTH"`: {qop: true},
	} {
		resp := sip.NewResponse(401, "Unauthorized")
		resp.AppendHeader(sip.NewHeader("WWW-Authenticate", `Digest realm="h.example",nonce="`+nonce+`",algorithm=AKAv1-MD5`+qop))
		ch, err := parseChallenge(resp, "h.example")
		if (err != nil) != want.fails || ch.qop != want.qop {
			t.Errorf("%q: qop %v, %v", qop, ch.qop, err)
		}
	}
}

func TestChallengeWithoutQOP(t *testing.T) {
	var tr traces
	e := setup(t, options{core: simims.Config{NoQOP: true, Expires: 2}, config: func(c *Config) { c.Trace = tr.add }})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	if !strings.Contains(strings.Join(tr.all(), "\n"), "realm 和归属域一样，qop 无，opaque 有") {
		t.Fatalf("trace:\n%s", strings.Join(tr.all(), "\n"))
	}
	if a := sipnet.Value(e.core.LastRegister(testNumber), "Authorization"); strings.Contains(a, "qop") || strings.Contains(a, "nonce=\"\"") {
		t.Fatalf("Authorization %q", a)
	}
}

func TestFirstRegisterHeaders(t *testing.T) {
	e := setup(t, options{})
	waitFor(t, 3*time.Second, "first REGISTER", func() bool {
		e.tap.mu.Lock()
		defer e.tap.mu.Unlock()
		return len(e.tap.sent) > 0
	})
	e.tap.mu.Lock()
	first := e.tap.sent[0]
	e.tap.mu.Unlock()
	m := first.req
	if m.Method != sip.REGISTER || m.Recipient.String() != "sip:ims.mnc000.mcc460.3gppnetwork.org" {
		t.Fatalf("%s %s", m.Method, m.Recipient.String())
	}
	sc := parseMechanisms(headerValues(m, "Security-Client"))
	if len(sc) != 4 {
		t.Fatalf("Security-Client %q", headerValues(m, "Security-Client"))
	}
	for i, want := range offerAlgs {
		if sc[i].alg != want[0] || sc[i].ealg != want[1] || sc[i].spiC != sc[0].spiC || sc[i].portS != sc[0].portS {
			t.Fatalf("entry %d: %+v", i, sc[i])
		}
	}
	for _, h := range []string{"Require", "Proxy-Require"} {
		if !slices.Contains(sipnet.Values(m, h), "sec-agree") {
			t.Fatalf("%s: %q", h, sipnet.Value(m, h))
		}
	}
	if !slices.Contains(sipnet.Values(m, "Supported"), "path") {
		t.Fatalf("Supported: %q", sipnet.Value(m, "Supported"))
	}
	auth := sipnet.Value(m, "Authorization")
	cred, err := digest.ParseCredentials(auth)
	if err != nil || cred.Username != testIMSI+"@ims.mnc000.mcc460.3gppnetwork.org" || !strings.Contains(auth, `response=""`) || !strings.Contains(auth, `nonce=""`) {
		t.Fatalf("Authorization %q: %v", auth, err)
	}
	contact := sipnet.Value(m, "Contact")
	if !strings.Contains(contact, `+sip.instance="<urn:gsma:imei:86600000-000100-0>"`) ||
		!strings.Contains(contact, "3gpp-service.ims.icsi.mmtel") || strings.Contains(contact, "smsip") ||
		!strings.Contains(contact, "]:5060>") {
		t.Fatalf("Contact %q", contact)
	}
	if v := m.Via(); v == nil || v.Host != "fd8a:2::1" || v.Port != 5060 || v.Transport != first.proto {
		t.Fatalf("Via %v over %s", v, first.proto)
	}
	// RFC 3261 18.1.1: over UDP only within 200 bytes under the MTU.
	if over := first.size > sipnet.MaxUDP(1400); over != (first.proto == "TCP") {
		t.Fatalf("%d bytes over %s", first.size, first.proto)
	}
	if _, ok := m.Via().Params.Get("rport"); !ok {
		t.Fatalf("Via without rport: %v", m.Via())
	}
	if sipnet.Value(m, "Expires") != "600000" {
		t.Fatalf("Expires %q", sipnet.Value(m, "Expires"))
	}

}

func TestResync(t *testing.T) {
	e := setup(t, options{sqn: 1000})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	got := e.core.Requests(testNumber)
	if want := []string{"REGISTER plain", "REGISTER plain", "REGISTER esp"}; len(got) < 3 || !slices.Equal(got[:3], want) {
		t.Fatalf("requests %q", got)
	}
	if e.sim.SQN <= 1000 {
		t.Fatalf("SIM SQN %d", e.sim.SQN)
	}
}

func TestReregisterBeforeExpiry(t *testing.T) {
	e := setup(t, options{core: simims.Config{Expires: 2}})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	first := e.ua.State().Until
	if d := time.Until(first); d > 2*time.Second || d < time.Second {
		t.Fatalf("until in %v", d)
	}
	waitFor(t, 1500*time.Millisecond, "re-registration", func() bool {
		return count(e.core.Requests(testNumber), "REGISTER esp") >= 2
	})
	waitFor(t, 500*time.Millisecond, "new expiry", func() bool { return e.ua.State().Until.After(first) })
	if !e.ua.State().Registered {
		t.Fatal("not registered after refresh")
	}
	if n := count(e.core.Requests(testNumber), "REGISTER plain"); n != 1 {
		t.Fatalf("the refresh was refused: %d fresh registrations", n)
	}
}

func TestForceReauthKeepsRegistration(t *testing.T) {
	e := setup(t, options{core: simims.Config{Expires: 2}})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	e.ua.mu.Lock()
	firstPorts := e.ua.reg.sec.offer
	e.ua.mu.Unlock()
	e.core.ForceReauth(testNumber)
	before := len(e.core.Requests(testNumber))
	waitFor(t, 3*time.Second, "re-authentication", func() bool {
		return count(e.core.Requests(testNumber)[before:], "REGISTER esp") >= 2
	})
	waitFor(t, time.Second, "registered", func() bool { return e.ua.State().Registered && e.core.Registered(testNumber) })
	waitFor(t, 3*time.Second, "old SAs dropped", func() bool { return e.st.SADB().Len() == 4 })
	if got := e.core.Requests(testNumber)[before:]; slices.Contains(got, "REGISTER plain") {
		t.Fatalf("re-authentication fell back to a fresh registration: %q", got)
	}
	e.ua.mu.Lock()
	ports := e.ua.reg.sec.offer
	e.ua.mu.Unlock()
	if ports.uc == firstPorts.uc || ports.us != firstPorts.us {
		t.Fatalf("ports %+v then %+v: only the client port may change", firstPorts, ports)
	}
	waitFor(t, time.Second, "SUBSCRIBE", e.subscribed)
	before = len(e.core.Requests(testNumber))
	e.core.Deregister(testNumber)
	waitFor(t, 3*time.Second, "fresh registration", func() bool {
		return slices.Contains(e.core.Requests(testNumber)[before:], "REGISTER plain")
	})
}

// The network refuses the refresh of the subscription and then says the
// registration is over: that NOTIFY must not pass for a stray one, or the
// line would think itself registered until the next refresh, days later.
func TestNotifyAfterRefusedSubscribe(t *testing.T) {
	var tr traces
	e := setup(t, options{core: simims.Config{Expires: 2, RefuseResubscribe: true}, config: func(c *Config) { c.Trace = tr.add }})
	waitFor(t, 4*time.Second, "the refused SUBSCRIBE", func() bool { return tr.has("← 403") })
	waitFor(t, time.Second, "the failure to be taken in", func() bool {
		e.ua.mu.Lock()
		defer e.ua.mu.Unlock()
		return e.ua.reg != nil && e.ua.reg.subFails == 1
	})
	before := len(e.core.Requests(testNumber))
	e.core.Deregister(testNumber)
	waitFor(t, 700*time.Millisecond, "fresh registration", func() bool {
		return slices.Contains(e.core.Requests(testNumber)[before:], "REGISTER plain")
	})
}

// A refused SUBSCRIBE is tried again long before the next REGISTER.
func TestSubscribeRetried(t *testing.T) {
	subscribeSteps(t, 100*time.Millisecond)
	e := setup(t, options{core: simims.Config{Expires: 6, RefuseResubscribe: true}})
	waitFor(t, 3*time.Second, "the subscription", func() bool { return count(e.core.Requests(testNumber), "SUBSCRIBE esp") == 1 })
	e.ua.mu.Lock()
	r := e.ua.reg
	e.ua.mu.Unlock()
	waitFor(t, 5*time.Second, "the refresh", func() bool { return count(e.core.Requests(testNumber), "REGISTER esp") == 2 })
	waitFor(t, 2*time.Second, "three more SUBSCRIBEs", func() bool { return count(e.core.Requests(testNumber), "SUBSCRIBE esp") >= 4 })
	if n := count(e.core.Requests(testNumber), "REGISTER esp"); n != 2 {
		t.Fatalf("%d REGISTERs", n)
	}
	e.ua.mu.Lock()
	defer e.ua.mu.Unlock()
	if e.ua.reg != r || r.sub.ended || len(r.subIDs) != 1 {
		t.Fatalf("a 403 ended the subscription that still had time left: %+v", r)
	}
}

// A subscription shorter than the registration is refreshed in time, and
// one the network ends is made again.
func TestSubscriptionKeptUp(t *testing.T) {
	subscribeSteps(t, 100*time.Millisecond)
	e := setup(t, options{core: simims.Config{SubscribeExpires: 2}})
	waitFor(t, 5*time.Second, "the subscription's refresh", func() bool { return count(e.core.Requests(testNumber), "SUBSCRIBE esp") == 2 })
	e.core.EndSubscription(testNumber)
	waitFor(t, 700*time.Millisecond, "a new subscription", func() bool { return count(e.core.Requests(testNumber), "SUBSCRIBE esp") == 3 })
	waitFor(t, time.Second, "its answer", func() bool {
		e.ua.mu.Lock()
		defer e.ua.mu.Unlock()
		return e.ua.reg.sub.live() && len(e.ua.reg.subIDs) == 2
	})
	if n := count(e.core.Requests(testNumber), "REGISTER plain"); n != 1 || !e.ua.State().Registered {
		t.Fatalf("%d fresh registrations", n)
	}
}

// The NOTIFY that ends a subscription may overtake the answer to the
// SUBSCRIBE, the first or a refresh: it must not be lost.
func TestSubscriptionEndedBeforeAnswer(t *testing.T) {
	for name, nth := range map[string]int{"first": 1, "refresh": 2} {
		t.Run(name, func(t *testing.T) {
			subscribeSteps(t, 100*time.Millisecond)
			e := setup(t, options{core: simims.Config{SubscribeExpires: 2, FirstNotify: func(n int) simims.Notify {
				if n == nth {
					return simims.Notify{State: "terminated;reason=deactivated", Early: true}
				}
				return simims.Notify{}
			}}})
			// A new one, and not only the refresh of the one that has ended.
			waitFor(t, 6*time.Second, "a new one", func() bool {
				e.ua.mu.Lock()
				defer e.ua.mu.Unlock()
				return e.ua.reg != nil && len(e.ua.reg.subIDs) == 2 && count(e.core.Requests(testNumber), "SUBSCRIBE esp") > nth
			})
			if n := count(e.core.Requests(testNumber), "REGISTER plain"); n != 1 {
				t.Fatalf("%d fresh registrations", n)
			}
		})
	}
}

// A SUBSCRIBE answered 200 that gives no lasting subscription is a failure
// like a refusal: the waits grow, and the network's own word counts.
func TestSubscribeWaitsGrow(t *testing.T) {
	for name, c := range map[string]struct {
		state   string
		expires int
		want    int // SUBSCRIBEs before the hour's wait
	}{
		"ended":       {state: "terminated;reason=timeout", want: 2},
		"rejected":    {state: "terminated;reason=rejected", want: 1},
		"retry-after": {state: "terminated;reason=giveup;retry-after=3600", want: 1},
		"short":       {expires: 1, want: 2},
	} {
		t.Run(name, func(t *testing.T) {
			subscribeSteps(t, 50*time.Millisecond, time.Hour)
			if c.expires > 0 {
				saved := lasting
				lasting = time.Minute
				t.Cleanup(func() { lasting = saved })
			}
			e := setup(t, options{core: simims.Config{SubscribeExpires: c.expires, FirstNotify: func(int) simims.Notify {
				return simims.Notify{State: c.state}
			}}})
			waitFor(t, 3*time.Second, "the hour's wait", func() bool {
				e.ua.mu.Lock()
				defer e.ua.mu.Unlock()
				return e.ua.reg != nil && time.Until(e.ua.reg.subAt) > 50*time.Minute
			})
			time.Sleep(1200 * time.Millisecond)
			if n := count(e.core.Requests(testNumber), "SUBSCRIBE esp"); n != c.want {
				t.Fatalf("%d SUBSCRIBEs, want %d", n, c.want)
			}
		})
	}
}

// Once a subscription has lasted, an earlier failure no longer counts.
func TestSubscribeFailureForgotten(t *testing.T) {
	subscribeSteps(t, 50*time.Millisecond, time.Hour)
	e := setup(t, options{core: simims.Config{SubscribeExpires: 2, FirstNotify: func(n int) simims.Notify {
		if n == 1 {
			return simims.Notify{State: "terminated;reason=timeout"}
		}
		return simims.Notify{}
	}}})
	fails := func() int {
		e.ua.mu.Lock()
		defer e.ua.mu.Unlock()
		if e.ua.reg == nil {
			return -1
		}
		return e.ua.reg.subFails
	}
	waitFor(t, 3*time.Second, "the failure", func() bool { return fails() == 1 })
	waitFor(t, 3*time.Second, "the refresh", func() bool { return count(e.core.Requests(testNumber), "SUBSCRIBE esp") == 3 })
	waitFor(t, time.Second, "the failure forgotten", func() bool { return fails() == 0 })
}

// Neither a refresh of the registration nor the last NOTIFY of the old
// subscription cuts the wait after a refused SUBSCRIBE short.
func TestSubscribeWaitKept(t *testing.T) {
	subscribeSteps(t, time.Hour)
	e := setup(t, options{core: simims.Config{Expires: 2, RefuseResubscribe: true}})
	waitFor(t, 4*time.Second, "the refused SUBSCRIBE", func() bool { return count(e.core.Requests(testNumber), "SUBSCRIBE esp") == 2 })
	e.core.EndSubscription(testNumber)
	n := count(e.core.Requests(testNumber), "REGISTER esp")
	waitFor(t, 4*time.Second, "two refreshes", func() bool { return count(e.core.Requests(testNumber), "REGISTER esp") >= n+2 })
	time.Sleep(100 * time.Millisecond)
	if n := count(e.core.Requests(testNumber), "SUBSCRIBE esp"); n != 2 {
		t.Fatalf("%d SUBSCRIBEs", n)
	}
}

// newSAs has the network authenticate the UE again, and waits until that is
// done: the UE has not sent anything over the new SAs since.
func newSAs(t *testing.T, e *env) {
	t.Helper()
	e.ua.mu.Lock()
	first := e.ua.reg.sec
	e.ua.mu.Unlock()
	e.core.ForceReauth(testNumber)
	refreshNow(e)
	waitFor(t, 3*time.Second, "new SAs", func() bool {
		e.ua.mu.Lock()
		defer e.ua.mu.Unlock()
		return e.ua.reg.sec != first
	})
}

// refreshNow has the UE refresh its registration, whenever that is due.
func refreshNow(e *env) {
	e.ua.mu.Lock()
	r := e.ua.reg
	r.refreshAt = time.Now()
	e.ua.mu.Unlock()
	e.ua.trigger(kick{r: r})
}

// next reports whether the UE has answered a new challenge, with the network
// still to accept that.
func next(e *env) bool {
	e.ua.mu.Lock()
	defer e.ua.mu.Unlock()
	return e.ua.reg != nil && e.ua.reg.sec != nil && e.ua.reg.next != nil
}

// A connection the registration was made over will not last until the refresh
// an hour later: the network closes it, or forgets it without a word.
func TestConnectionGoneByRefresh(t *testing.T) {
	old := refreshRetry
	refreshRetry = 100 * time.Millisecond
	t.Cleanup(func() { refreshRetry = old })
	for _, forgotten := range []bool{false, true} {
		t.Run(fmt.Sprintf("forgotten %v", forgotten), func(t *testing.T) {
			e := registered(t, simims.Config{NullEnc: true})
			waitFor(t, 3*time.Second, "the subscription", e.subscribed)
			until := e.ua.State().Until
			if forgotten {
				e.tap.lost.Store(true)
			} else if !e.core.HangUp(testNumber) {
				t.Fatal("no connection to close")
			}
			time.Sleep(500 * time.Millisecond) // for the connection's reader
			if !forgotten {                    // a call finds out as well, and makes a new one
				dialActive(t, e)
				if err := e.ua.Hangup(ctxT(t)); err != nil {
					t.Fatal(err)
				}
				noCalls(t, e)
			}
			refreshNow(e)
			waitFor(t, 6*time.Second, "the refresh", func() bool { return e.ua.State().Until.After(until) })
			dialActive(t, e)
			if got := e.core.Requests(testNumber); count(got, "REGISTER plain") != 1 {
				t.Fatalf("requests %q", got)
			}
		})
	}
}

// The network cuts the registration short to have the UE authenticate again.
// It goes on sending over the old SAs, whose lifetime that never cuts (TS
// 33.203 7.4.1a), as nothing else of ours comes over the new ones.
func TestShortenedForReauth(t *testing.T) {
	for name, core := range map[string]simims.Config{"UDP": {}, "TCP": {TCP: true}} {
		t.Run(name, func(t *testing.T) {
			e := registered(t, core)
			waitFor(t, time.Second, "the subscription", e.subscribed)
			e.ua.mu.Lock()
			first := e.ua.reg.sec
			e.ua.mu.Unlock()
			e.core.ForceReauth(testNumber)
			e.core.Shorten(testNumber, 1)
			end := time.Now().Add(time.Second + saGrace)
			waitFor(t, 3*time.Second, "new SAs", func() bool { e.ua.mu.Lock(); defer e.ua.mu.Unlock(); return e.ua.reg.sec != first })
			time.Sleep(time.Until(end) + 200*time.Millisecond)
			if err := e.core.Invite(testNumber, caller); err != nil {
				t.Fatal(err)
			}
			callIs(t, e, Incoming)
			if d := e.st.Drops(); len(d) != 0 {
				t.Fatalf("dropped %v", d)
			}
		})
	}
}

// The UE is stopped, or refused, while the network decides on the answer to a
// new challenge: the number must not stay registered either way.
func TestEndDuringReauth(t *testing.T) {
	old := stopWait
	stopWait = time.Second
	t.Cleanup(func() { stopWait = old })
	for name, slow := range map[string]time.Duration{"answered in time": 200 * time.Millisecond, "answered late": 3 * time.Second, "refused": 0} {
		t.Run(name, func(t *testing.T) {
			var tr traces
			var e *env
			var asked atomic.Int32
			e = setup(t, options{noRun: true, config: func(c *Config) {
				c.Once = slow == 0
				c.Trace = func(s string) {
					tr.add(s)
					if slow == 0 && strings.Contains(s, "· 挑战") && asked.Add(1) == 2 {
						e.core.RejectRegister(403)
					}
					if strings.Contains(s, "← 403") {
						e.core.RejectRegister(0)
					}
				}
			}})
			go func() { e.done <- e.ua.Run(e.ctx) }()
			waitFor(t, 3*time.Second, "the subscription", e.subscribed)
			e.core.AnswerSlowly(slow)
			e.core.ForceReauth(testNumber)
			refreshNow(e)
			if slow > 0 {
				waitFor(t, 3*time.Second, "the answer to the challenge", func() bool { return count(e.core.Requests(testNumber), "REGISTER esp") == 3 })
				e.stop()
			}
			<-e.done
			e.done <- nil // for Cleanup
			if e.ua.Ending() != Deregistered || e.core.Registered(testNumber) {
				t.Fatalf("ending %v, registered at the core %v\n%s", e.ua.Ending(), e.core.Registered(testNumber), strings.Join(tr.all(), "\n"))
			}
		})
	}
}

// After a refused answer to a new challenge the UE registers afresh, and
// nothing of the refused SAs stays behind.
func TestRefusedReauthStartsAfresh(t *testing.T) {
	var e *env
	var asked atomic.Int32
	e = setup(t, options{noRun: true, config: func(c *Config) {
		c.Trace = func(s string) {
			if strings.Contains(s, "· 挑战") && asked.Add(1) == 2 {
				e.core.RejectRegister(403)
			}
			if strings.Contains(s, "← 403") {
				e.core.RejectRegister(0)
			}
		}
	}})
	go func() { e.done <- e.ua.Run(e.ctx) }()
	waitFor(t, 3*time.Second, "the subscription", e.subscribed)
	e.core.ForceReauth(testNumber)
	refreshNow(e)
	waitFor(t, 3*time.Second, "the fresh registration", func() bool {
		return asked.Load() == 3 && e.ua.State().Registered && e.core.Registered(testNumber)
	})
	if n := e.st.SADB().Len(); n != 4 {
		t.Fatalf("%d SAs", n)
	}
}

// As China Mobile's network was on 2026-12-22 on a live SIM: no qop, no
// opaque, no encryption, an hour's registration with a longer subscription,
// and NOTIFYs over UDP in pieces.
func TestLikeChinaMobile(t *testing.T) {
	old := pendingFor
	pendingFor = time.Second // what is under way over the old SAs comes in before they go
	t.Cleanup(func() { pendingFor = old })
	for name, reauth := range map[string]bool{"refresh": false, "refresh challenged": true} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, options{core: simims.Config{
				NoQOP: true, NoOpaque: true, NullEnc: true, LongUDP: true, Reauth: reauth, Expires: 3600, SubscribeExpires: 3761,
			}})
			waitFor(t, 3*time.Second, "the subscription", e.subscribed)
			e.ua.mu.Lock()
			in := time.Until(e.ua.reg.refreshAt)
			e.ua.mu.Unlock()
			if in < 2990*time.Second || in > 3000*time.Second {
				t.Fatalf("refresh in %v", in)
			}
			for i := range 3 {
				// The NOTIFY may come before the 200 to its SUBSCRIBE is taken
				// in, which sets until anew.
				waitFor(t, 3*time.Second, "the subscription", e.subscribed)
				e.ua.mu.Lock()
				e.ua.reg.sub.until = time.Now().Add(761 * time.Second) // as 50 minutes later
				e.ua.mu.Unlock()
				refreshNow(e)
				waitFor(t, 3*time.Second, "NOTIFY", func() bool { return count(e.core.Responses(testNumber), "200 NOTIFY") == i+2 })
			}
			waitFor(t, 5*time.Second, "old SAs dropped", func() bool { return e.st.SADB().Len() == 4 })
			if err := e.core.Invite(testNumber, caller); err != nil {
				t.Fatal(err)
			}
			callIs(t, e, Incoming)
			got := e.core.Requests(testNumber)
			if plain, sub, d := count(got, "REGISTER plain"), count(got, "SUBSCRIBE esp"), e.st.Drops(); plain != 1 || sub != 4 || e.tap.pieces.Load() == 0 || len(d) != 0 {
				t.Fatalf("requests %q, %d pieces, dropped %v", got, e.tap.pieces.Load(), d)
			}
			e.stop()
			e.done <- <-e.done // for Cleanup
			if e.ua.Ending() != Deregistered || e.core.Registered(testNumber) {
				t.Fatalf("ending %v", e.ua.Ending())
			}
		})
	}
}

// New SAs change nothing about where the network reaches us: the
// subscription goes on. Its next NOTIFY still comes over the old SAs, and
// our answer moves the network over to the new ones.
func TestSubscriptionOutlivesSAs(t *testing.T) {
	e := setup(t, options{core: simims.Config{Expires: 2, SubscribeExpires: 3600}})
	waitFor(t, 3*time.Second, "the subscription", e.subscribed)
	waitFor(t, time.Second, "NOTIFY", func() bool { return count(e.core.Responses(testNumber), "200 NOTIFY") == 1 })
	e.ua.mu.Lock()
	first := e.ua.reg.sec
	e.ua.mu.Unlock()
	newSAs(t, e)
	if n := e.st.SADB().Len(); n != 8 {
		t.Fatalf("%d SAs: the old ones are still needed", n)
	}
	e.core.Shorten(testNumber, 1)
	if got := e.core.Responses(testNumber); count(got, "200 NOTIFY") != 2 || slices.Contains(got, "408 NOTIFY") {
		t.Fatalf("answers %q", got)
	}
	if n := count(e.core.Requests(testNumber), "SUBSCRIBE esp"); n != 1 {
		t.Fatalf("%d SUBSCRIBEs", n)
	}
	before := len(e.core.Requests(testNumber))
	e.core.Deregister(testNumber)
	waitFor(t, 700*time.Millisecond, "fresh registration", func() bool {
		return slices.Contains(e.core.Requests(testNumber)[before:], "REGISTER plain")
	})
	waitFor(t, time.Second, "the new registration", func() bool { return e.ua.State().Registered })
	for name, port := range map[string]uint16{"client": first.uc, "server": first.us} {
		pc, err := e.st.ListenUDP(port)
		if err != nil {
			t.Fatalf("the old %s port is still open: %v", name, err)
		}
		pc.Close()
	}
}

// A network that ends every registration at once is asked once more, then
// after the waits; one that says it rejects us, after a wait only.
func TestRestartsBounded(t *testing.T) {
	for event, want := range map[string]int{"deactivated": 2, "rejected": 1, "probation": 1} {
		t.Run(event, func(t *testing.T) {
			e := setup(t, options{
				core: simims.Config{FirstNotify: func(int) simims.Notify {
					return simims.Notify{State: "terminated;reason=noresource", Event: event}
				}},
				config: func(c *Config) { c.Backoff = []time.Duration{time.Hour} },
			})
			waitFor(t, 3*time.Second, "the loss", func() bool { return strings.Contains(e.ua.State().Err, "网络通知登记已注销") })
			time.Sleep(200 * time.Millisecond)
			if n := count(e.core.Requests(testNumber), "REGISTER plain"); n != want {
				t.Fatalf("%d registrations, want %d", n, want)
			}
		})
	}
}

// A network may say how long to stay away when it ends a registration.
func TestProbationWaits(t *testing.T) {
	w := &Waits{}
	e := setup(t, options{
		core: simims.Config{FirstNotify: func(int) simims.Notify {
			return simims.Notify{State: "active", Event: "probation", After: 600}
		}},
		config: func(c *Config) { c.Waits = w },
	})
	waitFor(t, 3*time.Second, "the loss", func() bool { return strings.Contains(e.ua.State().Err, "网络通知登记已注销") })
	time.Sleep(200 * time.Millisecond) // several backoffs
	if n := count(e.core.Requests(testNumber), "REGISTER plain"); n != 1 {
		t.Fatalf("%d registrations", n)
	}
	if d := time.Until(w.Until()); d < 590*time.Second || d > 600*time.Second || !strings.Contains(e.ua.State().Err, "600 秒后再试") {
		t.Fatalf("waits %v: %s", d, e.ua.State().Err)
	}
}

// A network whose NOTIFYs give the registration less time than its 200 did,
// and that challenges every refresh: each refresh moves the ports and so
// the subscription, whose NOTIFY says the same again.
func TestShortenedLifetime(t *testing.T) {
	registers := func(e *env) int { return count(e.core.Requests(testNumber), "REGISTER esp") }
	t.Run("refreshed when due", func(t *testing.T) {
		e := setup(t, options{core: simims.Config{Reauth: true, ReportExpires: 3600}})
		left := func() (until, refresh time.Duration) {
			e.ua.mu.Lock()
			defer e.ua.mu.Unlock()
			if e.ua.reg == nil {
				return
			}
			return time.Until(e.ua.reg.until), time.Until(e.ua.reg.refreshAt)
		}
		waitFor(t, 3*time.Second, "the shorter time", func() bool { until, _ := left(); return until > 0 && until <= time.Hour })
		if until, refresh := left(); until < time.Hour-5*time.Second || refresh > 50*time.Minute || refresh < 50*time.Minute-5*time.Second {
			t.Fatalf("ends in %v, refreshed in %v", until, refresh)
		}
		time.Sleep(2 * lasting)
		if n := registers(e); n != 1 {
			t.Fatalf("%d protected REGISTERs", n)
		}
	})
	t.Run("short", func(t *testing.T) {
		start := time.Now()
		e := setup(t, options{core: simims.Config{Reauth: true, ReportExpires: 2}})
		waitFor(t, 3*time.Second, "registration", func() bool { return registers(e) == 1 })
		time.Sleep(700 * time.Millisecond)
		if n := registers(e); n != 1 && time.Since(start) < time.Second {
			t.Fatalf("%d protected REGISTERs before half the time", n)
		}
		waitFor(t, 3*time.Second, "the refresh", func() bool { return registers(e) > 1 && e.ua.State().Registered })
	})
	t.Run("at once", func(t *testing.T) {
		now := time.Now()
		r := &registration{since: now, until: now.Add(time.Hour), refreshAt: now.Add(50 * time.Minute)}
		r.shorten(now)
		if d := r.refreshAt.Sub(now); d != lasting/2 {
			t.Fatalf("refreshed after %v", d)
		}
		r = &registration{since: now.Add(-time.Hour), until: now.Add(time.Hour), refreshAt: now}
		if r.shorten(now.Add(time.Minute)); !r.refreshAt.Equal(now) {
			t.Fatalf("a refresh already due moved by %v", r.refreshAt.Sub(now))
		}
	})
}

// lifetime is what the UA thinks is left of its registration.
func (e *env) lifetime() time.Duration {
	e.ua.mu.Lock()
	defer e.ua.mu.Unlock()
	if e.ua.reg == nil {
		return 0
	}
	return time.Until(e.ua.reg.until)
}

// A NOTIFY that shortens the lifetime counts also when it overtakes the 200
// of a refresh, but no longer after the next one.
func TestShortenedDuringRefresh(t *testing.T) {
	var tr traces
	var e *env
	var answers atomic.Int32
	e = setup(t, options{core: simims.Config{Bindings: func(contact string, expires int) []string {
		if answers.Add(1) == 2 { // the 200 to the first refresh comes after this
			e.core.Shorten(testNumber, 3600)
		}
		return []string{fmt.Sprintf("<%s>;expires=%d", contact, expires)}
	}}, config: func(c *Config) { c.Trace = tr.add }})
	waitFor(t, 3*time.Second, "the subscription", func() bool { return tr.has("← NOTIFY") && e.subscribed() })
	refresh := func() {
		e.ua.mu.Lock()
		r := e.ua.reg
		r.refreshAt = time.Now()
		e.ua.mu.Unlock()
		e.ua.trigger(kick{r: r})
	}
	registers := func() int { return count(e.core.Requests(testNumber), "REGISTER esp") }

	before := len(tr.all())
	refresh()
	waitFor(t, 3*time.Second, "its 200", func() bool { return strings.Contains(strings.Join(tr.all()[before:], "\n"), "← 200") })
	got := strings.Join(tr.all()[before:], "\n")
	if n := strings.Index(got, "← NOTIFY"); n < 0 || n > strings.Index(got, "← 200") {
		t.Fatalf("the NOTIFY did not come first:\n%s", got)
	}
	waitFor(t, 3*time.Second, "the shorter time", func() bool { return e.lifetime() <= time.Hour })
	time.Sleep(100 * time.Millisecond) // nothing puts it back
	if d := e.lifetime(); d > time.Hour || d < time.Hour-10*time.Second {
		t.Fatalf("ends in %v", d)
	}

	refresh()
	waitFor(t, 3*time.Second, "the full lifetime", func() bool { return registers() == 3 && e.lifetime() > 100*time.Hour })
}

// The challenge comes, and then no connection for the answer: nothing was
// sent that could have registered us, so there is nothing to undo.
func TestUnsentRegister(t *testing.T) {
	var e *env
	e = setup(t, options{noRun: true, config: func(c *Config) {
		c.Once = true
		c.Trace = func(line string) {
			if strings.HasPrefix(line, "· 挑战") {
				e.tap.cut.Store(true)
			}
		}
	}})
	err := e.ua.Run(e.ctx)
	e.done <- nil // for Cleanup
	if got := e.core.Requests(testNumber); err == nil || e.ua.Ending() != NothingLeft || len(got) != 1 {
		t.Fatalf("Run = %v, ending %v, requests %q", err, e.ua.Ending(), got)
	}
}

// failingSIM answers the first challenge only.
type failingSIM struct {
	Authenticator
	n atomic.Int32
}

func (s *failingSIM) Authenticate(ctx context.Context, rand, autn [16]byte) (aka.Result, error) {
	if s.n.Add(1) > 1 {
		return aka.Result{}, aka.ErrMACFailure
	}
	return s.Authenticator.Authenticate(ctx, rand, autn)
}

// A refresh that fails ends the registration for us, not for the network:
// the UA must take it back, or say that it could not.
func TestFailedRefreshUndone(t *testing.T) {
	for name, c := range map[string]struct {
		fail func(*env)
		want Ending
	}{
		"SIM":        {func(e *env) { e.core.ForceReauth(testNumber) }, Deregistered},
		"unanswered": {func(e *env) { e.core.AnswerSlowly(3 * time.Second) }, Deregistered},
		"refused":    {func(e *env) { e.core.RejectRegister(403) }, Unconfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, options{noRun: true, core: simims.Config{Expires: 2}, config: func(cfg *Config) {
				cfg.Once, cfg.Auth = true, &failingSIM{Authenticator: cfg.Auth}
			}})
			over := make(chan error, 1)
			go func() { over <- e.ua.Run(e.ctx) }()
			e.done <- nil // for Cleanup
			waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
			c.fail(e)
			select {
			case err := <-over:
				if err == nil || e.ua.Ending() != c.want || e.core.Registered(testNumber) != (c.want == Unconfirmed) {
					t.Fatalf("Run = %v, ending %v, registered at the core %v", err, e.ua.Ending(), e.core.Registered(testNumber))
				}
			case <-time.After(8 * time.Second):
				t.Fatal("Run did not return")
			}
		})
	}
}

// There is nothing to take back of a registration the network has ended:
// not when it refuses the next one, nor when it refuses a refresh that was
// already due.
func TestEndedNotUndone(t *testing.T) {
	expires0 := func(tr *traces) bool {
		return strings.Contains(strings.Join(tr.all(), "\n"), "→ REGISTER；Expires 0；")
	}
	t.Run("the next refused", func(t *testing.T) {
		var tr traces
		e := setup(t, options{config: func(c *Config) { c.Trace, c.Backoff = tr.add, []time.Duration{time.Hour} }})
		waitFor(t, 3*time.Second, "the subscription", func() bool { return tr.has("← NOTIFY") })
		id := Identity{IMSI: testIMSI, IMEI: testIMEI}
		e.core.SetIdentities(testIMSI, id.IMPI(), id.Domain(), []string{"sip:other@" + id.Domain()})
		e.core.Deregister(testNumber)
		waitFor(t, 3*time.Second, "the refusal", func() bool { return strings.Contains(e.ua.State().Err, "404") })
		if n := count(e.core.Requests(testNumber), "REGISTER esp"); n != 2 || expires0(&tr) || e.ua.Ending() != NothingLeft {
			t.Fatalf("%d protected REGISTERs, ending %v\n%s", n, e.ua.Ending(), strings.Join(tr.all(), "\n"))
		}
	})
	t.Run("a refresh refused", func(t *testing.T) {
		var tr traces
		var e *env
		var checks atomic.Int32
		e = setup(t, options{noRun: true, core: simims.Config{Expires: 2}, config: func(c *Config) {
			c.Trace, c.Once = tr.add, true
			c.Precheck = func(context.Context) error {
				if checks.Add(1) == 2 { // before the refresh
					e.core.Deregister(testNumber)
					// It returns when the UE has answered, which it does first.
					waitFor(t, 3*time.Second, "the end", func() bool { e.ua.mu.Lock(); defer e.ua.mu.Unlock(); return e.ua.reg.over })
					e.core.RejectRegister(403)
				}
				return nil
			}
		}})
		err := e.ua.Run(e.ctx)
		e.done <- nil // for Cleanup
		if err == nil || !strings.Contains(err.Error(), "403") || expires0(&tr) || e.ua.Ending() != NothingLeft {
			t.Fatalf("Run = %v, ending %v\n%s", err, e.ua.Ending(), strings.Join(tr.all(), "\n"))
		}
	})
	t.Run("a refresh accepted after all", func(t *testing.T) {
		e := setup(t, options{})
		waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
		e.ua.mu.Lock()
		r := e.ua.reg
		r.over, r.refreshAt = true, time.Now()
		e.ua.mu.Unlock()
		e.ua.trigger(kick{r: r})
		waitFor(t, 3*time.Second, "the refresh", func() bool { e.ua.mu.Lock(); defer e.ua.mu.Unlock(); return !r.over })
		e.stop()
		e.done <- <-e.done // for Cleanup
		if e.ua.Ending() != Deregistered || e.core.Registered(testNumber) {
			t.Fatalf("ending %v", e.ua.Ending())
		}
	})
}

// The UA is stopped while the network decides on the REGISTER that answers
// its challenge: it must not leave the number registered.
func TestStoppedWhileRegistering(t *testing.T) {
	old := stopWait
	stopWait = time.Second
	t.Cleanup(func() { stopWait = old })
	for name, c := range map[string]struct {
		slow time.Duration
		cut  bool
		want Ending
		oks  int // 200s heard
	}{
		"answered in time": {slow: 200 * time.Millisecond, want: Deregistered, oks: 2},
		"answered late":    {slow: 3 * time.Second, want: Deregistered, oks: 1},
		"no more answers":  {slow: 3 * time.Second, cut: true, want: Unconfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			var tr traces
			e := setup(t, options{noRun: true, config: func(c *Config) { c.Trace = tr.add }})
			e.core.AnswerSlowly(c.slow)
			go func() { e.done <- e.ua.Run(e.ctx) }()
			waitFor(t, 3*time.Second, "the core's side", func() bool { return e.core.Registered(testNumber) })
			e.tap.cut.Store(c.cut)
			e.stop()
			select {
			case err := <-e.done:
				e.done <- err // for Cleanup
			case <-time.After(8 * time.Second):
				t.Fatal("Run did not return")
			}
			if got := e.ua.Ending(); got != c.want || (e.core.Registered(testNumber) != (c.want == Unconfirmed)) {
				t.Fatalf("ending %v, registered at the core %v\n%s", got, e.core.Registered(testNumber), strings.Join(tr.all(), "\n"))
			}
			// The deregistration must not overtake the REGISTER it undoes.
			if n := strings.Count(strings.Join(tr.all(), "\n"), "← 200"); n != c.oks {
				t.Fatalf("%d answers heard, want %d\n%s", n, c.oks, strings.Join(tr.all(), "\n"))
			}
			if n := count(e.core.Requests(testNumber), "SUBSCRIBE esp"); n != 0 {
				t.Fatalf("%d SUBSCRIBEs", n)
			}
		})
	}
}

// No answer at all to that REGISTER: the network may have taken it, so the
// UA deregisters before it goes on or gives up.
func TestUnansweredRegisterUndone(t *testing.T) {
	e := setup(t, options{noRun: true, config: func(c *Config) { c.Once = true }})
	e.core.AnswerSlowly(64*sip.T1 + 500*time.Millisecond)
	err := e.ua.Run(e.ctx)
	e.done <- nil // for Cleanup
	if err == nil || e.ua.Ending() != Deregistered || e.core.Registered(testNumber) {
		t.Fatalf("Run = %v, ending %v, registered at the core %v", err, e.ua.Ending(), e.core.Registered(testNumber))
	}
}

// Once: Run returns why the registration failed, or was lost, and does not
// try again.
func TestOnce(t *testing.T) {
	for name, c := range map[string]struct {
		reject bool
		want   string
	}{"refused": {true, "404 Not Found"}, "lost": {false, "网络通知登记已注销"}} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, options{noRun: true, config: func(c *Config) { c.Once = true }})
			if c.reject {
				e.core.RejectRegister(404)
			}
			over := make(chan error, 1)
			go func() { over <- e.ua.Run(e.ctx) }()
			e.done <- nil // for Cleanup
			if !c.reject {
				waitFor(t, 3*time.Second, "the subscription", func() bool { return count(e.core.Requests(testNumber), "SUBSCRIBE esp") == 1 })
				waitFor(t, time.Second, "its answer", func() bool {
					e.ua.mu.Lock()
					defer e.ua.mu.Unlock()
					return e.ua.reg.sub.live()
				})
				e.core.Deregister(testNumber)
			}
			select {
			case err := <-over:
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("Run = %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Run did not return")
			}
			if n := count(e.core.Requests(testNumber), "REGISTER plain"); n != 1 || e.ua.State().Registered || e.ua.Ending() != NothingLeft {
				t.Fatalf("%d REGISTERs, %+v, ending %v", n, e.ua.State(), e.ua.Ending())
			}
		})
	}
}

// brokenSIM cannot answer a challenge.
type brokenSIM struct{}

func (brokenSIM) Authenticate(context.Context, [16]byte, [16]byte) (aka.Result, error) {
	return aka.Result{}, aka.ErrMACFailure
}

// What the challenge asks for is traced also when the SIM refuses it.
func TestChallengeTracedBeforeSIM(t *testing.T) {
	var tr traces
	e := setup(t, options{config: func(c *Config) { c.Trace, c.Auth = tr.add, brokenSIM{} }})
	waitFor(t, 3*time.Second, "the failure", func() bool { return strings.Contains(e.ua.State().Err, "SIM 认为网络的鉴权数据不对") })
	if !tr.has("· 挑战：realm 和归属域一样，qop 有") {
		t.Fatalf("trace:\n%s", strings.Join(tr.all(), "\n"))
	}
}

// Two "registration ended" NOTIFYs, the second while the UA is starting
// over: it must not cut a Retry-After short, nor end the registration that
// follows.
func TestLateKick(t *testing.T) {
	for name, reject := range map[string]bool{"refused": true, "accepted": false} {
		t.Run(name, func(t *testing.T) {
			var ua atomic.Pointer[UA]
			var old atomic.Pointer[registration]
			e := setup(t, options{config: func(c *Config) {
				c.Precheck = func(context.Context) error {
					if r := old.Swap(nil); r != nil {
						ua.Load().trigger(kick{r: r, full: true})
					}
					return nil
				}
			}})
			waitFor(t, 3*time.Second, "SUBSCRIBE", func() bool { return len(e.core.Requests(testNumber)) == 3 })
			waitFor(t, time.Second, "the subscription", func() bool {
				e.ua.mu.Lock()
				defer e.ua.mu.Unlock()
				return e.ua.reg.sub.live()
			})
			e.ua.mu.Lock()
			r := e.ua.reg
			e.ua.mu.Unlock()
			ua.Store(e.ua)
			old.Store(r)
			want := []string{"REGISTER plain", "REGISTER esp", "SUBSCRIBE esp"}
			if reject {
				e.core.RejectRegisterFor(404, 797*time.Second)
				want = want[:1]
			}
			e.core.Deregister(testNumber)
			waitFor(t, 3*time.Second, "the new attempt", func() bool { return len(e.core.Requests(testNumber)) >= 3+len(want) })
			time.Sleep(400 * time.Millisecond)
			if got := e.core.Requests(testNumber)[3:]; !slices.Equal(got, want) {
				t.Fatalf("requests %q", got)
			}
		})
	}
}

// A P-CSCF that is overloaded is left alone; the other one is not.
func TestRetryAfterOfOnePCSCF(t *testing.T) {
	other := netip.MustParseAddr("fd8a:1::99")
	for _, c := range []struct {
		code   int
		pcscf  []netip.Addr
		others bool
	}{
		{503, []netip.Addr{pcscfAddr, other}, true},
		{503, []netip.Addr{pcscfAddr}, false},
		{404, []netip.Addr{pcscfAddr, other}, false},
	} {
		t.Run(fmt.Sprint(c.code, len(c.pcscf)), func(t *testing.T) {
			var tr traces
			e := setup(t, options{noRun: true, config: func(cfg *Config) { cfg.PCSCF, cfg.Trace = c.pcscf, tr.add }})
			e.core.RejectRegisterFor(c.code, time.Hour)
			go func() { e.done <- e.ua.Run(e.ctx) }()
			waitFor(t, 3*time.Second, "the refusal", func() bool { return e.ua.State().Err != "" })
			if held := !e.ua.cfg.Waits.Until().IsZero(); held == c.others || e.ua.State().Refused != (c.code == 404) {
				t.Fatalf("state %+v, until %v", e.ua.State(), e.ua.cfg.Waits.Until())
			}
			sent := func() (n int) {
				for _, l := range tr.all() {
					if strings.HasPrefix(l, "→ REGISTER") {
						n++
					}
				}
				return n
			}
			if c.others {
				waitFor(t, 3*time.Second, "the other P-CSCF to be asked", func() bool { return sent() > 1 })
			}
			time.Sleep(300 * time.Millisecond) // several backoffs
			if n := sent(); (n > 1) != c.others || len(e.core.Requests(testNumber)) != 1 {
				t.Fatalf("%d REGISTERs, %q at the refusing P-CSCF", n, e.core.Requests(testNumber))
			}
		})
	}
}

func TestNotifyTerminatedReregisters(t *testing.T) {
	e := setup(t, options{})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	waitFor(t, time.Second, "SUBSCRIBE", func() bool { return len(e.core.Requests(testNumber)) >= 3 })
	firstSPI := <-e.spis
	e.core.Deregister(testNumber)
	waitFor(t, 3*time.Second, "fresh registration", func() bool {
		got := e.core.Requests(testNumber)
		return len(got) >= 5 && slices.Equal(got[3:5], []string{"REGISTER plain", "REGISTER esp"})
	})
	waitFor(t, time.Second, "registered", func() bool { return e.ua.State().Registered && e.core.Registered(testNumber) })
	next := <-e.spis
	if next == firstSPI {
		t.Fatal("the fresh registration reused the SPIs")
	}
	if n := e.st.SADB().Len(); n != 4 {
		t.Fatalf("%d SAs", n)
	}
}

func TestPCSCFUnreachableBackoff(t *testing.T) {
	e := setup(t, options{pcscf: netip.MustParseAddr("fd8a:1::99")})
	waitFor(t, 3*time.Second, "error state", func() bool { return e.ua.State().Err != "" })
	if e.ua.State().Registered {
		t.Fatal("registered with nobody")
	}
	select {
	case err := <-e.done:
		t.Fatalf("Run returned %v", err)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestRunStopsAndDeregisters(t *testing.T) {
	e := setup(t, options{})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	e.stop()
	select {
	case err := <-e.done:
		if err != nil {
			t.Fatal(err)
		}
		e.done <- nil // for Cleanup
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return in 2 s")
	}
	if e.core.Registered(testNumber) {
		t.Fatal("no Expires 0 REGISTER reached the core")
	}
	if n := e.st.SADB().Len(); n != 0 {
		t.Fatalf("%d SAs left", n)
	}
}

func TestPlainRequestNotDelivered(t *testing.T) {
	e := setup(t, options{})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	// A request from the network in the clear to 5060 must not reach the
	// UA: it is dropped unanswered.
	for _, tcp := range []bool{false, true} {
		res, err := e.core.SendOptions(context.Background(), netip.AddrPortFrom(ueAddr, 5060), tcp)
		if err == nil {
			t.Fatalf("tcp %v: got %d %s", tcp, res.StatusCode, res.Reason)
		}
		if !errors.Is(err, sip.ErrTransactionTimeout) {
			t.Fatalf("tcp %v: %v", tcp, err)
		}
	}
	if !e.ua.State().Registered {
		t.Fatal("registration lost")
	}
}

func TestPrecheckBlocksRegister(t *testing.T) {
	var blocked atomic.Bool
	blocked.Store(true)
	e := setup(t, options{config: func(c *Config) {
		c.Precheck = func(context.Context) error {
			if blocked.Load() {
				return errors.New("模组自带的 IMS 还就绪")
			}
			return nil
		}
	}})
	waitFor(t, 3*time.Second, "the refusal", func() bool { return strings.Contains(e.ua.State().Err, "还就绪") })
	time.Sleep(200 * time.Millisecond) // several backoffs
	if got := e.core.Requests(testNumber); len(got) != 0 {
		t.Fatalf("sent %q while blocked", got)
	}
	blocked.Store(false)
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
}

func TestPrecheckDeregistersOnRefresh(t *testing.T) {
	var blocked atomic.Bool
	e := setup(t, options{core: simims.Config{Expires: 2}, config: func(c *Config) {
		c.Precheck = func(context.Context) error {
			if blocked.Load() {
				return errors.New("模组自带的 IMS 还就绪")
			}
			return nil
		}
	}})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	blocked.Store(true)
	before := count(e.core.Requests(testNumber), "REGISTER esp")
	waitFor(t, 3*time.Second, "the refusal", func() bool { return strings.Contains(e.ua.State().Err, "还就绪") })
	if e.core.Registered(testNumber) {
		t.Fatal("still registered at the core")
	}
	// The deregistration went out; no refresh did.
	if got := count(e.core.Requests(testNumber), "REGISTER esp"); got != before+1 {
		t.Fatalf("%d protected REGISTERs after the block, want the deregistration only", got-before)
	}
}

func TestUALogMasksErrors(t *testing.T) {
	var buf strings.Builder
	var mu sync.Mutex
	w := writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) })
	e := setup(t, options{pcscf: netip.MustParseAddr("fd8a:1::99"), config: func(c *Config) {
		c.Log = slog.New(slog.NewTextHandler(w, nil))
	}})
	waitFor(t, 3*time.Second, "error state", func() bool { return e.ua.State().Err != "" })
	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if !strings.Contains(out, "IMS 登记失败") || strings.Contains(out, "fd8a:") {
		t.Fatalf("log %s", out)
	}
	if strings.Contains(e.ua.State().Err, "fd8a:") {
		t.Fatalf("state %q", e.ua.State().Err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A check that could not be made puts a refresh off; it does not end the
// registration.
func TestPrecheckUnsurePutsRefreshOff(t *testing.T) {
	old := refreshRetry
	refreshRetry = 100 * time.Millisecond
	t.Cleanup(func() { refreshRetry = old })
	var calls atomic.Int32
	e := setup(t, options{core: simims.Config{Expires: 3}, config: func(c *Config) {
		c.Precheck = func(context.Context) error {
			if n := calls.Add(1); n == 2 || n == 3 {
				return Unsure{errors.New("读不到模组的 VoLTE 设置")}
			}
			return nil
		}
	}})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	first := e.ua.State().Until
	waitFor(t, 4*time.Second, "the refresh", func() bool { return e.ua.State().Until.After(first) })
	if calls.Load() < 4 {
		t.Fatalf("%d checks", calls.Load())
	}
	if !e.ua.State().Registered || e.ua.State().Err != "" || !e.core.Registered(testNumber) {
		t.Fatalf("state %+v", e.ua.State())
	}
	if got := count(e.core.Requests(testNumber), "REGISTER esp"); got != 2 {
		t.Fatalf("%d protected REGISTERs, want the first and one refresh", got)
	}
}

// The network's NOTIFY comes over UDP or TCP, short or in fragments, with a
// Via that names its other protected port: the answer must reach it there.
func TestNotifyAnswered(t *testing.T) {
	for name, core := range map[string]simims.Config{
		"answer to the Via port": {}, "answers by rport": {Rport: true}, "in fragments": {LongUDP: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t, options{core: core})
			waitFor(t, 3*time.Second, "an answer to NOTIFY", func() bool { return slices.Contains(e.core.Responses(testNumber), "200 NOTIFY") })
			e.core.Shorten(testNumber, 3600)
			if got := e.core.Responses(testNumber); count(got, "200 NOTIFY") != 2 || (e.tap.pieces.Load() > 0) != core.LongUDP {
				t.Fatalf("answers %q, %d fragments", got, e.tap.pieces.Load())
			}
			e.stop()
			e.done <- <-e.done // for Cleanup
			if d := e.st.Drops(); len(d) != 0 || e.ua.Ending() != Deregistered {
				t.Fatalf("dropped %v, ending %v", d, e.ua.Ending())
			}
		})
	}
}

// The lifetime is the one the 200 gives our binding, however it writes it
// and whatever else it lists.
func TestGranted(t *testing.T) {
	e := setup(t, options{noRun: true})
	e.done <- nil // for Cleanup
	inst := e.ua.cfg.Identity.Instance()
	const ours, others = "<sip:x@[fd8a:2::1]:31100>", "<sip:x@[fd8a:2::9]:5060>"
	for name, c := range map[string]struct {
		contact, expires string
		want             int
	}{
		"ours":                              {contact: ours + ";expires=100", want: 100},
		"the same phone's before":           {contact: others + `;+sip.instance="<` + inst + `>";expires=7`, want: 7},
		"ours, then an older one":           {contact: ours + ";expires=100, " + others + `;+sip.instance="<` + inst + `>";expires=7`, want: 100},
		"an older one, then ours":           {contact: others + `;+sip.instance="<` + inst + `>";expires=7, ` + ours + ";expires=100", want: 100},
		"another phone's":                   {contact: others + ";expires=7", expires: "50", want: 50},
		"capitals and spaces":               {contact: ours + "; Expires=100", expires: "50", want: 100},
		"in the header":                     {contact: ours, expires: "50", want: 50},
		"ended":                             {contact: ours + ";expires=0", expires: "50", want: 0},
		"in the header, not an older one's": {contact: ours + ", " + others + `;+sip.instance="<` + inst + `>";expires=0`, expires: "50", want: 50},
		"nowhere: what we asked for":        {contact: ours, want: e.ua.cfg.Expires},
	} {
		resp := sip.NewResponse(200, "OK")
		resp.AppendHeader(sip.NewHeader("Contact", c.contact))
		if c.expires != "" {
			resp.AppendHeader(sip.NewHeader("Expires", c.expires))
		}
		if got := e.ua.granted(resp, 31100); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}

// A 200 the UA cannot use may have registered the number all the same.
func TestUnusable200Undone(t *testing.T) {
	e := setup(t, options{noRun: true, config: func(c *Config) { c.Once = true }, core: simims.Config{
		Bindings: func(contact string, _ int) []string { return []string{"<" + contact + ">;expires=0"} },
	}})
	err := e.ua.Run(e.ctx)
	e.done <- nil // for Cleanup
	if err == nil || !strings.Contains(err.Error(), "有效期是 0") || e.ua.Ending() != Deregistered || e.core.Registered(testNumber) {
		t.Fatalf("Run = %v, ending %v, registered at the core %v", err, e.ua.Ending(), e.core.Registered(testNumber))
	}
}

// The network may challenge the deregistration too, and the SIM may even be
// out of step by then.
func TestChallengedEnd(t *testing.T) {
	for name, sqn := range map[string]uint64{"in step": 0, "out of step": 5000} {
		t.Run(name, func(t *testing.T) {
			var tr traces
			e := setup(t, options{config: func(c *Config) { c.Trace = tr.add }})
			e.core.ChallengeEnd()
			waitFor(t, 3*time.Second, "the subscription", e.subscribed)
			if sqn > 0 {
				e.sim.SetSQN(sqn)
			}
			e.stop()
			e.done <- <-e.done // for Cleanup
			want := 3          // one to register, two to end it
			if sqn > 0 {
				want++
			}
			if n := count(e.core.Requests(testNumber), "REGISTER esp"); e.ua.Ending() != Deregistered || e.core.Registered(testNumber) || n != want {
				t.Fatalf("ending %v, %d REGISTERs\n%s", e.ua.Ending(), n, strings.Join(tr.all(), "\n"))
			}
			if n := e.st.SADB().Len(); n != 0 {
				t.Fatalf("%d SAs left", n)
			}
		})
	}
}
