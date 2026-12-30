package ims

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/f0rmatting/haobot/internal/agent/pdu"
	"github.com/f0rmatting/haobot/internal/agent/simims"
	"github.com/f0rmatting/haobot/internal/agent/sipnet"
)

// An SMS-DELIVER of "hellohello" from +31641600986 (a common example PDU),
// and its service centre +31624000000.
var (
	smsCentre = unhex("911326040000f0")
	deliver   = unhex("040b911346610089f60000208062917314080a" + "e8329bfd4697d9ec37")
)

const wantPDU = "07911326040000F0040B911346610089F60000208062917314080AE8329BFD4697D9EC37"

func unhex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// inbox is a Config.SMS that keeps what it gets.
type inbox struct {
	mu   sync.Mutex
	pdus []string
	err  error
}

func (b *inbox) take(_ context.Context, pdu string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return b.err
	}
	b.pdus = append(b.pdus, pdu)
	return nil
}

func (b *inbox) all() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.pdus)
}

// lockedBuffer is a log many goroutines write.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// texting sets up a registered UA that takes SMS into in.
func texting(t *testing.T, core simims.Config, in *inbox, more ...func(*Config)) *env {
	t.Helper()
	if core.AutoAnswer == 0 {
		core.AutoAnswer = 200 * time.Millisecond
	}
	e := setup(t, options{core: core, config: func(c *Config) {
		c.SMS = in.take
		for _, f := range more {
			f(c)
		}
	}})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	return e
}

// text delivers one short message and checks the UE took it.
func (e *env) text(t *testing.T) {
	t.Helper()
	if cause, err := e.core.DeliverSMS(testNumber, smsCentre, deliver); cause != 0 || err != nil {
		t.Fatalf("cause %d, %v", cause, err)
	}
}

func TestReceiveSMS(t *testing.T) {
	for name, core := range map[string]simims.Config{
		"UDP": {}, "TCP": {TCP: true}, "unencrypted": {NullEnc: true}, "no P-Asserted-Identity": {NoAsserted: true},
	} {
		t.Run(name, func(t *testing.T) {
			var in inbox
			e := texting(t, core, &in)
			if !e.core.TakesSMS(testNumber) {
				t.Fatal("the REGISTER does not say that the UE takes SMS")
			}
			e.text(t)
			if got := in.all(); !slices.Equal(got, []string{wantPDU}) {
				t.Fatalf("PDUs %q", got)
			}
			if seg, err := pdu.Decode(wantPDU); err != nil || seg.Text != "hellohello" || seg.Sender != "+31641600986" {
				t.Fatalf("decoded %+v, %v", seg, err)
			}
			if !slices.Contains(e.core.Requests(testNumber), "MESSAGE esp") || !slices.Contains(e.core.Responses(testNumber), "200 MESSAGE") {
				t.Fatalf("requests %q, responses %q", e.core.Requests(testNumber), e.core.Responses(testNumber))
			}
		})
	}
}

// The bytes of the reports, and what the network hears for a message that is
// not kept or not understood.
func TestSMSReports(t *testing.T) {
	long := append([]byte{1, 9, 0, 0, 200}, make([]byte, 199)...)
	for name, c := range map[string]struct {
		rp, report string
		full       bool // Config.SMS fails
		kept       string
	}{
		"kept":              {rp: "0105" + "07911326040000f0" + "00" + "03040506", report: "020541020000", kept: "07911326040000F0040506"},
		"no service centre": {rp: "01ff" + "00" + "00" + "03040506", report: "02ff41020000", kept: "00040506"},
		// Phase 2 phones take one with both addresses (TS 24.011 7.3.1).
		"both addresses":    {rp: "0105" + "0291f1" + "0291f2" + "03040506", report: "020541020000", kept: "0291F1040506"},
		"spare bits":        {rp: "f105" + "00" + "00" + "03040506", report: "020541020000", kept: "00040506"},
		"more after it":     {rp: "0105" + "00" + "00" + "03040506" + "ffff", report: "020541020000", kept: "00040506"},
		"not kept":          {rp: "0105" + "00" + "00" + "03040506", report: "0405016f", full: true},
		"cut short":         {rp: hex.EncodeToString(long), report: "04090160"},
		"no TPDU":           {rp: "0107" + "00" + "00" + "00", report: "04070160"},
		"no TPDU length":    {rp: "0107" + "00" + "00", report: "04070160"},
		"nothing after ref": {rp: "0107", report: "04070160"},
		"address too long":  {rp: "0107" + "ff91", report: "04070160"},
		"reserved type":     {rp: "0707" + "00", report: "04070161"},
		"type of a phone":   {rp: "0007" + "00" + "00" + "03040506", report: "04070161"},
		"nothing":           {rp: ""},
		"one byte":          {rp: "01"},
	} {
		t.Run(name, func(t *testing.T) {
			var in inbox
			if c.full {
				in.err = errors.New("disk full")
			}
			ua := &UA{cfg: Config{SMS: in.take}, log: slog.New(slog.DiscardHandler)}
			if got := hex.EncodeToString(ua.takeSMS(context.Background(), unhex(c.rp))); got != c.report {
				t.Fatalf("report %s, want %s", got, c.report)
			}
			want := []string{}
			if c.kept != "" {
				want = append(want, c.kept)
			}
			if got := in.all(); !slices.Equal(got, want) {
				t.Fatalf("kept %q, want %q", got, want)
			}
		})
	}
}

func TestSMSNotKept(t *testing.T) {
	in := inbox{err: errors.New("disk full")}
	e := texting(t, simims.Config{}, &in)
	if cause, err := e.core.DeliverSMS(testNumber, smsCentre, deliver); cause != 111 || err != nil {
		t.Fatalf("cause %d, %v", cause, err)
	}
}

// The network hears that a message was kept only after it was.
func TestSMSReportWaitsForStore(t *testing.T) {
	stored, release := make(chan struct{}), make(chan struct{})
	e := texting(t, simims.Config{}, &inbox{}, func(c *Config) {
		c.SMS = func(context.Context, string) error {
			close(stored)
			<-release
			return nil
		}
	})
	done := make(chan error, 1)
	go func() {
		cause, err := e.core.DeliverSMS(testNumber, smsCentre, deliver)
		if cause != 0 {
			err = errors.New("refused")
		}
		done <- err
	}()
	<-stored
	time.Sleep(50 * time.Millisecond)
	if slices.Contains(e.core.Requests(testNumber), "MESSAGE esp") {
		t.Error("reported before it was kept")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSMSDuringCall(t *testing.T) {
	var in inbox
	e := texting(t, simims.Config{}, &in)
	dialActive(t, e)
	e.text(t)
	callIs(t, e, Active)
	if len(in.all()) != 1 {
		t.Fatalf("PDUs %q", in.all())
	}
	if err := e.ua.Hangup(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	noCalls(t, e)
}

// Messages keep coming while refreshes replace the SAs.
func TestSMSAcrossRefreshes(t *testing.T) {
	var in inbox
	e := texting(t, simims.Config{Reauth: true}, &in)
	for i := range 4 {
		before := count(e.core.Requests(testNumber), "REGISTER esp")
		refreshNow(e)
		e.text(t) // while it goes on
		waitFor(t, 3*time.Second, "a refresh", func() bool {
			return count(e.core.Requests(testNumber), "REGISTER esp") >= before+2 && !next(e)
		})
		e.text(t)
		if got := len(in.all()); got != 2*i+2 {
			t.Fatalf("%d messages, want %d", got, 2*i+2)
		}
	}
}

func TestManySMSAtOnce(t *testing.T) {
	var in inbox
	e := texting(t, simims.Config{}, &in)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if cause, err := e.core.DeliverSMS(testNumber, smsCentre, deliver); cause != 0 || err != nil {
				t.Errorf("cause %d, %v", cause, err)
			}
		})
	}
	wg.Wait()
	if n := len(in.all()); n != 20 {
		t.Fatalf("%d messages", n)
	}
}

// A MESSAGE that carries no SMS is refused, and the log says what it was.
func TestMessageOfAnotherType(t *testing.T) {
	var in inbox
	var tr traces
	e := texting(t, simims.Config{}, &in, func(c *Config) { c.Trace = tr.add })
	status, _, err := e.core.SendMessage(ctxT(t), testNumber, "text/plain", []byte("你好"))
	if err != nil || status != 415 {
		t.Fatalf("status %d, %v", status, err)
	}
	if len(in.all()) != 0 || !tr.has("← MESSAGE；P-Asserted-Identity 2 条；Content-Type text/plain；正文 6 字节") {
		t.Fatalf("PDUs %q, traces %q", in.all(), tr.all())
	}
	// The type's case and parameters do not count.
	body := slices.Concat([]byte{1, 5, 0, 0, byte(len(deliver))}, deliver)
	status, report, err := e.core.SendMessage(ctxT(t), testNumber, "Application/vnd.3gpp.SMS; x=1", body)
	if err != nil || status != 200 || !bytes.Equal(report, []byte{2, 5, 0x41, 2, 0, 0}) {
		t.Fatalf("status %d, report %x, %v", status, report, err)
	}
}

// A UA with nowhere to put SMS does not ask for them, and says so when one
// comes all the same.
func TestNoSMS(t *testing.T) {
	var logs lockedBuffer
	e := setup(t, options{config: func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) }})
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	if e.core.TakesSMS(testNumber) {
		t.Error("the REGISTER says that the UE takes SMS")
	}
	if _, err := e.core.DeliverSMS(testNumber, smsCentre, deliver); err == nil || !strings.Contains(err.Error(), "501") {
		t.Fatalf("error %v", err)
	}
	if s := logs.String(); !strings.Contains(s, "网络发来不支持的请求") || !strings.Contains(s, "MESSAGE") {
		t.Fatalf("logs:\n%s", s)
	}
	// Nor does it send any: it would get no reports.
	if err := e.ua.SendSMS(ctxT(t), centreNumber, submitTPDU); err == nil || !strings.Contains(err.Error(), "没有登记短信功能") {
		t.Errorf("sending: error %v", err)
	}
	if n := count(e.core.Requests(testNumber), "MESSAGE esp"); n != 0 {
		t.Errorf("%d MESSAGEs sent", n)
	}
}

// What the log says about SMS has no numbers, addresses or text.
func TestSMSLogs(t *testing.T) {
	var in inbox
	var tr traces
	e := texting(t, simims.Config{}, &in, func(c *Config) { c.Trace = tr.add })
	e.text(t)
	waitFor(t, time.Second, "the answer to the report", func() bool { return tr.has("← 202 Accepted") })
	var got []string
	for _, l := range tr.all() {
		if strings.Contains(l, "MESSAGE") {
			got = append(got, l)
		}
	}
	if len(got) != 3 || got[0] != "← MESSAGE；P-Asserted-Identity 2 条；Content-Type application/vnd.3gpp.sms；正文 40 字节，RP-DATA" ||
		!strings.HasPrefix(got[1], "→ MESSAGE；Security-Verify ") || !strings.HasSuffix(got[1], "；Content-Type application/vnd.3gpp.sms；正文 6 字节，RP-ACK") ||
		!strings.HasPrefix(got[2], "· MESSAGE 走 UDP，") {
		t.Fatalf("traces %q", got)
	}
}

// The messages the network held back can come before its 200 to the REGISTER.
func TestSMSBeforeRegistered(t *testing.T) {
	var in inbox
	e := setup(t, options{noRun: true, config: func(c *Config) { c.SMS = in.take }})
	e.core.AnswerSlowly(400 * time.Millisecond)
	go func() { e.done <- e.ua.Run(e.ctx) }()
	waitFor(t, 3*time.Second, "the network to have us registered", func() bool { return e.core.Registered(testNumber) })
	waitFor(t, time.Second, "the message", func() bool {
		if e.ua.State().Registered {
			t.Fatal("the 200 came first")
		}
		go e.core.DeliverSMS(testNumber, smsCentre, deliver)
		time.Sleep(20 * time.Millisecond)
		return len(in.all()) > 0
	})
	waitFor(t, 3*time.Second, "the report", func() bool { return slices.Contains(e.core.Requests(testNumber), "MESSAGE esp") })
	if !e.ua.State().Registered {
		t.Error("reported before the 200")
	}
}

// Nothing waits for a registration that does not come.
func TestSMSReportGivesUp(t *testing.T) {
	was := reportWait
	reportWait = 100 * time.Millisecond
	defer func() { reportWait = was }()
	from := sip.Uri{Scheme: "sip", Host: "gw.example"}
	got := sipnet.NewRequest(sip.MESSAGE, from, from, from, "a", "", "id", 1)
	ua := &UA{log: slog.New(slog.DiscardHandler)}
	// With the SAs in use but the 200 not read yet, it is not known who we
	// are and by which route requests go.
	for _, r := range []*registration{{}, {sec: &secSet{}}} {
		ua.reg = r
		start := time.Now()
		if err := ua.reportSMS(context.Background(), got, []byte{2, 1}); !errors.Is(err, ErrNotRegistered) {
			t.Fatalf("error %v", err)
		}
		if d := time.Since(start); d < reportWait || d > time.Second {
			t.Errorf("gave up after %v", d)
		}
	}
	reportWait = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := ua.reportSMS(ctx, got, []byte{2, 1}); !errors.Is(err, ErrNotRegistered) || time.Since(start) > time.Second {
		t.Fatalf("error %v after %v", err, time.Since(start))
	}
	if !ua.mu.TryLock() {
		t.Error("the lock is still held")
	}
}

// The network may refuse a report, or the registration be gone by then.
func TestSMSReportFails(t *testing.T) {
	var in inbox
	e := texting(t, simims.Config{}, &in)
	got := sip.NewRequest(sip.MESSAGE, sip.Uri{Scheme: "sip", Host: "x"})
	got.AppendHeader(sip.NewHeader("P-Asserted-Identity", "<sip:ipsmgw.ims.mnc000.mcc460.3gppnetwork.org>"))
	id := sip.CallIDHeader("unheard-of")
	got.AppendHeader(&id)
	var no refusal
	if err := e.ua.reportSMS(ctxT(t), got, []byte{2, 1}); !errors.As(err, &no) || no.code != 488 {
		t.Fatalf("error %v", err)
	}
	e.stop()
	waitFor(t, 3*time.Second, "the end", func() bool { return !e.ua.State().Registered })
	if err := e.ua.reportSMS(ctxT(t), got, []byte{2, 1}); !errors.Is(err, ErrNotRegistered) {
		t.Fatalf("error %v", err)
	}
}

func TestSMSGateway(t *testing.T) {
	for _, c := range []struct {
		asserted []string
		want     string
	}{
		{[]string{"<sip:gw.example>"}, "sip:gw.example"},
		{[]string{"<tel:+8610086>, <sip:gw.example>"}, "sip:gw.example"},
		{[]string{"<tel:+8610086>", `"SC" <sip:+8613800@gw.example;user=phone>`}, "sip:+8613800@gw.example;user=phone"},
		{[]string{"<tel:+8610086>"}, "tel:+8610086"},
		{nil, "sip:from.example"},
		{[]string{"<>"}, "sip:from.example"},
	} {
		from := sip.Uri{Scheme: "sip", Host: "from.example"}
		req := sipnet.NewRequest(sip.MESSAGE, from, from, from, "a", "", "id", 1)
		for _, v := range c.asserted {
			req.AppendHeader(sip.NewHeader("P-Asserted-Identity", v))
		}
		uri, ok := smsGateway(req)
		if got := uri.String(); !ok || got != c.want {
			t.Errorf("%q gives %s, want %s", c.asserted, got, c.want)
		}
	}
}

// Closing does not wait for a message that is being kept, and one kept too
// late is not reported.
func TestStopWhileSMSIsKept(t *testing.T) {
	stored, release := make(chan context.Context, 1), make(chan struct{})
	e := texting(t, simims.Config{}, &inbox{}, func(c *Config) {
		c.SMS = func(ctx context.Context, _ string) error {
			stored <- ctx
			<-release
			return nil
		}
	})
	defer close(release)
	go e.core.DeliverSMS(testNumber, smsCentre, deliver)
	ctx := <-stored
	start := time.Now()
	e.stop()
	if err := <-e.done; err != nil {
		t.Fatal(err)
	}
	e.done <- nil // for the cleanup
	if d := time.Since(start); d > time.Second {
		t.Errorf("stopping took %v", d)
	}
	if ctx.Err() != nil {
		t.Error("the store was cut off as the UA stopped")
	}
	select {
	case <-ctx.Done():
	case <-time.After(stopWait + time.Second):
		t.Error("the store may go on for good")
	}
}

// Our own deregistration also brings a NOTIFY that the registration has
// ended: no reason to register again, and the log must not say so.
func TestNotifyOfOurOwnEnd(t *testing.T) {
	run := func(t *testing.T) (*env, func(string) bool) {
		var logs lockedBuffer
		e := setup(t, options{config: func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) }})
		waitFor(t, 3*time.Second, "the subscription", e.subscribed)
		return e, func(s string) bool { return strings.Contains(logs.String(), s) }
	}
	t.Run("while leaving", func(t *testing.T) {
		e, logged := run(t)
		e.ua.mu.Lock()
		e.ua.reg.leaving = true // as unregister has it until the network answers
		e.ua.mu.Unlock()
		e.core.Deregister(testNumber)
		waitFor(t, 3*time.Second, "the log", func() bool { return logged("登记已注销") })
		if logged("重新登记") {
			t.Error("the log says that we register again")
		}
	})
	// The whole way. The NOTIFY may lose against the end of Run, which then
	// has nothing to log.
	t.Run("deregistered", func(t *testing.T) {
		e, logged := run(t)
		e.stop()
		if err := <-e.done; err != nil {
			t.Fatal(err)
		}
		e.done <- nil // for the cleanup
		if logged("重新登记") {
			t.Error("the log says that we register again")
		}
	})
}

// Requests that come in the clear are dropped; the log has the first.
func TestPlainRequestIsLogged(t *testing.T) {
	var logs lockedBuffer
	ua := &UA{log: slog.New(slog.NewTextHandler(&logs, nil))}
	at := func(a netip.Addr) net.Addr { return net.UDPAddrFromAddrPort(netip.AddrPortFrom(a, sipPort)) }
	plain := sip.TransportReadProps{Transport: "UDP", LocalAddr: at(ueAddr), RemoteAddr: at(pcscfAddr)}
	for _, data := range []string{"\r\n\r\n", "MESSAGE sip:460000000001001@[fd8a:2::1]:5060 SIP/2.0\r\n\r\n", "INVITE sip:a SIP/2.0\r\n\r\n"} {
		if kept, err := ua.read(plain, []byte(data)); len(kept) != 0 || err != nil {
			t.Fatalf("kept %q, %v", kept, err)
		}
	}
	if s := logs.String(); strings.Count(s, "\n") != 1 || !strings.Contains(s, "method=MESSAGE") || strings.Contains(s, "4600") {
		t.Fatalf("logs:\n%s", s)
	}
}

// An SMS-SUBMIT of "hellohello" to +31641600986, and the number of the
// service centre it goes through.
var submitTPDU = unhex("01000b911346610089f600000a" + "e8329bfd4697d9ec37")

const (
	centreNumber = "+8613800000000"
	homeDomain   = "ims.mnc000.mcc460.3gppnetwork.org"
)

// submissions has the core note each short message it gets and answer it as
// decide says.
func (e *env) submissions(decide func(simims.Submission) simims.Outcome) func() []simims.Submission {
	var mu sync.Mutex
	var got []simims.Submission
	e.core.OnSubmit(func(_ string, s simims.Submission) simims.Outcome {
		mu.Lock()
		got = append(got, s)
		mu.Unlock()
		if decide == nil {
			return simims.Outcome{}
		}
		return decide(s)
	})
	return func() []simims.Submission {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

func TestSendSMS(t *testing.T) {
	for name, core := range map[string]simims.Config{
		"UDP": {}, "TCP": {TCP: true}, "unencrypted": {NullEnc: true}, "no P-Asserted-Identity": {NoAsserted: true},
	} {
		t.Run(name, func(t *testing.T) {
			var in inbox
			var tr traces
			e := texting(t, core, &in, func(c *Config) { c.Trace = tr.add })
			got := e.submissions(nil)
			for range 2 {
				if err := e.ua.SendSMS(ctxT(t), centreNumber, submitTPDU); err != nil {
					t.Fatal(err)
				}
			}
			subs := got()
			if len(subs) != 2 {
				t.Fatalf("%d submissions", len(subs))
			}
			for i, s := range subs {
				if s.URI != "tel:"+centreNumber || s.Centre != centreNumber {
					t.Errorf("to %s through %s", s.URI, s.Centre)
				}
				// The message as it was given, but for its reference.
				want := slices.Clone(submitTPDU)
				want[1] = s.Ref
				if !bytes.Equal(s.TPDU, want) || i > 0 && s.Ref != subs[0].Ref+1 {
					t.Errorf("reference %d, TPDU %x, want %x", s.Ref, s.TPDU, want)
				}
			}
			if submitTPDU[1] != 0 {
				t.Error("the caller's TPDU was changed")
			}
			if len(in.all()) != 0 {
				t.Errorf("reports taken for messages: %q", in.all())
			}
			// We answer the reports, and report on none of them.
			waitFor(t, time.Second, "our answers to the reports", func() bool {
				return count(e.core.Responses(testNumber), "200 MESSAGE") == 2
			})
			if n := count(e.core.Requests(testNumber), "MESSAGE esp"); n != 2 {
				t.Errorf("%d MESSAGEs sent, want 2", n)
			}
			for _, says := range []string{"正文 35 字节，RP-DATA", "正文 13 字节，RP-ACK"} {
				if !tr.has(says) {
					t.Errorf("no %q in the traces %q", says, tr.all())
				}
			}
			for _, l := range tr.all() {
				if strings.Contains(l, "13800000000") || strings.Contains(l, "31641600986") {
					t.Errorf("a number in the trace: %s", l)
				}
			}
		})
	}
}

func TestSMSCentre(t *testing.T) {
	uris, sc, err := centreAddresses(centreNumber, homeDomain)
	if err != nil || hex.EncodeToString(sc) != "0891683108000000f0" {
		t.Fatalf("address %x, %v", sc, err)
	}
	if len(uris) != 2 || uris[0].String() != "tel:"+centreNumber || uris[1].String() != "sip:"+centreNumber+"@"+homeDomain+";user=phone" {
		t.Fatalf("URIs %v", uris)
	}
	// A national number has no sip: form that every network reads alike.
	uris, sc, err = centreAddresses("13800000000", homeDomain)
	if err != nil || hex.EncodeToString(sc) != "07813108000000f0" {
		t.Fatalf("address %x, %v", sc, err)
	}
	if len(uris) != 1 || uris[0].String() != "tel:13800000000;phone-context="+homeDomain {
		t.Fatalf("URIs %v", uris)
	}
	for _, bad := range []string{"", "+", "12", "+86138x0000000", "+861380000000012345678", "+86 138", "++86138000000"} {
		if _, _, err := centreAddresses(bad, homeDomain); err == nil || bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// What the network may answer, and what SendSMS makes of it.
func TestSendSMSOutcomes(t *testing.T) {
	was := submitWait
	defer func() { submitWait = was }()
	telOnly := func(o simims.Outcome) func(simims.Submission) simims.Outcome {
		return func(s simims.Submission) simims.Outcome {
			if strings.HasPrefix(s.URI, "tel:") {
				return o
			}
			return simims.Outcome{}
		}
	}
	always := func(o simims.Outcome) func(simims.Submission) simims.Outcome {
		return func(simims.Submission) simims.Outcome { return o }
	}
	for name, c := range map[string]struct {
		decide func(simims.Submission) simims.Outcome
		want   string // in the error; empty when it was sent
		tries  int
	}{
		"report before the answer": {always(simims.Outcome{Early: true, After: 50 * time.Millisecond}), "", 1},
		"report names no message":  {always(simims.Outcome{Unlinked: true}), "", 1},
		"late report":              {always(simims.Outcome{After: 150 * time.Millisecond}), "", 1},
		"no report":                {always(simims.Outcome{Silent: true}), "对方可能已经收到", 1},
		"report too late":          {always(simims.Outcome{After: 1500 * time.Millisecond}), "对方可能已经收到", 1},
		"tel: not taken":           {telOnly(simims.Outcome{Status: 416}), "", 2},
		"neither taken": {func(s simims.Submission) simims.Outcome {
			if strings.HasPrefix(s.URI, "tel:") {
				return simims.Outcome{Status: 403}
			}
			return simims.Outcome{Status: 404}
		}, "网络没收这条短信：403 No SMS（换一种地址写法：404 No SMS）", 2},
		"the network is busy":       {always(simims.Outcome{Status: 503}), "网络没收这条短信：503 No SMS", 1},
		"the network timed out":     {always(simims.Outcome{Status: 408}), "网络没收这条短信：408 No SMS", 1},
		"refused by the centre":     {always(simims.Outcome{Cause: 21}), "网络没发出这条短信：短信被拒绝（原因 21，短信中心 0xC0）", 1},
		"a cause that means little": {always(simims.Outcome{Cause: 111}), "网络没发出这条短信（原因 111，短信中心 0xC0）", 1},
	} {
		t.Run(name, func(t *testing.T) {
			submitWait = 5 * time.Second
			if c.want == "对方可能已经收到" { // it runs out
				submitWait = 300 * time.Millisecond
			}
			e := texting(t, simims.Config{}, &inbox{})
			got := e.submissions(c.decide)
			err := e.ua.SendSMS(ctxT(t), centreNumber, submitTPDU)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %v, want %q", err, c.want)
			}
			if n := len(got()); n != c.tries {
				t.Errorf("%d tries, want %d", n, c.tries)
			}
			e.ua.mu.Lock()
			defer e.ua.mu.Unlock()
			if len(e.ua.submissions) != 0 {
				t.Error("still waiting for a report")
			}
		})
	}
}

func TestSubmitResult(t *testing.T) {
	for rp, want := range map[string]string{
		"0307":                         "",
		"0307" + "410201" + "00":       "",
		"0507":                         "也没说原因",
		"050700":                       "也没说原因",
		"0507" + "0126":                "运营商的网络出了故障（原因 38）",
		"0507" + "01a6":                "原因 38",   // with the spare bit
		"0507" + "022600":              "（原因 38）", // and a diagnostic
		"0507" + "0126" + "41":         "（原因 38）",
		"0507" + "0126" + "410301c000": "（原因 38，短信中心 0xC0）",
		"0507" + "ff26":                "（原因 38）", // longer than it is
	} {
		err := submitResult(unhex(rp))
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", rp, err, want)
		}
	}
}

func TestSendSMSWithoutRegistration(t *testing.T) {
	e := setup(t, options{noRun: true, config: func(c *Config) { c.SMS = (&inbox{}).take }})
	if err := e.ua.SendSMS(ctxT(t), centreNumber, submitTPDU); !errors.Is(err, ErrNotRegistered) {
		t.Errorf("error %v", err)
	}
	go func() { e.done <- e.ua.Run(e.ctx) }()
	waitFor(t, 3*time.Second, "registration", func() bool { return e.ua.State().Registered })
	for name, send := range map[string]func() error{
		"no service centre": func() error { return e.ua.SendSMS(ctxT(t), "", submitTPDU) },
		"no message":        func() error { return e.ua.SendSMS(ctxT(t), centreNumber, nil) },
		"too long":          func() error { return e.ua.SendSMS(ctxT(t), centreNumber, make([]byte, 256)) },
	} {
		if err := send(); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	if n := count(e.core.Requests(testNumber), "MESSAGE esp"); n != 0 {
		t.Errorf("%d MESSAGEs sent", n)
	}
}

// The log has the network's answer also when the report came first.
func TestReportBeforeAnswerTraced(t *testing.T) {
	var tr traces
	e := texting(t, simims.Config{}, &inbox{}, func(c *Config) { c.Trace = tr.add })
	e.submissions(func(simims.Submission) simims.Outcome {
		return simims.Outcome{Early: true, After: 600 * time.Millisecond}
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := e.ua.SendSMS(ctx, centreNumber, submitTPDU); err != nil {
		t.Fatal(err)
	}
	cancel()
	waitFor(t, 3*time.Second, "the answer", func() bool { return tr.has("← 202 Accepted") })
	got := strings.Join(tr.all(), "\n")
	if n := strings.Index(got, "← MESSAGE"); n < 0 || n > strings.Index(got, "← 202 Accepted") {
		t.Errorf("the report was not first:\n%s", got)
	}
	if tr.has("× MESSAGE") {
		t.Errorf("traces %q", tr.all())
	}
}

// A report goes to the message it names, whatever its reference; one that
// names none we know goes by the reference.
func TestTakeReport(t *testing.T) {
	a, b := &submission{ref: 1, report: make(chan []byte, 1)}, &submission{ref: 2, report: make(chan []byte, 1)}
	u := &UA{submissions: map[string]*submission{"a": a, "b": b}, log: slog.New(slog.DiscardHandler)}
	for _, c := range []struct {
		about string
		ref   byte
		want  *submission
	}{{"a", 1, a}, {"a", 2, a}, {" b ", 1, b}, {"", 2, b}, {"other", 1, a}, {"", 3, nil}, {"other", 3, nil}} {
		u.takeReport(c.about, []byte{rpAckDown, c.ref})
		for name, s := range u.submissions {
			if got := len(s.report) == 1; got != (s == c.want) {
				t.Errorf("about %q, reference %d: given to %s: %v", c.about, c.ref, name, got)
			}
			if len(s.report) == 1 {
				<-s.report
			}
		}
	}
	// The network sends one again before the first was read.
	u.takeReport("a", []byte{rpAckDown, 1})
	u.takeReport("a", []byte{rpErrorDown, 1})
	if rp := <-a.report; rp[0] != rpAckDown || len(a.report) != 0 {
		t.Errorf("report %x", rp)
	}
}

// SendSMS returns when its context or the UA ends, not only with a report.
func TestSendSMSCutShort(t *testing.T) {
	for name, stopUA := range map[string]bool{"the UA": true, "the context": false} {
		t.Run(name, func(t *testing.T) {
			var tr traces
			e := texting(t, simims.Config{}, &inbox{}, func(c *Config) { c.Trace = tr.add })
			got := e.submissions(func(simims.Submission) simims.Outcome { return simims.Outcome{Silent: true} })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sent := make(chan error, 1)
			go func() { sent <- e.ua.SendSMS(ctx, centreNumber, submitTPDU) }()
			waitFor(t, 3*time.Second, "the message", func() bool { return len(got()) == 1 && tr.has("← 202 Accepted") })
			time.Sleep(500 * time.Millisecond) // for SendSMS to take that in
			if stopUA {
				e.stop()
			} else {
				cancel()
			}
			select {
			case err := <-sent:
				if err == nil || !strings.Contains(err.Error(), "对方可能已经收到") {
					t.Errorf("error %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Error("still waiting")
			}
		})
	}
}

// Each of many messages gets its own report, though they come out of order,
// and while others come in.
func TestSendManySMSAtOnce(t *testing.T) {
	var in inbox
	e := texting(t, simims.Config{}, &in)
	bad := func(ref byte) bool { return ref%3 == 0 }
	e.submissions(func(s simims.Submission) simims.Outcome {
		o := simims.Outcome{After: time.Duration(s.Ref%5) * 20 * time.Millisecond, Unlinked: s.Ref%2 == 0}
		if bad(s.TPDU[2]) {
			o.Cause = 100 + s.TPDU[2]
		}
		return o
	})
	var wg sync.WaitGroup
	for i := range byte(20) {
		wg.Go(func() {
			tpdu := slices.Clone(submitTPDU)
			tpdu[2] = i
			err := e.ua.SendSMS(ctxT(t), centreNumber, tpdu)
			if bad(i) != (err != nil) || err != nil && !strings.Contains(err.Error(), fmt.Sprintf("原因 %d，", 100+int(i))) {
				t.Errorf("message %d: %v", i, err)
			}
		})
		if i%4 == 0 {
			wg.Go(func() {
				if cause, err := e.core.DeliverSMS(testNumber, smsCentre, deliver); cause != 0 || err != nil {
					t.Errorf("cause %d, %v", cause, err)
				}
			})
		}
	}
	wg.Wait()
	if n := len(in.all()); n != 5 {
		t.Errorf("%d messages came in, want 5", n)
	}
}

// Messages go out while refreshes replace the SAs.
func TestSendSMSAcrossRefreshes(t *testing.T) {
	e := texting(t, simims.Config{Reauth: true}, &inbox{})
	for range 3 {
		before := count(e.core.Requests(testNumber), "REGISTER esp")
		refreshNow(e)
		if err := e.ua.SendSMS(ctxT(t), centreNumber, submitTPDU); err != nil { // while it goes on
			t.Fatal(err)
		}
		waitFor(t, 3*time.Second, "a refresh", func() bool {
			return count(e.core.Requests(testNumber), "REGISTER esp") >= before+2 && !next(e)
		})
		if err := e.ua.SendSMS(ctxT(t), centreNumber, submitTPDU); err != nil {
			t.Fatal(err)
		}
	}
}

// A report nobody waits for is answered, and that is all.
func TestReportToNothing(t *testing.T) {
	var in inbox
	var logs lockedBuffer
	e := texting(t, simims.Config{}, &in, func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&logs, nil)) })
	for _, rp := range []string{"0307", "0507" + "0129"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		status, report, err := e.core.SendMessage(ctx, testNumber, smsType, unhex(rp))
		cancel()
		if status != 200 || report != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: status %d, report %x, %v", rp, status, report, err)
		}
	}
	warnings := func() int { return strings.Count(logs.String(), "没有短信在等它") }
	waitFor(t, 3*time.Second, "the warnings", func() bool { return warnings() >= 2 })
	if n := warnings(); n != 2 || len(in.all()) != 0 {
		t.Errorf("%d warnings, messages %q", n, in.all())
	}
}
